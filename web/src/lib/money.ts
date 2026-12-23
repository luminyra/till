// Amounts are whole numbers in a currency's smallest unit, as Stripe has
// them: cents, or yen, which has no smaller one. They are written and read
// as decimals without going through binary fractions.

// The exceptions to two decimals, from https://docs.stripe.com/currencies.
// ISK and UGX have none in practice, but Stripe has them with two, and so
// they are not here.
// bell writes the amounts in customers' notices from the same lists, in its
// internal/port/till/till.go. Change both.
const none = new Set(["BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF"]);
const three = new Set(["BHD", "JOD", "KWD", "OMR", "TND"]);

// STD is withdrawn, so browsers do not list it, but Stripe still takes it.
const real = new Set([...Intl.supportedValuesOf("currency"), "STD"]);

// digits is how many decimals a currency's amounts have. An app's own
// credit, such as points in PTS, is no currency and counts in whole units.
export function digits(currency: string): number {
  const c = currency.toUpperCase();
  if (none.has(c) || !real.has(c)) return 0;
  return three.has(c) ? 3 : 2;
}

// decimal writes an amount plainly, as a form's field holds it: 12.50.
export function decimal(amount: number, currency: string): string {
  const d = digits(currency);
  const s = String(Math.abs(amount)).padStart(d + 1, "0");
  const text = d === 0 ? s : `${s.slice(0, -d)}.${s.slice(-d)}`;
  return amount < 0 ? `-${text}` : text;
}

// figure writes an amount for reading, without its currency: 1,234.50.
export function figure(amount: number, currency: string, locale?: string): string {
  const [whole, fraction] = decimal(Math.abs(amount), currency).split(".");
  const point = new Intl.NumberFormat(locale).formatToParts(1.5).find((p) => p.type === "decimal")?.value ?? ".";
  return (amount < 0 ? "−" : "") + new Intl.NumberFormat(locale).format(BigInt(whole)) + (fraction ? point + fraction : "");
}

// money writes an amount and its currency. The code is spelled out, as
// "$" stands for several of the currencies one till may take.
export function money(amount: number, currency: string, locale?: string): string {
  return `${figure(amount, currency, locale)} ${currency}`;
}

// parseAmount reads a typed decimal as an amount, or as null when it is not
// one of the currency: letters, a sign, or more decimals than it has.
export function parseAmount(text: string, currency: string): number | null {
  const m = /^(\d+)(?:\.(\d+))?$/.exec(text.trim());
  if (!m) return null;
  const d = digits(currency);
  const fraction = m[2] ?? "";
  if (fraction.length > d) return null;
  const n = Number(m[1] + fraction.padEnd(d, "0"));
  return Number.isSafeInteger(n) ? n : null;
}

// compact writes an amount for a chart's axis: 1.2K.
export function compact(amount: number, currency: string, locale?: string): string {
  return new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(amount / 10 ** digits(currency));
}
