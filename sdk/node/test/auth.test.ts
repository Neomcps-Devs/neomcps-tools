// The static providers, and the precedence of spec/credentials.md.
import { describe, expect, test } from "bun:test";
import { inspect } from "node:util";
import { CliProfileProvider } from "../src/auth/cliprofile.js";
import { resolveProvider } from "../src/auth/resolve.js";
import { ApiKeyProvider } from "../src/auth/static.js";
import { auth, Neo } from "../src/index.js";
import { CONTEXT, json, mockFetch, TEST_KEY } from "./helpers.js";

const SERVICE_KEY = "neo_sa_0123456789abcdefghijABCDEFGHIJ0123456789abc";
const ACCESS_TOKEN = "neo_oat_0123456789abcdefghijABCDEFGHIJ0123456789abc";

describe("tokens", () => {
  test("a token never shows its secret", async () => {
    const token = await auth.apiKey(TEST_KEY).getToken(CONTEXT);
    expect(token.value).toBe(TEST_KEY);
    expect(token.scheme).toBe("Bearer");
    expect(token.source).toBe("auth.apiKey");
    for (const shown of [JSON.stringify(token), String(token), `${token}`, inspect(token), Bun.inspect(token)]) {
      expect(shown).not.toContain(TEST_KEY);
    }
    for (const provider of [auth.apiKey(TEST_KEY), auth.staticToken(ACCESS_TOKEN)]) {
      expect(inspect(provider)).not.toContain("0123456789");
      expect(Bun.inspect(provider)).not.toContain("0123456789");
    }
    const detailed = auth.bearerToken("x", "test", { host: "https://app.neomcps.com", audience: "api" });
    expect(Object.isFrozen(detailed)).toBe(true);
    expect(detailed.host).toBe("https://app.neomcps.com");
    expect(JSON.parse(JSON.stringify(detailed))).toEqual({
      scheme: "Bearer",
      source: "test",
      host: "https://app.neomcps.com",
      audience: "api",
    });
  });

  test("a malformed key is refused without echoing it", () => {
    let message = "";
    try {
      new Neo({ env: { NEOMCPS_API_KEY: "sk-wrenslot-1234" } });
    } catch (e) {
      message = (e as Error).message;
    }
    expect(message).toBe(
      "NEOMCPS_API_KEY is not a neo API key: keys start with neo_pat_ (personal) or neo_sa_ (service account)",
    );
    expect(() => auth.apiKey(`${TEST_KEY} extra`)).toThrow("copied whole");
    expect(() => auth.apiKey(ACCESS_TOKEN)).toThrow("is not a neo API key");
  });

  test("staticToken: an access token, sent as it is until it expires", async () => {
    const provider = auth.staticToken(` ${ACCESS_TOKEN}\n`, { expiresAt: new Date(Date.now() + 60_000) });
    expect((await provider.getToken(CONTEXT)).value).toBe(ACCESS_TOKEN);
    expect(provider.refresh).toBeUndefined();
    expect(provider.signOut).toBeUndefined();

    const ended = auth.staticToken(ACCESS_TOKEN, { expiresAt: new Date(Date.now() - 1000) });
    await expect(ended.getToken(CONTEXT)).rejects.toThrow("auth.staticToken: the access token expired at");

    expect(() => auth.staticToken("neo_ort_0123456789abcdefghij")).toThrow(
      "auth.staticToken is not a neo access token: access tokens start with neo_oat_; API keys go in apiKey",
    );
    expect(() => auth.staticToken(TEST_KEY)).toThrow("is not a neo access token");
    expect(() => auth.staticToken(ACCESS_TOKEN, { expiresAt: new Date("soon") })).toThrow("not a valid date");
  });
});

describe("precedence", () => {
  test("apiKey, auth and profile are exclusive", () => {
    const provider = auth.apiKey(TEST_KEY);
    expect(() => resolveProvider({ apiKey: TEST_KEY, auth: provider }, {})).toThrow(
      "pass one of apiKey, auth and profile, not apiKey and auth",
    );
    expect(() => resolveProvider({ apiKey: TEST_KEY, profile: "wrenslot" }, {})).toThrow(TypeError);
    expect(() => resolveProvider({ auth: provider, profile: "wrenslot" }, {})).toThrow(TypeError);
  });

  test("an explicit option wins over NEOMCPS_API_KEY", async () => {
    const env = { NEOMCPS_API_KEY: TEST_KEY };
    const provider = auth.staticToken(ACCESS_TOKEN);
    expect(resolveProvider({ auth: provider }, env)).toBe(provider);

    const fromOption = resolveProvider({ apiKey: SERVICE_KEY }, env);
    expect((await fromOption.getToken(CONTEXT)).value).toBe(SERVICE_KEY);
    expect((await fromOption.getToken(CONTEXT)).source).toBe("apiKey option");

    const profile = resolveProvider({ profile: "wrenslot" }, env);
    expect(profile).toBeInstanceOf(CliProfileProvider);
    expect(inspect(profile)).toContain('"wrenslot"');
  });

  test("NEOMCPS_API_KEY wins over the CLI's profile, and is used as it is", async () => {
    const provider = resolveProvider({}, { NEOMCPS_API_KEY: `  ${TEST_KEY}\n` });
    expect(provider).toBeInstanceOf(ApiKeyProvider);
    const token = await provider.getToken(CONTEXT);
    expect(token.value).toBe(TEST_KEY);
    expect(token.source).toBe("NEOMCPS_API_KEY");
    expect(provider.refresh).toBeUndefined();
  });

  test("otherwise the CLI's selected profile; NEOMCPS_MCP_KEY is never read", () => {
    expect(resolveProvider({}, {})).toBeInstanceOf(CliProfileProvider);
    expect(resolveProvider({}, { NEOMCPS_API_KEY: "" })).toBeInstanceOf(CliProfileProvider);
    expect(resolveProvider({}, { NEOMCPS_MCP_KEY: TEST_KEY })).toBeInstanceOf(CliProfileProvider);
  });

  test("the host: the host option, then NEOMCPS_HOST, then https://app.neomcps.com", async () => {
    const mock = mockFetch(() => json(200, {}));
    const env = { NEOMCPS_API_KEY: TEST_KEY, NEOMCPS_HOST: "app.fernstat.test" };
    await new Neo({ host: "http://localhost:24080", fetch: mock.fetch, env }).raw("GET", "/v1/access/current");
    await new Neo({ fetch: mock.fetch, env }).raw("GET", "/v1/access/current");
    await new Neo({ fetch: mock.fetch, env: { NEOMCPS_API_KEY: TEST_KEY, NEOMCPS_HOST: " " } }).raw("GET", "/v1/x");
    expect(mock.calls.map((c) => c.url.origin)).toEqual([
      "http://localhost:24080",
      "https://app.fernstat.test",
      "https://app.neomcps.com",
    ]);
  });
});
