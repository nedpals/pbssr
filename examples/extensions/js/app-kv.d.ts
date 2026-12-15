// TypeScript ambient declarations for the named native import ("app:kv") and
// runtime.Module globals installed by the Go host in examples/extensions.

declare module 'app:kv' {
  export function get(key: string): Promise<string | null>;
  export function has(key: string): boolean;
}

interface SyncExtension {
  tag(input: string): string;
  runCount(): number;
  putScratch(key: string, value: string): void;
  getScratch(key: string): string | null;
}

interface AsyncKVExtension {
  get(key: string, options?: { signal?: AbortSignal }): Promise<string>;
}

declare var syncExt: SyncExtension;
declare var asyncKV: AsyncKVExtension;
