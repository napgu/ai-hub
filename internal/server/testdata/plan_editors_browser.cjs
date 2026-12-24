"use strict";
// Synthetic owner and seller editors. No account, payment or live service.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR;
const {dashboardAsset} = require("./dashboard-assets.cjs");
const source = dashboardAsset("app.js");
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
  let newOffer = null;
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("dialog", async (dialog) => {
    prompts.push(dialog.message());
    if (accept) await dialog.accept(); else await dialog.dismiss();
  });
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    const send = (json, status = 200) => route.fulfill({status, contentType: "application/json", body: JSON.stringify(json)});
    if (["/", "/manage", "/balance", "/subscriptions", "/purchase"].includes(url.pathname)) return route.fulfill({contentType: "text/html", path: path.join(assets, "index.html")});
    if (url.pathname.startsWith("/static/covers/")) return route.fulfill({path: path.join(assets, "covers", path.basename(url.pathname))});
    if (url.pathname.startsWith("/static/")) {
      const name = path.basename(url.pathname);
      if (name === "style.css") return route.fulfill({contentType: "text/css", body: dashboardAsset(name)});
      if (name === "app.js") return route.fulfill({contentType: "application/javascript", body: app});
      return route.fulfill({path: path.join(assets, name)});
    }
    if (request.method() === "POST" && url.pathname === "/admin/billing/plans") {
      const created = request.postDataJSON();
      writes.push(created);
      newOffer = {...created, id: "new-offer", version: 1};
      return send(newOffer);
    }
    if (request.method() === "PUT") {
      writes.push(request.postDataJSON());
      if (writes.length === 1) return send({error: {code: "billing_plan_changed", message: "套餐已变更"}}, 409);
      if (url.pathname.endsWith("/new-offer")) {
        newOffer = {...newOffer, ...request.postDataJSON(), version: newOffer.version + 1};
        return send(newOffer);
      }
      return send(latest);
    }
    if (url.pathname === "/admin/model-catalog") return send({models: [{id: "gpt-example", group: "GPT"}]});
    if (url.pathname === "/admin/billing/channels") return send({channels: [channel]});
    if (url.pathname === (seller ? "/admin/me/plans" : "/admin/billing/plans")) return send({plans: newOffer ? [latest, newOffer] : [latest]});
    return send({});
  });
  await page.goto("http://127.0.0.1:8765/manage#" + (seller ? "my-plans" : "plans"));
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
  assert.equal("cover_level" in writes[1], false);
  if (!seller) {
    await page.evaluate(() => {
      initializeDateFilters();
      resolveWorkspace();
      renderState({...state, marketplace: {enabled: false}});
      refreshBillingPlanData = async () => { await loadBillingPlans(); return true; };
    });
    await page.locator('[data-billing-plan-edit="plan-1"]:has-text("编辑")').waitFor();
    await page.locator('[data-catalog-tab="official"]').click();
    await page.waitForURL("**/manage#official-plans");
    await page.locator("#billing-plans", {hasText: "尚未创建官方订阅"}).waitFor();
    await page.getByRole("button", {name: "创建官方订阅"}).click();
    await search.waitFor();
    assert.equal(await field("cover_level").count(), 6);
    assert.equal(await dirty(), false);
    await dialog.locator('[name="cover_level"][value="4"]').check();
    assert.equal(await dirty(), true);
    await field("name").fill("星河月度订阅");
    await field("tier").selectOption("custom");
    assert.equal(await field("period_days").isVisible(), true);
    await field("tier").selectOption("month");
    assert.equal(await field("period_days").isDisabled(), true);
    assert.equal(await field("period_days").isVisible(), false);
    await field("price_usd").fill("16");
    await field("allowance_usd").fill("80");
    const preview = page.locator("#plan-cover-preview");
    assert.equal(await preview.locator("img").getAttribute("src"), "/static/covers/4.webp");
    assert.match(await preview.textContent(), /星河月度订阅[\s\S]*Guga\u00a016\.00/);
    assert.equal(await preview.locator(".art-benefits span").innerText(), "每期额度 US$80.00");
    assert.equal(await preview.locator(".art-saving strong").innerText(), "97%");
    assert.equal(await preview.locator(".art-saving small").innerText(), "相比不买套餐更省 80%");
    assert.equal(await dialog.locator('.guga-input [name="price_usd"]').count(), 1);
    assert.equal(await dialog.locator('.usd-input [name="allowance_usd"]').count(), 1);
    await dialog.evaluate(node => { node.scrollTop = 0; });
    await dialog.locator("img").evaluateAll(images => Promise.all(images.map(image => image.decode())));
    for (const width of [1320, 390, 320]) {
      await page.setViewportSize({width, height: width > 640 ? 1024 : 844});
      assert.equal(await dialog.evaluate(node => node.scrollWidth <= node.clientWidth), true);
      if (screenshots) await page.screenshot({path: path.join(screenshots, `official-editor-${width}.png`), animations: "disabled"});
    }
    await dialog.locator(".model-picker-brand").first().evaluate(group => { group.open = true; });
    await dialog.locator('[value="gpt-example"]').check();
    await field("reason").fill("创建官方订阅");
    await save.click();
    await dialog.waitFor({state: "hidden"});
    assert.equal(writes[2].cover_level, 4);
    assert.equal(writes[2].active, false);

    await page.locator('[data-billing-plan-edit="new-offer"]:has-text("编辑")').click();
    await search.waitFor();
    assert.equal(await dialog.locator('[name="cover_level"]:checked').inputValue(), "4");
    await dialog.locator('[name="cover_level"][value="5"]').check();
    await field("reason").fill("调整卡面");
    await save.click();
    await dialog.waitFor({state: "hidden"});
    assert.equal(writes[3].cover_level, 5);
    assert.equal(writes[3].version, 1);
    await page.locator('#billing-plans .plan-cover-thumb[src="/static/covers/5.webp"]').waitFor();
    await page.locator('[data-catalog-tab="regular"]').click();
    await page.waitForURL("**/manage#plans");
    await page.locator('[data-billing-plan-edit="plan-1"]:has-text("编辑")').waitFor();
    assert.equal(await page.locator('[data-billing-plan-edit="new-offer"]:has-text("编辑")').count(), 0);
  }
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
