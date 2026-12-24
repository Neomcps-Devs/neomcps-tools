import { type ExecFileException, execFile } from "node:child_process";
import { ENV_API_KEY, ENV_HOST } from "../env.js";
import { isRecord, NoCredentialsError } from "../errors.js";
import { parseHost } from "../host.js";
import {
  type Audience,
  bearerToken,
  INSPECT,
  isFresh,
  type Token,
  type TokenContext,
  type TokenProvider,
} from "./token.js";

export interface CliProfileOptions {
  /** The profile to use (`neomcps org list` names them); default the CLI's selected profile. */
  profile?: string;
  /** The neomcps command; default "neomcps", found on PATH. */
  command?: string;
}

/** The CLI's exit status when it finds no credential. */
const EXIT_NO_CREDENTIALS = 4;
/** More than `neomcps auth token --json` ever prints. */
const MAX_OUTPUT_BYTES = 64 * 1024;

/**
 * The CLI's sign-in (`neomcps login`), the default when no key is set. Refresh tokens rotate and the CLI refreshes
 * under its own lock, so the SDK never reads or refreshes the CLI's tokens: it runs `neomcps auth token --json`,
 * which prints an access token valid for at least a minute, and runs it again when that token is about to expire or
 * neo refused it (spec/credentials.md, "Refresh has one owner"). The first answer pins the profile and its host, so
 * `neomcps org use` in another shell never moves a running client to another organization.
 */
export class CliProfileProvider implements TokenProvider {
  readonly #command: string;
  #profile: string | undefined;
  #host: string | undefined;
  #token: Token | undefined;
  #running: Promise<Token> | undefined;

  constructor(options: CliProfileOptions = {}) {
    if (options.profile !== undefined && options.profile.trim() === "") {
      throw new TypeError("profile is empty: give a profile name from `neomcps org list`");
    }
    if (options.command !== undefined && options.command.trim() === "") {
      throw new TypeError("command is empty: give the neomcps command or its path");
    }
    this.#profile = options.profile;
    this.#command = options.command ?? "neomcps";
  }

  getToken(context: TokenContext): Promise<Token> {
    const token = this.#token;
    return token !== undefined && isFresh(token.expiresAt) ? Promise.resolve(token) : this.#run(context);
  }

  refresh(rejected: Token, context: TokenContext): Promise<Token> {
    const token = this.#token;
    if (token !== undefined && token.value !== rejected.value && isFresh(token.expiresAt)) {
      return Promise.resolve(token);
    }
    return this.#run(context);
  }

  /** One run at a time: concurrent callers share it. */
  #run(context: TokenContext): Promise<Token> {
    this.#running ??= this.#ask(context).finally(() => {
      this.#running = undefined;
    });
    return this.#running;
  }

  async #ask(context: TokenContext): Promise<Token> {
    const host = context.host?.origin ?? this.#host;
    const args = ["auth", "token", "--json"];
    if (this.#profile !== undefined) {
      args.push("--profile", this.#profile);
    }
    if (host !== undefined) {
      args.push("--host", host);
    }
    const answer = readCliToken(await run(this.#command, args, context, host), this.#command);
    this.#profile = answer.profile;
    this.#host = answer.host;
    this.#token = bearerToken(answer.accessToken, `neomcps profile ${JSON.stringify(answer.profile)}`, {
      expiresAt: answer.expiresAt,
      host: answer.host,
      audience: answer.audience,
    });
    return this.#token;
  }

  [INSPECT](): string {
    return `CliProfileProvider { profile: ${JSON.stringify(this.#profile ?? "(selected)")} }`;
  }
}

/**
 * Runs the CLI with the environment of this process minus NEOMCPS_API_KEY and NEOMCPS_HOST: the SDK asked for the
 * CLI's sign-in, and names the host itself with --host when it has one.
 */
function run(command: string, args: string[], context: TokenContext, host: string | undefined): Promise<string> {
  const env = { ...process.env };
  delete env[ENV_API_KEY];
  delete env[ENV_HOST];
  const what = `\`${command} ${args.slice(0, 3).join(" ")}\``;
  return new Promise((resolve, reject) => {
    const options = {
      env,
      encoding: "utf8" as const,
      timeout: context.timeoutMs,
      maxBuffer: MAX_OUTPUT_BYTES,
      windowsHide: true,
      ...(context.signal ? { signal: context.signal } : {}),
    };
    execFile(command, args, options, (err: ExecFileException | null, stdout: string, stderr: string) => {
      if (err === null) {
        resolve(stdout);
      } else if (err.code === "ENOENT") {
        const detail =
          `the ${command} command was not found: install the CLI with \`brew install neomcps-devs/tap/neomcps\` and ` +
          `run \`neomcps login\`, or set ${ENV_API_KEY} to a neo API key`;
        reject(new NoCredentialsError(host, detail));
      } else if (err.code === EXIT_NO_CREDENTIALS) {
        reject(new NoCredentialsError(host, cliDetail(stderr)));
      } else if (err.name === "AbortError") {
        reject(context.signal?.reason ?? err);
      } else if (err.killed) {
        reject(new Error(`${what} did not answer within ${context.timeoutMs} ms`));
      } else {
        const status = typeof err.code === "number" ? ` (exit status ${err.code})` : "";
        const said = stderr.trim().split("\n")[0]?.slice(0, 300) || err.message;
        reject(new Error(`${what} failed${status}: ${said}`));
      }
    });
  });
}

/**
 * Why the CLI found no credential, from the first line it wrote (`neomcps: no credentials for <host>: <detail>`, or
 * `neomcps: the sign-in acme has ended ...: run ...`), without what NoCredentialsError says itself; undefined when it
 * adds nothing to the advice.
 */
function cliDetail(stderr: string): string | undefined {
  const line = (stderr.trim().split("\n")[0] ?? "").replace(/^neomcps: /, "");
  const detail = line.replace(/^no credentials(?: for \S+)?(?:: |$)/, "");
  return detail === "" ? undefined : detail.slice(0, 300);
}

/** What `neomcps auth token --json` prints (spec/credentials.md), as the SDK uses it. */
interface CliToken {
  accessToken: string;
  expiresAt: Date;
  /** The profile's host, an origin. */
  host: string;
  profile: string;
  audience: Audience | undefined;
}

function readCliToken(stdout: string, command: string): CliToken {
  const invalid = (why: string) =>
    new Error(`\`${command} auth token --json\` printed an answer the SDK cannot use: ${why}`);
  let body: unknown;
  try {
    body = JSON.parse(stdout);
  } catch {
    throw invalid("it is not JSON");
  }
  if (!isRecord(body)) {
    throw invalid("it is not a JSON object");
  }
  const { access_token, token_type, expires_at, host, profile, audience } = body;
  if (typeof access_token !== "string" || access_token === "" || /\s/.test(access_token)) {
    throw invalid("no access_token");
  }
  if (typeof token_type !== "string" || token_type.toLowerCase() !== "bearer") {
    throw invalid("not a bearer token");
  }
  const expiresAt = typeof expires_at === "string" ? new Date(expires_at) : undefined;
  if (expiresAt === undefined || Number.isNaN(expiresAt.getTime())) {
    throw invalid("no expires_at");
  }
  if (typeof profile !== "string" || profile === "") {
    throw invalid("no profile");
  }
  let origin: string;
  try {
    origin = parseHost(typeof host === "string" ? host : "").origin;
  } catch (err) {
    throw invalid((err as Error).message);
  }
  return {
    accessToken: access_token,
    expiresAt,
    host: origin,
    profile,
    audience: audience === "api" || audience === "mcp" ? audience : undefined,
  };
}
