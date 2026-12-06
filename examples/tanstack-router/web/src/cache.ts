import {
  defaultShouldDehydrateQuery,
  dehydrate,
  hydrate,
  type DehydratedState,
  type QueryClient,
} from "@tanstack/react-query";

const CACHE_KEY = "pbssr.notes.v1";
const MAX_AGE = 24 * 60 * 60 * 1000;

// This example's note queries contain public data. Applications choose their own allowlist.
export function dehydrateNotes(client: QueryClient) {
  return dehydrate(client, {
    shouldDehydrateMutation: () => false,
    shouldDehydrateQuery: (query) =>
      query.queryKey[0] === "notes" && defaultShouldDehydrateQuery(query),
  });
}

export function rebaseTimestamps(
  state: DehydratedState,
  serverNow: number,
): DehydratedState {
  const clientNow = Date.now();
  const offset = clientNow - serverNow;
  return {
    ...state,
    queries: state.queries.map((query) => ({
      ...query,
      state: {
        ...query.state,
        dataUpdatedAt: Math.min(query.state.dataUpdatedAt + offset, clientNow),
      },
    })),
  };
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
