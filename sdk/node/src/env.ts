/** The environment variable holding a neo API key (spec/credentials.md, "Precedence"). */
export const ENV_API_KEY = "NEOMCPS_API_KEY";

/** The environment variable naming neo's host (the host option wins over it). */
export const ENV_HOST = "NEOMCPS_HOST";

/** The environment the client reads (process.env in Node). */
export type Env = Readonly<Record<string, string | undefined>>;
