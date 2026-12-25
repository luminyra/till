import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@luminyra/console/ui/dialog";
import { When } from "@luminyra/console/when";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";

import { AppName } from "@/components/app-name";
import { ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import type { Payment } from "@/lib/api";

export interface Shown {
  title: string;
  hint?: string;
  payments: Payment[];
}

const most = 50;

// PaymentsDialog lists the payments behind a figure of the overview, which the
// list of payments has no filter for, each leading to its page.
export function PaymentsDialog({ shown, onClose }: { shown: Shown | null; onClose: () => void }) {
  const { t } = useTranslation();
  const n = shown?.payments.length ?? 0;
  return (
    <Dialog open={!!shown} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{shown?.title}</DialogTitle>
          <DialogDescription>{[shown?.hint, n > most ? t("flow.newestOf", { most, count: n }) : t("flow.payments", { count: n })].filter(Boolean).join(" ")}</DialogDescription>
        </DialogHeader>
        <ul className="-mx-2 flex max-h-[60vh] flex-col overflow-y-auto">
          {shown?.payments.slice(0, most).map((p) => (
            <li key={p.id}>
              <Link to="/payments/$payment" params={{ payment: p.id }} className="flex items-center gap-3 rounded-lg px-2 py-2 text-sm outline-ring hover:bg-muted focus-visible:outline-2 focus-visible:-outline-offset-2">
                <ProviderTile provider={p.provider} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-medium">{p.customer_id}</span>
                  <span className="truncate text-xs text-muted-foreground"><AppName app={p.app} /> <When value={p.create_time} /></span>
                </span>
                <Money amount={p.amount} currency={p.currency} />
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
              </Link>
            </li>
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  );
}
