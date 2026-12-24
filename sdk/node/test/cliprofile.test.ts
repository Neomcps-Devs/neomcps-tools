// The default credential: the CLI's sign-in through `neomcps auth token --json`, run as a fake CLI script.
import { afterAll, afterEach, beforeEach, describe, expect, test } from "bun:test";
import { chmodSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { CliProfileProvider } from "../src/auth/cliprofile.js";
import { resolveProvider } from "../src/auth/resolve.js";
import { auth, Neo, NeoError, NoCredentialsError } from "../src/index.js";
import { DOMAINS, FakeNeo, ORG } from "./fakeneo.js";

const dir = mkdtempSync(join(tmpdir(), "neomcps-sdk-test-"));
let scripts = 0;

afterAll(() => {
  rmSync(dir, { recursive: true, force: true });
});

interface Run {
  args: string[];
  apiKey: string | null;
  host: string | null;
}

/**
 * Writes an executable neomcps that records each run and answers with the next of answers (the last one repeats):
 * stdout, an exit status and stderr.
 */
function fakeCli(...answers: Array<{ stdout?: unknown; status?: number; stderr?: string }>) {
  const n = ++scripts;
  const command = join(dir, `neomcps-${n}`);
  const log = join(dir, `runs-${n}.jsonl`);
  writeFileSync(log, "");
  writeFileSync(
    command,
    `#!${process.execPath}
const fs = require("node:fs");
const answers = ${JSON.stringify(answers)};
const runs = fs.readFileSync(${JSON.stringify(log)}, "utf8").split("\\n").filter(Boolean).length;
fs.appendFileSync(${JSON.stringify(log)}, JSON.stringify({
  args: process.argv.slice(2),
  apiKey: process.env.NEOMCPS_API_KEY ?? null,
  host: process.env.NEOMCPS_HOST ?? null,
}) + "\\n");
const answer = answers[Math.min(runs, answers.length - 1)];
const out = typeof answer.stdout === "string" ? answer.stdout : JSON.stringify(answer.stdout);
process.stdout.write(answer.stdout === undefined ? "" : out);
process.stderr.write(answer.stderr ?? "");
process.exit(answer.status ?? 0);
`,
  );
  chmodSync(command, 0o755);
  const runs = (): Run[] =>
    readFileSync(log, "utf8")
      .split("\n")
      .filter(Boolean)
      .map((line) => JSON.parse(line) as Run);
  return { command, runs };
}

let fake: FakeNeo;

beforeEach(() => {
  fake = new FakeNeo();
});

afterEach(() => {
  fake.stop();
});

/** What `neomcps auth token --json` prints for a sign-in on the fake, with a token the fake accepts. */
function signIn(value: string, expiresInSeconds = 3600, extra: Record<string, unknown> = {}) {
  fake.bearers.set(value, { id: "g1", clientId: "cli", audience: "api", scope: "org.read", revoked: false });
  return {
    access_token: value,
    token_type: "Bearer",
    expires_at: new Date(Date.now() + expiresInSeconds * 1000).toISOString(),
    host: fake.origin,
    profile: `wrenslot@${new URL(fake.origin).host}`,
    org_id: ORG.id,
    org_slug: ORG.slug,
    audience: "api",
    scope: "org.read",
    ...extra,
  };
}

describe("cliProfile", () => {
  test("the profile's host is used, and the first answer pins the profile and host", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1", 30) }, { stdout: signIn("neo_oat_cli2") });
    const neo = new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} });

    expect((await neo.access.current()).organization).toEqual(ORG);
    expect((await neo.domains.list()).domains).toEqual(DOMAINS);
    await neo.domains.list();

    const profile = `wrenslot@${new URL(fake.origin).host}`;
    expect(cli.runs().map((r) => r.args)).toEqual([
      ["auth", "token", "--json"],
      ["auth", "token", "--json", "--profile", profile, "--host", fake.origin],
    ]);
    expect(fake.seen.map((s) => s.authorization)).toEqual([
      "Bearer neo_oat_cli1",
      "Bearer neo_oat_cli2",
      "Bearer neo_oat_cli2",
    ]);
  });

  test("an explicit host and profile go to the CLI", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1") });
    const neo = new Neo({ host: fake.origin, auth: auth.cliProfile({ command: cli.command, profile: "wrenslot" }) });
    await neo.access.current();
    expect(cli.runs()[0]!.args).toEqual(["auth", "token", "--json", "--profile", "wrenslot", "--host", fake.origin]);
  });

  test("the CLI runs without NEOMCPS_API_KEY and NEOMCPS_HOST", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1") });
    const saved = { key: process.env.NEOMCPS_API_KEY, host: process.env.NEOMCPS_HOST };
    process.env.NEOMCPS_API_KEY = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc";
    process.env.NEOMCPS_HOST = "https://app.fernstat.test";
    try {
      await new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} }).access.current();
    } finally {
      for (const [name, value] of [
        ["NEOMCPS_API_KEY", saved.key],
        ["NEOMCPS_HOST", saved.host],
      ] as const) {
        if (value === undefined) {
          delete process.env[name];
        } else {
          process.env[name] = value;
        }
      }
    }
    expect(cli.runs()[0]).toMatchObject({ apiKey: null, host: null });
  });

  test("concurrent calls share one run; a fresh token is reused", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1") });
    const neo = new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} });
    await Promise.all([neo.access.current(), neo.raw("GET", "/v1/access/current"), neo.domains.list()]);
    await neo.domains.list();
    expect(cli.runs()).toHaveLength(1);
  });

  test("after a 401 the CLI is asked again; the same token is not sent twice", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1") }, { stdout: signIn("neo_oat_cli2") });
    const neo = new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} });
    await neo.access.current();
    fake.bearers.delete("neo_oat_cli1");
    expect((await neo.domains.list()).domains).toEqual(DOMAINS);
    expect(cli.runs()).toHaveLength(2);

    const stale = fakeCli({ stdout: signIn("neo_oat_cli3") });
    const again = new Neo({ auth: auth.cliProfile({ command: stale.command }), env: {} });
    await again.access.current();
    fake.bearers.delete("neo_oat_cli3");
    const err = (await again.domains.list().catch((e: unknown) => e)) as NeoError;
    expect(err).toBeInstanceOf(NeoError);
    expect(err.status).toBe(401);
    expect(err.requestId).toBe("req-401");
    expect(err.credentialSource).toBe(`neomcps profile "wrenslot@${new URL(fake.origin).host}"`);
    expect(stale.runs()).toHaveLength(2);
    expect(
      fake.calls(`/v1/orgs/${ORG.id}/workspaces`).filter((c) => c.authorization === "Bearer neo_oat_cli3"),
    ).toHaveLength(1);
  });

  test("no sign-in (exit status 4) and no CLI are NoCredentialsError, with the CLI's advice", async () => {
    const none = fakeCli({ status: 4, stderr: "no credentials\n" });
    const e = await new Neo({ auth: auth.cliProfile({ command: none.command }), env: {} }).access
      .current()
      .catch((x) => x);
    expect(e).toBeInstanceOf(NoCredentialsError);
    expect((e as Error).message).toBe("no credentials: run `neomcps login`, or set NEOMCPS_API_KEY to a neo API key");

    // When the CLI knows more (the sign-in ended, or the profile is on another host), its advice is kept.
    const ended = fakeCli({
      status: 4,
      stderr:
        "neomcps: the sign-in wrenslot has ended (disconnected, expired or revoked): run `neomcps login --org wrenslot`\n",
    });
    const why = await new Neo({ auth: auth.cliProfile({ command: ended.command }), env: {} }).access
      .current()
      .catch((x) => x);
    expect(why).toBeInstanceOf(NoCredentialsError);
    expect((why as Error).message).toBe(
      "no credentials: the sign-in wrenslot has ended (disconnected, expired or revoked): run " +
        "`neomcps login --org wrenslot`",
    );
    const generic = fakeCli({
      status: 4,
      stderr:
        "neomcps: no credentials for https://app.neomcps.com: run `neomcps login`, or set NEOMCPS_API_KEY to a neo " +
        "API key\n",
    });
    const same = await new Neo({ auth: auth.cliProfile({ command: generic.command }), env: {} }).access
      .current()
      .catch((x) => x);
    expect((same as Error).message).toBe(
      "no credentials: run `neomcps login`, or set NEOMCPS_API_KEY to a neo API key",
    );

    const missing = join(dir, "not-installed");
    const neo = new Neo({ host: fake.origin, auth: auth.cliProfile({ command: missing }), env: {} });
    const m = await neo.access.current().catch((x: unknown) => x);
    expect(m).toBeInstanceOf(NoCredentialsError);
    expect((m as Error).message).toContain(`no credentials for ${fake.origin}`);
    expect((m as Error).message).toContain("brew install neomcps-devs/tap/neomcps");
    expect(fake.seen).toHaveLength(0);
  });

  test("a failing CLI and an answer the SDK cannot use are errors", async () => {
    const failing = fakeCli({ status: 1, stderr: "the keychain is locked\nmore detail\n" });
    const neo = new Neo({ auth: auth.cliProfile({ command: failing.command }), env: {} });
    await expect(neo.access.current()).rejects.toThrow(
      "auth token --json` failed (exit status 1): the keychain is locked",
    );

    const answers: Array<[unknown, string]> = [
      ["not json", "it is not JSON"],
      [{ ...signIn("neo_oat_x"), access_token: "" }, "no access_token"],
      [{ ...signIn("neo_oat_x"), token_type: "mac" }, "not a bearer token"],
      [{ ...signIn("neo_oat_x"), expires_at: "soon" }, "no expires_at"],
      [{ ...signIn("neo_oat_x"), host: "http://app.fernstat.test" }, `host "http://app.fernstat.test": use https`],
    ];
    for (const [stdout, why] of answers) {
      const cli = fakeCli({ stdout });
      const c = new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} });
      await expect(c.access.current()).rejects.toThrow(`printed an answer the SDK cannot use: ${why}`);
    }
  });

  test("a sign-in of another host than the client's is never sent", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1", 3600, { host: "https://app.fernstat.test" }) });
    const neo = new Neo({ host: fake.origin, auth: auth.cliProfile({ command: cli.command }), env: {} });
    await expect(neo.access.current()).rejects.toThrow(`was issued by https://app.fernstat.test, not ${fake.origin}`);
    expect(fake.seen).toHaveLength(0);
  });

  test("the CLI's sign-in is for the REST API, not neo.mcp", async () => {
    const cli = fakeCli({ stdout: signIn("neo_oat_cli1") });
    const neo = new Neo({ auth: auth.cliProfile({ command: cli.command }), env: {} });
    await expect(neo.mcp.headers()).rejects.toThrow("is for neo's REST API");
  });

  test("an empty profile or command is refused", () => {
    expect(() => auth.cliProfile({ profile: " " })).toThrow(TypeError);
    expect(() => auth.cliProfile({ command: "" })).toThrow(TypeError);
  });

  test("it is the default when no key is set", () => {
    expect(resolveProvider({}, {})).toBeInstanceOf(CliProfileProvider);
  });
});
