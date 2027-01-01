import { useEffect, useState, type ReactNode } from 'react';
import { BASE_PATH, DOC_SECTIONS, getNeighbors, withBase, type DocPage } from './lib/docs';
import { highlightCode } from './lib/highlight-go';
import type { BlockNode, InlineNode } from './lib/markdown';

export interface AppRouteState {
  route: string;
  status: number;
}

function resolveDocHref(href: string): string {
  if (href.startsWith('#') || /^(https?:|mailto:)/i.test(href)) {
    return href;
  }
  if (href.startsWith('/')) {
    const hashIdx = href.indexOf('#');
    const pathPart = hashIdx >= 0 ? href.slice(0, hashIdx) : href;
    const hashPart = hashIdx >= 0 ? href.slice(hashIdx) : '';
    return `${withBase(pathPart, BASE_PATH)}${hashPart}`;
  }
  return href;
}

function renderInline(nodes: InlineNode[]): ReactNode[] {
  return nodes.map((node, index) => {
    switch (node.type) {
      case 'text':
        return node.value;
      case 'code':
        return <code key={index}>{node.value}</code>;
      case 'strong':
        return <strong key={index}>{renderInline(node.children)}</strong>;
      case 'em':
        return <em key={index}>{renderInline(node.children)}</em>;
      case 'link': {
        const href = resolveDocHref(node.href);
        const external = /^https?:/i.test(href);
        return (
          <a
            key={index}
            href={href}
            {...(external ? { rel: 'noreferrer', target: '_blank' } : {})}
          >
            {renderInline(node.children)}
          </a>
        );
      }
    }
  });
}

function CodeBlock({ lang, title, value }: { lang: string; title?: string; value: string }) {
  const [copied, setCopied] = useState(false);
  const tokens = highlightCode(value, lang);
  const label = title ?? (lang && lang !== 'text' ? lang : 'code');

  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), 1800);
    return () => window.clearTimeout(timer);
  }, [copied]);

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <figure className="code-block">
      <figcaption className="code-header">
        <span className="code-label">{label}</span>
        <button
          type="button"
          className="copy-button"
          onClick={handleCopy}
          aria-label={`Copy ${label} snippet`}
        >
          {copied ? 'Copied' : 'Copy'}
        </button>
      </figcaption>
      <pre>
        <code className={`language-${lang || 'text'}`}>
          {tokens.map((token, index) =>
            token.kind === 'plain' ? (
              token.text
            ) : (
              <span key={index} className={`tok-${token.kind}`}>
                {token.text}
              </span>
            ),
          )}
        </code>
      </pre>
    </figure>
  );
}

function renderBlocks(blocks: BlockNode[]): ReactNode[] {
  return blocks.map((block, index) => {
    switch (block.type) {
      case 'heading': {
        if (block.level === 1) {
          return (
            <h1 key={index} id={block.id}>
              {renderInline(block.children)}
              <a
                className="heading-anchor"
                href={`#${block.id}`}
                aria-label={`Link to section ${block.text}`}
              >
                #
              </a>
            </h1>
          );
        }
        const Tag = block.level === 2 ? 'h2' : 'h3';
        return (
          <Tag key={index} id={block.id}>
            {renderInline(block.children)}
            <a
              className="heading-anchor"
              href={`#${block.id}`}
              aria-label={`Link to section ${block.text}`}
            >
              #
            </a>
          </Tag>
        );
      }
      case 'paragraph':
        return <p key={index}>{renderInline(block.children)}</p>;
      case 'code':
        return <CodeBlock key={index} lang={block.lang} title={block.title} value={block.value} />;
      case 'list': {
        const ListTag = block.ordered ? 'ol' : 'ul';
        return (
          <ListTag key={index}>
            {block.items.map((item, itemIdx) => (
              <li key={itemIdx}>{renderInline(item)}</li>
            ))}
          </ListTag>
        );
      }
      case 'blockquote': {
        const label = block.kind === 'tip' ? 'Tip' : block.kind === 'note' ? 'Note' : null;
        return (
          <aside
            key={index}
            className={block.kind ? `callout callout-${block.kind}` : 'callout'}
            role="note"
          >
            {label ? <p className="callout-label">{label}</p> : null}
            {renderBlocks(block.children)}
          </aside>
        );
      }
      case 'table':
        return (
          <div key={index} className="table-wrap">
            <table>
              <thead>
                <tr>
                  {block.headers.map((cell, cellIdx) => (
                    <th key={cellIdx}>{renderInline(cell)}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {block.rows.map((row, rowIdx) => (
                  <tr key={rowIdx}>
                    {row.map((cell, cellIdx) => (
                      <td key={cellIdx}>{renderInline(cell)}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
      case 'hr':
        return <hr key={index} />;
    }
  });
}

function BrandMark() {
  return (
    <svg
      width="20"
      height="20"
      viewBox="0 0 20 20"
      fill="none"
      aria-hidden="true"
      className="brand-mark"
    >
      <rect x="3" y="4" width="11" height="13" rx="2" stroke="currentColor" strokeWidth="1.5" />
      <path
        d="M6.5 2.5H15.5C16.3284 2.5 17 3.17157 17 4V13.5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
      />
      <line x1="6" y1="8.5" x2="11" y2="8.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      <line x1="6" y1="12" x2="9.5" y2="12" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

export function App({ doc, route }: { doc: DocPage | null; route: string }) {
  const [navOpen, setNavOpen] = useState(false);
  const [activeId, setActiveId] = useState<string>('');
  const outline = doc ? doc.parsed.headings.filter((h) => h.level === 2 || h.level === 3) : [];
  const { prev, next } = doc ? getNeighbors(doc.route) : { prev: null, next: null };

  const pageTitle = doc ? `${doc.title} — PBSSR Docs` : 'Not found — PBSSR Docs';
  const pageDescription = doc
    ? doc.summary
    : 'The requested documentation page does not exist.';

  useEffect(() => {
    if (!outline.length || typeof IntersectionObserver === 'undefined') return;
    setActiveId(outline[0].id);
    const elements = outline
      .map((item) => document.getElementById(item.id))
      .filter((el): el is HTMLElement => el !== null);
    if (!elements.length) return;

    const observer = new IntersectionObserver(
      (entries) => {
        const visible = entries
          .filter((entry) => entry.isIntersecting)
          .sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
        if (visible[0]?.target.id) {
          setActiveId(visible[0].target.id);
        }
      },
      { rootMargin: '-80px 0px -65% 0px', threshold: 0.1 },
    );
    for (const el of elements) observer.observe(el);
    return () => observer.disconnect();
  }, [route]);

  return (
    <div className="site-shell">
      <title>{pageTitle}</title>
      <meta name="description" content={pageDescription} />

      <header className="topbar">
        <div className="topbar-inner">
          <button
            type="button"
            className="menu-button"
            aria-expanded={navOpen}
            aria-controls="docs-sidebar"
            onClick={() => setNavOpen((open) => !open)}
          >
            <svg width="18" height="18" viewBox="0 0 18 18" fill="none" aria-hidden="true">
              <path
                d={navOpen ? 'M4.5 4.5L13.5 13.5M13.5 4.5L4.5 13.5' : 'M3 5H15M3 9H15M3 13H15'}
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
              />
            </svg>
            <span>Menu</span>
          </button>

          <a className="brand" href={withBase('/', BASE_PATH)}>
            <BrandMark />
            <span className="brand-name">PBSSR Docs</span>
          </a>

          <div className="topbar-meta">
            <span className="mount-badge" title="Configured mount path">
              {BASE_PATH}
            </span>
          </div>
        </div>
      </header>

      <div className="layout">
        <nav
          id="docs-sidebar"
          className={navOpen ? 'sidebar is-open' : 'sidebar'}
          aria-label="Documentation"
        >
          {DOC_SECTIONS.map((section) => (
            <div key={section.title} className="nav-group">
              <h2 className="nav-heading">{section.title}</h2>
              <ul className="nav-list">
                {section.items.map((item) => {
                  const current = doc?.route === item.route;
                  return (
                    <li key={item.route}>
                      <a
                        href={withBase(item.route, BASE_PATH)}
                        className={current ? 'nav-link is-active' : 'nav-link'}
                        aria-current={current ? 'page' : undefined}
                      >
                        {item.title}
                      </a>
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}
        </nav>

        <main className="article-column">
          {doc ? (
            <article className="prose">
              {renderBlocks(doc.parsed.blocks)}
              {(prev || next) && (
                <nav className="pager" aria-label="Pagination">
                  {prev ? (
                    <a className="pager-link pager-prev" href={withBase(prev.route, BASE_PATH)}>
                      <span className="pager-dir">Previous</span>
                      <span className="pager-title">{prev.title}</span>
                    </a>
                  ) : (
                    <span />
                  )}
                  {next ? (
                    <a className="pager-link pager-next" href={withBase(next.route, BASE_PATH)}>
                      <span className="pager-dir">Next</span>
                      <span className="pager-title">{next.title}</span>
                    </a>
                  ) : (
                    <span />
                  )}
                </nav>
              )}
            </article>
          ) : (
            <article className="prose not-found">
              <h1 id="not-found">Page not found</h1>
              <p>
                No documentation page is registered for <code>{route}</code>.
              </p>
              <p>
                <a href={withBase('/', BASE_PATH)}>Return to Overview</a>
              </p>
            </article>
          )}
        </main>

        <aside className="outline-column" aria-label="On this page">
          {outline.length > 0 ? (
            <div className="outline-sticky">
              <h2 className="outline-heading">On this page</h2>
              <ul className="outline-list">
                {outline.map((heading) => (
                  <li
                    key={heading.id}
                    className={heading.level === 3 ? 'outline-item outline-nested' : 'outline-item'}
                  >
                    <a
                      href={`#${heading.id}`}
                      className={activeId === heading.id ? 'outline-link is-active' : 'outline-link'}
                    >
                      {heading.text}
                    </a>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </aside>
      </div>

      <footer className="site-footer">
        <div className="footer-inner">
          <span>PBSSR static docs example</span>
          <a href={withBase('/', BASE_PATH)}>Mounted at {BASE_PATH}</a>
        </div>
      </footer>
    </div>
  );
}
