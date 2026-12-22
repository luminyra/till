import { cn } from "cn";

import { useTranslation } from "react-i18next";

import { figure } from "@/lib/money";

// Money is an amount with its currency's code, quieter, after it.
export function Money({ amount, currency, signed, className }: { amount: number; currency: string; signed?: boolean; className?: string }) {
  const { i18n } = useTranslation();
  return (
    <span className={cn("whitespace-nowrap tabular-nums", className)}>
      {signed && amount > 0 ? "+" : ""}
      {figure(amount, currency, i18n.resolvedLanguage)} <span className="text-xs font-normal text-muted-foreground">{currency}</span>
    </span>
  );
}
