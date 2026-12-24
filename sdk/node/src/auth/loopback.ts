import { createServer, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { OAuthError } from "../errors.js";
import { openInBrowser } from "./browser.js";
import {
  type AuthorizationServer,
  codeChallenge,
  codeVerifier,
  firstPartyClientId,
  loopbackRedirectUri,
  newState,
  parseLoopbackRedirect,
  readAuthorizationResponse,
  redirectMatches,
  requestToken,
  SDK_CLIENT_DOCUMENT,
  type TokenResponse,
} from "./oauth.js";
import { OAuthProvider, type SignInOptions, type SignInRequest } from "./session.js";
import type { TokenContext } from "./token.js";

export interface LoopbackOptions extends SignInOptions {
  /**
   * The client_id: the URL of the application's Client ID Metadata Document. Default neo's own node-sdk.json
   * document, which is for local tools; installing the SDK never makes an application first-party.
   */
  clientId?: string;
  /**
   * The loopback redirect URI the client's document registers (http on 127.0.0.1, [::1] or localhost); the port is
   * picked when the sign-in starts. Default http://127.0.0.1/callback.
   */
  redirectUri?: string;
  /**
   * Shows the person neo's authorization page. Default: the address on standard error, for when no browser opens,
   * and the command NEOMCPS_BROWSER names, else BROWSER (split into words like a shell does, without running one,
   * the address as its last argument), else the system browser.
   */
  open?: (url: string) => void | Promise<void>;
}

const DEFAULT_REDIRECT_URI = "http://127.0.0.1/callback";

/** How long a sign-in waits for the person: the life of neo's pending authorization request. */
const SIGN_IN_TIMEOUT_MS = 20 * 60_000;

/**
 * Authorization code with PKCE and a loopback redirect (RFC 8252): the SDK listens on this machine before it opens
 * the browser, so the browser that approves is on the machine that receives the code.
 */
export class LoopbackProvider extends OAuthProvider {
  protected readonly source = "auth.loopback";
  readonly #clientId: string | undefined;
  readonly #registered: string;
  readonly #redirect: URL;
  readonly #open: (url: string) => void | Promise<void>;

  constructor(options: LoopbackOptions = {}) {
    super(options);
    if (options.clientId !== undefined && !URL.canParse(options.clientId)) {
      throw new TypeError("clientId is the URL of the application's Client ID Metadata Document");
    }
    const registered = options.redirectUri ?? DEFAULT_REDIRECT_URI;
    const redirect = parseLoopbackRedirect(registered);
    if (redirect === undefined || redirect.search !== "") {
      throw new TypeError(
        `redirectUri ${JSON.stringify(registered)} is not a loopback redirect URI such as ${DEFAULT_REDIRECT_URI}`,
      );
    }
    this.#clientId = options.clientId;
    this.#registered = registered;
    this.#redirect = redirect;
    this.#open = options.open ?? ((url) => openInBrowser(url));
  }

  protected clientId(server: AuthorizationServer): string {
    return this.#clientId ?? firstPartyClientId(server.issuer, SDK_CLIENT_DOCUMENT);
  }

  protected async signIn(
    server: AuthorizationServer,
    request: SignInRequest,
    context: TokenContext,
  ): Promise<TokenResponse> {
    const verifier = codeVerifier();
    const state = newState();
    const callback = await listen(this.#redirect, this.#registered, state, server.issuer, context.signal);
    try {
      const url = new URL(server.authorizationEndpoint);
      const params: Record<string, string | undefined> = {
        response_type: "code",
        client_id: request.clientId,
        redirect_uri: callback.redirectUri,
        scope: request.scope,
        state,
        code_challenge: codeChallenge(verifier),
        code_challenge_method: "S256",
        resource: server.resource,
        org_hint: request.org,
      };
      for (const [key, value] of Object.entries(params)) {
        if (value !== undefined) {
          url.searchParams.set(key, value);
        }
      }
      await this.#open(url.href);
      const code = await callback.code;
      return await requestToken(context, server, {
        grant_type: "authorization_code",
        code,
        redirect_uri: callback.redirectUri,
        client_id: request.clientId,
        code_verifier: verifier,
      });
    } finally {
      callback.close();
    }
  }
}

interface Callback {
  /** The redirect URI to present: the registered one on the port listened on. */
  redirectUri: string;
  /** The authorization code, once the browser comes back with it. */
  code: Promise<string>;
  close(): void;
}

/**
 * Listens on the registered loopback host and answers the redirect back from neo. Only a GET of the registered URI
 * addressed by the registered host counts (another Host header is refused, against DNS rebinding). An answer whose
 * state is not this request's is refused and the wait goes on; one with this state but another issuer, or neither a
 * code nor an error, ends the sign-in.
 */
async function listen(
  registered: URL,
  registeredText: string,
  state: string,
  issuer: string,
  signal: AbortSignal | undefined,
): Promise<Callback> {
  const server = createServer();
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, registered.hostname.replace(/^\[(.*)\]$/, "$1"), () => {
      server.off("error", reject);
      resolve();
    });
  });
  const port = String((server.address() as AddressInfo).port);
  const redirectUri = loopbackRedirectUri(registered, port);
  let timer: ReturnType<typeof setTimeout> | undefined;
  let onAbort = () => {};
  const code = new Promise<string>((resolve, reject) => {
    timer = setTimeout(() => reject(new Error("the sign-in was not finished within 20 minutes")), SIGN_IN_TIMEOUT_MS);
    onAbort = () => reject(signal?.reason);
    if (signal?.aborted) {
      onAbort();
    }
    signal?.addEventListener("abort", onAbort, { once: true });
    server.on("request", (req, res) => {
      const url = new URL(req.url ?? "/", "http://callback.invalid");
      if (req.method !== "GET" || !redirectMatches(registeredText, `http://${req.headers.host ?? ""}${url.pathname}`)) {
        page(res, 404, "Not found.");
        return;
      }
      const answer = readAuthorizationResponse(url.searchParams, state, issuer);
      switch (answer.result) {
        case "code":
          page(res, 200, "Signed in to neo. You can close this tab.");
          resolve(answer.code);
          return;
        case "error":
          page(res, 200, `The sign-in did not finish: ${answer.description ?? answer.error}. You can close this tab.`);
          reject(new OAuthError({ error: answer.error, description: answer.description }));
          return;
        case "refused":
          page(res, 400, "This answer is not for the sign-in this app started.");
          if (answer.check !== "state") {
            reject(new Error(`the sign-in's answer was refused: its ${answer.check} is missing or not neo's`));
          }
          return;
      }
    });
  });
  // The sign-in awaits code only once the browser was opened: a rejection before then is not left unhandled.
  code.catch(() => {});
  return {
    redirectUri,
    code,
    close: () => {
      clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
      server.close();
      server.closeAllConnections();
    },
  };
}

function page(res: ServerResponse, status: number, text: string): void {
  res.writeHead(status, {
    "content-type": "text/plain; charset=utf-8",
    "cache-control": "no-store",
    "referrer-policy": "no-referrer",
    connection: "close",
  });
  res.end(`${text}\n`);
}
