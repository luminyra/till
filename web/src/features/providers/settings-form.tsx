import { CheckList } from "@luminyra/console/check-list";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { Section } from "@luminyra/console/section";
import { SelectDropdown } from "@luminyra/console/select-dropdown";
import { Button } from "@luminyra/console/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@luminyra/console/ui/field";
import { Input } from "@luminyra/console/ui/input";
import { Switch } from "@luminyra/console/ui/switch";
import { Textarea } from "@luminyra/console/ui/textarea";
import { ChevronRight, KeyRound } from "lucide-react";
import { useId, useRef, useState } from "react";
import { Unsaved } from "@luminyra/console/unsaved";
import { useTranslation } from "react-i18next";

import { ApiError, api, type Provider, providerPath, type ProviderName } from "@/lib/api";
import { dirty, type Draft, draftOf, type Field as FormField, fieldsOf, isSecret, type Mistake, mistakes, moved, rolls, saveOf, stays } from "@/lib/provider-form";

// useSettingName names a setting of a provider in the console's language.
export function useSettingName(p: ProviderName) {
  const { t, i18n } = useTranslation();
  return (name: string) => {
    const key = [`setting.${p}.${name}`, `setting.common.${name}`].find((k) => i18n.exists(k));
    return key ? t(key as "setting.stripe.secret_key") : name;
  };
}

// SettingsForm sets a provider up or changes how it is. Secrets are written and
// never read: one that is saved shows how it ends, and stays until another is
// typed. Before anything is saved, till asks the provider whose account it is.
export function SettingsForm({ provider: p, readOnly }: { provider: Provider; readOnly: boolean }) {
  const { t } = useTranslation();
  const nameOf = useSettingName(p.provider);
  const [draft, setDraft] = useState(() => draftOf(p.provider, p));
  const [tried, setTried] = useState(false);
  const [asking, setAsking] = useState(false);
  const [refused, setRefused] = useState<ApiError>();
  const box = useRef<HTMLFormElement>(null);
  const wrong = mistakes(p.provider, draft, p);
  const changed = dirty(p.provider, draft, p);
  const set = (next: Draft) => { setDraft(next); setRefused(undefined); };
  const fields = fieldsOf(p.provider).filter((f) => !readOnly || p.settings[f.name] || p.secrets[f.name]);
  const render = (f: FormField) => (
    <Setting key={f.name} provider={p} field={f} label={nameOf(f.name)} draft={draft} set={set} readOnly={readOnly} mistake={tried || wrong[f.name] === "again" ? wrong[f.name] : undefined} refused={refused?.field === f.name ? refused.detail : undefined} />
  );
  const more = fields.filter((f) => f.more);
  const secretsTyped = fieldsOf(p.provider).filter((f) => isSecret(f) && draft.secrets[f.name]?.trim()).map((f) => nameOf(f.name));
  const save = async () => {
    try {
      await api.put(providerPath(p.provider), saveOf(p.provider, draft, p));
    } catch (e) {
      if (e instanceof ApiError) setRefused(e);
      throw e;
    }
  };
  return (
    <Section title={t("providerForm.title")} description={t(readOnly ? "providerForm.readOnly" : "providerForm.hint")}>
      <Unsaved dirty={changed} />
      <form
        ref={box}
        noValidate
        className="flex flex-col gap-5"
        onSubmit={(e) => {
          e.preventDefault();
          setTried(true);
          if (Object.keys(wrong).length === 0) setAsking(true);
          else requestAnimationFrame(() => box.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus());
        }}
      >
        {fields.filter((f) => !f.more).map(render)}
        {more.length > 0 && (
          <details open={more.some((f) => draft.values[f.name] || refused?.field === f.name) || undefined} className="group/more">
            <summary className="flex w-fit cursor-pointer items-center gap-1 rounded-sm text-sm text-muted-foreground outline-ring hover:text-foreground focus-visible:outline-2 [&::-webkit-details-marker]:hidden">
              <ChevronRight className="size-4 transition-transform group-open/more:rotate-90" aria-hidden="true" />
              {t("providerForm.more")}
            </summary>
            <div className="mt-4 flex flex-col gap-5">{more.map(render)}</div>
          </details>
        )}
        {rolls(p.provider, draft, p) && <Overlap draft={draft} set={set} />}
        {p.settings.webhook_secret_old_until && <p className="text-sm text-muted-foreground">{t("providerForm.oldUntil", { time: new Date(p.settings.webhook_secret_old_until).toLocaleString() })}</p>}
        {!readOnly && (
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" disabled={!changed}>{t(p.set_up ? "providerForm.save" : "providerForm.first")}</Button>
            {changed && p.set_up && (
              <Button type="button" variant="ghost" onClick={() => { set(draftOf(p.provider, p)); setTried(false); }}>{t("providerForm.discard")}</Button>
            )}
          </div>
        )}
      </form>
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        tone={p.set_up && secretsTyped.length > 0 ? "danger" : "default"}
        title={t(p.set_up ? "providerForm.saveTitle" : "providerForm.firstTitle", { name: t(`providers.${p.provider}`) })}
        description={t(p.set_up ? "providerForm.saveConfirm" : "providerForm.firstConfirm", { payments: p.open?.payments ?? 0, subscriptions: p.open?.subscriptions ?? 0 })}
        confirmLabel={t(p.set_up ? "providerForm.check" : "providerForm.checkFirst")}
        done={t("providerForm.saved")}
        onConfirm={save}
      >
        {p.set_up && (
          <ul className="flex list-disc flex-col gap-1 pl-5 text-sm">
            {secretsTyped.length > 0 && <li>{t("providerForm.replaces", { secrets: secretsTyped.join(t("providerForm.comma")) })}</li>}
            {rolls(p.provider, draft, p) && <li>{draft.overlap ? t("providerForm.overlapNote", { count: draft.overlap }) : t("providerForm.overlapNone")}</li>}
            {moved(p.provider, draft, p) && <li>{t("providerForm.moved")}</li>}
          </ul>
        )}
      </ConfirmDialog>
    </Section>
  );
}

function Overlap({ draft, set }: { draft: Draft; set: (d: Draft) => void }) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <Field>
      <FieldLabel htmlFor={id}>{t("providerForm.overlap")}</FieldLabel>
      <SelectDropdown id={id} value={String(draft.overlap)} onChange={(v) => set({ ...draft, overlap: Number(v) })} items={[0, 1, 24, 72, 168].map((h) => ({ value: String(h), label: t(`overlap.${h as 0}`) }))} />
      <FieldDescription>{t("providerForm.overlapHint")}</FieldDescription>
    </Field>
  );
}

function Setting({ provider: p, field: f, label, draft, set, readOnly, mistake, refused }: { provider: Provider; field: FormField; label: string; draft: Draft; set: (d: Draft) => void; readOnly: boolean; mistake?: Mistake; refused?: string }) {
  const { t, i18n } = useTranslation();
  const id = useId();
  const hintKey = `settingHint.${p.provider}.${f.name}`;
  const hint = i18n.exists(hintKey) ? t(hintKey as "settingHint.stripe.secret_key") : "";
  const problem = mistake ? t(`providerForm.${mistake}`) : refused;
  const value = isSecret(f) ? (draft.secrets[f.name] ?? "") : (draft.values[f.name] ?? "");
  const change = (v: string) => set(isSecret(f) ? { ...draft, secrets: { ...draft.secrets, [f.name]: v } } : { ...draft, values: { ...draft.values, [f.name]: v } });
  const common = { id, disabled: readOnly, "aria-invalid": !!problem, "aria-describedby": [problem && `${id}-error`, hint && `${id}-hint`].filter(Boolean).join(" ") || undefined };
  const text = { ...common, spellCheck: false, autoComplete: "off", placeholder: readOnly ? undefined : f.example };
  if (f.kind === "switch") {
    return (
      <Field orientation="horizontal" className="justify-between">
        <span className="min-w-0">
          <FieldLabel htmlFor={id}>{label}</FieldLabel>
          {hint && <FieldDescription id={`${id}-hint`}>{hint}</FieldDescription>}
        </span>
        <Switch {...common} checked={value === "true"} onCheckedChange={(on) => change(on ? "true" : "")} />
      </Field>
    );
  }
  const control = () => {
    switch (f.kind) {
      case "flows": {
        const picked = value.split(",").map((x) => x.trim()).filter(Boolean);
        if (readOnly) return <span className="text-sm">{picked.map((x) => t(`payments.flows.${x as "alipay_page"}`)).join(t("providerForm.comma"))}</span>;
        return <CheckList value={picked} onChange={(v) => change(v.join(", "))} items={f.choices!.map((c) => ({ value: c, label: t(`payments.flows.${c as "alipay_page"}`), hint: c }))} />;
      }
      case "environment":
        return <SelectDropdown {...common} value={value || "production"} onChange={(v) => change(v === "production" && !p.settings[f.name] ? "" : v)} items={f.choices!.map((c) => ({ value: c, label: t(`environment.${c as "sandbox"}`) }))} />;
      case "lines":
      case "secretLines":
        return <Textarea {...text} rows={4} className="max-h-48 font-mono text-xs" value={value} onChange={(e) => change(e.target.value)} />;
      case "secret":
        return <Input {...text} type="password" autoComplete="new-password" value={value} onChange={(e) => change(e.target.value)} />;
      default:
        return <Input {...text} value={value} onChange={(e) => change(e.target.value)} />;
    }
  };
  const saved = isSecret(f) && p.secrets[f.name];
  return (
    <Field data-invalid={!!problem}>
      {f.kind === "flows" ? (
        <span className="text-sm font-medium">{label}</span>
      ) : (
        <FieldLabel htmlFor={id}>
          {label}
          {!f.required && !readOnly && f.kind !== "environment" && <span className="font-normal text-muted-foreground">{t("providerForm.optional")}</span>}
        </FieldLabel>
      )}
      {saved && (
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          <KeyRound className="size-4 shrink-0" aria-hidden="true" />
          {t(stays(p.provider, draft, p, f.name) || readOnly ? "providerForm.kept" : "providerForm.replaced", { hint: saved })}
        </p>
      )}
      {!(readOnly && saved) && control()}
      {problem && <FieldError id={`${id}-error`}>{problem}</FieldError>}
      {hint && <FieldDescription id={`${id}-hint`}>{hint}</FieldDescription>}
    </Field>
  );
}

