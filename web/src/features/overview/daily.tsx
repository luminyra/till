import { type Row, TimeChart } from "@luminyra/console/charts/time-chart";
import { useTranslation } from "react-i18next";

import type { DaySum } from "@/lib/series";

// Daily is what was paid and refunded each day, in one currency. It draws with
// Recharts, and so is a chunk of its own that the page does not wait for.
export function Daily({ days, format }: { days: DaySum[]; format: (v: number) => string }) {
  const { t } = useTranslation();
  return (
    <TimeChart
      kind="bar"
      stacked={false}
      data={days.map((d): Row => ({ x: d.day, paid: d.paid, refunded: d.refunded }))}
      series={[{ key: "paid", label: t("overview.paid"), color: "var(--chart-solo)" }, { key: "refunded", label: t("overview.refundedDay"), color: "var(--chart-2)" }]}
      format={format}
      height={250}
      legend
      empty={t("overview.noVolume")}
    />
  );
}
