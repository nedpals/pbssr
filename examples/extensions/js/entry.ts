import { get, has } from 'app:kv';

export function syncTag(input: string): { tagged: string; runCount: number; priorScratch: string | null } {
  const priorScratch = syncExt.getScratch('last');
  syncExt.putScratch('last', input);
  return {
    tagged: syncExt.tag(input),
    runCount: syncExt.runCount(),
    priorScratch,
  };
}

export async function asyncRead(key: string): Promise<string> {
  return await asyncKV.get(key);
}

export async function asyncReadAborted(key: string): Promise<string> {
  const controller = new AbortController();
  const pending = asyncKV.get(key, { signal: controller.signal });
  controller.abort();
  return await pending;
}

export async function nativeRead(key: string): Promise<{ exists: boolean; value: string | null }> {
  const exists = has(key);
  const value = await get(key);
  return { exists, value };
}

export async function combined(key: string): Promise<{
  tagged: string;
  asyncValue: string;
  nativeValue: string | null;
}> {
  const [asyncValue, nativeValue] = await Promise.all([asyncKV.get(key), get(key)]);
  return {
    tagged: syncExt.tag(key),
    asyncValue,
    nativeValue,
  };
}

export function recordScratch(key: string, value: string): void {
  syncExt.putScratch(key, value);
}
