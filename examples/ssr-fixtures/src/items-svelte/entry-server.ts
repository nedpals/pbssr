import { render } from 'svelte/server';
import { handleItemsRequest } from '../items-1000-shared';
import Items1000 from './Items1000.svelte';

export default {
  async fetch(request: Request): Promise<Response> {
    return handleItemsRequest(request, (payload) => render(Items1000, { props: { payload } }).body);
  },
};
