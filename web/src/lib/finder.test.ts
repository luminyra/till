import assert from "node:assert/strict";
import { test } from "node:test";

import { match } from "./finder.ts";

test("match keeps only what contains every word", () => {
  assert.equal(match("", "deep", ["openai", "openai 预设"]), 0);
  assert.ok(match("", "deep", ["deepseek", "deepseek 预设"]) > 0);
  assert.equal(match("", "ali", ["应用与项目", "applications"]), 0);
  assert.ok(match("", "ali", ["alice", "成员"]) > 0);
});

test("match ranks a title that starts with the query first", () => {
  const exact = match("", "gpt", ["gpt"]);
  const prefix = match("", "gpt", ["gpt-5"]);
  const word = match("", "sonnet", ["claude-sonnet-4-5"]);
  const inside = match("", "onnet", ["claude-sonnet-4-5"]);
  assert.ok(exact > prefix && prefix > word && word > inside);
});
