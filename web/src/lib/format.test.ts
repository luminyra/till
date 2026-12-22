import assert from "node:assert/strict";
import { test } from "node:test";

import { dayName, relative, time, when } from "./format.ts";

test("moments are written briefly, and a missing one as a dash", () => {
  const now = new Date("2026-03-01T12:00:00Z");
  assert.equal(time(undefined), "—");
  assert.equal(when(""), "—");
  assert.equal(when("nonsense"), "nonsense");
  assert.ok(!when("2026-03-01T11:59:00Z", now).includes("2026"));
  assert.ok(when("2024-03-01T11:59:00Z", now).includes("2024"));
});

test("relative picks the unit", () => {
  const now = Date.parse("2026-03-01T12:00:00Z");
  assert.match(relative("2026-03-01T11:59:30Z", now), /30/);
  assert.match(relative("2026-03-01T09:00:00Z", now), /3/);
  assert.match(relative("2026-02-19T12:00:00Z", now), /10/);
});

test("a day is written as that day in every time zone", () => {
  assert.match(dayName("2026-12-03"), /3/);
  assert.ok(dayName("2026-12-03", true).includes("2026"));
  assert.equal(dayName("nonsense"), "nonsense");
});
