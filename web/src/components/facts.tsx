import type { ReactNode } from "react";

import { CopyButton } from "@/components/copy-button";

// Facts lists what is known of one thing: a label and its value to a row.
export function Facts({ items }: { items: [label: string, value: ReactNode][] }) {
  return (
    <dl className="flex flex-col divide-y">
      {items.map(([label, value]) => (
        <div key={label} className="flex min-h-11 flex-wrap items-center justify-between gap-x-6 gap-y-1 py-2 text-sm first:pt-0 last:pb-0">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 text-right break-words">{value || <span className="text-muted-foreground">—</span>}</dd>
        </div>
      ))}
    </dl>
  );
}

// Copyable is a value that is copied more than read: an ID or a URL.
export function Copyable({ value }: { value: string }) {
  return (
    <span className="inline-flex max-w-full items-center gap-2">
      <code className="min-w-0 truncate font-mono text-[13px]">{value}</code>
      <CopyButton value={value} compact />
    </span>
  );
}
