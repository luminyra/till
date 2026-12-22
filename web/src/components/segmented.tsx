import { Toggle } from "@base-ui/react/toggle";
import { ToggleGroup } from "@base-ui/react/toggle-group";
import { cn } from "cn";
import { motion } from "motion/react";
import { type ReactNode, useId } from "react";

export interface SegmentedItem<T extends string> {
  value: T;
  label: ReactNode;
  // ariaLabel names an item whose label is short, such as "7d".
  ariaLabel?: string;
}

// Segmented picks one of a few views, as TailAdmin's chart tabs: the
// options on a gray track, the picked one on a white pill that slides to
// it.
export function Segmented<T extends string>({ items, value, onChange, label, className }: { items: SegmentedItem<T>[]; value: T | undefined; onChange: (value: T) => void; label: string; className?: string }) {
  const pill = useId();
  return (
    <ToggleGroup aria-label={label} value={value ? [value] : []} onValueChange={(v) => v[0] && onChange(v[0] as T)} className={cn("inline-flex h-10 w-fit shrink-0 items-center gap-0.5 rounded-lg bg-muted p-1", className)}>
      {items.map((item) => {
        const on = item.value === value;
        return (
          <Toggle
            key={item.value}
            value={item.value}
            aria-label={item.ariaLabel}
            className={cn(
              "relative h-8 min-w-12 rounded-md px-3 text-sm font-medium whitespace-nowrap tabular-nums outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/60",
              on ? "text-foreground" : "text-muted-foreground hover:text-foreground",
            )}
          >
            {on && <motion.span layoutId={pill} className="absolute inset-0 rounded-md bg-card shadow-xs ring-1 ring-border/60 dark:bg-white/10 dark:ring-0" transition={{ type: "spring", bounce: 0.15, duration: 0.35 }} aria-hidden="true" />}
            <span className="relative">{item.label}</span>
          </Toggle>
        );
      })}
    </ToggleGroup>
  );
}
