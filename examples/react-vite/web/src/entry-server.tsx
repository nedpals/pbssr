import { createRequestHandler } from 'pbssr/server';
import { renderReactPage } from 'pbssr/react-server';
import { App, type Post } from './App';

export default createRequestHandler(async () => {
  const response = await fetch('/api/posts');
  if (!response.ok) {
    throw new Error(`failed to load posts: ${response.status}`);
  }
  const posts = (await response.json()) as Post[];
  return {
    ...renderReactPage(<App posts={posts} />),
    bootstrap: posts,
  };
});
