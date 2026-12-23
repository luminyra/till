import { When } from "@luminyra/console/when";
import { cn } from "cn";
import { Ban, Check, CreditCard, type LucideIcon, Scale, Undo2, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Money } from "@/components/money";
import { Raw } from "@/components/raw";
import { useFailure } from "@/hooks/use-failure";
import { useLabel } from "@/hooks/use-label";
import type { Moment, Payment } from "@/lib/api";
import { type Tone, toneOf } from "@/lib/tone";

const tints: Record<Tone, string> = { ok: "bg-success/10 text-success", warn: "bg-warning/10 text-warning", bad: "bg-destructive/10 text-destructive", off: "bg-muted text-muted-foreground", info: "bg-brand-wash text-brand-ink" };

// What a step of the timeline says of how things stand, and its mark.
const steps: Record<string, [state: string, icon: LucideIcon]> = {
  created: ["open", CreditCard],
  succeeded: ["succeeded", Check],
  canceled: ["canceled", Ban],
  failed: ["failed", X],
  refund_requested: ["pending", Undo2],
  refund_succeeded: ["succeeded", Undo2],
  refund_failed: ["failed", Undo2],
  refund_canceled: ["canceled", Undo2],
  disputed: ["needs_response", Scale],
};

// Timeline is what became of a payment, step by step. till has no moment for
// an attempt that failed, only what the last one failed of: that is said where
// the payment was canceled, or last, as of when the payment last changed.
export function Timeline({ payment: p, moments }: { payment: Payment; moments: Moment[] }) {
  const { t } = useTranslation();
  const label = useLabel();
  const failed = !!p.failure_code && p.status !== "succeeded";
  const canceled = moments.some((m) => m.kind === "canceled");
  const all = failed && !canceled ? [...moments, { time: p.update_time, kind: "failed" }] : moments;
  return (
    <ol className="flex flex-col">
      {all.map((m, i) => {
        const [state, Icon] = steps[m.kind] ?? ["", Check];
        return (
          <li key={i} className="relative flex gap-3.5 pb-6 last:pb-0">
            {i < all.length - 1 && <span className="absolute top-8 bottom-0 left-4 w-px bg-border" aria-hidden="true" />}
            <span className={cn("relative grid size-8 shrink-0 place-items-center rounded-full", tints[toneOf(state)])} aria-hidden="true"><Icon className="size-4" /></span>
            <div className="flex min-w-0 flex-1 flex-col gap-0.5 pt-1 text-sm">
              <div className="flex flex-wrap items-baseline justify-between gap-x-4">
                <span className="font-medium">
                  {label("payments.moments", m.kind)}
                  {!!m.amount && m.currency && (
                    <>
                      {" "}
                      <Money amount={m.amount} currency={m.currency} className="font-normal" />
                    </>
                  )}
                </span>
                <When value={m.time} />
              </div>
              {failed && (m.kind === "failed" || m.kind === "canceled") && <Failure payment={p} />}
              {m.object && <span className="truncate font-mono text-xs text-muted-foreground" title={m.object}>{m.object}</span>}
              {m.operator && <span className="text-muted-foreground">{t("payments.by", { name: m.operator })}</span>}
              {m.external && <span className="text-muted-foreground">{t("payments.external")}</span>}
              {m.reason && <span className="text-pretty break-words text-muted-foreground">{m.kind === "disputed" ? label("disputes.reasons", m.reason) : m.reason}</span>}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

// Failure is why a payment failed and what to do, with the provider's words.
export function Failure({ payment: p }: { payment: Payment }) {
  const { why, fix } = useFailure()(p.failure_code ?? "");
  return (
    <div className="flex flex-col gap-1">
      <p className="text-pretty">
        <span className="font-medium text-destructive">{why}</span> <span className="text-muted-foreground">{fix}</span>
      </p>
      <Raw>{[p.failure_code, p.failure_message].filter(Boolean).join(": ")}</Raw>
    </div>
  );
}
