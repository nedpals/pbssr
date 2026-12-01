import React, { Suspense, use } from 'react';
import { renderToReadableStream } from 'react-dom/server';

interface ArticleDetail {
  id: string;
  title: string;
  body: string;
}

function scheduleAsyncTick(): Promise<void> {
  return new Promise((resolve) => {
    if (typeof MessageChannel !== 'undefined') {
      const mc = new MessageChannel();
      mc.port1.onmessage = () => resolve();
      mc.port2.postMessage(null);
    } else {
      setTimeout(resolve, 0);
    }
  });
}

async function loadArticle(search: string): Promise<ArticleDetail> {
  const res = await fetch(`/api/article${search}`);
  if (!res.ok) {
    throw new Error(`Failed to load article: ${res.status}`);
  }
  const data = (await res.json()) as ArticleDetail;
  await scheduleAsyncTick();
  return data;
}

function ArticleView({ articlePromise }: { articlePromise: Promise<ArticleDetail> }) {
  const article = use(articlePromise);
  return (
    <article data-article-id={article.id}>
      <h1>{article.title}</h1>
      <p>{article.body}</p>
    </article>
  );
}

function StreamingApp({
  requestUrl,
  articlePromise,
}: {
  requestUrl: string;
  articlePromise: Promise<ArticleDetail>;
}) {
  return (
    <html lang="en">
      <head>
        <meta charSet="utf-8" />
        <title>React 19 Streaming SSR</title>
      </head>
      <body>
        <main data-request-url={requestUrl} data-ssr={String(typeof window === 'undefined')}>
          <Suspense fallback={<div data-fallback="true">Loading article...</div>}>
            <ArticleView articlePromise={articlePromise} />
          </Suspense>
        </main>
      </body>
    </html>
  );
}

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const url = new URL(request.url);
    const mode = url.searchParams.get('mode') ?? 'allReady';
    const articlePromise = loadArticle(url.search);

    const stream = await renderToReadableStream(
      <StreamingApp requestUrl={url.pathname + url.search} articlePromise={articlePromise} />,
      {
        onError(error) {
          console.error('react-stream SSR error:', error);
        },
      }
    );

    if (mode !== 'direct') {
      await stream.allReady;
    }

    return new Response(stream, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
      },
    });
  },
};
