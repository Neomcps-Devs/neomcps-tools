# npm packages of the CLI

Not published yet: the npm organization `neomcps` comes first (below).

The `neomcps` binary that GoReleaser builds for the Homebrew cask is also published on npm as `@neomcps/cli`, with
the command `neomcps`:

```sh
npm install -g @neomcps/cli
npx @neomcps/cli <command>
```

Agents and the tools that grade a product for them look for its command line on npm (a package with a `bin` whose
homepage or repository is the product's site) and in homebrew-core. A personal tap such as `neomcps-devs/tap` is not
searched, and homebrew-core takes only notable projects, so npm is where the CLI can be found.

## Why the packages are assembled here

GoReleaser OSS has no npm publisher: npm packages (`npms`) are a GoReleaser Pro feature. With v2.20.7, the schema
(`goreleaser jsonschema`) has no `npms` key, and `goreleaser check` refuses one ("field npms not found in type
config.Project"). So `scripts/assemble.ts` builds the packages from GoReleaser's output of a release.

## How it works

The model of esbuild, Biome, Turborepo and the Codex CLI, which ship native binaries on npm:

- `@neomcps/cli` holds a small launcher, `bin/neomcps.js`, and lists one package per platform as optional
  dependencies, each pinned to exactly its own version: every package of a release has the same version.
- `@neomcps/cli-<os>-<cpu>` holds that platform's binary in `bin/neomcps` (`bin/neomcps.exe` on Windows) and has
  `os` and `cpu` fields, so npm installs only the one that matches the machine: `darwin-arm64`, `darwin-x64`,
  `linux-arm64`, `linux-x64` and `win32-x64`, GoReleaser's targets (`cli/.goreleaser.yaml`).
- No package has install scripts, and nothing is downloaded at install time.
- The launcher finds the binary with `require.resolve("@neomcps/cli-<os>-<cpu>/bin/neomcps")` and runs it with the
  same arguments, environment, standard input, output and error. The binary's exit status, or the signal that ended
  it, becomes the command's. Signals sent to the launcher (SIGINT, SIGTERM, SIGHUP, SIGQUIT) go to the binary; on
  Windows, Ctrl-C reaches the binary from the console.
- On a platform without a binary, `neomcps` names the supported platforms and how to build from source. When the
  platform's package is missing (an install with `--omit=optional`), it names the package and how to reinstall.
  Both exit with status 1.
- The binaries are static (`CGO_ENABLED=0`), so the Linux packages also run on musl systems such as Alpine. The
  platform packages set `preferUnplugged`, so Yarn's Plug'n'Play extracts them and the binary can run.
- Only `@neomcps/cli` links to https://neomcps.com (`homepage`). The platform packages are how it installs, not
  packages to install, and carry only `repository`.

## Layout

```
npm/
  cli/                  @neomcps/cli: everything but the version and the optional dependencies, which assembly
                        writes; private, so it cannot be published from here
    bin/neomcps.js        the launcher
    lib/platforms.js      the platforms: package names, os and cpu, the GoReleaser build each holds
    README.md             the package's page on npmjs.com
  scripts/assemble.ts   a GoReleaser dist directory -> npm/dist: one folder and one tarball per package
  scripts/smoke.ts      serves npm/dist from a registry on 127.0.0.1, installs from it with npm, runs neomcps
  test/                 bun test: the platform table and resolution; the launcher run by node with a stand-in binary
```

## Build and check locally

This publishes nothing, and needs no token: a snapshot skips the steps that use `GITHUB_TOKEN` and
`HOMEBREW_TAP_GITHUB_TOKEN`.

```sh
cd cli
goreleaser release --snapshot --clean   # every binary into cli/dist

cd ../npm
bun install
bun run check        # tsc over the launcher (checkJs), the scripts and the tests
bun test
bun run assemble     # cli/dist -> dist/: the packages at the snapshot's version, packed with npm pack
bun run smoke        # installs @neomcps/cli from dist/ through a local registry, runs neomcps
```

`bun run assemble` refuses a release whose binaries are not exactly the platforms of `cli/lib/platforms.js`, a
version npm would change or refuse (build metadata such as `+abc`), and a binary that lost its executable mode. It
runs on macOS or Linux. `bun run smoke` installs `@neomcps/cli` as `npm install` does from npmjs.com, through the
optional dependencies, from a registry it serves on 127.0.0.1 with its own npm cache and configuration. It checks
that npm installs this machine's package and downloads no other, `neomcps version` (the release's version and
commit), `--help`, an exit status passed through, `npx @neomcps/cli`, and both messages above, with the `node` and
`npm` on `PATH`.

CI (`.github/workflows/ci.yml`) does the same without secrets: the `npm` job builds the snapshot, checks, tests,
assembles and packs on Linux, and `npm-install` runs the tests and the smoke test from the packed tarballs on Linux,
macOS and Windows with Node 22 and 24. Neither publishes.

## Before the first release

1. Create the npm organization `neomcps` (npmjs.com, free plan for public packages). It owns `@neomcps/cli`, the
   five `@neomcps/cli-<os>-<cpu>` packages and `@neomcps/sdk` (`sdk/README.md`). Require two-factor authentication
   for its members.
2. Decide where releases publish from. Preferred: a GitHub Actions workflow in `Neomcps-Devs/neomcps-tools` with
   `permissions: id-token: write`, publishing with `--provenance`, so npmjs.com shows the commit and workflow that
   built each package (provenance needs a public repository). Otherwise a maintainer publishes from a local shell
   signed in to npm.

## Every release

After the tag `vX.Y.Z` has been released (`.github/workflows/release.yml`, `homebrew/README.md`), from that release's
`cli/dist`, which the release workflow keeps as its `cli-dist` artifact:

```sh
gh run download <release run id> --repo Neomcps-Devs/neomcps-tools --name cli-dist --dir cli/dist
cd npm
bun run assemble     # every package at X.Y.Z
bun run smoke
# The platform packages first and @neomcps/cli last, so no install of @neomcps/cli misses its binary:
# dist/manifest.json lists them in that order.
for tarball in $(node -p 'require("./dist/manifest.json").packages.map((p) => p.tarball).join("\n")'); do
  npm publish --access public "dist/$tarball"      # add --provenance when run from GitHub Actions
done
```

- A prerelease version (`X.Y.Z-rc.1`) also needs `--tag next`, so `npm install @neomcps/cli` stays on the last
  release.
- A published version cannot be replaced or published again. If one package fails, publish that one again: until
  it is out, installs on its platform have no binary, which is why `@neomcps/cli` goes last.
