"use strict";
const {dashboardAsset, keyChannels} = require("./dashboard-assets.cjs");

// Optional Chromium regression; all HTTP responses and screenshot data are synthetic.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));
const initial = {user: {id: "owner", username: "owner", display_name: "管理员示例", role: "owner", status: "active"},
  recently_verified: true, login_methods: {password: true}, projects: [],
  api_keys: [{id: "key", name: "开发凭证", key_prefix: "gw_demo", status: "active", last_used_at: "2026-09-29T06:00:00Z"}], passkeys: []};
const ownBilling = (id) => ({user: {id, username: id}, cash_balance_usd: id === "member" ? "48.75" : "123.456789123456", source_disabled: {},
  subscriptions: {
    day: {enabled: true, remaining_usd: "9.21", quota_usd: "20", period_count: 3, current_period_number: 1, expires_at: "2099-10-01T00:00:00Z", period_ends_at: "2099-09-29T00:00:00Z"},
    week: {enabled: false, quota_usd: "100", remaining_usd: "0"},
    month: {enabled: true, remaining_usd: "150.67", quota_usd: "300", period_count: 0, expires_at: null, period_ends_at: "2099-10-15T00:00:00Z"},
  }, ledger_entries: [], pagination: {offset: 0, limit: 50, total: 0}});
const account = {status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available"};
const usage = {summary: {requests: 128, tokens: 180234, error_rate: 2 / 128, original_cost_usd: "0.0012", charged_usd: "0.000012",
  funding: {wallet_guga: "0.000005", wallet_usd: "0.000005", subscription_usd: "0.000007", group_usd: "0"}, cache_rate: .78, cache_write_tokens: 125, p95_ttft_ms: 280, p95_duration_ms: 2840},
  requests: Array.from({length: 7}, (_, index) => ({Model: index === 2 ? "model-with-a-very-long-provider-name-and-version-that-must-wrap-cleanly" : ["gpt-example", "gemini-example"][index % 2],
    RequestedAt: `2026-09-29T06:${String(50 - index).padStart(2, "0")}:00Z`, State: index === 3 ? "failed" : "completed", HTTPStatus: index === 3 ? 503 : 200,
    APIKeyID: "key", KeyPrefix: "gw_demo", InputTokens: 110, OutputTokens: 45}))};

async function checkFirstScreen(page, selector, count) {
  await page.evaluate(() => window.scrollTo(0, 0));
  const visible = await page.locator(selector).evaluateAll(nodes => {
    const header = document.querySelector(".workspace-header").getBoundingClientRect();
    return nodes.filter(node => {
      const rect = node.getBoundingClientRect();
      return rect.height > 0 && rect.top >= header.bottom && rect.bottom <= innerHeight;
    }).length;
  });
  assert.equal(visible, count, `${selector} fully visible on the first phone screen`);
}

async function checkMoneyDialog(page) {
  const cash = page.locator("#overview-cash button");
  const dialog = page.locator("#money-dialog");
  await page.evaluate(() => {
    window.originalCopyText = copyText;
    window.copiedAmounts = [];
    copyText = async (value) => { window.copiedAmounts.push(value); };
  });
  const mark = cash.locator(".guga-mark");
  assert.equal(await mark.count(), 1);
  assert.equal(await mark.evaluate((el) => getComputedStyle(el).clipPath.includes("#guga-drop")), true);
  assert.equal(await page.locator("#metric-original .guga-mark").count(), 0);
  assert.equal(await page.locator("#metric-charged .guga-mark").count(), 0);
  assert.equal(await page.locator("#metric-wallet-paid .guga-mark").count(), 1);
  assert.match(await page.locator("#metric-wallet-paid button").getAttribute("title"), /Guga\u00a00\.000005/);
  assert.equal(await page.locator("#overview-subscriptions .guga-mark").count(), 0);
  await cash.press("Enter");
  assert.equal(await dialog.isVisible(), true);
  assert.equal(await dialog.locator("#money-currency").innerText(), "Guga");
  assert.equal(await dialog.locator("#money-value").textContent(), "Guga\u00a0123.456789123456");
  assert.equal(await page.evaluate(() => document.activeElement.id), "money-copy");
  await page.keyboard.press("Enter");
  await dialog.getByText("已复制完整数值。").waitFor();
  assert.equal(await dialog.locator(".form-message").getAttribute("data-kind"), "ok");
  assert.deepEqual(await page.evaluate(() => window.copiedAmounts), ["123.456789123456"]);
  await page.screenshot({path: path.join(screenshots, "money-exact-desktop.png"), animations: "disabled"});
  await page.keyboard.press("Escape");
  await page.waitForFunction(() => !document.getElementById("money-value").textContent);
  assert.equal(await cash.evaluate((node) => document.activeElement === node), true);

  await page.setViewportSize({width: 320, height: 700});
  await page.evaluate(() => {
    copyText = async () => { throw new Error("untrusted exception"); };
    renderOverviewBilling({cash_balance_usd: "999999999999999999.999999999999", subscriptions: [
      {name: "Example-" + "X".repeat(50), enabled: true, remaining_usd: "999999999999999999.999999999999", period_count: 0},
      {name: "月套餐", enabled: true, remaining_usd: "17.66", period_count: 1, expires_at: "2099-10-01T00:00:00Z"},
    ]});
  });
  assert.equal(await page.locator("#overview-subscriptions .money-summary").count(), 2);
  assert.ok(await page.locator(".overview-personal-metrics article").evaluateAll(cards =>
    cards.every(card => card.scrollWidth <= card.clientWidth)), "long amounts and plan names stay inside the 320px cards");
  assert.equal(await cash.textContent(), "≈Guga\u00a01,000,000,000,000,000,000.00");
  await cash.click();
  await dialog.locator("#money-copy").click();
  await dialog.getByText(/复制失败/).waitFor();
  assert.doesNotMatch(await dialog.innerText(), /untrusted/);
  assert.equal(await dialog.locator("#money-value").textContent(), "Guga\u00a0999999999999999999.999999999999");
  assert.ok(await dialog.locator("#money-value .guga-mark").evaluate((el) => {
    const firstDigit = new Range();
    firstDigit.setStart(el.nextSibling, 0);
    firstDigit.setEnd(el.nextSibling, 1);
    const glyph = el.getBoundingClientRect(), number = firstDigit.getBoundingClientRect();
    return glyph.bottom > number.top && glyph.top < number.bottom;
  }), "keep the symbol with the first digit when long values wrap");
  assert.equal(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth), true);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
  await page.screenshot({path: path.join(screenshots, "money-exact-320.png"), animations: "disabled"});
  await dialog.locator("[data-close]").click();
  await page.waitForFunction(() => !document.getElementById("money-value").textContent);
  await page.evaluate(() => {
    copyText = window.originalCopyText;
    renderOverviewBilling(overviewSnapshots.billing);
  });
  await page.setViewportSize({width: 1440, height: 1080});
}

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1080}, locale: "zh-CN"});
    const errors = [], calls = [];
    const newcomer = {...initial, user: {...initial.user, role: "member", id: "new", username: "new"}, api_keys: []};
    let recent = usage, guideRows = [], holdCheck, startedCheck;
    const checks = [];
    let actor = "owner", failAGY = false, delayNextBilling = false, releaseBilling;
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (["/", "/manage", "/keys", "/subscriptions", "/balance"].includes(url.pathname)) return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
      if (url.pathname === "/static/style.css") return send(dashboardAsset("style.css"), 200, "text/css");
      if (url.pathname === "/static/theme.js") return send(fs.readFileSync(path.join(assets, "theme.js"), "utf8"), 200, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(fs.readFileSync(path.join(assets, "favicon.svg"), "utf8"), 200, "image/svg+xml");
      if (url.pathname === "/static/app.js") return send(application, 200, "application/javascript");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      calls.push(url.pathname);
      if (url.pathname === "/admin/billing/me") {
        if (delayNextBilling) {
          delayNextBilling = false;
          await new Promise((resolve) => { releaseBilling = resolve; });
          return send({error: {code: "invalid_session", message: "旧身份失效"}}, 401);
        }
        return send(ownBilling(actor));
      }
      if (url.pathname === "/admin/api-keys/channels") return send(keyChannels);
      if (url.pathname === "/admin/state") return send(actor === "new" ? newcomer : initial);
      if (url.pathname === "/admin/api-keys") {
        assert.deepEqual(route.request().postDataJSON(), {name: "开发凭证", channel_id: "standard", allow_member_channel: true, expires_days: 0, default_project_id: "", model_scope: "unrestricted", models: []});
        newcomer.api_keys = [{...initial.api_keys[0], last_used_at: null, expires_at: null,
          secret_available: true, model_allowlist: ["test-" + "a".repeat(130)]}];
        return send({id: "key", api_key: "gw_synthetic", prefix: "gw_demo", expires_at: null});
      }
      if (url.pathname === "/admin/usage" && url.searchParams.get("api_key_id") && !url.searchParams.has("until")) {
        assert.equal(route.request().method(), "GET");
        assert.equal(url.searchParams.get("scope"), "self");
        assert.equal(url.searchParams.has("user_id"), false);
        checks.push(url.searchParams);
        if (holdCheck) { startedCheck(); await holdCheck; }
        return send({requests: guideRows});
      }
      if (url.pathname === "/admin/usage") return send(recent);
      if (url.pathname === "/admin/usage/models") return send({models: [], total: {requests: 0, tokens: 0, original_cost_usd: "0", charged_usd: "0"}});
      if (url.pathname === "/admin/usage/global") return send({summary: {usage: {tokens: 9012345, requests: 2010, original_cost_usd: "109.432100", charged_usd: "127.123456", actual_cost_usd: "128.123456", unpriced_tokens: 45}, pricing_coverage: "0.99", active_users: 7, total_users: 12}});
      if (url.pathname === "/admin/upstream-accounts") return send({accounts: [account, {...account, status: "unavailable"}]});
      if (url.pathname === "/admin/antigravity-accounts") return failAGY ? send({error: {message: "模拟 Antigravity 加载失败"}}, 503) : send({accounts: [account]});
      if (url.pathname === "/admin/anthropic-accounts") return send({accounts: [account]});
      if (url.pathname === "/admin/alerts") return send({alerts: [{Severity: "warning"}]});
      throw new Error(`Unexpected request ${url.pathname}`);
    });
    const load = async path => {
      await page.goto("http://127.0.0.1:8765" + path);
      await page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, initial);
    };
    await load("/manage");
    await page.waitForFunction(() => Object.values(overviewSnapshots).filter(Boolean).length === 5);
    assert.equal(await page.locator(".overview-personal-metrics").isVisible(), false);

    assert.equal(await page.locator("#metric-global-original").textContent(), "≈US$109.43");
    assert.equal(await page.locator("#metric-global-charged").textContent(), "≈US$127.12");
    assert.match(await page.locator("#overview-codex-accounts").textContent(), /1 可用.*1 不可用/);
    assert.match(await page.locator("#overview-antigravity-accounts").textContent(), /1 可用/);
    await page.setViewportSize({width: 390, height: 844});
    await checkFirstScreen(page, ".overview-provider", 3);
    await page.screenshot({path: path.join(screenshots, "overview-management-390.png")});
    await page.setViewportSize({width: 1440, height: 1080});
    failAGY = true;
    await page.evaluate(() => loadOverview());
    assert.match(await page.locator("#overview-antigravity-accounts").textContent(), /加载失败/);
    assert.match(await page.locator("#overview-codex-accounts").textContent(), /1 可用/);
    failAGY = false;
    await load("/");
    await page.waitForFunction(() => Object.values(overviewSnapshots).filter(Boolean).length === 2);
    assert.equal(await page.locator(".overview-management").isVisible(), false);
    assert.equal(await page.locator("#overview-cash").textContent(), "≈Guga\u00a0123.46");
    assert.match(await page.locator("#overview-cash button").getAttribute("title"), /Guga\u00a0123\.456789123456/);
    assert.equal(await page.locator("#metric-original").textContent(), "US$0.0012");
    assert.equal(await page.locator("#metric-charged").textContent(), "< US$0.0001");
    await checkMoneyDialog(page);
    assert.equal(await page.locator("#overview-recent-requests .overview-request-row").count(), 5);
    assert.equal(await page.locator("#onboarding-complete").isVisible(), true);
    assert.ok((await page.locator(".overview-welcome").boundingBox()).height <= 110);
    assert.equal(await page.locator("#overview-failure").isVisible(), true);
    assert.equal(await page.locator("[data-browser-handoff-open]:visible").count(), 0);
    assert.equal((await page.locator("#metric-charged").boundingBox()).y < (await page.locator("#metric-original").boundingBox()).y, true);
    await page.evaluate(() => { billingUserID = "other"; billingDetail = {user: {id: "other"}, cash_balance_usd: "99999"}; upstreamAccountProvider = "antigravity"; });
    await page.locator("#overview-refresh").click();
    await page.waitForFunction(() => document.getElementById("overview-refresh").disabled === false);
    assert.match(await page.locator("#overview-cash button").getAttribute("title"), /Guga\u00a0123\.456789123456/);
    assert.equal(await page.evaluate(() => billingUserID), "other");
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({width, height: width === 1440 ? 1080 : 844});
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `overview overflow at ${width}`);
      if (width === 390) {
        await checkFirstScreen(page, "#metric-requests, #metric-errors", 2);
        assert.ok(await page.locator("[data-overview-billing-refresh], #overview-failure").evaluateAll(buttons =>
          buttons.length === 3 && buttons.every(button => button.offsetHeight >= 44 && button.offsetWidth >= 44)), "usable overview touch targets");
      }
      await page.screenshot({path: path.join(screenshots, `overview-owner-${width}.png`), fullPage: true});
    }
    assert.deepEqual(errors, []);
    assert.equal(await page.locator("#metric-requests").textContent(), "128");
    failAGY = false;
    delayNextBilling = true;
    await page.evaluate(() => { window.pendingOverview = loadOverview(); });
    await page.waitForFunction(() => document.getElementById("overview-subscriptions").getAttribute("aria-busy") === "true");
    while (!releaseBilling) await new Promise((resolve) => setTimeout(resolve, 10));
    actor = "member";
    const countBeforeMember = calls.length;
    await page.evaluate((value) => { renderState({...value, user: {...value.user, id: "member", username: "member", display_name: "成员示例", role: "member"}}); }, initial);
    await page.waitForFunction(() => overviewSnapshots.billing?.user.id === "member");
    releaseBilling();
    await page.evaluate(() => window.pendingOverview);
    assert.equal(await page.evaluate(() => state.user.id), "member", "late 401 cannot invalidate replacement identity");
    assert.equal(await page.locator("#overview-cash").textContent(), "Guga\u00a048.75");
    assert.equal(await page.locator(".overview-management").isVisible(), false);
    assert.deepEqual(calls.slice(countBeforeMember).sort(), ["/admin/billing/me", "/admin/usage"]);
    await page.setViewportSize({width: 390, height: 844});
    await page.screenshot({path: path.join(screenshots, "overview-member-390.png"), fullPage: true});
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.locator("[data-overview-usage]").first().click();
    await page.waitForURL("**/usage");
    assert.equal(await page.locator("#usage-filter [name=user_id]").inputValue(), "");
    actor = "new";
    recent = {summary: {requests: 0}, requests: []};
    await page.evaluate(() => { location.hash = "overview"; });
    await page.locator('[data-section="overview"]').waitFor();
    await page.evaluate((value) => renderState(value), newcomer);
    await page.waitForFunction(() => overviewSnapshots.billing?.user.id === "new" && overviewSnapshots.usage);
    const start = page.locator("#overview-start");
    const progress = (n) => page.waitForFunction((step) => document.getElementById("onboarding-progress").textContent === step + " / 2", n);
    await progress(0);
    for (const width of [1440, 851, 850, 320, 390]) {
      await page.setViewportSize({width, height: 844});
      await page.evaluate((value) => { document.documentElement.dataset.theme = value; }, [850, 390].includes(width) ? "dark" : "light");
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `onboarding overflow at ${width}`);
      assert.ok(await page.evaluate(() => document.querySelector("#onboarding").getBoundingClientRect().bottom <= innerHeight), `steps below fold at ${width}`);
      await page.screenshot({path: path.join(screenshots, `onboarding-${width}.png`), animations: "disabled"});
    }
    await start.click();
    await page.fill("#key-form input[name=name]", "开发凭证");
    await page.click("#key-form button[type=submit]");
    const configure = page.locator("#secret-configure");
    await page.locator("#secret-dialog").waitFor();
    assert.ok(await configure.isHidden());
    await page.evaluate(() => { copyText = async () => { throw new Error("复制未成功"); }; });
    await page.click("#copy-secret");
    await page.getByText("复制未成功").waitFor();
    assert.ok(await configure.isHidden());
    await page.evaluate(() => { copyText = async () => {}; });
    await page.click("#copy-secret");
    await configure.waitFor();
    await page.screenshot({path: path.join(screenshots, "guide-copied.png"), animations: "disabled"});
    assert.equal(await page.locator("#save-secret").innerText(), "稍后配置");
    await configure.click();
    await page.waitForURL("**/guide");
    await page.waitForFunction(() => !document.querySelector("#secret-value").textContent);
    assert.ok(await page.evaluate(() => ![location.href, document.body.textContent, JSON.stringify(localStorage),
      JSON.stringify(sessionStorage)].some(value => value.includes("gw_synthetic"))));
    const keyChoice = page.locator("#guide-check-key"), result = page.locator("#guide-check-result");
    const check = async () => {
      await page.click("#guide-check");
      await page.waitForFunction(() => !document.querySelector("#guide-check").disabled);
    };
    assert.equal(await keyChoice.inputValue(), "key");
    const call = {UserID: actor, APIKeyID: "key", State: "completed", HTTPStatus: 200, RequestedAt: await page.evaluate(() => new Date().toISOString()),
      Endpoint: "responses", Model: "gpt-example", RequestID: "a".repeat(32)};
    guideRows = [{...call, Endpoint: "models"}, {...call, APIKeyID: "other"}, {...call, UserID: "other"},
      {...call, RequestedAt: "2021-10-01T00:00:00Z"}];
    await check();
    assert.match(await result.innerText(), /尚未.*受理/);
    assert.equal(checks.at(-1).get("api_key_id"), "key");
    assert.ok(Date.parse(checks.at(-1).get("from")) <= Date.parse(call.RequestedAt));
    assert.ok(await page.locator("#guide-check-details").isHidden());
    guideRows = [{...call, State: "failed", HTTPStatus: 429}];
    await check();
    assert.match(await result.innerText(), /失败.*429/);
    await page.screenshot({path: path.join(screenshots, "guide-check-failure.png"), animations: "disabled"});
    await page.click("#guide-check-details");
    await page.waitForURL("**/usage");
    assert.equal(await page.locator("#usage-filter [name=api_key_id]").inputValue(), "key");
    assert.equal(await page.locator("#usage-filter [name=model]").inputValue(), "gpt-example");
    await page.goBack();
    await page.waitForURL("**/guide");
    await page.locator("#guide-check").waitFor();
    guideRows = [{...call, RequestedAt: await page.evaluate(() => new Date().toISOString())}];
    await check();
    assert.match(await result.innerText(), /接入已完成/);
    await page.screenshot({path: path.join(screenshots, "guide-check-success.png"), animations: "disabled"});
    await page.evaluate(() => {
      state.api_keys.push({...state.api_keys[0], id:"other", name:"另一个客户端"}, {...state.api_keys[0], id:"inactive", status:"disabled"});
      renderGuide();
    });
    assert.equal(await keyChoice.locator('option[value="inactive"]').count(), 0);
    let release;
    holdCheck = new Promise(resolve => { release = resolve; });
    const started = new Promise(resolve => { startedCheck = resolve; });
    await page.click("#guide-check");
    await started;
    await keyChoice.selectOption("other");
    release();
    holdCheck = null;
    await check();
    assert.equal(checks.at(-1).get("api_key_id"), "other");
    assert.doesNotMatch(await result.innerText(), /接入已完成/);
    await page.evaluate(() => { state.api_keys.splice(1); });
    await page.goBack();
    await page.locator("#overview-onboarding").waitFor();
    await progress(1);
    assert.equal(await page.locator("#secret-value").textContent(), "");
    for (const name of ["codex", "claude", "agy", "opencode"]) {
      await page.click(`[data-setup-client="${name}"]`);
      await page.locator(`#guide-panel-${name}`).waitFor();
      assert.equal(await page.locator(`#guide-tab-${name}`).getAttribute("aria-selected"), "true");
      assert.equal(await page.evaluate(() => scrollY), 0);
      await page.goBack();
      await page.locator("#overview-onboarding").waitFor();
    }
    await start.click();
    await page.locator('[data-section="guide"]').waitFor();
    const offset = await page.evaluate(() => { scrollTo(0, 670); return scrollY; });
    assert.ok(offset > 0);
    await page.evaluate(() => { location.hash = "resources"; });
    await page.locator('[data-section="resources"]').waitFor();
    assert.equal(await page.evaluate(() => scrollY), 0);
    await page.goBack();
    await page.waitForFunction((value) => scrollY === value, offset);
    await page.evaluate(() => { location.hash = "keys"; });
    await page.locator("#resources-keys").waitFor();
    assert.ok(await page.evaluate(() => document.querySelector("#resources-keys").getBoundingClientRect().top < innerHeight));
    const key = page.locator("#keys .key-card");
    assert.match(await key.innerText(), /开发凭证.*|活跃/);
    assert.match(await key.innerText(), /到期：永久有效/);
    assert.equal(await key.getByRole("button", {name: "查看", exact: true}).isVisible(), true);
    assert.equal(await key.locator(".list-detail").isVisible(), false);
    await key.locator("summary").focus();
    await page.keyboard.press("Enter");
    assert.match(await key.locator(".list-detail").innerText(), /未分配[\s\S]*test-aaa/);
    await page.setViewportSize({width: 320, height: 844});
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.screenshot({path: path.join(screenshots, "key-details-320.png"), animations: "disabled"});
    await page.evaluate(() => renderAPIKeys());
    assert.equal(await key.locator(".list-detail").isVisible(), true);
    recent = {summary: {requests: 1}, requests: [usage.requests[3]]};
    await page.evaluate(() => { location.hash = "overview"; });
    await page.waitForFunction(() => document.querySelector("#overview-start").textContent === "查看调用记录");
    await start.click();
    await page.locator('[data-section="usage"]').waitFor();
    assert.equal(await page.locator("#usage-filter [name=api_key_id]").inputValue(), "key");
    recent = usage;
    await page.goBack();
    await page.locator("#onboarding-complete").waitFor();
    assert.equal(await page.locator("#overview-onboarding").isVisible(), false);
    // A second tab disabled the only key. Old successful requests must not keep setup complete.
    const beforeRefresh = calls.length;
    newcomer.api_keys[0].status = "disabled";
    await page.click("#overview-refresh");
    await progress(0);
    await page.waitForFunction(() => !document.getElementById("overview-refresh").disabled);
    assert.deepEqual(calls.slice(beforeRefresh).sort(), ["/admin/billing/me", "/admin/state", "/admin/usage"]);
    newcomer.api_keys[0].status = "active";
    newcomer.api_keys[0].has_successful_request = true;
    recent = {summary: {requests: 0}, requests: []};
    await page.click("#overview-refresh");
    await progress(2);
    await page.waitForFunction(() => !document.getElementById("overview-refresh").disabled);
    assert.equal(await page.locator("#onboarding-complete").isVisible(), true);
    assert.deepEqual(errors, []);
    console.log("Overview browser regression passed; synthetic screenshots:", screenshots);
  } finally { await browser.close(); }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
