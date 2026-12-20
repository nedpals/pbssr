import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App } from './App';
import { loadPage, type PageData } from './routes';

export default defineReactServer<unknown, PageData, PageData>({
  load: (request) => loadPage(new URL(request.url).pathname),
  render: (data) => <App data={data} />,
  bootstrap: (data) => data,
  response: (data) => ({ status: data.page === 'notFound' ? 404 : 200 }),
});
