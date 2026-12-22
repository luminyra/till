import "@/zod";
import { CSPProvider } from "@base-ui/react/csp-provider";
import { MutationCache, QueryCache, type QueryKey, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { toast } from "sonner";

import { App, expireSession } from "@/app";
import { MotionProvider } from "@/components/motion";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ThemeProvider } from "@/context/theme-provider";
import { ready } from "@/i18n";
import { invalidates, shouldRetry, unauthorized } from "@/lib/cache";
import { answered } from "@/lib/idempotency";
import "sonner/dist/styles.css";
import "@/styles.css";

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: {
      // inline marks a mutation whose error its form or dialog shows.
      inline?: boolean;
      // invalidates is what a success refreshes: false nothing (a probe,
      // a test, a refresh that changes no list), a list of key prefixes
      // just those, and when absent every query but config and me.
      invalidates?: false | QueryKey[];
    };
  }
}

// A request refused with 401 means the session ended (expired, revoked
// or signed out elsewhere): the console signs out and shows the sign-in
// page. Signing in itself (the "me" check and the login mutation) says
// so on its own page and is left alone.
function expired(error: unknown, key?: QueryKey) {
  if (unauthorized(error) && key?.[0] !== "me") expireSession();
}

// A successful change refreshes the lists its meta names, or every list
// on screen; a change that fails says why in a toast, unless its form
// shows the error itself. Queries retry once, and only network and
// server failures.
function refresh(meta: false | QueryKey[] | undefined) {
  if (meta === false) return;
  return queryClient.invalidateQueries({ predicate: (q) => invalidates(meta, q.queryKey) });
}

const queryClient: QueryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: 10_000, retry: shouldRetry } },
  queryCache: new QueryCache({ onError: (error, query) => expired(error, query.queryKey) }),
  mutationCache: new MutationCache({
    onSuccess: (_data, _variables, _context, mutation) => refresh(mutation.meta?.invalidates),
    onError: (error, _variables, _context, mutation) => {
      expired(error, mutation.options.mutationKey);
      // What became of a change is unknown when the way to till or till
      // itself failed: the pages behind the form show what is there.
      if (!answered(error) && !unauthorized(error)) void refresh(mutation.meta?.invalidates);
      if (!mutation.meta?.inline && !unauthorized(error)) toast.error(error.message);
    },
  }),
});

// The console runs under a CSP without inline <style> or eval: Base UI
// injects no style (styles.css holds the one rule it would), and neither
// does sonner; zod validates without compiling code.
// The active language is loaded before the first render, so no raw
// keys show while another language's chunk arrives.
await ready;
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <CSPProvider disableStyleElements>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <MotionProvider>
            <TooltipProvider delay={300}>
              <App />
              <Toaster position="bottom-right" />
            </TooltipProvider>
          </MotionProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </CSPProvider>
  </StrictMode>,
);
