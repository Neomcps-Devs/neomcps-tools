/**
 * neo answers every failed REST call with grpc-gateway's error body, a google.rpc.Status in protojson:
 *
 *   {"code": 7, "message": "API keys can't do this. Use the app.", "details": [
 *     {"@type": "type.googleapis.com/neo.v1.Refusal", "reason": "api_key_not_allowed", ...}]}
 *
 * code is the gRPC status code; the HTTP status follows it except for refusals whose reason has its own (409, 410,
 * 412). The details neo attaches are neo.v1.Refusal, neo.v1.QuotaExceeded and google.rpc.ErrorInfo. Rate limits also
 * send Retry-After, and every answer carries X-Request-Id.
 */

/** neo.v1.Refusal: a denial the caller may act on, such as a missing permission or a plan limit. */
export interface Refusal {
  reason: string;
  message: string;
  actionLabel?: string;
  actionPath?: string;
  params?: Record<string, string>;
  plan?: PlanRefusal | null;
}

/** neo.v1.PlanRefusal: which entitlement refused and what lifts it. int64 fields arrive as strings. */
export interface PlanRefusal {
  reason?: string;
  key?: string;
  limit?: string;
  used?: string;
  planId?: string;
  planName?: string;
  upgradePlanId?: string;
  contactSales?: boolean;
  resetsAt?: string | null;
  canManageBilling?: boolean;
}

/** neo.v1.QuotaExceeded: a scan or build rate limit. int64 fields arrive as strings. */
export interface QuotaExceeded {
  kind: string;
  limit?: number;
  windowSeconds?: string;
  retryAt?: string | null;
  retryAfterSeconds?: string;
}

/** google.rpc.ErrorInfo. */
export interface ErrorInfo {
  reason: string;
  domain?: string;
  metadata?: Record<string, string>;
}

/** google.rpc.Code names in lower case, by number. */
const CODE_NAMES = [
  "ok",
  "cancelled",
  "unknown",
  "invalid_argument",
  "deadline_exceeded",
  "not_found",
  "already_exists",
  "permission_denied",
  "resource_exhausted",
  "failed_precondition",
  "aborted",
  "out_of_range",
  "unimplemented",
  "internal",
  "unavailable",
  "data_loss",
  "unauthenticated",
] as const;

/** What NeoError's constructor takes. */
export interface NeoErrorInit {
  status: number;
  message: string;
  code?: number | undefined;
  details?: unknown[] | undefined;
  refusal?: Refusal | undefined;
  quota?: QuotaExceeded | undefined;
  errorInfo?: ErrorInfo | undefined;
  actionUrl?: string | undefined;
  retryAfterSeconds?: number | undefined;
  requestId?: string | undefined;
  location?: string | undefined;
  credentialSource?: string | undefined;
  body?: string | undefined;
}

/** A call neo answered with a status outside 2xx, decoded from neo's error body when it has that shape. */
export class NeoError extends Error {
  override readonly name = "NeoError";
  /** The HTTP status. */
  readonly status: number;
  /** The gRPC status code, when the body was neo's error shape. */
  readonly code: number | undefined;
  /** The raw status details; the known ones are also decoded below. */
  readonly details: unknown[];
  readonly refusal: Refusal | undefined;
  readonly quota: QuotaExceeded | undefined;
  readonly errorInfo: ErrorInfo | undefined;
  /** The refusal's action path on the API host (the web app's page that resolves it). */
  readonly actionUrl: string | undefined;
  /** How long to wait before trying again (Retry-After, or the quota detail). */
  readonly retryAfterSeconds: number | undefined;
  /** X-Request-Id, for support. */
  readonly requestId: string | undefined;
  /** A redirect's target (the client does not follow redirects). */
  readonly location: string | undefined;
  /** Where the refused credential came from, on 401. */
  readonly credentialSource: string | undefined;
  /** The response body as received. */
  readonly body: string;

  constructor(init: NeoErrorInit) {
    const reason = reasonOf(init);
    super(`${init.message} (HTTP ${init.status}${reason ? `, ${reason}` : ""})`);
    this.status = init.status;
    this.code = init.code;
    this.details = init.details ?? [];
    this.refusal = init.refusal;
    this.quota = init.quota;
    this.errorInfo = init.errorInfo;
    this.actionUrl = init.actionUrl;
    this.retryAfterSeconds = init.retryAfterSeconds;
    this.requestId = init.requestId;
    this.location = init.location;
    this.credentialSource = init.credentialSource;
    this.body = init.body ?? "";
  }

  /** The gRPC status code's name (not_found, permission_denied), undefined without neo's body. */
  get codeName(): string | undefined {
    return codeNameOf(this.code);
  }

  /** The most specific machine-readable reason: the refusal's, the ErrorInfo's, else the code's name. */
  get reason(): string | undefined {
    return reasonOf(this);
  }
}

/** A request that got no answer within the client's timeout. */
export class NeoTimeoutError extends Error {
  override readonly name = "NeoTimeoutError";
}

/** What OAuthError's constructor takes. */
export interface OAuthErrorInit {
  error: string;
  description?: string | undefined;
  status?: number | undefined;
  requestId?: string | undefined;
}

/**
 * An answer of neo's authorization server in RFC 6749's error form ({"error": "invalid_grant", "error_description":
 * "..."}): from the token, device and revocation endpoints, or the error a sign-in's redirect carried.
 */
export class OAuthError extends Error {
  override readonly name = "OAuthError";
  /** The OAuth error code: invalid_grant, access_denied, expired_token, invalid_target... */
  readonly error: string;
  readonly description: string | undefined;
  /** The HTTP status; undefined for an error a redirect carried. */
  readonly status: number | undefined;
  /** X-Request-Id, for support. */
  readonly requestId: string | undefined;

  constructor(init: OAuthErrorInit) {
    const where = init.status === undefined ? init.error : `HTTP ${init.status}, ${init.error}`;
    super(`${init.description || "neo's authorization server refused the request"} (${where})`);
    this.error = init.error;
    this.description = init.description;
    this.status = init.status;
    this.requestId = init.requestId;
  }

  /** The machine-readable reason, as NeoError names it: the OAuth error code. */
  get reason(): string {
    return this.error;
  }
}

/**
 * No credential was found (spec/credentials.md, "Precedence"): no option, no NEOMCPS_API_KEY and no CLI sign-in, or
 * the CLI's sign-in ended. The message is the CLI's in the same case: the advice, or, with detail, why the
 * credentials that exist do not apply and what to run.
 */
export class NoCredentialsError extends Error {
  override readonly name = "NoCredentialsError";
  /** The host the credential was looked for, when one was chosen. */
  readonly host: string | undefined;

  constructor(host?: string, detail?: string) {
    super(
      `no credentials${host ? ` for ${host}` : ""}: ` +
        (detail || "run `neomcps login`, or set NEOMCPS_API_KEY to a neo API key"),
    );
    this.host = host;
  }
}

function codeNameOf(code: number | undefined): string | undefined {
  if (code === undefined) {
    return undefined;
  }
  return CODE_NAMES[code] ?? `code_${code}`;
}

function reasonOf(e: { code?: number | undefined; refusal?: Refusal | undefined; errorInfo?: ErrorInfo | undefined }) {
  return e.refusal?.reason || e.errorInfo?.reason || codeNameOf(e.code);
}

/** Reports whether v is a JSON object. */
export function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** The part of "@type" after the last slash: neo.v1.Refusal. */
function typeName(d: Record<string, unknown>): string {
  const t = typeof d["@type"] === "string" ? d["@type"] : "";
  return t.slice(t.lastIndexOf("/") + 1);
}

/** The HTTP status text in sentence case, for answers without neo's body. */
const STATUS_TEXT: Record<number, string> = {
  400: "Bad request",
  401: "Unauthorized",
  403: "Forbidden",
  404: "Not found",
  409: "Conflict",
  413: "Content too large",
  421: "Misdirected request",
  429: "Too many requests",
  500: "Internal server error",
  502: "Bad gateway",
  503: "Service unavailable",
  504: "Gateway timeout",
};

function statusText(status: number, fallback: string): string {
  const known = STATUS_TEXT[status];
  if (known) {
    return known;
  }
  if (fallback) {
    return fallback.charAt(0).toUpperCase() + fallback.slice(1).toLowerCase();
  }
  return `Unexpected HTTP status ${status}`;
}

/** Reads Retry-After as seconds or an HTTP date; undefined when absent or unreadable. */
export function parseRetryAfter(value: string | null, now = Date.now()): number | undefined {
  const v = value?.trim();
  if (!v) {
    return undefined;
  }
  if (/^\d+$/.test(v)) {
    const secs = Number(v);
    return secs > 0 ? secs : undefined;
  }
  const at = Date.parse(v);
  if (Number.isNaN(at) || at <= now) {
    return undefined;
  }
  return Math.round((at - now) / 1000);
}

/** Joins a refusal's SPA path (/o/acme/settings/billing?plan=pro) to the API host; anything else is ignored. */
export function actionUrl(base: URL, path: string | undefined): string | undefined {
  if (!path || !path.startsWith("/") || path.startsWith("//")) {
    return undefined;
  }
  const url = new URL(path, base.origin);
  return url.origin === base.origin ? url.href : undefined;
}

/** Builds the NeoError of a response outside 2xx. */
export function decodeError(
  res: { status: number; statusText?: string; headers: Headers },
  body: string,
  base: URL,
  credentialSource?: string,
): NeoError {
  let code: number | undefined;
  let message = "";
  let details: unknown[] = [];
  try {
    const parsed: unknown = JSON.parse(body);
    if (isRecord(parsed) && (typeof parsed.code === "number" || typeof parsed.message === "string")) {
      code = typeof parsed.code === "number" ? parsed.code : undefined;
      message = typeof parsed.message === "string" ? parsed.message : "";
      details = Array.isArray(parsed.details) ? parsed.details : [];
    }
  } catch {
    // Not neo's body (a proxy's page): the status text stands in.
  }
  let refusal: Refusal | undefined;
  let quota: QuotaExceeded | undefined;
  let errorInfo: ErrorInfo | undefined;
  for (const d of details) {
    if (!isRecord(d)) {
      continue;
    }
    switch (typeName(d)) {
      case "neo.v1.Refusal":
        refusal ??= d as unknown as Refusal;
        break;
      case "neo.v1.QuotaExceeded":
        quota ??= d as unknown as QuotaExceeded;
        break;
      case "google.rpc.ErrorInfo":
        errorInfo ??= d as unknown as ErrorInfo;
        break;
    }
  }
  if (!message && refusal?.message) {
    message = refusal.message;
  }
  if (!message) {
    message = statusText(res.status, res.statusText ?? "");
  }
  let retryAfterSeconds = parseRetryAfter(res.headers.get("retry-after"));
  if (retryAfterSeconds === undefined && quota?.retryAfterSeconds) {
    const secs = Number(quota.retryAfterSeconds);
    retryAfterSeconds = secs > 0 ? secs : undefined;
  }
  return new NeoError({
    status: res.status,
    message,
    code,
    details,
    refusal,
    quota,
    errorInfo,
    actionUrl: actionUrl(base, refusal?.actionPath),
    retryAfterSeconds,
    requestId: res.headers.get("x-request-id") ?? undefined,
    location: res.headers.get("location") ?? undefined,
    credentialSource: res.status === 401 ? credentialSource : undefined,
    body,
  });
}
