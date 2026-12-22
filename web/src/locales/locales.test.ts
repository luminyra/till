import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const load = (lang: string) => JSON.parse(readFileSync(new URL(`./${lang}.json`, import.meta.url), "utf8"));

// keys lists a catalog's keys, a plural's forms as one key: Chinese has
// only the "other" form where English has "one" and "other".
function keys(catalog: Record<string, unknown>, prefix = ""): Set<string> {
  const out = new Set<string>();
  for (const [k, v] of Object.entries(catalog)) {
    const key = prefix + k.replace(/_(one|other)$/, "");
    if (v && typeof v === "object") for (const sub of keys(v as Record<string, unknown>, `${key}.`)) out.add(sub);
    else out.add(key);
  }
  return out;
}

test("every string is in both languages", () => {
  const en = keys(load("en"));
  const zh = keys(load("zh"));
  assert.deepEqual(
    [...en].filter((k) => !zh.has(k)),
    [],
    "missing in zh.json",
  );
  assert.deepEqual(
    [...zh].filter((k) => !en.has(k)),
    [],
    "missing in en.json",
  );
});

test("translations keep their placeholders", () => {
  const flat = (catalog: Record<string, unknown>, prefix = ""): [string, string][] =>
    Object.entries(catalog).flatMap(([k, v]) => (v && typeof v === "object" ? flat(v as Record<string, unknown>, `${prefix}${k}.`) : [[prefix + k.replace(/_(one|other)$/, ""), String(v)] as [string, string]]));
  const zh = new Map(flat(load("zh")));
  const vars = (s: string) => [...s.matchAll(/\{\{(\w+)\}\}/g)].map((m) => m[1]).sort();
  for (const [k, v] of flat(load("en"))) {
    const other = zh.get(k);
    if (other === undefined) continue;
    for (const name of vars(v)) assert.ok(vars(other).includes(name) || name === "count", `${k} lacks {{${name}}} in zh.json`);
  }
});
