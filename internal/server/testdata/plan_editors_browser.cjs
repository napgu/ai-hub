"use strict";
// Synthetic owner and seller editors. No account, payment or live service.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR;
const source = fs.readFileSync(path.join(assets, "app.js"), "utf8");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const channel = {id: "standard", name: "标准渠道", is_default: true, revision: 1, families: {
  gpt: {enabled: true, multiplier: "1"}, gemini: {enabled: true, multiplier: "1"}, claude: {enabled: true, multiplier: "1"},
}};
const saved = {id: "plan-1", name: "标准月卡", tier: "month", period_days: 31, active: true, version: 4,
  model_ids: ["gpt-example"], min_period_count: 1, purchase_limit: 10, price_usd: "5", allowance_usd: "10", channel, channel_id: channel.id};

async function exercise(browser, seller) {
  const prefix = seller ? "seller" : "billing";
  const viewport = seller ? {width: 390, height: 844} : {width: 1320, height: 1024};
  const page = await browser.newPage({viewport, locale: "zh-CN"});
  const latest = {...saved, name: "进阶月卡", version: 5, price_usd: "6.000000000001", purchase_limit: 25};
  const writes = [], prompts = [], errors = [];
  let accept = false;
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("dialog", async (dialog) => {
    prompts.push(dialog.message());
    if (accept) await dialog.accept(); else await dialog.dismiss();
  });
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    const send = (json, status = 200) => route.fulfill({status, contentType: "application/json", body: JSON.stringify(json)});
    if (url.pathname === "/") return route.fulfill({contentType: "text/html", path: path.join(assets, "index.html")});
    if (url.pathname.startsWith("/static/")) {
      const name = path.basename(url.pathname);
      if (name === "app.js") return route.fulfill({contentType: "application/javascript", body: app});
      return route.fulfill({path: path.join(assets, name)});
    }
    if (request.method() === "PUT") {
      writes.push(request.postDataJSON());
      if (writes.length === 1) return send({error: {code: "billing_plan_changed", message: "套餐已变更"}}, 409);
      return send(latest);
    }
    if (url.pathname === "/admin/model-catalog") return send({models: [{id: "gpt-example", group: "GPT"}]});
    if (url.pathname === "/admin/billing/channels") return send({channels: [channel]});
    if (url.pathname === (seller ? "/admin/me/plans" : "/admin/billing/plans")) return send({plans: [latest]});
    return send({});
  });
  await page.goto("http://127.0.0.1:8765/");
  await page.evaluate(async ({saved, seller}) => {
    bindUI();
    state = {user: {id: "operator", role: seller ? "member" : "owner"}, recently_verified: true, marketplace: {enabled: true}};
    refreshBillingPlanData = async () => true;
    loadMySellerPlans = async () => {};
    if (seller) openSellerPlanEditor(saved);
    else await openBillingPlanEditor(saved);
  }, {saved, seller});
  const dialog = page.locator(`#${prefix}-plan-dialog`);
  const field = (name) => dialog.locator(`[name="${name}"]`);
  const panel = page.locator(`#${prefix}-plan-conflict`);
  const save = page.locator(`#${prefix}-plan-submit`);
  const dirty = () => page.evaluate(() => hasUnsavedPlanEdits());
  const search = dialog.locator(".model-picker-search");
  await search.fill("gpt");
  assert.equal(await dirty(), false);
  await search.fill("");
  await dialog.getByRole("button", {name: /清空/}).click();
  assert.equal(await dirty(), true);
  await dialog.locator(".model-picker-brand").first().evaluate((group) => { group.open = true; });
  await dialog.locator('[value="gpt-example"]').check();
  assert.equal(await dirty(), false);
  await field("name").fill("本地月卡");
  await field("purchase_limit").fill("15");
  if (!seller) await field("reason").fill("调整原有配置");
  assert.equal(await dirty(), true);
  await dialog.locator("[data-close]").click();
  await page.keyboard.press("Escape");
  assert.equal(prompts.length, 2);
  assert.ok(prompts.every((message) => /放弃修改/.test(message)));
  assert.equal(await field("name").inputValue(), "本地月卡");
  await save.click();
  const reload = panel.getByRole("button", {name: "载入最新版本"});
  await reload.waitFor();
  assert.equal(writes[0].expected_purchase_limit, 10);
  assert.equal(writes[0].purchase_limit, 15);
  assert.equal(await save.isDisabled(), true);
  assert.equal(await field("name").inputValue(), "本地月卡");
  assert.match(await panel.innerText(), /本地月卡[\s\S]+进阶月卡[\s\S]+6\.000000000001/);
  await panel.scrollIntoViewIfNeeded();
  assert.equal(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth), true);
  if (screenshots) {
    fs.mkdirSync(screenshots, {recursive: true});
    await page.screenshot({path: path.join(screenshots, `${prefix}-plan-conflict.png`)});
  }
  await reload.click();
  assert.equal(await field("name").inputValue(), "本地月卡");
  assert.equal(writes.length, 1);
  accept = true;
  await reload.click();
  await search.waitFor();
  assert.equal(await field("name").inputValue(), latest.name);
  assert.equal(await field("purchase_limit").inputValue(), "25");
  assert.equal(await dirty(), false);
  await panel.locator("summary").click();
  assert.match(await panel.innerText(), /本地月卡/);
  assert.equal(writes.length, 1);
  await field("name").fill("新月卡");
  if (!seller) await field("reason").fill("重新核对");
  await save.click();
  await dialog.waitFor({state: "hidden"});
  assert.equal(writes.length, 2);
  assert.equal(writes[1].version, 5);
  assert.equal(writes[1].price_usd, latest.price_usd);
  assert.equal("purchase_limit" in writes[1], false);
  assert.equal("expected_purchase_limit" in writes[1], false);
  assert.notEqual(writes[0].operation_id, writes[1].operation_id);
  assert.equal(await dirty(), false);
  assert.deepEqual(errors, []);
  await page.close();
}

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    await exercise(browser, false);
    await exercise(browser, true);
    console.log("Owner and seller plan draft checks passed.");
  } finally {
    await browser.close();
  }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
