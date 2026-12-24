// The client against the local fake neo with the real global fetch and an API key.
import { afterAll, beforeAll, expect, test } from "bun:test";
import { Neo, NeoError, USER_AGENT } from "../src/index.js";
import { DOMAINS, FakeNeo, ORG } from "./fakeneo.js";
import { TEST_KEY } from "./helpers.js";

let fake: FakeNeo;

beforeAll(() => {
  fake = new FakeNeo();
  fake.bearers.set(TEST_KEY, {
    id: "k1",
    clientId: "",
    audience: "api",
    scope: "org.read domain.read",
    revoked: false,
  });
});

afterAll(() => {
  fake.stop();
});

test("a real round trip to a local neo", async () => {
  const neo = new Neo({ host: fake.origin, env: { NEOMCPS_API_KEY: TEST_KEY } });
  expect((await neo.domains.list()).domains).toEqual(DOMAINS);

  const e = (await neo.domains.get("missing").catch((x: unknown) => x)) as NeoError;
  expect(e).toBeInstanceOf(NeoError);
  expect(e.message).toBe("Not found. (HTTP 404, not_found)");

  expect(fake.seen.map((s) => s.path)).toEqual([
    "/v1/access/current",
    `/v1/orgs/${ORG.id}/workspaces`,
    "/v1/workspaces/missing",
  ]);
  expect(fake.seen.every((s) => s.authorization === `Bearer ${TEST_KEY}` && s.userAgent === USER_AGENT)).toBe(true);
});
