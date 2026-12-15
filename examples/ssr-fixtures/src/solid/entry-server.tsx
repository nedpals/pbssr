import { generateHydrationScript, renderToString } from 'solid-js/web';
import { createRequestHandler, escapeHtml } from '../../../../js/server.js';
import App, { type SolidProps } from './App';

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

export default createRequestHandler((request) => {
  const props = propsFor(request);
  const html = renderToString(() => <App {...props} />);
  return {
    html,
    headHtml: `<title>${escapeHtml(`${props.label} inside Goja`)}</title>${generateHydrationScript({ nonce: SOLID_NONCE })}`,
    bootstrap: props,
  };
}, { nonce: SOLID_NONCE });
