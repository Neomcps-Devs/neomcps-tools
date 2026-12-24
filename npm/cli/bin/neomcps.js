#!/usr/bin/env node
// The neomcps command of @neomcps/cli. The package holds no binary: it runs the one npm installed for this platform
// (lib/platforms.js) with this command's arguments, environment, standard input, output and error. Its exit status,
// or the signal that ended it, becomes this command's.
import { spawn } from "node:child_process";
import { createRequire } from "node:module";
import { constants } from "node:os";
import { LauncherError, resolveBinary } from "../lib/platforms.js";

/** @returns {string} */
function locate() {
  try {
    return resolveBinary({ os: process.platform, cpu: process.arch, resolve: createRequire(import.meta.url).resolve });
  } catch (err) {
    if (!(err instanceof LauncherError)) {
      throw err;
    }
    process.stderr.write(`neomcps: ${err.message}\n`);
    process.exit(1);
  }
}

const binary = locate();

// While the binary runs, signals sent to this process go to it, so `kill <pid>`, a timeout or a process manager stops
// neomcps itself. A Ctrl-C in a terminal reaches both processes anyway; the binary handles a repeated interrupt. On
// Windows, Ctrl-C and Ctrl-Break reach every process of the console and child.kill would end the binary at once, so
// this process only keeps running until the binary exits. The handlers are set before the binary starts, so a signal
// sent as soon as it runs is not lost: Node runs them from its event loop, after this module, once child is set.
const windows = process.platform === "win32";
/** @type {NodeJS.Signals[]} */
const signals = windows ? ["SIGINT", "SIGBREAK"] : ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"];
/** @param {NodeJS.Signals} signal */
const relay = (signal) => {
  if (!windows) {
    child.kill(signal);
  }
};
for (const signal of signals) {
  process.on(signal, relay);
}

const child = spawn(binary, process.argv.slice(2), { stdio: "inherit" });

child.on("error", (/** @type {NodeJS.ErrnoException} */ err) => {
  // err.message repeats the path: "spawn <path> EACCES".
  process.stderr.write(`neomcps: could not run ${binary} (${err.code ?? err.message})\n`);
  process.exit(1);
});

child.on("exit", (code, signal) => {
  for (const s of signals) {
    process.off(s, relay);
  }
  if (signal === null) {
    process.exit(code ?? 1);
  }
  // End by the same signal, now that its default action is back. Should it not end this process, the exit status
  // is the shell's for that signal, 128 plus its number.
  process.exitCode = 128 + (constants.signals[signal] ?? 0);
  process.kill(process.pid, signal);
});
