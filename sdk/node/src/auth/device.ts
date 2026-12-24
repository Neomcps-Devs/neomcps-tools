import {
  type AuthorizationServer,
  type DeviceCode,
  firstPartyClientId,
  pollForToken,
  postForm,
  readDeviceAuthorization,
  requestToken,
  SDK_CLIENT_DOCUMENT,
  type TokenResponse,
} from "./oauth.js";
import { OAuthProvider, type SignInOptions, type SignInRequest } from "./session.js";
import type { TokenContext } from "./token.js";

export interface DeviceOptions extends SignInOptions {
  /** Shows the person the code and the page to confirm it on. Default: both on standard error. */
  onCode?: (code: DeviceCode) => void | Promise<void>;
}

const DEVICE_CODE_GRANT = "urn:ietf:params:oauth:grant-type:device_code";

/**
 * Device authorization (RFC 8628), for a machine where no browser opens (SSH, containers): the person confirms a
 * code on neo's /device page from any browser. neo offers it to its first-party clients only, so this sign-in always
 * uses neo's node-sdk.json client.
 */
export class DeviceProvider extends OAuthProvider {
  protected readonly source = "auth.device";
  readonly #onCode: (code: DeviceCode) => void | Promise<void>;

  constructor(options: DeviceOptions = {}) {
    super(options);
    this.#onCode = options.onCode ?? printCode;
  }

  protected clientId(server: AuthorizationServer): string {
    return firstPartyClientId(server.issuer, SDK_CLIENT_DOCUMENT);
  }

  protected async signIn(
    server: AuthorizationServer,
    request: SignInRequest,
    context: TokenContext,
  ): Promise<TokenResponse> {
    if (server.deviceEndpoint === undefined) {
      throw new Error(`${server.issuer} offers no device authorization`);
    }
    const answer = await postForm(context, server.deviceEndpoint, {
      client_id: request.clientId,
      scope: request.scope,
      resource: server.resource,
      org_hint: request.org,
    });
    const device = readDeviceAuthorization(answer, new URL(server.issuer), Date.now());
    await this.#onCode({
      userCode: device.userCode,
      verificationUri: device.verificationUri,
      verificationUriComplete: device.verificationUriComplete,
      expiresAt: device.expiresAt,
    });
    const poll = () =>
      requestToken(context, server, {
        grant_type: DEVICE_CODE_GRANT,
        device_code: device.deviceCode,
        client_id: request.clientId,
      });
    return pollForToken(poll, device.interval, device.expiresAt, (seconds) => sleep(seconds * 1000, context.signal));
  }
}

function printCode(code: DeviceCode): void {
  const steps = code.verificationUriComplete
    ? [`To sign in to neo, open ${code.verificationUriComplete}`, `and check that it shows the code ${code.userCode}.`]
    : [`To sign in to neo, open ${code.verificationUri}`, `and enter the code ${code.userCode}.`];
  steps.push("Enter the code only if you started this sign-in yourself.");
  process.stderr.write(`${steps.join("\n")}\n`);
}

/** Waits ms, or rejects with the signal's reason once it aborts. */
function sleep(ms: number, signal: AbortSignal | undefined): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(signal.reason);
      return;
    }
    const onAbort = () => {
      clearTimeout(timer);
      reject(signal?.reason);
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}
