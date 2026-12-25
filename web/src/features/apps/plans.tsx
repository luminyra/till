import { zodResolver } from "@hookform/resolvers/zod";
import { StatusPill } from "@luminyra/console/cells";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { FormField } from "@luminyra/console/form-field";
import { columns } from "@luminyra/console/lib/table";
import { RowMenu } from "@luminyra/console/row-menu";
import { Section } from "@luminyra/console/section";
import { TagInput } from "@luminyra/console/tag-input";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { Spinner } from "@luminyra/console/ui/spinner";
import { Switch } from "@luminyra/console/ui/switch";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink, Plus, RefreshCw, Tag, Trash2 } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { FormDialog } from "@/components/form-dialog";
import { Money } from "@/components/money";
import { useMaySetUp } from "@/context/session";
import { api, appPath, type AppSettings, enc, type Plan, type PriceCheck } from "@/lib/api";
import { dayName } from "@/lib/format";
import { money } from "@/lib/money";
import { dashboard, planBody, reprices } from "@/lib/offers";
import { priceChecksQuery, providersQuery } from "@/lib/queries";
import { offerId } from "@/lib/schemas";

const path = (app: string, id: string) => appPath(app, `/plans/${enc(id)}`);

// Plans are what the app's customers subscribe to: the price in force, what it
// is at Stripe and in the App Store, and the prices before, which some
// subscriptions still have.
export function Plans({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const live = !!useQuery(providersQuery).data?.find((p) => p.provider === "stripe")?.account?.live;
  const checks = useQuery(priceChecksQuery(a.id));
  const [edited, setEdited] = useState<Plan | "new">();
  const [stopped, setStopped] = useState<Plan>();
  const every = useEvery();
  const col = columns<Plan>();
  const cols = col.columns([
    col.accessor("name", {
      header: t("plans.plan"),
      cell: ({ row: { original: p } }) => (
        <span className="flex min-w-0 flex-col">
          <span className="flex flex-wrap items-center gap-x-2 font-medium">{p.name || p.id}{!p.on_sale && <StatusPill tone="off">{t("plans.retired")}</StatusPill>}</span>
          <code className="text-xs break-all text-muted-foreground">{p.id}</code>
        </span>
      ),
    }),
    col.display({
      id: "price",
      header: t("plans.price"),
      cell: ({ row: { original: p } }) => {
        const now = p.prices[0];
        const old = p.prices.slice(1).filter((x) => x.subscriptions > 0 && x.stripe_price !== now.stripe_price);
        return (
          <span className="flex flex-col gap-0.5">
            {now.stripe_price ? <span><Money amount={now.amount} currency={now.currency} className="font-medium" /> <span className="text-xs text-muted-foreground">{every(now.interval, now.interval_count)}</span></span> : <span className="text-muted-foreground">{t("plans.applePrice")}</span>}
            {old.map((x) => <span key={x.version} className="text-xs text-muted-foreground">{t("plans.oldPrice", { count: x.subscriptions, price: money(x.amount, x.currency), until: dayName(x.create_time.slice(0, 10), true) })}</span>)}
          </span>
        );
      },
    }),
    col.display({
      id: "sold",
      header: t("plans.soldAs"),
      cell: ({ row: { original: p } }) => (
        <span className="flex flex-col gap-0.5 text-xs">
          {p.prices[0].stripe_price && (
            <span className="flex flex-wrap items-center gap-x-2">
              <a href={dashboard(p.prices[0].stripe_price, live)} target="_blank" rel="noreferrer" className="text-link inline-flex items-center gap-1 font-mono break-all">{p.prices[0].stripe_price}<ExternalLink className="size-3" aria-hidden="true" /></a>
              <Checked check={checks.data?.find((c) => c.plan === p.id)} />
            </span>
          )}
          {p.prices[0].app_store_products.map((x) => <span key={x} className="break-all"><span className="text-muted-foreground">App Store</span> <code>{x}</code></span>)}
        </span>
      ),
    }),
    col.display({ id: "subscriptions", header: t("plans.subscriptions"), meta: { align: "right" }, cell: ({ row: { original: p } }) => [...new Map(p.prices.map((x) => [x.stripe_price, x.subscriptions])).values()].reduce((n, x) => n + x, 0) }),
    ...(may
      ? [
          col.display({
            id: "actions",
            header: () => <span className="sr-only">{t("common.actions")}</span>,
            meta: { align: "right" },
            cell: ({ row: { original: p } }) => (
              <RowMenu
                name={p.name || p.id}
                onEdit={() => setEdited(p)}
                actions={[
                  { label: t(p.on_sale ? "plans.retire" : "plans.offer"), icon: <Tag />, onSelect: () => setStopped(p) },
                ]}
                danger={{ label: t("plans.delete"), icon: <Trash2 />, confirm: t("plans.deleteConfirm", { name: p.name || p.id }), onSelect: () => api.del(path(a.id, p.id)) }}
              />
            ),
          }),
        ]
      : []),
  ]);
  return (
    <Section
      flush
      title={t("plans.title")}
      description={t("plans.hint")}
      action={
        <>
          {a.plans.some((p) => p.prices[0].stripe_price) && (
            <Button size="sm" variant="ghost" disabled={checks.isFetching} onClick={() => void checks.refetch()}>
              {checks.isFetching ? <Spinner /> : <RefreshCw />}
              {t("plans.check")}
            </Button>
          )}
          {may && <Button size="sm" variant="outline" onClick={() => setEdited("new")}><Plus />{t("plans.add")}</Button>}
        </>
      }
    >
      <ErrorAlert error={checks.error} className="m-4 w-auto" />
      <DataTable columns={cols} rowId={(p) => p.id} data={a.plans} empty={t("plans.empty")} />
      {edited && <PlanDialog app={a} plan={edited === "new" ? undefined : edited} onClose={() => setEdited(undefined)} />}
      {stopped && (
        <ConfirmDialog
          open
          tone={stopped.on_sale ? "danger" : "default"}
          onOpenChange={(open) => !open && setStopped(undefined)}
          title={t(stopped.on_sale ? "plans.retireTitle" : "plans.offerTitle", { name: stopped.name || stopped.id })}
          description={t(stopped.on_sale ? "plans.retireConfirm" : "plans.offerConfirm")}
          confirmLabel={t(stopped.on_sale ? "plans.retire" : "plans.offer")}
          onConfirm={() => api.put(path(a.id, stopped.id), { ...planBody(stopped), on_sale: !stopped.on_sale })}
        />
      )}
    </Section>
  );
}

// useEvery says how often a price is charged.
function useEvery() {
  const { t, i18n } = useTranslation();
  return (interval: string, count: number) => (i18n.exists(`plans.every.${interval}`) ? (count === 1 ? t(`plans.every.${interval as "month"}`) : t(`plans.every.${interval as "month"}s`, { n: count })) : interval);
}

// Checked says how the price at Stripe compares with what till has.
function Checked({ check: c }: { check?: PriceCheck }) {
  const { t } = useTranslation();
  const every = useEvery();
  if (!c) return null;
  return (
    <span className="flex flex-wrap items-center gap-x-1.5">
      <StatusPill tone={c.state === "ok" ? "ok" : c.state === "unknown" ? "warn" : "bad"}>{t(`plans.checked.${c.state}`)}</StatusPill>
      {c.state === "differs" && <span>{t("plans.atStripe", { price: money(c.amount, c.currency), every: every(c.interval, c.interval_count) })}</span>}
    </span>
  );
}

const schema = z
  .object({ id: offerId, name: z.string().trim().max(200), stripe_price: z.string().trim(), app_store_products: z.array(z.string()), trial_days: z.coerce.number().int().min(0).max(730), user_selectable: z.boolean() })
  .refine((v) => v.stripe_price || v.app_store_products.length, { path: ["stripe_price"], error: () => "—" });

function PlanDialog({ app: a, plan: p, onClose }: { app: AppSettings; plan?: Plan; onClose: () => void }) {
  const { t } = useTranslation();
  const now = p?.prices[0];
  const form = useForm({
    resolver: zodResolver(schema),
    defaultValues: { id: p?.id ?? "", name: p?.name ?? "", stripe_price: now?.stripe_price ?? "", app_store_products: now?.app_store_products ?? [], trial_days: p?.trial_days ?? 0, user_selectable: p?.user_selectable ?? false },
  });
  return (
    <FormDialog
      form={form}
      open
      onOpenChange={(open) => !open && onClose()}
      title={p ? t("plans.editTitle", { name: p.name || p.id }) : t("plans.add")}
      description={t(p ? "plans.editHint" : "plans.addHint")}
      submitLabel={t("common.continue")}
      review={(v) => ({
        text: !p ? t("plans.addReview", { id: v.id }) : reprices(planBody(p), { ...planBody(p), ...v }, ["stripe_price"]) ? t("plans.repriceReview", { count: now?.subscriptions ?? 0 }) : t("plans.editReview"),
        confirmLabel: t(p ? "plans.save" : "plans.add"),
      })}
      done={t("common.saved")}
      onSubmit={({ id, ...v }) => api.put(path(a.id, id), { on_sale: p?.on_sale ?? true, revision: p?.revision ?? 0, ...v })}
    >
      <FormField control={form.control} name="id" label={t("plans.id")} description={p ? undefined : t("plans.idHint")}>
        {(field) => <Input {...field} disabled={!!p} spellCheck={false} autoComplete="off" className="font-mono" placeholder="pro-monthly" />}
      </FormField>
      <FormField control={form.control} name="name" label={t("plans.name")}>
        {(field) => <Input {...field} autoComplete="off" placeholder="Pro" />}
      </FormField>
      <FormField control={form.control} name="stripe_price" label={t("plans.stripePrice")} description={t("plans.stripePriceHint")}>
        {(field) => <Input {...field} spellCheck={false} autoComplete="off" className="font-mono" placeholder="price_…" />}
      </FormField>
      <FormField control={form.control} name="app_store_products" label={t("plans.products")} description={t("plans.productsHint")}>
        {(field) => <TagInput id={field.id} aria-invalid={field["aria-invalid"]} aria-describedby={field["aria-describedby"]} value={field.value} onChange={field.onChange} mono placeholder="pro.month" />}
      </FormField>
      <FormField control={form.control} name="trial_days" label={t("plans.trial")} description={t("plans.trialHint")}>
        {(field) => <Input {...field} value={String(field.value)} inputMode="numeric" className="tabular-nums sm:w-32" />}
      </FormField>
      <FormField control={form.control} name="user_selectable" label={t("plans.selectable")} description={t("plans.selectableHint")}>
        {(field) => <Switch id={field.id} className="w-8!" checked={field.value} onCheckedChange={field.onChange} />}
      </FormField>
    </FormDialog>
  );
}
