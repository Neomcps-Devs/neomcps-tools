import { describe, expect, test } from "bun:test";
import pkg from "../cli/package.json" with { type: "json" };
import {
  binaryName,
  LauncherError,
  PACKAGE,
  PLATFORMS,
  packageName,
  resolveBinary,
  supportedPlatforms,
} from "../cli/lib/platforms.js";

const SUPPORTED = "macOS (arm64, x64), Linux (arm64, x64) and Windows (x64)";

/** A require.resolve that finds only the paths given, as Node does for installed packages. */
function installed(...requests: string[]): (request: string) => string {
  return (request) => {
    if (!requests.includes(request)) {
      throw Object.assign(new Error(`Cannot find module '${request}'`), { code: "MODULE_NOT_FOUND" });
    }
    return `/srv/pedalbrook/node_modules/${request}`;
  };
}

function launcherError(run: () => unknown): LauncherError {
  try {
    run();
  } catch (err) {
    expect(err).toBeInstanceOf(LauncherError);
    return err as LauncherError;
  }
  throw new Error("expected a LauncherError");
}

describe("the platform table", () => {
  test("names one package per platform after the main package", () => {
    expect(PACKAGE).toBe(pkg.name);
    expect(PLATFORMS.map(packageName)).toEqual([
      "@neomcps/cli-darwin-arm64",
      "@neomcps/cli-darwin-x64",
      "@neomcps/cli-linux-arm64",
      "@neomcps/cli-linux-x64",
      "@neomcps/cli-win32-x64",
    ]);
  });

  test("maps each platform to one GoReleaser build", () => {
    const builds = PLATFORMS.map((p) => `${p.goos}/${p.goarch}`);
    expect(new Set(builds).size).toBe(PLATFORMS.length);
    expect(builds).toEqual(["darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64", "windows/amd64"]);
  });

  test("the binary has the .exe extension on Windows only", () => {
    expect(binaryName("win32")).toBe("neomcps.exe");
    expect(binaryName("darwin")).toBe("neomcps");
    expect(binaryName("linux")).toBe("neomcps");
  });

  test("lists the supported platforms for people", () => {
    expect(supportedPlatforms()).toBe(SUPPORTED);
  });
});

describe("resolveBinary", () => {
  for (const p of PLATFORMS) {
    test(`finds the binary of ${p.os} ${p.cpu} in ${packageName(p)}`, () => {
      const request = `${packageName(p)}/bin/${binaryName(p.os)}`;
      expect(resolveBinary({ os: p.os, cpu: p.cpu, resolve: installed(request) })).toBe(
        `/srv/pedalbrook/node_modules/${request}`,
      );
    });
  }

  test("looks only in the package of the platform it runs on", () => {
    const others = installed("@neomcps/cli-linux-x64/bin/neomcps", "@neomcps/cli-darwin-x64/bin/neomcps");
    const err = launcherError(() => resolveBinary({ os: "darwin", cpu: "arm64", resolve: others }));
    expect(err.message).toContain("@neomcps/cli-darwin-arm64");
  });

  for (const [os, cpu] of [
    ["linux", "ia32"],
    ["win32", "arm64"],
    ["freebsd", "x64"],
    ["linux", "s390x"],
  ] as const) {
    test(`names the supported platforms on ${os} ${cpu}, which has no binary`, () => {
      const err = launcherError(() => resolveBinary({ os, cpu, resolve: installed() }));
      expect(err.message).toBe(
        `@neomcps/cli has no binary for this platform (${os} ${cpu}). It has binaries for ${SUPPORTED}. ` +
          "On other platforms, build neomcps from source: https://github.com/Neomcps-Devs/neomcps-tools#cli",
      );
    });
  }

  test("names the missing package when the platform's package is not installed", () => {
    const err = launcherError(() => resolveBinary({ os: "linux", cpu: "x64", resolve: installed() }));
    expect(err.message).toStartWith(
      "the binary for this platform (linux x64) is in the package @neomcps/cli-linux-x64, which is not installed.",
    );
    expect(err.message).toContain("without --omit=optional or --no-optional");
  });

  test("passes on errors other than a missing module", () => {
    const denied = Object.assign(new Error("EACCES: permission denied"), { code: "EACCES" });
    const resolve = () => {
      throw denied;
    };
    expect(() => resolveBinary({ os: "linux", cpu: "arm64", resolve })).toThrow(denied);
  });
});
