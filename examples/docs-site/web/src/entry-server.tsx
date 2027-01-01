import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App, type AppRouteState } from './App';
import { BASE_PATH, resolveDoc, type DocPage } from './lib/docs';

interface ServerData {
  route: string;
  doc: DocPage | null;
  status: number;
}

export default defineReactServer<unknown, ServerData, AppRouteState>({
  load: (request) => {
    const { pathname } = new URL(request.url);
    const { doc, route } = resolveDoc(pathname, BASE_PATH);
    return {
      route,
      doc,
      status: doc ? 200 : 404,
    };
  },
  render: (data) => <App doc={data.doc} route={data.route} />,
  bootstrap: (data) => ({ route: data.route, status: data.status }),
  response: (data) => ({
    status: data.status,
    ...(data.doc ? { headers: { 'Cache-Control': 'public, max-age=300' } } : {}),
  }),
});
