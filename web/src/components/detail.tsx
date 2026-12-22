import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { Skeleton } from "@/components/ui/skeleton";

// Detail is a page of one thing: placeholders while it loads, and what
// went wrong when it cannot be shown. A thing that was shown stays while a
// later look at it fails.
export function Detail<T>({ query, title, children }: { query: UseQueryResult<T>; title: string; children: (data: T) => ReactNode }) {
  if (query.data !== undefined) {
    return (
      <>
        <ErrorAlert error={query.error} className="mb-4" />
        {children(query.data)}
      </>
    );
  }
  if (query.error) {
    return (
      <>
        <PageHeader title={title} />
        <ErrorAlert error={query.error} />
      </>
    );
  }
  return (
    <>
      <Skeleton className="mb-3 h-8 w-64 max-w-full" />
      <Skeleton className="mb-8 h-4 w-40" />
      <div className="grid gap-6 lg:grid-cols-2">
        <Skeleton className="h-64 rounded-2xl" />
        <Skeleton className="h-64 rounded-2xl" />
      </div>
    </>
  );
}
