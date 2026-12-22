import type { ReactTable, RowData } from "@tanstack/react-table";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Features } from "@/components/data-table/features";
import { Button } from "@/components/ui/button";

// DataTablePagination moves between a table's pages. more says pages
// follow that the API has not sent yet, so the count is open.
export function DataTablePagination<TData extends RowData>({ table, more }: { table: ReactTable<Features, TData>; more?: boolean }) {
  const { t } = useTranslation();
  const page = table.state.pagination.pageIndex + 1;
  const pages = table.getPageCount();
  if (pages <= 1) return null;
  return (
    <div className="flex items-center justify-between gap-4 border-t px-6 py-3 text-sm">
      <span className="text-muted-foreground tabular-nums">{more ? t("table.pageOfMore", { page, pages: pages - 1 }) : t("table.pageOf", { page, pages })}</span>
      <div className="flex items-center gap-2">
        <Button variant="outline" size="icon-sm" aria-label={t("table.previous")} disabled={!table.getCanPreviousPage()} onClick={() => table.previousPage()}>
          <ChevronLeft />
        </Button>
        <Button variant="outline" size="icon-sm" aria-label={t("table.next")} disabled={!table.getCanNextPage()} onClick={() => table.nextPage()}>
          <ChevronRight />
        </Button>
      </div>
    </div>
  );
}
