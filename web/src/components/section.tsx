import type { ReactNode } from "react";
import { cn } from "cn";

// The console's layout rules, so that every page is built of the same
// blocks on the sheet:
//
//   - a Section is what is known of a thing, or a list: a hairline frame, a
//     title in text-section with an optional note under it and an action at
//     its right, and the content;
//   - a Section whose content is a table is flush: the table runs to the
//     frame's edges, its first and last columns on the same gutter;
//   - blocks are 24px apart (gap-6).

// Section is a block of a page: a card with a title, an optional note and
// action, and its content.
export function Section({ title, description, action, children, className, id, flush }: { title: ReactNode; description?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; id?: string; flush?: boolean }) {
  return (
    <section id={id} aria-label={typeof title === "string" ? title : undefined} className={cn("flex min-w-0 flex-col overflow-hidden rounded-2xl border bg-card", className)}>
      {/* A title alone sits on its action's middle; with a note it lines up
          with the action's top, the note under it. */}
      <div className={cn("flex flex-col gap-3 px-6 pt-6 sm:flex-row sm:justify-between", description ? "sm:items-start" : "sm:min-h-14 sm:items-center sm:pt-4")}>
        <div className="min-w-0">
          <h2 className="text-section">{title}</h2>
          {description && <p className="mt-0.5 text-sm text-pretty text-muted-foreground">{description}</p>}
        </div>
        {action && <div className="flex shrink-0 flex-wrap items-center gap-2 [&>[data-variant=ghost]:last-child]:-mr-2.5">{action}</div>}
      </div>
      <div className={cn("flex min-w-0 flex-1 flex-col gap-4 pt-5", !flush && "px-6 pb-6")}>{children}</div>
    </section>
  );
}
