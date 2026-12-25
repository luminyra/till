import { zodResolver } from "@hookform/resolvers/zod";
import { StatusPill } from "@luminyra/console/cells";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { FormField } from "@luminyra/console/form-field";
import { columns } from "@luminyra/console/lib/table";
import { RowMenu } from "@luminyra/console/row-menu";
import { Section } from "@luminyra/console/section";
import { TagInput } from "@luminyra/console/tag-input";
import { Button } from "@luminyra/console/ui/button";
import { Input } from "@luminyra/console/ui/input";
import { Switch } from "@luminyra/console/ui/switch";
import { Plus, Tag, Trash2 } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { FormDialog } from "@/components/form-dialog";
import { Money } from "@/components/money";
import { useMaySetUp } from "@/context/session";
import { api, appPath, type AppSettings, enc, type Pack } from "@/lib/api";
import { decimal, money, parseAmount } from "@/lib/money";
import { packBody, reprices } from "@/lib/offers";
import { amountIssue, currency, offerId } from "@/lib/schemas";

const path = (app: string, id: string) => appPath(app, `/packs/${enc(id)}`);

// Packs are the amounts of credit that the app sells at a fixed price.
export function Packs({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const [edited, setEdited] = useState<Pack | "new">();
  const [stopped, setStopped] = useState<Pack>();
  const col = columns<Pack>();
  const cols = col.columns([
    col.accessor("name", {
      header: t("packs.pack"),
      cell: ({ row: { original: p } }) => (
        <span className="flex min-w-0 flex-col">
          <span className="flex flex-wrap items-center gap-x-2 font-medium">{p.name || p.id}{!p.on_sale && <StatusPill tone="off">{t("plans.retired")}</StatusPill>}</span>
          <code className="text-xs break-all text-muted-foreground">{p.id}</code>
        </span>
      ),
    }),
    col.display({ id: "price", header: t("plans.price"), meta: { align: "right" }, cell: ({ row: { original: p } }) => <Money amount={p.prices[0].amount} currency={p.prices[0].currency} className="font-medium" /> }),
    col.display({ id: "credit", header: t("packs.credit"), meta: { align: "right" }, cell: ({ row: { original: p } }) => <Money amount={p.prices[0].credit} currency={p.prices[0].credit_currency} /> }),
    col.display({ id: "products", header: "App Store", cell: ({ row: { original: p } }) => <span className="flex flex-col text-xs">{p.prices[0].app_store_products.map((x) => <code key={x} className="break-all">{x}</code>)}</span> }),
    col.display({ id: "version", header: t("packs.version"), meta: { align: "right" }, cell: ({ row: { original: p } }) => <span className="text-muted-foreground">v{p.prices[0].version}</span> }),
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
                danger={{ label: t("plans.delete"), icon: <Trash2 />, confirm: t("packs.deleteConfirm", { name: p.name || p.id }), onSelect: () => api.del(path(a.id, p.id)) }}
              />
            ),
          }),
        ]
      : []),
  ]);
  return (
    <Section flush title={t("packs.title")} description={t("packs.hint")} action={may && <Button size="sm" variant="outline" onClick={() => setEdited("new")}><Plus />{t("packs.add")}</Button>}>
      <DataTable columns={cols} rowId={(p) => p.id} data={a.packs} empty={t("packs.empty")} />
      {edited && <PackDialog app={a} pack={edited === "new" ? undefined : edited} onClose={() => setEdited(undefined)} />}
      {stopped && (
        <ConfirmDialog
          open
          tone={stopped.on_sale ? "danger" : "default"}
          onOpenChange={(open) => !open && setStopped(undefined)}
          title={t(stopped.on_sale ? "plans.retireTitle" : "plans.offerTitle", { name: stopped.name || stopped.id })}
          description={t(stopped.on_sale ? "packs.retireConfirm" : "packs.offerConfirm")}
          confirmLabel={t(stopped.on_sale ? "plans.retire" : "plans.offer")}
          onConfirm={() => api.put(path(a.id, stopped.id), { ...packBody(stopped), on_sale: !stopped.on_sale })}
        />
      )}
    </Section>
  );
}

const schema = z
  .object({ id: offerId, name: z.string().trim().max(200), amount: z.string(), currency, credit: z.string(), credit_currency: currency, app_store_products: z.array(z.string()), user_selectable: z.boolean() })
  .superRefine((v, ctx) => {
    const price = amountIssue(v.amount, v.currency, 99_999_999);
    if (price) ctx.addIssue({ code: "custom", path: ["amount"], message: price });
    const credit = amountIssue(v.credit, v.credit_currency, 1_000_000_000);
    if (credit) ctx.addIssue({ code: "custom", path: ["credit"], message: credit });
  })
  .transform((v) => ({ ...v, amount: parseAmount(v.amount, v.currency)!, credit: parseAmount(v.credit, v.credit_currency)! }));

function PackDialog({ app: a, pack: p, onClose }: { app: AppSettings; pack?: Pack; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const now = p?.prices[0];
  const form = useForm({
    resolver: zodResolver(schema),
    defaultValues: {
      id: p?.id ?? "", name: p?.name ?? "", amount: now ? decimal(now.amount, now.currency) : "", currency: now?.currency ?? "", credit: now ? decimal(now.credit, now.credit_currency) : "",
      credit_currency: now?.credit_currency ?? "", app_store_products: now?.app_store_products ?? [], user_selectable: p?.user_selectable ?? false,
    },
  });
  return (
    <FormDialog
      form={form}
      open
      onOpenChange={(open) => !open && onClose()}
      title={p ? t("plans.editTitle", { name: p.name || p.id }) : t("packs.add")}
      description={t(p ? "packs.editHint" : "packs.addHint")}
      submitLabel={t("common.continue")}
      review={(v) => {
        const offer = { price: money(v.amount, v.currency, i18n.resolvedLanguage), credit: money(v.credit, v.credit_currency, i18n.resolvedLanguage) };
        const again = p && reprices(packBody(p), { ...packBody(p), ...v }, ["amount", "currency", "credit", "credit_currency", "app_store_products"]);
        return { text: t(!p ? "packs.addReview" : again ? "packs.repriceReview" : "packs.editReview", offer), confirmLabel: t(p ? "plans.save" : "packs.add") };
      }}
      done={t("common.saved")}
      onSubmit={({ id, ...v }) => api.put(path(a.id, id), { on_sale: p?.on_sale ?? true, revision: p?.revision ?? 0, ...v })}
    >
      <FormField control={form.control} name="id" label={t("packs.id")} description={p ? undefined : t("plans.idHint")}>
        {(field) => <Input {...field} disabled={!!p} spellCheck={false} autoComplete="off" className="font-mono" placeholder="points-100" />}
      </FormField>
      <FormField control={form.control} name="name" label={t("plans.name")}>
        {(field) => <Input {...field} autoComplete="off" />}
      </FormField>
      {([["amount", "currency", "plans.price", "common.currency"], ["credit", "credit_currency", "packs.credit", "packs.creditCurrency"]] as const).map(([n, c, label, unit]) => (
        <div key={n} className="grid gap-5 sm:grid-cols-2">
          <FormField control={form.control} name={n} label={t(label)}>
            {(field) => <Input {...field} inputMode="decimal" autoComplete="off" className="tabular-nums" />}
          </FormField>
          <FormField control={form.control} name={c} label={t(unit)}>
            {(field) => <Input {...field} maxLength={3} spellCheck={false} autoComplete="off" className="uppercase" placeholder={c === "currency" ? "USD" : "PTS"} />}
          </FormField>
        </div>
      ))}
      <FormField control={form.control} name="app_store_products" label={t("plans.products")} description={t("packs.productsHint")}>
        {(field) => <TagInput id={field.id} aria-invalid={field["aria-invalid"]} aria-describedby={field["aria-describedby"]} value={field.value} onChange={field.onChange} mono placeholder="points.100" />}
      </FormField>
      <FormField control={form.control} name="user_selectable" label={t("packs.selectable")}>
        {(field) => <Switch id={field.id} className="w-8!" checked={field.value} onCheckedChange={field.onChange} />}
      </FormField>
    </FormDialog>
  );
}
