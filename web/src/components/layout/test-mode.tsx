import { FlaskConical } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";

// TestMode says, on every page, which providers take no real money, so that
// nobody takes what they are said to have paid for income.
export function TestMode() {
  const { t, i18n } = useTranslation();
  const { test_providers: fakes = [] } = useSession().me;
  if (fakes.length === 0) return null;
  const names = fakes.map((p) => t(`providers.${p as "stripe"}`));
  return (
    <aside aria-labelledby="test-mode" className="mb-6 flex items-start gap-3 rounded-lg border border-warning/50 bg-warning/10 px-4 py-3 text-sm">
      <FlaskConical className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
      <p>
        <strong id="test-mode" className="font-medium">{t("testMode.title")}</strong>
        <span className="ml-2 text-muted-foreground">{t("testMode.description", { providers: new Intl.ListFormat(i18n.language).format(names) })}</span>
      </p>
    </aside>
  );
}
