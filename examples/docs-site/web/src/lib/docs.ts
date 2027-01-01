import manifestData from '../content/docs.json';

export interface HeadingInfo {
  level: 1 | 2 | 3;
  id: string;
  text: string;
}

export interface DocNodeMeta {
  callout?: 'note' | 'tip';
  lang?: string;
  title?: string;
  rawCode?: string;
  headingText?: string;
}

export type DocNode =
  | { type: 'text'; value: string }
  | {
      type: 'element';
      tag: string;
      props?: Record<string, string | number>;
      children?: DocNode[];
      meta?: DocNodeMeta;
    };

export interface CompiledDoc {
  headings: HeadingInfo[];
  children: DocNode[];
}

export interface DocManifestEntry {
  route: string;
  title: string;
  section: string;
  file: string;
  summary: string;
}

export interface DocPage extends DocManifestEntry {
  compiled: CompiledDoc;
}

export interface DocSection {
  title: string;
  items: DocPage[];
}

declare const __PBSSR_BASE_PATH__: string;

export const BASE_PATH: string =
  typeof __PBSSR_BASE_PATH__ === 'string' && __PBSSR_BASE_PATH__
    ? __PBSSR_BASE_PATH__
    : '/pbssr/';

const compiledModules = import.meta.glob('../content/**/*.md', {
  query: '?doc',
  import: 'default',
  eager: true,
}) as Record<string, CompiledDoc>;

const entries = manifestData as DocManifestEntry[];

export const DOC_LIST: DocPage[] = entries.map((entry) => {
  const key = `../content/${entry.file}`;
  const compiled = compiledModules[key];
  if (!compiled || !Array.isArray(compiled.children)) {
    throw new Error(`Missing compiled Markdown for route "${entry.route}": ${key}`);
  }
  if (!entry.route.startsWith('/') || !entry.route.endsWith('/')) {
    throw new Error(`Doc route "${entry.route}" must start and end with "/"`);
  }
  return { ...entry, compiled };
});

const docsByRoute = new Map<string, DocPage>(DOC_LIST.map((doc) => [doc.route, doc]));

export const DOC_SECTIONS: DocSection[] = (() => {
  const order: string[] = [];
  const grouped = new Map<string, DocPage[]>();
  for (const doc of DOC_LIST) {
    if (!grouped.has(doc.section)) {
      order.push(doc.section);
      grouped.set(doc.section, []);
    }
    grouped.get(doc.section)!.push(doc);
  }
  return order.map((title) => ({ title, items: grouped.get(title)! }));
})();

/** Prefix a site-relative route with the configured mount base path. */
export function withBase(route: string, basePath: string = BASE_PATH): string {
  const base = basePath.endsWith('/') ? basePath : `${basePath}/`;
  if (route === '/') return base;
  return `${base}${route.replace(/^\/+/, '')}`;
}

/** Strip the mount base path and normalize to a canonical slash-terminated route. */
export function normalizeRoute(pathname: string, basePath: string = BASE_PATH): string {
  const mount = basePath === '/' ? '' : basePath.replace(/\/+$/, '');
  let rel = pathname;
  if (mount) {
    if (rel === mount) {
      rel = '/';
    } else if (rel.startsWith(`${mount}/`)) {
      rel = rel.slice(mount.length);
    } else {
      return '';
    }
  }
  if (!rel || rel === '/') return '/';
  const collapsed = rel.replace(/\/{2,}/g, '/');
  return collapsed.endsWith('/') ? collapsed : `${collapsed}/`;
}

export function resolveDoc(pathname: string, basePath: string = BASE_PATH): {
  doc: DocPage | null;
  route: string;
} {
  const route = normalizeRoute(pathname, basePath);
  if (!route) return { doc: null, route: pathname };
  return { doc: docsByRoute.get(route) ?? null, route };
}

export function getNeighbors(route: string): { prev: DocPage | null; next: DocPage | null } {
  const idx = DOC_LIST.findIndex((doc) => doc.route === route);
  if (idx === -1) return { prev: null, next: null };
  return {
    prev: idx > 0 ? DOC_LIST[idx - 1] : null,
    next: idx + 1 < DOC_LIST.length ? DOC_LIST[idx + 1] : null,
  };
}
