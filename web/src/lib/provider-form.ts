import type { Provider, ProviderName } from "./api.ts";

// What the console asks for to set a provider up. till knows the settings by
// the same names, and checks them; here is how they are asked for.

export type Kind = "text" | "lines" | "secret" | "secretLines" | "switch" | "environment" | "flows";

export interface Field {
  name: string;
  kind: Kind;
  // required is asked for before till is, and more is what few change.
  required?: boolean;
  more?: boolean;
  example?: string;
  choices?: string[];
}

export const providerNames: ProviderName[] = ["stripe", "alipay", "wechatpay", "appstore"];

const forms: Record<ProviderName, Field[]> = {
  stripe: [
    { name: "secret_key", kind: "secret", required: true, example: "sk_live_…" },
    { name: "webhook_secret", kind: "secret", required: true, example: "whsec_…" },
    { name: "api_version", kind: "text", more: true, example: "2026-11-17.clover" },
    { name: "base_url", kind: "text", more: true, example: "https://api.stripe.com" },
  ],
  alipay: [
    { name: "app_id", kind: "text", required: true, example: "2021…" },
    { name: "seller_id", kind: "text", example: "2088…" },
    { name: "private_key", kind: "secretLines", required: true },
    { name: "public_key", kind: "lines" },
    { name: "flows", kind: "flows", choices: ["alipay_page", "alipay_wap", "alipay_app"] },
    { name: "return_url", kind: "text", example: "https://shop.example.com/paid" },
    { name: "bills", kind: "switch" },
    { name: "app_cert", kind: "lines", more: true },
    { name: "alipay_cert", kind: "lines", more: true },
    { name: "root_cert", kind: "lines", more: true },
    { name: "gateway", kind: "text", more: true, example: "https://openapi.alipay.com/gateway.do" },
  ],
  wechatpay: [
    { name: "mch_id", kind: "text", required: true, example: "1900000001" },
    { name: "app_id", kind: "text", required: true, example: "wx…" },
    { name: "merchant_serial", kind: "text", required: true, example: "5157F09E…" },
    { name: "private_key", kind: "secretLines", required: true },
    { name: "apiv3_key", kind: "secret", required: true },
    { name: "public_key_id", kind: "text", example: "PUB_KEY_ID_…" },
    { name: "public_key", kind: "lines" },
    { name: "flows", kind: "flows", choices: ["wechat_native", "wechat_h5", "wechat_jsapi", "wechat_mini_program", "wechat_app"] },
    { name: "jsapi_app_id", kind: "text", example: "wx…" },
    { name: "mini_program_app_id", kind: "text", example: "wx…" },
    { name: "mobile_app_id", kind: "text", example: "wx…" },
    { name: "bills", kind: "switch" },
    { name: "platform_cert", kind: "lines", more: true },
    { name: "base_url", kind: "text", more: true, example: "https://api.mch.weixin.qq.com" },
  ],
  appstore: [
    { name: "issuer_id", kind: "text", required: true, example: "57246542-96fe-1a63-e053-0824d011072a" },
    { name: "key_id", kind: "text", required: true, example: "2X9R4HXF34" },
    { name: "private_key", kind: "secretLines", required: true },
    { name: "environment", kind: "environment", choices: ["production", "sandbox"] },
    { name: "ocsp_disabled", kind: "switch", more: true },
    { name: "base_url", kind: "text", more: true },
    { name: "root_cert", kind: "lines", more: true },
  ],
};

export const fieldsOf = (p: ProviderName): Field[] => forms[p];

export const isSecret = (f: Field) => f.kind === "secret" || f.kind === "secretLines";

// server is the setting that says where a provider's secrets go.
const server = (p: ProviderName) => (p === "alipay" ? "gateway" : "base_url");

export interface Draft {
  values: Record<string, string>;
  // secrets are those that were typed; one that is not stays as it is.
  secrets: Record<string, string>;
  // overlap is for how many hours the signing secret of now is still taken.
  overlap: number;
}

export function draftOf(p: ProviderName, saved: Provider): Draft {
  const values: Record<string, string> = {};
  for (const f of forms[p]) if (!isSecret(f)) values[f.name] = saved.settings[f.name] ?? "";
  return { values, secrets: {}, overlap: 24 };
}

const typed = (d: Draft, name: string) => (d.secrets[name] ?? "").trim();

// moved says that the secrets would go to another server, for which till wants
// them again.
export const moved = (p: ProviderName, d: Draft, saved: Provider) => saved.set_up && (d.values[server(p)] ?? "").trim() !== (saved.settings[server(p)] ?? "");

export const stays = (p: ProviderName, d: Draft, saved: Provider, name: string) => !!saved.secrets[name] && !typed(d, name) && !moved(p, d, saved);

export type Mistake = "required" | "again";

// mistakes are what till would refuse for certain, by setting.
export function mistakes(p: ProviderName, d: Draft, saved: Provider): Record<string, Mistake> {
  const out: Record<string, Mistake> = {};
  for (const f of forms[p]) {
    if (isSecret(f)) {
      if (typed(d, f.name) || stays(p, d, saved, f.name)) continue;
      if (saved.secrets[f.name]) out[f.name] = "again";
      else if (f.required) out[f.name] = "required";
    } else if (f.required && !d.values[f.name]?.trim()) out[f.name] = "required";
  }
  return out;
}

export const dirty = (p: ProviderName, d: Draft, saved: Provider) =>
  forms[p].some((f) => (isSecret(f) ? !!typed(d, f.name) : (d.values[f.name] ?? "").trim() !== (saved.settings[f.name] ?? "")));

// rolls says that the draft has a new signing secret in place of another.
export const rolls = (p: ProviderName, d: Draft, saved: Provider) => p === "stripe" && !!saved.secrets.webhook_secret && !!typed(d, "webhook_secret") && !moved(p, d, saved);

// saveOf is what till is sent.
export function saveOf(p: ProviderName, d: Draft, saved: Provider) {
  const settings: Record<string, string> = {};
  const secrets: Record<string, string> = {};
  const keep: string[] = [];
  for (const f of forms[p]) {
    if (!isSecret(f)) {
      const v = (d.values[f.name] ?? "").trim();
      if (v) settings[f.name] = v;
    } else if (typed(d, f.name)) secrets[f.name] = typed(d, f.name);
    else if (stays(p, d, saved, f.name)) keep.push(f.name);
  }
  return { revision: saved.revision, enabled: saved.set_up ? saved.enabled : true, settings, secrets, keep, overlap_hours: rolls(p, d, saved) ? d.overlap : 0 };
}
