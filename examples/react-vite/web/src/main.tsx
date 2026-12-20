import { mountReact } from '@nedpals/pbssr/react';
import './styles.css';
import { App, type Post } from './App';

function parsePosts(raw: string): Post[] | undefined {
  const parsed: unknown = JSON.parse(raw);
  if (!Array.isArray(parsed)) return undefined;
  return parsed.filter(
    (item): item is Post =>
      typeof item === 'object' &&
      item !== null &&
      typeof (item as Post).id === 'number' &&
      typeof (item as Post).title === 'string' &&
      typeof (item as Post).summary === 'string',
  );
}

mountReact<Post[]>((posts) => <App posts={posts ?? []} />, { parse: parsePosts });
