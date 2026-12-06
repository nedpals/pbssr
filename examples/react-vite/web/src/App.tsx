import { useState } from 'react';

export interface Post {
  id: number;
  title: string;
  summary: string;
}

export function App({ posts }: { posts: Post[] }) {
  const [filter, setFilter] = useState('');
  const [count, setCount] = useState(0);

  const query = filter.trim().toLowerCase();
  const visible = query
    ? posts.filter(
        (post) =>
          post.title.toLowerCase().includes(query) ||
          post.summary.toLowerCase().includes(query),
      )
    : posts;

  return (
    <main style={{ fontFamily: 'system-ui, sans-serif', maxWidth: 640, margin: '2rem auto', padding: '0 1rem' }}>
      <title>pbssr + React + Vite</title>
      <h1>pbssr + React 19 + Vite</h1>
      <p>
        Rendered on the server in Goja and hydrated in the browser with stateful client controls.
      </p>

      <div style={{ display: 'flex', gap: '0.75rem', marginBottom: '1rem', alignItems: 'center' }}>
        <input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter posts..."
          aria-label="Filter posts"
        />
        <button type="button" onClick={() => setCount((c) => c + 1)}>
          Hydrated clicks: {count}
        </button>
      </div>

      <ul>
        {visible.map((post) => (
          <li key={post.id} style={{ marginBottom: '0.75rem' }}>
            <strong>{post.title}</strong>
            <div>{post.summary}</div>
          </li>
        ))}
      </ul>
    </main>
  );
}
