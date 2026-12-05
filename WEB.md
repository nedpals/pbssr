# JavaScript integration (`pbssr`)

Shared document and hydration helpers for PBSSR. The server/client entries have
no framework dependency. React support is an optional subpath, so Vue/Preact users
do not need to import or install React.

## Server document

Use a template containing `<div id="root"></div>` and `<!--pbssr-head-->` once each:

```ts
import { extractHoistedHeadTags, renderDocument } from 'pbssr/server';

export default {
  async fetch(request, context) {
    const state = await loadRequestState(request);
    const { headHtml, bodyHtml } = extractHoistedHeadTags(renderApp(state));
    return renderDocument(context.template, {
      html: bodyHtml, headHtml, bootstrap: state, status: 200,
    });
  },
};
```

`renderDocument` safely serializes JSON into `__PB_SSR_DATA__`, preserves literal
replacement tokens in content, and rejects missing/duplicate markers. Rendered HTML
is trusted renderer output; escape application values before constructing raw HTML.
`rootId`, `bootstrapId`, and `headMarker` are configurable. Head extraction marks
leading title/meta/link tags with `data-pbssr-head` for removal before browser mounting.

## React hydration

```tsx
import { mountReact } from 'pbssr/react';

await mountReact(<App />, {
  parse: parseAppBootstrap, // validate JSON; return undefined for unusable data
  prepare: async (state) => {
    if (state) restoreAppState(state);
    await router.load();
  },
  onMounted: ({ hydrated }) => startBackgroundWork({ hydrated }),
  reactOptions: { onRecoverableError: reportHydrationError },
});
```

When a parser is supplied, PBSSR hydrates only when the root contains server markup
and the parser accepts its bootstrap. Stateless apps can call `mountReact(<App />)`
without a PBSSR JSON envelope; existing markup is hydrated with React's native API.
Use `mode: 'hydrate'` to require hydration (invalid markup/state rejects), or
`mode: 'render'` to force a client render. Auto mode falls back to `createRoot` when
markup or required state is missing. Preparation
failures reject without mounting or removing server head tags. `onMounted` runs
once after the root commits, including under StrictMode; it does not wait for every
Suspense boundary to resolve. Keep offline restoration and other mutations that
could change the initial tree after that commit when hydrating.

`mountReact` resolves to the React root. React still owns hydration and reports
mismatches through `reactOptions.onRecoverableError`; PBSSR does not hide them.

## Other frameworks

`mountDocument` from `pbssr/client` owns the same bootstrap parsing,
preparation, and head handoff. Supply `hydrate(root, state)` and `render(root)`
callbacks using your framework's browser APIs. The callbacks' return value is
returned to the caller. This is a shared lifecycle, not a full framework router
or compiler adapter.

## Query freshness

`normalizeQueryTimestamps` from `pbssr/query` rebases dehydrated query
`dataUpdatedAt` values onto the browser clock before router loading. It preserves
other state and query fields without mutating the original. It has no TanStack
runtime dependency; apps still choose which data to dehydrate and hydrate.
