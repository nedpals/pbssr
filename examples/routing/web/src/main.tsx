import { mountReact } from '@nedpals/pbssr/react';
import { App } from './App';
import { parseRouteData, type RouteData } from './routes';

mountReact<RouteData>((data) => <App initial={data ?? null} />, {
  parse: parseRouteData,
});
