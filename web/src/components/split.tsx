import type { CSSProperties } from "react";

import { Money } from "@/components/money";

export interface Part {
  key: string;
  label: string;
  amount: number;
  color: string;
}

// Split draws an amount in the parts it is made of, all in one currency, each
// named with its amount under the bar.
export function Split({ parts, currency, label }: { parts: Part[]; currency: string; label: string }) {
  const total = parts.reduce((n, p) => n + p.amount, 0);
  return (
    <div className="flex flex-col gap-2.5">
      <div className="flex h-2.5 gap-0.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
        {parts.filter((p) => p.amount > 0).map((p) => (
          <span key={p.key} className="h-full w-(--part) bg-(--color)" style={{ "--color": p.color, "--part": `${(p.amount / total) * 100}%` } as CSSProperties} />
        ))}
      </div>
      <ul aria-label={label} className="flex flex-wrap gap-x-6 gap-y-1.5 text-sm">
        {parts.map((p) => (
          <li key={p.key} className="flex items-center gap-2">
            <span className="size-2.5 rounded-sm bg-(--color)" style={{ "--color": p.color } as CSSProperties} aria-hidden="true" />
            <span className="text-muted-foreground">{p.label}</span>
            <Money amount={p.amount} currency={currency} className="font-medium" />
          </li>
        ))}
      </ul>
    </div>
  );
}
