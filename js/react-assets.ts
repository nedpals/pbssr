import { createElement, Fragment } from 'react';
import type { TemplateAssets } from './server.js';

export interface ViteAssetProps {
  assets?: TemplateAssets;
}

/** Client CSS and module preloads for a framework-owned document head. */
export function ViteHead({ assets }: ViteAssetProps) {
  if (!assets) return null;
  return createElement(
    Fragment,
    null,
    ...assets.stylesheets.map((href) =>
      createElement('link', { key: `css:${href}`, rel: 'stylesheet', href }),
    ),
    ...assets.modulePreloads.map((href) =>
      createElement('link', {
        key: `preload:${href}`,
        rel: 'modulepreload',
        href,
        crossOrigin: '',
      }),
    ),
  );
}

/** Vite's dev preamble and client entry modules, in execution order. */
export function ViteScripts({ assets }: ViteAssetProps) {
  if (!assets) return null;
  return createElement(
    Fragment,
    null,
    ...assets.inlineScripts.map((script, index) =>
      createElement('script', {
        key: `inline:${index}`,
        type: script.type,
        dangerouslySetInnerHTML: { __html: script.content },
      }),
    ),
    ...assets.scripts.map((src) =>
      createElement('script', { key: src, type: 'module', src, crossOrigin: '' }),
    ),
  );
}
