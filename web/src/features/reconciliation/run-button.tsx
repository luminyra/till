import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { Button } from "@luminyra/console/ui/button";
import { Spinner } from "@luminyra/console/ui/spinner";
import { Play } from "lucide-react";
import { useTranslation } from "react-i18next";

import { api, enc, type ReconciledDay } from "@/lib/api";

// RunButton reconciles a day, again or for the first time. It runs in the
// background, and the page follows it.
export function RunButton({ day: d, small }: { day: ReconciledDay; small?: boolean }) {
  const { t } = useTranslation();
  const label = t(d.run_time ? "reconciliation.again" : "reconciliation.run");
  return (
    <ConfirmDialog
      tone="default"
      trigger={
        <Button variant="outline" size={small ? "sm" : "default"} disabled={d.running}>
          {d.running ? <Spinner data-icon="inline-start" /> : <Play data-icon="inline-start" />}
          {d.running ? t("reconciliation.running") : label}
        </Button>
      }
      title={t("reconciliation.runTitle", { day: d.day })}
      description={t("reconciliation.runHint")}
      confirmLabel={label}
      onConfirm={() => api.post(`/v1/reconciliations/${enc(d.day)}/runs`)}
      done={t("reconciliation.started")}
    />
  );
}
