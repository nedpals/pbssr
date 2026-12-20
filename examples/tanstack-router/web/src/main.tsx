import { StrictMode } from "react";
import { RouterProvider } from "@tanstack/react-router";
import { RouterClient } from "@tanstack/react-router/ssr/client";
import { mountReactDocument } from "@nedpals/pbssr/react";
import { createAppRouter } from "./router";
import { restoreNotes } from "./cache";
import "./style.css";

if (location.pathname === "/index.html") history.replaceState(null, "", "/");
const router = createAppRouter();

void mountReactDocument({
  shouldHydrate: () => Boolean((window as Window & { $_TSR?: unknown }).$_TSR),
  hydrate: () => <RouterClient router={router} />,
  render: () => <RouterProvider router={router} />,
  wrap: (children) => <StrictMode>{children}</StrictMode>,
  beforeRender: () => restoreNotes(router.options.context.queryClient),
});
