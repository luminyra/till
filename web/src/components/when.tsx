import type { ReactNode } from "react";
import { cn } from "cn";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { relative, time, when } from "@/lib/format";

// Hint shows a short note on hover or keyboard focus, in place of the
// browser's title attribute.
export function Hint({ content, children }: { content: ReactNode; children: ReactNode }) {
  if (!content) return children;
  return (
    <Tooltip>
      <TooltipTrigger render={<span tabIndex={0} className="cursor-help rounded-[3px] outline-ring focus-visible:outline-2 focus-visible:outline-offset-2" />}>{children}</TooltipTrigger>
      <TooltipContent className="max-w-sm break-words whitespace-pre-wrap">{content}</TooltipContent>
    </Tooltip>
  );
}

// When shows a moment briefly, how long ago or the time, with the full
// date and time on hover.
export function When({ value, ago }: { value?: string; ago?: boolean }) {
  if (!value) return <span className="text-muted-foreground">—</span>;
  return (
    <Hint content={time(value)}>
      <span className="whitespace-nowrap text-muted-foreground tabular-nums">{ago ? relative(value) : when(value)}</span>
    </Hint>
  );
}

// Clip shows a long identifier, such as a member name or a URL, on one
// line cut short with an ellipsis, the whole of it on hover.
export function Clip({ children, className, max = "max-w-56" }: { children: string; className?: string; max?: string }) {
  return (
    <span title={children} className={cn("block truncate", max, className)}>
      {children}
    </span>
  );
}
