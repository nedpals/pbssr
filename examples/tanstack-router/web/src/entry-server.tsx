import { extractTemplateAssets } from "pbssr/server";
import {
  createRequestHandler,
  defaultRenderHandler,
  getSsrStatus,
} from "@tanstack/react-router/ssr/server";
import { RouterContextProvider } from "@tanstack/react-router";
import { renderToString } from "react-dom/server";
import { createAppRouter, SiteDocument } from "./router";

export default async function fetch(
  request: Request,
  context: { template: string },
) {
  const assets = extractTemplateAssets(context.template);
  let router: ReturnType<typeof createAppRouter> | undefined;
  try {
    return await createRequestHandler({
      request,
      createRouter: () =>
        (router = createAppRouter({ assets, isServer: true, document: true })),
    })(
      new URL(request.url).searchParams.has("headOnly")
        ? ({ router, responseHeaders }) =>
            new Response(
              "<!DOCTYPE html>" +
                renderToString(
                  <RouterContextProvider router={router}>
                    <SiteDocument assets={assets} />
                  </RouterContextProvider>,
                ),
              { status: getSsrStatus(router), headers: responseHeaders },
            )
        : defaultRenderHandler,
    );
  } finally {
    router?.options.context.queryClient.clear();
  }
}
