import type { ReactElement } from 'react';
import { render as reactEmailRender, toPlainText as reactEmailToPlainText } from 'react-email';

export interface RenderedEmail {
  html: string;
  text: string;
  subject?: string;
}

export type EmailComponent<Props = any> = ((props: Props) => ReactElement) & {
  PreviewProps?: Props;
  subject?: string | ((props: Props) => string);
};

export interface EmailTemplateSpec<Props = any> {
  component?: (props: Props) => ReactElement;
  render?: (props: Props) => ReactElement;
  subject?: string | ((props: Props) => string);
  text?: (props: Props, html: string) => string;
  previewProps?: Props;
}

export type EmailTemplate<Props = any> = EmailComponent<Props> | EmailTemplateSpec<Props>;

export interface DefineEmailsOptions {
  /** Override the underlying React-to-HTML renderer (defaults to react-email's render(el, { pretty: false })). */
  renderElement?: (element: ReactElement) => string | Promise<string>;
  /** Override plain-text extraction (defaults to react-email's toPlainText(html)). */
  toPlainText?: (html: string) => string;
}

export interface EmailTemplateInfo {
  name: string;
  previewProps?: unknown;
}

export interface EmailBundle<T extends Record<string, EmailTemplate>> {
  render<K extends keyof T & string>(
    name: K,
    props?: T[K] extends EmailTemplate<infer P> ? P : Record<string, unknown>,
  ): Promise<RenderedEmail>;
  list(): EmailTemplateInfo[];
  /** Fetch adapter over the same registry (GET / list, GET /<name> preview using previewProps, POST /<name> JSON render). */
  fetch(request: Request): Promise<Response>;
}

interface NormalizedTemplate {
  component: (props: any) => ReactElement;
  subject?: string | ((props: any) => string);
  text?: (props: any, html: string) => string;
  previewProps?: unknown;
}

function normalizeTemplate(name: string, entry: EmailTemplate): NormalizedTemplate {
  if (typeof entry === 'function') {
    return {
      component: entry,
      subject: entry.subject,
      previewProps: entry.PreviewProps,
    };
  }
  if (entry && typeof entry === 'object') {
    const fn = entry.component ?? entry.render;
    if (typeof fn !== 'function') {
      throw new TypeError(`pbssr/email: template "${name}" must provide a component or render function`);
    }
    const componentWithMeta = fn as EmailComponent;
    return {
      component: fn,
      subject: entry.subject ?? componentWithMeta.subject,
      text: entry.text,
      previewProps: entry.previewProps !== undefined ? entry.previewProps : componentWithMeta.PreviewProps,
    };
  }
  throw new TypeError(`pbssr/email: template "${name}" must be a component function or template spec`);
}

function resolveProps(base: unknown, override: unknown): Record<string, unknown> {
  const baseObj = base && typeof base === 'object' && !Array.isArray(base)
    ? (base as Record<string, unknown>)
    : {};
  const overrideObj = override && typeof override === 'object' && !Array.isArray(override)
    ? (override as Record<string, unknown>)
    : {};
  return { ...baseObj, ...overrideObj };
}

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'content-type': 'application/json; charset=utf-8' },
  });
}

export function defineEmails<T extends Record<string, EmailTemplate>>(
  templates: T,
  options: DefineEmailsOptions = {},
): EmailBundle<T> {
  const renderElement =
    options.renderElement ?? ((element: ReactElement) => reactEmailRender(element, { pretty: false }));
  const toPlainText = options.toPlainText ?? reactEmailToPlainText;

  const registry = new Map<string, NormalizedTemplate>();
  for (const [name, template] of Object.entries(templates)) {
    registry.set(name, normalizeTemplate(name, template));
  }

  const available = Array.from(registry.keys());

  const getTemplate = (name: string): NormalizedTemplate => {
    const entry = registry.get(name);
    if (!entry) {
      throw Object.assign(
        new Error(`pbssr/email: unknown template "${name}" (available: ${available.join(', ')})`),
        { code: 'PBSSR_EMAIL_TEMPLATE_NOT_FOUND' },
      );
    }
    return entry;
  };

  const render = async <K extends keyof T & string>(
    name: K,
    props?: T[K] extends EmailTemplate<infer P> ? P : Record<string, unknown>,
  ): Promise<RenderedEmail> => {
    const entry = getTemplate(name);
    const resolvedProps = props ?? {};
    const element = entry.component(resolvedProps);
    const html = await renderElement(element);
    const text = entry.text ? entry.text(resolvedProps, html) : toPlainText(html);

    let subject: string | undefined;
    if (typeof entry.subject === 'function') {
      subject = entry.subject(resolvedProps);
    } else if (typeof entry.subject === 'string') {
      subject = entry.subject;
    }

    if (typeof subject === 'string' && subject.length > 0) {
      return { html, text, subject };
    }
    return { html, text };
  };

  const list = (): EmailTemplateInfo[] =>
    Array.from(registry.entries()).map(([name, entry]) =>
      entry.previewProps !== undefined ? { name, previewProps: entry.previewProps } : { name },
    );

  const fetch = async (request: Request): Promise<Response> => {
    const method = request.method.toUpperCase();
    const url = new URL(request.url, 'http://localhost');
    const rawPath = url.pathname.replace(/^\/+/, '');

    if (method === 'GET' && rawPath === '') {
      return jsonResponse(list());
    }

    if (method !== 'GET' && method !== 'POST') {
      return new Response('Method Not Allowed', { status: 405 });
    }

    if (rawPath === '') {
      return jsonResponse({ error: 'pbssr/email: template name required' }, 404);
    }

    let name: string;
    try {
      name = decodeURIComponent(rawPath);
    } catch {
      return jsonResponse({ error: 'pbssr/email: invalid template name encoding' }, 400);
    }

    if (!registry.has(name)) {
      return jsonResponse(
        { error: `pbssr/email: unknown template "${name}" (available: ${available.join(', ')})` },
        404,
      );
    }

    const entry = registry.get(name)!;

    if (method === 'GET') {
      let queryProps: unknown;
      const propsParam = url.searchParams.get('props');
      if (propsParam !== null) {
        try {
          queryProps = JSON.parse(propsParam);
        } catch {
          return jsonResponse({ error: 'pbssr/email: invalid JSON in props query parameter' }, 400);
        }
      }

      const mergedProps = resolveProps(entry.previewProps, queryProps);
      const rendered = await render(name as keyof T & string, mergedProps as any);
      const format = url.searchParams.get('format');

      if (format === 'json') {
        return jsonResponse(rendered);
      }
      if (format === 'text') {
        const headers: Record<string, string> = { 'content-type': 'text/plain; charset=utf-8' };
        if (rendered.subject) headers['x-email-subject'] = rendered.subject;
        return new Response(rendered.text, { status: 200, headers });
      }

      const headers: Record<string, string> = { 'content-type': 'text/html; charset=utf-8' };
      if (rendered.subject) headers['x-email-subject'] = rendered.subject;
      return new Response(rendered.html, { status: 200, headers });
    }

    // POST /<name>
    const rawBody = await request.text();
    let bodyProps: unknown = {};
    if (rawBody.trim() !== '') {
      try {
        bodyProps = JSON.parse(rawBody);
      } catch {
        return jsonResponse({ error: 'pbssr/email: invalid JSON request body' }, 400);
      }
    }

    const rendered = await render(name as keyof T & string, bodyProps as any);
    return jsonResponse(rendered);
  };

  return { render, list, fetch };
}
