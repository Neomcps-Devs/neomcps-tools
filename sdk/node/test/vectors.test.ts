// Every case of spec/oauth-vectors.json, which the CLI's tests run too.
import { describe, expect, test } from "bun:test";
import vectors from "../../../spec/oauth-vectors.json" with { type: "json" };
import {
  codeChallenge,
  codeVerifier,
  normalizeUserCode,
  pollForToken,
  readAuthorizationResponse,
  readDeviceAuthorization,
  readTokenResponse,
  redirectMatches,
  type TokenResponse,
} from "../src/auth/oauth.js";
import { OAuthError } from "../src/index.js";

describe("pkce", () => {
  test("RFC 7636 appendix B", () => {
    const v = vectors.pkce;
    expect(v.method).toBe("S256");
    expect(codeVerifier(Uint8Array.from(v.verifier_octets))).toBe(v.code_verifier);
    expect(codeChallenge(v.code_verifier)).toBe(v.code_challenge);
  });

  test.each(vectors.pkce.verifiers.map((c) => [c.why ?? c.verifier.slice(0, 12), c] as const))(
    "verifier: %s",
    (_, c) => {
      if (c.valid) {
        expect(codeChallenge(c.verifier)).toMatch(/^[A-Za-z0-9_-]{43}$/);
      } else {
        expect(() => codeChallenge(c.verifier)).toThrow(TypeError);
      }
    },
  );

  test("a new verifier is 43 characters and accepted", () => {
    const verifier = codeVerifier();
    expect(verifier).toHaveLength(43);
    expect(codeChallenge(verifier)).toHaveLength(43);
    expect(codeVerifier()).not.toBe(verifier);
  });
});

describe("loopback redirects", () => {
  test.each(vectors.loopback_redirects.cases.map((c) => [`${c.registered} ~ ${c.presented}`, c] as const))(
    "%s",
    (_, c) => {
      expect(redirectMatches(c.registered, c.presented)).toBe(c.match);
    },
  );
});

describe("authorization responses", () => {
  const { sent_state, cases } = vectors.authorization_responses;
  test.each(cases.map((c) => [c.why ?? c.result, c] as const))("%s", (_, c) => {
    const answer = readAuthorizationResponse(new URLSearchParams(c.query), sent_state, vectors.issuer);
    expect(answer.result).toBe(c.result as typeof answer.result);
    if (answer.result === "code") {
      expect(answer.code).toBe(c.code!);
    }
    if (answer.result === "error") {
      expect(answer.error).toBe(c.error!);
    }
  });
});

describe("device", () => {
  const issuer = new URL(vectors.issuer);

  test("the authorization response", () => {
    const body = vectors.device.authorization_response;
    const now = Date.parse("2026-12-24T10:00:00Z");
    const device = readDeviceAuthorization({ status: 200, body, requestId: undefined }, issuer, now);
    expect(device).toEqual({
      deviceCode: body.device_code,
      userCode: body.user_code,
      verificationUri: body.verification_uri,
      verificationUriComplete: body.verification_uri_complete,
      expiresAt: new Date(now + body.expires_in * 1000),
      interval: body.interval,
    });
  });

  test("the alphabet is neo's", () => {
    for (const letter of "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
      const accepted = normalizeUserCode(letter.repeat(8)) !== undefined;
      expect(accepted).toBe(vectors.device.alphabet.includes(letter));
    }
  });

  test.each(vectors.device.user_codes.map((c) => [JSON.stringify(c.entered), c] as const))("user code %s", (_, c) => {
    expect(normalizeUserCode(c.entered) ?? null).toBe(c.normalized);
  });

  test.each(vectors.device.polling.cases.map((c) => [c.answers.join(", "), c] as const))(
    "polling: %s",
    async (_, c) => {
      const waits: number[] = [];
      const answers = [...c.answers];
      const poll = async (): Promise<TokenResponse> => {
        const answer = answers.shift();
        if (answer === "token") {
          return {
            tokens: { access_token: "a", refresh_token: "r", token_type: "Bearer", expires_at: "" },
            scopes: [],
          };
        }
        throw new OAuthError({ error: answer ?? "no answer left", status: 400 });
      };
      const result = await pollForToken(poll, c.interval, new Date(Date.now() + 60_000), async (s) => {
        waits.push(s);
      }).then(
        () => "token",
        (e: unknown) => {
          const error = e instanceof OAuthError ? e.error : String(e);
          return error === "access_denied" ? "denied" : error === "expired_token" ? "expired" : "error";
        },
      );
      expect(result).toBe(c.result);
      expect(waits).toEqual(c.waits);
      expect(answers).toEqual([]);
    },
  );
});

describe("token responses", () => {
  const receivedAt = Date.parse("2026-12-24T10:00:00Z");
  test.each(vectors.token_responses.cases.map((c) => [c.why ?? `${c.status} ${c.result}`, c] as const))(
    "%s",
    (_, c) => {
      const read = () => readTokenResponse(c.status, c.body, receivedAt, "req-1");
      switch (c.result) {
        case "ok": {
          const answer = read();
          expect(answer.scopes).toEqual(c.scopes!);
          expect(answer.tokens).toEqual({
            access_token: (c.body as { access_token: string }).access_token,
            refresh_token: (c.body as { refresh_token: string }).refresh_token,
            token_type: "Bearer",
            expires_at: "2026-12-24T11:00:00.000Z",
          });
          break;
        }
        case "invalid":
          expect(read).toThrow(`neo's token response is not usable: ${c.why}`);
          break;
        case "error": {
          const err = (() => {
            try {
              read();
            } catch (e) {
              return e;
            }
          })();
          expect(err).toBeInstanceOf(OAuthError);
          expect((err as OAuthError).error).toBe(c.error!);
          expect((err as OAuthError).status).toBe(c.status);
          expect((err as OAuthError).requestId).toBe("req-1");
          break;
        }
        default:
          throw new Error(`unknown result ${c.result}`);
      }
    },
  );
});
