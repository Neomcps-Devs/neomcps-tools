// Assembles the npm packages of a CLI release from GoReleaser's output and packs them. It publishes nothing.
//
//   bun run assemble [dist]    reads cli/dist (or the GoReleaser dist directory given), writes npm/dist
//
// Run it in npm/ after `goreleaser release --clean` (a release) or `goreleaser release --snapshot --clean` (a dry
// run) in cli/. Every package gets the release's version, from GoReleaser's metadata.json:
//
//   npm/dist/cli-<os>-<cpu>/    @neomcps/cli-<os>-<cpu>: that platform's binary in bin/, with os and cpu fields
//   npm/dist/cli/               @neomcps/cli: the launcher (npm/cli), with an optional dependency on every platform
//                               package at exactly this version
//   npm/dist/*.tgz              each package packed by `npm pack`: what a release publishes (npm/README.md)
//   npm/dist/manifest.json      the version and the packages in publishing order, read by scripts/smoke.ts
//
// The binaries are found through GoReleaser's artifacts.json. A release whose binaries are not exactly the platforms
// of npm/cli/lib/platforms.js is refused, and so is a version npm would change or refuse.
import { spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { binaryName, osName, PACKAGE, packageName, PLATFORMS, type Platform } from "../cli/lib/platforms.js";

/** One package of npm/dist/manifest.json. */
export interface PackedPackage {
  name: string;
  /** Its folder in npm/dist. */
  directory: string;
  /** Its tarball in npm/dist. */
  tarball: string;
  os?: string;
  cpu?: string;
}

/** npm/dist/manifest.json. */
export interface Manifest {
  version: string;
  commit: string;
  /** Platform packages first, @neomcps/cli last: the order to publish them in. */
  packages: PackedPackage[];
}

interface Metadata {
  project_name?: string;
  version?: string;
  commit?: string;
}

interface Artifact {
  name: string;
  path: string;
  type: string;
  goos?: string;
  goarch?: string;
}

type Manifestish = Record<string, unknown>;

const NPM_DIR = fileURLToPath(new URL("..", import.meta.url));
const REPO_DIR = resolve(NPM_DIR, "..");
const OUT = join(NPM_DIR, "dist");

// Semantic versioning 2.0.0 without build metadata, which npm drops (the pins would then name another version).
const IDENTIFIER = String.raw`(0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)`;
const VERSION = new RegExp(String.raw`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-${IDENTIFIER}(\.${IDENTIFIER})*)?$`);

function fail(message: string): never {
  console.error(`assemble: ${message}`);
  process.exit(1);
}

function readJSON<T>(path: string): T {
  try {
    return JSON.parse(readFileSync(path, "utf8")) as T;
  } catch (err) {
    fail(`${path}: ${err instanceof Error ? err.message : String(err)}`);
  }
}

function writeJSON(path: string, value: unknown): void {
  writeFileSync(path, `${JSON.stringify(value, null, 2)}\n`);
}

/** The folder of a package in npm/dist: its name without the scope. */
function folder(name: string): string {
  return name.slice(name.indexOf("/") + 1);
}

/** The binary of each platform in the release; refuses missing, duplicate and unlisted ones. */
function binaries(dist: string): Map<Platform, string> {
  const artifacts = readJSON<Artifact[]>(join(dist, "artifacts.json")).filter((a) => a.type === "Binary");
  const found = new Map<Platform, string>();
  for (const a of artifacts) {
    const platform = PLATFORMS.find((p) => p.goos === a.goos && p.goarch === a.goarch);
    if (platform === undefined) {
      fail(`the release has a binary for ${a.goos}/${a.goarch}, which has no npm package (npm/cli/lib/platforms.js)`);
    }
    if (found.has(platform)) {
      fail(`the release has more than one binary for ${a.goos}/${a.goarch}`);
    }
    if (a.name !== binaryName(platform.os)) {
      fail(`the ${a.goos}/${a.goarch} binary is named ${a.name}, not ${binaryName(platform.os)}`);
    }
    // GoReleaser writes paths relative to the directory it ran in, the dist directory's parent.
    const path = resolve(dirname(dist), a.path);
    if (!existsSync(path)) {
      fail(
        `${path}, the ${a.goos}/${a.goarch} binary of artifacts.json, is missing: assemble the dist directory ` +
          "GoReleaser wrote, where it wrote it",
      );
    }
    found.set(platform, path);
  }
  for (const p of PLATFORMS) {
    if (!found.has(p)) {
      fail(`the release has no binary for ${p.goos}/${p.goarch} (${packageName(p)})`);
    }
  }
  return found;
}

/** Packs a folder of npm/dist with `npm pack`; returns the tarball's name and the files' modes. */
function pack(directory: string): { tarball: string; modes: Map<string, number> } {
  const done = spawnSync("npm", ["pack", "--json", "--pack-destination", ".."], {
    cwd: join(OUT, directory),
    encoding: "utf8",
    stdio: ["ignore", "pipe", "inherit"],
  });
  if (done.error !== undefined || done.status !== 0) {
    fail(`npm pack in npm/dist/${directory} failed${done.error ? `: ${done.error.message}` : ""}`);
  }
  const [result] = JSON.parse(done.stdout) as Array<{ filename: string; files: Array<{ path: string; mode: number }> }>;
  if (result === undefined) {
    fail(`npm pack in npm/dist/${directory} reported no tarball`);
  }
  return { tarball: result.filename, modes: new Map(result.files.map((f) => [f.path, f.mode])) };
}

if (process.platform === "win32") {
  fail("run it on macOS or Linux: packed on Windows, the binaries would lose their executable mode");
}
const dist = resolve(process.argv[2] ?? join(REPO_DIR, "cli", "dist"));
const metadata = readJSON<Metadata>(join(dist, "metadata.json"));
if (metadata.project_name !== "neomcps") {
  fail(`${dist} is not a release of neomcps (project ${JSON.stringify(metadata.project_name)})`);
}
const version = metadata.version ?? "";
if (!VERSION.test(version)) {
  fail(`the release's version ${JSON.stringify(version)} is not a semantic version without build metadata`);
}
const found = binaries(dist);

const template = readJSON<Manifestish>(join(NPM_DIR, "cli", "package.json"));
if (template.name !== PACKAGE) {
  fail(`npm/cli/package.json names ${JSON.stringify(template.name)}, not ${PACKAGE}`);
}
const license = join(REPO_DIR, "LICENSE");

rmSync(OUT, { recursive: true, force: true });
mkdirSync(OUT, { recursive: true });
const packages: PackedPackage[] = [];

for (const p of PLATFORMS) {
  const name = packageName(p);
  const directory = folder(name);
  const binary = `bin/${binaryName(p.os)}`;
  const label = `${osName(p.os)} ${p.cpu}`;
  mkdirSync(join(OUT, directory, "bin"), { recursive: true });
  copyFileSync(found.get(p) ?? fail(`no binary for ${name}`), join(OUT, directory, binary));
  chmodSync(join(OUT, directory, binary), 0o755);
  copyFileSync(license, join(OUT, directory, "LICENSE"));
  // No homepage: these packages are how @neomcps/cli installs, not packages to install. Only the packages people
  // install link to https://neomcps.com, so whoever looks for neo's packages by their homepage finds those.
  writeJSON(join(OUT, directory, "package.json"), {
    name,
    version,
    description: `The neomcps binary for ${label}, installed and run by ${PACKAGE}.`,
    license: template.license,
    repository: { ...(template.repository as Manifestish), directory: "cli" },
    engines: template.engines,
    os: [p.os],
    cpu: [p.cpu],
    files: ["bin"],
    preferUnplugged: true,
    publishConfig: template.publishConfig,
  });
  writeFileSync(
    join(OUT, directory, "README.md"),
    `# ${name}\n\nThe \`neomcps\` binary for ${label}. Install ${PACKAGE} instead: it depends on this package on ` +
      `${label} and runs the binary.\n\n\`\`\`sh\nnpm install -g ${PACKAGE}\n\`\`\`\n`,
  );
  const { tarball, modes } = pack(directory);
  if (p.os !== "win32" && ((modes.get(binary) ?? 0) & 0o111) === 0) {
    fail(`${tarball}: ${binary} is not executable`);
  }
  packages.push({ name, directory, tarball, os: p.os, cpu: p.cpu });
}

const main = folder(PACKAGE);
cpSync(join(NPM_DIR, "cli", "bin"), join(OUT, main, "bin"), { recursive: true });
cpSync(join(NPM_DIR, "cli", "lib"), join(OUT, main, "lib"), { recursive: true });
copyFileSync(join(NPM_DIR, "cli", "README.md"), join(OUT, main, "README.md"));
copyFileSync(license, join(OUT, main, "LICENSE"));
chmodSync(join(OUT, main, "bin", "neomcps.js"), 0o755);
// The source folder is private: it has no version and no binaries. The assembled package is the one to publish.
const { name: _name, private: _private, ...fields } = template;
writeJSON(join(OUT, main, "package.json"), {
  name: PACKAGE,
  version,
  ...fields,
  optionalDependencies: Object.fromEntries(PLATFORMS.map((p) => [packageName(p), version])),
});
packages.push({ name: PACKAGE, directory: main, tarball: pack(main).tarball });

const manifest: Manifest = { version, commit: metadata.commit ?? "", packages };
writeJSON(join(OUT, "manifest.json"), manifest);
console.log(`assembled ${packages.length} packages at ${version} in npm/dist:`);
for (const p of packages) {
  console.log(`  ${p.tarball}  ${p.name}`);
}
