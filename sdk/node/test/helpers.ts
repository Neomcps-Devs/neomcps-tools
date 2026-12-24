import type { TokenContext } from "../src/index.js";

/** Has the shape of a neo personal access token; it is not a real key. */
export const TEST_KEY = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc";

/** A context for calling a provider directly. */
export const CONTEXT: TokenContext = { host: undefined, fetch: globalThis.fetch, timeoutMs: 5000 };

export interface Call {
  url: URL;
  method: string;
  headers: Headers;
  body: string | undefined;
  init: RequestInit;
}

/** A fetch that records every call and answers with handler. */
export function mockFetch(handler: (call: Call) => Response | Promise<Response>): {
  fetch: typeof fetch;
  calls: Call[];
} {
  const calls: Call[] = [];
  const fn = async (input: string | URL | Request, init: RequestInit = {}) => {
    const call: Call = {
      url: new URL(String(input)),
      method: init.method ?? "GET",
      headers: new Headers(init.headers),
      body: typeof init.body === "string" ? init.body : undefined,
      init,
    };
    calls.push(call);
    return handler(call);
  };
  return { fetch: fn as unknown as typeof fetch, calls };
}

/** A JSON answer. */
export function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json", ...headers },
  });
}

export const ORGANIZATION = {
  id: "0193f0c2-0000-7000-8000-000000000001",
  slug: "wrenslot",
  name: "Wrenslot",
  kind: "team",
  status: "active",
  createdVia: "claim",
  planId: "pro",
  planName: "Pro",
  ownerAttentionSince: null,
  deletedAt: null,
  purgeAfter: null,
  createdAt: "2026-12-01T10:30:00Z",
  membersCount: 3,
  domainsCount: 2,
  pendingOwnershipTransfer: null,
};

/** GET /v1/access/current for a personal key of Wrenslot. */
export const ACCESS = {
  id: "0193f0c2-0000-7000-8000-0000000000a1",
  kind: "personal",
  origin: "api_key",
  accountId: "0193f0c2-0000-7000-8000-0000000000b1",
  accountName: "Ana García",
  organization: { id: ORGANIZATION.id, slug: ORGANIZATION.slug, name: ORGANIZATION.name },
  allDomains: true,
  domains: [],
  scopes: ["org.read", "domain.read"],
  audience: "api",
};
