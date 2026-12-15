import { createRequestHandler } from 'pbssr/server';
import { renderReactPage } from 'pbssr/react-server';
import { App } from './App';
import { loadRoute } from './routes';

export default createRequestHandler(async (request) => {
  const { pathname } = new URL(request.url);
  const data = await loadRoute(pathname);
  return {
    ...renderReactPage(<App initial={data} />),
    bootstrap: data,
    status: data.page === 'notFound' ? 404 : 200,
  };
});
