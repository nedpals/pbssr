import { useEffect, useState, type ReactNode } from "react";
import {
  QueryClient,
  QueryClientProvider,
  hydrate,
  queryOptions,
  useSuspenseQuery,
  type DehydratedState,
} from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  HeadContent,
  Link,
  Outlet,
  Scripts,
  notFound,
  redirect,
  useRouter,
} from "@tanstack/react-router";
import type { TemplateAssets } from "pbssr/server";
import { dehydrateNotes, persistNotes, rebaseTimestamps } from "./cache";

interface Note {
  id: string;
  title: string;
  body: string;
}
interface Runtime {
  assets: TemplateAssets;
  now: number;
  document: boolean;
}
interface RouterContext {
  queryClient: QueryClient;
  runtime: Runtime;
}
interface Bootstrap {
  assets: TemplateAssets;
  now: number;
  queries: string;
}

export const emptyAssets = (): TemplateAssets => ({
  scripts: [],
  stylesheets: [],
  modulePreloads: [],
  inlineScripts: [],
});

const notesQuery = queryOptions({
  queryKey: ["notes", "list"],
  queryFn: async (): Promise<Note[]> => {
    const response = await fetch("/api/notes");
    if (!response.ok)
      throw new Error(`Notes request failed: ${response.status}`);
    return response.json();
  },
});

const noteQuery = (id: string) =>
  queryOptions({
    queryKey: ["notes", "detail", id],
    queryFn: async (): Promise<Note> => {
      const response = await fetch(`/api/notes/${encodeURIComponent(id)}`);
      if (response.status === 404) throw notFound();
      if (!response.ok)
        throw new Error(`Note request failed: ${response.status}`);
      return response.json();
    },
  });

const rootRoute = createRootRouteWithContext<RouterContext>()({
  head: () => ({
    meta: [
      { title: "Field notes | PBSSR" },
      {
        name: "description",
        content: "Notes loaded from an in-process Go API.",
      },
    ],
  }),
  shellComponent: RootShell,
  component: () => (
    <main>
      <nav>
        <Link to="/">All notes</Link>
      </nav>
      <Outlet />
      <Counter />
    </main>
  ),
  notFoundComponent: () => (
    <section>
      <h1>Note not found</h1>
      <Link to="/">All notes</Link>
    </section>
  ),
});

export function SiteDocument({
  assets,
  children,
}: {
  assets: TemplateAssets;
  children?: ReactNode;
}) {
  return (
    <html lang="en">
      <head>
        <meta charSet="UTF-8" />
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <link rel="icon" href="data:," />
        {assets.stylesheets.map((href) => (
          <link key={href} rel="stylesheet" href={href} />
        ))}
        {assets.modulePreloads.map((href) => (
          <link key={href} rel="modulepreload" href={href} crossOrigin="" />
        ))}
        <HeadContent />
      </head>
      <body>
        <div id="root">{children}</div>
        {assets.inlineScripts.map((script, index) => (
          <script
            key={index}
            type={script.type}
            dangerouslySetInnerHTML={{ __html: script.content }}
          />
        ))}
        {assets.scripts.map((src) => (
          <script key={src} type="module" src={src} crossOrigin="" />
        ))}
      </body>
    </html>
  );
}

function RootShell({ children }: { children: ReactNode }) {
  const { runtime } = useRouter().options.context;
  if (runtime.document)
    return (
      <SiteDocument assets={runtime.assets}>
        {children}
        <Scripts />
      </SiteDocument>
    );
  return (
    <>
      <HeadContent />
      {children}
    </>
  );
}

function Counter() {
  const [clicks, setClicks] = useState(0);
  useEffect(() => {
    try {
      setClicks(Number(localStorage.getItem("pbssr.clicks")) || 0);
    } catch {
      /* optional storage */
    }
  }, []);
  return (
    <button
      onClick={() => {
        const next = clicks + 1;
        setClicks(next);
        try {
          localStorage.setItem("pbssr.clicks", String(next));
        } catch {
          /* optional storage */
        }
      }}
    >
      Clicks: {clicks}
    </button>
  );
}

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  loader: ({ context }) => context.queryClient.ensureQueryData(notesQuery),
  component: function Notes() {
    const { data } = useSuspenseQuery(notesQuery);
    return (
      <section>
        <h1>Field notes</h1>
        <ul>
          {data.map((note) => (
            <li key={note.id}>
              <Link to="/notes/$id" params={{ id: note.id }}>
                {note.title}
              </Link>
            </li>
          ))}
        </ul>
      </section>
    );
  },
});

const noteRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/notes/$id",
  loader: ({ context, params }) =>
    context.queryClient.ensureQueryData(noteQuery(params.id)),
  head: ({ loaderData }) => ({
    meta: [{ title: `${loaderData?.title ?? "Note not found"} | PBSSR` }],
  }),
  headers: () => ({ "X-Example-Route": "note" }),
  component: function NotePage() {
    const { id } = noteRoute.useParams();
    const { data } = useSuspenseQuery(noteQuery(id));
    const { runtime } = useRouter().options.context;
    return (
      <article>
        <h1>{data.title}</h1>
        <p>{data.body}</p>
        <p>
          Rendered at <time>{new Date(runtime.now).toISOString()}</time>
        </p>
      </article>
    );
  },
});

const oldRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/old",
  beforeLoad: () => {
    throw redirect({ to: "/notes/$id", params: { id: "1" } });
  },
});

const routeTree = rootRoute.addChildren([indexRoute, noteRoute, oldRoute]);

function ClientLifecycle({
  client,
  children,
}: {
  client: QueryClient;
  children: ReactNode;
}) {
  useEffect(() => {
    // StrictMode replays this effect; cleanup removes the first subscription.
    const stop = persistNotes(client);
    document.documentElement.dataset.mounted = "true";
    return stop;
  }, [client]);
  return children;
}

export function createAppRouter(
  options: {
    assets?: TemplateAssets;
    now?: number;
    isServer?: boolean;
    document?: boolean;
  } = {},
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { staleTime: 60_000, gcTime: Infinity, retry: false },
    },
  });
  const runtime: Runtime = {
    assets: options.assets ?? emptyAssets(),
    now: options.now ?? Date.now(),
    document: options.document ?? false,
  };
  return createRouter({
    routeTree,
    isServer: options.isServer,
    context: { queryClient, runtime },
    dehydrate: (): Bootstrap => ({
      assets: runtime.assets,
      now: runtime.now,
      queries: JSON.stringify(dehydrateNotes(queryClient)),
    }),
    hydrate: (data: Bootstrap) => {
      runtime.assets = data.assets;
      runtime.now = data.now;
      runtime.document = true;
      hydrate(
        queryClient,
        rebaseTimestamps(JSON.parse(data.queries) as DehydratedState, data.now),
      );
    },
    Wrap: ({ children }) => (
      <QueryClientProvider client={queryClient}>
        <ClientLifecycle client={queryClient}>{children}</ClientLifecycle>
      </QueryClientProvider>
    ),
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
