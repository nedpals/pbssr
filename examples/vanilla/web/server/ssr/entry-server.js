// No bundler is needed for this dependency-free entry. Framework entries can
// export the same fetch method and use @nedpals/pbssr/vite to create this global.
globalThis.__PB_SSR__ = {
  async fetch(request, context) {
    const url = new URL(request.url);
    if (request.method === 'POST' && url.pathname === '/messages') {
      const form = await request.formData();
      const response = await fetch('/api/messages', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ message: form.get('message') }),
      });
      if (!response.ok) return new Response(await response.text(), { status: response.status });
      return Response.redirect(new URL('/', request.url).href, 303);
    }
    if (url.pathname !== '/' || !['GET', 'HEAD'].includes(request.method)) {
      return new Response('Not found', { status: 404 });
    }
    const messages = await (await fetch('/api/messages')).json();
    const escape = (value) => String(value).replace(/[&<>"']/g, (char) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[char]));
    const content = `<h1>PBSSR, without a framework</h1>
      <p>This page and form work with browser JavaScript disabled.</p>
      <ul>${messages.map((message) => `<li>${escape(message)}</li>`).join('')}</ul>
      <form method="post" action="/messages">
        <label for="message">Your message</label>
        <input id="message" name="message" required maxlength="500">
        <button>Add message</button>
      </form>`;
    // Callback replacement preserves literal $&/$' sequences in user content.
    return new Response(context.template.replace('<!--app-->', () => content), {
      headers: { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' },
    });
  },
};
