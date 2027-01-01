import { mountReact } from '@nedpals/pbssr/react';
import { App, type AppRouteState } from './App';
import { BASE_PATH, resolveDoc, withBase } from './lib/docs';
import './styles.css';

function parseRouteState(raw: string): AppRouteState | undefined {
  const parsed: unknown = JSON.parse(raw);
  if (typeof parsed !== 'object' || parsed === null) return undefined;
  const candidate = parsed as Partial<AppRouteState>;
  if (typeof candidate.route !== 'string' || typeof candidate.status !== 'number') {
    return undefined;
  }
  return { route: candidate.route, status: candidate.status };
}

mountReact<AppRouteState>(
  (bootstrap) => {
    const resolved = bootstrap
      ? resolveDoc(withBase(bootstrap.route, BASE_PATH), BASE_PATH)
      : resolveDoc(window.location.pathname, BASE_PATH);
    return <App doc={resolved.doc} route={resolved.route} />;
  },
  { parse: parseRouteState },
);
