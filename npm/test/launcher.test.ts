// Runs bin/neomcps.js in node, as npm installs it, with a shell script in place of the platform's binary.
import { afterAll, beforeAll, describe, expect, test } from "bun:test";
import { spawn, spawnSync } from "node:child_process";
import { chmodSync, cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { binaryName, packageName, PLATFORMS } from "../cli/lib/platforms.js";

const SOURCE = fileURLToPath(new URL("../cli", import.meta.url));

// The stand-in binary: each first argument exercises one thing the launcher must pass through. It ends itself by a
// signal through node, which dies by SIGINT reliably; sh may treat its own SIGINT as handled and exit 0.
const FAKE = `#!/bin/sh
case "$1" in
  args) shift; for a in "$@"; do printf '[%s]\\n' "$a"; done ;;
  exit) exit "$2" ;;
  signal) exec node -e 'process.kill(process.pid, process.argv[1])' "SIG$2" ;;
  stdin) cat ;;
  env) printf '%s\\n' "$NEOMCPS_HOST" ;;
  wait) trap 'echo "got $2"; exit 42' "$2"; echo "ready $$"; while :; do sleep 0.05; done ;;
esac
`;

const [os = "", cpu = ""] = spawnSync("node", ["-p", "`${process.platform} ${process.arch}`"], { encoding: "utf8" })
  .stdout.trim()
  .split(" ");
const platform = PLATFORMS.find((p) => p.os === os && p.cpu === cpu);

let root = "";

/** A project with @neomcps/cli installed, and its platform package unless platformPackage is false. */
function project(name: string, platformPackage: "fake" | "not executable" | false): string {
  const dir = join(root, name);
  cpSync(SOURCE, join(dir, "node_modules", "@neomcps", "cli"), { recursive: true });
  if (platform !== undefined && platformPackage !== false) {
    const pkg = join(dir, "node_modules", ...packageName(platform).split("/"));
    mkdirSync(join(pkg, "bin"), { recursive: true });
    writeFileSync(join(pkg, "package.json"), `${JSON.stringify({ name: packageName(platform), version: "0.0.0" })}\n`);
    writeFileSync(join(pkg, "bin", binaryName(os)), FAKE);
    chmodSync(join(pkg, "bin", binaryName(os)), platformPackage === "fake" ? 0o755 : 0o644);
  }
  return join(dir, "node_modules", "@neomcps", "cli", "bin", "neomcps.js");
}

let launcher = "";
let bare = "";
let broken = "";

function neomcps(bin: string, args: string[], input?: string) {
  return spawnSync("node", [bin, ...args], {
    encoding: "utf8",
    input,
    env: { ...process.env, NEOMCPS_HOST: "https://app.wrenslot.test" },
  });
}

describe.skipIf(process.platform === "win32" || platform === undefined)("the neomcps launcher", () => {
  beforeAll(() => {
    root = mkdtempSync(join(tmpdir(), "neomcps-launcher-"));
    launcher = project("installed", "fake");
    bare = project("bare", false);
    broken = project("broken", "not executable");
  });

  afterAll(() => {
    rmSync(root, { recursive: true, force: true });
  });

  test("passes the arguments as they are, without a shell", () => {
    const done = neomcps(launcher, ["args", "two words", "", "--help", "$HOME", "*", "Quillstack ünïcode"]);
    expect(done.status).toBe(0);
    expect(done.stdout).toBe("[two words]\n[]\n[--help]\n[$HOME]\n[*]\n[Quillstack ünïcode]\n");
  });

  test("passes standard input and the environment", () => {
    expect(neomcps(launcher, ["stdin"], "Fernstat\n").stdout).toBe("Fernstat\n");
    expect(neomcps(launcher, ["env"]).stdout).toBe("https://app.wrenslot.test\n");
  });

  for (const code of [0, 1, 3, 4, 255]) {
    test(`exits with the binary's exit status ${code}`, () => {
      const done = neomcps(launcher, ["exit", String(code)]);
      expect(done.signal).toBeNull();
      expect(done.status).toBe(code);
    });
  }

  for (const signal of ["TERM", "HUP", "INT"] as const) {
    test(`ends by SIG${signal} when the binary does`, () => {
      const done = neomcps(launcher, ["signal", signal]);
      expect(done.status).toBeNull();
      expect(done.signal).toBe(`SIG${signal}`);
    });

    test(`forwards SIG${signal} to the binary and waits for it`, async () => {
      const child = spawn("node", [launcher, "wait", signal], { stdio: ["ignore", "pipe", "pipe"] });
      let out = "";
      let fakePid = 0;
      try {
        await new Promise<void>((resolve, reject) => {
          child.stdout.on("data", (chunk: Buffer) => {
            out += chunk.toString();
            const ready = /ready (\d+)/.exec(out);
            if (ready?.[1] !== undefined && fakePid === 0) {
              fakePid = Number(ready[1]);
              resolve();
            }
          });
          child.on("exit", () => reject(new Error(`the launcher exited before the binary was ready: ${out}`)));
        });
        const exited = new Promise<[number | null, string | null]>((resolve) =>
          child.on("exit", (code, sig) => resolve([code, sig])),
        );
        child.kill(`SIG${signal}`);
        expect(await exited).toEqual([42, null]);
        expect(out).toContain(`got ${signal}`);
      } finally {
        child.kill("SIGKILL");
        if (fakePid !== 0) {
          try {
            process.kill(fakePid, "SIGKILL");
          } catch {
            // already gone
          }
        }
      }
    });
  }

  test("names the platform's package when it is not installed", () => {
    const done = neomcps(bare, ["version"]);
    expect(done.status).toBe(1);
    expect(done.stdout).toBe("");
    expect(done.stderr).toStartWith(
      `neomcps: the binary for this platform (${os} ${cpu}) is in the package @neomcps/cli-${os}-${cpu}, which is ` +
        "not installed.",
    );
  });

  test("names the supported platforms on a platform without a binary", () => {
    const arch = 'Object.defineProperty(process, "arch", { value: "ia32" });';
    const ia32 = `data:text/javascript,${encodeURIComponent(arch)}`;
    const done = spawnSync("node", ["--import", ia32, launcher, "version"], { encoding: "utf8" });
    expect(done.status).toBe(1);
    expect(done.stderr).toBe(
      `neomcps: @neomcps/cli has no binary for this platform (${os} ia32). It has binaries for macOS (arm64, x64), ` +
        "Linux (arm64, x64) and Windows (x64). On other platforms, build neomcps from source: " +
        "https://github.com/Neomcps-Devs/neomcps-tools#cli\n",
    );
  });

  test("says why when the binary cannot be started", () => {
    const done = neomcps(broken, ["version"]);
    expect(done.status).toBe(1);
    expect(done.stderr).toStartWith("neomcps: could not run ");
    expect(done.stderr).toEndWith(`/broken/node_modules/@neomcps/cli-${os}-${cpu}/bin/neomcps (EACCES)\n`);
  });
});
