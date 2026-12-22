import type { Column, RowData } from "@tanstack/react-table";
import { ArrowDown, ArrowUp, ChevronsUpDown } from "lucide-react";
import { createContext, useContext } from "react";
import { cn } from "cn";

import type { Features } from "@/components/data-table/features";
import { Button } from "@/components/ui/button";

// DataTableColumnHeader titles a column; a sortable one's title toggles
// its order, and an arrow shows it.
// PlainHeaders asks headers for their title alone, as a card's labels
// show them on a phone.
export const PlainHeaders = createContext(false);

export function DataTableColumnHeader<TData extends RowData, TValue>({ column, title }: { column: Column<Features, TData, TValue>; title: string }) {
  const right = column.columnDef.meta?.align === "right";
  if (useContext(PlainHeaders)) return <>{title}</>;
  if (!column.getCanSort()) return <span className={cn(right && "block text-right")}>{title}</span>;
  const sorted = column.getIsSorted();
  const Icon = sorted === "desc" ? ArrowDown : sorted === "asc" ? ArrowUp : ChevronsUpDown;
  return (
    <Button variant="ghost" size="xs" className={cn("-mx-2 text-muted-foreground hover:text-foreground", right && "float-right flex-row-reverse")} onClick={column.getToggleSortingHandler()}>
      {title}
      <Icon className={cn(!sorted && "opacity-50")} />
    </Button>
  );
}
