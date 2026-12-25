import { CheckList } from "@luminyra/console/check-list";
import { TagInput } from "@luminyra/console/tag-input";
import { Field, FieldDescription, FieldLabel } from "@luminyra/console/ui/field";
import { Input } from "@luminyra/console/ui/input";
import { useQuery } from "@tanstack/react-query";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { useMaySetUp, useSession } from "@/context/session";
import { api, appPath, type AppChoices, type AppSettings, type ProviderName } from "@/lib/api";
import { choicesOf } from "@/lib/offers";
import { providersQuery } from "@/lib/queries";

import { Edited } from "./edited";

const save = (a: AppSettings, change: Partial<AppChoices>) => api.put(appPath(a.id), choicesOf(a, change));

// ProvidersRow picks whom the app may take new payments with.
export function ProvidersRow({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const known = useQuery(providersQuery).data ?? [];
  const on = known.filter((p) => p.set_up).map((p) => p.provider);
  // None named is every provider, also one that is set up later.
  return (
    <Edited key={`providers ${a.providers.join()}`} title={t("apps.providers")} description={t("apps.providersHint")} value={a.providers} onSave={(providers) => save(a, { providers })}>
      {(value, set) =>
        may ? (
          <CheckList
            value={value.length ? value : on}
            onChange={(v) => set(v.length === on.length ? [] : (v as ProviderName[]))}
            items={known.filter((p) => p.set_up).map((p) => ({ value: p.provider, label: t(`providers.${p.provider}`), hint: p.enabled ? undefined : t("apps.providerOff") }))}
          />
        ) : (
          <span className="text-sm">{value.length ? value.map((p) => t(`providers.${p}`)).join(" · ") : t("apps.everyProvider")}</span>
        )
      }
    </Edited>
  );
}

// TopUp says what the app's users may top up themselves.
export function TopUp({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const { me } = useSession();
  const id = useId();
  const value = { top_up_currencies: a.top_up_currencies, top_up_min: a.top_up_min, top_up_max: a.top_up_max };
  return (
    <Edited key={`top-up ${JSON.stringify(value)}`} title={t("apps.topUp")} description={t("apps.topUpHint")} value={value} onSave={(v) => save(a, v)}>
      {(v, set) => (
        <>
          <Field>
            <FieldLabel htmlFor={`${id}-currencies`}>{t("apps.topUpCurrencies")}</FieldLabel>
            <TagInput id={`${id}-currencies`} mono disabled={!may} value={v.top_up_currencies} onChange={(x) => set({ ...v, top_up_currencies: x.map((c) => c.toUpperCase()) })} placeholder="USD" suggestions={me.currencies.map((c) => ({ value: c }))} />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            {(["top_up_min", "top_up_max"] as const).map((k) => (
              <Field key={k}>
                <FieldLabel htmlFor={`${id}-${k}`}>{t(`apps.${k}`)}</FieldLabel>
                <Input id={`${id}-${k}`} inputMode="numeric" disabled={!may} className="tabular-nums" value={v[k] || ""} onChange={(e) => set({ ...v, [k]: Number(e.target.value.replace(/\D/g, "").slice(0, 12)) })} />
              </Field>
            ))}
          </div>
          <FieldDescription>{t("apps.topUpUnit")}</FieldDescription>
        </>
      )}
    </Edited>
  );
}

// InStore is the app in Apple's App Store.
export function InStore({ app: a }: { app: AppSettings }) {
  const { t } = useTranslation();
  const may = useMaySetUp();
  const id = useId();
  const value = { bundle_id: a.bundle_id, apple_id: a.apple_id, subscription_group: a.subscription_group };
  return (
    <Edited key={`store ${JSON.stringify(value)}`} title={t("apps.store")} description={t("apps.storeHint")} value={value} onSave={(v) => save(a, v)}>
      {(v, set) => (
        <>
          <Field>
            <FieldLabel htmlFor={`${id}-bundle`}>{t("apps.bundle")}</FieldLabel>
            <Input id={`${id}-bundle`} disabled={!may} spellCheck={false} autoComplete="off" placeholder="com.example.shop" value={v.bundle_id} onChange={(e) => set({ ...v, bundle_id: e.target.value.trim() })} />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field>
              <FieldLabel htmlFor={`${id}-apple`}>{t("apps.apple")}</FieldLabel>
              <Input id={`${id}-apple`} disabled={!may} inputMode="numeric" value={v.apple_id || ""} onChange={(e) => set({ ...v, apple_id: Number(e.target.value.replace(/\D/g, "").slice(0, 15)) })} />
            </Field>
            <Field>
              <FieldLabel htmlFor={`${id}-group`}>{t("apps.group")}</FieldLabel>
              <Input id={`${id}-group`} disabled={!may} inputMode="numeric" value={v.subscription_group} onChange={(e) => set({ ...v, subscription_group: e.target.value.trim() })} />
            </Field>
          </div>
        </>
      )}
    </Edited>
  );
}
