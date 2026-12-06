import { StrictMode } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";
import { RouterProvider } from "@tanstack/react-router";
import { RouterClient } from "@tanstack/react-router/ssr/client";
import { createAppRouter } from "./router";
import { restoreNotes } from "./cache";
import "./style.css";

if (window.$_TSR) {
  // Router's hydrate hook restores the clock, assets, and Query cache before rendering.
  const router = createAppRouter();
  hydrateRoot(
    document,
    <StrictMode>
      <RouterClient router={router} />
    </StrictMode>,
  );
} else {
  if (location.pathname === "/index.html") history.replaceState(null, "", "/");
  const router = createAppRouter();
  restoreNotes(router.options.context.queryClient);
  // A metadata-only response has head tags but no tree to hydrate.
  document.head
    .querySelectorAll('[data-pbssr-head], title, meta[name="description"]')
    .forEach((tag) => tag.remove());
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <RouterProvider router={router} />
    </StrictMode>,
  );
}
