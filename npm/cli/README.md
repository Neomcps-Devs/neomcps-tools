# @neomcps/cli

`neomcps`, the command line for neo (https://neomcps.com): sign in, then scan sites for AI-agent readiness, manage
your organization's domains and builds, or call any operation of neo's REST API.

```sh
npm install -g @neomcps/cli
neomcps login
neomcps scan shop.wrenslot.test
```

Or run it without installing: `npx @neomcps/cli <command>`. It needs Node 22 or later.

```sh
neomcps login                               # browser, read-only access by default
neomcps login --device                      # a code to enter on any device
neomcps auth status                         # who the credential acts as, its organization, domains, permissions
neomcps scan <domain or URL>                # the site's score, grade and layers, and the report link
neomcps domains list
neomcps domains registry [domain]           # the MCP Registry listing and the TXT record to add
neomcps builds start [domain]
neomcps api GET /v1/orgs/acme/workspaces -F pageSize=10
neomcps --help
```

Every command that calls neo needs a sign-in or, for CI and service accounts, `NEOMCPS_API_KEY` set to an API key.

## How it installs

`neomcps` is a Go binary. This package holds a small launcher, and the binary of each platform is in its own package,
which npm installs as an optional dependency on a matching machine only. Nothing is downloaded or run at install
time.

| Platform | Package |
|---|---|
| macOS, Apple silicon | `@neomcps/cli-darwin-arm64` |
| macOS, Intel | `@neomcps/cli-darwin-x64` |
| Linux, arm64 | `@neomcps/cli-linux-arm64` |
| Linux, x64 | `@neomcps/cli-linux-x64` |
| Windows, x64 | `@neomcps/cli-win32-x64` |

An install that omits optional dependencies (`--omit=optional`, `--no-optional`) has no binary, and `neomcps` says
which package is missing. On other platforms, build it from source:
https://github.com/Neomcps-Devs/neomcps-tools#cli.

On macOS and Linux it is also on Homebrew: `brew install neomcps-devs/tap/neomcps`.

## License

[MIT](https://github.com/Neomcps-Devs/neomcps-tools/blob/main/LICENSE), copyright Dangerous Minds Lab, LLC. More about neo at
[neomcps.com](https://neomcps.com).
