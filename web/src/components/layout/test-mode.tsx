import { FlaskConical } from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";

// useTestProviders names the providers that take no real money; empty when all
// do.
export function useTestProviders(): string {
  const { t, i18n } = useTranslation();
  const { test_providers: fakes = [] } = useSession().me;
  return new Intl.ListFormat(i18n.language).format(fakes.map((p) => t(`providers.${p as "stripe"}`)));
}

// TestMode says, on every page, which providers take no real money, so that
// nobody takes what they are said to have paid for income.
export function TestMode() {
  const id = useId();
  const { t } = useTranslation();
  const providers = useTestProviders();
  if (!providers) return null;
  return (
    <aside aria-labelledby={id} className="mb-6 flex items-start gap-3 rounded-lg border border-warning/50 bg-warning/10 px-4 py-3 text-sm">
      <FlaskConical className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
      <p>
        <strong id={id} className="font-medium">{t("testMode.title")}</strong>
        <span className="ml-2 text-muted-foreground">{t("testMode.description", { providers })}</span>
      </p>
    </aside>
  );
}
