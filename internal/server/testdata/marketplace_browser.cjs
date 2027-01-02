"use strict";

// Synthetic fixtures only: no real users, OAuth tokens, keys or sales.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const origin = "http://127.0.0.1:8768";
const output = process.env.SCREENSHOT_DIR || "/tmp/gateway-marketplace-screenshots";
const marketplaceFor = (user) => ({enabled: true, member_suppliers: false, max_accounts_per_user: 5, max_egress_servers_per_user: 2,
  max_plans_per_user: 5, ...(user.role === "owner" ? {pending_reviews: 1} : {})});
const platformPlan = {id: "p1", name: "Codex 月度", platform: true, seller_name: "", description: "", price_usd: "20.000000000000", tier: "month",
  period_days: 31, allowance_usd: "60.000000000000", min_period_count: 1, active: true, version: 2, model_ids: ["family:gpt"],
  providers: [{provider: "codex", official: 4, third_party: 0}], third_party_api: false, own: false};
const sellerPlans = [
  {id: "s1", name: "Alice 的 Claude 周卡", platform: false, seller_name: "Alice", description: "官方 Claude Max 账号，工作日响应快。",
    price_usd: "6.000000000000", tier: "week", period_days: 7, allowance_usd: "15.000000000000", min_period_count: 1, active: true,
    version: 3, model_ids: ["family:claude"], providers: [{provider: "anthropic", official: 2, third_party: 0}], third_party_api: false, own: false},
  {id: "s2", name: "Bob 的 GPT 日卡", platform: false, seller_name: "Bob", description: "含一个 API Key 供应商作为补充。",
    price_usd: "1.500000000000", tier: "day", period_days: 1, allowance_usd: "4.000000000000", min_period_count: 1, active: true,
    version: 1, model_ids: ["family:gpt"], providers: [{provider: "codex", official: 1, third_party: 1}], third_party_api: true, own: false},
];
const billingMe = (user) => ({user: {id: user.id, username: user.username, display_name: user.display_name}, cash_balance_usd: "25.000000000000",
  source_disabled: {day: false, week: false, month: false, cash: false}, cash_preferences: {priority: 100, charge_enabled: true},
  group: null, groups: [], subscriptions: [], ledger_entries: [], pagination: {limit: 50, offset: 0, total: 0, has_more: false, next_offset: 0}});
const myPlans = {
  plans: [
    {...sellerPlans[0], seller_user_id: "alice-id", review_status: "approved", review_note: "", on_sale: true, admin_suspended: false, subscribers: 3},
    {...sellerPlans[0], id: "s3", name: "Alice 的 Codex 月卡", description: "两个 Pro 账号轮换。", price_usd: "18.000000000000", tier: "month",
      period_days: 31, model_ids: ["family:gpt"], seller_user_id: "alice-id", review_status: "rejected", review_note: "请写明每期额度对应的大致请求量。",
      on_sale: false, active: true, admin_suspended: false, subscribers: 0},
    {...sellerPlans[0], id: "s4", name: "Alice 的试用日卡", description: "", price_usd: "0.500000000000", tier: "day", period_days: 1,
      allowance_usd: "1.000000000000", seller_user_id: "alice-id", review_status: "draft", review_note: "", on_sale: false, active: true, admin_suspended: false, subscribers: 0},
  ],
  scopes: {s1: {plan_id: "s1", mode: "selected", revision: 2, updated_at: "2026-11-24T08:00:00Z",
    accounts: [{id: "a000000000000001", provider: "anthropic", label: "Claude Max 主号", usable: true}]}},
  candidates: [{id: "a000000000000001", provider: "anthropic", label: "Claude Max 主号", usable: true},
    {id: "a000000000000002", provider: "anthropic", label: "Claude Max 备用", usable: true}],
};
const sales = (owner) => ({total: 2, summary: {count: 2, buyers: 2, gross_usd: "12.000000000000", commission_usd: "1.200000000000", net_usd: "10.800000000000"},
  sales: [
    {id: 2, kind: "renewal", plan_id: "s1", plan_name: "Alice 的 Claude 周卡", plan_version: 3, buyer_number: 2, period_count: 1, gross_usd: "6.000000000000",
      commission_rate: "0.1", commission_usd: "0.600000000000", net_usd: "5.400000000000", created_at: "2026-11-24T10:00:00Z",
      ...(owner ? {seller_name: "Alice", buyer_name: "Carol"} : {})},
    {id: 1, kind: "purchase", plan_id: "s1", plan_name: "Alice 的 Claude 周卡", plan_version: 3, buyer_number: 1, period_count: 1, gross_usd: "6.000000000000",
      commission_rate: "0.1", commission_usd: "0.600000000000", net_usd: "5.400000000000", created_at: "2026-11-23T10:00:00Z",
      ...(owner ? {seller_name: "Alice", buyer_name: "Dave"} : {})},
  ]});
const soldUsage = (scale) => ({
  models: [{key: "claude-sonnet-4-5", label: "claude-sonnet-4-5", requests: 96 * scale, input_tokens: 710000 * scale, output_tokens: 62000 * scale, charged_usd: `${(6.1 * scale).toFixed(12)}`},
    {key: "claude-haiku-4-5", label: "claude-haiku-4-5", requests: 32 * scale, input_tokens: 230000 * scale, output_tokens: 19000 * scale, charged_usd: `${(1.2 * scale).toFixed(12)}`}],
  accounts: [{key: "a000000000000001", label: "Claude Max 主号", provider: "anthropic", requests: 128 * scale, input_tokens: 940000 * scale, output_tokens: 81000 * scale, charged_usd: `${(7.3 * scale).toFixed(12)}`}],
});
const soldSubscription = (named, id, buyer, name, extra) => ({id, plan_id: "s1", plan_name: "Alice 的 Claude 周卡", name: "Alice 的 Claude 周卡",
  buyer_number: buyer, ...(named ? {buyer_name: name} : {}), enabled: true, period_days: 7, model_ids: ["family:claude"], created_at: "2026-11-23T10:00:00Z", ...extra});
const sold = (named) => ({buyer_names_visible: named, truncated: false, subscriptions: [
  soldSubscription(named, "sub-carol", 2, "Carol", {status: "active", archived: false, period_count: 2, current_period_number: 1,
    allowance_usd: "15.000000000000", remaining_usd: "7.700000000000", period_ends_at: "2026-12-01T10:00:00Z", expires_at: "2026-12-08T10:00:00Z",
    consumed_usd: "7.300000000000", requests: 128, ...soldUsage(1)}),
  soldSubscription(named, "sub-erin", 3, "Erin", {status: "period_exhausted", archived: false, period_count: 4, current_period_number: 2,
    allowance_usd: "15.000000000000", remaining_usd: "0.000000000000", period_ends_at: "2026-12-02T10:00:00Z", expires_at: "2026-12-23T10:00:00Z",
    consumed_usd: "15.000000000000", requests: 256, ...soldUsage(2)}),
  soldSubscription(named, "sub-dave", 1, "Dave", {status: "exhausted", archived: true, period_count: 1, current_period_number: 1,
    allowance_usd: "15.000000000000", remaining_usd: "0.000000000000", expires_at: "2026-11-30T10:00:00Z",
    consumed_usd: "15.000000000000", requests: 301, ...soldUsage(2)}),
]});
const reviews = {
  pending: [{...sellerPlans[1], seller_user_id: "bob-id", seller_trusted: false, review_status: "pending", review_note: "", submitted_at: "2026-11-24T09:00:00Z",
    on_sale: false, admin_suspended: false, subscribers: 0}],
  plans: [
    {...sellerPlans[0], seller_user_id: "alice-id", seller_trusted: false, review_status: "approved", on_sale: true, admin_suspended: false, subscribers: 3},
    {...sellerPlans[1], seller_user_id: "bob-id", seller_trusted: false, review_status: "pending", on_sale: false, admin_suspended: false, subscribers: 0},
  ],
};

async function dashboard(browser, viewport, user, hash, handler) {
  const page = await browser.newPage({viewport, locale: "zh-CN"});
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/*", async route => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(url.origin, origin);
    const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
    if (["/", "/manage", "/balance", "/subscriptions", "/purchase"].includes(url.pathname)) return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
    if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
    for (const [name, contentType] of [["style.css", "text/css"], ["theme.js", "application/javascript"], ["favicon.svg", "image/svg+xml"]]) {
      if (url.pathname === `/static/${name}`) return send(dashboardAsset(name), 200, contentType);
    }
    if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
    if (url.pathname === "/admin/model-catalog") return send({models: [
      {id: "gpt-5.4", group: "GPT"}, {id: "gemini-3-flash", group: "Gemini"}, {id: "claude-sonnet-4-5", group: "Claude"},
    ]});
    const answer = handler(request, url);
    if (answer !== undefined) return send(answer);
    // Other dashboard panels are outside this fixture; the provider routes are not.
    if (url.pathname.startsWith("/admin/market") || url.pathname.startsWith("/admin/me/plans") || url.pathname === "/admin/me/sales" ||
      url.pathname === "/admin/me/sold-subscriptions") {
      throw new Error(`Unexpected fixture request ${request.method()} ${url.pathname}`);
    }
    return send({error: {message: "不在本测试夹具中", code: "fixture_missing"}}, 404);
  });
  await serveDashboardArt(page);
  await page.goto(origin + (hash === "plans" ? "/purchase" : "/manage#" + hash));
  await page.evaluate(value => {window.open = () => null; bindUI(); initializeDateFilters(); renderState(value);},
    {user, recently_verified: true, marketplace: marketplaceFor(user), projects: [], api_keys: [], passkeys: []});
  return {page, errors};
}

async function mobileSales(browser, user) {
  const records = sales(false);
  Object.assign(records.sales[0], {buyer_refund_usd: "2", seller_refund_usd: "1.8", actual_net_usd: "3.6", refunded_period_count: 1});
  Object.assign(records.summary, {buyer_refund_usd: "2", seller_refund_usd: "1.8", actual_net_usd: "9"});
  const {page, errors} = await dashboard(browser, {width: 390, height: 844}, user, "my-plans", (_, url) => {
    if (url.pathname === "/admin/me/plans") return myPlans;
    if (url.pathname === "/admin/me/sales") return records;
    if (url.pathname === "/admin/me/sold-subscriptions") return sold(false);
  });
  const panel = page.locator('[aria-labelledby="my-sales-title"]');
  const body = panel.locator("#my-sales-body");
  await body.getByText("买家 #2", {exact: true}).waitFor({state: "attached"});
  await panel.screenshot({path: path.join(output, "seller-sales-mobile.png")});
  const summary = body.locator("summary").first();
  assert.equal(await body.locator("summary").count(), 2);
  assert.match(await summary.textContent(), /Alice 的 Claude 周卡.*实收.*3\.60/);
  assert.doesNotMatch(await body.innerText(), /抽成|退款|买家/);
  await summary.press("Enter");
  assert.match(await body.innerText(), /买家 #2.*抽成.*10%.*退款.*2\.00.*卖家扣回.*1\.80/s);
  await panel.screenshot({path: path.join(output, "seller-sales-expanded.png")});
  await summary.press("Space");
  assert.doesNotMatch(await body.innerText(), /抽成|退款|买家/);
  await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
  for (const width of [320, 850, 851, 1440, 390]) {
    await page.setViewportSize({width, height: 860});
    if (width <= 850) {
      await summary.waitFor();
      await summary.click();
      assert.ok(await panel.locator(".table-wrap").evaluate(node => node.scrollWidth <= node.clientWidth));
      await summary.click();
    } else {
      await body.locator("tr:first-child td:nth-child(9)").waitFor();
      assert.equal(await body.locator("tr:first-child td").count(), 9);
    }
  }
  assert.deepEqual(errors, []);
  await page.close();
}

async function sellerRecovery(page, name) {
  const plan = page.locator(".billing-plan-card", {hasText: "Alice 的 Claude 周卡"});
  const pending = page.locator("#seller-plan-pending");
  const writes = [];
  await page.route("**/admin/me/plans/s1/listing", async route => {
    writes.push({method: route.request().method(), body: route.request().postData()});
    if (writes.length === 1) return route.abort("failed");
    return route.fulfill({json: {id: "s1", active: false}});
  });
  await plan.getByRole("button", {name: "下架"}).click();
  await pending.waitFor();
  const request = JSON.parse(writes[0].body);
  assert.ok(request.operation_id && (await pending.innerText()).includes(request.operation_id));
  assert.equal(request.active, false);
  assert.equal(await page.locator("#my-plan-create").isDisabled(), true);
  assert.equal(await page.locator("#my-plans-list [data-seller-write]:enabled").count(), 0);
  assert.equal(await plan.getByRole("button", {name: "查看用量"}).isEnabled(), true);
  await page.locator("#my-plans-refresh").click();
  await page.locator("#my-plans-refresh:enabled").waitFor();
  assert.equal(await page.locator("#my-plans-list [data-seller-write]:enabled").count(), 0);
  await page.locator("#seller-plan-check").click();
  await page.locator("#seller-plan-finish:enabled").waitFor();
  assert.equal(writes.length, 1);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await pending.screenshot({path: path.join(output, `marketplace-seller-pending-${name}.png`)});
  await page.evaluate(() => { state.recently_verified = false; state.login_methods = {password: true}; });
  await page.locator("#seller-plan-retry").click();
  await page.locator("#reauth-dialog").waitFor();
  await page.keyboard.press("Escape");
  await page.locator("#seller-plan-retry:enabled").waitFor();
  assert.equal(writes.length, 1);
  await page.evaluate(() => { state.recently_verified = true; });
  await page.locator("#seller-plan-retry").click();
  await pending.waitFor({state: "hidden"});
  assert.deepEqual(writes, [writes[0], writes[0]]);
  assert.equal(await page.locator("#my-plan-create").isEnabled(), true);

  const edits = [];
  await page.route("**/admin/me/plans/s1", async route => {
    edits.push(route.request().postData());
    if (edits.length === 1) return route.abort("failed");
    return route.fulfill({status: 409, json: {error: {code: "billing_plan_changed", message: "changed"}}});
  });
  await plan.getByRole("button", {name: "编辑"}).click();
  await page.waitForSelector("#seller-plan-models .model-picker-choice", {state: "attached"});
  await page.locator('#seller-plan-form .guga-input [name="price_usd"]').fill("7");
  assert.equal(await page.locator('#seller-plan-form .usd-input [name="allowance_usd"]').count(), 1);
  await page.locator("#seller-plan-submit").click();
  await page.locator("#seller-plan-submit", {hasText: "重试原操作"}).waitFor();
  assert.equal(await page.locator('#seller-plan-form .guga-input [name="price_usd"]').isDisabled(), true);
  await page.keyboard.press("Escape");
  await pending.waitFor();
  assert.equal(JSON.parse(edits[0]).price_usd, "7");
  assert.equal(await pending.locator("#seller-plan-pending-summary .guga-mark").count(), 1);
  assert.match(await pending.locator("#seller-plan-pending-summary").textContent(), /每期 Guga\u00a07\.00 · 额度 US\$15\.00/);
  await page.locator("#seller-plan-retry").click();
  await page.locator("#seller-plan-pending-status", {hasText: "套餐版本已变化"}).waitFor();
  assert.deepEqual(edits, [edits[0], edits[0]]);
  await page.locator("#seller-plan-check").click();
  await page.locator("#seller-plan-finish:enabled").waitFor();
  page.once("dialog", dialog => dialog.accept());
  await page.locator("#seller-plan-finish").click();
  await pending.waitFor({state: "hidden"});
  assert.equal(edits.length, 2);

  await page.route("**/admin/me/plans/s1/provider-scope", route => route.abort("failed"));
  await plan.getByRole("button", {name: "供应商范围"}).click();
  await page.locator('#billing-plan-scope-form [name="mode"]').selectOption("all");
  await page.locator("#billing-plan-scope-submit").click();
  await pending.waitFor();
  assert.equal(await page.locator("#seller-plan-retry").isVisible(), false);
  await page.evaluate(() => handleUnauthorized());
  assert.equal(await page.evaluate(() => sellerPlanOperation === null), true);
  assert.equal(await page.locator("#seller-plan-pending-summary").textContent(), "");
}

(async () => {
  fs.mkdirSync(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const carol = {id: "carol-id", role: "member", username: "carol", display_name: "Carol"};
    for (const [name, viewport] of [["desktop", {width: 1440, height: 1080}], ["mobile", {width: 390, height: 844}]]) {
      const writes = [];
      const {page, errors} = await dashboard(browser, viewport, carol, "plans", (request, url) => {
        if (request.method() !== "GET") writes.push({path: url.pathname, method: request.method(), body: request.postDataJSON()});
        if (url.pathname === "/admin/billing/plans") return {plans: [platformPlan]};
        if (url.pathname === "/admin/market/plans") return {plans: [platformPlan, ...sellerPlans]};
        if (url.pathname === "/admin/billing/me") return billingMe(carol);
        if (url.pathname === "/admin/billing/me/purchases") return {plan: sellerPlans[1], period_count: 1, total_usd: "1.500000000000",
          balance_usd: "23.500000000000", subscription: {id: "sub-1"}, ledger: {id: 9}};
        return undefined;
      });
      await page.evaluate(() => loadBillingDashboard());
      await page.locator(".billing-plan-card", {hasText: "卖家：Bob"}).waitFor();
      await page.locator(".billing-plan-card", {hasText: "含第三方 API 供应商"}).waitFor();
      // The buyer page carries the buyer sub-slogan.
      assert.equal(await page.locator('[data-section="plans"] .page-slogan').textContent(), "按使用量和模型范围，选择适合你的套餐。");
      assert.ok(await page.locator('[data-section="plans"] .page-slogan').isVisible());
      assert.equal(await page.title(), "选购套餐 · 水源喵");
      await page.screenshot({path: path.join(output, `marketplace-member-${name}.png`), fullPage: true});
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      await page.locator(".billing-plan-card", {hasText: "Bob 的 GPT 日卡"}).getByRole("button", {name: "购买订阅"}).click();
      await page.locator("#billing-purchase-dialog").waitFor({state: "visible"});
      await page.locator("#billing-purchase-third-party").waitFor({state: "visible"});
      assert.equal(await page.locator("#billing-purchase-plan .guga-mark").count(), 1);
      assert.equal(await page.locator(".purchase-balance .guga-mark").count(), 3);
      await page.waitForTimeout(400); // let the dialog finish fading in
      await page.screenshot({path: path.join(output, `marketplace-purchase-consent-${name}.png`)});
      if (name === "desktop") {
        await page.locator("#billing-purchase-form input[name=confirmed]").check();
        await page.getByRole("button", {name: "确认购买"}).click();
        await page.locator("#billing-purchase-form .form-message", {hasText: "第三方 API"}).waitFor();
        assert.equal(writes.length, 0);
        await page.locator("#billing-purchase-form input[name=acknowledge_third_party]").check();
        await page.getByRole("button", {name: "确认购买"}).click();
        await page.locator("#billing-purchase-dialog").waitFor({state: "hidden"});
        assert.deepEqual({...writes[0], body: {...writes[0].body, operation_id: "x"}}, {path: "/admin/billing/me/purchases", method: "POST",
          body: {plan_version: 1, period_count: 1, quantity: 1, plan_id: "s2", acknowledge_third_party: true, operation_id: "x"}});
      }
      assert.deepEqual(errors, []);
      await page.close();
    }

    const alice = {id: "alice-id", role: "member", username: "alice", display_name: "Alice"};
    await mobileSales(browser, alice);
    for (const [name, viewport] of [["desktop", {width: 1440, height: 1080}], ["mobile", {width: 390, height: 844}]]) {
      const {page, errors} = await dashboard(browser, viewport, alice, "my-plans", (request, url) => {
        if (url.pathname === "/admin/me/plans") return myPlans;
        if (url.pathname === "/admin/me/sales") return sales(false);
        if (url.pathname === "/admin/me/sold-subscriptions") return sold(false);
        if (url.pathname === "/admin/me/plans/s1/usage") return {plan_id: "s1", subscribers: 3, consumed_usd: "9.300000000000",
          accounts: [{account_id: "a000000000000001", label: "Claude Max 主号", provider: "anthropic", requests: 128, input_tokens: 940000, output_tokens: 81000, charged_usd: "9.300000000000"}]};
        return undefined;
      });
      await page.locator(".billing-plan-card", {hasText: "驳回原因"}).waitFor();
      assert.equal(await page.title(), "我出售的套餐 · 水源喵");
      assert.equal(await page.locator("#my-plans-title").textContent(), "我出售的套餐");
      assert.match(await page.locator('[data-section="my-plans"] .callout').innerText(), /受信任.*自动通过/);
      assert.equal(await page.locator("#seller-on-sale").textContent(), "1 款");
      assert.equal(await page.locator("#seller-sold").textContent(), "3 份");
      assert.equal(await page.locator("#seller-net .guga-mark").count(), 1);
      const filters = page.getByRole("group", {name: "套餐状态", exact: true});
      await filters.getByRole("button", {name: "在售"}).click();
      assert.equal(await page.locator("#my-plans-list .seller-plan").count(), 1);
      assert.equal(await filters.getByRole("button", {name: "在售"}).getAttribute("aria-pressed"), "true");
      await filters.getByRole("button", {name: "待审核"}).click();
      assert.match(await page.locator("#my-plans-list").textContent(), /没有符合当前状态的套餐/);
      await filters.getByRole("button", {name: "全部"}).click();
      assert.equal(await page.locator("#my-plans-list .seller-plan").count(), 3);
      await page.locator("#my-sales-body", {hasText: "买家 #2"}).waitFor();
      await page.locator(".billing-plan-card", {hasText: "Alice 的 Claude 周卡"}).getByRole("button", {name: "查看用量"}).click();
      await page.locator("#my-plan-usage-body", {hasText: "Claude Max 主号"}).waitFor();
      assert.match(await page.locator("#my-plan-usage-summary").textContent(), /已消耗额度 US\$9\.30/);
      assert.match(await page.locator("#my-plan-usage-body").textContent(), /US\$9\.30/);
      assert.equal(await page.locator("#my-sales-summary .guga-mark").count(), 3);
      assert.equal(await page.locator("#my-sales-body .guga-mark").count(), 6);
      assert.match(await page.locator("#my-sold-summary").textContent(), /累计消耗 US\$37\.30/);
      assert.equal(await page.locator("#my-sold-list .subscription-remaining").first().textContent(), "US$7.70");
      assert.equal(await page.locator("#my-sold-list .guga-mark").count(), 0);
      assert.equal(await page.locator("#my-sales-body", {hasText: "Carol"}).count(), 0);
      // Sold subscriptions: two in use, the used-up one archived; buyers by number only.
      await page.locator("#my-sold-list .sold-subscription", {hasText: "买家 #2"}).waitFor();
      assert.equal(await page.locator("#my-sold-list .sold-subscription").count(), 2);
      assert.equal(await page.locator("#my-sold-archive-list .sold-subscription").count(), 1);
      assert.equal(await page.locator("#my-sold-list", {hasText: "Carol"}).count(), 0);
      assert.equal(await page.locator("#my-sold-archive-summary").textContent(), "归档（1）");
      // Seller pages carry the seller sub-slogan.
      assert.equal(await page.locator('[data-section="my-plans"] .page-slogan').textContent(), "发布套餐，查看销售收入。");
      assert.ok(await page.locator('[data-section="my-plans"] .page-slogan').isVisible());
      await page.screenshot({path: path.join(output, `marketplace-my-plans-${name}.png`), fullPage: true});
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (name === "desktop") {
        await page.setViewportSize({width: 1440, height: 1500});
        await page.getByRole("button", {name: "发布套餐"}).click();
        await page.locator("#seller-plan-dialog").waitFor({state: "visible"});
        assert.ok(await page.locator('#seller-plan-form [name="use_own_quota"]').isChecked());
        assert.match(await page.locator("#seller-plan-quota-help").innerText(), /无需额外挂载账号/);
        await page.waitForSelector("#seller-plan-models .model-picker-choice", {state: "attached"});
        await page.locator("#seller-plan-models .model-picker-brand").first().evaluate((group) => { group.open = true; });
        await page.locator("#seller-plan-models").getByLabel("GPT 全系", {exact: true}).check();
        await page.waitForTimeout(400);
        await page.screenshot({path: path.join(output, `marketplace-seller-editor-${name}.png`)});
        let prompt = "";
        page.once("dialog", (dialog) => { prompt = dialog.message(); return dialog.accept(); });
        await page.keyboard.press("Escape");
        await page.locator("#seller-plan-dialog").waitFor({state: "hidden"});
        assert.match(prompt, /放弃修改/);
      }
      await sellerRecovery(page, name);
      assert.deepEqual(errors, []);
      await page.close();
      // With the Owner's permission, buyer names show beside the numbers.
      const named = await dashboard(browser, viewport, alice, "my-plans", (request, url) => {
        if (url.pathname === "/admin/me/plans") return myPlans;
        if (url.pathname === "/admin/me/sales") return {...sales(false), buyer_names_visible: true,
          sales: sales(true).sales.map(({seller_name, ...sale}) => sale)};
        if (url.pathname === "/admin/me/sold-subscriptions") return sold(true);
        return undefined;
      });
      await named.page.locator("#my-sold-list .sold-subscription", {hasText: "Carol（买家 #2）"}).waitFor();
      await named.page.locator("#my-sales-body", {hasText: "Carol（买家 #2）"}).waitFor();
      const soldPanel = named.page.locator('[aria-labelledby="my-sold-title"]');
      await soldPanel.locator("details.subscription-period-details").first().evaluate((node) => { node.open = true; });
      await named.page.locator("#my-sold-archive").evaluate((node) => { node.open = true; });
      // A full-page capture clipped to the panel keeps the sticky header and
      // the skip link at the top of the page instead of over the cards.
      await named.page.evaluate(() => { document.activeElement?.blur?.(); scrollTo(0, 0); });
      const box = await soldPanel.evaluate((node) => { const r = node.getBoundingClientRect(); return {x: r.x + scrollX, y: r.y + scrollY, width: r.width, height: r.height}; });
      await named.page.screenshot({path: path.join(output, `marketplace-sold-subscriptions-${name}.png`), fullPage: true, clip: box});
      assert.ok(await named.page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      assert.deepEqual(named.errors, []);
      await named.page.close();
    }

    const owner = {id: "owner-id", role: "owner", username: "owner", display_name: "管理员"};
    for (const [name, viewport] of [["desktop", {width: 1440, height: 1080}], ["mobile", {width: 390, height: 844}]]) {
      for (const plan of reviews.plans) plan.seller_trusted = false;
      const writes = [];
      const {page, errors} = await dashboard(browser, viewport, owner, "market", (request, url) => {
        if (request.method() !== "GET") writes.push({path: url.pathname, method: request.method(), body: request.postDataJSON()});
        if (url.pathname === "/admin/market/settings") return {enabled: true, commission_rate: "0.1", max_accounts_per_user: 5, max_plans_per_user: 3,
          allow_member_suppliers: false, max_egress_servers_per_user: 2, sellers_see_buyer_names: true, revision: 7, updated_at: "2026-11-24T08:00:00Z"};
        if (url.pathname === "/admin/market/reviews") return reviews;
        if (url.pathname === "/admin/market/sales") return sales(true);
        if (url.pathname === "/admin/market/sellers/bob-id/trust" && request.method() === "PUT") {
          for (const plan of reviews.plans) if (plan.seller_user_id === "bob-id") plan.seller_trusted = request.postDataJSON().trusted;
          return {seller_user_id: "bob-id", trusted: request.postDataJSON().trusted};
        }
        if (url.pathname === "/admin/market/reviews/s2") return {...reviews.pending[0], review_status: "rejected"};
        return undefined;
      });
      await page.locator("#market-reviews-list .billing-plan-card", {hasText: "Bob 的 GPT 日卡"}).waitFor();
      await page.locator("#market-sales-body", {hasText: "Carol"}).waitFor();
      assert.equal(await page.locator("#market-sales-summary .guga-mark").count(), 3);
      assert.equal(await page.locator("#market-sales-body .guga-mark").count(), 6);
      assert.equal(await page.locator("#market-review-badge").textContent(), "1");
      assert.ok(await page.locator("#market-settings-form input[name=sellers_see_buyer_names]").isChecked());
      const bobRow = page.locator("#market-seller-plans-body tr", {hasText: "Bob 的 GPT 日卡"});
      await bobRow.getByRole("button", {name: "强制下架"}).click();
      await bobRow.locator(".action-feedback", {hasText: "请填写原因"}).waitFor();
      assert.equal(writes.length, 0);
      await bobRow.getByRole("button", {name: "设为信任成员"}).click();
      await page.locator("#market-message", {hasText: "已信任卖家「Bob」"}).waitFor();
      assert.deepEqual(writes[0], {path: "/admin/market/sellers/bob-id/trust", method: "PUT", body: {trusted: true}});
      await page.locator("#market-seller-plans-body tr", {hasText: "Bob 的 GPT 日卡"}).getByRole("button", {name: "取消信任"}).waitFor();
      assert.equal(await page.locator(".action-feedback").count(), 0);
      await page.screenshot({path: path.join(output, `marketplace-owner-${name}.png`), fullPage: true});
      await page.locator('[aria-labelledby="market-seller-plans-title"]').screenshot({path: path.join(output, `marketplace-owner-trust-${name}.png`)});
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (name === "desktop") {
        await page.locator(".market-review-note").fill("请说明第三方 API 供应商的来源。");
        await page.locator("#market-reviews-list").getByRole("button", {name: "驳回"}).click();
        await page.locator("#market-message", {hasText: "已驳回"}).waitFor();
        assert.deepEqual(writes[1], {path: "/admin/market/reviews/s2", method: "POST",
          body: {decision: "reject", note: "请说明第三方 API 供应商的来源。", version: 1}});
      }
      assert.deepEqual(errors, []);
      await page.close();
    }
    console.log("Marketplace browser: member catalog and third-party consent, seller plans with sales, usage and sold subscriptions, Owner review and sales, desktop/mobile passed");
  } finally { await browser.close(); }
})().catch(error => {console.error(error); process.exitCode = 1;});
