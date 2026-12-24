import { OAuthError } from "../errors.js";
import { DEFAULT_HOST } from "../host.js";
import { type AuthorizationServer, discover, postForm, requestToken, type TokenResponse } from "./oauth.js";
import { memoryStore, type StoredTokens, type TokenStore } from "./store.js";
import { type Audience, bearerToken, isFresh, type Token, type TokenContext, type TokenProvider } from "./token.js";

/** The options of every sign-in the SDK runs itself (auth.loopback, auth.device). */
export interface SignInOptions {
  /** The surface the grant is for: "api" (default), neo's REST API, or "mcp", the management MCP. */
  audience?: Audience;
  /**
   * The permission ids to ask for (scopes_supported in neo's metadata). Default none, which neo answers with its
   * read-only preset. The person chooses on neo's consent page, never more than these.
   */
  scopes?: readonly string[];
  /** An organization's slug to preselect on the consent page; the person may choose another. */
  org?: string;
  /** Where the tokens are kept; default a new memoryStore(). */
  store?: TokenStore;
  /**
   * This sign-in's key in store; default "<issuer> <client_id> <audience>". Give each sign-in its own when one store
   * holds several, such as one per organization.
   */
  key?: string;
}

/** A scope-token (RFC 6749 section 3.3): printable ASCII without spaces, quotes or backslashes. */
const SCOPE_TOKEN = /^[\x21\x23-\x5b\x5d-\x7e]+$/;

/** What a sign-in asks the authorization server for. */
export interface SignInRequest {
  clientId: string;
  /** The scopes, space-separated; undefined for neo's default. */
  scope: string | undefined;
  org: string | undefined;
}

/**
 * A grant the SDK signs in to itself and keeps fresh: tokens come from the store while the access token is valid
 * for more than a minute, are refreshed under the store's lock when it is not, and a sign-in runs when there are
 * none or the grant ended (invalid_grant: revoked, expired or a reused refresh token). Subclasses supply the
 * interactive part.
 */
export abstract class OAuthProvider implements TokenProvider {
  readonly #audience: Audience;
  readonly #scope: string | undefined;
  readonly #org: string | undefined;
  readonly #store: TokenStore;
  readonly #key: string | undefined;
  readonly #servers = new Map<string, Promise<AuthorizationServer>>();

  constructor(options: SignInOptions) {
    const audience = options.audience ?? "api";
    if (audience !== "api" && audience !== "mcp") {
      throw new TypeError(`audience is "api" or "mcp", not ${JSON.stringify(audience)}`);
    }
    for (const scope of options.scopes ?? []) {
      if (!SCOPE_TOKEN.test(scope)) {
        throw new TypeError(
          `scopes: ${JSON.stringify(scope)} is not a scope; give neo's permission ids, such as org.read`,
        );
      }
    }
    if (options.key === "") {
      throw new TypeError("key is empty");
    }
    this.#audience = audience;
    this.#scope = options.scopes?.length ? options.scopes.join(" ") : undefined;
    this.#org = options.org;
    this.#store = options.store ?? memoryStore();
    this.#key = options.key;
  }

  /** The label of this provider's tokens, for messages. */
  protected abstract readonly source: string;

  /** The client_id this sign-in uses with server. */
  protected abstract clientId(server: AuthorizationServer): string;

  /** The interactive part: the person approves the request, and the answer becomes the grant's first tokens. */
  protected abstract signIn(
    server: AuthorizationServer,
    request: SignInRequest,
    context: TokenContext,
  ): Promise<TokenResponse>;

  async getToken(context: TokenContext): Promise<Token> {
    const { server, key } = await this.#target(context);
    const stored = await this.#store.get(key);
    if (stored !== undefined && isFresh(new Date(stored.expires_at))) {
      return this.#token(server, stored);
    }
    return this.#store.lock(key, () => this.#renew(server, key, context, undefined));
  }

  async refresh(rejected: Token, context: TokenContext): Promise<Token> {
    const { server, key } = await this.#target(context);
    return this.#store.lock(key, () => this.#renew(server, key, context, rejected.value));
  }

  /**
   * Revokes the grant (RFC 7009, with the refresh token, which ends the whole grant) and forgets its tokens. Any
   * answer counts, since neo answers 200 for a grant that already ended; a network error keeps the tokens, and so
   * does a server without a revocation endpoint, so a grant is never forgotten while it still works.
   */
  async signOut(context: TokenContext): Promise<void> {
    const { server, key } = await this.#target(context);
    await this.#store.lock(key, async () => {
      const stored = await this.#store.get(key);
      if (stored === undefined) {
        return;
      }
      if (server.revocationEndpoint === undefined) {
        throw new Error(`${server.issuer} names no revocation endpoint: the sign-in is kept`);
      }
      await postForm(context, server.revocationEndpoint, {
        token: stored.refresh_token,
        token_type_hint: "refresh_token",
        client_id: this.clientId(server),
      });
      await this.#store.delete(key);
    });
  }

  /** Under the key's lock: the stored token when another caller already renewed it, else a refresh or a sign-in. */
  async #renew(server: AuthorizationServer, key: string, context: TokenContext, rejected: string | undefined) {
    const stored = await this.#store.get(key);
    if (stored !== undefined && stored.access_token !== rejected && isFresh(new Date(stored.expires_at))) {
      return this.#token(server, stored);
    }
    const clientId = this.clientId(server);
    let answer: TokenResponse | undefined;
    if (stored !== undefined) {
      try {
        answer = await requestToken(context, server, {
          grant_type: "refresh_token",
          refresh_token: stored.refresh_token,
          client_id: clientId,
        });
      } catch (err) {
        if (!(err instanceof OAuthError && err.error === "invalid_grant")) {
          throw err;
        }
        await this.#store.delete(key);
      }
    }
    answer ??= await this.signIn(server, { clientId, scope: this.#scope, org: this.#org }, context);
    await this.#store.set(key, answer.tokens);
    return this.#token(server, answer.tokens);
  }

  /** The authorization server for the client's host (discovered once per host) and this sign-in's store key. */
  async #target(context: TokenContext): Promise<{ server: AuthorizationServer; key: string }> {
    const host = context.host ?? new URL(DEFAULT_HOST);
    let pending = this.#servers.get(host.origin);
    if (pending === undefined) {
      pending = discover(context, host, this.#audience);
      this.#servers.set(host.origin, pending);
      pending.catch(() => this.#servers.delete(host.origin));
    }
    const server = await pending;
    return { server, key: this.#key ?? `${server.issuer} ${this.clientId(server)} ${this.#audience}` };
  }

  #token(server: AuthorizationServer, stored: StoredTokens): Token {
    return bearerToken(stored.access_token, this.source, {
      expiresAt: new Date(stored.expires_at),
      host: new URL(server.issuer).origin,
      audience: this.#audience,
    });
  }
}
