# neomcps

The command line and SDKs for [neo](https://neomcps.com): make your business work for AI agents.

[![ci](https://github.com/Neomcps-Devs/neomcps-tools/actions/workflows/ci.yml/badge.svg)](https://github.com/Neomcps-Devs/neomcps-tools/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[neo](https://neomcps.com) scans a website for AI-agent readiness, generates an MCP server from the business's API,
and gives the business an agent address that agents read and act through. This repository holds the tools that let
you, and the coding agents in your terminal, use neo from scripts, CI and code:

- **`neomcps`**, the command line: sign in with your browser, choose the organization and the domains it may reach,
  then list domains, start builds, or call any operation of neo's REST API.
- **`@neomcps/sdk`**, a typed TypeScript client of the same API for Node 22 or later, with the same sign-in.

> **Status:** preview. The first release is being prepared; until it is out, build the CLI from source (below).

## Install

```sh
brew install neomcps-devs/tap/neomcps      # macOS and Linux
npm install -g @neomcps/cli                # macOS, Linux and Windows, Node 22 or later
npx @neomcps/cli <command>                 # without installing
```

Each [release](https://github.com/Neomcps-Devs/neomcps-tools/releases) also has archives for every platform, with
`checksums.txt`. From source, with Go 1.27 or later:

```sh
go install github.com/Neomcps-Devs/neomcps-tools/cli/cmd/neomcps@latest
```

## Quick start

```sh
neomcps login                      # opens neo's consent screen in your browser
neomcps auth status                # who you act as, the organization, its domains, your permissions
neomcps domains list
neomcps builds start shop.wrenslot.test
neomcps api GET /v1/access/current # any operation of the REST API, like gh api
neomcps logout
```

`neomcps login` asks for read-only access. To do more, name the permissions, for example
`neomcps login --scopes org.read,domain.read,domain.build`. On a machine without a browser, `neomcps login --device`
shows a code to enter on any device. `neomcps --help` lists every command.

### In CI and scripts

Set `NEOMCPS_API_KEY` to an API key instead of signing in. Create a personal key under Account, Integrations in the
app, or, as an organization admin, a service account key under the organization's Access settings.

```sh
NEOMCPS_API_KEY=neo_sa_... neomcps domains list --json
```

## Node SDK

```sh
npm install @neomcps/sdk
```

```ts
import { Neo } from "@neomcps/sdk";

const neo = new Neo(); // NEOMCPS_API_KEY, else the CLI's sign-in

const me = await neo.access.current(); // the account, organization, domains and permissions
const { domains } = await neo.domains.list();
await neo.builds.start({ body: { url: "https://shop.wrenslot.test" }, idempotencyKey: crypto.randomUUID() });
```

Applications sign people in with `auth.loopback()` or `auth.device()`. Credentials, every method and the errors are in
[sdk/node/README.md](sdk/node/README.md).

## How sign-in works

- **You choose what it reaches.** Signing in is OAuth 2.1 with PKCE, in your browser or with a code. On neo's consent
  screen you pick the organization, all or some of its domains, the access and how long it lasts. The connection is
  listed under Account, Integrations, where you can disconnect it at any time, and organization admins can limit
  connected apps with access policies.
- **Tokens stay on your machine.** The CLI keeps them in the system keychain (macOS Keychain, Secret Service, Windows
  Credential Manager) and refreshes them under a lock, so two commands never use the same refresh token.
  Configuration lives in `~/.config/neomcps`, without secrets.
- **A token only goes to the host that issued it.** Requests follow no redirects and send no cookies; plain http is
  accepted for `localhost` only.

## Documentation

- [Connecting apps and agents](https://neomcps.com/docs/connecting-apps-and-agents/): the CLI, the SDK and OAuth
- [API keys and the management MCP](https://neomcps.com/docs/api-keys-and-management-mcp/)
- [neomcps.com](https://neomcps.com): what neo does for a business, pricing, and the agent-readiness score
- [Developing this repository](docs/DEVELOPMENT.md): layout, tests, the live suite and releases

## Repository

| Path | What it is |
| --- | --- |
| [`cli/`](cli) | The `neomcps` command line (Go) and its GoReleaser configuration |
| [`sdk/node/`](sdk/node) | `@neomcps/sdk`, the TypeScript SDK |
| [`npm/`](npm) | The CLI's npm packages: a launcher and one package per platform |
| [`homebrew/`](homebrew) | How the cask in [Neomcps-Devs/homebrew-tap](https://github.com/Neomcps-Devs/homebrew-tap) is written |
| [`spec/`](spec) | What both tools follow: neo's public OpenAPI document, the credential rules, shared OAuth test vectors |

## Development

```sh
make check                                    # every check CI runs: the CLI, its npm packages and the SDK
make live HOST=http://app.neo.localhost:24030 # the CLI and the SDK against a running neo, approved in your browser
```

[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) covers the rest. To report a security issue, see
[neomcps.com/security](https://neomcps.com/security/).

## License

[MIT](LICENSE), copyright Dangerous Minds Lab, LLC.
