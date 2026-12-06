import { StrictMode } from "react";
import { mountTanStackRouter } from "pbssr/tanstack";
import { createAppRouter } from "./router";
import { restoreNotes } from "./cache";
import "./style.css";

if (location.pathname === "/index.html") history.replaceState(null, "", "/");
const router = createAppRouter();
void mountTanStackRouter({
  router,
  prepare: ({ hydrated }) => {
    if (!hydrated) restoreNotes(router.options.context.queryClient);
  },
  wrap: (children) => <StrictMode>{children}</StrictMode>,
});
