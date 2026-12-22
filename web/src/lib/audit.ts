import { money } from "./money.ts";

// summary writes the details of an audit event on a line: an amount with
// its currency, then the rest by name, without what is empty.
export function summary(details: Record<string, unknown>, locale?: string): string {
  const { amount, currency, ...rest } = details;
  const parts: string[] = [];
  if (typeof amount === "number" && typeof currency === "string") parts.push(money(amount, currency, locale));
  else Object.assign(rest, { amount, currency });
  for (const [k, v] of Object.entries(rest)) if (v !== undefined && v !== null && v !== "") parts.push(`${k}: ${typeof v === "object" ? JSON.stringify(v) : String(v)}`);
  return parts.join(", ");
}
