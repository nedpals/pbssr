import {
  escapeHTML,
  handleItemsRequest,
  type ItemsMarkupRenderer,
  type ItemsPayload,
} from './items-1000-shared';

const renderItemsMarkup: ItemsMarkupRenderer = (payload: ItemsPayload): string => {
  const cards = payload.items
    .map(
      (item) =>
        `<li data-item-id="${item.id}"><article><h2>${escapeHTML(item.title)}</h2><p>${escapeHTML(item.summary)}</p><dl><dt>Category</dt><dd>${escapeHTML(item.category)}</dd><dt>Price</dt><dd>$${item.price.toFixed(2)}</dd><dt>Rating</dt><dd>${item.rating.toFixed(1)}</dd><dt>Stock</dt><dd>${item.stock}</dd></dl></article></li>`
    )
    .join('');
  return `<main data-total="${payload.total}" data-generated-at="${escapeHTML(payload.generatedAt)}"><h1>Items (${payload.items.length})</h1><ul>${cards}</ul></main>`;
};

export default {
  async fetch(request: Request): Promise<Response> {
    return handleItemsRequest(request, renderItemsMarkup);
  },
};
