import { hydrate, render } from 'solid-js/web';
import { mountDocument } from '../../../../js/client.js';
import App, { type SolidProps } from './App';
import './app.css';

function parse(raw: string): SolidProps | undefined {
  try {
    const value = JSON.parse(raw) as Partial<SolidProps> | null;
    if (
      typeof value !== 'object' ||
      value === null ||
      typeof value.label !== 'string' ||
      typeof value.initialCount !== 'number' ||
      typeof value.requestUrl !== 'string'
    ) {
      return undefined;
    }
    return value as SolidProps;
  } catch {
    return undefined;
  }
}

const fallback: SolidProps = { label: 'Solid', initialCount: 0, requestUrl: '/' };

void mountDocument<SolidProps, unknown>({
  parse,
  hydrate: (root, bootstrap) => hydrate(() => <App {...(bootstrap ?? fallback)} />, root),
  render: (root) => render(() => <App {...fallback} />, root),
}).catch((error: unknown) => {
  console.error('pbssr Solid mount failed', error);
});
