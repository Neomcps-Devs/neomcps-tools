import { expect, test } from "bun:test";
import { auth, type StoredTokens } from "../src/index.js";

const TOKENS: StoredTokens = {
  access_token: "neo_oat_1",
  refresh_token: "neo_ort_1",
  token_type: "Bearer",
  expires_at: "2026-12-24T11:00:00Z",
};

test("memoryStore keeps, replaces and forgets tokens by key", async () => {
  const store = auth.memoryStore();
  expect(await store.get("a")).toBeUndefined();
  await store.set("a", TOKENS);
  expect(await store.get("a")).toEqual(TOKENS);
  await store.set("a", { ...TOKENS, access_token: "neo_oat_2" });
  expect((await store.get("a"))?.access_token).toBe("neo_oat_2");
  expect(await store.get("b")).toBeUndefined();
  await store.delete("a");
  expect(await store.get("a")).toBeUndefined();
});

test("memoryStore's lock serializes one key, not others, and is released when fn throws", async () => {
  const store = auth.memoryStore();
  const order: string[] = [];
  const hold = (key: string, name: string, ms: number) =>
    store.lock(key, async () => {
      order.push(`${name} in`);
      await Bun.sleep(ms);
      order.push(`${name} out`);
      return name;
    });
  const results = await Promise.all([hold("a", "first", 20), hold("a", "second", 1), hold("b", "other", 1)]);
  expect(results).toEqual(["first", "second", "other"]);
  expect(order).toEqual(["first in", "other in", "other out", "first out", "second in", "second out"]);

  await expect(store.lock("a", () => Promise.reject(new Error("boom")))).rejects.toThrow("boom");
  expect(await store.lock("a", async () => "after")).toBe("after");
});
