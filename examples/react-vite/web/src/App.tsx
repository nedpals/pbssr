import { useState } from 'react';

export interface Post {
  id: number;
  title: string;
  summary: string;
}

export function App({ posts }: { posts: Post[] }) {
  const [filter, setFilter] = useState('');
  const [count, setCount] = useState(0);

  const trimmed = filter.trim();
  const query = trimmed.toLowerCase();
  const visible = query
    ? posts.filter(
        (post) =>
          post.title.toLowerCase().includes(query) ||
          post.summary.toLowerCase().includes(query),
      )
    : posts;

  return (
    <div className="page">
      <title>pbssr + React + Vite</title>
      <main className="shell">
        <header className="masthead">
          <p className="eyebrow">Single-binary starter</p>
          <h1>pbssr + React 19 + Vite</h1>
          <p className="lede">
            Rendered on the server in Goja and hydrated in the browser with stateful client controls.
          </p>
        </header>

        <section className="controls" aria-label="Post controls">
          <div className="field">
            <label htmlFor="post-filter">Filter posts</label>
            <input
              id="post-filter"
              type="search"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
              placeholder="Title or summary"
              aria-label="Filter posts"
              autoComplete="off"
            />
          </div>
          <button type="button" className="button" onClick={() => setCount((value) => value + 1)}>
            Hydrated clicks: {count}
          </button>
        </section>

        {visible.length === 0 ? (
          <p className="empty-state" role="status">
            {query ? (
              <>
                No posts match <strong>{trimmed}</strong>. Clear the filter to see all {posts.length}{' '}
                posts.
              </>
            ) : (
              'No posts to show.'
            )}
          </p>
        ) : (
          <ul className="post-list">
            {visible.map((post) => (
              <li key={post.id}>
                <strong>{post.title}</strong>
                <div className="post-summary">{post.summary}</div>
              </li>
            ))}
          </ul>
        )}
      </main>
    </div>
  );
}
