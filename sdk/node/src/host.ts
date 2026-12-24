/** neo's production host. */
export const DEFAULT_HOST = "https://app.neomcps.com";

/**
 * Turns a host option into neo's origin, the same way the CLI reads --host (spec/credentials.md, "The host"): a bare
 * name means https, and plain http is accepted only for loopback hosts so a credential never crosses a network
 * unencrypted. A host is an origin: scheme, host and optional port, no path.
 */
export function parseHost(raw: string): URL {
  let value = raw.trim();
  if (value === "") {
    throw new TypeError("host is empty: give neo's address, such as https://app.neomcps.com");
  }
  if (!value.includes("://")) {
    value = `https://${value}`;
  }
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new TypeError(`host ${JSON.stringify(value)} is not a URL`);
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new TypeError(`host ${JSON.stringify(value)}: use an https:// address`);
  }
  if (url.username !== "" || url.password !== "") {
    throw new TypeError("host: credentials do not belong in the URL; use apiKey or NEOMCPS_API_KEY");
  }
  if (url.pathname !== "/" || url.search !== "" || url.hash !== "") {
    throw new TypeError(`host ${JSON.stringify(value)}: give neo's origin without a path, query or fragment`);
  }
  if (url.protocol === "http:" && !isLoopback(url.hostname)) {
    throw new TypeError(`host ${JSON.stringify(value)}: use https; plain http is only allowed for localhost`);
  }
  return new URL(url.origin);
}

/** Reports whether a URL hostname is this machine (localhost, *.localhost, 127.0.0.0/8, ::1). */
export function isLoopback(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/\.$/, "");
  if (host === "localhost" || host.endsWith(".localhost")) {
    return true;
  }
  if (host === "[::1]" || host === "::1") {
    return true;
  }
  return /^127(\.\d{1,3}){3}$/.test(host);
}
