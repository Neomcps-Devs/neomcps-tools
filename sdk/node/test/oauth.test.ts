// The SDK's own sign-ins (auth.loopback, auth.device) against a local fake neo.
import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import { auth, type DeviceCode, Neo, OAuthError, type StoredTokens, type TokenStore } from "../src/index.js";
import { browser, DOMAINS, FakeNeo, ORG } from "./fakeneo.js";

let fake: FakeNeo;

beforeEach(() => {
  fake = new FakeNeo();
});

afterEach(() => {
  fake.stop();
});

/** A store that records what was kept, for assertions. */
function recordingStore(): TokenStore & { items: Map<string, StoredTokens> } {
  const inner = auth.memoryStore();
  const items = new Map<string, StoredTokens>();
  return {
    items,
    get: (key) => inner.get(key),
    set: async (key, tokens) => {
      items.set(key, tokens);
      await inner.set(key, tokens);
    },
    delete: async (key) => {
      items.delete(key);
      await inner.delete(key);
    },
    lock: (key, fn) => inner.lock(key, fn),
  };
}

describe("loopback", () => {
  test("signs in, then fills the organization from access.current", async () => {
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: b.open }), env: {} });

    const me = await neo.access.current();
    expect(me.organization).toEqual(ORG);
    const page = await neo.domains.list();
    expect(page.domains).toEqual(DOMAINS);
    expect(b.pages).toEqual(["Signed in to neo. You can close this tab.\n"]);

    const [authorize] = fake.calls("/oauth/authorize");
    const q = authorize!.params;
    expect(q.client_id).toBe(`${fake.origin}/oauth/clients/node-sdk.json`);
    expect(q.redirect_uri).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/callback$/);
    expect(q.response_type).toBe("code");
    expect(q.code_challenge_method).toBe("S256");
    expect(q.resource).toBe(fake.origin);
    expect(q.state).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(q.scope).toBeUndefined();
    expect(q.org_hint).toBeUndefined();

    const [exchange] = fake.calls("/oauth/token");
    expect(exchange!.params).toMatchObject({
      grant_type: "authorization_code",
      redirect_uri: q.redirect_uri,
      client_id: q.client_id,
      resource: fake.origin,
    });
    expect(exchange!.params.code_verifier).toHaveLength(43);

    expect(fake.calls("/v1/access/current")).toHaveLength(1);
    expect(fake.calls(`/v1/orgs/${ORG.id}/workspaces`)[0]!.authorization).toMatch(/^Bearer neo_oat_/);
  });

  test("an application's own client, scopes and organization hint; the store keeps the sign-in", async () => {
    const clientId = "https://wrenslot.test/neo-client.json";
    fake.clients.set(clientId, ["http://localhost/oauth/done"]);
    const store = recordingStore();
    const b = browser();
    const options = {
      clientId,
      redirectUri: "http://localhost/oauth/done",
      scopes: ["org.read", "domain.read"],
      org: "wrenslot",
      store,
      open: b.open,
    };
    await new Neo({ host: fake.origin, auth: auth.loopback(options), env: {} }).access.current();

    const q = fake.calls("/oauth/authorize")[0]!.params;
    expect(q.client_id).toBe(clientId);
    expect(q.redirect_uri).toMatch(/^http:\/\/localhost:\d+\/oauth\/done$/);
    expect(q.scope).toBe("org.read domain.read");
    expect(q.org_hint).toBe("wrenslot");
    expect([...store.items.keys()]).toEqual([`${fake.origin} ${clientId} api`]);

    // Another client on the same store uses the kept tokens: no second sign-in.
    const again = new Neo({ host: fake.origin, auth: auth.loopback(options), env: {} });
    await again.domains.list();
    expect(b.opened).toHaveLength(1);
  });

  test("an expiring access token is refreshed under the lock, and the refresh token rotates", async () => {
    fake.accessTtlSeconds = 30; // under the minute the SDK keeps in hand: every use refreshes
    const store = recordingStore();
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ store, open: b.open }), env: {} });
    await neo.access.current();
    const first = [...store.items.values()][0]!;

    await Promise.all([neo.domains.list(), neo.domains.list(), neo.domains.list()]);
    const refreshes = fake.calls("/oauth/token").filter((c) => c.params.grant_type === "refresh_token");
    expect(refreshes.length).toBeGreaterThanOrEqual(1);
    expect(refreshes[0]!.params.refresh_token).toBe(first.refresh_token);
    expect(new Set(refreshes.map((r) => r.params.refresh_token)).size).toBe(refreshes.length);
    expect([...fake.grants.values()].every((g) => !g.revoked)).toBe(true);
    expect([...store.items.values()][0]!.refresh_token).not.toBe(first.refresh_token);
    expect(b.opened).toHaveLength(1);
  });

  test("a 401 refreshes once and retries", async () => {
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: b.open }), env: {} });
    await neo.access.current();
    fake.expireAccessTokens();

    expect((await neo.domains.list()).domains).toEqual(DOMAINS);
    const lists = fake.calls(`/v1/orgs/${ORG.id}/workspaces`);
    expect(lists).toHaveLength(2);
    expect(lists[0]!.authorization).not.toBe(lists[1]!.authorization);
    expect(fake.calls("/oauth/token").map((c) => c.params.grant_type)).toEqual(["authorization_code", "refresh_token"]);
  });

  test("a grant that ended (invalid_grant) is forgotten and the person signs in again", async () => {
    const store = recordingStore();
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ store, open: b.open }), env: {} });
    await neo.access.current();
    for (const grant of fake.grants.values()) {
      grant.revoked = true;
    }

    await neo.domains.list();
    expect(b.opened).toHaveLength(2);
    expect(fake.grants.size).toBe(2);
    expect(store.items.size).toBe(1);
  });

  test("concurrent calls share one sign-in", async () => {
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: b.open }), env: {} });
    await Promise.all([neo.access.current(), neo.domains.list(), neo.raw("GET", "/v1/access/current")]);
    expect(b.opened).toHaveLength(1);
    expect(fake.calls("/oauth/token")).toHaveLength(1);
  });

  test("an answer with another state is refused and the wait goes on", async () => {
    const b = browser();
    const open = async (url: string) => {
      const redirect = new URL(new URL(url).searchParams.get("redirect_uri")!);
      redirect.search = new URLSearchParams({ code: "neo_oac_forged", state: "other", iss: fake.origin }).toString();
      const forged = await fetch(redirect);
      expect(forged.status).toBe(400);
      expect(await forged.text()).toBe("This answer is not for the sign-in this app started.\n");
      const elsewhere = await fetch(redirect, { headers: { host: `localhost:${redirect.port}` } });
      expect(elsewhere.status).toBe(404);
      await b.open(url);
    };
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open }), env: {} });
    expect((await neo.access.current()).organization?.slug).toBe("wrenslot");
    expect(fake.calls("/oauth/token")).toHaveLength(1);
  });

  test("an answer naming another issuer ends the sign-in", async () => {
    fake.consent = "wrong-iss";
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: browser().open }), env: {} });
    await expect(neo.access.current()).rejects.toThrow("the sign-in's answer was refused: its iss");
    expect(fake.calls("/oauth/token")).toHaveLength(0);
  });

  test("a refused consent is an OAuthError", async () => {
    fake.consent = "deny";
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: b.open }), env: {} });
    const err = await neo.access.current().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(OAuthError);
    expect((err as OAuthError).error).toBe("access_denied");
    expect(b.pages[0]).toContain("The sign-in did not finish: access_denied");
  });

  test("signOut revokes the grant and forgets it; the next call signs in again", async () => {
    const store = recordingStore();
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ store, open: b.open }), env: {} });
    await neo.access.current();
    const kept = [...store.items.values()][0]!;

    await neo.signOut();
    const [revoke] = fake.calls("/oauth/revoke");
    expect(revoke!.params).toEqual({
      token: kept.refresh_token,
      token_type_hint: "refresh_token",
      client_id: `${fake.origin}/oauth/clients/node-sdk.json`,
    });
    expect(store.items.size).toBe(0);
    expect([...fake.grants.values()][0]!.revoked).toBe(true);

    await neo.access.current();
    expect(b.opened).toHaveLength(2);
    expect(fake.calls("/v1/access/current")).toHaveLength(2);
  });

  test("signOut keeps a sign-in neo offers no way to revoke", async () => {
    fake.overrides.server = { revocation_endpoint: undefined };
    const store = recordingStore();
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ store, open: b.open }), env: {} });
    await neo.access.current();

    await expect(neo.signOut()).rejects.toThrow(`${fake.origin} names no revocation endpoint: the sign-in is kept`);
    expect(store.items.size).toBe(1);
    expect([...fake.grants.values()][0]!.revoked).toBe(false);
  });

  test("an aborted sign-in stops listening", async () => {
    const controller = new AbortController();
    let redirect = "";
    const open = (url: string) => {
      redirect = new URL(url).searchParams.get("redirect_uri") ?? "";
      controller.abort(new Error("the person closed the app"));
    };
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open }), env: {} });
    await expect(neo.access.current({ signal: controller.signal })).rejects.toThrow("the person closed the app");
    await expect(fetch(redirect)).rejects.toThrow();
  });

  test("a redirect URI that is not loopback is refused", () => {
    for (const redirectUri of ["https://wrenslot.test/callback", "http://127.0.0.2/callback", "http://[::1]/cb?x=1"]) {
      expect(() => auth.loopback({ redirectUri })).toThrow("is not a loopback redirect URI");
    }
    expect(() => auth.loopback({ clientId: "wrenslot client" })).toThrow(TypeError);
    expect(() => auth.loopback({ scopes: ["org.read domain.read"] })).toThrow("is not a scope");
  });
});

describe("audiences", () => {
  test("a sign-in for the management MCP sends its resource; neo.mcp gives its URL and header", async () => {
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ audience: "mcp", open: browser().open }), env: {} });
    expect(neo.mcp.url).toBe(`${fake.origin}/v1/mcp`);
    const headers = await neo.mcp.headers();
    expect(headers.authorization).toMatch(/^Bearer neo_oat_/);
    expect(fake.calls("/.well-known/oauth-protected-resource/v1/mcp")).toHaveLength(1);
    expect(fake.calls("/oauth/authorize")[0]!.params.resource).toBe(`${fake.origin}/v1/mcp`);
    expect([...fake.grants.values()][0]!.audience).toBe("mcp");

    await expect(neo.domains.list()).rejects.toThrow("is for the management MCP");
    expect(fake.calls("/v1/access/current")).toHaveLength(0);
  });

  test("a REST credential is refused by neo.mcp.headers", async () => {
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: browser().open }), env: {} });
    await expect(neo.mcp.headers()).rejects.toThrow("auth.loopback is for neo's REST API");
  });
});

describe("device", () => {
  test("shows the code, polls until approved, and uses neo's own client", async () => {
    const codes: DeviceCode[] = [];
    const neo = new Neo({
      host: fake.origin,
      auth: auth.device({ onCode: (c) => void codes.push(c), scopes: ["org.read"] }),
      env: {},
    });
    expect((await neo.access.current()).scopes).toEqual(["org.read"]);

    expect(codes).toHaveLength(1);
    expect(codes[0]).toMatchObject({
      userCode: "BCDF-GHJK",
      verificationUri: `${fake.origin}/device`,
      verificationUriComplete: `${fake.origin}/device?user_code=BCDF-GHJK`,
    });
    const [device] = fake.calls("/oauth/device");
    expect(device!.params).toEqual({
      client_id: `${fake.origin}/oauth/clients/node-sdk.json`,
      scope: "org.read",
      resource: fake.origin,
    });
    const polls = fake.calls("/oauth/token");
    expect(polls.map((p) => p.params.grant_type)).toEqual([
      "urn:ietf:params:oauth:grant-type:device_code",
      "urn:ietf:params:oauth:grant-type:device_code",
    ]);
  });

  test("a verification page on another site is never shown", async () => {
    fake.overrides.device = { verification_uri: "https://fernstat.test/device", verification_uri_complete: undefined };
    let shown = false;
    const neo = new Neo({ host: fake.origin, auth: auth.device({ onCode: () => void (shown = true) }), env: {} });
    await expect(neo.access.current()).rejects.toThrow(`the verification page is not on ${fake.origin}`);
    expect(shown).toBe(false);
  });

  test("a code the person refused ends the sign-in with access_denied", async () => {
    fake.deviceRefusal = "access_denied";
    const neo = new Neo({ host: fake.origin, auth: auth.device({ onCode: () => {} }), env: {} });
    const err = await neo.access.current().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(OAuthError);
    expect((err as OAuthError).error).toBe("access_denied");
    expect(fake.calls("/oauth/token")).toHaveLength(2);
    expect(fake.grants.size).toBe(0);
  });
});

describe("discovery", () => {
  const cases: Array<[string, () => void, string]> = [
    [
      "the resource is not the host",
      () => (fake.overrides.resource = { resource: "https://app.pedalbrook.test" }),
      "describes the resource",
    ],
    [
      "the authorization server is elsewhere",
      () => (fake.overrides.resource = { authorization_servers: ["https://app.pedalbrook.test"] }),
      "is not on",
    ],
    [
      "the issuer differs",
      () => (fake.overrides.server = { issuer: "https://app.pedalbrook.test" }),
      "names the issuer",
    ],
    ["no S256", () => (fake.overrides.server = { code_challenge_methods_supported: ["plain"] }), "S256"],
    [
      "no iss on redirects",
      () => (fake.overrides.server = { authorization_response_iss_parameter_supported: false }),
      "RFC 9207",
    ],
    [
      "the token endpoint is elsewhere",
      () => (fake.overrides.server = { token_endpoint: "https://app.pedalbrook.test/oauth/token" }),
      "token_endpoint",
    ],
  ];
  test.each(cases)("refused: %s", async (_, patch, message) => {
    patch();
    const b = browser();
    const neo = new Neo({ host: fake.origin, auth: auth.loopback({ open: b.open }), env: {} });
    await expect(neo.access.current()).rejects.toThrow(message);
    expect(b.opened).toHaveLength(0);
  });
});
