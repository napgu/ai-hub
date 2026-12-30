"use strict";
const {dashboardAsset, keyChannels, serveDashboardArt} = require("./dashboard-assets.cjs");
// Exercise the real key form against a synthetic catalog and intercepted requests.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const session = {
  user: {id: "member", username: "member", display_name: "测试成员", role: "member"}, recently_verified: true,
};
const models = [
  {group: "GPT", id: "gpt-6.2-astra"}, {group: "GPT", id: "gpt-6.2-sol"},
  {group: "GPT", id: "gpt-6.1-sol"}, {group: "Claude", id: "claude-opus-5-5"},
];

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({locale: "zh-CN"});
    const errors = [], writes = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      if (["/", "/manage", "/keys", "/subscriptions", "/balance"].includes(url.pathname)) return route.fulfill({path: path.join(assets, "index.html")});
      if (url.pathname === "/static/app.js") {
        const source = dashboardAsset("app.js");
        return route.fulfill({contentType: "application/javascript", body: source.slice(0, source.lastIndexOf("\nstart().catch("))});
      }
      if (url.pathname === "/static/style.css") return route.fulfill({body: dashboardAsset("style.css"), contentType: "text/css"});
      if (url.pathname.startsWith("/static/")) return route.fulfill({path: path.join(assets, path.basename(url.pathname))});
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/admin/model-catalog") return route.fulfill({json: {models}});
      if (url.pathname === "/admin/api-keys/channels") return route.fulfill({json: keyChannels});
      if (url.pathname === "/admin/state") return route.fulfill({json: session});
      if (url.pathname === "/admin/api-keys" && request.method() === "POST") {
        writes.push(request.postDataJSON());
        return route.fulfill({json: {prefix: "test", api_key: "synthetic"}});
      }
      throw new Error(`Unexpected request: ${url.pathname}`);
    });
    await serveDashboardArt(page);
    await page.goto("http://127.0.0.1:8765/#resources");
    await page.evaluate((value) => { bindUI(); renderState(value); }, session);
    await page.locator("#new-key").click();
    await page.locator('#key-form [name="name"]').fill("受限密钥");
    await page.locator("#key-model-scope").selectOption("restricted");
    const picker = page.locator("#key-model-picker"), search = picker.getByRole("searchbox");
    const all = picker.locator(".model-picker-toolbar input[type=checkbox]");
    const values = () => picker.evaluate((host) => host.modelPicker.values());
    await search.fill("opus");
    await search.press("Enter");
    assert.equal(writes.length, 0);
    await search.press("Tab");
    assert.equal(await all.evaluate((el) => document.activeElement === el), true);
    await page.keyboard.press("Space");
    assert.deepEqual(await values(), ["claude-opus-5-5"]);
    await search.fill("6.2");
    await picker.getByLabel("全选 GPT 匹配的 2 项").check();
    assert.equal(await all.isChecked(), true);
    assert.deepEqual((await values()).sort(), ["claude-opus-5-5", "gpt-6.2-astra", "gpt-6.2-sol"]);
    assert.match(await picker.innerText(), /其中 1 项已隐藏/);
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({width, height: 844});
      assert.equal(await page.locator("#key-dialog").evaluate((el) => el.scrollWidth <= el.clientWidth), true);
      if (process.env.SCREENSHOT_DIR) {
        fs.mkdirSync(process.env.SCREENSHOT_DIR, {recursive: true});
        await picker.screenshot({path: path.join(process.env.SCREENSHOT_DIR, `model-picker-${width}.png`)});
      }
    }
    await picker.getByRole("button", {name: "清空匹配项"}).click();
    assert.deepEqual(await values(), ["claude-opus-5-5"]);
    await search.fill("not-a-model");
    assert.equal(await all.isDisabled(), true);
    await search.press("Escape");
    assert.equal(await search.inputValue(), "");
    assert.equal(await page.locator("#key-dialog").isVisible(), true);
    assert.equal(await picker.getByLabel("全选当前目录模型").isVisible(), true);
    await search.fill("astra");
    await picker.getByLabel("全选匹配的 1 项", {exact: true}).check();
    await picker.getByRole("button", {name: "清除搜索，查看全部"}).click();
    assert.equal(await search.evaluate((el) => document.activeElement === el), true);
    await page.locator('#key-form button[type="submit"]').click();
    await page.locator("#secret-dialog").waitFor();
    assert.equal(writes.length, 1);
    assert.equal(writes[0].model_scope, "restricted");
    assert.deepEqual(writes[0].models, ["claude-opus-5-5", "gpt-6.2-astra"]);

    // Rebuilding a batch selection must not unlock individual controls inside the picker.
    await page.goto("http://127.0.0.1:8765/manage#billing");
    await page.evaluate(({user, models}) => {
      bindUI();
      renderState({user: {...user, id: "owner", role: "owner"}});
      renderBillingUsers([user]);
      modelsPendingPricing.push("gemini-future");
      const picker = renderModelPicker(byId("billing-batch-models"), models, {families: true, selected: ["family:gpt"]});
      picker.filter("astra");
      setBillingBatchUserSelected(user.id, true);
    }, {user: session.user, models});
    const batch = page.locator("#billing-batch-models");
    assert.equal(await batch.locator("input[type=search]").isEnabled(), true);
    assert.equal(await batch.getByLabel("GPT 全系", {exact: true}).isDisabled(), true);
    assert.equal(await batch.locator("input[value='gpt-6.2-astra']").isDisabled(), true);
    assert.equal(await batch.locator(".model-picker-pending input").first().isDisabled(), true);
    await page.evaluate(() => { billingBatchUsersReady = false; syncBillingBatchControls(); });
    assert.equal(await batch.locator("input[type=search]").isDisabled(), true);
    assert.equal(await batch.locator(".model-picker-reset").isDisabled(), true);
    assert.deepEqual(errors, []);
    console.log("Model picker search, keyboard, mobile layout, restricted key payload and batch locks passed.");
  } finally { await browser.close(); }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
