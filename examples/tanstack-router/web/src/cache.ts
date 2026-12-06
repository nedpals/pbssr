import {
  defaultShouldDehydrateQuery,
  dehydrate,
  hydrate,
  type DehydratedState,
  type DehydrateOptions,
  type QueryClient,
} from "@tanstack/react-query";

const CACHE_KEY = "pbssr.notes.v1";
const MAX_AGE = 24 * 60 * 60 * 1000;

// This example's note queries contain public data. Applications choose their own allowlist.
export const noteDehydrateOptions: DehydrateOptions = {
  shouldDehydrateMutation: () => false,
  shouldDehydrateQuery: (query) =>
    query.queryKey[0] === "notes" && defaultShouldDehydrateQuery(query),
};

export function dehydrateNotes(client: QueryClient) {
  return dehydrate(client, noteDehydrateOptions);
}

// The official integration restores Query state; the application corrects its clock.
export function rebaseHydratedNotes(client: QueryClient, serverNow: number) {
  const clientNow = Date.now();
  if (!Number.isFinite(serverNow)) return;
  const offset = clientNow - serverNow;
  for (const query of client.getQueryCache().findAll({ queryKey: ["notes"] })) {
    const updatedAt = query.state.dataUpdatedAt;
    if (
      query.state.status !== "success" ||
      !Number.isFinite(updatedAt) ||
      updatedAt <= 0
    )
      continue;
    query.setState({ dataUpdatedAt: Math.min(updatedAt + offset, clientNow) });
  }
}

// A shell has no server cache. Restore storage before its route loaders run.
export function restoreNotes(client: QueryClient) {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (!raw) return;
    const saved = JSON.parse(raw) as {
      savedAt: number;
      state: DehydratedState;
    };
    if (Date.now() - saved.savedAt < MAX_AGE) hydrate(client, saved.state);
  } catch {
    // Storage can be unavailable or contain data from an older build.
  }
}

// Subscribe after hydration commits so storage cannot change the first rendered tree.
export function persistNotes(client: QueryClient) {
  const save = () => {
    try {
      localStorage.setItem(
        CACHE_KEY,
        JSON.stringify({ savedAt: Date.now(), state: dehydrateNotes(client) }),
      );
    } catch {
      // The route still works when storage is disabled or full.
    }
  };
  save();
  return client.getQueryCache().subscribe(save);
}
