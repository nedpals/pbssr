import { StrictMode } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";
import { RouterProvider } from "@tanstack/react-router";
import { RouterClient } from "@tanstack/react-router/ssr/client";
import { createAppRouter } from "./router";
import { restoreNotes } from "./cache";
import "./style.css";

if (location.pathname === "/index.html") history.replaceState(null, "", "/");
const router = createAppRouter();
const hydrated = Boolean((window as Window & { $_TSR?: unknown }).$_TSR);

if (hydrated) {
  hydrateRoot(
    document,
    <StrictMode>
      <RouterClient router={router} />
    </StrictMode>,
  );
} else {
  restoreNotes(router.options.context.queryClient);
  createRoot(document).render(
    <StrictMode>
      <RouterProvider router={router} />
    </StrictMode>,
  );
}
