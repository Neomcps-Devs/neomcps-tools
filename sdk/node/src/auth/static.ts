// Credentials the SDK sends as they are: neo API keys, and OAuth access tokens the application already holds.
import { bearerToken, INSPECT, type Token, type TokenProvider } from "./token.js";

/** The shapes of a neo API key: a personal access token or a service-account key. */
const PERSONAL_KEY_PREFIX = "neo_pat_";
const SERVICE_KEY_PREFIX = "neo_sa_";
/** An OAuth access token; the refresh token, code and device code (neo_ort_, neo_oac_, neo_odc_) are never bearers. */
const ACCESS_TOKEN_PREFIX = "neo_oat_";
const MAX_CREDENTIAL_LENGTH = 128;

/**
 * Checks a credential copied from somewhere: surrounding spaces are trimmed, then it must start with one of prefixes
 * and be one line. source names where it came from, for messages; the value itself is never part of an error.
 */
function checkCredential(value: string, source: string, prefixes: readonly string[], what: string, hint: string) {
  const trimmed = value.trim();
  if (!prefixes.some((p) => trimmed.startsWith(p))) {
    throw new TypeError(`${source} is not ${what}: ${hint}`);
  }
  if (trimmed.length > MAX_CREDENTIAL_LENGTH || /[\s\p{Cc}]/u.test(trimmed)) {
    throw new TypeError(`${source} is not ${what}: check that it was copied whole, on one line`);
  }
  return trimmed;
}

/** The provider of a neo API key (neo_pat_..., neo_sa_...). A key cannot be renewed; neo answers 401 once it ends. */
export class ApiKeyProvider implements TokenProvider {
  readonly #token: Token;

  constructor(key: string, source: string) {
    const hint = `keys start with ${PERSONAL_KEY_PREFIX} (personal) or ${SERVICE_KEY_PREFIX} (service account)`;
    const value = checkCredential(key, source, [PERSONAL_KEY_PREFIX, SERVICE_KEY_PREFIX], "a neo API key", hint);
    this.#token = bearerToken(value, source);
  }

  getToken(): Promise<Token> {
    return Promise.resolve(this.#token);
  }

  /** Keeps console.log of the provider from printing the key. */
  [INSPECT](): string {
    return `ApiKeyProvider { source: ${JSON.stringify(this.#token.source)} }`;
  }
}

/**
 * The provider of an OAuth access token the application already holds (neo_oat_...), sent as it is until it
 * expires. It cannot be renewed: a sign-in the SDK keeps fresh is auth.loopback or auth.device.
 */
export class StaticTokenProvider implements TokenProvider {
  readonly #token: Token;

  constructor(token: string, expiresAt: Date | undefined, source: string) {
    const hint = `access tokens start with ${ACCESS_TOKEN_PREFIX}; API keys go in apiKey`;
    const value = checkCredential(token, source, [ACCESS_TOKEN_PREFIX], "a neo access token", hint);
    if (expiresAt !== undefined && Number.isNaN(expiresAt.getTime())) {
      throw new TypeError(`${source}: expiresAt is not a valid date`);
    }
    this.#token = bearerToken(value, source, { expiresAt });
  }

  getToken(): Promise<Token> {
    const expiresAt = this.#token.expiresAt;
    if (expiresAt !== undefined && expiresAt.getTime() <= Date.now()) {
      return Promise.reject(new Error(`${this.#token.source}: the access token expired at ${expiresAt.toISOString()}`));
    }
    return Promise.resolve(this.#token);
  }

  [INSPECT](): string {
    return `StaticTokenProvider { source: ${JSON.stringify(this.#token.source)} }`;
  }
}
