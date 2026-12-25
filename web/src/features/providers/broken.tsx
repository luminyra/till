import { TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Provider } from "@/lib/api";
import { time } from "@/lib/format";

// Broken says that till cannot use a provider's settings, and what is in their
// place, or that the provider refuses the key, and what waits for another.
export function Broken({ provider: p }: { provider: Provider }) {
  const { t } = useTranslation();
  if (!p.problem && !p.refused) return null;
  return (
    <div role="status" className="flex gap-2.5 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2.5 text-sm">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
      <p className="min-w-0 text-pretty">
        {p.problem ? (
          <><span className="font-medium">{t(`providerSettings.problem.${p.problem}`)}</span> {p.in_use ? t("providerSettings.problemKept", { version: p.in_use }) : t("providerSettings.problemWaits")}</>
        ) : (
          p.refused && <><span className="font-medium">{t("providerSettings.refused")}</span> {t("providerSettings.refusedWaits", { ...p.refused, since: time(p.refused.since) })}</>
        )}
      </p>
    </div>
  );
}
