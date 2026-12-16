import {
  generateHydrationScript,
  renderToStream,
  renderToString,
  renderToStringAsync,
} from 'solid-js/web';
import { createRequestHandler, escapeHtml } from '../../../../js/server.js';
import App, { type SolidProps } from './App';
import AsyncApp from './AsyncApp';

const SOLID_NONCE = 'pbssr-solid-nonce';

function propsFor(request: Request): SolidProps {
  const url = new URL(request.url);
  const rawCount = Number(url.searchParams.get('count') ?? '5');
  return {
    label: url.searchParams.get('label') ?? 'Solid',
    initialCount: Number.isFinite(rawCount) ? rawCount : 5,
    requestUrl: url.pathname + url.search,
  };
}

export default createRequestHandler(async (request) => {
  const url = new URL(request.url);
  const props = propsFor(request);
  const asyncRoute = url.pathname === '/async' || url.pathname === '/stream';
  const headHtml = `<title>${escapeHtml(`${props.label}${asyncRoute ? ' async' : ''} inside Goja`)}</title>${generateHydrationScript({ nonce: SOLID_NONCE })}`;
  if (url.pathname === '/async') {
    const html = await renderToStringAsync(() => <AsyncApp {...props} />, { nonce: SOLID_NONCE });
    return { html, headHtml, bootstrap: props };
  }
  if (url.pathname === '/stream') {
    const encoder = new TextEncoder();
    const rendered = renderToStream(() => <AsyncApp {...props} />, { nonce: SOLID_NONCE });
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        const writable = {
          write(chunk: string) {
            controller.enqueue(encoder.encode(chunk));
          },
          end() {
            controller.close();
          },
        };
        rendered.pipe(writable);
      },
    });
    return { stream, headHtml, bootstrap: props };
  }
  const html = renderToString(() => <App {...props} />);
  return { html, headHtml, bootstrap: props };
}, { nonce: SOLID_NONCE });
