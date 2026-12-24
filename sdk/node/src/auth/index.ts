// The `auth` namespace: the credential providers new Neo({ auth }) takes, and the token store of the SDK's own
// sign-ins.
import { type CliProfileOptions, CliProfileProvider } from "./cliprofile.js";
import { type DeviceOptions, DeviceProvider } from "./device.js";
import { type LoopbackOptions, LoopbackProvider } from "./loopback.js";
import { ApiKeyProvider, StaticTokenProvider } from "./static.js";
import type { TokenProvider } from "./token.js";

export type { CliProfileOptions } from "./cliprofile.js";
export type { DeviceOptions } from "./device.js";
export type { LoopbackOptions } from "./loopback.js";
export type { DeviceCode } from "./oauth.js";
export type { SignInOptions } from "./session.js";
export { memoryStore, type StoredTokens, type TokenStore } from "./store.js";
export {
  type Audience,
  bearerToken,
  type Token,
  type TokenContext,
  type TokenDetails,
  type TokenProvider,
} from "./token.js";

/** A neo API key (neo_pat_..., neo_sa_...), sent as it is. */
export function apiKey(key: string): TokenProvider {
  return new ApiKeyProvider(key, "auth.apiKey");
}

/** An OAuth access token (neo_oat_...) the application already holds, sent as it is until expiresAt. */
export function staticToken(token: string, options: { expiresAt?: Date } = {}): TokenProvider {
  return new StaticTokenProvider(token, options.expiresAt, "auth.staticToken");
}

/** The CLI's sign-in, through `neomcps auth token --json`: the default when no key is set. */
export function cliProfile(options: CliProfileOptions = {}): TokenProvider {
  return new CliProfileProvider(options);
}

/** A sign-in in the browser on this machine (authorization code, PKCE, loopback redirect). */
export function loopback(options: LoopbackOptions = {}): TokenProvider {
  return new LoopbackProvider(options);
}

/** A sign-in confirmed with a code on neo's /device page, for machines without a browser (neo's own client only). */
export function device(options: DeviceOptions = {}): TokenProvider {
  return new DeviceProvider(options);
}
