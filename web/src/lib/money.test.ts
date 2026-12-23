import assert from "node:assert/strict";
import { test } from "node:test";

import { decimal, digits, figure, money, parseAmount } from "./money.ts";

test("digits follows Stripe's table, and an app's own credit has none", () => {
  for (const [currency, want] of [["USD", 2], ["usd", 2], ["CNY", 2], ["JPY", 0], ["KRW", 0], ["ISK", 2], ["UGX", 2], ["KWD", 3], ["PTS", 0]] as const) assert.equal(digits(currency), want, currency);
});

// What Stripe takes with two decimals, from the list of
// https://docs.stripe.com/currencies#presentment-currencies.
const two =
  "AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BMD BND BOB BRL BSD BWP BYN BZD CAD CDF CHF CNY COP CRC CVE CZK " +
  "DKK DOP DZD EGP ETB EUR FJD FKP GBP GEL GIP GMD GTQ GYD HKD HNL HTG HUF IDR ILS INR ISK JMD KES KGS KHR KYD KZT LAK " +
  "LBP LKR LRD LSL MAD MDL MKD MMK MNT MOP MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR NZD PAB PEN PGK PHP PKR PLN QAR " +
  "RON RSD RUB SAR SBD SCR SEK SGD SHP SLE SOS SRD STD SZL THB TJS TOP TRY TTD TWD TZS UAH UGX USD UYU UZS WST XCD XCG " +
  "YER ZAR ZMW";

test("every currency that Stripe takes with two decimals is known", () => {
  for (const currency of two.split(" ")) assert.equal(digits(currency), 2, currency);
});

test("amounts are written with their currency's decimals", () => {
  assert.equal(decimal(5, "USD"), "0.05");
  assert.equal(decimal(-1250, "USD"), "-12.50");
  assert.equal(decimal(1250, "JPY"), "1250");
  assert.equal(decimal(1250, "KWD"), "1.250");
  assert.equal(money(123456, "USD", "en"), "1,234.56 USD");
  assert.equal(figure(-5, "USD", "en"), "−0.05");
  assert.equal(figure(123456, "EUR", "de"), "1.234,56");
  assert.equal(money(9007199254740991, "USD", "en"), "90,071,992,547,409.91 USD");
});

test("typed amounts are read exactly", () => {
  assert.equal(parseAmount("0.29", "USD"), 29);
  assert.equal(parseAmount("1.1", "USD"), 110);
  assert.equal(parseAmount(" 1234.56 ", "USD"), 123456);
  assert.equal(parseAmount("100", "JPY"), 100);
  assert.equal(parseAmount("4.35", "USD"), 435);
  assert.equal(parseAmount("1.234", "KWD"), 1234);
});

test("what is not an amount of the currency is refused", () => {
  for (const text of ["", "1.", ".5", "-1", "+1", "1,000", "1e3", "abc", "1.005", "0x10", "99999999999999999"]) assert.equal(parseAmount(text, "USD"), null, text);
  assert.equal(parseAmount("1.5", "JPY"), null);
  assert.equal(parseAmount("1.5", "PTS"), null);
});

test("what is written is read back", () => {
  for (const currency of ["USD", "JPY", "KWD", "PTS"]) for (const n of [0, 1, 99, 100, 123456789]) assert.equal(parseAmount(decimal(n, currency), currency), n);
});
