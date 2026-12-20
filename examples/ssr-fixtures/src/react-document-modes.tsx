import React from 'react';
import { renderToString } from 'react-dom/server';
import { PassThrough, Readable } from 'node:stream';
import {
  createHtmlResponse,
  extractTemplateAssets,
  renderDocumentMode,
} from '../../../js/server.js';
import {
  DocumentBodyAssets,
  DocumentHeadAssets,
} from '../../../js/react-server.js';

interface FixtureContext {
  template?: string;
  nonce?: string;
}

function FullDocument({
  title,
  template,
  nonce,
  body,
}: {
  title: string;
  template: string;
  nonce?: string;
  body?: React.ReactNode;
}) {
  const assets = extractTemplateAssets(template);
  return (
    <html lang="en">
      <head>
        <meta charSet="utf-8" />
        <title>{title}</title>
        <DocumentHeadAssets assets={assets} nonce={nonce} />
      </head>
      <body>
        <div id="root">{body}</div>
        <DocumentBodyAssets assets={assets} nonce={nonce} />
      </body>
    </html>
  );
}

export default {
  async fetch(request: Request, ctx?: FixtureContext): Promise<Response> {
    const url = new URL(request.url);
    const template = ctx?.template ?? '';
    const nonce = ctx?.nonce;

    // Reference dead barrel imports so bundlers keep them wired to the fail-fast stub.
    if (url.pathname === '/stream-fail') {
      new PassThrough();
      return new Response('unreachable');
    }
    if (url.pathname === '/stream-static-fail') {
      Readable.fromWeb(new ReadableStream() as never);
      return new Response('unreachable');
    }

    if (url.pathname === '/doc-prod' || url.pathname === '/doc-dev') {
      const title = url.pathname === '/doc-dev' ? 'Dev Document' : 'Prod Document';
      const html = renderToString(
        <FullDocument
          title={title}
          template={template}
          nonce={nonce}
          body={<main data-stub-type={typeof PassThrough}>Rendered in Goja</main>}
        />,
      );
      return createHtmlResponse(html, {
        status: 200,
        headers: { 'x-doc-kind': url.pathname.slice(1) },
      });
    }

    if (url.pathname === '/raw-bootstrap') {
      const documentTemplate = template || '<!doctype html><html><body><div id="root"></div></body></html>';
      return renderDocumentMode(documentTemplate, {
        mode: 'full',
        html: '<main>Raw Goja Body</main>',
        rawBootstrap: '{"text":"</script><img src=x onerror=alert(1)> & \u2028 \u2029"}',
        nonce: 'raw"nonce><script>',
      }, { bootstrapId: 'raw"data\r' });
    }

    if (url.pathname === '/mode/full') {
      return renderDocumentMode(template, {
        mode: 'full',
        html: '<main>Full Goja Body</main>',
        headHtml: '<title>Full Mode</title><meta name="description" content="Full SSR">',
        bootstrap: { ok: true, xss: '</script><img src=x onerror=alert(1)>' },
        status: 200,
        headers: { 'x-render-mode': 'full' },
      });
    }

    if (url.pathname === '/mode/head-only') {
      const status = url.searchParams.get('missing') === '1' ? 404 : 200;
      return renderDocumentMode(template, {
        mode: 'head-only',
        headHtml: '<title>Private Invite</title><meta name="robots" content="noindex">',
        status,
        headers: {
          'x-render-mode': 'head-only',
          'x-robots-tag': 'noindex, nofollow',
        },
        ...({
          html: '<main>LEAKED_BODY</main>',
          bootstrap: { secret: 'LEAKED_SECRET' },
        } as object),
      });
    }

    if (url.pathname === '/mode/shell') {
      return renderDocumentMode(template, {
        mode: 'shell',
        status: 200,
        headers: {
          'x-render-mode': 'shell',
          'cache-control': 'no-store',
        },
      });
    }

    return new Response('not found', { status: 404 });
  },
};
