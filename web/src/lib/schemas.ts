import { z } from "zod";

import { money, parseAmount } from "./money.ts";
import { i18n } from "./text.ts";

// Form fields hold text as typed; these schemas check it and turn it into
// the values the API takes. Their messages follow the console's language.

// reason is why an operator does something, for the audit log.
export const reason = z
  .string()
  .trim()
  .min(1, { error: () => i18n.t("forms.reason") })
  .max(500, { error: () => i18n.t("forms.tooLong", { max: 500 }) });

// customer is the ID an app knows a customer by.
export const customer = z
  .string()
  .trim()
  .min(1, { error: () => i18n.t("forms.required") })
  .max(128, { error: () => i18n.t("forms.tooLong", { max: 128 }) });

// currency is three letters, in any case; an app's own credit counts.
export const currency = z
  .string()
  .trim()
  .regex(/^[A-Za-z]{3}$/, { error: () => i18n.t("forms.currency") })
  .transform((v) => v.toUpperCase());

// amountIssue says what is wrong with a typed amount of a currency, which
// may be at most max, or null.
export function amountIssue(text: string, currency: string, max: number): string | null {
  const n = parseAmount(text, currency);
  if (n === null) return i18n.t("forms.amount", { currency });
  if (n <= 0) return i18n.t("forms.positive");
  return n > max ? i18n.t("forms.atMost", { max: money(max, currency, i18n.language) }) : null;
}

// day is a day of the calendar as YYYY-MM-DD, or empty.
export const day = z
  .string()
  .regex(/^(\d{4}-\d{2}-\d{2})?$/, { error: () => i18n.t("forms.day") });

// offerId names a plan or a pack, for good.
export const offerId = z
  .string()
  .trim()
  .regex(/^[A-Za-z0-9._-]{1,64}$/, { error: () => i18n.t("forms.offerId") });

// wardKey is a secret key of an app at ward that only reads.
export const wardKey = z
  .string()
  .trim()
  .regex(/^rk_[!-~]{1,253}$/, { error: () => i18n.t("forms.wardKey") });
