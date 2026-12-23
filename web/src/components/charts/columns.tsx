import { EmptyState } from "@luminyra/console/empty-state";
import { type ChartConfig, ChartContainer, ChartTooltip, ChartTooltipContent } from "@luminyra/console/ui/chart";
import { useTranslation } from "react-i18next";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";

export interface Column {
  label: string;
  value: number;
}

// Columns draws one series over time, a column a day, at a fixed height and
// in the brand color, with a tooltip per column.
export function Columns({ data, label, format, tick, height = 220 }: { data: Column[]; label: string; format: (v: number) => string; tick: (v: number) => string; height?: number }) {
  const { t } = useTranslation();
  if (!data.some((d) => d.value > 0)) return <EmptyState className="p-0" style={{ height }}>{t("overview.noVolume")}</EmptyState>;
  const config: ChartConfig = { value: { label, color: "var(--primary)" } };
  return (
    <ChartContainer config={config} className="aspect-auto w-full" style={{ height }} role="img" aria-label={label}>
      <BarChart data={data} margin={{ top: 4, right: 8, bottom: 0, left: 0 }} barCategoryGap="22%" accessibilityLayer>
        <CartesianGrid vertical={false} stroke="var(--border)" strokeOpacity={0.7} />
        <XAxis dataKey="label" tickLine={false} axisLine={{ stroke: "var(--border)" }} tickMargin={8} interval="preserveStartEnd" minTickGap={28} fontSize={11} />
        <YAxis tickLine={false} axisLine={false} width={48} allowDecimals={false} tickCount={4} tickFormatter={tick} />
        <ChartTooltip cursor={{ fill: "var(--muted)", stroke: "none", opacity: 0.6 }} isAnimationActive={false} content={<ChartTooltipContent hideIndicator valueFormatter={format} />} />
        <Bar dataKey="value" fill="var(--color-value)" radius={[4, 4, 0, 0]} maxBarSize={36} isAnimationActive={false} />
      </BarChart>
    </ChartContainer>
  );
}
