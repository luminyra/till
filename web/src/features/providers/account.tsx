import { Badge } from "@luminyra/console/ui/badge";
import { useTranslation } from "react-i18next";

import type { Provider } from "@/lib/api";

// Mode says whether real money moves through an account.
export function Mode({ account: a }: { account: NonNullable<Provider["account"]> }) {
  const { t } = useTranslation();
  if (a.live) return <Badge variant="success">{t("providerSettings.mode.live")}</Badge>;
  return <Badge variant="outline">{t(a.simulated ? "providerSettings.mode.simulated" : "providerSettings.mode.test")}</Badge>;
}

// Account is the merchant's account that a provider is set up with.
export function Account({ account: a }: { account: NonNullable<Provider["account"]> }) {
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
      {a.name && <span className="font-medium break-words">{a.name}</span>}
      <code className="min-w-0 text-xs break-all">{a.id}</code>
      <Mode account={a} />
    </span>
  );
}
