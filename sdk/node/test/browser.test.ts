// The default opener of auth.loopback: NEOMCPS_BROWSER, else BROWSER, else the system's browser.
import { afterAll, afterEach, beforeEach, describe, expect, spyOn, test } from "bun:test";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { browserCommand, splitWords } from "../src/auth/browser.js";
import { auth, Neo } from "../src/index.js";
import { FakeNeo, ORG } from "./fakeneo.js";

// A directory with a space in its name, so the commands below need their quotes.
const dir = mkdtempSync(join(tmpdir(), "neomcps sdk browser "));
let scripts = 0;

afterAll(() => {
  rmSync(dir, { recursive: true, force: true });
});

/** A shell word for path: single quotes, with any single quote in it written '\''. */
function quote(path: string): string {
  return `'${path.replaceAll("'", `'\\''`)}'`;
}

/**
 * Writes a browser command: it records its arguments, then either follows the last one (the authorization URL, which
 * the fake neo approves at once) to the sign-in's listener, or exits with status 3.
 */
function browserScript(mode: "approve" | "fail") {
  const n = ++scripts;
  const command = join(dir, `browser-${n}`);
  const log = join(dir, `args-${n}.json`);
  writeFileSync(
    command,
    `#!${process.execPath}
const fs = require("node:fs");
const args = process.argv.slice(2);
fs.writeFileSync(${JSON.stringify(log)}, JSON.stringify(args));
if (${JSON.stringify(mode)} === "fail") process.exit(3);
(async () => {
  const res = await fetch(args[args.length - 1], { redirect: "manual" });
  const done = await fetch(res.headers.get("location"));
  process.exit(done.ok ? 0 : 2);
})();
`,
  );
  chmodSync(command, 0o755);
  const args = (): string[] | undefined =>
    existsSync(log) ? (JSON.parse(readFileSync(log, "utf8")) as string[]) : undefined;
  return { command, args };
}

describe("splitWords", () => {
  test.each([
    ["", []],
    ["  \t\n", []],
    ["firefox", ["firefox"]],
    ["  open  -a\tSafari ", ["open", "-a", "Safari"]],
    ['open -a "Google Chrome"', ["open", "-a", "Google Chrome"]],
    ["'/Applications/Wrenslot Browser.app/run' --new-window", ["/Applications/Wrenslot Browser.app/run", "--new-window"]],
    ["wrenslot\\ browser", ["wrenslot browser"]],
    ['"say \\"hi\\" \\\\ there"', ['say "hi" \\ there']],
    ["'it'\\''s'", ["it's"]],
    ["a\"b\"'c'd", ["abcd"]],
    ["a '' b", ["a", "", "b"]],
    ["'$HOME' \"$(date)\" ~", ["$HOME", "$(date)", "~"]],
    ["browse # the rest is a comment\nnext", ["browse", "next"]],
    ["a#b", ["a#b"]],
  ] as const)("%j", (input, want) => {
    expect(splitWords(input)).toEqual([...want]);
  });

  test.each([
    ['open "Google Chrome', "a quote is not closed"],
    ["open 'Safari", "a quote is not closed"],
    ["open \\", "it ends with a backslash"],
  ])("%j is refused", (input, message) => {
    expect(() => splitWords(input)).toThrow(message);
  });
});

describe("browserCommand", () => {
  test("NEOMCPS_BROWSER, else BROWSER, else none", () => {
    expect(browserCommand({})).toBeUndefined();
    expect(browserCommand({ BROWSER: "firefox --new-tab" })).toEqual({
      words: ["firefox", "--new-tab"],
      from: "BROWSER",
    });
    expect(browserCommand({ NEOMCPS_BROWSER: "wrenslot-approve", BROWSER: "firefox" })).toEqual({
      words: ["wrenslot-approve"],
      from: "NEOMCPS_BROWSER",
    });
    expect(browserCommand({ NEOMCPS_BROWSER: "  ", BROWSER: "firefox" })).toEqual({
      words: ["firefox"],
      from: "BROWSER",
    });
    expect(() => browserCommand({ NEOMCPS_BROWSER: 'open "Google Chrome', BROWSER: "firefox" })).toThrow(
      "NEOMCPS_BROWSER: a quote is not closed",
    );
  });
});

describe("auth.loopback's default opener", () => {
  let fake: FakeNeo;
  let saved: Record<string, string | undefined>;
  let written: string[];
  let stderr: ReturnType<typeof spyOn>;

  beforeEach(() => {
    fake = new FakeNeo();
    saved = { NEOMCPS_BROWSER: process.env.NEOMCPS_BROWSER, BROWSER: process.env.BROWSER };
    written = [];
    stderr = spyOn(process.stderr, "write").mockImplementation((chunk: string | Uint8Array) => {
      written.push(String(chunk));
      return true;
    });
  });

  afterEach(() => {
    stderr.mockRestore();
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) {
        delete process.env[key];
      } else {
        process.env[key] = value;
      }
    }
    fake.stop();
  });

  /** Waits until standard error has a line containing text. */
  async function said(text: string): Promise<void> {
    for (let i = 0; i < 100 && !written.join("").includes(text); i++) {
      await Bun.sleep(50);
    }
    expect(written.join("")).toContain(text);
  }

  test("runs NEOMCPS_BROWSER with the address as its last argument", async () => {
    const b = browserScript("approve");
    process.env.NEOMCPS_BROWSER = `${quote(b.command)} --new-window`;
    process.env.BROWSER = "/nonexistent/pedalbrook-browser";
    const neo = new Neo({ host: fake.origin, auth: auth.loopback(), env: {} });

    const me = await neo.access.current({ signal: AbortSignal.timeout(10_000) });
    expect(me.organization).toEqual(ORG);
    const [authorize] = fake.calls("/oauth/authorize");
    const url = new URL(`${fake.origin}/oauth/authorize`);
    for (const [key, value] of Object.entries(authorize!.params)) {
      url.searchParams.set(key, value);
    }
    expect(b.args()).toEqual(["--new-window", url.href]);
    expect(written.join("")).toBe(`Opening a browser to sign in to neo. If it does not open, go to:\n${url.href}\n`);
  });

  test("runs BROWSER when NEOMCPS_BROWSER is not set", async () => {
    const b = browserScript("approve");
    delete process.env.NEOMCPS_BROWSER;
    process.env.BROWSER = quote(b.command);
    const neo = new Neo({ host: fake.origin, auth: auth.loopback(), env: {} });
    await neo.access.current({ signal: AbortSignal.timeout(10_000) });
    expect(b.args()).toHaveLength(1);
  });

  test.each([
    ["exits with an error", "fail", "NEOMCPS_BROWSER exited with status 3: open the address above."],
    // The error's own words are the runtime's (Node: "spawn ... ENOENT").
    ["cannot start", "/nonexistent/wrenslot-browser", "NEOMCPS_BROWSER could not be started ("],
    ["cannot be split", 'open "Google Chrome', "NEOMCPS_BROWSER: a quote is not closed: open the address above."],
  ])("says so when the command %s, and keeps waiting", async (_, value, message) => {
    process.env.NEOMCPS_BROWSER = value === "fail" ? quote(browserScript("fail").command) : value;
    const stop = new AbortController();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback(), env: {} });
    const signedIn = neo.access.current({ signal: stop.signal });
    await said(message);
    stop.abort(new Error("the person did not open the address"));
    await expect(signedIn).rejects.toThrow("the person did not open the address");
    expect(fake.calls("/oauth/token")).toHaveLength(0);
  });
});
