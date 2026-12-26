import type { components, operations, paths } from "./generated/neo.js";

export type { components, operations, paths };

/** Every schema of neo's public OpenAPI document, by name: Schemas["Organization"]. */
export type Schemas = components["schemas"];

/** What GET /v1/access/current answers: the credential's account, organization, domains, scopes and audience. */
export type CurrentAccess = Schemas["CurrentAccess"];
export type Organization = Schemas["Organization"];
export type Domain = Schemas["Domain"];
export type ListDomainsResponse = Schemas["ListDomainsResponse"];
/** A scan of a site's AI-agent readiness and its report so far (StartScan, GetScan, GetScoreReport). */
export type Scan = Schemas["Scan"];
/** One layer of a scan's score: points out of weight, or na when the layer does not apply. */
export type Layer = Schemas["Layer"];
export type StartScanRequest = Schemas["StartScanRequest"];
/** google.rpc.Status, neo's error body. */
export type Status = Schemas["ErrorStatus"];

/** The HTTP methods of neo's REST API, as the generated paths name them. */
export type HttpMethod = "get" | "put" | "post" | "delete" | "patch";

type JsonContent<R> = R extends { content: { "application/json": infer B } } ? B : unknown;

/** The JSON body of an operation's 200 answer. */
export type SuccessBody<O> = O extends { responses: { 200: infer R } } ? JsonContent<R> : unknown;

type QueryOption<O> = O extends { parameters: { query: infer Q } }
  ? { query: Q }
  : O extends { parameters: { query?: infer Q } }
    ? [Exclude<Q, undefined>] extends [never]
      ? { query?: never }
      : { query?: Exclude<Q, undefined> }
    : { query?: never };

type BodyOption<O> = O extends { requestBody: { content: { "application/json": infer B } } }
  ? { body: B }
  : O extends { requestBody?: never }
    ? { body?: never }
    : O extends { requestBody?: { content: { "application/json": infer B } } }
      ? { body?: B }
      : { body?: never };

type HeaderParams<O> = O extends { parameters: { header?: infer H } } ? Exclude<H, undefined> : never;

/** Writes neo can replay safely take an Idempotency-Key (the IdempotencyKey parameter of the spec). */
type IdempotencyOption<O> = [HeaderParams<O>] extends [never]
  ? { idempotencyKey?: never }
  : "Idempotency-Key" extends keyof HeaderParams<O>
    ? {
        /** Makes a retry of this write safe: for 24 hours the same key and request answer the first response again. */
        idempotencyKey?: string;
      }
    : { idempotencyKey?: never };

/** Options every request takes. */
export interface CallOptions {
  /** Aborts the request (combined with the client's timeout). */
  signal?: AbortSignal;
  /** Extra request headers; the client's Authorization and User-Agent win over them. */
  headers?: Record<string, string>;
}

/** The options of neo.scan.wait. */
export interface ScanWaitOptions extends CallOptions {
  /** How often the scan is read while it runs; default SCAN_POLL_INTERVAL_MS, as the score page reads one. */
  intervalMs?: number;
  /**
   * How long to wait in all; default SCAN_WAIT_MS. The scan is read once more at timeoutMs (the pause before that read
   * is shortened), and wait throws NeoTimeoutError when it is still running then.
   */
  timeoutMs?: number;
  /** Called with each answer while the scan is queued or running (checksDone of checksTotal). */
  onProgress?: (scan: Scan) => void;
}

/** The options of a generated method: the operation's query and body, and the options every request takes. */
export type MethodOptions<O> = QueryOption<O> & BodyOption<O> & IdempotencyOption<O> & CallOptions;

/** The options argument, optional when the operation needs none. */
export type MethodArgs<O> = {} extends MethodOptions<O> ? [options?: MethodOptions<O>] : [options: MethodOptions<O>];
