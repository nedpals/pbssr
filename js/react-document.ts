import { createElement, Fragment, type ReactNode } from 'react';
import type {
  TemplateAssets,
  TemplateLinkAsset,
  TemplateScriptAsset,
} from './server.js';

export interface DocumentAssetsProps {
  /** Assets extracted via `extractTemplateAssets(context.template)` or supplied manually. */
  assets?: TemplateAssets | null;
  /** Optional per-request CSP nonce applied to rendered link/script elements. */
  nonce?: string;
}

const LINK_STRING_ATTR_MAP: Record<string, string> = {
  as: 'as',
  blocking: 'blocking',
  crossorigin: 'crossOrigin',
  fetchpriority: 'fetchPriority',
  hreflang: 'hrefLang',
  integrity: 'integrity',
  media: 'media',
  nonce: 'nonce',
  referrerpolicy: 'referrerPolicy',
  title: 'title',
  type: 'type',
};

const LINK_BOOLEAN_ATTR_MAP: Record<string, string> = {
  disabled: 'disabled',
};

const SCRIPT_STRING_ATTR_MAP: Record<string, string> = {
  blocking: 'blocking',
  crossorigin: 'crossOrigin',
  fetchpriority: 'fetchPriority',
  integrity: 'integrity',
  nonce: 'nonce',
  referrerpolicy: 'referrerPolicy',
  type: 'type',
};

const SCRIPT_BOOLEAN_ATTR_MAP: Record<string, string> = {
  async: 'async',
  defer: 'defer',
  nomodule: 'noModule',
};

function isSafeAssetUrl(url: string): boolean {
  const normalized = url.replace(/[\u0000-\u0020]+/g, '').toLowerCase();
  return !normalized.startsWith('javascript:') && !normalized.startsWith('vbscript:');
}

function applySafeAttributes(
  target: Record<string, unknown>,
  attributes: Record<string, string> | undefined,
  stringMap: Record<string, string>,
  booleanMap: Record<string, string>,
): void {
  if (!attributes) return;
  for (const [rawName, value] of Object.entries(attributes)) {
    if (typeof value !== 'string') continue;
    const name = rawName.toLowerCase();
    if (Object.prototype.hasOwnProperty.call(booleanMap, name)) {
      target[booleanMap[name]!] = true;
    } else if (Object.prototype.hasOwnProperty.call(stringMap, name)) {
      const propName = stringMap[name]!;
      if (propName === 'nonce' && value.length === 0) continue;
      target[propName] = value;
    }
  }
}

function resolveHeadAssets(assets: TemplateAssets): TemplateLinkAsset[] {
  if (Array.isArray(assets.headAssets)) {
    return assets.headAssets;
  }
  const list: TemplateLinkAsset[] = [];
  for (const href of assets.stylesheets ?? []) {
    list.push({ rel: 'stylesheet', href });
  }
  for (const href of assets.modulePreloads ?? []) {
    list.push({ rel: 'modulepreload', href });
  }
  return list;
}

function resolveBodyAssets(assets: TemplateAssets): TemplateScriptAsset[] {
  if (Array.isArray(assets.bodyAssets)) {
    return assets.bodyAssets;
  }
  const list: TemplateScriptAsset[] = [];
  for (const inline of assets.inlineScripts ?? []) {
    list.push({
      content: inline.content,
      ...(inline.type ? { type: inline.type } : {}),
      ...(inline.attributes ? { attributes: inline.attributes } : {}),
    });
  }
  for (const src of assets.scripts ?? []) {
    list.push({ src, type: 'module' });
  }
  return list;
}

/**
 * Render template stylesheet and modulepreload `<link>` assets in template order,
 * preserving allowlisted attributes and applying an optional CSP nonce.
 *
 * Designed for full-document React layouts (`<html><head>...</head><body>...</body></html>`).
 * Do not combine with `renderDocument` on the same template, which already owns template assets.
 */
export function DocumentHeadAssets({ assets, nonce }: DocumentAssetsProps): ReactNode {
  if (!assets) return null;
  const items = resolveHeadAssets(assets);
  if (items.length === 0) return null;

  const seen = new Set<string>();
  const elements: ReactNode[] = [];
  const effectiveNonce = typeof nonce === 'string' && nonce.length > 0 ? nonce : undefined;

  for (const asset of items) {
    if (asset.rel !== 'stylesheet' && asset.rel !== 'modulepreload') continue;
    const href = typeof asset.href === 'string' ? asset.href.trim() : '';
    if (!href || !isSafeAssetUrl(href)) continue;
    const dedupeKey = `${asset.rel}\0${href}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);

    const props: Record<string, unknown> = {
      key: `pbssr-${asset.rel}:${href}`,
      rel: asset.rel,
      href,
    };
    applySafeAttributes(props, asset.attributes, LINK_STRING_ATTR_MAP, LINK_BOOLEAN_ATTR_MAP);
    if (effectiveNonce !== undefined) {
      props.nonce = effectiveNonce;
    }
    elements.push(createElement('link', props));
  }

  return elements.length > 0 ? createElement(Fragment, null, ...elements) : null;
}

/**
 * Render executable inline and external `<script>` assets in template order
 * (including Vite dev preambles such as React Refresh and `/@vite/client`),
 * preserving allowlisted attributes and applying an optional CSP nonce.
 *
 * Designed for full-document React layouts alongside `DocumentHeadAssets`.
 */
export function DocumentBodyAssets({ assets, nonce }: DocumentAssetsProps): ReactNode {
  if (!assets) return null;
  const items = resolveBodyAssets(assets);
  if (items.length === 0) return null;

  const seenScripts = new Set<string>();
  const elements: ReactNode[] = [];
  const effectiveNonce = typeof nonce === 'string' && nonce.length > 0 ? nonce : undefined;
  let inlineIndex = 0;

  for (const asset of items) {
    if ('src' in asset && typeof asset.src === 'string') {
      const src = asset.src.trim();
      if (!src || !isSafeAssetUrl(src) || seenScripts.has(src)) continue;
      seenScripts.add(src);

      const props: Record<string, unknown> = {
        key: `pbssr-script:${src}`,
      };
      applySafeAttributes(props, asset.attributes, SCRIPT_STRING_ATTR_MAP, SCRIPT_BOOLEAN_ATTR_MAP);
      if (asset.type) {
        props.type = asset.type;
      }
      props.src = src;
      if (effectiveNonce !== undefined) {
        props.nonce = effectiveNonce;
      }
      elements.push(createElement('script', props));
    } else if ('content' in asset && typeof asset.content === 'string') {
      const content = asset.content;
      if (!content.trim()) continue;

      const props: Record<string, unknown> = {
        key: `pbssr-inline:${inlineIndex++}`,
      };
      applySafeAttributes(props, asset.attributes, SCRIPT_STRING_ATTR_MAP, SCRIPT_BOOLEAN_ATTR_MAP);
      if (asset.type) {
        props.type = asset.type;
      }
      if (effectiveNonce !== undefined) {
        props.nonce = effectiveNonce;
      }
      props.dangerouslySetInnerHTML = { __html: content };
      elements.push(createElement('script', props));
    }
  }

  return elements.length > 0 ? createElement(Fragment, null, ...elements) : null;
}
