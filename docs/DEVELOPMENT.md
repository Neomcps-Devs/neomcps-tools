# Developing neomcps-tools

How the CLI and the SDK are built, tested, checked against a real neo and released. For using them, see the
[README](../README.md).

## Layout

```
Makefile                make check (what CI runs), make live (the live suite against a running neo), make help
.github/workflows/      ci.yml (every push and pull request), release.yml (a vX.Y.Z tag: GoReleaser, then npm)
docs/DEVELOPMENT.md     this file
spec/                   shared contracts, never edited here: openapi.json, credentials.md, oauth-vectors.json
cli/                    Go module github.com/Neomcps-Devs/neomcps-tools/cli: the neomcps binary (cobra)
  cmd/neomcps/            main: build info from -ldflags, signal handling
  internal/auth/          host rules, discovery, loopback and device sign-in, refresh, revoke; Provider, Session,
                          Resolver (credential precedence)
  internal/store/         config.toml, the keychain and file token stores, the refresh lock, atomic writes
  internal/api/           REST client and neo's error body; neo.gen.go, generated from spec/openapi.json
  internal/apigen/        the generator of neo.gen.go (standard library only)
  internal/neotest/       a synthetic neo on httptest for the tests (metadata, OAuth endpoints, REST calls, scans)
  internal/buildinfo/     version, commit, date; the User-Agent
  internal/commands/      the command tree
  internal/live/          the live suite (make live): the CLI's checks, and the SDK's run under Node
  internal/fakeneo/       runs a command against a synthetic neo, with a fake person approving (make live-fake)
  .goreleaser.yaml        release: archives, checksums, the Homebrew cask
homebrew/               how the Homebrew tap is published
npm/                    the CLI's npm packages, assembled from a release's cli/dist, and how they are published
  cli/                    @neomcps/cli: the launcher that runs the platform package's binary
  scripts/                assemble.ts (cli/dist -> npm/dist, npm pack), smoke.ts (install from a local registry, run)
  test/                   the launcher's tests (bun test)
sdk/                    SDKs, one folder per language
  node/                   TypeScript package (@neomcps/sdk, private for now)
    scripts/live.mjs        the SDK's part of the live suite, run by Node against dist/
```

## Credentials

`spec/credentials.md` is the contract both tools follow. In short:

- **Precedence**, first found wins: `--profile <name>` or `--org <slug>`, then `NEOMCPS_API_KEY`, then the selected
  profile (`current` in `config.toml`). The host: `--host`, then `NEOMCPS_HOST`, then the profile's host (not with
  `NEOMCPS_API_KEY`), then `https://app.neomcps.com`. A profile is only used on the host that issued it. With no
  credential the CLI exits with status 4.
- **Files**, in `$XDG_CONFIG_HOME/neomcps` (default `~/.config/neomcps`, mode 0700): `config.toml` holds the profiles
  (no secrets; keys the CLI does not know are kept); the tokens are in the system keychain (service `neomcps`,
  account `<host> <org_id>`), or with `--insecure-storage` in `credentials.json` (mode 0600, refused when group or
  others can read it). Every file is written atomically.
- **Refresh has one owner.** Refresh tokens rotate and neo ends a grant whose used refresh token comes back. The CLI
  refreshes under an exclusive lock on `refresh.lock` (`flock`, `LockFileEx` on Windows), reads the stored tokens again
  first, and stores the new pair before it lets go. A refresh answered `invalid_grant` deletes the tokens, keeps the
  profile and says to sign in again.
- **API keys**: a person creates personal keys (`neo_pat_...`) under Account, Integrations
  (`/account/integrations/api-keys`); an organization admin creates service account keys (`neo_sa_...`) under the
  organization's Access settings (`/o/<org>/settings/access/service-keys`). A key's permissions are its scopes
  intersected with its owner's live permissions, and it sees only its organization. Calls that need a person in a
  browser answer 403 `api_key_not_allowed` for keys and sign-ins alike.

## CLI

Requires Go 1.27 or later.

```sh
cd cli
go build -o neomcps ./cmd/neomcps
go build -ldflags "-X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD) -X main.date=$(date -u +%FT%TZ)" \
  -o neomcps ./cmd/neomcps   # with version info, as releases set it
```

Test (no network and no real keychain: the tests run against a synthetic neo on `httptest`, with the keychain in
memory):

```sh
cd cli
gofmt -l .        # prints nothing when formatted
go vet ./...
go test ./...
go test -race ./...
```

`make check` at the repository root runs every check CI runs, for the CLI and the SDK (it needs GoReleaser for
`goreleaser check`; `GORELEASER=<path>` names it). `go test ./...` includes `internal/live`, which runs the whole live
suite against a synthetic neo; it skips the SDK's part unless `sdk/node/dist` is built and Node is installed.

Sign in and use:

```sh
neomcps login                               # browser: asks for every permission, you choose on the consent screen
neomcps login --read-only                   # read-only access only
neomcps login --org acme --scopes org.read,domain.read,domain.build
neomcps login --device                      # a code to enter on any device (also used when no browser opens)
neomcps login --insecure-storage            # no keychain on this machine: tokens in credentials.json
neomcps login --host http://localhost:<port>   # a local neo; plain http only for localhost

neomcps auth status                         # who the credential acts as, its organization, domains, permissions
neomcps auth token [--json]                 # an access token valid for 60 seconds or more, for scripts and the SDK
neomcps org list                            # the sign-ins on this machine; * marks the selected one
neomcps org use acme                        # select another sign-in
neomcps org view [org] [--json]
neomcps scan <domain or URL> [--json]       # a public scan, waited for (--wait): score, grade, layers
neomcps domains list [--drafts] [--json]
neomcps domains registry [domain] [--json]  # the MCP Registry listing; --on --accept-terms (a sign-in only), --off,
                                            # --check; --wait waits for neo's worker
neomcps builds start [domain] [--json]      # by host or id; a sign-in with one domain has it as its default
neomcps logout [--all]                      # revoke at neo, then delete the tokens and the profile
neomcps logout --local                      # delete from this machine only, for a host that no longer answers
neomcps api GET /v1/orgs/acme/workspaces -F pageSize=10
```

- `neomcps login` reads neo's protected resource metadata at the host, then the authorization server metadata it
  names, and checks both (the resource and the issuer are the host itself, every endpoint is on it, PKCE S256 is
  offered and `iss` is sent on redirects). The browser flow listens on `127.0.0.1` on a port the system picks, sends
  PKCE, `state`, `resource` and `org_hint`, ignores requests that do not carry this sign-in's `state` or are addressed
  to another host name, and refuses an answer whose `iss` is not neo's. Then it reads
  `GET /v1/access/current`, saves the profile (named after the organization's slug, `<slug>@<host:port>` off
  neo's own host), and prints "Signed in as Ana García. Organization: Acme. Domains: 2. Access: read only. Expires in
  90 days." Signing in again to the same organization and host replaces the profile and ends the earlier grant.
- A call refused for a missing permission names it and, when the sign-in was not given it, prints the
  `neomcps login --scopes ...` that asks for it as well. Nothing widens a sign-in without that command.
- `neomcps scan <domain or URL>` is `StartScan` (`POST /v1/scans`) with only the `url`, then `GetScan`
  (`GET /v1/scans/{id}`) every 2 seconds, as the score page reads a scan that settles, until the status is
  `succeeded` or `failed`, up to `--wait`. Scans live in neo's public scope, so the score is the one
  `<host>/score/<domain>` shows and the command prints that link. It sends no `org_id` and offers no `--force`: neo
  refuses `org_id` from every bearer credential, API keys and OAuth sign-ins alike (`ScanService.StartScan`, "API keys
  always scan publicly"), and ignores `force` without it. How neo answered is read from `StartScan`'s answer before
  waiting, since `GetScan`'s never has `reused`: `reused` on a finished scan is a recent scan neo reused (the note
  says so, with `nextFreshScanAt`), and `reused` on a queued or running scan is one already running that neo shared
  (the note says the command joined it). The progress line (`Scanning <domain>: 13 of 40 checks`) is written to
  standard error only when it is a terminal, redrawn with a carriage return and cleared at the end. A failed scan
  exits with status 1 and neo's `error`; past neo's limit of new scans (429, `QuotaExceeded`) the error report says
  when another can start, as for any refused call. `--json` prints neo's last answer, the finished scan, unchanged:
  `reused` is in it only when `StartScan` answered with a finished scan; a joined scan ends with `GetScan`'s answer.
- `neomcps api <method> <path>` works like `gh api`: `-F/--field key=value` converts `true`, `false`, `null` and
  integers and reads `@file` (`@-` for standard input); `-f/--raw-field` always sends a string. GET, HEAD and DELETE
  put parameters in the query string, other methods send them as a JSON object; `--input file` sends a file (or `-`)
  as the body.
- Answers go to standard output, errors to standard error, decoded from neo's error body (`{code, message, details}`
  with `neo.v1.Refusal`, `neo.v1.QuotaExceeded` and `google.rpc.ErrorInfo` details): the message, the HTTP status,
  the reason, the app link that resolves a refusal, the wait after a rate limit, and the request ID.
- Exit status: 0 on success, 1 on any error, 4 when there are no credentials or the sign-in ended.
- Paths that are URLs are refused, redirects are not followed and no cookies are sent, so a credential only ever goes
  to the host it belongs to. `--timeout` bounds one request (default 30s).
- The browser `neomcps login` opens is the command in `NEOMCPS_BROWSER`, else `BROWSER`, else the system's default
  browser (`open`, `xdg-open`, `rundll32`), as gh reads `GH_BROWSER` and `BROWSER`. The value is split into words
  like gh splits it (spaces separate words; single and double quotes and backslashes keep them together; nothing is
  expanded and no shell runs), and the page's address is added as the last argument:
  `NEOMCPS_BROWSER='open -a "Google Chrome"'`. Its output goes to standard error. A command that cannot start, or
  exits with an error within 3 seconds, makes login show a code to enter instead; one still running after that is
  taken as a browser that opened. The SDK's `auth.loopback` opens its page the same way.

### The generated API client

`cli/internal/api/neo.gen.go` is generated from `spec/openapi.json` by `cli/internal/apigen`, a small generator
written for this spec with the standard library only and registered as a tool in `cli/go.mod` (`go tool apigen`):

```sh
cd cli
go generate ./internal/api
```

- Why not an existing generator: `spec/openapi.json` is Swagger 2.0; oapi-codegen and ogen read OpenAPI 3 only, and
  they, like go-swagger, need a runtime module in the binary. The CLI's modules are limited to cobra, go-keyring and
  the standard library, and the generated code needs nothing else.
- It emits a type per definition (int64 fields decode protojson's quoted numbers, request bodies have pointer fields
  so only the fields set are sent, with `api.Ptr`), a `Client` method per operation with its path parameters, body
  and an `<Op>Params` struct of query and header parameters (`Idempotency-Key`), and `ScopeLabels` from the OAuth
  security definition. Each method's comment names its route and permission.
- It decodes the spec strictly: a keyword, type, format or parameter location it does not handle stops the
  generation, so a newer spec never yields a client that silently drops something.
- `TestGeneratedClientIsCurrent` fails when `neo.gen.go` is not what the spec generates.

### OAuth without golang.org/x/oauth2

The design listed `golang.org/x/oauth2` for its PKCE and device helpers. The CLI does not use it, and `go.mod` does
not require it:

- its device flow polls on real timers, so the polling vectors (85 seconds of waits) could not run in a test;
- its refresh keeps the old refresh token when an answer has none, which would hide a failed rotation (neo always
  rotates, and the CLI treats an answer without a refresh token as invalid, as the vectors say);
- PKCE is two lines of the standard library (`crypto/rand`, `crypto/sha256`).

One token endpoint client (`cli/internal/auth/oauth.go`) serves the code, device and refresh grants and revocation.

### Releases

A release is a `vX.Y.Z` tag pushed to `Neomcps-Devs/neomcps-tools`: `.github/workflows/release.yml` runs GoReleaser
(v2.19 or later; the config checks clean with v2.20.7) from `cli/`. It builds the archives (darwin and linux on amd64
and arm64, windows on amd64) and `checksums.txt`, publishes the GitHub release, and writes the Homebrew cask to
`Neomcps-Devs/homebrew-tap` (`homebrew/README.md`). Locally, `cd cli && goreleaser check`, then
`goreleaser release --snapshot --clean` builds everything into `cli/dist` and publishes nothing.

The npm packages are built from the same `cli/dist`: GoReleaser OSS has no npm publisher, so `npm/scripts/assemble.ts`
writes `@neomcps/cli` and one package per target, all at the release's version, and packs them. For a plain `vX.Y.Z` tag
the workflow's `npm` job publishes them and `@neomcps/sdk` with provenance. Building and checking them, the owner's
one-time steps and the steps of every release: `npm/README.md`.

## Node SDK

Requires bun (install, scripts, tests); the package runs on Node 22 or later with no runtime dependencies.

```sh
cd sdk/node
bun install
bun run check      # tsc --noEmit over src, tests and scripts
bun test
bun run build      # dist/esm and dist/cjs with declarations; fails unless Node loads both
bun run generate [path-or-url]   # regenerate src/client/generated/ from spec/openapi.json (or the path or URL given)
```

Usage, credentials, methods and errors: `sdk/node/README.md`; the package name and publishing: `sdk/README.md`.

## Live checks

The unit tests run against synthetic neos. `make live` runs the CLI and the SDK against a real one, the way a person
uses them: it signs in in the browser and with a code, reads what each sign-in reaches, is refused a permission the
sign-in lacks, signs out, and does the same through the SDK under Node.

```sh
make live HOST=http://app.neo.localhost:24030        # your local neo: you approve in your browser
make live HOST=http://app.neo.localhost:24030 WAIT=10m ORG=wrenslot
NEOMCPS_API_KEY=neo_pat_... make live HOST=...       # also the read commands with an API key
make live-fake                                       # against a synthetic neo, with a fake person approving
```

It needs Go, bun (it builds `sdk/node/dist` first) and Node 22 or later (`NODE=<command>` names it). `HOST` is neo's
app address with its scheme; nothing defaults to production. `WAIT` (default `5m`) is how long each sign-in waits
for its approval; `ORG` is an organization's slug for the consent screen to preselect, and the checks then expect it.

### What it checks

Each check prints one line: `PASS`, `FAIL` or `SKIP`, its name and what it found. A `FAIL` line is followed by the
command, its exit status and its output, indented; lines a command printed while it ran are shown under it as
`      | ...`. `WAIT` lines say that an approval is awaited. The exit status is 0 when nothing failed, 1 when a check
failed, 2 for a mistake in the command line.

1. `preflight`: HOST answers neo's protected resource metadata for itself. Nothing else runs when it does not.
2. `cli build`, `cli version`: the CLI built from `cli/` into the temporary directory.
3. `cli login`: `neomcps login --read-only --insecure-storage --host HOST [--org ORG]` in the browser, read-only
   access. The summary line, the profile, the tokens in `credentials.json` (mode 0600, none in `config.toml`).
   A login that falls back to a code (the browser did not open) fails at once.
4. `cli api GET /v1/access/current`: an OAuth credential for the REST API, of the CLI's first-party client, acting as
   a person (accountEmail), read only, with an expiry; the login line and the profile name agree with it.
5. `cli auth status`: host, credential, account, organization, domains, access, permissions, expiry and id, each as
   `GET /v1/access/current` says. `cli org list`: the one sign-in, selected. `cli domains list --json`: every domain
   listed is one the sign-in reaches.
6. `cli auth token --json`: exactly the fields of `spec/credentials.md`, a Bearer access token for the `api`
   audience valid for over a minute, the profile's host, organization and scopes; neo accepts the token. It is kept
   in memory to see it refused later, never printed.
7. `cli missing permission`: `neomcps api GET /v1/orgs/<org id>/members`, which needs `org.members.read`, a
   permission no preset includes. neo refuses it (`missing_permission`), the CLI names the permission, offers the
   `neomcps login ... --scopes ...` that asks for it, and exits with status 1.
8. The SDK (`sdk/node/scripts/live.mjs`, the built package loaded by its name under Node): `sdk cliProfile`
   (`auth.cliProfile` with the built CLI, on the browser sign-in), `sdk loopback` (`auth.loopback` with its default
   opener), `sdk device` (`auth.device`), and `sdk apiKey` when `NEOMCPS_API_KEY` is set: `access.current` and
   `domains.list` with each. The SDK's own sign-ins are then ended with `neo.signOut()` (`... sign-out`), and neo
   refuses their access tokens (401).
9. `cli logout`: it says it signed out; `org list` shows nothing, `auth status` exits with status 4,
   `credentials.json` holds no tokens, and neo refuses the sign-in's access token (401).
10. `cli login --device`: the CLI prints the code; the suite reads the page that fills it in
    (`verification_uri_complete`) from the CLI's output and hands it to the browser command, or asks you to open
    the page and enter the code. Then `cli logout --local`: deleted from this machine while neo still accepts the
    token; the suite puts the files back and `cli logout` ends the grant for real (401).
11. With `NEOMCPS_API_KEY`: `api GET /v1/access/current` (an `api_key` credential), `auth status` and `domains list
    --json` with the key, and nothing to sign out: `auth token` refuses to print a token, `org list`, `logout` (exit
    status 4) and `logout --all` find no sign-in. Without it these are skipped.

### What it creates and removes

- A temporary directory (`$TMPDIR/neomcps-live-*`): the built CLI, and the CLI's configuration directory
  (`XDG_CONFIG_HOME`) with `config.toml` and the tokens in `credentials.json` (`--insecure-storage`). Your own
  `~/.config/neomcps` and the keychain are never read or written: every command runs without the `NEOMCPS_API_KEY`,
  `NEOMCPS_HOST`, `NEOMCPS_MCP_KEY` and `XDG_CONFIG_HOME` of your environment (the key checks set the key
  themselves). The directory is removed at the end, also after a failure or Ctrl-C.
- Four connections at neo, listed under Account, Integrations while they last: the CLI's browser and device
  sign-ins and the SDK's loopback and device sign-ins. Each is ended by its check. After a failure or Ctrl-C the
  suite signs out of whatever is left (`neomcps logout --all`; the SDK's script ends its own), and says what to
  disconnect in the app if neo cannot be reached then.
- It prints no token or key: every line is redacted (`neo_oat_[redacted]`), and a check fails when a command prints
  one where it should not. The build in `sdk/node/dist` stays, as `bun run build` leaves it.

### Driving it

A driver runs the suite and plays the person; the suite does the checking. neo's `make e2e-tools` does this with an
automated approver.

- Command, from the repository root: `make live HOST=<app url> [WAIT=<duration>] [ORG=<slug>]`, or after
  `make sdk-build`, from `cli/`: `go run ./internal/live -host <app url> -sdk <abs path>/sdk/node/scripts/live.mjs
  [-wait 5m] [-org <slug>] [-node node] [-cli <neomcps binary>]`.
- `NEOMCPS_BROWSER`: the approver, a command split into words as above and run with one URL appended as its last
  argument. No shell runs it; quote a path with spaces. It inherits the suite's environment without
  `NEOMCPS_API_KEY`, `NEOMCPS_HOST` and `NEOMCPS_MCP_KEY`, with the run's own `XDG_CONFIG_HOME`; its output is shown
  indented under the check. It is called four times, in this order:

  | Check | URL | Client (`client_id`) |
  |---|---|---|
  | `cli login` | `HOST/oauth/authorize?...&redirect_uri=http://127.0.0.1:<port>/callback&...` | `HOST/oauth/clients/cli.json` |
  | `sdk loopback` | `HOST/oauth/authorize?...&redirect_uri=http://127.0.0.1:<port>/callback&...` | `HOST/oauth/clients/node-sdk.json` |
  | `sdk device` | `HOST/device?user_code=<code>` (the device authorization's `verification_uri_complete`) | `HOST/oauth/clients/node-sdk.json` |
  | `cli login --device` | `HOST/device?user_code=<code>` | `HOST/oauth/clients/cli.json` |

  No request carries `scope`, so neo offers its read-only preset; `org_hint` is the `ORG` given. For each, the
  approver signs in to neo as the person, approves on the consent screen (any organization, or `ORG`; any domains;
  any expiry; read-only access, the only one offered), and for an authorization URL lets the browser follow neo's
  redirect to the `127.0.0.1` listener: the sign-in ends only when that request arrives. Then it exits 0, or non-zero
  when it could not approve.
- Its exit status: for `cli login`, a non-zero exit within 3 seconds makes the CLI fall back to a code, and the check
  fails at once; later the CLI no longer watches it. For `sdk loopback` a non-zero exit, or a command that cannot
  start, is reported under the check, which then waits out `WAIT`. For the two device checks, a non-zero exit at any
  time fails the check at once. An approver that never approves fails the check after `WAIT`.
- Waiting: before each approval the suite prints `WAIT  <check>: ...`. The browser checks print it before the sign-in
  starts (`approve the sign-in in the browser, up to <wait>`), since an approver may finish before the CLI says it
  waits. With a browser command, the device checks print `WAIT  <check>: approve the code in the browser
  (NEOMCPS_BROWSER opens <url>), up to <wait>`; without one, `WAIT  <check>: open <verification_uri> and enter the
  code <code>, up to <wait>`.
- `BROWSER` is used when `NEOMCPS_BROWSER` is not set; with neither, the system's browser opens the authorization
  pages and the device checks wait for you to enter the code.
- `NEOMCPS_API_KEY` (optional): a personal or service key of the `api` audience; the key checks and `sdk apiKey` run
  only with it.

### Against neo's e2e stack

neo's `make e2e-tools` is this suite's driver against neo's e2e stack (compose project `neo-e2e`, the 242xx ports;
neo's `docs/RUN-MODES.md`, section 2). From a neo checkout, with this repository beside it or named by
`NEOMCPS_TOOLS`:

```sh
make e2e-up                                                           # neo's e2e stack, until it is healthy
make e2e-tools NEOMCPS_TOOLS=../neomcps-tools                         # this suite, with neo approving
make e2e-tools NEOMCPS_TOOLS=../neomcps-tools ORG=quillstack WAIT=2m  # the consent preselects quillstack
make e2e-down                                                         # removes the stack and its volumes
```

It runs `make live HOST=http://app.neo.localhost:24235` here, with:

- `NEOMCPS_BROWSER` naming neo's approver (`webapp/e2e-live/tools/approve.ts`): headless Chromium, signed in as the
  fixture organization's owner (`owner@quillstack.localhost`, organization `quillstack`) and stepped up, approves each
  consent as a person would. It exits 1 when it cannot approve, after cancelling the consent so the sign-in fails at
  once, and 2 for a URL that is not the stack's authorization or device page;
- `NEOMCPS_API_KEY` set to a read-only personal key of the REST API that it mints for the run in the Enterprise
  fixture organization (`acme`, where static keys are allowed) and revokes afterwards.

`ORG` and `WAIT` reach this suite as given. It needs what `make live` needs, and neo's web app dependencies
(`cd webapp && bun install` in neo) for Playwright. The stack keeps running; run it as often as you like, since every
sign-in it makes is ended.

### Why these forms

- The CLI's part is a Go program (`cli/internal/live`, `go run`), not a test behind a build tag: it prints one line
  per check for a person at a terminal, prompts while it waits, and has its own exit status, timeouts and cleanup;
  `go test` would add its own output format, caching and a 10-minute limit. It runs the built binary as a person
  does, and uses the CLI's packages only to read what the binary prints and saves (the API's types, the host rules,
  the configuration file) and to split a browser variable exactly as the CLI does.
- The SDK's part is a plain JavaScript module run by Node: the SDK's users run Node, not bun, and plain JavaScript
  needs no build step on any supported Node. It loads the package by its name, so it checks the build in
  `sdk/node/dist` through the package's exports, as an application would.
- `make live-fake` and `TestSuiteAgainstASyntheticNeo` run the same suite against `cli/internal/neotest`, which
  knows neo's two first-party clients and its `/device` page, with `fakeneo approve` (or the test binary) as the
  person.

## Decisions

- Package names: `@neomcps/sdk` for the SDK; `@neomcps/cli` with the command `neomcps` for the CLI, and its platform
  packages `@neomcps/cli-<os>-<cpu>`. The npm organization `neomcps` owns them all (`npm/README.md`).
- License: MIT (`LICENSE`, copyright Dangerous Minds Lab, LLC), in the CLI's archives and every npm package.
- Homebrew: the tap `Neomcps-Devs/homebrew-tap`, written by GoReleaser's `homebrew_casks` with the repository secret
  `HOMEBREW_TAP_GITHUB_TOKEN`.
- Version tags: one release line. A plain `vX.Y.Z` tag releases the CLI and publishes the SDK at the same version
  (`sdk/node/package.json` must already be at it). If the SDK gets its own release line, give it a distinct tag
  prefix (for example `sdk-node/vX.Y.Z`).
