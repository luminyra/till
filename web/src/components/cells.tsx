import { cn } from "cn";

export { StatusPill, TitleCell, type Tone } from "@luminyra/console/cells";

// Id is an identifier in a table: short, whole on hover, and a link when
// the console has a page of it.
export function Id({ children, className }: { children: string; className?: string }) {
  return (
    <span title={children} className={cn("inline-block max-w-44 truncate align-bottom font-mono text-[13px]", className)}>
      {children}
    </span>
  );
}
