// Builds dist/: ES modules in dist/esm and CommonJS in dist/cjs (marked by its own package.json), each with
// declarations and source maps, from a clean directory so files of renamed or deleted modules never ship. Then it
// loads the package by its name in Node both ways (import and require), so a build that Node cannot load fails.
import { spawnSync } from "node:child_process";
import { rmSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import pkg from "../package.json" with { type: "json" };

const root = fileURLToPath(new URL("..", import.meta.url));

function run(command: string, args: string[]): void {
  const done = spawnSync(command, args, { cwd: root, stdio: "inherit" });
  if (done.error !== undefined || done.status !== 0) {
    console.error(`${command} ${args.join(" ")} failed${done.error ? `: ${done.error.message}` : ""}`);
    process.exit(1);
  }
}

rmSync(new URL("../dist", import.meta.url), { recursive: true, force: true });
run("tsc", ["-p", "tsconfig.build.json"]);
run("tsc", ["-p", "tsconfig.cjs.json"]);
writeFileSync(new URL("../dist/cjs/package.json", import.meta.url), `${JSON.stringify({ type: "commonjs" })}\n`);

const check = (sdk: string) =>
  `if (typeof ${sdk}.Neo !== "function" || typeof ${sdk}.auth.loopback !== "function" || ` +
  `${sdk}.VERSION !== ${JSON.stringify(pkg.version)}) { throw new Error("the built package is incomplete"); }`;
run("node", ["--input-type=module", "-e", `const sdk = await import(${JSON.stringify(pkg.name)}); ${check("sdk")}`]);
run("node", ["--input-type=commonjs", "-e", `const sdk = require(${JSON.stringify(pkg.name)}); ${check("sdk")}`]);
console.log("built dist/esm and dist/cjs; both load in Node");
