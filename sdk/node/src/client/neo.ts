import { type CredentialOptions, resolveProvider } from "../auth/resolve.js";
import type { Token, TokenContext, TokenProvider } from "../auth/token.js";
import { ENV_HOST, type Env } from "../env.js";
import { decodeError } from "../errors.js";
import { DEFAULT_HOST, parseHost } from "../host.js";
import { DEFAULT_TIMEOUT_MS, exchange, parseBody } from "../http.js";
import { Operations } from "./generated/operations.js";
import type { CallOptions, CurrentAccess, HttpMethod, MethodOptions, SuccessBody } from "./types.js";

/** A query parameter: arrays repeat the key; undefined and null leave it out. */
export type QueryValue = string | number | boolean | null | undefined | ReadonlyArray<string | number | boolean>;

/** The options of an untyped request (Neo.raw). */
export interface RawRequestInit extends CallOptions {
  query?: Record<string, QueryValue> | undefined;
  /** Sent as JSON; undefined sends no body. */
  body?: unknown;
}

export interface NeoOptions extends CredentialOptions {
  /**
   * neo's origin; default NEOMCPS_HOST, else the host of the CLI's sign-in when that is the credential, else
   * https://app.neomcps.com. A bare host name means https.
   */
  host?: string;
  /** Bounds one request; default DEFAULT_TIMEOUT_MS. */
  timeoutMs?: number;
  /** The fetch to use; default the global fetch. */
  fetch?: typeof fetch;
  /** The environment to read NEOMCPS_API_KEY and NEOMCPS_HOST from; default process.env. */
  env?: Env;
}

/** The management MCP: what an MCP client library needs to connect to it. */
export interface ManagementMcp {
  /** {host}/v1/mcp: stateless streamable HTTP. */
  readonly url: string;
  /**
   * The Authorization header of a fresh token. The management MCP takes credentials of the mcp audience: an MCP key,
   * or auth.loopback({ audience: "mcp" }) or auth.device({ audience: "mcp" }); a token known to be for the REST API
   * (the CLI's sign-in, a sign-in of the api audience) is refused here.
   */
  headers(options?: CallOptions): Promise<Record<string, string>>;
}

/**
 * The client of neo's REST API. Every credential acts in one organization; neo.access.current() tells which, and the
 * generated methods (neo.domains.list(), neo.builds.start(...)) fill it in. The client sends the credential its
 * provider supplies only to the host that issued it, never follows redirects, never sends cookies and throws
 * NeoError for answers outside 2xx.
 */
export class Neo extends Operations {
  readonly #host: URL | undefined;
  readonly #provider: TokenProvider;
  readonly #fetch: typeof fetch;
  readonly #timeoutMs: number;
  #access: Promise<CurrentAccess> | undefined;

  /** What the credential acts as. */
  readonly access = {
    /**
     * The credential's account, organization, domains, scopes, audience and expiry (GET /v1/access/current). The
     * first answer is kept until neo.signOut(): a credential's organization never changes.
     */
    current: (options: CallOptions = {}): Promise<CurrentAccess> => {
      if (this.#access === undefined) {
        const pending = this.raw("GET", "/v1/access/current", options) as Promise<CurrentAccess>;
        this.#access = pending;
        pending.catch(() => {
          if (this.#access === pending) {
            this.#access = undefined;
          }
        });
      }
      return this.#access;
    },
  };

  readonly mcp: ManagementMcp;

  constructor(options: NeoOptions = {}) {
    super();
    const env: Env = options.env ?? globalThis.process?.env ?? {};
    const host = (options.host ?? env[ENV_HOST] ?? "").trim();
    this.#host = host === "" ? undefined : parseHost(host);
    this.#provider = resolveProvider(options, env);
    this.#fetch = options.fetch ?? globalThis.fetch.bind(globalThis);
    const timeout = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    if (!(timeout > 0)) {
      throw new TypeError("timeoutMs must be a positive number of milliseconds");
    }
    this.#timeoutMs = timeout;
    this.mcp = {
      url: new URL("/v1/mcp", this.#host ?? DEFAULT_HOST).href,
      headers: async (o: CallOptions = {}) => {
        const token = await this.#provider.getToken(this.#context(o.signal));
        if (token.audience === "api") {
          throw new TypeError(
            `${token.source} is for neo's REST API; the management MCP needs a credential of the mcp audience, such ` +
              'as auth.loopback({ audience: "mcp" })',
          );
        }
        return { authorization: `${token.scheme} ${token.value}` };
      },
    };
  }

  /**
   * An untyped call, like `neomcps api`: path is a concrete API path such as /v1/access/current. Returns the parsed
   * JSON answer (the text when it is not JSON, undefined when empty).
   */
  async raw(method: string, path: string, init: RawRequestInit = {}): Promise<unknown> {
    const m = method.trim().toUpperCase();
    if (!/^[A-Z]+$/.test(m)) {
      throw new TypeError(`${JSON.stringify(method)} is not an HTTP method`);
    }
    const p = checkPath(path);
    const context = this.#context(init.signal);
    const body = init.body === undefined ? undefined : JSON.stringify(init.body);
    let token = await this.#provider.getToken(context);
    let base = this.#base(token);
    let answer = await this.#send(m, resolve(base, p, init.query), body, token, init);
    if (answer.res.status === 401 && this.#provider.refresh) {
      const renewed = await this.#provider.refresh(token, context);
      if (renewed.value !== token.value) {
        token = renewed;
        base = this.#base(token);
        answer = await this.#send(m, resolve(base, p, init.query), body, token, init);
      }
    }
    if (!answer.res.ok) {
      throw decodeError(answer.res, answer.text, base, token.source);
    }
    return parseBody(answer.text);
  }

  /** Ends a sign-in the SDK ran itself (auth.loopback, auth.device): neo revokes the grant and the store forgets it. */
  async signOut(options: CallOptions = {}): Promise<void> {
    if (this.#provider.signOut === undefined) {
      throw new TypeError(
        "this credential is not a sign-in the SDK ran: revoke keys in neo, and sign the CLI out with `neomcps logout`",
      );
    }
    await this.#provider.signOut(this.#context(options.signal));
    this.#access = undefined;
  }

  /** The generated methods' request: {orgId} is the credential's organization, from access.current(). */
  protected async call<O>(
    method: HttpMethod,
    template: string,
    path: Readonly<Record<string, string>>,
    options: MethodOptions<O> | undefined,
  ): Promise<SuccessBody<O>> {
    const o = (options ?? {}) as RawRequestInit & { idempotencyKey?: string };
    const params: Record<string, string> = { ...path };
    if (template.includes("{orgId}")) {
      const org = (await this.access.current({ signal: o.signal })).organization?.id;
      if (!org) {
        throw new Error("neo did not name the credential's organization (GET /v1/access/current)");
      }
      params.orgId = org;
    }
    const headers = o.idempotencyKey === undefined ? o.headers : { ...o.headers, "idempotency-key": o.idempotencyKey };
    const init = { query: o.query, body: o.body, signal: o.signal, headers };
    return (await this.raw(method, fillPath(template, params), init)) as SuccessBody<O>;
  }

  #context(signal: AbortSignal | undefined): TokenContext {
    return { host: this.#host, fetch: this.#fetch, timeoutMs: this.#timeoutMs, signal };
  }

  /**
   * The origin a token goes to: the client's host, else the one that issued the token (the CLI's sign-in names its
   * profile's), else https://app.neomcps.com. A token issued by another host than the client's is never sent.
   */
  #base(token: Token): URL {
    if (this.#host !== undefined) {
      if (token.host !== undefined && token.host !== this.#host.origin) {
        throw new Error(`${token.source} was issued by ${token.host}, not ${this.#host.origin}`);
      }
      return this.#host;
    }
    return new URL(token.host ?? DEFAULT_HOST);
  }

  async #send(method: string, url: URL, body: string | undefined, token: Token, init: CallOptions) {
    if (token.audience === "mcp") {
      throw new TypeError(
        `${token.source} is for the management MCP (${new URL("/v1/mcp", url).href}); neo's REST API needs a ` +
          "credential of the api audience",
      );
    }
    const headers = new Headers(init.headers);
    if (body !== undefined) {
      headers.set("content-type", "application/json");
    }
    headers.set("authorization", `${token.scheme} ${token.value}`);
    const transport = { fetch: this.#fetch, timeoutMs: this.#timeoutMs, signal: init.signal };
    return exchange(transport, url, { method, headers, body });
  }
}

/** Checks an API path before anything is sent: a URL, or a path that could reach another host, is refused. */
function checkPath(path: string): string {
  const p = path.trim();
  if (p === "") {
    throw new TypeError("the API path is empty: give one such as /v1/access/current");
  }
  if (p.includes("://") || p.startsWith("//")) {
    throw new TypeError(
      `${JSON.stringify(p)} is a URL: give an API path such as /v1/access/current, and choose the server with host`,
    );
  }
  return p.startsWith("/") ? p : `/${p}`;
}

/** Joins a checked API path and its query to base. */
function resolve(base: URL, path: string, query: RawRequestInit["query"]): URL {
  const url = new URL(base.origin + path);
  if (url.origin !== base.origin || url.username !== "" || url.password !== "") {
    throw new TypeError(`API path ${JSON.stringify(path)} does not stay on ${base.host}`);
  }
  url.hash = "";
  for (const [key, value] of Object.entries(query ?? {})) {
    if (value === undefined || value === null) {
      continue;
    }
    for (const item of Array.isArray(value) ? value : [value]) {
      url.searchParams.append(key, String(item));
    }
  }
  return url;
}

/** Fills a path template's {name} parameters, each escaped as one path segment; . and .. would name another route. */
function fillPath(template: string, params: Record<string, string>): string {
  return template.replace(/\{([^}]+)\}/g, (_, name: string) => {
    const value = params[name];
    if (value === undefined || value === "") {
      throw new TypeError(`path parameter ${name} is missing`);
    }
    if (value === "." || value === "..") {
      throw new TypeError(`path parameter ${name}: ${JSON.stringify(value)} is not a valid ${name}`);
    }
    return encodeURIComponent(value);
  });
}
