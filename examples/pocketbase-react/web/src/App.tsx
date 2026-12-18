import type { PageData } from './routes';

function Head({
  title,
  description,
  type,
}: {
  title: string;
  description: string;
  type: 'website' | 'article';
}) {
  return (
    <>
      <title>{title}</title>
      <meta name="description" content={description} />
      <meta property="og:title" content={title} />
      <meta property="og:description" content={description} />
      <meta property="og:type" content={type} />
    </>
  );
}

function SiteHeader() {
  return (
    <header className="site-header">
      <a className="brand" href="/">
        Field notes
      </a>
      <span className="site-note">PocketBase + React 19</span>
    </header>
  );
}

export function App({ data }: { data: PageData | null }) {
  if (!data) {
    return (
      <div className="page">
        <Head
          title="Field notes | PBSSR + PocketBase"
          description="Notes on shipping a single-binary PocketBase and React 19 application."
          type="website"
        />
        <SiteHeader />
        <main className="shell">
          <p className="empty-state">Loading field notes...</p>
        </main>
      </div>
    );
  }

  if (data.page === 'list') {
    return (
      <>
        <Head title={data.title} description={data.description} type="website" />
        <div className="page">
          <SiteHeader />
          <main className="shell">
            <header className="masthead">
              <p className="eyebrow">PocketBase + React 19</p>
              <h1>Field notes</h1>
              <p className="lede">
                Server-rendered in Goja from PocketBase records, with per-page titles and Open Graph
                tags.
              </p>
            </header>

            {data.posts.length === 0 ? (
              <p className="empty-state">No published posts yet.</p>
            ) : (
              <ul className="post-list">
                {data.posts.map((post) => (
                  <li key={post.id}>
                    <article className="post-card">
                      <p className="post-meta">{post.slug}</p>
                      <h2>
                        <a href={`/posts/${post.slug}`}>{post.title}</a>
                      </h2>
                      <p className="post-summary">{post.summary}</p>
                    </article>
                  </li>
                ))}
              </ul>
            )}
          </main>
        </div>
      </>
    );
  }

  if (data.page === 'post') {
    return (
      <>
        <Head title={data.title} description={data.description} type="article" />
        <div className="page">
          <SiteHeader />
          <main className="shell">
            <article className="post-article">
              <p className="eyebrow">Field notes</p>
              <h1>{data.post.title}</h1>
              <p className="lede">{data.post.summary}</p>
              <div className="post-body">
                {data.post.body.split(/\n\n+/).map((paragraph, index) => (
                  <p key={index}>{paragraph}</p>
                ))}
              </div>
              <p className="back-link">
                <a href="/">All posts</a>
              </p>
            </article>
          </main>
        </div>
      </>
    );
  }

  return (
    <>
      <Head title={data.title} description={data.description} type="website" />
      <div className="page">
        <SiteHeader />
        <main className="shell">
          <section className="not-found">
            <p className="eyebrow">404</p>
            <h1>Post not found</h1>
            <p className="lede">{data.description}</p>
            <p className="back-link">
              <a href="/">All posts</a>
            </p>
          </section>
        </main>
      </div>
    </>
  );
}
