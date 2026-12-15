// Explicit Node / Vite dev shim for the "app:kv" named native import.
//
// Alias "app:kv" to this file ONLY in local Node development (for example via a
// serve-only Vite resolve alias or Vitest alias). Never substitute an empty stub
// for capabilities that cannot run in Node; fail loudly instead.

const devStore = new Map<string, string>();

/** Seed synthetic values for local Vite dev or Node unit tests. */
export function seedDevKV(entries: Record<string, string>): void {
  devStore.clear();
  for (const [key, value] of Object.entries(entries)) {
    devStore.set(key, value);
  }
}

export async function get(key: string): Promise<string | null> {
  if (!key) {
    throw new TypeError('app:kv (dev shim) get(key): key is required');
  }
  return devStore.has(key) ? (devStore.get(key) ?? null) : null;
}

export function has(key: string): boolean {
  return devStore.has(key);
}

/**
 * Helper for native-only capabilities that have no safe Node dev equivalent.
 * Throwing explicitly prevents silent drift between Node dev and Goja production.
 */
export function unsupportedInNodeDev(capability: string): never {
  throw new Error(
    `pbssr: native capability "${capability}" is only available in the Goja runtime; test it against Goja instead of Node dev`,
  );
}
