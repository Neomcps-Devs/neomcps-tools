/**
 * The OAuth 2.1 pieces the SDK's own sign-ins use against neo's authorization server (docs/research/access.md
 * section 3 in the neo repository): discovery from the two metadata documents, PKCE, loopback redirects, the
 * authorization response, the token endpoint and device authorization. Each reader agrees with
 * spec/oauth-vectors.json, which the CLI's tests run too.
 */
import { createHash, randomBytes } from "node:crypto";
import { decodeError, isRecord, OAuthError } from "../errors.js";
import { exchange, parseBody, type Transport } from "../http.js";
import type { StoredTokens } from "./store.js";
import type { Audience } from "./token.js";

/** The first-party client document of the SDK, served by neo at {issuer}/oauth/clients/node-sdk.json. */
export const SDK_CLIENT_DOCUMENT = "node-sdk.json";

/** The client_id of one of neo's first-party documents on issuer. */
export function firstPartyClientId(issuer: string, document: string): string {
  return `${issuer}/oauth/clients/${document}`;
}

/** Where each audience's protected resource lives below the host: the REST API is the origin itself (RFC 9728 3.3). */
const RESOURCE_PATHS: Record<Audience, string> = { api: "", mcp: "/v1/mcp" };

/** The authorization server one sign-in uses, and the resource its grant is for. */
export interface AuthorizationServer {
  /** The issuer, exactly as the metadata names it: every redirect's iss must equal it. */
  issuer: string;
  /** The resource identifier sent as `resource` (RFC 8707): it sets the grant's audience. */
  resource: string;
  authorizationEndpoint: URL;
  tokenEndpoint: URL;
  deviceEndpoint: URL | undefined;
  revocationEndpoint: URL | undefined;
}

/**
 * Reads the protected resource metadata of audience on host, then the authorization server metadata it names. The
 * resource must be the identifier the document's URL was built from (RFC 9728 section 3.3), the issuer must be on
 * host and equal its metadata's issuer (RFC 8414 section 3.3), and the server must support S256 and send iss on
 * redirects. Every endpoint is on host, so tokens never travel to another origin.
 */
export async function discover(t: Transport, host: URL, audience: Audience): Promise<AuthorizationServer> {
  const path = RESOURCE_PATHS[audience];
  const resource = host.origin + path;
  const prm = await getMetadata(t, new URL(`/.well-known/oauth-protected-resource${path}`, host), host);
  if (prm.resource !== resource) {
    throw new Error(`${host.origin} describes the resource ${JSON.stringify(prm.resource)}, not ${resource}`);
  }
  const servers = prm.authorization_servers;
  const issuer = Array.isArray(servers) && typeof servers[0] === "string" ? servers[0] : "";
  if (!URL.canParse(issuer) || new URL(issuer).origin !== host.origin) {
    throw new Error(
      `${resource} names the authorization server ${JSON.stringify(issuer)}, which is not on ${host.origin}`,
    );
  }
  const meta = await getMetadata(t, serverMetadataUrl(new URL(issuer)), host);
  if (meta.issuer !== issuer) {
    throw new Error(`the authorization server metadata of ${issuer} names the issuer ${JSON.stringify(meta.issuer)}`);
  }
  if (
    !Array.isArray(meta.code_challenge_methods_supported) ||
    !meta.code_challenge_methods_supported.includes("S256")
  ) {
    throw new Error(`${issuer} does not support PKCE with S256`);
  }
  if (meta.authorization_response_iss_parameter_supported !== true) {
    throw new Error(`${issuer} does not send iss on its redirects (RFC 9207)`);
  }
  const endpoint = (name: string): URL | undefined => {
    const value = meta[name];
    if (value === undefined) {
      return undefined;
    }
    if (typeof value !== "string" || !URL.canParse(value) || new URL(value).origin !== host.origin) {
      throw new Error(`${issuer} names its ${name} ${JSON.stringify(value)}, which is not on ${host.origin}`);
    }
    return new URL(value);
  };
  const authorizationEndpoint = endpoint("authorization_endpoint");
  const tokenEndpoint = endpoint("token_endpoint");
  if (authorizationEndpoint === undefined || tokenEndpoint === undefined) {
    throw new Error(`${issuer} names no authorization or token endpoint`);
  }
  return {
    issuer,
    resource,
    authorizationEndpoint,
    tokenEndpoint,
    deviceEndpoint: endpoint("device_authorization_endpoint"),
    revocationEndpoint: endpoint("revocation_endpoint"),
  };
}

/** RFC 8414 section 3.1: the well-known path goes between the issuer's host and its path. */
function serverMetadataUrl(issuer: URL): URL {
  const path = issuer.pathname === "/" ? "" : issuer.pathname;
  return new URL(`/.well-known/oauth-authorization-server${path}`, issuer.origin);
}

async function getMetadata(t: Transport, url: URL, host: URL): Promise<Record<string, unknown>> {
  const { res, text } = await exchange(t, url, { method: "GET" });
  if (!res.ok) {
    throw decodeError(res, text, host);
  }
  const body = parseBody(text);
  if (!isRecord(body)) {
    throw new Error(`${url.href} is not a JSON metadata document`);
  }
  return body;
}

const VERIFIER = /^[A-Za-z0-9\-._~]{43,128}$/;

/** A PKCE code verifier: 32 octets, random unless given, in base64url (43 characters; RFC 7636 section 4.1). */
export function codeVerifier(octets: Uint8Array = randomBytes(32)): string {
  return Buffer.from(octets).toString("base64url");
}

/** The S256 code challenge of verifier (RFC 7636 section 4.2); a verifier the RFC does not allow is refused. */
export function codeChallenge(verifier: string): string {
  if (!VERIFIER.test(verifier)) {
    throw new TypeError("a PKCE code verifier is 43 to 128 characters of A-Z, a-z, 0-9 and -._~");
  }
  return createHash("sha256").update(verifier, "ascii").digest("base64url");
}

/** A state value for one authorization request: 256 random bits. */
export function newState(): string {
  return randomBytes(32).toString("base64url");
}

/** The hosts of a loopback redirect URI (RFC 8252 section 7.3), each matching only itself. */
const LOOPBACK_REDIRECT_HOSTS = new Set(["127.0.0.1", "[::1]", "localhost"]);

/** Parses a registered redirect URI that is loopback http, so it matches on any port; undefined for any other. */
export function parseLoopbackRedirect(registered: string): URL | undefined {
  if (!URL.canParse(registered)) {
    return undefined;
  }
  const url = new URL(registered);
  const plain = url.username === "" && url.password === "" && url.hash === "";
  return url.protocol === "http:" && LOOPBACK_REDIRECT_HOSTS.has(url.hostname) && plain ? url : undefined;
}

/** The redirect URI to present for a registered loopback URI, on port ("" for none). */
export function loopbackRedirectUri(registered: URL, port: string): string {
  return `http://${registered.hostname}${port === "" ? "" : `:${port}`}${registered.pathname}${registered.search}`;
}

/**
 * Reports whether presented matches the registered redirect URI the way neo compares them: as strings, except that
 * a registered loopback http URI matches on any port.
 */
export function redirectMatches(registered: string, presented: string): boolean {
  if (presented === registered) {
    return true;
  }
  const loopback = parseLoopbackRedirect(registered);
  if (loopback === undefined || !URL.canParse(presented)) {
    return false;
  }
  return loopbackRedirectUri(loopback, new URL(presented).port) === presented;
}

/** What a redirect back from the authorization server carried. */
export type AuthorizationResponse =
  | { result: "code"; code: string }
  | { result: "error"; error: string; description: string | undefined }
  /** Not usable: the state is not this request's, the issuer is missing or another's, or it carries no code. */
  | { result: "refused"; check: "state" | "iss" | "code" };

/** Reads a redirect's query: state first, then iss (exactly, RFC 9207), and only then the code or the error. */
export function readAuthorizationResponse(
  query: URLSearchParams,
  state: string,
  issuer: string,
): AuthorizationResponse {
  if (query.get("state") !== state) {
    return { result: "refused", check: "state" };
  }
  if (query.get("iss") !== issuer) {
    return { result: "refused", check: "iss" };
  }
  const error = query.get("error");
  if (error) {
    return { result: "error", error, description: query.get("error_description") ?? undefined };
  }
  const code = query.get("code");
  return code ? { result: "code", code } : { result: "refused", check: "code" };
}

/** A successful token response: the tokens to keep and the approved scopes. */
export interface TokenResponse {
  tokens: StoredTokens;
  scopes: string[];
}

/**
 * Reads an answer of the token endpoint. A success needs an access token, the bearer type (compared without case),
 * expires_in and a refresh token (neo always issues one); an error answer becomes an OAuthError.
 */
export function readTokenResponse(
  status: number,
  body: unknown,
  receivedAt: number,
  requestId?: string,
): TokenResponse {
  if (status !== 200) {
    throw oauthError(status, body, requestId, "neo's token endpoint");
  }
  const invalid = (why: string) => new Error(`neo's token response is not usable: ${why}`);
  if (!isRecord(body)) {
    throw invalid("not a JSON object");
  }
  const { access_token, token_type, expires_in, refresh_token, scope } = body;
  if (typeof access_token !== "string" || access_token === "") {
    throw invalid("no access_token");
  }
  if (typeof token_type !== "string" || token_type.toLowerCase() !== "bearer") {
    throw invalid("not a bearer token");
  }
  if (typeof expires_in !== "number" || !(expires_in > 0)) {
    throw invalid("no expires_in");
  }
  if (typeof refresh_token !== "string" || refresh_token === "") {
    throw invalid("no refresh_token");
  }
  if (scope !== undefined && typeof scope !== "string") {
    throw invalid("scope is not a string");
  }
  return {
    tokens: {
      access_token,
      refresh_token,
      token_type: "Bearer",
      expires_at: new Date(receivedAt + expires_in * 1000).toISOString(),
    },
    scopes: scope ? scope.split(" ").filter(Boolean) : [],
  };
}

/** The error of an answer outside 200: an OAuthError when it has RFC 6749's error form. */
function oauthError(status: number, body: unknown, requestId: string | undefined, what: string): Error {
  if (isRecord(body) && typeof body.error === "string" && body.error !== "") {
    const description = typeof body.error_description === "string" ? body.error_description : undefined;
    return new OAuthError({ error: body.error, description, status, requestId });
  }
  return new Error(`${what} answered HTTP ${status} without an OAuth error`);
}

/** An answer of a form POST to one of the server's endpoints. */
export interface FormAnswer {
  status: number;
  body: unknown;
  requestId: string | undefined;
}

/** POSTs form (empty and undefined values left out) to url as application/x-www-form-urlencoded. */
export async function postForm(t: Transport, url: URL, form: Record<string, string | undefined>): Promise<FormAnswer> {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(form)) {
    if (value !== undefined && value !== "") {
      params.set(key, value);
    }
  }
  const headers = { "content-type": "application/x-www-form-urlencoded" };
  const { res, text } = await exchange(t, url, { method: "POST", headers, body: params.toString() });
  return { status: res.status, body: parseBody(text), requestId: res.headers.get("x-request-id") ?? undefined };
}

/** POSTs a token request and reads the answer. */
export async function requestToken(
  t: Transport,
  server: AuthorizationServer,
  form: Record<string, string | undefined>,
): Promise<TokenResponse> {
  const answer = await postForm(t, server.tokenEndpoint, { ...form, resource: server.resource });
  return readTokenResponse(answer.status, answer.body, Date.now(), answer.requestId);
}

/** neo's user codes: 8 letters of a 20-consonant alphabet, shown as XXXX-XXXX. */
const USER_CODE_ALPHABET = "BCDFGHJKLMNPQRSTVWXZ";

/** A user code as entered, in neo's form (upper case, no spaces or dashes); undefined when it is not one. */
export function normalizeUserCode(entered: string): string | undefined {
  const code = entered.replace(/[\s-]/g, "").toUpperCase();
  return code.length === 8 && [...code].every((c) => USER_CODE_ALPHABET.includes(c)) ? code : undefined;
}

/** What the person needs to approve a device sign-in. */
export interface DeviceCode {
  /** The code, as neo shows it on the page: XXXX-XXXX. */
  userCode: string;
  /** The page where the person confirms the code: {host}/device. */
  verificationUri: string;
  /** The same page with the code filled in, when neo sends it. */
  verificationUriComplete: string | undefined;
  /** When the code stops working. */
  expiresAt: Date;
}

/** A device authorization response (RFC 8628 section 3.2). */
export interface DeviceAuthorization extends DeviceCode {
  deviceCode: string;
  /** Seconds to wait before each poll. */
  interval: number;
}

/** The interval RFC 8628 section 3.2 sets when the response names none. */
const DEFAULT_INTERVAL_SECONDS = 5;
/** Seconds slow_down adds to the interval, for every later poll (RFC 8628 section 3.5). */
const SLOW_DOWN_SECONDS = 5;

/**
 * Reads the answer of the device authorization endpoint. The pages it names must be on host, so a code is never
 * shown with another site's address, and the user code must be neo's.
 */
export function readDeviceAuthorization(answer: FormAnswer, host: URL, receivedAt: number): DeviceAuthorization {
  if (answer.status !== 200) {
    throw oauthError(answer.status, answer.body, answer.requestId, "neo's device authorization endpoint");
  }
  const invalid = (why: string) => new Error(`neo's device authorization is not usable: ${why}`);
  const body = answer.body;
  if (!isRecord(body)) {
    throw invalid("not a JSON object");
  }
  const onHost = (v: unknown) => typeof v === "string" && URL.canParse(v) && new URL(v).origin === host.origin;
  const { device_code, user_code, verification_uri, verification_uri_complete, expires_in, interval } = body;
  if (typeof device_code !== "string" || device_code === "") {
    throw invalid("no device_code");
  }
  const code = typeof user_code === "string" ? normalizeUserCode(user_code) : undefined;
  if (code === undefined) {
    throw invalid("user_code is not one of neo's codes");
  }
  if (!onHost(verification_uri) || (verification_uri_complete !== undefined && !onHost(verification_uri_complete))) {
    throw invalid(`the verification page is not on ${host.origin}`);
  }
  if (typeof expires_in !== "number" || !(expires_in > 0)) {
    throw invalid("no expires_in");
  }
  if (interval !== undefined && (typeof interval !== "number" || !(interval >= 1))) {
    throw invalid("interval is not a number of seconds");
  }
  return {
    deviceCode: device_code,
    userCode: `${code.slice(0, 4)}-${code.slice(4)}`,
    verificationUri: verification_uri as string,
    verificationUriComplete: verification_uri_complete as string | undefined,
    expiresAt: new Date(receivedAt + expires_in * 1000),
    interval: interval ?? DEFAULT_INTERVAL_SECONDS,
  };
}

/**
 * Polls the token endpoint for a device sign-in (RFC 8628 section 3.5): it waits interval seconds before each poll,
 * keeps polling on authorization_pending, adds SLOW_DOWN_SECONDS on slow_down, and ends on any other answer or once
 * the code expired.
 */
export async function pollForToken(
  poll: () => Promise<TokenResponse>,
  interval: number,
  expiresAt: Date,
  sleep: (seconds: number) => Promise<void>,
): Promise<TokenResponse> {
  let wait = interval;
  for (;;) {
    await sleep(wait);
    if (Date.now() >= expiresAt.getTime()) {
      throw new OAuthError({
        error: "expired_token",
        description: "The code expired before the sign-in was approved.",
      });
    }
    try {
      return await poll();
    } catch (err) {
      if (err instanceof OAuthError && err.error === "slow_down") {
        wait += SLOW_DOWN_SECONDS;
      } else if (!(err instanceof OAuthError && err.error === "authorization_pending")) {
        throw err;
      }
    }
  }
}
