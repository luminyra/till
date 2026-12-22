import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { accents, defaultAccent, readAccent } from "./accent.ts";

test("a picked color is kept", () => {
  assert.equal(readAccent(null), "blue");
  assert.equal(readAccent("violet"), "violet");
  assert.equal(readAccent("nonsense"), "blue");
});

test("every color but the default is a preset of styles.css with a swatch", () => {
  const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
  for (const a of accents) {
    assert.ok(css.includes(`[data-swatch="${a}"]`), a);
    if (a !== defaultAccent) assert.ok(css.includes(`:root[data-accent="${a}"]`), a);
  }
});
