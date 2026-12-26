# SDKs

## Plan

One folder per language. Each SDK is a thin client of neo's REST API (https://app.neomcps.com/v1/...) with:

- typed methods generated from neo's public OpenAPI document (`spec/openapi.json`: the operations a credential may
  call), so a new neo release is a regeneration, not a rewrite;
- the CLI's credential model and precedence (`spec/credentials.md`): an option, else `NEOMCPS_API_KEY`, else the
  CLI's sign-in; the same OAuth flows as the CLI, checked against `spec/oauth-vectors.json`;
- the same rules: https only (plain http for localhost), a token sent only to the host that issued it, no redirects
  followed, no cookies, neo's error body decoded into one error type.

Order: `node/` first. Other languages (Python, a public Go package) follow when there is demand; none is started.

## Node (`node/`)

TypeScript, Node 22 or later, ES modules and CommonJS, zero runtime dependencies. Published as `@neomcps/sdk` by
the release workflow from the first release on (`npm/README.md`, "Releasing"). Usage, credentials, methods, errors,
layout and commands: `node/README.md`.

```ts
import { auth, Neo } from "@neomcps/sdk";

const neo = new Neo(); // NEOMCPS_API_KEY, else the CLI's sign-in
const me = await neo.access.current();
const { domains } = await neo.domains.list();
const scan = await neo.scan.wait((await neo.scan.start({ body: { url: "shop.wrenslot.test" } })).id!);
```

### Publishing

The package is `@neomcps/sdk`, MIT like the repository; `node/LICENSE` is a copy of the repository's, because npm
packs the package folder's own (a test keeps them equal). A plain `vX.Y.Z` tag publishes it with provenance, at the
version in `node/package.json`, which must be the tag's. The steps, and the one-time setup: `npm/README.md`,
"Releasing".

The same organization owns the CLI's packages, `@neomcps/cli` and its platform packages `@neomcps/cli-<os>-<cpu>`
(`npm/README.md`).
