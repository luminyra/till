import assert from "node:assert/strict";
import { test } from "node:test";

import { between, span, yesterday } from "./days.ts";

test("span covers both days whole, in the browser's time zone", () => {
  const s = span("2026-12-01", "2026-12-01");
  assert.equal(s.from, new Date(2026, 11, 1).toISOString());
  assert.equal(s.to, new Date(2026, 11, 2).toISOString());
  assert.deepEqual(span("", undefined), { from: undefined, to: undefined });
  assert.deepEqual(span("yesterday", "2026-1-1"), { from: undefined, to: undefined });
});

test("between lists every day, over the end of a month", () => {
  assert.deepEqual(between("2026-02-27", "2026-03-01"), ["2026-02-27", "2026-02-28", "2026-03-01"]);
  assert.deepEqual(between("2026-03-02", "2026-03-01"), []);
});

test("yesterday is the day before in UTC", () => {
  assert.equal(yesterday(Date.parse("2026-03-01T00:00:01Z")), "2026-02-28");
});
