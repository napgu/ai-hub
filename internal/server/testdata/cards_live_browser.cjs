"use strict";

// Run from TestRedemptionBrowser. HTTP responses, assets and the database
// come from the test gateway. Keep both browser contexts on its loopback URL.
const assert = require("node:assert/strict");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const [, , origin, memberID] = process.argv;
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);

async function exercise(browser) {
  const errors = [];
  async function open(role, width, height) {
    const context = await browser.newContext({
      locale: "zh-CN", serviceWorkers: "block", viewport: {width, height},
      extraHTTPHeaders: {"X-Card-Test": role},
    });
    await context.route("**/*", route => new URL(route.request().url()).origin === origin ? route.continue() : route.abort());
    const page = await context.newPage();
    page.on("pageerror", error => errors.push(error.message));
    page.on("response", response => {
      if (response.status() >= 400) errors.push([role, response.status(), new URL(response.url()).pathname]);
    });
    return page;
  }
  const owner = await open("owner", 1440, 1060);
  const member = await open("member", 390, 844);
  const press = (page, name) => page.locator("#rc-dialog").getByRole("button", {name, exact: true}).click();
  const receipt = (page, text) => page.locator("#rc-content").getByText(text).first().waitFor();
  const cards = member.locator("#cards-list article");
  const read = (page, path) => page.evaluate(async path => {
    const res = await fetch("/admin/billing/" + path, {cache: "no-store"});
    if (!res.ok) throw new Error("GET failed " + res.status);
    return res.json();
  }, path);

  const field = key => owner.locator('#rc-form [name="' + key + '"]');
  async function issue(kind, byCode) {
    if (byCode) await owner.goto(origin + "/manage#redemption-codes");
    else await owner.click("#rc-new");
    await owner.click(byCode ? "[data-mode=code]" : "[data-mode=direct]");
    if (!byCode) await owner.check('#rc-matches [value="' + memberID + '"]');
    await field("kind").selectOption(kind);
    await field("reason").fill("卡包联调");
    await field("quantity").fill("1");
    if (kind === "GIFT") await field("guga_amount").fill("20");
    if (kind === "TOPUP") {
      await field("cny_amount").fill("10");
      await field("receipt_ref").fill("TEST-RECEIPT");
    }
    if (kind === "SUB") {
      await field("name").fill("测试订阅");
      await field("allowance_usd").fill("100");
      await field("period_count").fill("1");
      await owner.locator("#rc-models input[type=checkbox]").first().check();
    }
    if (kind === "RATE") {
      await field("channel_id").selectOption({index: 1});
      await field("rate_gpt").fill("0.7");
    }
    await owner.locator("#rc-form button[type=submit]").click();
    await press(owner, byCode ? "确认生成" : "确认发放");
    if (byCode) {
      const code = (await owner.locator("#rc-content .rc-code-list").textContent()).trim();
      assert(code.startsWith(kind + "-"));
      owner.once("dialog", async dialog => {
        if (dialog.type() !== "confirm" || !dialog.message().includes("已妥善保存")) errors.push("unexpected confirmation");
        await dialog.accept();
      });
      await owner.click("#rc-close");
      await owner.locator("#rc-content .rc-code-list").waitFor({state: "detached"});
      assert(!(await owner.locator("body").textContent()).includes(code));
      return code;
    }
    await receipt(owner, "成功 1 人");
    await owner.click("#rc-close");
  }

  await member.goto(origin + "/cards");
  await member.locator("#cards-redeem").waitFor();
  assert.equal((await read(member, "me/cards")).total, 0);
  const code = await issue("GIFT", true);
  await member.click("#cards-redeem");
  await member.locator("#rc-dialog input").fill(code);
  await press(member, "领取到卡包");
  await press(member, "稍后使用");
  await cards.first().waitFor();
  const before = await read(member, "me");
  assert.equal(Number(before.cash_balance_usd ?? before.balance_usd), 0);

  for (const kind of ["TOPUP", "SUB", "RATE"]) await issue(kind, false);
  await member.reload();
  await member.locator("#cards-list .rc-RATE").waitFor();
  assert.equal(await cards.count(), 4);
  assert(await member.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await cards.filter({has: member.locator(".rc-GIFT")}).first().getByRole("button").click();
  await press(member, "确认使用");
  await receipt(member, "入账后余额");
  await member.click("#rc-close");
  await member.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 3);
  await member.selectOption("#cards-kind", "RATE");
  await member.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 1);
  await member.check("#cards-page");
  await member.selectOption("#cards-kind", "");
  await member.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 3);
  await member.selectOption("#cards-sort", "duration-asc");
  await member.locator('#cards-list[aria-busy="false"]').waitFor();
  assert.equal(await cards.last().locator(".rc-TOPUP").count(), 1);
  assert(await member.locator("#cards-list article").filter({has: member.locator(".rc-RATE")}).getByRole("checkbox").isChecked());
  await member.check("#cards-page");
  await member.click("#cards-review");
  await receipt(member, /不会顺延/);
  await receipt(member, /最低倍率/);
  assert.equal(await member.locator("#rc-dialog .rc-batch-item").count(), 3);
  await press(member, "确认激活");
  for (const text of ["入账后余额", "订阅编号", "启用时倍率"]) await receipt(member, text);
  await member.click("#rc-close");
  await member.reload();
  await member.click('#cards-filters [data-status="used"]');
  await member.locator("#cards-list .rc-RATE").waitFor();
  assert.equal(await cards.count(), 4);
  const used = await read(member, "me/cards?status=used");
  assert.equal(used.total, 4);
  assert(used.cards.every(c => c.used_at && c.result));
  assert.equal(new Set(used.cards.filter(c => c.benefit.kind !== "GIFT").map(c => c.used_at)).size, 1);
  assert.equal(Number(used.cards.find(c => c.benefit.kind === "RATE").result.rates.gpt), 0.7);
  const batches = await read(owner, "redemption-batches");
  assert.equal(batches.total, 4);
  assert(batches.batches.every(b => b.counts.used === 1));
  assert.equal(Number(batches.batches.find(b => b.benefit.kind === "TOPUP").outstanding_cny), 0);
  assert.deepEqual(errors, []);
}

(async () => {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    await exercise(browser);
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(String(error.stack).replace(/(?:GIFT|SUB|TOPUP|RATE)-[A-Z0-9-]{20,}/g, "[redacted]"));
  process.exitCode = 1;
});
