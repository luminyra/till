import type { ReactNode } from "react";

// PageHeader titles a page, and the document with it; icon, such as an
// app's mark, stands before the title.
export function PageHeader({ title, description, actions, icon }: { title: string; description?: ReactNode; actions?: ReactNode; icon?: ReactNode }) {
  return (
    <div className="mb-7 flex flex-wrap items-end justify-between gap-4">
      <title>{`${title} · till`}</title>
      <div className="flex min-w-0 items-center gap-4">
        {icon}
        <div className="min-w-0">
          <h1 className="text-title">{title}</h1>
          {description && <div className="mt-1 max-w-2xl text-sm text-pretty text-muted-foreground">{description}</div>}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2 empty:hidden">
        {actions}
      </div>
    </div>
  );
}
