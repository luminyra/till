import { Inbox, type LucideIcon } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";
import { cn } from "cn";

import { Empty, EmptyDescription, EmptyHeader, EmptyMedia } from "@/components/ui/empty";

// EmptyState is the one way the console says there is nothing to show:
// an icon in a tile over a line of text, the same in tables and lists.
export function EmptyState({ children, icon: Icon = Inbox, className, style }: { children: ReactNode; icon?: LucideIcon; className?: string; style?: CSSProperties }) {
  return (
    <Empty className={cn("py-10", className)} style={style}>
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <Icon />
        </EmptyMedia>
        <EmptyDescription className="text-pretty">{children}</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}
