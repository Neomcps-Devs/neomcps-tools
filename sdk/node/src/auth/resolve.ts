import { ENV_API_KEY, type Env } from "../env.js";
import { CliProfileProvider } from "./cliprofile.js";
import { ApiKeyProvider } from "./static.js";
import type { TokenProvider } from "./token.js";

/** The credential options of new Neo({...}); at most one of them is given. */
export interface CredentialOptions {
  /** A neo API key (neo_pat_... or neo_sa_...). */
  apiKey?: string | undefined;
  /** A provider: auth.loopback(), auth.device(), auth.staticToken(), auth.cliProfile(), or one of your own. */
  auth?: TokenProvider | undefined;
  /** A CLI profile by name: auth.cliProfile({ profile }). */
  profile?: string | undefined;
}

/**
 * Picks the credential exactly as spec/credentials.md orders it, the CLI's order too: the explicit option (apiKey,
 * auth or profile), else NEOMCPS_API_KEY (as it is: no OAuth, no profile, nothing stored), else the CLI's selected
 * profile. The first present wins and nothing later is read.
 */
export function resolveProvider(options: CredentialOptions, env: Env): TokenProvider {
  const given = (["apiKey", "auth", "profile"] as const).filter((name) => options[name] !== undefined);
  if (given.length > 1) {
    throw new TypeError(`pass one of apiKey, auth and profile, not ${given.join(" and ")}`);
  }
  if (options.auth !== undefined) {
    return options.auth;
  }
  if (options.apiKey !== undefined) {
    return new ApiKeyProvider(options.apiKey, "apiKey option");
  }
  if (options.profile !== undefined) {
    return new CliProfileProvider({ profile: options.profile });
  }
  const fromEnv = env[ENV_API_KEY];
  if (fromEnv !== undefined && fromEnv !== "") {
    return new ApiKeyProvider(fromEnv, ENV_API_KEY);
  }
  return new CliProfileProvider();
}
