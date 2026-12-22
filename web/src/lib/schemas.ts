import i18next from "i18next";
import { z } from "zod";

import { money, parseAmount } from "./money.ts";

// Form fields hold text as typed; these schemas check it and turn it into
// the values the API takes. Their messages follow the console's language.

// reason is why an operator does something, for the audit log.
export const reason = z
  .string()
  .trim()
  .min(1, { error: () => i18next.t("forms.reason") })
  .max(500, { error: () => i18next.t("forms.tooLong", { max: 500 }) });

// customer is the ID an app knows a customer by.
export const customer = z
  .string()
  .trim()
  .min(1, { error: () => i18next.t("forms.required") })
  .max(128, { error: () => i18next.t("forms.tooLong", { max: 128 }) });

// currency is three letters, in any case; an app's own credit counts.
export const currency = z
  .string()
  .trim()
  .regex(/^[A-Za-z]{3}$/, { error: () => i18next.t("forms.currency") })
  .transform((v) => v.toUpperCase());

// amountIssue says what is wrong with a typed amount of a currency, which
// may be at most max, or null.
export function amountIssue(text: string, currency: string, max: number): string | null {
  const n = parseAmount(text, currency);
  if (n === null) return i18next.t("forms.amount", { currency });
  if (n <= 0) return i18next.t("forms.positive");
  return n > max ? i18next.t("forms.atMost", { max: money(max, currency, i18next.language) }) : null;
}

// day is a day of the calendar as YYYY-MM-DD, or empty.
export const day = z
  .string()
  .regex(/^(\d{4}-\d{2}-\d{2})?$/, { error: () => i18next.t("forms.day") });
