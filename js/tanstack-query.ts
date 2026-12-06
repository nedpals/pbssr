import type { AnyRouter } from '@tanstack/react-router';
import { setupRouterSsrQueryIntegration, type Options } from '@tanstack/react-router-ssr-query';
import type { DehydrateOptions } from '@tanstack/react-query';

const CLOCK_KEY = '__pbssrQueryClock';
const installed = new WeakSet<AnyRouter>();

export interface TanStackQuerySsrOptions<TRouter extends AnyRouter> extends Omit<
  Options<TRouter>,
  'dehydrateOptions'
> {
  /** Explicitly select the queries that may leave the server. */
  dehydrateOptions: DehydrateOptions & {
    shouldDehydrateQuery: NonNullable<DehydrateOptions['shouldDehydrateQuery']>;
  };
  /** Share the application's server render timestamp. Defaults to Date.now(). */
  now?: number;
}

/** Use TanStack's transport and lifecycle, then rebase newly hydrated initial queries. */
export function setupTanStackQuerySsr<TRouter extends AnyRouter>(
  options: TanStackQuerySsrOptions<TRouter>,
): void {
  const { router, queryClient, now = Date.now(), ...upstream } = options;
  if (installed.has(router))
    throw new Error('pbssr: Query SSR integration is already installed on this router');
  if (typeof upstream.dehydrateOptions?.shouldDehydrateQuery !== 'function') {
    throw new Error('pbssr: Query SSR requires an explicit shouldDehydrateQuery policy');
  }
  if (!Number.isFinite(now)) throw new Error('pbssr: Query SSR render timestamp must be finite');
  installed.add(router);

  const dehydrate = router.options.dehydrate;
  router.options.dehydrate = async () => {
    const data = await dehydrate?.();
    if (data && CLOCK_KEY in data)
      throw new Error(`pbssr: ${CLOCK_KEY} is reserved for the Query SSR clock`);
    return { ...data, [CLOCK_KEY]: { version: 1, now } };
  };

  setupRouterSsrQueryIntegration({ ...upstream, router, queryClient });
  const hydrate = router.options.hydrate;
  router.options.hydrate = async (data) => {
    const clock = data?.[CLOCK_KEY];
    if (clock?.version !== 1 || !Number.isFinite(clock.now)) {
      throw new Error('pbssr: missing or unsupported Query SSR clock');
    }
    const previous = new Map(
      queryClient
        .getQueryCache()
        .getAll()
        .map((query) => [query, query.state.dataUpdatedAt]),
    );
    await hydrate?.(data);
    const clientNow = Date.now();
    const offset = clientNow - clock.now;
    for (const query of queryClient.getQueryCache().getAll()) {
      const updatedAt = query.state.dataUpdatedAt;
      if (
        query.state.status !== 'success' ||
        !Number.isFinite(updatedAt) ||
        updatedAt <= 0 ||
        previous.get(query) === updatedAt
      )
        continue;
      query.setState({ dataUpdatedAt: Math.min(updatedAt + offset, clientNow) });
    }
  };
}
