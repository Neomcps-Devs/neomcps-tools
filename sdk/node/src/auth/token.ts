/**
 * The credential the client sends. The client asks a TokenProvider for a Token before every request and never knows
 * where it came from: an API key, the CLI's sign-in, a sign-in the application ran itself (loopback, device) or a
 * token it holds. Providers that can renew a token (OAuth) do it inside getToken and implement refresh, so the client
 * can renew a token the server refused and retry once. This mirrors the CLI's auth.Provider and auth.Refresher.
 */
import type { Transport } from "../http.js";

/** A credential's audience: neo's REST API, or the management MCP at {host}/v1/mcp. */
export type Audience = "api" | "mcp";

/** One credential for one request. */
export interface Token {
  /** The Authorization scheme, "Bearer". */
  readonly scheme: string;
  /** The secret itself. Tokens made by bearerToken keep it out of console.log and JSON.stringify. */
  readonly value: string;
  /** When the token stops working; absent when it does not expire on a clock the client knows (API keys). */
  readonly expiresAt?: Date;
  /** Where the token came from, for messages: "NEOMCPS_API_KEY", "auth.loopback", `neomcps profile "acme"`. */
  readonly source: string;
  /** The origin that issued the token, when the provider knows it; the client sends it nowhere else. */
  readonly host?: string;
  /** The surface the token is for, when the provider knows it. */
  readonly audience?: Audience;
}

/** What the client tells a provider about the request it needs a token for. */
export interface TokenContext extends Transport {
  /**
   * The host the client was given (its host option, else NEOMCPS_HOST); undefined when neither is set, which lets the
   * CLI's sign-in name its own host and every other provider use https://app.neomcps.com.
   */
  readonly host: URL | undefined;
}

/** Supplies the token for the next request. */
export interface TokenProvider {
  getToken(context: TokenContext): Promise<Token>;
  /**
   * Replaces a token the server refused (OAuth: a refresh-token grant). After a 401 the client calls it once with
   * the rejected token and retries the request when the answer is another token. API keys cannot be renewed and
   * leave it out.
   */
  refresh?(rejected: Token, context: TokenContext): Promise<Token>;
  /** Ends the sign-in: revokes the grant at neo and forgets its tokens (sign-ins the SDK ran itself). */
  signOut?(context: TokenContext): Promise<void>;
}

/** A token is renewed when it has this little time left, as the CLI does (spec/credentials.md, "Refresh"). */
const EXPIRY_MARGIN_MS = 60_000;

/** Reports whether a token expiring at expiresAt is still good for more than EXPIRY_MARGIN_MS. */
export function isFresh(expiresAt: Date | undefined, now = Date.now()): boolean {
  return expiresAt === undefined || expiresAt.getTime() - now > EXPIRY_MARGIN_MS;
}

/** The symbol Node's util.inspect and Bun.inspect (console.log in both) call to print an object. */
export const INSPECT = Symbol.for("nodejs.util.inspect.custom");

/** The parts of a Token besides its value and source. */
export interface TokenDetails {
  expiresAt?: Date | undefined;
  host?: string | undefined;
  audience?: Audience | undefined;
}

/**
 * Makes a frozen bearer Token that never shows its secret: the value is not enumerable (JSON.stringify skips it), and
 * String(token), console.log, util.inspect and Bun.inspect print a redacted description.
 */
export function bearerToken(value: string, source: string, details: TokenDetails = {}): Token {
  const token: Record<string, unknown> = { scheme: "Bearer", source };
  for (const [key, v] of Object.entries(details)) {
    if (v !== undefined) {
      token[key] = v;
    }
  }
  const redacted = () => `Bearer token from ${source} (redacted)`;
  Object.defineProperty(token, "value", { value, enumerable: false });
  Object.defineProperty(token, "toString", { value: redacted, enumerable: false });
  Object.defineProperty(token, INSPECT, { value: redacted, enumerable: false });
  return Object.freeze(token) as unknown as Token;
}
