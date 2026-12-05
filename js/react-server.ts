import { renderToString, type ServerOptions } from 'react-dom/server';
import type { ReactNode } from 'react';
import { extractHoistedHeadTags, type DocumentPage } from './server.js';

/** Render React's own head elements and body for the document handler. */
export function renderReactPage<State = unknown>(app: ReactNode, options?: ServerOptions): DocumentPage<State> {
  const { headHtml, bodyHtml } = extractHoistedHeadTags(renderToString(app, options));
  return { html: bodyHtml, headHtml };
}
