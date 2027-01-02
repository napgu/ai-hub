"use strict";
// Every request is intercepted; screenshots and identities contain synthetic data only.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const {dashboardAsset, keyChannels, serveDashboardArt, trendFixture} = require("./dashboard-assets.cjs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots/ui-refresh");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const origin = "http://127.0.0.1:8765";
const owner = {id: "owner", username: "owner", display_name: "团队管理员", role: "owner", status: "active"};
const member = {id: "member", username: "lin", display_name: "林同学", role: "member", status: "active"};
const monitorID = "0123456789abcdef".repeat(2);
const initial = (user) => ({user, recently_verified: true, login_methods: {password: true}, passkeys: [], projects: [],
  api_keys: [{id: "key", name: "工作凭证", key_prefix: "gw_test", status: "active", has_successful_request: true, last_used_at: "2026-09-29T08:00:00Z"}]});
const request = {requested_at: "2026-09-29T08:15:00Z", completed_at: "2026-09-29T08:16:00Z", request_id: "request-1", user_id: "member", username: "lin", display_name: "林同学",
  model: "gpt-6-astra", state: "completed", http_status: 200, api_key_id: "key", input_tokens: 4200, output_tokens: 760,
  upstream_account_id: "codex-1", upstream_masked_email: "de***@example.test", conversation_hash: "conv-abcdefghijklmnopqrstuv"};
const requests = Array.from({length: 7}, (_, i) => ({...request, request_id: `request-${i}`, model: i === 1 ? "gemini-3.1-pro-high" : request.model, state: i === 2 ? "failed" : "completed", http_status: i === 2 ? 429 : 200}));
const usage = {summary: {requests: 248, tokens: 987650, error_rate: 0.024, charged_usd: "4.00235000", cache_rate: 0.62}, requests};
const account = (provider, i) => ({id: `${provider}-${i}`, display_name: i === 1 ? "开发团队主账号" : "备用账号", email_masked: `de***${i}@example.test`, plan: provider === "codex" ? "Plus" : "Antigravity",
  status: i === 1 ? "available" : "unavailable", cliproxy_status: "active", gateway_manual_status: i === 1 ? "enabled" : "manual_disabled", gateway_quota_status: "available", can_manage: true,
  allocation_weight: 1, concurrent_limit: 4, rolling_cost_usd: i === 1 ? "12.345678" : "4.00001", rolling_cost_share: "0.75", target_share: "0.5", access_mode: "shared", authorized_user_ids: [], request_count: 248, input_tokens: 88000, output_tokens: 7650});
const billing = (user) => ({user, cash_balance_usd: user.id === "owner" ? "123.456789" : "9.876543", source_disabled: {day: false, week: true, month: false, cash: false},
  subscriptions: {day: {enabled: true, quota_usd: "20.000000", remaining_usd: "12.000001", period_count: 3, current_period_number: 1, period_started_at: "2099-09-29T00:00:00Z", period_ends_at: "2099-09-30T00:00:00Z", expires_at: "2099-10-02T00:00:00Z"},
    month: {enabled: true, quota_usd: "200", remaining_usd: "165.25", period_count: 0, current_period_number: 2, period_started_at: "2099-09-01T00:00:00Z", period_ends_at: "2099-10-02T00:00:00Z", expires_at: null}},
  ledger_entries: [{id: "ledger-1", created_at: "2026-09-29T08:15:00Z", type: "usage_charge", amount_usd: "-0.012345678", reason: "合成请求费用", actor_username: "system"}], pagination: {offset: 0, limit: 50, has_more: false}});

// Playwright's :visible includes links clipped by their scroll container.
function drawerSnapshot() {
  const body = document.querySelector("#sidebar .navigation-body");
  const clip = body.getBoundingClientRect();
  const inside = (node) => {
    const box = node.getBoundingClientRect();
    // Chromium rounds scrollIntoView offsets to the nearest device pixel.
    return box.width > 0 && box.top >= Math.max(0, clip.top) - .5 && box.bottom <= Math.min(innerHeight, clip.bottom) + .5 &&
      box.left >= Math.max(0, clip.left) && box.right <= Math.min(innerWidth, clip.right);
  };
  const close = byId("navigation-close").getBoundingClientRect();
  return {
    views: all("#nav-sections a[data-view]").filter(inside).map(a => a.dataset.view),
    account: inside(body.querySelector('[data-view="security"]')),
    active: all('#sidebar [aria-current="page"]').find(inside)?.dataset.view,
    switches: all("#sidebar .switch-workspace").filter(a => a.getClientRects().length).map(a => a.getAttribute("href")),
    small: all("#sidebar :is(a,button,input)").filter(node => {
      const box = node.getBoundingClientRect();
      return box.width && (box.width < 44 || box.height < 44);
    }).map(node => node.id || node.textContent),
    overflow: body.scrollWidth > body.clientWidth || byId("sidebar").scrollWidth > byId("sidebar").clientWidth,
    close: close.top >= byId("gateway-maintenance").getBoundingClientRect().bottom && close.bottom <= innerHeight,
    logout: inside(byId("logout")),
    scroll: body.scrollTop,
  };
}

async function checkDrawer(page, manage) {
  const measured = {};
  // Single-column rows keep each label beside its icon and a 44px touch target.
  for (const [width, height, minimum] of [[320, 568, 5], [360, 640, 6], [390, 844, 10]]) {
    await page.setViewportSize({width, height});
    await page.click("#navigation-toggle");
    const result = await page.evaluate(drawerSnapshot);
    measured[width] = result.views.length;
    assert.ok(result.views.length >= minimum, `${width}×${height} fully visible: ${result.views}`);
    assert.equal(await page.locator("#nav-sections a[data-view]:visible").count(), manage ? 23 : 11);
    if (!manage) {
      const links = await page.locator("#nav-sections a[data-view]:visible").allTextContents();
      assert.deepEqual(links, ["概览", "API 密钥", "我的渠道", "使用统计", "选购套餐", "我的订阅", "账户余额", "我的卡包", "抽卡", "接入指南", "账号管理"]);
    }
    assert.deepEqual(await page.locator('#links-operations a:is([data-view="site-settings"],[data-view="gateway-settings"]):visible').allTextContents(),
      manage ? ["界面设置", "网关设置"] : []);
    assert.deepEqual(result.switches, manage ? ["/"] : []);
    assert.deepEqual(result.small, []);
    assert.equal(result.overflow, false);
    if (width === 320) await page.screenshot({path: path.join(screenshots, manage ? "navigation-manage-small.png" : "navigation-user-small.png")});
    await page.click("#navigation-close");
  }
  if (manage) {
    await page.evaluate(() => {
      renderGatewayStatus(false);
      state.marketplace = {enabled: true, pending_reviews: 93};
      renderMarketReviewBadge();
    });
    for (const [width, height] of [[360, 580], [360, 581], [844, 390]]) {
      await page.setViewportSize({width, height});
      await page.click("#navigation-toggle");
      assert.equal((await page.evaluate(drawerSnapshot)).active, "overview");
      await page.keyboard.press("Shift+Tab");
      const result = await page.evaluate(drawerSnapshot);
      assert.ok(result.logout && result.close && result.scroll > 0 && !result.overflow, `drawer with maintenance banner at ${width}×${height}`);
      assert.ok(await page.locator("#market-review-badge").evaluate(node =>
        node.clientHeight > 0 && node.scrollHeight <= node.clientHeight), "pending review count fits on a single line");
      await page.click("#navigation-close");
    }
    await page.evaluate(() => {
      renderGatewayStatus(true);
      delete state.marketplace;
      renderMarketReviewBadge();
    });
    await page.setViewportSize({width: 390, height: 568});
    // Changes in sticky header height must not trigger scroll anchoring loops.
    const stable = await page.evaluate(async () => {
      const y = Math.ceil(Math.max(360, innerHeight * .65));
      scrollTo(0, y);
      for (let i = 0; i < 5; i++) {
        await new Promise(requestAnimationFrame);
        if (scrollY !== y) return false;
      }
      return byId("page-tools").getClientRects().length > 0;
    });
    assert.ok(stable, "scroll position stays at the tools threshold");
    await page.evaluate(() => scrollTo(0, 0));
  }
  return measured;
}

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1080}, locale: "zh-CN", colorScheme: process.env.BROWSER_COLOR_SCHEME || "light"});
    const errors = [], reads = [];
    let identity = owner, failAGY = false, monitorReads = 0;
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (message) => { if (message.type() === "error" && !message.text().includes("503")) errors.push(message.text()); });
    await page.route("**/*", async (route) => {
      const req = route.request(), url = new URL(req.url());
      assert.equal(url.origin, origin);
      const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (url.pathname === "/admin/egress-servers") return send({servers: [], version: 1, runtime: {ready: true, applied_version: 1}});
      if (["/", "/manage", "/keys", "/channels", "/balance", "/subscriptions", "/usage", "/guide", "/account"].includes(url.pathname)) return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
      if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
      if (url.pathname === "/static/style.css") return send(dashboardAsset("style.css"), 200, "text/css");
      if (url.pathname === "/static/theme.js") return send(fs.readFileSync(path.join(assets, "theme.js"), "utf8"), 200, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(fs.readFileSync(path.join(assets, "favicon.svg"), "utf8"), 200, "image/svg+xml");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      reads.push(url.pathname);
      if (url.pathname === "/admin/api-keys/channels") return send(keyChannels);
      if (url.pathname === "/admin/state") return send(initial(identity));
      if (url.pathname === "/admin/billing/me") return send(billing(identity));
      if (url.pathname === "/admin/billing/users") return send({users: [owner, member]});
      if (url.pathname === "/admin/usage" && url.searchParams.has("user_id")) {
        assert.equal(identity.id, owner.id);
        assert.equal(url.searchParams.get("scope"), "manage");
        assert.equal(url.searchParams.get("user_id"), member.id);
        assert.equal(url.searchParams.get("model"), request.model);
        return send({summary: {requests: 1}, requests: [{...requests[2], request_id: monitorID}]});
      }
      if (url.pathname === "/admin/usage") return send({...usage, requests: requests.map((row) => ({...row, user_id: identity.id}))});
      if (url.pathname === "/admin/usage/trend") {
        assert.equal(url.searchParams.get("scope"), "self");
        assert.equal(url.searchParams.getAll("boundary").length, 31);
        return send(trendFixture());
      }
      if (url.pathname === "/admin/usage/models") return send({models: [], total: {requests: 0, tokens: 0, charged_usd: "0"}});
      if (url.pathname === "/admin/usage/global") return send({summary: {usage: {tokens: 87654321, requests: 21456, actual_cost_usd: "246.12345", unpriced_tokens: 1200}, pricing_coverage: 0.987, active_users: 12, total_users: 16}});
      if (url.pathname === "/admin/alerts") return send({alerts: [{severity: "warning"}]});
      if (url.pathname === "/admin/monitoring") {
        const update = {...requests[2], request_id: monitorID, http_status: 500 + ++monitorReads};
        return send({sampled_at: new Date().toISOString(), recent: [update, ...requests.filter((row) => row !== requests[2])], failures: [update]});
      }
      if (/^\/admin\/(upstream|antigravity|anthropic)-accounts(?:\/concurrency)?$/.test(url.pathname)) {
        const provider = url.pathname.includes("antigravity") ? "antigravity" : url.pathname.includes("anthropic") ? "anthropic" : "codex";
        if (provider === "antigravity" && failAGY) return send({error: {message: "模拟 Antigravity 暂不可用"}}, 503);
        if (url.pathname.endsWith("concurrency")) return send({sampled_at: new Date().toISOString(), accounts: [1, 2].map((i) => ({id: `${provider}-${i}`, active_requests: i}))});
        return send({accounts: [account(provider, 1), account(provider, 2)], until: new Date().toISOString()});
      }
      throw new Error(`Unexpected fixture request: ${req.method()} ${url.pathname}`);
    });
    await serveDashboardArt(page);
    const initialize = async (value = initial(identity)) => page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, value);
    const overviewSettled = () => page.waitForFunction(() => [...document.querySelectorAll('[data-section="overview"] [aria-busy]')].every((n) => !n.getClientRects().length || n.getAttribute("aria-busy") !== "true"));
    const accountSettled = () => page.waitForFunction(() => !upstreamAccountListLoading && upstreamAccounts.length > 0);
    const capture = async (options) => { await page.evaluate(() => { document.activeElement?.blur(); window.scrollTo(0, 0); }); await page.screenshot(options); };
    const noOverflow = async (label) => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, label);
    const navigate = async (hash) => { await page.evaluate((value) => { location.hash = value; }, hash); await page.waitForFunction((value) => document.querySelector(`[data-section="${value}"]`)?.classList.contains("hidden") === false, hash); };
    // Owner login consumes the marker in this document, before laying out the sidebar.
    await page.goto(`${origin}/#signed-in`); await initialize(); await overviewSettled();
    assert.equal(page.url(), origin + "/manage");
    assert.equal(await page.locator("#lake-fold").getAttribute("aria-controls"), "sidebar");
    assert.equal(await page.locator('#sidebar .profile [data-view="security"]').isVisible(), true);
    assert.equal(await page.locator('#links-billing [data-view="usage"]').isVisible(), true);
    reads.length = 0;
    await page.goto(`${origin}/#overview`); await initialize(); await overviewSettled();
    assert.equal(await page.locator(".overview-request-row").count(), 5);
    assert.match(await page.locator("#overview-cash button").getAttribute("title"), /123\.456789/);
    assert.equal(await page.locator(".overview-management").isVisible(), false);
    assert.equal(await page.locator("#sidebar").isVisible(), false);
    assert.deepEqual(reads.sort(), ["/admin/billing/me", "/admin/usage", "/admin/usage/models", "/admin/usage/trend"]);
    await page.click(".user-navigation [data-view=channels]");
    await page.waitForURL(origin + "/channels");
    await page.locator("#my-channels").getByText("标准渠道").waitFor();
    assert.equal(await page.locator(".user-navigation [data-view=channels]").getAttribute("aria-current"), "page");
    const balanceTab = page.locator(".user-navigation").getByRole("link", {name: "账户余额"});
    await balanceTab.click();
    await page.waitForURL(origin + "/balance");
    assert.equal(await balanceTab.getAttribute("aria-current"), "page");
    await page.click(".user-navigation [data-view=usage]");
    await page.waitForURL(origin + "/usage");
    assert.equal(await balanceTab.getAttribute("aria-current"), null);
    await page.click("#usage-details-toggle");
    await page.waitForFunction(() => !!document.getElementById("csv-link").href);
    assert.equal(new URL(await page.locator("#csv-link").evaluate((a) => a.href)).searchParams.get("scope"), "self");
    assert.equal(await page.locator("#global-tab").isVisible(), false);
    assert.equal(await page.locator("#usage-rows").getByText("de***@example.test").count(), 0);
    await page.click(".user-navigation [data-view=overview]");
    await overviewSettled();
    await page.setViewportSize({width: 390, height: 844});
    await page.click("#navigation-toggle");
    assert.deepEqual((await page.evaluate(drawerSnapshot)).switches, ["/manage"]);
    await page.click("#navigation-close");
    await page.click("#profile-menu summary");
    assert.deepEqual(await page.locator("#profile-menu a[href='/manage']:visible").allTextContents(), ["管理中心"]);
    await page.keyboard.press("Escape");
    await page.setViewportSize({width: 1440, height: 1080});
    await page.click("#lake-fold");
    assert.equal(await page.locator("#lake-fold").getAttribute("aria-expanded"), "false");
    assert.equal(await page.locator("#lake-links a span").first().isVisible(), false);
    await page.click("#lake-fold");
    await page.locator("#lake-rail").getByRole("link", {name: "管理中心"}).click();
    await page.waitForURL(origin + "/manage"); await initialize(); await overviewSettled();
    assert.equal(await page.locator(".overview-personal-metrics").isVisible(), false);
    assert.match(await page.locator("#overview-codex-accounts").textContent(), /1 可用/);
    assert.equal(await page.locator("#onboarding").isVisible(), false);
    await noOverflow("desktop overview");
    await page.click("#lake-fold");
    assert.equal(await page.locator("#sidebar").isVisible(), false);
    await page.click("#lake-fold");
    assert.equal(await page.locator("#sidebar").isVisible(), true);
    await capture({path: path.join(screenshots, "overview-owner-desktop.png"), fullPage: true});
    const search = page.locator("#nav-search");
    assert.deepEqual(await page.locator(".nav-group-title:visible").allTextContents(),
      ["管理中心", "用量与套餐", "用户管理", "模型与供应商", "定价与商城", "系统运维"]);
    await page.click("#nav-management");
    const invitations = page.locator('#nav-sections [data-view="invitations"]');
    assert.equal(await invitations.isVisible(), false);
    await search.fill("审核");
    assert.equal(await invitations.isVisible(), true);
    await page.keyboard.press("Escape");
    assert.equal(await invitations.isVisible(), false);
    await page.click("#nav-fold");
    assert.equal(await page.locator("#nav-sections a:visible").count(), 0);
    await search.fill("出口服务器");
    await search.press("Enter");
    await page.locator('#nav-sections [data-view="egress-servers"].active:visible').waitFor();
    await page.click("#nav-fold");
    await page.click("#nav-fold");
    await search.fill("邀请与恢复");
    await search.press("Enter");
    await page.locator('[data-section="security"]').waitFor();
    await search.fill("API Key");
    assert.equal(await page.locator("#nav-empty").isVisible(), true);
    await search.press("Escape");
    await page.click('[data-shortcut="monitoring"]');
    await page.locator('[data-section="monitoring"]').waitFor();
    await navigate("overview");
    await overviewSettled();
    await page.evaluate((value) => { billingUserID = value.user.id; renderBillingDetail(value); upstreamAccountProvider = "antigravity"; }, billing(member));
    assert.equal(await page.locator("#overview-cash").isVisible(), false);
    failAGY = true; await page.locator("#overview-admin-refresh").click(); await overviewSettled();
    assert.match(await page.locator("#overview-antigravity-accounts").textContent(), /加载失败/);
    assert.match(await page.locator("#overview-codex-accounts").textContent(), /1 可用/);
    failAGY = false;
    const manageViews = await checkDrawer(page, true);
    await page.setViewportSize({width: 390, height: 844});
    await page.locator("#navigation-toggle").click();
    assert.equal(await page.evaluate(() => document.querySelector(".workspace").inert), true);
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-close");
    assert.ok((await page.locator("#logout").boundingBox()).height >= 44);
    await noOverflow("drawer");
    await capture({path: path.join(screenshots, "navigation-mobile.png")});
    await page.focus("#navigation-close");
    await page.keyboard.press("Shift+Tab");
    assert.equal(await page.evaluate(() => document.activeElement.id), "logout");
    await page.keyboard.press("Tab");
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-close");
    await search.fill("不存在的菜单");
    assert.equal(await page.locator("#nav-empty").isVisible(), true);
    await page.keyboard.press("Escape");
    assert.equal(await page.evaluate(() => navigationDrawerOpen), true);
    await page.keyboard.press("Escape");
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-toggle");
    assert.equal(await page.evaluate(() => document.querySelector(".workspace").inert), false);
    await page.locator("#navigation-toggle").click();
    await page.locator("#navigation-close").click();
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-toggle");
    await page.locator("#navigation-toggle").click();
    await page.locator("#navigation-backdrop").click({position: {x: 385, y: 200}});
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-toggle");
    // Search from the bottom, then reopen a deep destination and the profile entry.
    await page.click("#navigation-toggle");
    await page.keyboard.press("Shift+Tab");
    for (const [term, view] of [["请求监控", "monitoring"], ["邀请与恢复", "security"]]) {
      await search.fill(term);
      const result = await page.evaluate(drawerSnapshot);
      assert.equal(result.scroll, 0);
      assert.ok(view === "security" ? result.account : result.views.includes(view));
      for (const key of ["Enter", "Escape"]) await search.dispatchEvent("keydown", {key, isComposing: true});
      assert.equal(await search.inputValue(), term);
      assert.equal(await page.evaluate(() => navigationDrawerOpen), true);
      await search.press("Enter");
      await page.locator(`[data-section="${view}"]`).waitFor();
      assert.equal(await page.evaluate(() => document.activeElement.id), "content");
      await page.click("#navigation-toggle");
      assert.equal((await page.evaluate(drawerSnapshot)).active, view);
      if (view === "monitoring") {
        await page.setViewportSize({width: 851, height: 620});
        await page.waitForFunction(() => !navigationDrawerOpen);
        assert.ok(await page.evaluate(() => {
          const clip = byId("nav-sections").getBoundingClientRect();
          const item = document.activeElement.getBoundingClientRect();
          return document.activeElement.dataset.view === "monitoring" && item.top >= clip.top && item.bottom <= clip.bottom;
        }), "focused destination is visible in the desktop sidebar");
        await page.setViewportSize({width: 390, height: 844});
        await page.click("#navigation-toggle");
      }
    }
    await search.fill("系统运维");
    await search.press("Escape");
    assert.equal((await page.evaluate(drawerSnapshot)).scroll, 0);
    await page.click("#navigation-close");
    await page.locator("#navigation-toggle").click();
    await page.locator('#sidebar [data-view="upstream-accounts"]').click(); await accountSettled();
    assert.equal(await page.evaluate(() => document.activeElement.id), "content");
    assert.equal(await page.evaluate(() => navigationDrawerOpen), false);
    const details = page.locator("#upstream-add-details");
    // Resizing a loaded desktop keeps its disclosure state. A phone freshly
    // opening the dashboard starts with this section folded.
    if (await details.evaluate((node) => node.open)) await details.locator("summary").click();
    const summary = page.locator('[data-account-id="codex-1"]');
    await noOverflow("mobile account summary");
    await capture({path: path.join(screenshots, "accounts-mobile.png")});
    assert.ok((await page.locator("#upstream-accounts-title").boundingBox()).height >= 20);
    const firstCard = await summary.boundingBox();
    assert.ok(firstCard && firstCard.y < 650, `first account starts below the expected position: ${JSON.stringify(firstCard)}`);
    await page.locator('[data-upstream-provider="antigravity"]').click(); await accountSettled();
    await page.locator('[data-account-id="antigravity-1"]').waitFor();
    await page.goBack(); await page.locator('[data-account-id="codex-1"]').waitFor();
    await page.goForward(); await page.locator('[data-account-id="antigravity-1"]').waitFor();
    await page.reload(); await initialize(); await accountSettled();
    assert.equal(await page.locator('[data-account-id="antigravity-1"]').count(), 1);
    await page.locator('[data-upstream-provider="codex"]').click(); await page.locator('[data-account-id="codex-1"]').waitFor();
    await page.reload(); await initialize(); await accountSettled();
    assert.equal(await page.locator('[data-account-id="codex-1"]').count(), 1);
    await page.setViewportSize({width: 1440, height: 1080});
    await capture({path: path.join(screenshots, "accounts-desktop.png"), fullPage: true});
    await summary.locator(".upstream-account-details > summary").click();
    await capture({path: path.join(screenshots, "account-expanded-desktop.png"), fullPage: true});
    await page.setViewportSize({width: 320, height: 844}); await noOverflow("320 account details");
    await navigate("usage");
    // The page opens on per-model usage with a shared filter draft.
    await noOverflow("320 usage models");
    await page.locator("#usage-details-toggle").click();
    await page.locator("#usage-rows .record-details summary").first().waitFor();
    await page.evaluate((value) => renderPersonalUsage(value), usage);
    await noOverflow("320 usage");
    await page.locator("#usage-rows .record-details summary").first().click();
    assert.equal(await page.locator("#usage-rows .record-details dd").first().isVisible(), true);
    await noOverflow("320 usage details");
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await page.click("#page-menu");
    assert.equal(await page.evaluate(() => document.activeElement.id), "nav-search");
    await page.keyboard.press("Escape");
    assert.equal(await page.evaluate(() => document.activeElement.id), "page-menu");
    await page.clock.install();
    await navigate("monitoring");
    const record = page.locator("#monitoring-recent-rows tr[data-request-id]").first();
    const toggle = record.locator(".record-details summary");
    await toggle.click();
    await noOverflow("320 monitoring details");
    await page.setViewportSize({width: 390, height: 844});
    for (let i = 0; i < 2; i++) {
      const expected = monitorReads + 1;
      await page.clock.fastForward(5100);
      await record.getByText("HTTP " + (500 + expected)).waitFor();
      assert.equal(await record.locator("details").evaluate((details) => details.open), true);
      assert.equal(await toggle.evaluate((node) => document.activeElement === node), true);
      assert.equal(await page.locator("#monitoring-failures-rows details[open]").count(), 0);
    }
    await page.screenshot({path: path.join(screenshots, "monitor-390.png")});
    await page.locator(".skip-link").focus();
    await page.keyboard.press("Enter");
    assert.equal(page.url(), origin + "/manage#monitoring");
    assert.equal(await page.evaluate(() => document.activeElement.id), "content");
    const next = monitorReads + 1;
    await page.clock.fastForward(5100);
    await record.getByText("HTTP " + (500 + next)).waitFor();
    const pause = page.locator("#monitoring-pause");
    assert.ok(await pause.isVisible());
    await pause.click();
    assert.match(await pause.innerText(), /继续/);
    await page.clock.fastForward(11000);
    assert.equal(monitorReads, next);
    await page.locator("#monitoring-refresh").click();
    await record.getByText("HTTP " + (501 + next)).waitFor();
    await page.clock.fastForward(5500);
    assert.equal(monitorReads, next + 1);
    assert.ok(await page.locator("#monitoring-refresh").isEnabled());
    await page.evaluate(() => {
      copyText = async (id) => { window.copiedRequest = id; };
    });
    await record.getByRole("button", {name: /复制.*编号/}).click();
    assert.equal(await page.evaluate(() => window.copiedRequest), monitorID);
    assert.equal(await page.locator("#monitoring-recent-rows .usage-request-id").count(), 1, "reject non-gateway request IDs");
    await pause.click();
    await record.getByText("HTTP " + (502 + next)).waitFor();
    assert.match(await pause.innerText(), /暂停/);
    await pause.click();
    await page.setViewportSize({width: 320, height: 844});
    await noOverflow("320 paused monitoring");
    await page.evaluate(() => { byId("global-filter").elements.model.value = "unrelated"; });
    await record.locator(".record-details .monitoring-user-link").click();
    await page.waitForURL(origin + "/manage#usage");
    await page.locator("#usage-rows .usage-target").waitFor();
    const drilled = new URL(await page.locator("#csv-link").evaluate(a => a.href)).searchParams;
    assert.equal(drilled.get("user_id"), member.id);
    assert.equal(drilled.get("model"), request.model);
    assert.ok(Date.parse(drilled.get("from")) <= Date.parse(request.requested_at));
    assert.ok(Date.parse(drilled.get("until")) > Date.parse(request.requested_at));
    assert.equal(await page.locator("#usage-rows .record-details[open]").count(), 0);
    await noOverflow("320 monitored request");
    await navigate("billing"); await page.evaluate(async () => { billingUserID = state.user.id; await loadBillingUsers(); await loadBillingDetail(); });
    await noOverflow("320 billing");
    await page.locator("#billing-ledger-rows .record-details summary").first().click(); await noOverflow("320 ledger details");
    await page.setViewportSize({width: 1440, height: 1080});
    await capture({path: path.join(screenshots, "billing-desktop.png"), fullPage: true});
    for (const width of [850, 851]) {
      await page.setViewportSize({width, height: 1080});
      assert.equal(await page.locator("#navigation-toggle").isVisible(), width === 850);
      await noOverflow(`breakpoint ${width}`);
    }
    await page.setViewportSize({width: 850, height: 1080}); await page.locator("#navigation-toggle").click();
    await page.setViewportSize({width: 851, height: 1080});
    await page.waitForFunction(() => !navigationDrawerOpen);
    assert.equal(await page.evaluate(() => navigationDrawerOpen || document.querySelector(".workspace").inert || document.body.classList.contains("navigation-open")), false);
    identity = member;
    await page.evaluate((value) => { history.replaceState(null, "", "#overview"); renderState(value); }, initial(member)); await overviewSettled();
    assert.equal(await page.locator("#seller-disabled").isVisible(), true);
    assert.equal(await page.locator(".seller-entries").isVisible(), false);
    assert.equal(await page.locator("#monitoring-recent-rows [data-request-id]").count(), 0);
    assert.match(await pause.textContent(), /暂停/);
    assert.equal(await page.locator('[aria-labelledby="nav-management"]').isVisible(), false);
    await search.fill("模型权限");
    assert.equal(await page.locator("#nav-empty").isVisible(), true);
    assert.equal(await page.locator('[data-shortcut="monitoring"]').count(), 0);
    await search.press("Escape");
    await page.evaluate(() => renderState({...state, marketplace: {enabled: true}}));
    await page.setViewportSize({width: 320, height: 568});
    await noOverflow("mobile seller overview");
    await page.click("#navigation-toggle");
    assert.deepEqual((await page.evaluate(drawerSnapshot)).views, ["overview", "providers", "egress-servers", "my-plans"]);
    assert.equal(await page.locator("#nav-workspace").innerText(), "卖家中心");
    assert.equal(await page.locator('#sidebar [data-view="overview"]').innerText(), "概览");
    assert.equal(await page.locator('#sidebar [data-view="my-plans"]').innerText(), "我出售的套餐");
    assert.equal(await page.locator("#sidebar .owner-only:visible").count(), 0);
    await page.click("#navigation-close");
    await page.setViewportSize({width: 851, height: 1080});
    await page.click("#sidebar .switch-workspace.manage-only");
    await page.waitForURL(origin + "/"); await initialize(); await overviewSettled();
    assert.match(await page.locator("#overview-cash button").getAttribute("title"), /9\.876543/);
    assert.equal(await balanceTab.getAttribute("href"), "/balance");
    assert.ok(await page.evaluate(() => document.querySelector(".user-navigation a").getBoundingClientRect().right <=
      document.querySelector(".workspace-heading").getBoundingClientRect().left), "851px user navigation fits beside the heading");
    // The marketplace switch can change while a member is signed in.
    const seller = {...initial(member), marketplace: {enabled: true}};
    for (const [name, viewport] of [["desktop", {width: 1440, height: 900}], ["mobile", {width: 390, height: 844}]]) {
      await page.setViewportSize(viewport);
      await page.evaluate(value => renderState(value), seller); await overviewSettled();
      if (name === "mobile") {
        await page.click("#navigation-toggle");
        assert.deepEqual((await page.evaluate(drawerSnapshot)).switches, ["/manage"]);
        await page.click("#navigation-close");
      }
      await page.click("#profile-menu summary");
      assert.deepEqual(await page.locator("#profile-menu a[href='/manage']:visible").allTextContents(), ["卖家中心"]);
      await page.screenshot({path: path.join(screenshots, `seller-menu-${name}.png`)});
      await page.locator("#profile-menu").getByRole("link", {name: "卖家中心"}).click();
      await page.waitForURL(origin + "/manage"); await initialize(seller);
      const sellerHome = page.locator("#member-management");
      assert.equal(await page.locator("#page-title").innerText(), "卖家中心");
      assert.match(await sellerHome.innerText(), /只使用平台服务.*无需/);
      assert.equal(await sellerHome.locator("a[href='#my-plans'] strong").innerText(), "我出售的套餐");
      const backToUser = page.getByRole("link", {name: "返回用户中心", exact: true});
      assert.equal(await backToUser.count(), 1);
      await noOverflow(`seller overview ${name}`);
      await capture({path: path.join(screenshots, `seller-home-${name}.png`)});
      await backToUser.click();
      await page.waitForURL(origin + "/"); await initialize(seller); await overviewSettled();
      await page.evaluate(() => renderState({...state, marketplace: {enabled: false}})); await overviewSettled();
      await page.click("#profile-menu summary");
      assert.equal(await page.locator("a[href='/manage']:visible").count(), 0);
      await page.keyboard.press("Escape");
    }
    const userViews = await checkDrawer(page, false);
    await page.click("#navigation-toggle");
    await page.setViewportSize({width: 851, height: 620});
    await page.waitForFunction(() => !navigationDrawerOpen);
    assert.equal(await page.evaluate(() => document.activeElement.id), "content");
    await page.setViewportSize({width: 640, height: 285});
    await page.evaluate(() => { renderGatewayStatus(false); setConnection("同步失败", "error"); });
    assert.ok(await page.locator("#connection").isVisible());
    await page.click("#profile-menu summary");
    await page.locator("#profile-logout").scrollIntoViewIfNeeded();
    assert.ok(await page.locator("#profile-logout").evaluate(node => {
      const box = node.getBoundingClientRect();
      return box.bottom <= innerHeight && document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2) === node;
    }), "horizontal phone can reach sign-out even with maintenance and sync errors");
    await page.keyboard.press("Escape");
    await page.evaluate(() => { renderGatewayStatus(true); setConnection("已连接", "ok"); });
    await page.setViewportSize({width: 390, height: 844});
    await noOverflow("member overview mobile");
    await capture({path: path.join(screenshots, "overview-member-mobile.png"), fullPage: true});
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await page.locator("#page-tools").waitFor();
    assert.equal(await page.evaluate(() => document.querySelector("#page-tools").getBoundingClientRect().bottom <=
      document.querySelector(".workspace-header").getBoundingClientRect().bottom), true);
    await noOverflow("mobile header shortcuts");
    await page.click("#navigation-toggle");
    assert.equal(await page.evaluate(() => document.activeElement.id), "navigation-close");
    await page.keyboard.press("Escape");
    await page.click("#page-top");
    assert.equal(await page.evaluate(() => window.scrollY), 0);
    await page.click("#lake-theme");
    await page.locator("#workspace-theme").waitFor();
    await page.keyboard.press("Escape");
    assert.equal(await page.locator("#workspace-theme").isVisible(), false);
    assert.equal(await page.evaluate(() => document.activeElement.id), "lake-theme");
    const action = page.locator("#overview-refresh");
    await action.evaluate((button) => runButton(button, () => { throw new Error("模拟操作失败"); }));
    await page.locator(".action-feedback").waitFor();
    await page.click(".action-feedback button");
    assert.equal(await page.locator(".action-feedback").count(), 0);
    await page.click("#navigation-toggle");
    await page.click('[data-shortcut="resources"]');
    await page.locator("#resources-keys").waitFor();
    assert.ok(await page.evaluate(() => window.scrollY > 0));
    await page.setViewportSize({width: 320, height: 568});
    await page.click("#new-key");
    await noOverflow("small key dialog");
    assert.ok(await page.locator("#key-dialog").evaluate(dialog => {
      const box = dialog.getBoundingClientRect();
      return box.top >= 0 && box.bottom <= innerHeight && box.left >= 0 && box.right <= innerWidth;
    }));
    for (const field of ["#lake-find-key", "#key-filter", '#key-form input[name="name"]']) {
      assert.ok(await page.locator(field).evaluate(n => parseFloat(getComputedStyle(n).fontSize) >= 16), field);
    }
    await page.click("#key-form [data-close]");
    await page.setViewportSize({width: 390, height: 844});
    await page.click("#navigation-toggle");
    await page.locator("#nav-sections").getByRole("link", {name: "账户余额"}).click();
    await page.waitForURL(origin + "/balance");
    await page.evaluate(async () => { billingUserID = state.user.id; await loadBillingDetail(); });
    await capture({path: path.join(screenshots, "billing-mobile.png"), fullPage: true});
    assert.equal(await page.locator(".billing-period-panel").isVisible(), false);
    await page.click("#billing-related");
    assert.equal(page.url(), origin + "/subscriptions");
    assert.equal(await page.locator(".billing-period-panel").isVisible(), true);
    assert.equal(await page.locator(".billing-ledger-panel").isVisible(), false);
    await noOverflow("mobile subscriptions");
    await page.locator("#navigation-toggle").click(); await page.evaluate(() => handleUnauthorized());
    assert.equal(await page.evaluate(() => navigationDrawerOpen || document.body.classList.contains("navigation-open")), false);
    assert.equal(await page.locator("#auth").evaluate((node) => node.inert), false);
    assert.deepEqual(errors, []);
    console.log(JSON.stringify({browser: browser.version(), manageViews, userViews, checks: "owner/member snapshots, provider failure, old hashes/reload/back/forward, mobile drawer keyboard/focus/inert/logout/resize, 320/390/850/851/1440 overflow, responsive row details", errors, screenshots}));
  } finally { await browser.close(); }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
