# @neomcps/sdk

The TypeScript client of neo's REST API and management MCP (https://app.neomcps.com). It runs on Node 22 or later,
as an ES module or CommonJS, with no runtime dependencies. Unpublished: `package.json` has `"private": true`.

```ts
import { auth, Neo } from "@neomcps/sdk";

const neo = new Neo(); // NEOMCPS_API_KEY, else the CLI's sign-in (`neomcps login`)

const me = await neo.access.current(); // account, organization, domains, scopes, audience
const { domains } = await neo.domains.list(); // the organization is the credential's
await neo.builds.start({ body: { url: "https://shop.wrenslot.test" }, idempotencyKey: crypto.randomUUID() });
const scan = await neo.scan.wait((await neo.scan.start({ body: { url: "shop.wrenslot.test" } })).id!);

const ci = new Neo({ apiKey: process.env.NEOMCPS_API_KEY });
const app = new Neo({
  auth: auth.loopback({ clientId: "https://app.wrenslot.test/neo-client.json", scopes: ["org.read", "domain.read"] }),
});
```

## Credentials

The SDK finds its credential exactly as `spec/credentials.md` orders it, the same order as the CLI. The first that
is present is used and nothing later is read:

1. An option of `new Neo({...})`: `apiKey`, `auth` (a provider) or `profile` (a CLI profile by name). Passing more
   than one is a `TypeError`.
2. `NEOMCPS_API_KEY`, used as it is: no OAuth runs, no profile is read, nothing is stored.
3. The CLI's selected profile, through `auth.cliProfile()`.

With none of them, calls throw `NoCredentialsError`: "run `neomcps login`, or set NEOMCPS_API_KEY to a neo API key".
`NEOMCPS_MCP_KEY` is never read; it is the variable agent configurations use for MCP keys.

| Provider | What it sends |
|---|---|
| `auth.apiKey(key)` | a neo API key (`neo_pat_`, `neo_sa_`) as it is |
| `auth.cliProfile({ profile?, command? })` | the CLI's sign-in. It runs `neomcps auth token --json` and runs it again when the token is about to expire or neo refused it. The CLI owns the refresh token (it rotates, and two refreshers would end the grant), so the SDK never reads or refreshes it. The first answer pins the profile and its host. |
| `auth.loopback({ clientId?, redirectUri?, open?, ...sign-in })` | a sign-in in the browser on this machine: authorization code with PKCE (S256), a loopback redirect on a free port, `state` and `iss` checked before the code is read. By default it prints the address on standard error and opens it without waiting: with the command in `NEOMCPS_BROWSER`, else `BROWSER` (split into words like a shell does, without running one; the address is its last argument, its output and any failure go to standard error), else the system browser. `open` replaces both |
| `auth.device({ onCode?, ...sign-in })` | a sign-in confirmed with a code on neo's `/device` page, for machines without a browser. neo offers it to its first-party clients only, so it always uses neo's `node-sdk.json` client |
| `auth.staticToken(token, { expiresAt? })` | an OAuth access token (`neo_oat_`) the application already holds, until it expires |

A provider of your own implements `TokenProvider`: `getToken(context)`, and optionally `refresh(rejected, context)`
and `signOut(context)`. `auth.bearerToken(value, source, details)` makes a token that never prints its secret.

The sign-in options of `loopback` and `device`:

- `audience`: `"api"` (default) for the REST API, or `"mcp"` for the management MCP. One grant is for one surface; an
  application that needs both signs in twice.
- `scopes`: neo's permission ids (the `scopes_supported` of its metadata). Without them neo offers its read-only
  preset. The person chooses on neo's consent page, never more than asked.
- `org`: an organization's slug to preselect on the consent page.
- `store` and `key`: where the tokens are kept (see below) and under which key.

`clientId` is the URL of the application's Client ID Metadata Document. The default, neo's `node-sdk.json` document,
accepts loopback redirects only and is for local tools; installing the SDK never makes an application first-party.

### Token stores

`loopback` and `device` keep their tokens in a `TokenStore`: `get`, `set`, `delete` and `lock(key, fn)`. The default,
`auth.memoryStore()`, lives as long as the process. An application that should stay signed in brings its own (a
database row, a secrets manager). Refreshes, sign-ins and sign-outs run under `lock`, and the tokens are read again
inside it, so concurrent callers never present the same refresh token twice; a store shared by several processes needs
a lock they all honor. The stored shape is the CLI's keychain item: `access_token`, `refresh_token`, `token_type`,
`expires_at`.

A token is renewed when it has a minute or less left. When neo answers `invalid_grant` to a refresh (the person
disconnected the app, the grant expired, or a used refresh token came back), the tokens are deleted and the sign-in
runs again. `neo.signOut()` revokes the grant (RFC 7009) and deletes its tokens; when neo cannot be reached, or names no
revocation endpoint, it throws and keeps them.

### The host

The `host` option, else `NEOMCPS_HOST`, else the host of the CLI's sign-in when that is the credential, else
`https://app.neomcps.com`. A host is an origin; a bare name means https, and plain http is accepted only for loopback
hosts (`localhost`, `*.localhost`, `127.0.0.0/8`, `[::1]`). A token is sent only to the host that issued it.

## Methods

Every operation of `spec/openapi.json` (the operations a credential may call) is a typed method, generated:

- The method is the operationId's first word and the group the rest: `ListDomains` is `neo.domains.list()`,
  `StartBuild` is `neo.builds.start()`. A group is plural when a List operation names the plural (`GetDomain` is
  `neo.domains.get()`), else it keeps the operation's noun (`GetUsage` is `neo.usage.get()`).
- `{orgId}` is filled from `neo.access.current()`, asked once per client: a credential acts in one organization. The
  other path parameters are the leading arguments, in path order: `neo.mcpTools.update(slug, name, { body })`.
- The last argument takes the operation's `query` and `body`, `idempotencyKey` on writes neo can replay, `signal` and
  `headers`.

`neo.raw(method, path, { query, body })` calls any path untyped, like `neomcps api`.

### Scans

What `neomcps scan` does, in three calls:

```ts
const started = await neo.scan.start({ body: { url: "shop.wrenslot.test" } }); // StartScan
const scan = await neo.scan.wait(started.id!, {
  onProgress: (s) => console.error(`${s.status}: ${s.checksDone ?? 0} of ${s.checksTotal} checks`),
});
if (scan.status === "succeeded") {
  console.log(scan.score, scan.grade, scan.gradeLabel, scan.layers);
}
const latest = await neo.scoreReport.get("shop.wrenslot.test"); // GetScoreReport: the latest finished scan
```

- `neo.scan.start` and `neo.scan.get` are generated (`StartScan`, `GetScan`); `neo.scan.wait(id, options)` reads the
  scan every `intervalMs` (default `SCAN_POLL_INTERVAL_MS`, 2 seconds) until it is no longer queued or running, and
  returns the last answer, `succeeded` or `failed` (its `error` says why). It reads the scan once more at `timeoutMs`
  (default `SCAN_WAIT_MS`, 10 minutes), shortening the pause before that read, and throws `NeoTimeoutError` only when
  that read finds it still running; `signal` stops it. `onProgress` receives each answer while the scan runs, and
  `scanActive(scan)` says whether one has yet to finish.
- Scans are public, as on the score page, so the score is the one `{host}/score/{domain}` shows. While a site's
  latest scan is recent neo answers with it, and a scan already running is shared; either way `start`'s answer has
  `reused`. A finished one is a recent scan neo reused (`nextFreshScanAt` says from when a fresh one is possible); a
  queued or running one (`scanActive(started)`) is a scan already running that neo shared. Only `start` says so:
  `get`, and so `wait`, never have `reused`. Fresh scans count toward neo's limit of new scans from one address:
  past it, `start` throws a `NeoError` with status 429, `quota` and `retryAfterSeconds`.
- Leave out `orgId` and `force`: neo refuses `orgId` from every credential (API keys and OAuth sign-ins scan
  publicly) and ignores `force` without it.

## Errors

- `NeoError`: an answer outside 2xx, decoded from neo's error body. `status`, `code` (gRPC) and `codeName`, `reason`
  (the refusal's, such as `credential_paused` or `plan_limit`), `message`, `refusal`, `quota`, `errorInfo`,
  `actionUrl`, `retryAfterSeconds`, `requestId`, `credentialSource`, `body`.
- `OAuthError`: neo's authorization server refused (`error` such as `invalid_grant`, `access_denied`,
  `expired_token`; `description`, `status`, `requestId`).
- `NoCredentialsError`, `NeoTimeoutError`. Option mistakes throw `TypeError`.

After a 401 the client asks the provider once for a new token and retries when it got one. A paused credential
answers 403 `credential_paused` and is not retried: it works again once the cause lifts, with no new sign-in.

## The management MCP

```ts
const agent = new Neo({ auth: auth.loopback({ audience: "mcp" }) });
// For an MCP client library: the URL, and the Authorization header of a fresh token.
const url = agent.mcp.url; // https://app.neomcps.com/v1/mcp
const headers = await agent.mcp.headers();
```

The management MCP takes credentials of the `mcp` audience: an MCP key passed as `apiKey`, or a sign-in with
`audience: "mcp"`. A credential known to be for the REST API (the CLI's sign-in, a sign-in of the `api` audience) is
refused by `mcp.headers()`, and one known to be for the MCP is refused by the REST methods, before anything is sent.

## Layout

```
src/index.ts                 the package's exports
src/auth/                    the credential providers and the precedence
  static.ts                    apiKey, staticToken
  cliprofile.ts                cliProfile (`neomcps auth token --json`)
  oauth.ts                     discovery, PKCE, redirects, the token and device endpoints (spec/oauth-vectors.json)
  session.ts                   a grant the SDK keeps fresh: store, lock, refresh, sign-out
  loopback.ts, device.ts       the two sign-ins
  browser.ts                   the default opener: NEOMCPS_BROWSER, else BROWSER, else the system browser
  store.ts                     TokenStore, memoryStore
  resolve.ts                   the precedence of spec/credentials.md
src/client/neo.ts            Neo: access.current, the generated methods, scan.wait, raw, mcp, signOut
src/client/generated/        generated by scripts/generate.ts from spec/openapi.json, do not edit
src/errors.ts, http.ts, host.ts, env.ts, version.ts
scripts/generate.ts          the generator
scripts/build.ts             dist/esm and dist/cjs, then loads both in Node
scripts/live.mjs             the SDK's part of the live suite (make live at the repository root), run by Node
test/                        bun tests: spec/oauth-vectors.json, a fake neo (Bun.serve), a fake CLI, a mocked fetch
```

## Commands

```sh
bun install
bun run check                     # tsc --noEmit, including compile-time checks of the generated methods
bun test
bun run build                     # dist/esm and dist/cjs with declarations; fails unless Node loads both
bun run generate                  # from spec/openapi.json
bun run generate ../../../neo/gen/openapi/neo.public.swagger.json   # from a local neo checkout
```

`make live HOST=<app url>` at the repository root runs the SDK against a running neo, under Node, after building it:
`auth.cliProfile`, `auth.loopback`, `auth.device` and `auth.apiKey` (docs/DEVELOPMENT.md, "Live checks").

neo publishes Swagger 2.0 (protoc-gen-openapiv2) and openapi-typescript reads OpenAPI 3, so the generator converts
with swagger2openapi first. TypeScript is pinned to 5.9: openapi-typescript 7 builds its output with the TypeScript 5
compiler API, which the TypeScript 7 package no longer has.
