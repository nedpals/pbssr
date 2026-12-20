import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App } from './App';
import { loadRoute, type RouteData } from './routes';

export default defineReactServer<unknown, RouteData, RouteData>({
  load: (request) => {
    const { pathname } = new URL(request.url);
    return loadRoute(pathname);
  },
  render: (data) => <App initial={data} />,
  bootstrap: (data) => data,
  response: (data) => ({ status: data.page === 'notFound' ? 404 : 200 }),
});
