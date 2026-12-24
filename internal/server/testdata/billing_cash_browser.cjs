"use strict";
const {dashboardAsset} = require("./dashboard-assets.cjs");

// Synthetic, intercepted owner session. No billing request leaves the browser.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots/billing-cash");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const owner = {id: "owner", username: "lin", display_name: "林同学", role: "owner", status: "active"};
const member = {id: "member", username: "chen", display_name: "陈同学", role: "member", status: "active"};
const session = {user: owner, recently_verified: true, projects: [], api_keys: [], passkeys: []};

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1024}, locale: "zh-CN"});
    const errors = [], writes = [], ledger = new Map();
    page.on("pageerror", (error) => errors.push(error.message));
    page.setDefaultTimeout(6000);
    let rate = "", balance = "10.123456789012";
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      const send = (value, contentType = "application/json") => route.fulfill({contentType, body: typeof value === "string" ? value : JSON.stringify(value)});
      if (url.pathname === "/manage") return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), "text/html");
      if (url.pathname.startsWith("/static/")) {
        const name = path.basename(url.pathname);
        return send(name === "app.js" ? app : dashboardAsset(name),
          name.endsWith("css") ? "text/css" : name.endsWith("svg") ? "image/svg+xml" : "application/javascript");
      }
      if (request.method() === "GET") {
        if (url.pathname === "/admin/billing/settings") return send({usd_per_cny: rate, model_ids: []});
        if (url.pathname === "/admin/billing/users") return send({users: [owner, member]});
        if (["/admin/billing/me", "/admin/billing/users/member"].includes(url.pathname)) {
          return send({user: url.pathname.endsWith("/me") ? owner : member, cash_balance_usd: balance,
            subscriptions: [], ledger_entries: [], pagination: {offset: 0, limit: 50, has_more: false}});
        }
        if (url.pathname === "/admin/billing/plans") return send({plans: []});
        if (url.pathname === "/admin/model-catalog") return send({models: []});
        return send({});
      }
      const data = request.postDataJSON(), id = data.operation_id;
      writes.push({path: url.pathname, body: request.postData()});
      if (!ledger.has(id)) {
        balance = data.cny_amount ? "30.123456789012" : "-9.876543210988";
        ledger.set(id, {user_id: member.id, operation_id: id, entry_type: data.cny_amount ? "recharge" : "adjustment",
          amount_usd: data.cny_amount ? "20" : "-40", balance_after_usd: balance, usd_per_cny_snapshot: data.cny_amount ? rate : undefined});
        return route.abort("failed"); // server committed, but the response was lost
      }
      return send(ledger.get(id));
    });

    await page.goto("http://127.0.0.1:8765/manage#billing");
    await page.evaluate(async (state) => {
      bindUI(); initializeDateFilters(); renderState(state);
      await Promise.all([loadBillingDetail(), loadBillingUsers(), loadBillingSettings()]);
      setConnection("已连接", "ok");
    }, session);
    const select = async (user) => {
      await page.locator("#billing-user-search").fill(user.username);
      await page.locator("#billing-user-search-results [role=option]").first().click();
      await page.waitForFunction((id) => billingUserReady() && selectedBillingUserID() === id, user.id);
    };
    const recharge = page.locator("#billing-recharge-form"), adjust = page.locator("#billing-adjustment-form");
    const fill = async (form, field, value) => {
      await form.locator(`[name="${field}"]`).fill(value);
      await form.locator('[name="reason"]').fill("对账核实");
    };
    const snapshot = async (form, name) => {
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      assert.doesNotMatch(await form.innerText(), /null|undefined/);
      await form.locator("..").screenshot({path: path.join(screenshots, `${name}.png`)});
    };
    await page.locator("summary", {hasText: "为所选用户充值"}).click();
    await page.locator("summary", {hasText: "调整所选用户余额"}).click();
    const mode = recharge.locator('[name="recharge_mode"]');
    assert.equal(await mode.inputValue(), "guga");
    await fill(recharge, "guga_amount", "20");
    assert.ok(await recharge.locator('[type="submit"]').isEnabled());
    assert.ok(await recharge.locator('[name="cny_amount"]').isDisabled());
    assert.match(await recharge.locator(".billing-cash-preview").textContent(), /直接发放 · 预计到账 Guga\u00a020\.00/);
    await snapshot(recharge, "recharge-direct-desktop");
    await mode.selectOption("cny");
    assert.equal(await recharge.locator('[name="guga_amount"]').inputValue(), "");
    assert.ok(await recharge.locator('[name="guga_amount"]').isDisabled());
    assert.doesNotMatch(await recharge.locator(".billing-cash-preview").textContent(), /预计到账/);
    await fill(recharge, "cny_amount", "105.25");
    await fill(adjust, "usd_amount", "-5.25");
    assert.ok(await recharge.locator('[type="submit"]').isDisabled());
    rate = "2";
    await page.locator("#billing-cash-rate-refresh").click();
    await recharge.getByText(/预计余额/).waitFor();
    await fill(recharge, "cny_amount", "20");
    assert.match(await recharge.locator(".billing-cash-preview").textContent(), /实收 ¥20\.00.*预计到账 Guga\u00a040\.00/);
    assert.match(await recharge.locator(".billing-cash-preview").textContent(), /预计余额 Guga\u00a050\.123456789012/);
    await snapshot(recharge, "recharge-converted-desktop");
    await select(member);
    for (const form of [recharge, adjust]) {
      assert.ok(await form.locator("input").evaluateAll((inputs) => inputs.every((input) => !input.value)));
      assert.ok(await form.locator('[type="submit"]').isDisabled());
      assert.match(await form.locator(".billing-cash-preview").innerText(), /陈同学（chen）/);
    }
    assert.equal(await mode.inputValue(), "guga");
    await mode.selectOption("cny");
    await fill(recharge, "cny_amount", "100");
    rate = "0.2";
    await recharge.getByRole("button", {name: "确认充值"}).click();
    await recharge.getByText(/充值比例已变化/).waitFor();
    assert.equal(writes.length, 0);
    assert.match(await recharge.locator(".billing-cash-preview").textContent(), /预计余额 Guga\u00a030\.123456789012/);
    await snapshot(recharge, "recharge-rate-desktop");

    for (const [form, kind] of [[recharge, "recharges"], [adjust, "adjustments"]]) {
      if (kind === "adjustments") {
        await page.setViewportSize({width: 390, height: 844});
        await fill(adjust, "usd_amount", "-40");
        assert.match(await adjust.locator(".billing-cash-preview").textContent(), /预计余额 -Guga\u00a09\.876543210988（欠款）/);
        await snapshot(adjust, "adjustment-mobile");
      }
      const before = writes.length;
      await form.locator('[type="submit"]').click();
      await form.getByText(/结果待确认/).waitFor();
      assert.ok(await form.locator('[name="reason"]').isDisabled());
      assert.equal(writes[before].path, `/admin/billing/users/member/${kind}`);
      assert.ok(JSON.parse(writes[before].body).operation_id);
      await snapshot(form, `${kind}-retry`);
      await select(owner);
      assert.ok(await form.locator('[type="submit"]').isDisabled());
      assert.equal(await form.locator('[name="reason"]').inputValue(), "");
      await form.getByRole("button", {name: "返回原用户核对"}).click();
      await page.waitForFunction(() => billingUserReady() && selectedBillingUserID() === "member");
      assert.equal(writes.length, before + 1);
      if (kind === "recharges") {
        rate = "0.25";
        await page.evaluate(() => loadBillingSettings());
        assert.match(await form.locator(".billing-cash-preview").textContent(), /实收 ¥100\.00.*Guga\u00a020\.00/);
        await snapshot(form, "recharge-retry-rate-change");
      }
      await form.getByRole("button", {name: "重试原操作"}).click();
      await page.waitForFunction(() => !billingCashOperations.size && billingUserReady());
      assert.deepEqual(writes[before], writes[before + 1]);
      if (kind === "recharges") {
        const first = JSON.parse(writes[before].body);
        assert.equal(first.expected_usd_per_cny, "0.2");
        assert.equal(first.cny_amount, "100");
        assert.ok(!("guga_amount" in first));
      }
      assert.equal(ledger.size, before / 2 + 1);
      assert.equal(await form.locator('[name="reason"]').inputValue(), "");
      assert.ok(await form.locator('[type="submit"]').isDisabled());
    }
    const beforeBatch = writes.length;
    await page.locator("#billing-batch-title").click();
    const batch = page.locator("#billing-batch-panel");
    for (const [name, width] of [["mobile", 390], ["desktop", 1440]]) {
      await page.setViewportSize({width, height: 970});
      await batch.locator("#billing-batch-search").fill("");
      await batch.getByLabel("选择用户 lin", {exact: true}).check();
      await batch.locator("#billing-batch-search").fill("chen");
      await batch.locator("#billing-batch-select-all").check();
      assert.match(await batch.locator("#billing-batch-selected-count").innerText(), /已选 2 人.*当前可见 1 人.*隐藏 1 人/);
      await batch.locator("#billing-batch-selected summary").click();
      assert.match(await batch.locator("#billing-batch-selected-users").textContent(), /林同学（lin）.*已隐藏/);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      await batch.screenshot({path: path.join(screenshots, `billing-batch-selection-${name}.png`), style: "#notice { visibility: hidden; }"});
      const form = batch.locator("#billing-batch-recharge-form");
      const converted = name === "desktop";
      if (converted) {
        await form.locator('[name="recharge_mode"]').selectOption("cny");
        assert.equal(await form.locator('[name="guga_amount"]').inputValue(), "");
      }
      await fill(form, converted ? "cny_amount" : "guga_amount", "16.25");
      await form.locator('button[type="submit"]').click();
      await batch.locator("#billing-batch-result").waitFor();
      assert.match(await batch.locator("#billing-batch-summary").textContent(), converted
        ? /2 位用户.*隐藏的 1 人[\s\S]*合计 ¥32\.50.*每人预计到账 Guga\u00a04\.0625，合计 Guga\u00a08\.125/
        : /2 位用户.*隐藏的 1 人[\s\S]*直接发放.*每人预计到账 Guga\u00a016\.25，合计 Guga\u00a032\.50/);
      assert.equal(await batch.locator("#billing-batch-result-rows tr").count(), 2);
      assert.match(await batch.locator("#billing-batch-result-rows tr", {hasText: "林同学"}).innerText(), /预览时已隐藏/);
      assert.ok(await batch.locator("#billing-batch-clear-hidden").isDisabled());
      await batch.locator("#billing-batch-reset").click();
      await batch.locator("#billing-batch-clear-hidden").click();
      assert.match(await batch.locator("#billing-batch-selected-count").innerText(), /已选 1 人.*隐藏 0 人/);
      assert.ok(await batch.getByLabel("选择用户 chen", {exact: true}).isChecked());
      await batch.locator("#billing-batch-clear-selection").click();
      assert.equal(await batch.locator("#billing-batch-selected").isVisible(), false);
    }
    assert.equal(writes.length, beforeBatch, "preview and cancellation do not change balances");
    assert.deepEqual(errors, []);
    console.log("Billing: single-user recovery and filtered batch preview passed.");
  } finally { await browser.close(); }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
