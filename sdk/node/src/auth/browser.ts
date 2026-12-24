// Opening neo's pages for the person: the command NEOMCPS_BROWSER names, else BROWSER, else the system's browser,
// as the neomcps CLI does (cli/internal/auth/browser.go).
import { spawn } from "node:child_process";
import type { Env } from "../env.js";

/** The variables that name the browser command, first set wins: the SDK's and the CLI's own, then the shared one. */
export const ENV_BROWSER = "NEOMCPS_BROWSER";
export const ENV_SHARED_BROWSER = "BROWSER";

/** A browser command: its words, and the variable that named it. */
export interface BrowserCommand {
  words: string[];
  from: string;
}

/**
 * The browser command the environment names: NEOMCPS_BROWSER, else BROWSER, split into words (splitWords), never
 * run by a shell. undefined when neither names one, for the system's browser. Throws when a value cannot be split.
 */
export function browserCommand(env: Env): BrowserCommand | undefined {
  for (const from of [ENV_BROWSER, ENV_SHARED_BROWSER]) {
    let words: string[];
    try {
      words = splitWords(env[from] ?? "");
    } catch (err) {
      throw new Error(`${from}: ${(err as Error).message}`);
    }
    if (words.length > 0) {
      return { words, from };
    }
  }
  return undefined;
}

/**
 * Splits s into words as a POSIX shell would, and as gh does (google/shlex): space, tab and newline separate words;
 * single quotes keep everything inside them; double quotes keep everything but a backslash, which keeps the character
 * after it; outside quotes a backslash keeps the character after it; a # that starts a word comments out the rest of
 * the line. Nothing is expanded. Throws on an unclosed quote or a trailing backslash.
 */
export function splitWords(s: string): string[] {
  const words: string[] = [];
  let word = "";
  let inWord = false;
  let quote: "" | "'" | '"' = "";
  let escaped = false;
  let comment = false;
  for (const c of s) {
    if (comment) {
      comment = c !== "\n";
    } else if (escaped) {
      word += c;
      escaped = false;
    } else if (quote === "'") {
      if (c === "'") {
        quote = "";
      } else {
        word += c;
      }
    } else if (quote === '"') {
      if (c === '"') {
        quote = "";
      } else if (c === "\\") {
        escaped = true;
      } else {
        word += c;
      }
    } else if (c === " " || c === "\t" || c === "\r" || c === "\n") {
      if (inWord) {
        words.push(word);
        word = "";
        inWord = false;
      }
    } else if (c === "#" && !inWord) {
      comment = true;
    } else {
      inWord = true;
      if (c === "\\") {
        escaped = true;
      } else if (c === "'" || c === '"') {
        quote = c;
      } else {
        word += c;
      }
    }
  }
  if (quote !== "") {
    throw new Error("a quote is not closed");
  }
  if (escaped) {
    throw new Error("it ends with a backslash");
  }
  if (inWord) {
    words.push(word);
  }
  return words;
}

/**
 * Prints url on standard error, then opens it without waiting for the opener: with the command NEOMCPS_BROWSER names,
 * else BROWSER, url as its last argument and its output on standard error; with neither, in the system's browser.
 * xdg-open without a desktop environment runs the browser itself and exits only when it closes, and a browser command
 * may do the same, which must not hold up the sign-in. When no browser opens, the printed address is the way in, as
 * with `neomcps login`; a browser command that cannot start or fails says so on standard error.
 */
export function openInBrowser(url: string, env: Env = process.env): void {
  process.stderr.write(`Opening a browser to sign in to neo. If it does not open, go to:\n${url}\n`);
  let named: BrowserCommand | undefined;
  try {
    named = browserCommand(env);
  } catch (err) {
    process.stderr.write(`${(err as Error).message}: open the address above.\n`);
    return;
  }
  if (named !== undefined) {
    const [command = "", ...args] = named.words;
    const child = spawn(command, [...args, url], { stdio: ["ignore", 2, 2], windowsHide: true });
    child.once("error", (err) => {
      process.stderr.write(`${named.from} could not be started (${err.message}): open the address above.\n`);
    });
    child.once("exit", (code) => {
      if (code !== null && code !== 0) {
        process.stderr.write(`${named.from} exited with status ${code}: open the address above.\n`);
      }
    });
    child.unref();
    return;
  }
  const [command, args]: [string, string[]] =
    process.platform === "darwin"
      ? ["open", [url]]
      : process.platform === "win32"
        ? ["rundll32", ["url.dll,FileProtocolHandler", url]]
        : ["xdg-open", [url]];
  const child = spawn(command, args, { stdio: "ignore", windowsHide: true });
  child.once("error", () => {});
  child.unref();
}
