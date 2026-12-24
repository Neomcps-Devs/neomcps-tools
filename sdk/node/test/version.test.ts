import { expect, test } from "bun:test";
import pkg from "../package.json" with { type: "json" };
import { USER_AGENT, VERSION } from "../src/index.js";

test("VERSION matches package.json", () => {
  expect(VERSION).toBe(pkg.version);
  expect(USER_AGENT).toBe(`neomcps-sdk-node/${pkg.version}`);
});
