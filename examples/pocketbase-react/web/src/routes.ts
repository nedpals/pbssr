export interface PostRecord {
  id: string;
  slug: string;
  title: string;
  summary: string;
  body: string;
  published: boolean;
}

export interface PostSummary {
  id: string;
  slug: string;
  title: string;
  summary: string;
}

export type PageData =
  | { page: 'list'; path: string; title: string; description: string; posts: PostSummary[] }
  | { page: 'post'; path: string; title: string; description: string; post: PostRecord }
  | { page: 'notFound'; path: string; title: string; description: string };

const siteTitle = 'Field notes';
const listTitle = 'Field notes | PBSSR + PocketBase';
const listDescription = 'Notes on shipping a single-binary PocketBase and React 19 application.';
const slugPattern = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;

interface CollectionResponse {
  items?: unknown;
}

function toPostRecord(raw: unknown): PostRecord | undefined {
  if (typeof raw !== 'object' || raw === null) return undefined;
  const item = raw as Record<string, unknown>;
  if (
    typeof item.id !== 'string' ||
    typeof item.slug !== 'string' ||
    typeof item.title !== 'string' ||
    typeof item.summary !== 'string' ||
    typeof item.body !== 'string'
  ) {
    return undefined;
  }
  return {
    id: item.id,
    slug: item.slug,
    title: item.title,
    summary: item.summary,
    body: item.body,
    published: item.published === true,
  };
}

function notFound(path: string): PageData {
  return {
    page: 'notFound',
    path,
    title: `Post not found | ${siteTitle}`,
    description: 'That post does not exist or is not published.',
  };
}

async function fetchRecords(query: string): Promise<PostRecord[]> {
  const response = await fetch(`/api/collections/posts/records${query}`);
  if (!response.ok) {
    throw new Error(`GET /api/collections/posts/records returned ${response.status}`);
  }
  const data = (await response.json()) as CollectionResponse;
  if (!Array.isArray(data.items)) return [];
  const records: PostRecord[] = [];
  for (const raw of data.items) {
    const record = toPostRecord(raw);
    if (record) records.push(record);
  }
  return records;
}

export async function loadPage(pathname: string): Promise<PageData> {
  if (pathname === '/' || pathname === '') {
    const filter = encodeURIComponent('published = true');
    const records = await fetchRecords(`?filter=${filter}&sort=title`);
    const posts = records
      .filter((post) => post.published)
      .map(({ id, slug, title, summary }) => ({ id, slug, title, summary }));
    return {
      page: 'list',
      path: pathname || '/',
      title: listTitle,
      description: listDescription,
      posts,
    };
  }

  const match = /^\/posts\/([^/]+)$/.exec(pathname);
  if (!match) return notFound(pathname);
  let slug: string;
  try {
    slug = decodeURIComponent(match[1]);
  } catch {
    return notFound(pathname);
  }
  if (!slugPattern.test(slug)) return notFound(pathname);

  const filter = encodeURIComponent(`slug="${slug}" && published = true`);
  const records = await fetchRecords(`?filter=${filter}&perPage=1`);
  const post = records[0];
  if (!post) return notFound(pathname);
  return {
    page: 'post',
    path: pathname,
    title: `${post.title} | ${siteTitle}`,
    description: post.summary,
    post,
  };
}

export function parsePageData(raw: string): PageData | undefined {
  const parsed: unknown = JSON.parse(raw);
  if (typeof parsed !== 'object' || parsed === null) return undefined;
  const page = (parsed as { page?: unknown }).page;
  if (page === 'list' || page === 'post' || page === 'notFound') {
    return parsed as PageData;
  }
  return undefined;
}
