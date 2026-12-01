import { h } from 'preact';
import renderToString from 'preact-render-to-string';

interface Item {
  id: string;
  name: string;
}

function ItemsPage({ items, created }: { items: Item[]; created: string | null }) {
  return (
    <html lang="en">
      <head>
        <meta charSet="utf-8" />
        <title>Preact SSR Items</title>
      </head>
      <body>
        <main>
          <h1>Items</h1>
          {created ? <p data-created={created}>Created: {created}</p> : null}
          <form method="POST" action="/submit">
            <input type="text" name="name" required />
            <button type="submit">Add Item</button>
          </form>
          <ul>
            {items.map((item) => (
              <li key={item.id} data-item-id={item.id}>
                {item.name}
              </li>
            ))}
          </ul>
        </main>
      </body>
    </html>
  );
}

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const url = new URL(request.url);

    if (request.method === 'GET' && url.pathname === '/') {
      const apiRes = await fetch('/api/items');
      if (!apiRes.ok) {
        return new Response(`Failed to fetch items: ${apiRes.status}`, { status: 502 });
      }
      const items = (await apiRes.json()) as Item[];
      const created = url.searchParams.get('created');
      const body = '<!doctype html>' + renderToString(<ItemsPage items={items} created={created} />);

      const headers = new Headers();
      headers.set('content-type', 'text/html; charset=utf-8');
      headers.append('set-cookie', 'pbssr_preact=visited; Path=/; HttpOnly');

      return new Response(body, {
        status: 200,
        headers,
      });
    }

    if (request.method === 'POST' && url.pathname === '/submit') {
      let name = '';
      const contentType = request.headers.get('content-type') || '';
      if (contentType.includes('application/x-www-form-urlencoded') || contentType.includes('multipart/form-data')) {
        const formData = await request.formData();
        name = String(formData.get('name') ?? '');
      } else {
        const params = new URLSearchParams(await request.text());
        name = params.get('name') ?? '';
      }

      const apiRes = await fetch('/api/items', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
        },
        body: JSON.stringify({ name }),
      });
      if (!apiRes.ok) {
        return new Response(`Failed to create item: ${apiRes.status}`, { status: 502 });
      }
      const createdItem = (await apiRes.json()) as Item;

      const headers = new Headers();
      headers.set('location', `/?created=${encodeURIComponent(createdItem.name)}`);
      headers.append('set-cookie', `last_created=${encodeURIComponent(createdItem.id)}; Path=/`);

      return new Response(null, {
        status: 303,
        headers,
      });
    }

    if (request.method === 'POST' && url.pathname === '/json') {
      const payload = await request.json();
      return Response.json({
        received: payload,
        ssr: typeof window === 'undefined',
      });
    }

    return new Response('Not Found', { status: 404 });
  },
};
