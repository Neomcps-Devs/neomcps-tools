// The SDK part of the live suite (`make live HOST=<app url>` at the repository root, cli/internal/live): the built
// package, loaded by its name as an application loads it, under Node (not bun) against a running neo.
//
//   node scripts/live.mjs --host <app url> [--cli <neomcps binary>] [--wait <seconds>] [--org <slug>]
//
// It checks auth.cliProfile (with --cli: the CLI's selected sign-in in XDG_CONFIG_HOME), auth.loopback with its
// default opener, auth.device, and auth.apiKey when NEOMCPS_API_KEY is set: access.current and domains.list with
// each, and that neo.signOut ends the SDK's own sign-ins (their access tokens answer 401 afterwards). Approvals work
// as for the CLI: the command NEOMCPS_BROWSER (else BROWSER) names opens the authorization page, and the device
// code's page; without one the person approves in the system's browser and opens the code's page.
//
// It prints a PASS, FAIL or SKIP line per check and WAIT lines while it waits for an approval, never a token or a
// key, and exits with status 1 when a check failed. Plain JavaScript, so every supported Node runs it as it is.
import { spawn } from "node:child_process";
import { parseArgs } from "node:util";

const USAGE = "usage: node scripts/live.mjs --host <app url> [--cli <neomcps>] [--wait <seconds>] [--org <slug>]";

let options;
try {
  options = parseArgs({
    options: {
      host: { type: "string" },
      cli: { type: "string" },
      wait: { type: "string", default: "300" },
      org: { type: "string" },
      help: { type: "boolean", default: false },
    },
  }).values;
} catch (err) {
  console.error(`${err.message}\n${USAGE}`);
  process.exit(2);
}

// The package as built in dist/, by its name (the package's own exports), and the opener's command parsing from the
// same build, so the device code goes to the browser command exactly as auth.loopback's sign-in page does.
let sdk;
let browser;
try {
  sdk = await import("@neomcps/sdk");
  browser = await import("../dist/esm/auth/browser.js");
} catch (err) {
  console.error(`The SDK is not built (${err.message}): run bun run build in sdk/node first.`);
  process.exit(2);
}
if (options.help) {
  console.log(USAGE);
  process.exit(0);
}
const waitSeconds = Number(options.wait);
if (!options.host || !Number.isInteger(waitSeconds) || waitSeconds <= 0) {
  console.error(USAGE);
  process.exit(2);
}

const { auth, Neo, parseHost } = sdk;
const host = parseHost(options.host).origin;
// The key is for auth.apiKey alone: no command started from here (a browser command, the CLI) inherits it.
const apiKey = (process.env.NEOMCPS_API_KEY ?? "").trim();
delete process.env.NEOMCPS_API_KEY;
const tokenPattern = /neo_(oat|ort|oac|odc|pat|sa)_[A-Za-z0-9_-]+/g;

// Ctrl-C or the suite's interrupt ends what is waiting; every sign-in made is still ended before the script exits.
const interrupted = new AbortController();
for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => interrupted.abort(new Error("the run was interrupted")));
}

let failed = 0;

function redact(text) {
  const shown = apiKey === "" ? text : text.replaceAll(apiKey, "[NEOMCPS_API_KEY]");
  return shown.replace(tokenPattern, "neo_$1_[redacted]");
}

function report(kind, name, detail) {
  const [first, ...rest] = redact(String(detail)).split("\n");
  process.stdout.write(`${kind.padEnd(4)}  ${name}: ${first}\n${rest.map((line) => `      ${line}\n`).join("")}`);
}

function describeError(err) {
  if (err?.name === "TimeoutError") {
    return `nobody approved within ${waitSeconds} seconds`;
  }
  const parts = [err?.message ?? String(err)];
  const cause = err?.cause;
  if (cause !== undefined && cause !== null) {
    parts.push(`cause ${[cause.code, cause.message].filter(Boolean).join(" ") || String(cause)}`);
  }
  for (const field of ["status", "reason", "error", "requestId"]) {
    if (err?.[field] !== undefined) {
      parts.push(`${field} ${err[field]}`);
    }
  }
  return parts.join("; ");
}

/** Runs one check: PASS with the detail it returns, FAIL with its error. */
async function check(name, fn) {
  if (interrupted.signal.aborted) {
    report("SKIP", name, "the run was interrupted");
    return false;
  }
  try {
    report("PASS", name, await fn());
    return true;
  } catch (err) {
    failed++;
    report("FAIL", name, describeError(err));
    return false;
  }
}

/** A signal for one request: the run's interrupt, and a minute. */
function requestSignal() {
  return AbortSignal.any([interrupted.signal, AbortSignal.timeout(60_000)]);
}

/** A signal for an approval: the run's interrupt, the wait, and extra (a browser command that failed). */
function approvalSignal(extra) {
  return AbortSignal.any([interrupted.signal, AbortSignal.timeout(waitSeconds * 1000), extra]);
}

/** Who opens the pages: the browser command, or the person. */
function approver() {
  try {
    const named = browser.browserCommand(process.env);
    return named === undefined ? "the system's browser" : `the command in ${named.from}`;
  } catch (err) {
    return `${err.message}: open the address printed below`;
  }
}

/**
 * Checks a credential's GET /v1/access/current: of origin (oauth, api_key), for the REST API, in one organization; a
 * sign-in acts as a person, has read-only access and was made by the client document named.
 */
function checkAccess(a, origin, clientDocument) {
  const problems = [];
  if (!a.id) problems.push("it has no id");
  if (a.origin !== origin) problems.push(`its origin is ${JSON.stringify(a.origin)}, not ${origin}`);
  if (a.audience !== "api") problems.push(`its audience is ${JSON.stringify(a.audience)}, not api`);
  if (!a.organization?.id || !a.organization.slug || !a.organization.name) {
    problems.push("it names no organization");
  } else if (origin === "oauth" && options.org !== undefined && a.organization.slug !== options.org) {
    problems.push(`it is for the organization ${a.organization.slug}, not ${options.org}, which the sign-in preselected`);
  }
  const scopes = a.scopes ?? [];
  if (scopes.length === 0) problems.push("it has no permissions");
  if (origin === "oauth") {
    const client = `${host}/oauth/clients/${clientDocument}`;
    if (!a.accountEmail) problems.push("it has no accountEmail");
    if (a.client?.id !== client || a.client?.kind !== "first_party") {
      problems.push(`its client is ${JSON.stringify(a.client)}, not neo's first-party ${client}`);
    }
    if (scopes.some((s) => !s.endsWith(".read"))) {
      problems.push(`the sign-in asked for read-only access and has ${scopes.join(", ")}`);
    }
  }
  if (problems.length > 0) {
    throw new Error(problems.join("; "));
  }
  const reach = a.allDomains ? "all domains" : `${(a.domains ?? []).filter((d) => d.available).length} domains`;
  const who = a.accountEmail || a.accountName || a.accountId;
  return `${a.organization.name} (${a.organization.slug}) as ${who}, ${reach}, permissions ${scopes.join(", ")}`;
}

/** Checks that every domain domains.list lists is one the credential reaches. */
function checkDomains(page, a) {
  const reach = (a.domains ?? []).filter((d) => d.available);
  const domains = page.domains ?? [];
  for (const d of domains) {
    if (!reach.some((r) => r.id === d.id || r.host?.toLowerCase() === d.host?.toLowerCase())) {
      throw new Error(`${d.host} (${d.id}) is not a domain access.current says the credential reaches`);
    }
  }
  return `${domains.length} domains, each one the credential reaches`;
}

/** neo's answer to GET /v1/access/current with token, outside the SDK. */
async function tokenStatus(token) {
  const res = await fetch(new URL("/v1/access/current", host), {
    headers: { authorization: `Bearer ${token}` },
    redirect: "manual",
    signal: AbortSignal.timeout(30_000),
  });
  await res.arrayBuffer();
  return res.status;
}

/**
 * Shows the person the device code: the page that fills it in goes to the browser command when the environment
 * names one, as auth.loopback's sign-in page does; otherwise the person is asked to open the page and enter the
 * code. A browser command that cannot start or fails ends the sign-in with its error (fail aborts).
 */
function handOff(name, fail) {
  return (code) => {
    let named;
    try {
      named = browser.browserCommand(process.env);
    } catch (err) {
      fail.abort(err);
      return;
    }
    if (named === undefined || code.verificationUriComplete === undefined) {
      report("WAIT", name, `open ${code.verificationUri} and enter the code ${code.userCode}, up to ${waitSeconds}s`);
      return;
    }
    const page = code.verificationUriComplete;
    report("WAIT", name, `approve the code in the browser (${named.from} opens ${page}), up to ${waitSeconds}s`);
    const [command, ...args] = named.words;
    const child = spawn(command, [...args, page], { stdio: ["ignore", 2, 2], windowsHide: true });
    child.once("error", (err) => fail.abort(new Error(`${named.from} could not be started: ${err.message}`)));
    child.once("exit", (status) => {
      if (status !== null && status !== 0) {
        fail.abort(new Error(`${named.from} exited with status ${status}`));
      }
    });
    child.unref();
  };
}

/**
 * One of the SDK's own sign-ins: it signs in (waiting for the approval), checks access.current and domains.list,
 * then signs out and checks that neo refuses the access token it had.
 */
async function signIn(name, provider, waiting) {
  const store = auth.memoryStore();
  const key = name;
  const fail = new AbortController();
  const neo = new Neo({ host, auth: provider({ store, key, org: options.org }, fail), env: {} });
  if (waiting !== undefined) {
    report("WAIT", name, waiting);
  }
  await check(name, async () => {
    const a = await neo.access.current({ signal: approvalSignal(fail.signal) });
    const detail = checkAccess(a, "oauth", "node-sdk.json");
    return `${detail}; ${checkDomains(await neo.domains.list({ signal: requestSignal() }), a)}`;
  });
  const stored = await store.get(key);
  if (stored === undefined) {
    report("SKIP", `${name} sign-out`, "there is no sign-in to end");
    return;
  }
  // Not tied to the run's interrupt: an interrupted run still ends what it made.
  await check(`${name} sign-out`, async () => {
    await neo.signOut({ signal: AbortSignal.timeout(60_000) }).catch((err) => {
      throw new Error(`${describeError(err)}: disconnect the sign-in in the app under Account, Integrations`);
    });
    if ((await store.get(key)) !== undefined) {
      throw new Error("signOut kept the tokens");
    }
    const status = await tokenStatus(stored.access_token);
    if (status !== 401) {
      throw new Error(`after signOut neo answers ${status} to the sign-in's access token, not 401`);
    }
    return "neo ended the grant: its access token answers 401";
  });
}

console.log(`sdk: @neomcps/sdk ${sdk.VERSION} from dist/, on Node ${process.versions.node}, against ${host}`);

if (options.cli === undefined) {
  report("SKIP", "sdk cliProfile", "there is no CLI sign-in to use (no --cli)");
} else {
  await check("sdk cliProfile", async () => {
    const neo = new Neo({ host, auth: auth.cliProfile({ command: options.cli }), env: {} });
    const a = await neo.access.current({ signal: requestSignal() });
    const detail = checkAccess(a, "oauth", "cli.json");
    return `${detail}; ${checkDomains(await neo.domains.list({ signal: requestSignal() }), a)}`;
  });
}

await signIn(
  "sdk loopback",
  (sdkOptions) => auth.loopback(sdkOptions),
  `approve the sign-in in the browser (${approver()}), up to ${waitSeconds}s`,
);
await signIn("sdk device", (sdkOptions, fail) => auth.device({ ...sdkOptions, onCode: handOff("sdk device", fail) }));

if (apiKey === "") {
  report("SKIP", "sdk apiKey", "NEOMCPS_API_KEY is not set");
} else {
  await check("sdk apiKey", async () => {
    const neo = new Neo({ host, auth: auth.apiKey(apiKey), env: {} });
    const a = await neo.access.current({ signal: requestSignal() });
    const detail = checkAccess(a, "api_key");
    const domains = checkDomains(await neo.domains.list({ signal: requestSignal() }), a);
    // A key is revoked in the app: the SDK has nothing to sign out of.
    const refused = await neo.signOut().then(
      () => false,
      (err) => err instanceof TypeError,
    );
    if (!refused) {
      throw new Error("signOut did not refuse an API key");
    }
    return `${detail}; ${domains}; nothing to sign out`;
  });
}

process.exitCode = failed > 0 ? 1 : 0;
