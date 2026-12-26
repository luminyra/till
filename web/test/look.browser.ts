/*
 * Builds the console and opens it on the made-up data of look/, under the
 * policy it is served with: every page in both languages and schemes, at three
 * widths, through axe; its other states; amounts as they are written; and a
 * walk by the keyboard.
 *
 *   pnpm exec playwright install chromium && pnpm test:browser
 */
import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, describe, test } from "node:test";
import { type Browser, type BrowserContextOptions, chromium, type Page } from "playwright";
import { build, preview, type PreviewServer } from "vite";

const axe = await readFile(createRequire(import.meta.url).resolve("axe-core/axe.min.js"), "utf8");
const payment = "pay_01kd4x7m0001q8r2v5w9z3";
const day = (n: number) => new Date(Date.now() - n * 86_400_000).toISOString().slice(0, 10);
const twice = "pay_01kd4x7m0777q8r2v5w9z3";
const pages = ["", `payments/${twice}`, "payments", "payments?currency=UGX", `payments/${payment}`, "subscriptions", "subscriptions/sub_01kd4x7m0001", "credit", "credit/01a2a202-8d43-7a49-bd6d-8588e016ad4d/customer-1054", "disputes", "reconciliation", `reconciliation/${day(1)}`, `reconciliation/${day(2)}`, "reconciliation/2026-01-01", "ledger", "ledger/stripe:USD", "audit", "settings", "settings?app=01a2a202-8d43-7a49-bd6d-8588e016ad4d", "settings?app=01a2a202-8d51-76f5-a2d8-edf9261bb394", "providers", "providers/stripe", "providers/wechatpay", "providers/appstore", "nowhere"];
const looks = [
  { locale: "en-US", colorScheme: "light", viewport: { width: 1440, height: 900 } },
  { locale: "zh-CN", colorScheme: "light", viewport: { width: 1024, height: 768 } },
  { locale: "zh-CN", colorScheme: "dark", viewport: { width: 390, height: 844 } },
  { locale: "en-US", colorScheme: "dark", viewport: { width: 1440, height: 900 } },
] satisfies BrowserContextOptions[];

let browser: Browser;
let server: PreviewServer;
let base: string;
let dist: string;
before(async () => {
  const configFile = path.join(import.meta.dirname, "../look/vite.config.ts");
  dist = await mkdtemp(path.join(tmpdir(), "till-look-"));
  const options = { configFile, logLevel: "error", build: { outDir: dist, emptyOutDir: true, reportCompressedSize: false } } as const;
  await build(options);
  [browser, server] = await Promise.all([chromium.launch(), preview({ ...options, preview: { port: 0 } })]);
  base = `http://127.0.0.1:${(server.httpServer.address() as { port: number }).port}`;
});
after(async () => {
  await browser.close();
  await server.close();
  await rm(dist, { recursive: true });
});

// open is a new browser at a page of the console, signed in, with what went wrong.
async function open(address: string, look: BrowserContextOptions = {}, state = "") {
  const context = await browser.newContext({ locale: "en-US", reducedMotion: "reduce", ...look });
  if (state) await context.addCookies([{ name: "look", value: state, url: base }]);
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("console", (m) => m.type() === "error" && !/status of [45]/.test(m.text()) && problems.push(m.text()));
  page.on("pageerror", (e) => problems.push(e.message));
  await page.addInitScript(() => sessionStorage.setItem("till.session", JSON.stringify({ access_token: "look", id_token: "a.b.c", expires_at: Date.now() + 8e7, issuer: location.origin, client_id: "look" })));
  await page.goto(`${base}/#/${address}`);
  // The heading of the page itself: what stands in for it while it loads is a status.
  await page.locator(state === "slow" ? "[data-slot=sidebar-wrapper] h1" : "h1:not([role=status] *)").first().waitFor({ state: "attached" });
  return { page, problems, close: () => context.close() };
}

async function audit(page: Page): Promise<string[]> {
  await page.waitForFunction(() => document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getTiming().iterations === Infinity));
  // Through the debugger, as the page's policy lets no other script in.
  await page.evaluate(axe);
  return page.evaluate(async () => {
    // @ts-expect-error axe is a global of the script above.
    const { violations } = await axe.run(document, {
      runOnly: ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa", "best-practice"],
      rules: { "target-size": { enabled: false }, region: { enabled: !document.querySelector("[role=menu],[role=listbox],[data-sonner-toast]") } },
    });
    // Scrolled out of sight in a dialog, a link to a page, whose address begins
    // with a hash, is taken for a skip link.
    const route = (v: { id: string }, n: { html: string }) => v.id === "skip-link" && /href="[^"]*#\//.test(n.html);
    return violations.flatMap((v: { id: string; nodes: { target: string[]; html: string; failureSummary: string }[] }) => v.nodes.filter((n) => !route(v, n)).map((n) => `${v.id} ${n.target}: ${n.failureSummary.split("\n")[1]}`));
  });
}

async function sound({ page, problems }: { page: Page; problems: string[] }) {
  // An address of a record opens it over its list.
  if (/#\/(payments|subscriptions|credit|reconciliation|ledger|providers)\/[^/?]/.test(page.url())) await page.locator("[data-slot=record]").waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "nothing runs off the side");
  assert.equal(await page.locator("h1").count(), 1, "one h1");
  assert.deepEqual(await audit(page), []);
  assert.deepEqual(problems, []);
}

for (const look of looks) {
  describe(`${look.locale} ${look.colorScheme} ${look.viewport.width}`, { concurrency: 3 }, () => {
    for (const address of pages) {
      test(`/${address}`, async () => {
        const opened = await open(address, look);
        await opened.page.waitForLoadState("networkidle");
        await sound(opened);
        await opened.close();
      });
    }
    for (const state of ["empty", "error", "slow", "denied"]) {
      test(`when the API is ${state}`, async () => {
        for (const address of state === "denied" ? [""] : ["", "payments", `payments/${payment}`, "ledger", "settings", "providers"]) {
          const opened = await open(address, look, state);
          if (state !== "slow") await opened.page.waitForLoadState("networkidle");
          await sound(opened);
          await opened.close();
        }
      });
    }
  });
}

describe("what the overview says", { concurrency: 3 }, () => {
  test("which providers take no real money, on every page", async () => {
    const { page, close } = await open("payments", { locale: "zh-CN" });
    await page.getByRole("complementary", { name: "模拟收款" }).getByText("支付宝、Stripe和微信支付是沙箱或模拟渠道，不会有资金往来。").waitFor();
    await close();
  });

  test("nothing of them when till is older than the console", async () => {
    const { page, problems, close } = await open("payments", {}, "old");
    await page.getByRole("table").getByText("48.90 USD", { exact: true }).waitFor();
    assert.equal(await page.getByRole("complementary", { name: "Simulated payments" }).count(), 0);
    assert.deepEqual(problems, []);
    await close();
  });

  test("its figures are till's, and pending refunds lead nowhere", async () => {
    const { page, close } = await open("");
    const todo = page.getByRole("region", { name: "To do" });
    assert.deepEqual(await todo.locator("li p.font-medium").allInnerTexts(), ["1 dispute due soon", "WeChat Pay refuses till's key", "1 deleted customer may still be charged", "Refund 19.99 USD to customer-1054", "1 more payment to refund", "1 open dispute", "2 reconciliation problems", "1 past-due subscription", "3 pending refunds"]);
    assert.equal(await todo.locator("li", { hasText: "pending refunds" }).locator("a, button").count(), 0);
    assert.deepEqual(await todo.getByRole("link").evaluateAll((links) => links.map((a) => a.getAttribute("href"))), ["/#/disputes?state=open", "/#/providers/wechatpay", "/#/subscriptions?q=customer-1031&app=01a2a202-8d43-7a49-bd6d-8588e016ad4d", `/#/payments/${twice}`, "/#/disputes?state=open", `/#/reconciliation/${day(1)}`, "/#/subscriptions?status=past_due"]);
    await close();
  });

  test("a payment charged twice leads to its refund, for who may refund", async () => {
    for (const [state, may] of [["", true], ["viewer", false]] as const) {
      const { page, problems, close } = await open("", {}, state);
      await page.getByRole("link", { name: `See the payment ${twice}` }).click();
      await page.getByText("The customer was charged twice.").waitFor();
      assert.equal(await page.getByRole("button", { name: "Refund" }).count(), may ? 1 : 0);
      assert.deepEqual(problems, []);
      await close();
    }
  });

  test("amounts have the decimals of their currency", async () => {
    const { page, close } = await open("payments");
    const table = page.getByRole("table");
    // Stripe takes UGX with two decimals and yen and won with none.
    for (const amount of ["48.90 USD", "128,000 JPY", "45,000 KRW", "75,000.00 UGX"]) await table.getByText(amount, { exact: true }).waitFor();
    await page.goto(`${base}/#/`);
    const totals = page.getByRole("region", { name: "By currency and provider" });
    await totals.getByRole("table").waitFor();
    for (const row of await totals.locator("tbody tr").allInnerTexts()) assert.match(row, /JPY|KRW/.test(row) ? /\s[\d,]+ (JPY|KRW)/ : /\s[\d,]+\.\d\d (USD|UGX|CNY)/, row);
    assert.doesNotMatch((await totals.locator("tbody tr", { hasText: /JPY|KRW/ }).allInnerTexts()).join(), /\d\.\d/);
    await close();
  });

  test("someone who may only read is offered no change", async () => {
    const { page, close } = await open(`payments/${payment}`, {}, "viewer");
    await page.getByRole("region", { name: "Timeline" }).waitFor();
    assert.equal(await page.getByRole("button", { name: "Refund" }).count(), 0);
    await close();
  });
});

describe("the settings of an app", { concurrency: 2 }, () => {
  const shop = "01a2a202-8d43-7a49-bd6d-8588e016ad4d";
  const notes = "01a2a202-8d51-76f5-a2d8-edf9261bb394";

  test("stand in the order that every console has", async () => {
    const { page, close } = await open(`settings?app=${shop}`);
    await page.getByRole("region", { name: "Delete app" }).waitFor();
    const names = await page.locator("main section").evaluateAll((all) => all.map((e) => e.getAttribute("aria-label")));
    const at = ["Status", "Webhook", "Keys for backends", "ward key", "Delete app"].map((n) => names.findIndex((x) => x?.toLowerCase() === n.toLowerCase()));
    assert.ok(at.every((n, i) => n >= 0 && (i === 0 || n > at[i - 1])), `${names}`);
    await close();
  });

  test("are found at the addresses they had before", async () => {
    const { page, close } = await open(`apps/${shop}`);
    await page.waitForURL((u) => u.hash === `#/settings?app=${shop}`);
    await page.goto(`${base}/#/apps`);
    await page.waitForURL((u) => u.hash === "#/settings");
    await page.getByRole("table").getByRole("link", { name: "Fieldnotes" }).click();
    await page.waitForURL((u) => u.hash === `#/settings?app=${notes}`);
    await close();
  });

  test("open for an app that was just set up", async () => {
    const { page, close } = await open("settings");
    const fresh = "01a2a202-0000-7000-8000-00000000aaaa";
    await page.route("**/v1/apps", (r) => (r.request().method() === "POST" ? r.fulfill({ json: {} }) : r.continue()));
    await page.getByRole("button", { name: "Set up app" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("App ID").fill(fresh);
    const [sent] = await Promise.all([page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/v1/apps")), dialog.getByRole("button", { name: "Set up app" }).click()]);
    assert.deepEqual(sent.postDataJSON(), { id: fresh });
    await page.waitForURL((u) => u.hash === `#/settings?app=${fresh}`);
    await page.getByRole("region", { name: "Status" }).waitFor();
    await close();
  });

  test("ask before another app is picked with something unsaved", async () => {
    const { page, close } = await open(`settings?app=${shop}`);
    const bundle = page.getByLabel("Bundle ID");
    await bundle.fill("com.example.other");
    await page.getByRole("combobox", { name: "App", exact: true }).click();
    await page.getByRole("option", { name: "Fieldnotes" }).click();
    const ask = page.getByRole("alertdialog", { name: "Leave without saving?" });
    await ask.getByRole("button", { name: "Cancel" }).click();
    assert.equal(await bundle.inputValue(), "com.example.other");
    assert.match(page.url(), new RegExp(`app=${shop}$`));
    await close();
  });
});

test("apps have the names and icons of ward, and their IDs without ward", async () => {
  const { page, problems, close } = await open("disputes");
  const cell = page.locator("td", { has: page.locator("span.relative.grid") }).first();
  await page.locator("td [data-icon=shown]").first().waitFor();
  assert.equal(await cell.innerText(), "山隅书店");
  assert.deepEqual(problems, []);
  await page.route("**/oauth2/apps?**", (r) => r.abort());
  await page.reload();
  await cell.getByText("01a2a202-8d43").waitFor();
  assert.equal(await cell.locator("[data-icon]").count(), 0);
  assert.equal(await page.locator("[data-sonner-toast]").count(), 0);
  await close();
});

describe("by the keyboard", { concurrency: 3 }, () => {
  test("every control of the overview is reached in turn, and shows that it has the focus", async () => {
    const { page, close } = await open("");
    await page.getByRole("link", { name: "See disputes" }).first().waitFor();
    const reached: string[] = [];
    for (let i = 0; i < 60; i++) {
      await page.keyboard.press("Tab");
      const at = await page.evaluate(() => {
        const e = document.activeElement as HTMLElement;
        if (!e || e === document.body) return null;
        const s = getComputedStyle(e);
        const seen = (s.outlineStyle !== "none" && s.outlineWidth !== "0px") || s.boxShadow.replace(/rgba\(0, 0, 0, 0\)[^,]*,?/g, "").trim() !== "" || !!e.closest("[class*=focus-within],[class*=has-]");
        return { name: (e.getAttribute("aria-label") ?? e.textContent ?? "").trim() || e.tagName, seen };
      });
      if (!at) break;
      assert.ok(at.seen, `${at.name} shows the focus`);
      reached.push(at.name);
    }
    for (const name of ["Overview", "Payments", "See disputes", "See the day", "See subscriptions", "Every day"]) assert.ok(reached.includes(name), `${name} is reached, of ${reached}`);
    await close();
  });

  test("a refund is asked about twice, and the focus goes back", async () => {
    const { page, close } = await open(`payments/${payment}`);
    const refund = page.getByRole("button", { name: "Refund" });
    await refund.focus();
    await page.keyboard.press("Enter");
    const dialog = page.locator("[role=dialog][data-nested]");
    await dialog.getByLabel("Reason").fill("A test");
    assert.deepEqual(await audit(page), []);
    await dialog.getByRole("button", { name: "Continue" }).press("Enter");
    await dialog.getByRole("button", { name: "Refund 36.90 USD" }).waitFor();
    assert.deepEqual(await audit(page), []);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    await page.waitForFunction(() => document.activeElement?.textContent?.includes("Refund"));
    await close();
  });

  test("a payment opens over the list, and closing it leaves the list as it was", async () => {
    const { page, problems, close } = await open("payments?provider=stripe");
    const link = page.locator("tbody a[href*='payments/']").nth(7);
    // The router notes where the list is as it hears of the scrolling, which is
    // in the next frame: a click by a script would come before that.
    await link.scrollIntoViewIfNeeded();
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    await link.click();
    const record = page.locator("[data-slot=record]");
    await record.getByRole("region", { name: "Timeline" }).waitFor();
    assert.match(page.url(), /payments\/pay_\w+\?provider=stripe$/);
    const at = await page.evaluate(() => scrollY);
    await page.keyboard.press("Escape");
    await record.waitFor({ state: "detached" });
    await page.waitForFunction(() => document.activeElement?.getAttribute("href")?.includes("payments/pay_"));
    assert.match(page.url(), /payments\?provider=stripe$/);
    assert.equal(await page.evaluate(() => scrollY), at);
    await page.goForward();
    await record.waitFor();
    assert.deepEqual(problems, []);
    await close();
  });

  test("a payment opened by its address closes to the list", async () => {
    const { page, close } = await open(`payments/${payment}`);
    await page.locator("[data-slot=record]").getByRole("region", { name: "Timeline" }).waitFor();
    await page.getByRole("button", { name: "Close" }).click();
    await page.waitForURL(/payments$/);
    await page.getByRole("table").waitFor();
    await close();
  });

  test("something typed in a record is not lost without a question", async () => {
    const { page, problems, close } = await open("providers");
    await page.locator("main a[href$='providers/stripe']").first().click();
    const record = page.locator("[data-slot=record]");
    const secret = record.getByPlaceholder("sk_live_…");
    await secret.fill("sk_test_typed");
    const ask = page.getByRole("alertdialog", { name: "Leave without saving?" });
    for (const leave of [() => page.keyboard.press("Escape"), () => page.mouse.click(5, 450), () => page.goBack()]) {
      await leave();
      await ask.waitFor();
      await ask.getByRole("button", { name: "Cancel" }).click();
      await ask.waitFor({ state: "detached" });
      assert.equal(await secret.inputValue(), "sk_test_typed");
      assert.match(page.url(), /providers\/stripe$/);
    }
    await page.keyboard.press("Escape");
    await ask.getByRole("button", { name: "Leave" }).click();
    await record.waitFor({ state: "detached" });
    assert.match(page.url(), /providers$/);
    assert.deepEqual(problems, []);
    await close();
  });

  test("a filter and the search open, pick and close", async () => {
    const { page, close } = await open("payments");
    const status = page.getByRole("combobox", { name: "Status" });
    await status.focus();
    await page.keyboard.press("Enter");
    await page.getByRole("option", { name: "Processing" }).waitFor();
    assert.deepEqual(await audit(page), []);
    await page.keyboard.press("Escape");
    await page.keyboard.press("ControlOrMeta+k");
    await page.getByRole("dialog").getByRole("combobox").fill("Ledger");
    await page.getByRole("option", { name: /Ledger/ }).first().waitFor();
    await page.keyboard.press("Enter");
    await page.waitForURL(/ledger$/);
    await close();
  });
});
