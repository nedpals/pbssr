import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import { Body, Container, Head, Html, Preview, Tailwind, Text } from 'react-email';
import React from 'react';
import { build, createServer, type Plugin } from 'vite';
import { afterEach, describe, expect, it } from 'vitest';
import { defineEmails, type EmailComponent } from '../email.js';
import { pbssr } from '../vite.js';
import { shouldHandleDevRequest } from '../vite-internal.js';

const tempDirs: string[] = [];

const PBSSR_NODE_MODULES = fileURLToPath(new URL('../../node_modules', import.meta.url));

function makeTempDir(withNodeModules = false): string {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-email-test-')));
  if (withNodeModules) {
    fs.symlinkSync(PBSSR_NODE_MODULES, path.join(dir, 'node_modules'), 'dir');
  }
  tempDirs.push(dir);
  return dir;
}

afterEach(() => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir && fs.existsSync(dir)) {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  }
});

function expectGenerationManifest(
  manifest: Record<string, unknown>,
  distDir: string,
  expected: Record<string, unknown>,
  options: { template?: boolean; map?: boolean; targetDir?: string } = {},
): void {
  expect(manifest).toMatchObject(expected);
  const generation = manifest.generation as Record<string, unknown> | undefined;
  expect(generation).toBeDefined();
  expect(generation!.id).toMatch(/^gen-/);
  expect(generation!.dir).toBe(`${options.targetDir ?? 'server/ssr'}/.pbssr-generations/${generation!.id as string}`);
  expect(fs.existsSync(path.join(distDir, generation!.entry as string))).toBe(true);
  if (options.map === false) {
    expect(generation!.map).toBeUndefined();
  } else {
    expect(generation!.map).toBe(`${generation!.entry as string}.map`);
    expect(fs.existsSync(path.join(distDir, generation!.map as string))).toBe(true);
  }
  if (options.template === false) {
    expect(generation!.template).toBeUndefined();
  } else {
    expect(generation!.template).toBe(`${generation!.dir as string}/index.html`);
    expect(fs.existsSync(path.join(distDir, generation!.template as string))).toBe(true);
  }
}

describe('defineEmails', () => {
  it('renders plain components with PreviewProps and auto-generated plain text', async () => {
    const WelcomeEmail: EmailComponent<{ name?: string }> = ({ name = 'Friend' }) =>
      React.createElement(
        Html,
        null,
        React.createElement(Head, null),
        React.createElement(Body, null, React.createElement(Text, null, `Welcome, ${name}!`)),
      );
    WelcomeEmail.PreviewProps = { name: 'Ada' };

    const emails = defineEmails({ welcome: WelcomeEmail });
    expect(emails.list()).toEqual([{ name: 'welcome', previewProps: { name: 'Ada' } }]);

    const rendered = await emails.render('welcome', { name: 'Grace' });
    expect(rendered.html).toContain('Welcome, Grace!');
    expect(rendered.text).toContain('Welcome, Grace!');
    expect('subject' in rendered).toBe(false);
  });

  it('supports spec objects with string/fn subject and custom text override', async () => {
    const InviteEmail = ({ org }: { org: string }) =>
      React.createElement(
        Html,
        null,
        React.createElement(Body, null, React.createElement(Text, null, `Join ${org}`)),
      );

    const emails = defineEmails({
      staticSubject: {
        component: InviteEmail,
        subject: 'Static Invite',
        previewProps: { org: 'Acme' },
      },
      dynamicSubject: {
        render: InviteEmail,
        subject: ({ org }) => `You are invited to ${org}`,
        text: ({ org }) => `Plain invite for ${org}`,
      },
      emptySubject: {
        component: InviteEmail,
        subject: () => '',
      },
    });

    const res1 = await emails.render('staticSubject', { org: 'Acme' });
    expect(res1.subject).toBe('Static Invite');
    expect(res1.html).toContain('Join Acme');
    expect(res1.text).toContain('Join Acme');

    const res2 = await emails.render('dynamicSubject', { org: 'Globex' });
    expect(res2.subject).toBe('You are invited to Globex');
    expect(res2.text).toBe('Plain invite for Globex');

    const res3 = await emails.render('emptySubject', { org: 'Initech' });
    expect('subject' in res3).toBe(false);
  });

  it('throws the exact unknown template error format', async () => {
    const emails = defineEmails({
      welcome: () => React.createElement(Html, null, React.createElement(Text, null, 'Hi')),
      reset: () => React.createElement(Html, null, React.createElement(Text, null, 'Reset')),
    });

    await expect(emails.render('missing' as 'welcome')).rejects.toThrow(
      'pbssr/email: unknown template "missing" (available: welcome, reset)',
    );
  });

  it('serves GET /, GET /<name> formats, POST /<name>, and proper error codes via fetch()', async () => {
    const HelloEmail: EmailComponent<{ name: string }> = ({ name }) =>
      React.createElement(
        Html,
        null,
        React.createElement(Body, null, React.createElement(Text, null, `Hello ${name}`)),
      );
    HelloEmail.PreviewProps = { name: 'PreviewUser' };
    HelloEmail.subject = ({ name }) => `Hi ${name}`;

    const emails = defineEmails({
      'auth/hello': HelloEmail,
    });

    // GET /
    const listRes = await emails.fetch(new Request('https://email.local/'));
    expect(listRes.status).toBe(200);
    expect(listRes.headers.get('content-type')).toContain('application/json');
    expect(await listRes.json()).toEqual([{ name: 'auth/hello', previewProps: { name: 'PreviewUser' } }]);

    // GET /<name> default HTML
    const htmlRes = await emails.fetch(new Request('https://email.local/auth%2Fhello'));
    expect(htmlRes.status).toBe(200);
    expect(htmlRes.headers.get('content-type')).toContain('text/html');
    expect(htmlRes.headers.get('x-email-subject')).toBe('Hi PreviewUser');
    expect(await htmlRes.text()).toContain('Hello PreviewUser');

    // GET /<name>?format=text & ?props=...
    const textRes = await emails.fetch(
      new Request('https://email.local/auth%2Fhello?format=text&props=%7B%22name%22%3A%22Ned%22%7D'),
    );
    expect(textRes.status).toBe(200);
    expect(textRes.headers.get('content-type')).toContain('text/plain');
    expect(textRes.headers.get('x-email-subject')).toBe('Hi Ned');
    expect(await textRes.text()).toContain('Hello Ned');

    // GET /<name>?format=json
    const jsonRes = await emails.fetch(new Request('https://email.local/auth%2Fhello?format=json'));
    expect(jsonRes.status).toBe(200);
    expect(jsonRes.headers.get('content-type')).toContain('application/json');
    const jsonBody = (await jsonRes.json()) as { html: string; text: string; subject: string };
    expect(jsonBody.subject).toBe('Hi PreviewUser');
    expect(jsonBody.html).toContain('Hello PreviewUser');

    // POST /<name>
    const postRes = await emails.fetch(
      new Request('https://email.local/auth%2Fhello', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ name: 'Posted' }),
      }),
    );
    expect(postRes.status).toBe(200);
    const postBody = (await postRes.json()) as { html: string; text: string; subject: string };
    expect(postBody.subject).toBe('Hi Posted');
    expect(postBody.html).toContain('Hello Posted');

    // 400 on invalid JSON
    const badJsonRes = await emails.fetch(
      new Request('https://email.local/auth%2Fhello', {
        method: 'POST',
        body: '{not-json',
      }),
    );
    expect(badJsonRes.status).toBe(400);

    // 404 on unknown template
    const missingGet = await emails.fetch(new Request('https://email.local/unknown'));
    expect(missingGet.status).toBe(404);
    const missingPost = await emails.fetch(
      new Request('https://email.local/unknown', { method: 'POST', body: '{}' }),
    );
    expect(missingPost.status).toBe(404);

    // 405 on unsupported method
    const putRes = await emails.fetch(new Request('https://email.local/auth%2Fhello', { method: 'PUT' }));
    expect(putRes.status).toBe(405);
  });
});

describe('unified email target Vite integration', () => {
  it('skips /__emails in shouldHandleDevRequest so pbssr does not hijack email previews', () => {
    expect(shouldHandleDevRequest('GET', '/__emails', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/__emails/welcome', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/__emails-other', 'text/html')).toBe(true);
  });

  it('co-hosts with pbssr(), isolates web plugins, stubs prettier, and bundles real react-email + Tailwind', async () => {
    const root = makeTempDir(true);
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    const emailEntryModule = fileURLToPath(new URL('../email.ts', import.meta.url));

    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="app"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      'export default () => new Response("ssr-ok");\n',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-email.tsx'),
      `import { Body, Container, Head, Html, Preview, Tailwind, Text } from 'react-email';
import { format } from 'prettier';
import { defineEmails } from ${JSON.stringify(emailEntryModule)};

function Welcome({ name }: { name: string }) {
  return (
    <Html>
      <Head />
      <Preview>Welcome {name}</Preview>
      <Tailwind>
        <Body className="bg-white font-sans">
          <Container className="p-4">
            <Text className="text-lg font-bold">Hello, {name}!</Text>
          </Container>
        </Body>
      </Tailwind>
    </Html>
  );
}

export default defineEmails({
  welcome: {
    component: Welcome,
    subject: ({ name }) => \`Welcome \${name}\`,
    previewProps: { name: 'SyntheticEmailPreviewSample' },
  },
});

export { format };
`,
    );

    const webOnlyPlugin: Plugin = {
      name: 'mock-web-only-plugin',
      resolveId(id) {
        if (id === 'virtual:web-only') return '\0virtual:web-only';
        return null;
      },
      buildStart() {
        // If inherited into the email sub-build, fail when entry-email is being built.
        if (this.getModuleInfo(path.join(root, 'src/entry-email.tsx'))) {
          throw new Error('web-only plugin should not be inherited into email build');
        }
      },
      transform(_code, id) {
        if (id.includes('entry-email.tsx')) {
          throw new Error('mock-web-only-plugin must not run on email bundle');
        }
        return null;
      },
    };

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        webOnlyPlugin,
        pbssr({
          enableInTest: true,
          ssr: {
            // Explicitly isolate SSR options while sharing the unified plugin.
          },
          email: true,
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    expect(fs.existsSync(path.join(distDir, 'client/index.html'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/ssr/entry-server.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/ssr/entry-server.cjs.map'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/email/entry-email.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/email/entry-email.cjs.map'))).toBe(true);

    const clientDir = path.join(distDir, 'client');
    for (const entry of fs.readdirSync(clientDir, { recursive: true, withFileTypes: true })) {
      expect(entry.name).not.toMatch(/__emails|entry-email|\.map$/);
      if (entry.isFile()) {
        const contents = fs.readFileSync(path.join(entry.parentPath, entry.name), 'utf8');
        expect(contents).not.toMatch(/__emails|Email Previews|__PB_EMAIL__|SyntheticEmailPreviewSample/);
      }
    }

    const manifest = JSON.parse(fs.readFileSync(path.join(distDir, 'server/ssr/pbssr-manifest.json'), 'utf8'));
    expectGenerationManifest(manifest, distDir, {
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/ssr/entry-server.cjs',
      global: '__PB_SSR__',
      template: 'client/index.html',
    }, { targetDir: 'server/ssr' });
    const emailManifest = JSON.parse(fs.readFileSync(path.join(distDir, 'server/email/pbssr-manifest.json'), 'utf8'));
    expectGenerationManifest(emailManifest, distDir, {
      version: 2,
      kind: 'email',
      entry: 'server/email/entry-email.cjs',
      global: '__PB_EMAIL__',
    }, { template: false, targetDir: 'server/email' });

    const emailBundleCode = fs.readFileSync(path.join(distDir, 'server/email/entry-email.cjs'), 'utf8');
    expect(emailBundleCode).not.toMatch(/__emails|Email Previews/);
    expect(emailBundleCode).toContain('SyntheticEmailPreviewSample');
    const sandbox: Record<string, unknown> = {
      Buffer,
      MessageChannel,
      ReadableStream,
      WritableStream,
      TransformStream,
      structuredClone,
      Response,
      Headers,
      Request,
      URL,
      TextEncoder,
      TextDecoder,
      console,
      setTimeout,
      clearTimeout,
    };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(emailBundleCode, sandbox);

    const emailGlobal = sandbox.__PB_EMAIL__ as {
      default: ReturnType<typeof defineEmails>;
      format: (s: string) => Promise<string>;
    };
    expect(emailGlobal).toBeDefined();
    expect(await emailGlobal.format('<b>ok</b>')).toBe('<b>ok</b>');

    const rendered = await emailGlobal.default.render('welcome', { name: 'Taylor' });
    expect(rendered.subject).toBe('Welcome Taylor');
    expect(rendered.html).toContain('Taylor');
    expect(rendered.html).toContain('background-color:rgb(255,255,255)');
    expect(rendered.text).toContain('Hello, Taylor!');
  }, 120_000);

  it('builds standalone email bundle with no index.html and no pbssr()', async () => {
    const root = makeTempDir(true);
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    const emailEntryModule = fileURLToPath(new URL('../email.ts', import.meta.url));

    fs.writeFileSync(
      path.join(root, 'src/entry-email.tsx'),
      `import React from 'react';
import { Html, Body, Text } from 'react-email';
import { defineEmails } from ${JSON.stringify(emailEntryModule)};

export default defineEmails({
  ping: {
    component: ({ msg }: { msg: string }) => (
      <Html>
        <Body>
          <Text>{msg}</Text>
        </Body>
      </Html>
    ),
    subject: 'Ping',
  },
});
`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, email: { requires: ['web.url', 'web.encoding'] } })],
    });

    const distDir = path.join(root, 'dist');
    expect(fs.existsSync(path.join(distDir, 'server/email/entry-email.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/email/entry-email.cjs.map'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'client'))).toBe(false);
    expect(fs.existsSync(path.join(distDir, 'index.html'))).toBe(false);
    expect(fs.existsSync(path.join(distDir, 'server/ssr'))).toBe(false);
    const emailManifest = JSON.parse(fs.readFileSync(path.join(distDir, 'server/email/pbssr-manifest.json'), 'utf8'));
    expectGenerationManifest(emailManifest, distDir, {
      version: 2,
      kind: 'email',
      entry: 'server/email/entry-email.cjs',
      global: '__PB_EMAIL__',
      requires: ['web.url', 'web.encoding'],
    }, { template: false, targetDir: 'server/email' });

    const bundleCode = fs.readFileSync(path.join(distDir, 'server/email/entry-email.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = {
      Buffer,
      MessageChannel,
      ReadableStream,
      WritableStream,
      TransformStream,
      structuredClone,
      Response,
      Headers,
      Request,
      URL,
      TextEncoder,
      TextDecoder,
      console,
      setTimeout,
      clearTimeout,
    };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);

    const emailGlobal = sandbox.__PB_EMAIL__ as
      | ReturnType<typeof defineEmails>
      | { default: ReturnType<typeof defineEmails> };
    const bundle = 'default' in emailGlobal ? emailGlobal.default : emailGlobal;
    const rendered = await bundle.render('ping', { msg: 'standalone-ok' });
    expect(rendered.subject).toBe('Ping');
    expect(rendered.html).toContain('standalone-ok');

    // Verify the generated bundle and Go sentinel together in Goja.
    execFileSync('go', ['test', './email', '-run', '^TestViteEmailBundle$', '-count=1'], {
      cwd: fileURLToPath(new URL('../../', import.meta.url)),
      env: { ...process.env, PBSSR_TEST_EMAIL_DIR: distDir },
      timeout: 120_000,
      stdio: 'inherit',
    });

    // Verify sourcemap: false opt-out in standalone email build.
    const noMapRoot = makeTempDir(true);
    fs.mkdirSync(path.join(noMapRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(noMapRoot, 'src/entry-email.tsx'),
      `import { defineEmails } from ${JSON.stringify(emailEntryModule)};\nexport default defineEmails({});\n`,
    );
    await build({
      configFile: false,
      root: noMapRoot,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, email: { sourcemap: false } })],
    });
    expect(fs.existsSync(path.join(noMapRoot, 'dist/server/email/entry-email.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(noMapRoot, 'dist/server/email/entry-email.cjs.map'))).toBe(false);
  }, 120_000);

  it('rejects importing pbssr/email in browser code', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      `import { defineEmails } from '@nedpals/pbssr/email'; console.log(defineEmails);\n`,
    );
    fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export default () => new Response("ok");\n');
    fs.writeFileSync(path.join(root, 'src/entry-email.ts'), 'export default {};\n');

    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true, ssr: true, email: true })],
      }),
    ).rejects.toThrow(/cannot import server-only module "@nedpals\/pbssr\/email".*entry-client\.ts/);
  }, 120_000);

  it('serves /__emails dev preview gallery and template formats without pbssr() hijacking', async () => {
    const root = makeTempDir(true);
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    const emailEntryModule = fileURLToPath(new URL('../email.ts', import.meta.url));

    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="app"><!--ssr-outlet--></div></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      'export default () => new Response("web-ssr", { headers: { "content-type": "text/html" } });\n',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-email.tsx'),
      `import React from 'react';
import { Html, Body, Text } from 'react-email';
import { defineEmails } from ${JSON.stringify(emailEntryModule)};

export default defineEmails({
  welcome: {
    component: ({ name }: { name: string }) => (
      <Html><Body><Text>Hi {name}</Text></Body></Html>
    ),
    subject: ({ name }) => \`Subject: \${name}\`,
    previewProps: { name: 'DevUser' },
  },
});
`,
    );

    const server = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr({ ssr: true, email: true })],
    });
    await server.listen();
    try {
      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');

      const galleryRes = await fetch(`${base}/__emails`, { headers: { accept: 'text/html' } });
      expect(galleryRes.status).toBe(200);
      const galleryHtml = await galleryRes.text();
      expect(galleryHtml).toContain('Email Previews');
      expect(galleryHtml).toContain('/__emails/welcome');

      const previewRes = await fetch(`${base}/__emails/welcome`, { headers: { accept: 'text/html' } });
      expect(previewRes.status).toBe(200);
      const previewHtml = await previewRes.text();
      expect(previewHtml).toContain('<iframe');
      expect(previewHtml).toContain('Subject: DevUser');
      expect(previewHtml).toContain('Hi DevUser');

      const rawTextRes = await fetch(`${base}/__emails/welcome?format=text`);
      expect(rawTextRes.status).toBe(200);
      expect(rawTextRes.headers.get('content-type')).toContain('text/plain');
      expect(await rawTextRes.text()).toContain('Hi DevUser');

      const rawJsonRes = await fetch(`${base}/__emails/welcome?format=json&props=${encodeURIComponent('{"name":"Override"}')}`);
      expect(rawJsonRes.status).toBe(200);
      const json = (await rawJsonRes.json()) as { html: string; text: string; subject: string };
      expect(json.subject).toBe('Subject: Override');
      expect(json.html).toContain('Override');
      expect(json.text).toContain('Hi Override');
    } finally {
      await server.close();
    }
  }, 120_000);
});
