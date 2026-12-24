import { describe, expect, test } from "bun:test";
import {
  auth,
  type CurrentAccess,
  type ListDomainsResponse,
  Neo,
  NeoError,
  NeoTimeoutError,
  type Token,
  type TokenProvider,
  USER_AGENT,
} from "../src/index.js";
import { ACCESS, type Call, json, mockFetch, ORGANIZATION, TEST_KEY } from "./helpers.js";

/** A client with an API key whose fetch answers GET /v1/access/current with ACCESS and the rest with handler. */
function client(handler: (call: Call) => Response | Promise<Response> = () => json(200, {}), env = {}) {
  const mock = mockFetch((call) => (call.url.pathname === "/v1/access/current" ? json(200, ACCESS) : handler(call)));
  const c = new Neo({ fetch: mock.fetch, env: { NEOMCPS_API_KEY: TEST_KEY, ...env } });
  return { neo: c, calls: mock.calls };
}

describe("generated methods", () => {
  test("the organization comes from access.current, asked once", async () => {
    const { neo, calls } = client(() => json(200, ORGANIZATION));
    const org = await neo.organization.get();
    expect(org.slug).toBe("wrenslot");
    await neo.organization.get();

    expect(calls.map((c) => `${c.method} ${c.url.href}`)).toEqual([
      "GET https://app.neomcps.com/v1/access/current",
      `GET https://app.neomcps.com/v1/orgs/${ORGANIZATION.id}`,
      `GET https://app.neomcps.com/v1/orgs/${ORGANIZATION.id}`,
    ]);
    const call = calls[1]!;
    expect(call.headers.get("authorization")).toBe(`Bearer ${TEST_KEY}`);
    expect(call.headers.get("user-agent")).toBe(USER_AGENT);
    expect(call.headers.get("accept")).toBe("application/json");
    expect(call.headers.get("content-type")).toBeNull();
    expect(call.headers.get("cookie")).toBeNull();
    expect(call.init.redirect).toBe("manual");
    expect(call.init.credentials).toBe("omit");
  });

  test("a method without {orgId} does not ask access.current", async () => {
    const { neo, calls } = client(() => json(200, { id: "d1", host: "shop.wrenslot.test" }));
    expect((await neo.domains.get("d1")).host).toBe("shop.wrenslot.test");
    expect(calls.map((c) => c.url.pathname)).toEqual(["/v1/workspaces/d1"]);
  });

  test("path parameters are escaped as one segment each, in path order", async () => {
    const { neo, calls } = client();
    await neo.domains.get("fern/stat");
    await neo.mcpTools.update("wrenslot-shop", "find order", { body: { description: "Finds an order." } });
    expect(calls[0]!.url.pathname).toBe("/v1/workspaces/fern%2Fstat");
    expect(calls[1]!.url.pathname).toBe("/v1/mcp-servers/wrenslot-shop/tools/find%20order");
    expect(calls[1]!.method).toBe("PATCH");
    expect(JSON.parse(calls[1]!.body ?? "")).toEqual({ description: "Finds an order." });
  });

  test("a query, a body and an idempotency key", async () => {
    const { neo, calls } = client((call) =>
      call.url.pathname.endsWith("/workspaces")
        ? json(200, { domains: [{ host: "shop.wrenslot.test" }], nextPageToken: "" })
        : json(200, { id: "b1" }),
    );
    const page: ListDomainsResponse = await neo.domains.list({ query: { pageSize: 2, includeDrafts: true } });
    expect(page.domains?.[0]?.host).toBe("shop.wrenslot.test");
    expect(calls[1]!.url.searchParams.get("pageSize")).toBe("2");
    expect(calls[1]!.url.searchParams.get("includeDrafts")).toBe("true");

    await neo.builds.start({ body: { url: "https://shop.wrenslot.test" }, idempotencyKey: "build-1" });
    const start = calls[2]!;
    expect(start.method).toBe("POST");
    expect(start.url.pathname).toBe("/v1/builds");
    expect(start.headers.get("idempotency-key")).toBe("build-1");
    expect(start.headers.get("content-type")).toBe("application/json");
  });

  test("access.current is kept, but not a failure", async () => {
    let fail = true;
    const mock = mockFetch(() => (fail ? json(503, { code: 14, message: "Try again." }) : json(200, ACCESS)));
    const neo = new Neo({ fetch: mock.fetch, env: { NEOMCPS_API_KEY: TEST_KEY } });
    await expect(neo.access.current()).rejects.toBeInstanceOf(NeoError);
    fail = false;
    const me: CurrentAccess = await neo.access.current();
    expect(me.organization?.id).toBe(ORGANIZATION.id);
    await neo.access.current();
    expect(mock.calls).toHaveLength(2);
  });
});

describe("raw", () => {
  test("takes a concrete path, repeats array queries and returns text that is not JSON", async () => {
    const { neo, calls } = client(() => new Response("plain answer", { status: 200 }));
    const out = await neo.raw("get", "v1/runs/r1?x=1", { query: { tag: ["a", "b"], skip: undefined } });
    expect(out).toBe("plain answer");
    expect(calls[0]!.url.search).toBe("?x=1&tag=a&tag=b");
  });

  test("an empty answer is undefined", async () => {
    const { neo } = client(() => new Response(null, { status: 200 }));
    expect(await neo.raw("DELETE", "/v1/mcp-servers/wrenslot-shop/tools/t1")).toBeUndefined();
  });

  test("a path that names another host is refused before anything is sent", async () => {
    const { neo, calls } = client();
    for (const p of ["https://wrenslot.test/v1/x", "//wrenslot.test/v1/x", " "]) {
      await expect(neo.raw("GET", p)).rejects.toBeInstanceOf(TypeError);
    }
    await expect(neo.raw("GE T", "/v1/x")).rejects.toThrow("is not an HTTP method");
    expect(calls).toHaveLength(0);
  });

  test("a missing path parameter, or one that names another route, is refused", async () => {
    const { neo, calls } = client();
    await expect(neo.domains.get("")).rejects.toThrow("path parameter domainId is missing");
    for (const id of [".", ".."]) {
      await expect(neo.domains.get(id)).rejects.toThrow(`path parameter domainId: "${id}" is not a valid domainId`);
    }
    expect(calls).toHaveLength(0);
  });
});

describe("errors", () => {
  test("a refusal becomes a NeoError with neo's code, reason, message and request id", async () => {
    const { neo } = client(() =>
      json(
        403,
        {
          code: 7,
          message: "This connection is paused by an organization policy.",
          details: [
            {
              "@type": "type.googleapis.com/neo.v1.Refusal",
              reason: "credential_paused",
              message: "This connection is paused by an organization policy.",
              actionLabel: "",
              actionPath: "",
              params: { reason: "org_policy" },
            },
          ],
        },
        { "x-request-id": "req-7" },
      ),
    );
    const err = await neo.domains.list().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(NeoError);
    const e = err as NeoError;
    expect(e.message).toBe("This connection is paused by an organization policy. (HTTP 403, credential_paused)");
    expect(e.status).toBe(403);
    expect(e.code).toBe(7);
    expect(e.codeName).toBe("permission_denied");
    expect(e.reason).toBe("credential_paused");
    expect(e.refusal?.params).toEqual({ reason: "org_policy" });
    expect(e.requestId).toBe("req-7");
    expect(e.actionUrl).toBeUndefined();
  });

  test("a plan refusal links to the app on the same host", async () => {
    const { neo } = client(() =>
      json(409, {
        code: 9,
        message: "Your plan has 1 domain.",
        details: [
          {
            "@type": "type.googleapis.com/neo.v1.Refusal",
            reason: "plan_limit",
            message: "Your plan has 1 domain.",
            actionLabel: "See plans",
            actionPath: "/o/wrenslot/settings/billing?plan=pro",
            plan: { reason: "plan_limit", key: "domains", limit: "1", used: "1" },
          },
        ],
      }),
    );
    const e = (await neo.builds.start({ body: {} }).catch((x: unknown) => x)) as NeoError;
    expect(e.refusal?.plan?.limit).toBe("1");
    expect(e.actionUrl).toBe("https://app.neomcps.com/o/wrenslot/settings/billing?plan=pro");
  });

  test("rate limits carry the wait", async () => {
    const quota = {
      code: 8,
      message: "Too many builds.",
      details: [{ "@type": "type.googleapis.com/neo.v1.QuotaExceeded", kind: "build", retryAfterSeconds: "720" }],
    };
    let e = (await client(() => json(429, quota))
      .neo.builds.start({ body: {} })
      .catch((x: unknown) => x)) as NeoError;
    expect(e.quota?.kind).toBe("build");
    expect(e.retryAfterSeconds).toBe(720);

    const plain = { code: 8, message: "Slow down.", details: [] };
    e = (await client(() => json(429, plain, { "retry-after": "30" }))
      .neo.raw("GET", "/v1/x")
      .catch((x) => x)) as NeoError;
    expect(e.retryAfterSeconds).toBe(30);
    expect(e.codeName).toBe("resource_exhausted");
  });

  test("an answer that is not neo's body keeps the status text", async () => {
    const { neo } = client(() => new Response("<html>bad gateway</html>", { status: 502 }));
    const e = (await neo.raw("GET", "/v1/x").catch((x: unknown) => x)) as NeoError;
    expect(e.message).toBe("Bad gateway (HTTP 502)");
    expect(e.code).toBeUndefined();
    expect(e.body).toBe("<html>bad gateway</html>");
  });

  test("a redirect is not followed", async () => {
    const { neo, calls } = client(
      () => new Response(null, { status: 302, headers: { location: "https://elsewhere.test/v1/x" } }),
    );
    const e = (await neo.raw("GET", "/v1/x").catch((x: unknown) => x)) as NeoError;
    expect(e.status).toBe(302);
    expect(e.location).toBe("https://elsewhere.test/v1/x");
    expect(calls).toHaveLength(1);
  });

  test("a request without an answer times out", async () => {
    const mock = mockFetch(
      (call) =>
        new Promise<Response>((_, reject) => {
          const signal = call.init.signal!;
          signal.addEventListener("abort", () => reject(signal.reason));
        }),
    );
    const neo = new Neo({ fetch: mock.fetch, env: { NEOMCPS_API_KEY: TEST_KEY }, timeoutMs: 20 });
    const e = await neo.raw("GET", "/v1/x").catch((x: unknown) => x);
    expect(e).toBeInstanceOf(NeoTimeoutError);
    expect((e as Error).message).toBe("GET /v1/x: no answer within 20 ms");
  });
});

describe("credentials", () => {
  test("a provider that can refresh renews a refused token once", async () => {
    let refreshes = 0;
    const provider: TokenProvider = {
      getToken: async () => auth.bearerToken("stale", "test login"),
      refresh: async (rejected: Token) => {
        refreshes++;
        expect(rejected.value).toBe("stale");
        return auth.bearerToken("fresh", "test login");
      },
    };
    const mock = mockFetch((call) =>
      call.headers.get("authorization") === "Bearer fresh"
        ? json(200, { id: "d1" })
        : json(401, { code: 16, message: "expired", details: [] }),
    );
    const neo = new Neo({ fetch: mock.fetch, auth: provider, env: {} });
    await neo.domains.update("d1", { body: { name: "W" } });
    expect(refreshes).toBe(1);
    expect(mock.calls.map((x) => x.headers.get("authorization"))).toEqual(["Bearer stale", "Bearer fresh"]);
    expect(mock.calls[1]!.body).toBe(JSON.stringify({ name: "W" }));

    const refused = mockFetch(() => json(401, { code: 16, message: "expired", details: [] }));
    const again = new Neo({ fetch: refused.fetch, auth: provider, env: {} });
    const e = (await again.raw("GET", "/v1/x").catch((x: unknown) => x)) as NeoError;
    expect(e.status).toBe(401);
    expect(e.credentialSource).toBe("test login");
    expect(refused.calls).toHaveLength(2);
  });

  test("an API key is never refreshed", async () => {
    const { neo, calls } = client(() => json(401, { code: 16, message: "the credential was not accepted" }));
    const e = (await neo.raw("GET", "/v1/x").catch((x: unknown) => x)) as NeoError;
    expect(e.credentialSource).toBe("NEOMCPS_API_KEY");
    expect(calls).toHaveLength(1);
  });

  test("the apiKey option wins over the environment", async () => {
    const other = "neo_sa_0123456789abcdefghijABCDEFGHIJ0123456789abc";
    const mock = mockFetch(() => json(200, {}));
    await new Neo({ fetch: mock.fetch, apiKey: other, env: { NEOMCPS_API_KEY: TEST_KEY } }).raw("GET", "/v1/x");
    expect(mock.calls[0]!.headers.get("authorization")).toBe(`Bearer ${other}`);
  });

  test("signOut needs a sign-in the SDK ran", async () => {
    await expect(client().neo.signOut()).rejects.toThrow("`neomcps logout`");
  });

  test("neo.mcp: the URL on the client's host and an MCP key's header", async () => {
    const neo = new Neo({ host: "http://localhost:24080", apiKey: TEST_KEY, env: {} });
    expect(neo.mcp.url).toBe("http://localhost:24080/v1/mcp");
    expect(await neo.mcp.headers()).toEqual({ authorization: `Bearer ${TEST_KEY}` });
    expect(new Neo({ apiKey: TEST_KEY, env: {} }).mcp.url).toBe("https://app.neomcps.com/v1/mcp");
  });
});

describe("host", () => {
  test("bare names mean https; http only for loopback", () => {
    for (const host of [
      "neo.wrenslot.test/",
      "http://localhost:24000/",
      "http://127.0.0.1:8080",
      "http://[::1]:8080",
    ]) {
      expect(() => new Neo({ host, apiKey: TEST_KEY, env: {} })).not.toThrow();
    }
    expect(new Neo({ host: "neo.wrenslot.test/", apiKey: TEST_KEY, env: {} }).mcp.url).toBe(
      "https://neo.wrenslot.test/v1/mcp",
    );
  });

  test("a path, plain http to another machine and credentials in the URL are refused", () => {
    const make = (host: string) => () => new Neo({ host, apiKey: TEST_KEY, env: {} });
    expect(make("https://neo.wrenslot.test/api")).toThrow("without a path");
    expect(make("http://neo.wrenslot.test")).toThrow("use https");
    expect(make("https://u:secret@neo.wrenslot.test")).toThrow("credentials do not belong");
    expect(make("ftp://neo.wrenslot.test")).toThrow("https://");
  });

  test("timeoutMs must be positive", () => {
    expect(() => new Neo({ timeoutMs: 0, apiKey: TEST_KEY, env: {} })).toThrow(TypeError);
  });
});

// Compile-time checks of the generated methods (bun run check fails if an expectation stops holding). Never run.
export function typeChecks(neo: Neo): void {
  const list: Promise<ListDomainsResponse> = neo.domains.list();
  void list;
  void neo.pages.get("wrenslot-shop", { query: { path: "/about" } });
  // @ts-expect-error the organization is the credential's: no method takes it
  void neo.organization.get("wrenslot");
  // @ts-expect-error domainId is required
  void neo.domains.get();
  // @ts-expect-error StartBuild needs a body
  void neo.builds.start();
  // @ts-expect-error GetDomain takes no body
  void neo.domains.get("d1", { body: {} });
  // @ts-expect-error pageSize is a number
  void neo.domains.list({ query: { pageSize: "10" } });
  // @ts-expect-error only writes neo can replay take an idempotency key
  void neo.domains.get("d1", { idempotencyKey: "k" });
}
