import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { List, ListItem, Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { History } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { api, type Provider, providerPath, type ProviderVersion } from "@/lib/api";
import { providerVersionsQuery } from "@/lib/queries";

import { useSettingName } from "./settings-form";

// Versions lists the saves of a provider's settings, and makes an earlier one
// live again once what that changes was seen.
export function Versions({ provider: p, readOnly }: { provider: Provider; readOnly: boolean }) {
  const { t } = useTranslation();
  const q = useQuery(providerVersionsQuery(p.provider));
  const nameOf = useSettingName(p.provider);
  const [target, setTarget] = useState<ProviderVersion>();
  const live = q.data?.find((v) => v.version === p.version);
  const values = (v?: ProviderVersion): Record<string, string> => ({ ...v?.settings, ...v?.secrets });
  const changes = target ? [...new Set([...Object.keys(values(live)), ...Object.keys(values(target))])].filter((k) => values(live)[k] !== values(target)[k]).sort() : [];
  return (
    <Section flush title={t("providerVersions.title")} description={t("providerVersions.hint")}>
      <ErrorAlert error={q.error} className="m-4 w-auto" />
      {!q.error && (
        <List loading={q.isPending}>
          {q.data?.map((v) => (
            <ListItem key={v.version}>
              <span className="flex min-w-0 flex-col">
                <span className="flex items-center gap-2 font-medium tabular-nums">
                  v{v.version}
                  {v.version === p.version && <Badge variant="success">{t("providerVersions.live")}</Badge>}
                </span>
                <span className="flex min-w-0 flex-wrap gap-x-2 text-xs text-muted-foreground">
                  <When value={v.create_time} />
                  <span className="min-w-0 truncate">{v.created_by === "import" ? t("providerVersions.import") : v.created_by}</span>
                </span>
              </span>
              {!readOnly && v.version !== p.version && (
                <Button size="sm" variant="ghost" aria-label={`${t("providerVersions.restore")} v${v.version}`} onClick={() => setTarget(v)}>
                  <History />
                  {t("providerVersions.restore")}
                </Button>
              )}
            </ListItem>
          ))}
        </List>
      )}
      {target && (
        <ConfirmDialog
          open
          tone="default"
          onOpenChange={(open) => !open && setTarget(undefined)}
          title={t("providerVersions.restoreTitle", { version: target.version })}
          description={t("providerVersions.restoreConfirm", { version: target.version })}
          confirmLabel={t("providerVersions.restore")}
          done={t("providerVersions.restored", { version: target.version })}
          onConfirm={() => api.post(providerPath(p.provider, `/versions/${target.version}/restore`))}
        >
          <ul className="flex flex-col gap-2 text-sm">
            {changes.map((k) => (
              <li key={k} className="flex min-w-0 flex-col">
                <span className="text-xs text-muted-foreground">{nameOf(k)}</span>
                <span className="line-clamp-2 break-all">{values(live)[k] || "—"} → {values(target)[k] || "—"}</span>
              </li>
            ))}
          </ul>
        </ConfirmDialog>
      )}
    </Section>
  );
}
