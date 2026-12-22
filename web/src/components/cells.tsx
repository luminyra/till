import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "cn";

import type { Tone } from "@/lib/tone";

// Table cells richer than text, the same on every list: a status pill
// and a titled cell. Text stays in the text inks; color
// marks state and nothing else.

export type { Tone };

const tones: Record<Tone, string> = {
  ok: "bg-success/10 text-success [--dot:var(--success)]",
  warn: "bg-warning/12 text-warning [--dot:var(--warning)]",
  bad: "bg-destructive/10 text-destructive [--dot:var(--destructive)]",
  off: "bg-muted text-muted-foreground [--dot:var(--muted-foreground)]",
  info: "bg-brand-wash text-foreground [--dot:var(--brand-ink)]",
};

// StatusPill is a state with a dot and a word, never color alone.
export function StatusPill({ tone, children, pulse }: { tone: Tone; children: ReactNode; pulse?: boolean }) {
  return (
    <span className={cn("inline-flex h-6 items-center gap-1.5 rounded-full px-2.5 text-xs font-medium whitespace-nowrap", tones[tone])}>
      <span className="relative flex size-1.5" aria-hidden="true">
        {pulse && <span className="absolute inline-flex size-full animate-ping rounded-full bg-(--dot) opacity-60" />}
        <span className="relative inline-flex size-1.5 rounded-full bg-(--dot)" />
      </span>
      {children}
    </span>
  );
}

// TitleCell is a row's name: an icon or mark in a tile, the name and a
// quieter line under it.
export function TitleCell({ mark, icon: Icon, title, sub }: { mark?: ReactNode; icon?: LucideIcon; title: ReactNode; sub?: ReactNode }) {
  return (
    <span className="flex min-w-0 items-center gap-3">
      {mark ?? (Icon && (
        <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-muted text-muted-foreground" aria-hidden="true">
          <Icon className="size-4" />
        </span>
      ))}
      <span className="flex min-w-0 flex-col leading-tight">
        <span className="truncate font-medium">{title}</span>
        {sub && <span className="truncate text-xs text-muted-foreground">{sub}</span>}
      </span>
    </span>
  );
}

// Id is an identifier in a table: short, whole on hover, and a link when
// the console has a page of it.
export function Id({ children, className }: { children: string; className?: string }) {
  return (
    <span title={children} className={cn("inline-block max-w-44 truncate align-bottom font-mono text-[13px]", className)}>
      {children}
    </span>
  );
}
