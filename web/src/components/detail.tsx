import { ErrorAlert } from "@luminyra/console/error-alert";
import { IdTicketSkeleton } from "@luminyra/console/id-ticket";
import { PageHeader } from "@luminyra/console/page-header";
import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";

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
  return <IdTicketSkeleton name={title} />;
}
