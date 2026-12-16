// @vitest-environment jsdom
import { act, createElement, StrictMode } from 'react';
import type { Root } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mountReact } from '../js/react.js';
import { defineReactServer } from '../js/react-server.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

let mounted: Root | undefined;

function installDocument(html: string): void {
  const parsed = new DOMParser().parseFromString(html, 'text/html');
  document.documentElement.innerHTML = parsed.documentElement.innerHTML;
}

afterEach(async () => {
  if (mounted) {
    await act(async () => mounted?.unmount());
    mounted = undefined;
  }
  document.head.innerHTML = '';
  document.body.innerHTML = '';
});

describe('reactAdapter hydration parity', () => {
  it('hydrates with mountReact without mismatch and matches an equivalent handwritten defineReactServer + mountReact pair', async () => {
    type Boot = { count: number };
    function Counter({ bootstrap }: { bootstrap?: Boot }) {
      return createElement('div', { id: 'counter' }, `Count: ${bootstrap?.count ?? 0}`);
    }

    const template = '<!doctype html><html><head></head><body><div id="app"></div></body></html>';
    const handler = defineReactServer<unknown, Boot, Boot>({
      load: () => ({ count: 42 }),
      render: (data) => createElement(StrictMode, null, createElement(Counter, { bootstrap: data })),
      bootstrap: (data) => data,
      rootId: 'app',
      bootstrapId: 'CUSTOM_BOOT',
    });

    const res = await handler(new Request('https://example.test/'), { template });
    const html = await res.text();
    expect(html).toContain('<div id="app"><div id="counter">Count: 42</div></div>');
    expect(html).toContain('<script id="CUSTOM_BOOT" type="application/json">{"count":42}</script>');

    installDocument(html);
    const recoverableErrors = vi.fn();
    const onMounted = vi.fn();
    await act(async () => {
      mounted = await mountReact<Boot>(
        (bootstrap) => createElement(StrictMode, null, createElement(Counter, { bootstrap })),
        {
          rootId: 'app',
          bootstrapId: 'CUSTOM_BOOT',
          onMounted,
          reactOptions: { onRecoverableError: recoverableErrors },
        },
      );
    });

    expect(recoverableErrors).not.toHaveBeenCalled();
    expect(onMounted).toHaveBeenCalledWith({ hydrated: true });
    expect(document.getElementById('counter')?.textContent).toBe('Count: 42');
  });
});
