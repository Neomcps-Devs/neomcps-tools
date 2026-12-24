// Installs the packed packages as a person would, from a registry, and runs neomcps from them with the node and npm
// on PATH:
//
//   bun run smoke     after `bun run assemble`; reads npm/dist/manifest.json
//
// npm/dist's packages are served by a registry on 127.0.0.1, so npm resolves @neomcps/cli's optional dependencies
// as it does from npmjs.com; nothing is fetched from or published to npmjs.com. npm's cache and configuration are in
// a new directory in the system's temporary directory, removed at the end with the registry, also when a check
// fails. It checks that:
//   - `npm install @neomcps/cli` installs the platform package of the node on PATH and downloads no other one;
//   - `npx neomcps version` prints the release's version and commit, and `npx neomcps --help` succeeds;
//   - an unknown command ends with the binary's exit status, 1;
//   - `npx @neomcps/cli version` runs it without installing;
//   - on a platform without a binary (process.arch replaced before the launcher runs), neomcps names the platforms it
//     has binaries for and exits with 1;
//   - installed with --omit=optional, neomcps names the missing package and exits with 1.
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { gunzipSync } from "node:zlib";
import { fileURLToPath } from "node:url";
import type { Manifest } from "./assemble.ts";

const DIST = fileURLToPath(new URL("../dist", import.meta.url));
// npm and npx are scripts on Windows (npm.cmd), which Node starts only through a shell. No argument passed to them
// here has spaces or quotes: npm's settings go in the environment.
const SHELL = process.platform === "win32";

interface Done {
  status: number | null;
  stdout: string;
  stderr: string;
}

/** A failed check: reported as it is, with exit status 1. */
class Failure extends Error {}

/** Runs a command to its end, stopped after two minutes, without blocking this process: it serves the registry. */
function run(cwd: string, command: string, args: string[]): Promise<Done> {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
      shell: SHELL && command !== "node",
      timeout: 120_000,
    });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (chunk: string) => {
      stdout += chunk;
    });
    child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
      stderr += chunk;
    });
    child.on("error", (err) => reject(new Failure(`${command} ${args.join(" ")}: ${err.message}`)));
    child.on("close", (status) => resolve({ status, stdout, stderr }));
  });
}

function pass(name: string, ok: boolean, detail: () => string): void {
  if (!ok) {
    throw new Failure(`${name} failed\n${detail()}`);
  }
  console.log(`ok  ${name}`);
}

function check(name: string, done: Done, status: number, ok = true): void {
  pass(
    name,
    done.status === status && ok,
    () => `exit status ${done.status}, expected ${status}\n--- stdout\n${done.stdout}--- stderr\n${done.stderr}---`,
  );
}

const manifest = JSON.parse(readFileSync(join(DIST, "manifest.json"), "utf8")) as Manifest;

// The registry: one packument per package, with this release as its only version, and the tarballs.
/**
 * The package.json inside a tarball `npm pack` wrote (package/package.json), which a registry serves as the version's
 * metadata: the smoke test needs only what CI hands it, the tarballs and the manifest.
 */
function packedManifest(tarball: Buffer, name: string): Record<string, unknown> {
  const tar = gunzipSync(tarball);
  const text = (start: number, end: number) => tar.subarray(start, end).toString("utf8").replace(/\0.*$/s, "");
  for (let offset = 0; offset + 512 <= tar.length && tar[offset] !== 0; ) {
    const size = Number.parseInt(text(offset + 124, offset + 136).trim(), 8);
    const prefix = text(offset + 345, offset + 500);
    const path = (prefix === "" ? "" : `${prefix}/`) + text(offset, offset + 100);
    if (path === "package/package.json") {
      return JSON.parse(tar.subarray(offset + 512, offset + 512 + size).toString("utf8")) as Record<string, unknown>;
    }
    offset += 512 + Math.ceil(size / 512) * 512;
  }
  throw new Error(`${name} has no package/package.json`);
}

const packuments = new Map<string, unknown>();
const tarballs = new Map<string, Buffer>();
const downloaded: string[] = [];
const server = Bun.serve({
  hostname: "127.0.0.1",
  port: 0,
  // npm asks for /@neomcps%2fcli (a packument) and /-/<tarball>, the dist.tarball of a version below.
  fetch(req) {
    const path = decodeURIComponent(new URL(req.url).pathname).slice(1);
    const tarball = path.startsWith("-/") ? tarballs.get(path.slice(2)) : undefined;
    if (tarball !== undefined) {
      downloaded.push(path.slice(2));
      return new Response(tarball);
    }
    const packument = packuments.get(path);
    return packument === undefined ? new Response("not found", { status: 404 }) : Response.json(packument);
  },
});
for (const p of manifest.packages) {
  const tarball = readFileSync(join(DIST, p.tarball));
  const pkg = packedManifest(tarball, p.tarball);
  const integrity = `sha512-${createHash("sha512").update(tarball).digest("base64")}`;
  tarballs.set(p.tarball, tarball);
  packuments.set(p.name, {
    name: p.name,
    "dist-tags": { latest: manifest.version },
    versions: {
      [manifest.version]: { ...pkg, dist: { tarball: new URL(`-/${p.tarball}`, server.url).href, integrity } },
    },
  });
}

const root = mkdtempSync(join(tmpdir(), "neomcps-npm-smoke-"));
for (const npmrc of ["user.npmrc", "global.npmrc"]) {
  writeFileSync(join(root, npmrc), "");
}
// Only these npm settings: the registry above, and no cache or configuration of the person running it.
const env: NodeJS.ProcessEnv = {
  ...Object.fromEntries(Object.entries(process.env).filter(([key]) => !/^npm_config_/i.test(key))),
  npm_config_registry: server.url.href,
  npm_config_cache: join(root, "cache"),
  npm_config_userconfig: join(root, "user.npmrc"),
  npm_config_globalconfig: join(root, "global.npmrc"),
  npm_config_audit: "false",
  npm_config_fund: "false",
  npm_config_update_notifier: "false",
};

/** A new project in the temporary directory, with @neomcps/cli installed by npm with the options given. */
async function project(name: string, spec: string, ...options: string[]): Promise<string> {
  const dir = join(root, name);
  mkdirSync(dir);
  writeFileSync(join(dir, "package.json"), `${JSON.stringify({ name: `smoke-${name}`, private: true })}\n`);
  check(`npm install ${[...options, spec].join(" ")}`, await run(dir, "npm", ["install", ...options, spec]), 0);
  return dir;
}

async function smoke(): Promise<void> {
  const node = (await run(root, "node", ["-p", "`${process.platform} ${process.arch} ${process.version}`"])).stdout
    .trim()
    .split(" ");
  const [os, cpu] = node;
  const main = manifest.packages.find((p) => p.os === undefined);
  const platform = manifest.packages.find((p) => p.os === os && p.cpu === cpu);
  if (main === undefined || platform === undefined) {
    throw new Failure(`npm/dist has no ${main === undefined ? "@neomcps/cli" : `package for ${os} ${cpu}`}`);
  }
  const npm = (await run(root, "npm", ["--version"])).stdout.trim();
  console.log(`node ${node.join(" ")}, npm ${npm}, release ${manifest.version}`);
  const spec = `${main.name}@${manifest.version}`;
  const installed = (dir: string) =>
    manifest.packages.filter((p) => existsSync(join(dir, "node_modules", ...p.name.split("/")))).map((p) => p.name);

  const full = await project("installed", spec);
  pass(
    `npm installed ${platform.name} and no other platform's package`,
    installed(full).join() === [platform.name, main.name].join() &&
      [...downloaded].sort().join() === [platform.tarball, main.tarball].sort().join(),
    () => `installed: ${installed(full).join(", ")}; downloaded: ${downloaded.join(", ")}`,
  );

  // After "--", every argument is neomcps's, --help included.
  const npx = (dir: string, ...args: string[]) => run(dir, "npx", ["--no", "--", "neomcps", ...args]);
  const version = await npx(full, "version");
  const [, printed, commit] = /^neomcps version (\S+) \(commit ([0-9a-f]+),/.exec(version.stdout) ?? [];
  check(
    "npx neomcps version",
    version,
    0,
    printed === manifest.version && commit !== undefined && manifest.commit.startsWith(commit),
  );
  const help = await npx(full, "--help");
  check("npx neomcps --help", help, 0, help.stdout.includes("neomcps [command]"));
  const unknown = await npx(full, "no-such-command");
  check("npx neomcps no-such-command", unknown, 1, unknown.stderr.includes("neomcps: unknown command"));

  const elsewhere = join(root, "elsewhere");
  mkdirSync(elsewhere);
  const once = await run(elsewhere, "npx", ["--yes", "--", spec, "version"]);
  check(`npx ${spec} version`, once, 0, once.stdout === version.stdout);

  const launcher = join(full, "node_modules", "@neomcps", "cli", "bin", "neomcps.js");
  const arch = 'Object.defineProperty(process, "arch", { value: "ia32" });';
  const ia32 = `data:text/javascript,${encodeURIComponent(arch)}`;
  const unsupported = await run(full, "node", ["--import", ia32, launcher, "version"]);
  check(
    `neomcps on ${os} ia32`,
    unsupported,
    1,
    unsupported.stderr.includes(`has no binary for this platform (${os} ia32)`) &&
      unsupported.stderr.includes("macOS (arm64, x64), Linux (arm64, x64) and Windows (x64)"),
  );

  const bare = await project("bare", spec, "--omit=optional");
  const missing = await npx(bare, "version");
  check(
    `neomcps without ${platform.name}`,
    missing,
    1,
    installed(bare).join() === main.name &&
      missing.stderr.includes(`the package ${platform.name}, which is not installed`),
  );
}

try {
  await smoke();
  console.log("the packed packages install from a registry and run");
} catch (err) {
  if (!(err instanceof Failure)) {
    throw err;
  }
  console.error(`smoke: ${err.message}`);
  process.exitCode = 1;
} finally {
  server.stop(true);
  rmSync(root, { recursive: true, force: true });
}
