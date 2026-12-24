# Credentials

How the `neomcps` CLI and the Node SDK (`@neomcps/sdk`) find a credential and where the CLI keeps its sign-ins. Both
tools follow this file exactly; neo's design is `docs/research/access.md` (sections 6.4 and 6.5) in the neo repository.

## Kinds of credential

| Credential | Looks like | Comes from | Lifetime |
|---|---|---|---|
| Personal API key | `neo_pat_...` | Organization settings, API keys (Enterprise) | until it expires or is revoked |
| Service key | `neo_sa_...` | Organization settings, service keys (Enterprise) | until it expires or is revoked |
| OAuth access token | `neo_oat_...` | `neomcps login`, or an SDK auth flow | 1 hour, refreshed with its refresh token |
| OAuth refresh token | `neo_ort_...` | the same sign-in | single use; rotated on every refresh |

Every credential belongs to one organization and has one audience: `api` (the REST API) or `mcp` (the management
MCP). The CLI and the SDK call the REST API, so they need the `api` audience. A credential of the other audience is
refused by neo with reason `api_key_not_allowed`.

Each credential is sent only as `Authorization: Bearer <credential>`, only to the host it was issued for. Redirects
are not followed and no cookies are sent.

## Precedence

The first of these that is present is used. Nothing later is read, and the two tools never combine sources.

1. **An explicit option.**
   - CLI: `--profile <name>` (or `--org <slug>`, the profile of that organization on the selected host).
   - SDK: the `apiKey`, `auth` or `profile` option of `new Neo({...})`.
2. **`NEOMCPS_API_KEY`.** Used as the bearer as it is. No OAuth runs, no profile is read and nothing is stored. This is
   the path for CI and for service keys.
3. **The selected profile.** `current` in `config.toml` (set by `neomcps login` and `neomcps org use <slug>`).

When none is present the CLI exits with status 4 and says to run `neomcps login` or set `NEOMCPS_API_KEY`; the SDK
throws an error with the same message.

`NEOMCPS_MCP_KEY` is never read by either tool. It is the variable that agent configuration snippets read for
management MCP keys, so the two audiences never mix in one variable.

### The host

1. The `--host` option (SDK: `host`).
2. `NEOMCPS_HOST`.
3. The selected profile's `host` (not with `NEOMCPS_API_KEY`, which reads no profile).
4. `https://app.neomcps.com`.

A host is an origin: scheme, host and optional port, no path. It must be `https`, except a loopback host (`localhost`,
`127.0.0.1`, `[::1]`), which may be `http` for local neo stacks.

The `NEOMCPS_` prefix keeps the tools clear of neo's own server configuration (`NEO_*`) in the same shell.

## Files

The configuration directory is `$XDG_CONFIG_HOME/neomcps` when `XDG_CONFIG_HOME` is set, otherwise
`~/.config/neomcps`, on every operating system. The directory is created with mode 0700.

### config.toml

Non-secret profile data, one table per sign-in. The CLI writes it atomically (a temporary file in the same directory,
then a rename) and keeps keys it does not know.

```toml
# Written by neomcps. Tokens are not in this file.
current = "acme"

[profiles.acme]
host = "https://app.neomcps.com"
org_id = "0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11"
org_slug = "acme"
org_name = "Acme"
account = "ana@acme.test"
grant_id = "0193f6a2-9b40-7e55-8a1d-41c2d9e07f3a"
client_id = "https://app.neomcps.com/oauth/clients/cli.json"
audience = "api"
scopes = ["org.read", "domain.read", "domain.insights.read"]
all_domains = false
domains = ["shop.acme.test"]
default_domain = "shop.acme.test"
expires_at = "2027-03-23T10:00:00Z"
storage = "keychain"

[profiles."acme@localhost:24080"]
host = "http://localhost:24080"
# ...
```

| Key | Meaning |
|---|---|
| `current` | the selected profile's name |
| `host` | the origin the grant was issued by |
| `org_id`, `org_slug`, `org_name` | the grant's organization, from `GET /v1/access/current` |
| `account` | the person the grant acts as (email), shown by `neomcps auth status` |
| `grant_id` | the connection's id (`id` of `GET /v1/access/current`); the person sees it under Account, Integrations |
| `client_id` | the client that signed in, sent again on refresh and revoke |
| `audience` | `api` |
| `scopes` | the approved permission ids (the token response's `scope`) |
| `all_domains`, `domains` | what the grant reaches, as approved on the consent screen |
| `default_domain` | the domain product commands use when none is given |
| `expires_at` | the grant's fixed expiry (RFC 3339, UTC); refreshing never extends it |
| `storage` | where the tokens are: `keychain` or `file` |

A profile is named after its organization's slug. A profile on any host other than `https://app.neomcps.com` is named
`<slug>@<host and port>`, so the same organization slug on two stacks never collides. Signing in again to the same
organization on the same host replaces the profile (the old grant is revoked first).

### Tokens

Tokens are kept in the operating system's keychain (macOS Keychain, Secret Service, Windows Credential Manager): one
item per profile, service `neomcps`, account `<host> <org_id>`, holding this JSON:

```json
{
  "access_token": "neo_oat_...",
  "refresh_token": "neo_ort_...",
  "token_type": "Bearer",
  "expires_at": "2026-12-24T11:00:00Z"
}
```

`expires_at` here is the access token's expiry (the token response's `expires_in` added to the time it was received).

Without a keychain, `neomcps login --insecure-storage` keeps the same items in `credentials.json`, mode 0600, written
atomically. It is never used by default, and `neomcps auth status` says when it is:

```json
{
  "version": 1,
  "items": {
    "https://app.neomcps.com 0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11": {
      "access_token": "neo_oat_...",
      "refresh_token": "neo_ort_...",
      "token_type": "Bearer",
      "expires_at": "2026-12-24T11:00:00Z"
    }
  }
}
```

A file whose mode allows group or other access is refused until it is fixed.

## Refresh has one owner

Refresh tokens rotate, and neo treats a used refresh token presented again as theft: it revokes the whole grant. So
only the CLI refreshes a CLI sign-in, and it does so under a lock:

1. Take an exclusive lock on `refresh.lock` in the configuration directory (`flock`, or `LockFileEx` on Windows).
2. Read the stored tokens again: another process may have refreshed while this one waited. If the access token is
   valid for more than 60 seconds, use it.
3. Otherwise `POST /oauth/token` with `grant_type=refresh_token`, the refresh token and `client_id`; store the new
   pair atomically; release the lock.

A refresh answered `invalid_grant` means the grant ended (revoked, expired or reused). The CLI deletes the tokens,
keeps the profile, and says to run `neomcps login` again.

The SDK never reads or refreshes a CLI sign-in itself. Its `cliProfile` provider (the default when no key is set) runs:

```sh
neomcps auth token --json [--profile <name>] [--host <origin>]
```

which prints, after refreshing if needed:

```json
{
  "access_token": "neo_oat_...",
  "token_type": "Bearer",
  "expires_at": "2026-12-24T11:00:00Z",
  "host": "https://app.neomcps.com",
  "profile": "acme",
  "org_id": "0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11",
  "org_slug": "acme",
  "audience": "api",
  "scope": "org.read domain.read domain.insights.read"
}
```

The token printed is valid for at least 60 seconds. The SDK calls the command again when it is about to expire or
after a 401. With `NEOMCPS_API_KEY` set, the SDK uses the key and never runs the command.

Flows an application runs itself through the SDK (`loopback`, `device`) keep their tokens in the application's own
`store` (`get`, `set`, `delete`, `lock`), never in these files.

## Signing out

`neomcps logout` revokes the grant (`POST /oauth/revoke` with the refresh token and `client_id`; any answer but a
network error counts), then deletes the tokens and the profile. `neomcps logout --all` does this for every profile.
When neo cannot be reached nothing is deleted. `neomcps logout --local` deletes the tokens and the profile without
asking neo, for a host that no longer answers; the grant then stays live until it expires or is disconnected.
A person can also disconnect any sign-in in the app under Account, Integrations; the CLI then sees `invalid_grant` on
its next refresh.
