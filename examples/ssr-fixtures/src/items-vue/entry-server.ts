import { createSSRApp } from 'vue';
import { renderToString } from '@vue/server-renderer';
import { handleItemsRequest } from '../items-1000-shared';
import Items1000 from './Items1000.vue';

export default {
  async fetch(request: Request): Promise<Response> {
    return handleItemsRequest(request, (payload) => {
      const app = createSSRApp(Items1000, { payload });
      return renderToString(app);
    });
  },
};
