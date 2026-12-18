import { renderToString } from 'solid-js/web';
import { handleItemsRequest } from '../items-1000-shared';
import Items1000 from './Items1000';

export default {
  async fetch(request: Request): Promise<Response> {
    return handleItemsRequest(request, (payload) =>
      renderToString(() => <Items1000 payload={payload} />)
    );
  },
};
