// The package as npm publishes it (sdk/README.md, "Publishing").
import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import pkg from "../package.json" with { type: "json" };

test("the package can be published and links to neo and this repository", () => {
  expect(pkg.private).toBe(false);
  expect(pkg.publishConfig).toEqual({ access: "public" });
  expect(pkg.homepage).toBe("https://neomcps.com");
  expect(pkg.repository.url).toBe("git+https://github.com/Neomcps-Devs/neomcps-tools.git");
});

test("LICENSE is the repository's", () => {
  const read = (path: string) => readFileSync(new URL(path, import.meta.url), "utf8");
  expect(read("../LICENSE")).toBe(read("../../../LICENSE"));
});
