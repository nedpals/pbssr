import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App, type Post } from './App';

export default defineReactServer<unknown, Post[], Post[]>({
  load: async () => {
    const response = await fetch('/api/posts');
    if (!response.ok) {
      throw new Error(`failed to load posts: ${response.status}`);
    }
    return (await response.json()) as Post[];
  },
  render: (posts) => <App posts={posts} />,
  bootstrap: (posts) => posts,
});
