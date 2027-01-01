import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App } from './App';
import { BASE_PATH, resolveDoc, type DocPage } from './lib/docs';

interface ServerData {
  route: string;
  doc: DocPage | null;
}

export default defineReactServer<unknown, ServerData>({
  load: (request) => {
    const { pathname } = new URL(request.url);
    return resolveDoc(pathname, BASE_PATH);
  },
  render: (data) => <App doc={data.doc} route={data.route} />,
  response: (data) => ({
    status: data.doc ? 200 : 404,
    ...(data.doc ? { headers: { 'Cache-Control': 'public, max-age=300' } } : {}),
  }),
});
