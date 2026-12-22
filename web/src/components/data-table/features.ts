import {
  type CellData,
  type ColumnDef,
  columnFilteringFeature,
  createColumnHelper,
  createFilteredRowModel,
  createPaginatedRowModel,
  createSortedRowModel,
  filterFn_equalsString,
  filterFn_includesString,
  globalFilteringFeature,
  type RowData,
  rowPaginationFeature,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  sortFn_datetime,
  sortFn_text,
  tableFeatures,
  type TableFeatures,
} from "@tanstack/react-table";

// The features every console table shares: sorting, filtering by column or
// across columns, and pagination. Anything else is tree-shaken out.
export const features = tableFeatures({
  columnFilteringFeature,
  globalFilteringFeature,
  rowPaginationFeature,
  rowSortingFeature,
  filteredRowModel: createFilteredRowModel(),
  paginatedRowModel: createPaginatedRowModel(),
  sortedRowModel: createSortedRowModel(),
  filterFns: { includesString: filterFn_includesString, equalsString: filterFn_equalsString },
  sortFns: { alphanumeric: sortFn_alphanumeric, basic: sortFn_basic, datetime: sortFn_datetime, text: sortFn_text },
});

export type Features = typeof features;

export type Columns<T extends RowData> = ColumnDef<Features, T>[];

// columns starts the column definitions of a table of T.
export function columns<T extends RowData>() {
  return createColumnHelper<Features, T>();
}

declare module "@tanstack/react-table" {
  // A column's cells, and its header, align right for numbers.
  interface ColumnMeta<in out TFeatures extends TableFeatures, in out TData extends RowData, TValue extends CellData = CellData> {
    align?: "right";
    className?: string;
    // wide lays the column under its label on a phone's card, at full
    // width, as for meters.
    wide?: boolean;
  }
}
