import ReactDOMServer, {
  type RenderToReadableStreamOptions,
  type ServerOptions,
} from 'react-dom/server';
import type { ReactNode } from 'react';
import { extractHoistedHeadTags, type DocumentPage, type StreamDocumentPage } from './server.js';

export {
  DocumentBodyAssets,
  DocumentHeadAssets,
  type DocumentAssetsProps,
} from './react-document.js';
export type {
  TemplateAssets,
  TemplateInlineScript,
  TemplateLinkAsset,
  TemplateScriptAsset,
} from './server.js';

export interface RenderReactStreamOptions extends RenderToReadableStreamOptions {
  status?: number;
  headers?: HeadersInit;
  allReady?: boolean;
}

/** Render React's own head elements and body for the document handler. */
export function renderReactPage<State = unknown>(app: ReactNode, options?: ServerOptions): DocumentPage<State> {
  const { headHtml, bodyHtml } = extractHoistedHeadTags(ReactDOMServer.renderToString(app, options));
  return { html: bodyHtml, headHtml };
}

/** Render a React tree to a StreamDocumentPage for streaming into a document template. */
export async function renderReactPageStream<State = unknown>(
  app: ReactNode,
  options: RenderReactStreamOptions = {},
): Promise<StreamDocumentPage<State>> {
  const { status, headers, allReady, ...reactOptions } = options;
  const stream = await ReactDOMServer.renderToReadableStream(app, reactOptions);
  if (allReady) {
    await stream.allReady;
  }
  return { stream, status, headers };
}

/** Render a React tree to a streaming HTML Response using React's Web Streams server renderer. */
export async function renderReactStream(
  app: ReactNode,
  options: RenderReactStreamOptions = {},
): Promise<Response> {
  const { status, headers: initHeaders, allReady, ...reactOptions } = options;
  const stream = await ReactDOMServer.renderToReadableStream(app, reactOptions);
  if (allReady) {
    await stream.allReady;
  }
  const headers = new Headers(initHeaders);
  if (!headers.has('content-type')) {
    headers.set('content-type', 'text/html; charset=utf-8');
  }
  return new Response(stream, { status: status ?? 200, headers });
}
