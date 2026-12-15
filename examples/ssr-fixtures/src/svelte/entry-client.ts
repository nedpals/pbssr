import { hydrate, mount } from 'svelte';
import { mountDocument } from '../../../../js/client.js';
import App from './App.svelte';
import AsyncApp from './AsyncApp.svelte';
import type { SvelteProps } from './entry-server.js';

function parse(raw: string): SvelteProps | undefined {
  try {
    const value = JSON.parse(raw) as Partial<SvelteProps> | null;
    if (
      typeof value !== 'object' ||
      value === null ||
      typeof value.label !== 'string' ||
      typeof value.initialCount !== 'number' ||
      typeof value.requestUrl !== 'string'
    ) {
      return undefined;
    }
    return value as SvelteProps;
  } catch {
    return undefined;
  }
}

const fallback: SvelteProps = { label: 'Svelte', initialCount: 0, requestUrl: '/' };
const component = location.pathname === '/async' ? AsyncApp : App;

void mountDocument<SvelteProps, unknown>({
  parse,
  hydrate: (root, bootstrap) => hydrate(component, { target: root, props: bootstrap ?? fallback }),
  render: (root) => mount(component, { target: root, props: fallback }),
}).catch((error: unknown) => {
  console.error('pbssr Svelte mount failed', error);
});
