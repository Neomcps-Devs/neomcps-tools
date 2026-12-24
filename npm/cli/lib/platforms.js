// The platforms @neomcps/cli has a binary for. Each binary is in its own package, @neomcps/cli-<os>-<cpu>, at
// bin/neomcps (bin/neomcps.exe on Windows). @neomcps/cli lists them all as optional dependencies, and npm installs
// only the one whose os and cpu fields match the machine: os and cpu are Node's process.platform and process.arch.
// goos and goarch name the GoReleaser build the package holds (cli/.goreleaser.yaml); npm/scripts/assemble.ts
// refuses a release whose binaries and this list differ.

/** The main package, which installs the neomcps command. */
export const PACKAGE = "@neomcps/cli";

/** Where the CLI is built from source, for platforms without a binary. */
export const SOURCE = "https://github.com/Neomcps-Devs/neomcps-tools#cli";

/**
 * @typedef {object} Platform
 * @property {NodeJS.Platform} os process.platform, and the package's os field
 * @property {NodeJS.Architecture} cpu process.arch, and the package's cpu field
 * @property {string} goos the GoReleaser build's GOOS
 * @property {string} goarch the GoReleaser build's GOARCH
 */

/** @type {readonly Platform[]} */
export const PLATFORMS = Object.freeze([
  { os: "darwin", cpu: "arm64", goos: "darwin", goarch: "arm64" },
  { os: "darwin", cpu: "x64", goos: "darwin", goarch: "amd64" },
  { os: "linux", cpu: "arm64", goos: "linux", goarch: "arm64" },
  { os: "linux", cpu: "x64", goos: "linux", goarch: "amd64" },
  { os: "win32", cpu: "x64", goos: "windows", goarch: "amd64" },
]);

/** @type {Readonly<Record<string, string>>} */
const OS_NAMES = Object.freeze({ darwin: "macOS", linux: "Linux", win32: "Windows" });

/**
 * An operating system as people name it: "macOS" for darwin.
 * @param {string} os process.platform
 * @returns {string}
 */
export function osName(os) {
  return OS_NAMES[os] ?? os;
}

/**
 * The package that holds the binary of a platform: @neomcps/cli-<os>-<cpu>.
 * @param {Pick<Platform, "os" | "cpu">} platform
 * @returns {string}
 */
export function packageName(platform) {
  return `${PACKAGE}-${platform.os}-${platform.cpu}`;
}

/**
 * The binary's file name in its package's bin directory.
 * @param {string} os process.platform
 * @returns {string}
 */
export function binaryName(os) {
  return os === "win32" ? "neomcps.exe" : "neomcps";
}

/** The platforms with a binary, as people read them: "macOS (arm64, x64), Linux (arm64, x64) and Windows (x64)". */
export function supportedPlatforms() {
  /** @type {Map<string, string[]>} */
  const byOS = new Map();
  for (const p of PLATFORMS) {
    byOS.set(p.os, [...(byOS.get(p.os) ?? []), p.cpu]);
  }
  const names = [...byOS].map(([os, cpus]) => `${osName(os)} (${cpus.join(", ")})`);
  return names.length > 1 ? `${names.slice(0, -1).join(", ")} and ${names.at(-1)}` : (names[0] ?? "");
}

/** A reason the launcher cannot run a binary: written to standard error as it is, with exit status 1. */
export class LauncherError extends Error {
  /** @param {string} message */
  constructor(message) {
    super(message);
    this.name = "LauncherError";
  }
}

/**
 * Finds the installed binary of a platform.
 * @param {object} target
 * @param {string} target.os process.platform
 * @param {string} target.cpu process.arch
 * @param {(request: string) => string} target.resolve require.resolve, from the launcher's own location
 * @returns {string} the binary's absolute path
 * @throws {LauncherError} when the platform has no binary, or its package is not installed
 */
export function resolveBinary({ os, cpu, resolve }) {
  const platform = PLATFORMS.find((p) => p.os === os && p.cpu === cpu);
  if (platform === undefined) {
    throw new LauncherError(
      `${PACKAGE} has no binary for this platform (${os} ${cpu}). It has binaries for ${supportedPlatforms()}. ` +
        `On other platforms, build neomcps from source: ${SOURCE}`,
    );
  }
  const pkg = packageName(platform);
  try {
    return resolve(`${pkg}/bin/${binaryName(os)}`);
  } catch (err) {
    if (!isModuleNotFound(err)) {
      throw err;
    }
    throw new LauncherError(
      `the binary for this platform (${os} ${cpu}) is in the package ${pkg}, which is not installed. npm installs ` +
        `it with ${PACKAGE} as an optional dependency: reinstall ${PACKAGE} without --omit=optional or ` +
        `--no-optional. If the lockfile was made on another platform, delete node_modules and the lockfile, then ` +
        "install again.",
    );
  }
}

/**
 * @param {unknown} err
 * @returns {boolean}
 */
function isModuleNotFound(err) {
  return typeof err === "object" && err !== null && "code" in err && err.code === "MODULE_NOT_FOUND";
}
