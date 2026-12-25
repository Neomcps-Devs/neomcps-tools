import { describe, expect, test } from "bun:test";
import { Neo, NeoError, NeoTimeoutError, type Scan, SCAN_POLL_INTERVAL_MS, scanActive } from "../src/index.js";
import { type Call, json, mockFetch, TEST_KEY } from "./helpers.js";

const SCAN_ID = "0193f6a2-5c00-7000-8000-000000000001";

/** A scan of shop.wrenslot.test as neo answers it, with overrides. */
function scan(fields: Partial<Scan> = {}): Scan {
  return { id: SCAN_ID, domain: "shop.wrenslot.test", status: "queued", maxScore: 100, checksTotal: 40, ...fields };
}

const SUCCEEDED = scan({
  status: "succeeded",
  checksDone: 40,
  score: 72,
  grade: "B",
  gradeLabel: "Competitive",
  layers: [
    { id: "discovery", name: "Discovery", points: 14, weight: 20 },
    { id: "accessibility", name: "Access", points: 21, weight: 30 },
    { id: "usability", name: "Usability", points: 37, weight: 40 },
    { id: "payments", name: "Payments", points: 0, weight: 10, na: true },
  ],
});

/** A client with an API key whose fetch answers with handler. */
function client(handler: (call: Call) => Response | Promise<Response>) {
  const mock = mockFetch(handler);
  return { neo: new Neo({ fetch: mock.fetch, env: { NEOMCPS_API_KEY: TEST_KEY } }), calls: mock.calls };
}

/** A fetch whose GetScan answers are answers, in order; the last one repeats. */
function reads(...answers: Scan[]) {
  let n = 0;
  return client(() => json(200, answers[Math.min(n++, answers.length - 1)]));
}

describe("scans", () => {
  test("start sends the site and names no organization", async () => {
    const { neo, calls } = client(() => json(200, scan()));
    const started = await neo.scan.start({ body: { url: "https://shop.wrenslot.test/en" } });
    expect(started.id).toBe(SCAN_ID);
    expect(calls).toHaveLength(1);
    const call = calls[0]!;
    expect(`${call.method} ${call.url.href}`).toBe("POST https://app.neomcps.com/v1/scans");
    expect(JSON.parse(call.body ?? "")).toEqual({ url: "https://shop.wrenslot.test/en" });
    expect(call.headers.get("authorization")).toBe(`Bearer ${TEST_KEY}`);
  });

  test("get and the public score report by domain", async () => {
    const { neo, calls } = client(() => json(200, SUCCEEDED));
    expect((await neo.scan.get(SCAN_ID)).score).toBe(72);
    expect((await neo.scoreReport.get("shop.wrenslot.test")).grade).toBe("B");
    expect(calls.map((c) => c.url.pathname)).toEqual([`/v1/scans/${SCAN_ID}`, "/v1/score/shop.wrenslot.test"]);
  });

  test("wait reads the scan until it finishes and reports its progress", async () => {
    const { neo, calls } = reads(
      scan({ status: "queued" }),
      scan({ status: "running", checksDone: 13 }),
      scan({ status: "running", checksDone: 26 }),
      SUCCEEDED,
    );
    const seen: string[] = [];
    const done = await neo.scan.wait(SCAN_ID, {
      intervalMs: 1,
      onProgress: (s) => seen.push(`${s.status} ${s.checksDone ?? 0}/${s.checksTotal}`),
    });
    expect(done).toEqual(SUCCEEDED);
    expect(seen).toEqual(["queued 0/40", "running 13/40", "running 26/40"]);
    expect(calls.map((c) => `${c.method} ${c.url.pathname}`)).toEqual(Array(4).fill(`GET /v1/scans/${SCAN_ID}`));
  });

  test("wait returns a failed scan as it is", async () => {
    const failed = scan({ status: "failed", error: "The site did not answer within 30 seconds." });
    const { neo } = reads(scan({ status: "running" }), failed);
    const done = await neo.scan.wait(SCAN_ID, { intervalMs: 1 });
    expect(done.status).toBe("failed");
    expect(done.error).toBe("The site did not answer within 30 seconds.");
    expect(scanActive(done)).toBe(false);
  });

  test("wait gives up after timeoutMs", async () => {
    const { neo } = reads(scan({ status: "running" }));
    await expect(neo.scan.wait(SCAN_ID, { intervalMs: 2, timeoutMs: 5 })).rejects.toBeInstanceOf(NeoTimeoutError);
  });

  test("wait reads the scan at timeoutMs when it is not a multiple of intervalMs", async () => {
    // Reads at 0, 20 and 40 ms find it running; the pause after the third is cut to 10 ms, and the read at 50 ms,
    // made at the deadline, finds it finished.
    const timeoutMs = 50;
    const start = Date.now();
    const readAt: number[] = [];
    const { neo } = client(() => {
      readAt.push(Date.now());
      return json(200, Date.now() >= start + timeoutMs ? SUCCEEDED : scan({ status: "running" }));
    });
    expect(await neo.scan.wait(SCAN_ID, { intervalMs: 20, timeoutMs })).toEqual(SUCCEEDED);
    expect(readAt.at(-1)!).toBeGreaterThanOrEqual(start + timeoutMs);
  });

  test("wait gives up only when a read at or after timeoutMs finds the scan running", async () => {
    // An interval longer than the timeout: the pause after the first read is cut to end at the deadline.
    const intervalMs = 1_000;
    const timeoutMs = 30;
    const start = Date.now();
    const readAt: number[] = [];
    const { neo } = client(() => {
      readAt.push(Date.now());
      return json(200, scan({ status: "running" }));
    });
    const err = await neo.scan.wait(SCAN_ID, { intervalMs, timeoutMs }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(NeoTimeoutError);
    expect(readAt.length).toBeGreaterThanOrEqual(2);
    expect(readAt.at(-1)!).toBeGreaterThanOrEqual(start + timeoutMs);
    expect(readAt.at(-1)!).toBeLessThan(start + intervalMs);
  });

  test("wait stops when its signal aborts", async () => {
    const { neo, calls } = reads(scan({ status: "running" }));
    const abort = new AbortController();
    const waiting = neo.scan.wait(SCAN_ID, { intervalMs: SCAN_POLL_INTERVAL_MS, signal: abort.signal });
    await new Promise((r) => setTimeout(r, 10));
    abort.abort(new Error("stopped by the caller"));
    await expect(waiting).rejects.toThrow("stopped by the caller");
    expect(calls).toHaveLength(1);
  });

  test("wait refuses an interval or a timeout that is not positive", async () => {
    const { neo, calls } = reads(SUCCEEDED);
    await expect(neo.scan.wait(SCAN_ID, { intervalMs: 0 })).rejects.toBeInstanceOf(TypeError);
    await expect(neo.scan.wait(SCAN_ID, { timeoutMs: -1 })).rejects.toBeInstanceOf(TypeError);
    expect(calls).toHaveLength(0);
  });

  test("a scan past the address's limit is a NeoError with the quota", async () => {
    const body = {
      code: 8,
      message:
        "You have started 5 new scans in the last hour, the most one visitor can start. You can start another in " +
        "about 20 minutes.",
      details: [
        {
          "@type": "type.googleapis.com/neo.v1.QuotaExceeded",
          kind: "scan",
          limit: 5,
          windowSeconds: "3600",
          retryAt: "2026-12-24T12:20:00Z",
          retryAfterSeconds: "1200",
        },
      ],
    };
    const { neo } = client(() => json(429, body, { "retry-after": "1200" }));
    const err = await neo.scan.start({ body: { url: "shop.wrenslot.test" } }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(NeoError);
    const e = err as NeoError;
    expect(e.status).toBe(429);
    expect(e.codeName).toBe("resource_exhausted");
    expect(e.quota?.kind).toBe("scan");
    expect(e.retryAfterSeconds).toBe(1200);
  });
});

// Compile-time checks of the scan methods (bun run check fails if an expectation stops holding). Never run.
export function scanTypeChecks(neo: Neo): void {
  const finished: Promise<Scan> = neo.scan.wait(SCAN_ID, { intervalMs: 1000, onProgress: (s) => void s.checksDone });
  void finished;
  const report: Promise<Scan> = neo.scoreReport.get("shop.wrenslot.test");
  void report;
  // @ts-expect-error StartScan needs a body
  void neo.scan.start();
  // @ts-expect-error the score report is by domain
  void neo.scoreReport.get();
  // @ts-expect-error wait takes the scan's id
  void neo.scan.wait();
}
