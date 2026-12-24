/**
 * Where a sign-in the application runs itself (auth.loopback, auth.device) keeps its tokens. The default store is in
 * memory, so a process that exits signs in again; an application that should stay signed in brings its own store
 * (a database row, a secrets manager, a file it protects). The CLI's sign-ins are never kept here: the SDK reaches
 * them through `neomcps auth token --json` (spec/credentials.md).
 */

/** The tokens of one sign-in, in the JSON shape the CLI keeps in the keychain (spec/credentials.md, "Tokens"). */
export interface StoredTokens {
  access_token: string;
  /** Single use: neo rotates it on every refresh and ends the grant when a used one comes back. */
  refresh_token: string;
  token_type: string;
  /** The access token's expiry (RFC 3339, UTC). */
  expires_at: string;
}

/** A store of sign-ins, by key. Every method may be called concurrently, from any number of clients. */
export interface TokenStore {
  get(key: string): Promise<StoredTokens | undefined>;
  set(key: string, tokens: StoredTokens): Promise<void>;
  delete(key: string): Promise<void>;
  /**
   * Runs fn while holding key's lock, released when fn settles. Refresh tokens rotate, so two refreshes of one
   * sign-in at once would end the grant: the SDK refreshes, signs in and signs out only under this lock, and reads
   * the tokens again inside it. A store shared by several processes needs a lock they all honor.
   */
  lock<T>(key: string, fn: () => Promise<T>): Promise<T>;
}

/** A store that lives as long as the process; its lock serializes the callers of one key in this process. */
export function memoryStore(): TokenStore {
  const items = new Map<string, StoredTokens>();
  const tails = new Map<string, Promise<void>>();
  return {
    get: (key) => Promise.resolve(items.get(key)),
    set: (key, tokens) => {
      items.set(key, Object.freeze({ ...tokens }));
      return Promise.resolve();
    },
    delete: (key) => {
      items.delete(key);
      return Promise.resolve();
    },
    async lock<T>(key: string, fn: () => Promise<T>): Promise<T> {
      const before = tails.get(key) ?? Promise.resolve();
      let release = () => {};
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      const tail = before.then(() => held);
      tails.set(key, tail);
      await before;
      try {
        return await fn();
      } finally {
        release();
        if (tails.get(key) === tail) {
          tails.delete(key);
        }
      }
    },
  };
}
