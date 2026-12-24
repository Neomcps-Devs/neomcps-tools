// A local fake of neo for the SDK's tests (Bun.serve on 127.0.0.1): the two metadata documents, the OAuth endpoints
// (authorize with an automatic consent, token with the three grants, device, revoke) and the REST calls the tests
// make. It follows neo's rules where the SDK depends on them: exact redirect matching with loopback on any port, PKCE
// S256, iss on every redirect, resource choosing the audience (absent meaning the management MCP), single-use codes,
// rotating refresh tokens whose reuse ends the grant, and first-party clients only for the device grant.
import { createHash, randomBytes } from "node:crypto";

export const ORG = { id: "0193f0c2-0000-7000-8000-000000000001", slug: "wrenslot", name: "Wrenslot" };
export const DOMAINS = [{ id: "0193f0c2-0000-7000-8000-0000000000d1", host: "shop.wrenslot.test", name: "Shop" }];

export interface Grant {
  id: string;
  clientId: string;
  audience: "api" | "mcp";
  scope: string;
  revoked: boolean;
}

interface Pending {
  clientId: string;
  redirectUri: string;
  challenge: string;
  audience: "api" | "mcp";
  scope: string;
}

/** What the next authorization does: approve, deny, or approve but name another issuer on the redirect. */
export type Consent = "approve" | "deny" | "wrong-iss";

export interface Seen {
  method: string;
  path: string;
  params: Record<string, string>;
  authorization: string | null;
  userAgent: string | null;
}

const READ_PRESET = "org.read domain.read domain.insights.read";

function token(prefix: string): string {
  return prefix + randomBytes(32).toString("base64url").replace(/[-_]/g, "0").slice(0, 43);
}

export class FakeNeo {
  readonly seen: Seen[] = [];
  readonly grants = new Map<string, Grant>();
  /** Patches of the metadata documents, for discovery refusals. */
  readonly overrides: { resource?: object; mcpResource?: object; server?: object; device?: object } = {};
  /** Client ID Metadata Documents the fake knows besides neo's own, with their registered redirect URIs. */
  readonly clients = new Map<string, string[]>();
  consent: Consent = "approve";
  accessTtlSeconds = 3600;
  /** Polls answered authorization_pending before a device sign-in is approved, or refused with deviceRefusal. */
  devicePending = 1;
  deviceRefusal: string | undefined;
  /** Bearer values the REST calls accept besides issued access tokens (API keys, the CLI's tokens). */
  readonly bearers = new Map<string, Grant>();

  readonly #access = new Map<string, { grant: Grant; expiresAt: number }>();
  readonly #refresh = new Map<string, { grant: Grant; used: boolean }>();
  readonly #codes = new Map<string, { pending: Pending; used: boolean; grant?: Grant }>();
  readonly #devices = new Map<string, { pending: Omit<Pending, "redirectUri" | "challenge">; polls: number }>();
  readonly #server: ReturnType<typeof Bun.serve>;

  constructor() {
    this.#server = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: (req) => this.#handle(req) });
  }

  get origin(): string {
    return this.#server.url.origin;
  }

  stop(): void {
    this.#server.stop(true);
  }

  /** The requests to path (form or query parameters), in order. */
  calls(path: string): Seen[] {
    return this.seen.filter((s) => s.path === path);
  }

  /** Ends every access token without ending the grants (as an hour passing does). */
  expireAccessTokens(): void {
    this.#access.clear();
  }

  #firstParty(): string[] {
    return [`${this.origin}/oauth/clients/cli.json`, `${this.origin}/oauth/clients/node-sdk.json`];
  }

  #redirects(clientId: string): string[] | undefined {
    if (this.#firstParty().includes(clientId)) {
      return ["http://127.0.0.1/callback", "http://[::1]/callback", "http://localhost/callback"];
    }
    return this.clients.get(clientId);
  }

  #audience(resource: string | undefined): "api" | "mcp" | undefined {
    if (resource === undefined || resource === `${this.origin}/v1/mcp`) {
      return "mcp";
    }
    return resource === this.origin ? "api" : undefined;
  }

  #issue(grant: Grant): Response {
    const access = token("neo_oat_");
    const refresh = token("neo_ort_");
    this.#access.set(access, { grant, expiresAt: Date.now() + this.accessTtlSeconds * 1000 });
    this.#refresh.set(refresh, { grant, used: false });
    return Response.json(
      {
        access_token: access,
        token_type: "Bearer",
        expires_in: this.accessTtlSeconds,
        refresh_token: refresh,
        scope: grant.scope,
      },
      { headers: { "cache-control": "no-store" } },
    );
  }

  #grant(p: Omit<Pending, "redirectUri" | "challenge">): Grant {
    const grant = {
      id: crypto.randomUUID(),
      clientId: p.clientId,
      audience: p.audience,
      scope: p.scope,
      revoked: false,
    };
    this.grants.set(grant.id, grant);
    return grant;
  }

  async #handle(req: Request): Promise<Response> {
    const url = new URL(req.url);
    const params: Record<string, string> = Object.fromEntries(url.searchParams);
    if (req.method === "POST" && req.headers.get("content-type") === "application/x-www-form-urlencoded") {
      Object.assign(params, Object.fromEntries(new URLSearchParams(await req.text())));
    }
    this.seen.push({
      method: req.method,
      path: url.pathname,
      params,
      authorization: req.headers.get("authorization"),
      userAgent: req.headers.get("user-agent"),
    });
    const route = `${req.method} ${url.pathname}`;
    const meta = (base: object, patch: object | undefined) => Response.json({ ...base, ...patch });
    switch (route) {
      case "GET /.well-known/oauth-protected-resource":
        return meta({ resource: this.origin, authorization_servers: [this.origin] }, this.overrides.resource);
      case "GET /.well-known/oauth-protected-resource/v1/mcp":
        return meta(
          { resource: `${this.origin}/v1/mcp`, authorization_servers: [this.origin] },
          this.overrides.mcpResource,
        );
      case "GET /.well-known/oauth-authorization-server":
        return meta(
          {
            issuer: this.origin,
            authorization_endpoint: `${this.origin}/oauth/authorize`,
            token_endpoint: `${this.origin}/oauth/token`,
            device_authorization_endpoint: `${this.origin}/oauth/device`,
            revocation_endpoint: `${this.origin}/oauth/revoke`,
            code_challenge_methods_supported: ["S256"],
            authorization_response_iss_parameter_supported: true,
          },
          this.overrides.server,
        );
      case "GET /oauth/authorize":
        return this.#authorize(params);
      case "POST /oauth/token":
        return this.#token(params);
      case "POST /oauth/device":
        return this.#device(params);
      case "POST /oauth/revoke": {
        const grant = this.#refresh.get(params.token ?? "")?.grant ?? this.#access.get(params.token ?? "")?.grant;
        if (grant !== undefined) {
          grant.revoked = true;
        }
        return new Response(null, { status: 200 });
      }
    }
    return this.#rest(req, url);
  }

  #authorize(q: Record<string, string>): Response {
    const registered = this.#redirects(q.client_id ?? "");
    const redirect = q.redirect_uri ?? "";
    const loopback = (r: string) => r.replace(/^(http:\/\/(?:127\.0\.0\.1|\[::1\]|localhost))(:\d+)?\//, "$1/");
    if (registered === undefined || !registered.some((r) => r === redirect || r === loopback(redirect))) {
      return new Response("This app's address is not registered.", { status: 400 });
    }
    const audience = this.#audience(q.resource);
    if (q.response_type !== "code" || q.code_challenge_method !== "S256" || !q.code_challenge || !audience) {
      return new Response("This request is not valid.", { status: 400 });
    }
    const back = new URL(redirect);
    back.searchParams.set("state", q.state ?? "");
    back.searchParams.set("iss", this.consent === "wrong-iss" ? "https://app.pedalbrook.test" : this.origin);
    if (this.consent === "deny") {
      back.searchParams.set("error", "access_denied");
    } else {
      const code = token("neo_oac_");
      const pending = { clientId: q.client_id ?? "", redirectUri: redirect, challenge: q.code_challenge, audience };
      this.#codes.set(code, { pending: { ...pending, scope: q.scope ?? READ_PRESET }, used: false });
      back.searchParams.set("code", code);
    }
    return new Response(null, { status: 302, headers: { location: back.href } });
  }

  #token(f: Record<string, string>): Response {
    const fail = (error: string, status = 400) => Response.json({ error }, { status });
    if (f.resource !== undefined && this.#audience(f.resource) === undefined) {
      return fail("invalid_target");
    }
    switch (f.grant_type) {
      case "authorization_code": {
        const entry = this.#codes.get(f.code ?? "");
        if (entry === undefined) {
          return fail("invalid_grant");
        }
        if (entry.used) {
          if (entry.grant) {
            entry.grant.revoked = true;
          }
          return fail("invalid_grant");
        }
        const p = entry.pending;
        const challenge = createHash("sha256")
          .update(f.code_verifier ?? "")
          .digest("base64url");
        if (f.client_id !== p.clientId || f.redirect_uri !== p.redirectUri || challenge !== p.challenge) {
          return fail("invalid_grant");
        }
        if (this.#audience(f.resource) !== p.audience) {
          return fail("invalid_target");
        }
        entry.used = true;
        entry.grant = this.#grant(p);
        return this.#issue(entry.grant);
      }
      case "refresh_token": {
        const entry = this.#refresh.get(f.refresh_token ?? "");
        if (entry === undefined || entry.grant.revoked) {
          return fail("invalid_grant");
        }
        if (entry.used) {
          entry.grant.revoked = true;
          return fail("invalid_grant");
        }
        if (f.client_id !== entry.grant.clientId) {
          return fail("invalid_client", 401);
        }
        entry.used = true;
        return this.#issue(entry.grant);
      }
      case "urn:ietf:params:oauth:grant-type:device_code": {
        const entry = this.#devices.get(f.device_code ?? "");
        if (entry === undefined) {
          return fail("invalid_grant");
        }
        if (entry.polls++ < this.devicePending) {
          return fail("authorization_pending");
        }
        if (this.deviceRefusal !== undefined) {
          return fail(this.deviceRefusal);
        }
        this.#devices.delete(f.device_code ?? "");
        return this.#issue(this.#grant(entry.pending));
      }
    }
    return fail("unsupported_grant_type");
  }

  #device(f: Record<string, string>): Response {
    if (!this.#firstParty().includes(f.client_id ?? "")) {
      return Response.json({ error: "unauthorized_client" }, { status: 400 });
    }
    const audience = this.#audience(f.resource);
    if (audience === undefined) {
      return Response.json({ error: "invalid_target" }, { status: 400 });
    }
    const deviceCode = token("neo_odc_");
    this.#devices.set(deviceCode, {
      pending: { clientId: f.client_id ?? "", audience, scope: f.scope ?? READ_PRESET },
      polls: 0,
    });
    return Response.json({
      device_code: deviceCode,
      user_code: "BCDF-GHJK",
      verification_uri: `${this.origin}/device`,
      verification_uri_complete: `${this.origin}/device?user_code=BCDF-GHJK`,
      expires_in: 600,
      interval: 1,
      ...this.overrides.device,
    });
  }

  #rest(req: Request, url: URL): Response {
    const bearer = (req.headers.get("authorization") ?? "").replace(/^Bearer /, "");
    const issued = this.#access.get(bearer);
    const grant = issued !== undefined && issued.expiresAt > Date.now() ? issued.grant : this.bearers.get(bearer);
    if (grant === undefined || grant.revoked) {
      return Response.json(
        { code: 16, message: "Sign in again.", details: [] },
        { status: 401, headers: { "x-request-id": "req-401" } },
      );
    }
    if (url.pathname === "/v1/access/current") {
      return Response.json({
        id: grant.id,
        kind: "personal",
        origin: "oauth",
        accountName: "Ana García",
        organization: ORG,
        allDomains: false,
        domains: DOMAINS.map((d) => ({ ...d, available: true })),
        scopes: grant.scope.split(" "),
        audience: grant.audience,
        client: { id: grant.clientId, kind: "first_party" },
      });
    }
    if (url.pathname === `/v1/orgs/${ORG.id}/workspaces`) {
      return Response.json({ domains: DOMAINS, nextPageToken: "" });
    }
    return Response.json({ code: 5, message: "Not found.", details: [] }, { status: 404 });
  }
}

/**
 * A browser for loopback sign-ins: follows the authorization URL to neo's redirect, then visits the loopback
 * callback, as a browser would after the person approved. pages records the text of each page it ended on.
 */
export function browser(): { open: (url: string) => Promise<void>; opened: string[]; pages: string[] } {
  const opened: string[] = [];
  const pages: string[] = [];
  return {
    opened,
    pages,
    open: async (url: string) => {
      opened.push(url);
      const res = await fetch(url, { redirect: "manual" });
      const location = res.headers.get("location");
      if (location === null) {
        pages.push(await res.text());
        return;
      }
      pages.push(await (await fetch(location)).text());
    },
  };
}
