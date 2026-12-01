import React, { StrictMode, useId, useMemo, useState } from 'react';
import { renderToString } from 'react-dom/server';

interface Article {
  id: string;
  title: string;
  summary: string;
}

interface ArticlesPayload {
  title: string;
  articles: Article[];
  xssPayload?: string;
}

function escapeHTML(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function escapeScriptJSON(value: unknown): string {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

function ArticleList({
  requestUrl,
  isSSR,
  articles,
}: {
  requestUrl: string;
  isSSR: boolean;
  articles: Article[];
}) {
  const sectionId = useId();
  const [filter] = useState('');
  const visibleArticles = useMemo(() => {
    if (!filter) return articles;
    return articles.filter((a) => a.title.includes(filter));
  }, [articles, filter]);

  return (
    <main data-request-url={requestUrl} data-ssr={String(isSSR)}>
      <section aria-labelledby={sectionId}>
        <h1 id={sectionId}>Articles ({visibleArticles.length})</h1>
        <ul>
          {visibleArticles.map((article) => (
            <li key={article.id} data-article-id={article.id}>
              <h2>{article.title}</h2>
              <p>{article.summary}</p>
            </li>
          ))}
        </ul>
      </section>
    </main>
  );
}

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const isSSR = typeof window === 'undefined';
    if (!isSSR) {
      return new Response('Expected typeof window === "undefined" during SSR', {
        status: 500,
      });
    }

    const url = new URL(request.url);
    const apiUrl = `/api/articles${url.search}`;
    const res = await fetch(apiUrl);
    if (!res.ok) {
      return new Response(`Upstream /api/articles error: ${res.status}`, {
        status: 502,
      });
    }

    const payload = (await res.json()) as ArticlesPayload;
    const pageTitle = payload.title || 'React 19 SSR';

    const appHTML = renderToString(
      <StrictMode>
        <ArticleList
          requestUrl={url.pathname + url.search}
          isSSR={isSSR}
          articles={payload.articles}
        />
      </StrictMode>
    );

    const dehydratedData = {
      requestUrl: url.pathname + url.search,
      isSSR,
      articles: payload.articles,
      xssPayload: payload.xssPayload ?? '</script><img src=x onerror=alert(1)>',
    };

    const html = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeHTML(pageTitle)}</title>
</head>
<body>
  <div id="root">${appHTML}</div>
  <script id="__SSR_DATA__" type="application/json">${escapeScriptJSON(dehydratedData)}</script>
</body>
</html>`;

    return new Response(html, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
      },
    });
  },
};
