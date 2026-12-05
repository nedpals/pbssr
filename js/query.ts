/** Rebase query timestamps onto the browser clock before hydration and router loading. */
export function normalizeQueryTimestamps<T extends { queries: Array<{ state: { dataUpdatedAt: number } }> }>(
  state: T,
  serverNow: number,
  clientNow = Date.now(),
): T {
  if (!Array.isArray(state.queries) || state.queries.length === 0) return state;
  if (!Number.isFinite(serverNow) || !Number.isFinite(clientNow)) return state;
  const offset = clientNow - serverNow;
  return {
    ...state,
    queries: state.queries.map((query) => ({
      ...query,
      state: {
        ...query.state,
        dataUpdatedAt: Number.isFinite(query.state.dataUpdatedAt) && query.state.dataUpdatedAt > 0
          ? Math.min(query.state.dataUpdatedAt + offset, clientNow)
          : clientNow,
      },
    })),
  };
}
