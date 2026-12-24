import { NeoTimeoutError } from "./errors.js";
import { USER_AGENT } from "./version.js";

/** How long one request may take, from sending to the last byte of the answer. */
export const DEFAULT_TIMEOUT_MS = 30_000;

/** How the SDK reaches neo: the fetch to use, the bound of one request and the caller's signal. */
export interface Transport {
  readonly fetch: typeof fetch;
  readonly timeoutMs: number;
  readonly signal?: AbortSignal | undefined;
}

/** One request to neo. */
export interface Exchange {
  method: string;
  headers?: Headers | Record<string, string> | undefined;
  body?: string | undefined;
}

/**
 * Sends one request and reads the whole answer. Redirects are answered as they are, never followed (following one
 * could turn a POST into a GET or carry a credential somewhere the caller did not name), and no cookies are sent.
 */
export async function exchange(t: Transport, url: URL, init: Exchange): Promise<{ res: Response; text: string }> {
  const headers = new Headers(init.headers);
  headers.set("accept", "application/json");
  headers.set("user-agent", USER_AGENT);
  try {
    const res = await t.fetch(url, {
      method: init.method,
      headers,
      body: init.body,
      signal: withTimeout(t.signal, t.timeoutMs),
      redirect: "manual",
      credentials: "omit",
    });
    return { res, text: await res.text() };
  } catch (err) {
    if (err instanceof Error && err.name === "TimeoutError" && !t.signal?.aborted) {
      throw new NeoTimeoutError(`${init.method} ${url.pathname}: no answer within ${t.timeoutMs} ms`, { cause: err });
    }
    throw err;
  }
}

/** The caller's signal and the timeout, whichever aborts first. */
function withTimeout(signal: AbortSignal | undefined, ms: number): AbortSignal {
  const timeout = AbortSignal.timeout(ms);
  return signal === undefined ? timeout : AbortSignal.any([signal, timeout]);
}

/** Parses an answer's body: JSON, else the text itself, undefined when empty. */
export function parseBody(text: string): unknown {
  if (text === "") {
    return undefined;
  }
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}
