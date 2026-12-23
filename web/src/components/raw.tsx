import { Button } from "@luminyra/console/ui/button";
import { type Query, useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { ApiError } from "@/lib/api";

// Raw keeps the exact words of till or a provider, which are in English, under
// what the console says of them.
export function Raw({ children, open, className }: { children: ReactNode; open?: boolean; className?: string }) {
  const { t } = useTranslation();
  return (
    <details open={open} className={cn("group/raw w-full min-w-0 text-xs", className)}>
      <summary className="w-fit cursor-pointer rounded-sm text-muted-foreground outline-ring hover:text-foreground focus-visible:outline-2">{t("common.raw")}</summary>
      <pre className="mt-1.5 max-h-48 overflow-y-auto rounded-md bg-muted px-2.5 py-2 font-mono break-words whitespace-pre-wrap text-foreground">{children}</pre>
    </details>
  );
}

// Again reads once more what of the page failed as error says. A change that
// failed has its own button to press again, in its form.
function Again({ error }: { error: Error }) {
  const { t } = useTranslation();
  const queries = useQueryClient();
  const failed = { type: "active", predicate: (q: Query) => q.state.error === error } as const;
  if (!queries.getQueryCache().findAll(failed).length) return null;
  return (
    <Button size="sm" variant="outline" className="mt-2.5 text-foreground" onClick={() => void queries.refetchQueries({ type: "active", predicate: (q) => q.state.status === "error" })}>
      <RotateCw aria-hidden="true" />
      {t("common.again")}
    </Button>
  );
}

// errorAction is what an error offers beneath its message: the exact words the
// message stands for, if any, and to read again what did not load.
export const errorAction = (error: Error) => (
  <>
    {error instanceof ApiError && error.detail && error.detail !== error.message && <Raw className="mt-1.5">{error.detail}</Raw>}
    <Again error={error} />
  </>
);
