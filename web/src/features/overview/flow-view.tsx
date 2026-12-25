import { AppMark } from "@luminyra/console/app-mark";
import { EntityIcon } from "@luminyra/console/entity-icon";
import { Facts } from "@luminyra/console/facts";
import { FlowGraph, FlowKey, type FlowLink, type FlowNode, type FlowTone } from "@luminyra/console/flow-graph";
import { Button } from "@luminyra/console/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@luminyra/console/ui/table";
import { Link } from "@tanstack/react-router";
import { cn } from "cn";
import { ArrowRight, CircleAlert, CircleCheck, CircleSlash, Clock, type LucideIcon, Scale, TriangleAlert, Undo2 } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { providerColor, ProviderTile } from "@/components/marks";
import { Money } from "@/components/money";
import { useApps } from "@/hooks/use-apps";
import { useLabel } from "@/hooks/use-label";
import type { Payment } from "@/lib/api";
import { type Band, graph, isFailing, type Place, type Result, resultOf } from "@/lib/flow";
import { figure } from "@/lib/money";
import { percent } from "@/lib/format";

const looks: Record<Result, { icon: LucideIcon; tone: FlowTone; text: string }> = {
  paid: { icon: CircleCheck, tone: "ok", text: "text-success" },
  refunded: { icon: Undo2, tone: "off", text: "" },
  disputed: { icon: Scale, tone: "bad", text: "text-destructive" },
  failed: { icon: CircleAlert, tone: "bad", text: "text-destructive" },
  canceled: { icon: CircleSlash, tone: "off", text: "" },
  open: { icon: Clock, tone: "warn", text: "text-warning" },
};
const titles = ["app", "provider", "result"] as const;

// FlowView draws where payments went: from the app through the provider to
// what became of each. Bands are as wide as the number of payments and wear
// the provider's color; those where a tenth failed wear the alert's.
export function FlowView({ payments, range, onSee }: { payments: Payment[]; range: { from: string; to: string }; onSee: (title: string, payments: Payment[]) => void }) {
  const { t } = useTranslation();
  const label = useLabel();
  const app = useApps();
  const { places, bands } = useMemo(() => graph(payments), [payments]);
  const at = new Map(places.map((p) => [p.id, p]));
  const name = (p: Place) => (p.column === 0 ? app(p.key).name : label(p.column === 1 ? "providers" : "results", p.key));
  const share = (n: number) => percent(n, payments.length);

  const nodes = places.map((p): FlowNode => {
    const look = p.column === 2 ? looks[p.key as Result] : undefined;
    const tone = look?.tone ?? (isFailing(p) ? "bad" : "ok");
    return {
      id: p.id,
      column: p.column,
      label: name(p),
      sub: t("flow.payments", { count: p.count }),
      icon: <PlaceIcon place={p} />,
      tone,
      state: tone === "ok" ? undefined : look ? t("flow.payments", { count: p.count }) : t("flow.failedShare", { share: percent(p.failed, p.count) }),
      value: share(p.count),
    };
  });
  const links = bands.map((b): FlowLink => ({
    from: b.from,
    to: b.to,
    value: b.count,
    tone: isFailing(b) ? "bad" : "ok",
    color: providerColor(b.provider),
    tip: (
      <>
        <span className="font-medium tabular-nums">{t("flow.payments", { count: b.count })}</span>
        {b.failed > 0 && <span className="text-destructive tabular-nums">{t("flow.failedShare", { share: percent(b.failed, b.count) })}</span>}
      </>
    ),
  }));
  return (
    <FlowGraph
      label={t("flow.summary", { count: payments.length })}
      columns={titles.map((c) => ({ title: t(`flow.columns.${c}`) }))}
      nodes={nodes}
      links={links}
      toolbar
      filters={[{ id: "broken", label: t("flow.problems"), icon: <TriangleAlert />, test: (n) => n.tone === "bad" }]}
      table={(kept) => <FlowTable bands={bands.filter((b) => kept.has(b.from) && kept.has(b.to))} at={at} name={name} />}
      detail={(n) => {
        const p = at.get(n.id)!;
        return <Detail place={p} share={share(p.count)} range={range} onSee={() => onSee(name(p), payments.filter((x) => resultOf(x) === p.key))} />;
      }}
      legend={
        <>
          <FlowKey color="var(--chart-1)" width={5}>{t("flow.width")}</FlowKey>
          <FlowKey color="var(--destructive)" dashed>{t("flow.broken")}</FlowKey>
        </>
      }
    />
  );
}

function PlaceIcon({ place: p }: { place: Place }) {
  const app = useApps();
  if (p.column === 0) return <AppMark {...app(p.key)} size="sm" beside className="rounded-md" />;
  if (p.column === 1) return <ProviderTile provider={p.key} />;
  const { icon: Icon, text } = looks[p.key as Result];
  return <EntityIcon kind="result" mark={<Icon className={text} />} />;
}

// Detail is a place's figures, its amounts in each currency apart, and the way
// to the payments it counts.
function Detail({ place: p, share, range, onSee }: { place: Place; share: string; range: { from: string; to: string }; onSee: () => void }) {
  const { t, i18n } = useTranslation();
  return (
    <>
      <Facts
        align="end"
        items={[
          [t("nav.pages.payments"), <span key="n" className="tabular-nums">{p.count}</span>],
          [t("flow.ofAll"), <span key="share" className="tabular-nums">{share}</span>],
          p.column < 2 && [t("results.failed"), <span key="failed" className={cn("tabular-nums", isFailing(p) && "font-medium text-destructive")}>{`${p.failed}, ${percent(p.failed, p.count)}`}</span>],
          [
            t("common.amount"),
            <span key="amounts" className="flex flex-col items-end">
              {[...p.amounts].map(([currency, amount]) => <Money key={currency} amount={amount} currency={currency} />)}
            </span>,
          ],
        ]}
      />
      {p.column === 2 ? (
        <Button size="sm" variant="outline" className="justify-between" onClick={onSee}>
          {t("flow.see")}
          <ArrowRight />
        </Button>
      ) : (
        <Button size="sm" variant="outline" className="justify-between" nativeButton={false} aria-label={`${t("flow.see")} ${figure(p.count, "PTS", i18n.resolvedLanguage)}`} render={<Link to="/payments" search={{ ...(p.column === 0 ? { app: p.key } : { provider: p.key }), ...range }} />}>
          {t("flow.see")}
          <ArrowRight />
        </Button>
      )}
    </>
  );
}

// FlowTable is the flow as rows, for narrow screens and for who prefers them.
function FlowTable({ bands, at, name }: { bands: Band[]; at: Map<string, Place>; name: (p: Place) => string }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-4 py-4">
      {[1, 2].map((column) => {
        const title = t("flow.fromTo", { from: t(`flow.columns.${titles[column - 1]}`), to: t(`flow.columns.${titles[column]}`) });
        return (
          <section key={column} aria-label={title}>
            <h3 className="mb-1 px-4 text-xs font-medium text-muted-foreground sm:px-5">{title}</h3>
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="pl-4 sm:pl-5">{t("flow.way")}</TableHead>
                  <TableHead className="text-right">{t("nav.pages.payments")}</TableHead>
                  <TableHead className="pr-4 text-right sm:pr-5">{t("results.failed")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {bands.filter((b) => at.get(b.to)!.column === column).sort((a, b) => b.count - a.count).map((b) => {
                  const [from, to] = [at.get(b.from)!, at.get(b.to)!];
                  return (
                    <TableRow key={`${b.from} ${b.to}`}>
                      <TableCell className="w-full max-w-0 pl-4 sm:pl-5">
                        <span className="flex min-w-0 items-center gap-2 max-sm:flex-col max-sm:items-start max-sm:gap-1">
                          <span className="flex max-w-full min-w-0 items-center gap-2"><PlaceIcon place={from} /><span className="truncate">{name(from)}</span></span>
                          <ArrowRight className="size-4 shrink-0 text-muted-foreground max-sm:hidden" aria-hidden="true" />
                          <span className="sr-only">{t("flow.to")} </span>
                          <span className="flex max-w-full min-w-0 items-center gap-2 text-muted-foreground max-sm:pl-4"><PlaceIcon place={to} /><span className="truncate">{name(to)}</span></span>
                        </span>
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{b.count}</TableCell>
                      <TableCell className={cn("pr-4 text-right tabular-nums sm:pr-5", isFailing(b) ? "font-medium text-destructive" : "text-muted-foreground")}>{percent(b.failed, b.count)}</TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </section>
        );
      })}
    </div>
  );
}
