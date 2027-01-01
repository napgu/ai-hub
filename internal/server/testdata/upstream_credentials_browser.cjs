"use strict";

// Optional browser validation of the Owner's credential management on the
// upstream account pages. Synthetic data only: every request is intercepted,
// and no OAuth token, API key or live account is used.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const origin = "http://127.0.0.1:8765";
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const csp = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'";
const node = {id: "11111111-1111-4111-8111-111111111111", name: "测试出口"};
const oauthState = "a".repeat(32);
const at = (offset = 0) => new Date(Date.now() + offset).toISOString();
const base = {plan: "Plus", status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available",
  can_manage: true, allocation_weight: 1, concurrent_limit: 2, rolling_cost_usd: "4.10", rolling_cost_share: "0.5", target_share: "0.5",
  request_count: 42, input_tokens: 120000, output_tokens: 9000, error_count: 0, equivalent_cost_usd: "12.3", last_synced_at: at(-3600000)};
const fixtures = {
  codex: [
    {...base, id: "0123456789abcdef", credential_kind: "oauth", alias: "主力 Plus", display_name: "Codex 团队账号", email_masked: "te***@example.test", egress_server_id: node.id},
    {...base, id: "fedcba9876543210", credential_kind: "supplier", alias: "备用 API", display_name: "supplier-fedcba9876543210", email_masked: "",
      plan: "unknown", supplier_models: ["gpt-5.4", "gpt-5.4-mini"]},
  ],
  antigravity: [{...base, id: "0123456789abcde0", credential_kind: "oauth", alias: "Gemini 主力", display_name: "Gemini 团队账号", email_masked: "ge***@example.test"}],
  anthropic: [{...base, id: "0123456789abcde1", credential_kind: "oauth", alias: "", display_name: "Claude 团队账号", email_masked: "cl***@example.test", plan: "unknown"}],
};
const listPaths = {"/admin/upstream-accounts": "codex", "/admin/antigravity-accounts": "antigravity", "/admin/anthropic-accounts": "anthropic"};

async function open(browser, viewport, {verified = true} = {}) {
  const page = await browser.newPage({viewport, locale: "zh-CN"});
  const errors = [], writes = [];
  const world = {verified, oauthDone: false, importFails: false, modelsRequired: false, modelRefreshFails: false, accounts: structuredClone(fixtures)};
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (event) => {
    if (event.type() === "error" && !/status of (401|403|502)/.test(event.text())) errors.push(event.text());
  });
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(url.origin, origin, "all traffic must stay on the mocked origin");
    const send = (body, status = 200, contentType = "application/json", headers = {}) =>
      route.fulfill({status, contentType, headers, body: typeof body === "string" ? body : JSON.stringify(body)});
    if (url.pathname === "/manage") return send(dashboardAsset("index.html"), 200, "text/html", {"Content-Security-Policy": csp});
    if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
    for (const [name, type] of [["style.css", "text/css"], ["theme.js", "application/javascript"], ["favicon.svg", "image/svg+xml"]]) {
      if (url.pathname === `/static/${name}`) return send(dashboardAsset(name), 200, type);
    }
    if (url.pathname === "/admin/state") return send({user: {id: "owner"}, recent_verification_required: true, recently_verified: world.verified, login_methods: {password: true}});
    if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
    if (url.pathname === "/admin/egress-servers") return send({servers: [node], version: 1, runtime: {ready: true, applied_version: 1}});
    if (Object.hasOwn(listPaths, url.pathname)) {
      const accounts = world.accounts[listPaths[url.pathname]].filter((account) => !account.deleted_at || url.searchParams.get("include_deleted") === "true");
      return send({all: url.searchParams.get("all") === "true", until: at(), allocation_from: at(-86400000), allocation_until: at(), quota_guard_safety_percent: 5,
        suppliers_enabled: true, accounts});
    }
    if (/^\/admin\/(upstream|antigravity|anthropic)-accounts\/concurrency$/.test(url.pathname)) return send({sampled_at: at(), accounts: []});
    if (url.pathname === "/admin/cpa/api/oauth/flow-one/status") return send(world.oauthDone ? {status: "ok", account_id: "0123456789abcdef", already_present: true} : {status: "wait"});
    if (request.method() === "GET" && url.pathname === "/admin/cpa/api/codex/suppliers/rules") {
      // The account card is stale and a different supplier comes first.
      return send({models: ["gpt-5.4", "gpt-5.4-mini", "gpt-6.2-astra"], suppliers: [
        {id: "0000000000000001", revision: 7, models: ["gpt-5.4"], rule: {}},
        {id: "fedcba9876543210", revision: 1, models: ["gpt-5.4-mini"], rule: {}},
      ]});
    }
    if (request.method() === "GET") return send({error: {message: "不在本测试夹具中", code: "fixture_missing"}}, 404);
    const body = request.postData() ? request.postDataJSON() : null;
    writes.push({path: url.pathname, method: request.method(), body});
    if (url.pathname === "/auth/password/reauth") {
      if (body.password !== "correct horse") return send({error: {code: "invalid_password", message: "密码不正确"}}, 401);
      world.verified = true;
      return send({ok: true});
    }
    if (url.pathname.startsWith("/admin/cpa/api/") && !world.verified) {
      return send({error: {code: "recent_identity_verification_required", message: "此操作需要在 5 分钟内再次验证身份"}}, 403);
    }
    const provider = url.pathname.split("/")[4];
    if (/^\/admin\/cpa\/api\/(codex|antigravity|anthropic)\/oauth$/.test(url.pathname)) {
      const host = {codex: "auth.openai.com", antigravity: "accounts.google.com", anthropic: "claude.ai"}[provider];
      return send({id: "flow-one", url: `https://${host}/oauth/authorize?state=${oauthState}`, expires_in: 300});
    }
    if (url.pathname === "/admin/cpa/api/oauth/flow-one/callback") { world.oauthDone = true; return send({status: "submitted"}); }
    if (url.pathname.endsWith("/credentials")) {
      return world.importFails ? send({error: {message: "CPA 账号管理操作未完成，请检查服务状态后重试", code: "cpa_management_unavailable"}}, 502) :
        send({status: "ok", account_id: "0123456789abcdef", already_present: false});
    }
    if (url.pathname.endsWith("/suppliers") || /\/suppliers\/[0-9a-f]{16}$/.test(url.pathname)) {
      if (world.modelsRequired && !body.models) return send({status: "models_required", models: ["gpt-5.4", "gpt-5.4-mini"]});
      return send({status: "ok", account_id: "fedcba9876543210"});
    }
    if (request.method() === "PUT" && url.pathname === "/admin/cpa/api/codex/suppliers/fedcba9876543210/models") {
      const supplier = world.accounts.codex.find((item) => item.id === "fedcba9876543210");
      supplier.supplier_models = body.models;
      return send({status: "ok", account_id: supplier.id, revision: 2, models: body.models});
    }
    const modelRefresh = url.pathname.match(/^\/admin\/cpa\/api\/(codex|antigravity|anthropic)\/suppliers\/([0-9a-f]{16})\/models\/refresh$/);
    if (modelRefresh && request.method() === "POST") {
      if (world.modelRefreshFails) return send({error: {message: "无法获取非空的可用模型列表，原模型范围已保留", code: "supplier_model_refresh_failed"}}, 502);
      const supplier = world.accounts[modelRefresh[1]].find((account) => account.id === modelRefresh[2]);
      supplier.supplier_models = ["gpt-4.1"];
      return send({status: "ok", account_id: supplier.id, models: supplier.supplier_models});
    }
    if (url.pathname.endsWith("/refresh")) return send({status: "ok"});
    const removal = url.pathname.match(/^\/admin\/cpa\/api\/(codex|antigravity|anthropic)\/accounts\/([0-9a-f]{16})$/);
    if (removal && request.method() === "DELETE") {
      const removed = world.accounts[removal[1]].find((account) => account.id === removal[2]);
      Object.assign(removed, {deleted_at: at(), can_manage: false});
      return send({status: "deleted"});
    }
    throw new Error(`Unexpected mocked request: ${request.method()} ${url.pathname}`);
  });
  await serveDashboardArt(page);
  await page.goto(`${origin}/manage#upstream-accounts`);
  await page.evaluate((value) => { window.open = () => null; bindUI(); initializeDateFilters(); renderState(value); },
    {user: {id: "owner", username: "owner", display_name: "团队管理员", role: "owner", status: "active"}, recently_verified: verified,
      recent_verification_required: true, login_methods: {password: true}, projects: [], api_keys: [], passkeys: []});
  await page.locator(".upstream-account-card", {hasText: "主力 Plus"}).waitFor();
  return {page, errors, writes, world};
}

const settled = (page) => page.waitForFunction(() => !upstreamAccountOperation && !upstreamAccountListLoading);
const card = (page, text) => page.locator(".upstream-account-card", {hasText: text});
const credentialFile = (name, value) => ({name, mimeType: "application/json", buffer: Buffer.from(JSON.stringify(value))});

(async () => {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const {page, errors, writes, world} = await open(browser, {width: 1440, height: 1100});
    assert.equal(await page.locator("#upstream-add-title").textContent(), "添加 Codex 账号");
    assert.deepEqual(await page.locator("#upstream-add-egress option").evaluateAll((options) => options.map((option) => option.value)),
      ["__preserve__", "", node.id]);
    assert.ok(await page.locator("#upstream-supplier-open").isVisible());
    // The CPA panel's nav entry is gone; credentials live on this page.
    assert.equal(await page.locator('a[href="/admin/cpa/"]').count(), 0);
    await page.locator(".upstream-account-card", {hasText: "主力 Plus"}).locator("summary").click();
    await page.getByText("0123456789abcdef", {exact: true}).waitFor();

    // Login through the chosen node; the callback is pasted back and the poll confirms it.
    await page.locator("#upstream-add-egress").selectOption(node.id);
    await page.getByRole("button", {name: "授权登录", exact: true}).click();
    await page.locator("#upstream-oauth").waitFor({state: "visible"});
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/oauth", method: "POST", body: {egress_server_id: node.id}});
    assert.match(await page.locator("#upstream-oauth-link").getAttribute("href"), /^https:\/\/auth\.openai\.com\//);
    await page.locator("#upstream-oauth-callback-form input[name=callback]").fill(`http://localhost:1455/auth/callback?code=synthetic-code&state=${oauthState}`);
    await page.screenshot({path: path.join(screenshots, "upstream-credentials-oauth-desktop.png"), fullPage: false});
    await page.getByRole("button", {name: "提交回调", exact: true}).click();
    await page.locator("#upstream-oauth").waitFor({state: "hidden", timeout: 10000});
    assert.deepEqual(writes.find((write) => write.path.endsWith("/callback")).body, {code: "synthetic-code", state: oauthState});
    await page.locator("#notice").filter({hasText: "该账号已存在，已重新授权。"}).waitFor();

    // A file import keeps existing bindings, sends only tokens and clears the file either way.
    await page.locator("#upstream-add-egress").selectOption("__preserve__");
    for (const failure of [false, true]) {
      world.importFails = failure;
      await page.getByRole("button", {name: "导入凭据", exact: true}).click();
      const dialog = page.locator("#provider-import-dialog");
      await dialog.waitFor({state: "visible"});
      assert.equal(await page.locator("#provider-import-title").textContent(), "导入 Codex 凭据");
      await dialog.locator("input[type=file]").setInputFiles(credentialFile("auth.json", {tokens: {refresh_token: "synthetic-refresh", id_token: "synthetic-id"},
        email: "x@example.test", proxy_url: "http://ignored.invalid"}));
      await dialog.getByRole("button", {name: "导入", exact: true}).click();
      if (failure) {
        await dialog.locator(".form-message").filter({hasText: "CPA 账号管理操作未完成"}).waitFor();
        assert.equal(await dialog.locator("input[type=file]").inputValue(), "");
        await dialog.getByRole("button", {name: "取消"}).click();
      } else {
        await dialog.waitFor({state: "hidden"});
        await page.locator("#notice").filter({hasText: "账号已添加。"}).waitFor();
      }
      assert.deepEqual(writes.filter((write) => write.path.endsWith("/credentials")).at(-1).body, {refresh_token: "synthetic-refresh", id_token: "synthetic-id"});
      assert.ok(!(await page.locator("body").textContent()).includes("synthetic-refresh"));
      assert.equal(await page.evaluate(() => sessionStorage.length), 0);
    }
    world.importFails = false;

    // Suppliers: add one (choosing models when the supplier lists none) and replace a key.
    world.modelsRequired = true;
    await page.locator("#upstream-add-egress").selectOption("");
    await page.getByRole("button", {name: "添加 API Key 供应商", exact: true}).click();
    const supplier = page.locator("#provider-supplier-dialog");
    await supplier.locator("input[name=url]").fill("https://api.example.test/v1");
    await supplier.locator("input[name=api_key]").fill("sk-synthetic");
    await supplier.getByRole("button", {name: "验证并保存"}).click();
    await supplier.getByText("gpt-5.4-mini", {exact: true}).waitFor();
    assert.deepEqual(writes.at(-1).body, {api_key: "sk-synthetic", url: "https://api.example.test/v1", egress_server_id: ""});
    await supplier.getByLabel("gpt-5.4", {exact: true}).check();
    await supplier.getByRole("button", {name: "验证并保存"}).click();
    await supplier.waitFor({state: "hidden"});
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/suppliers", method: "POST",
      body: {api_key: "sk-synthetic", url: "https://api.example.test/v1", egress_server_id: "", models: ["gpt-5.4"]}});
    world.modelsRequired = false;
    await card(page, "备用 API").getByRole("button", {name: "更换 API Key"}).click();
    await supplier.waitFor({state: "visible"});
    assert.ok(await page.locator("#provider-supplier-url").isHidden());
    assert.match(await page.locator("#provider-supplier-title").textContent(), /更换 API Key：备用 API/);
    await supplier.locator("input[name=api_key]").fill("sk-rotated");
    await supplier.getByRole("button", {name: "验证并保存"}).click();
    await supplier.waitFor({state: "hidden"});
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/suppliers/fedcba9876543210", method: "PUT", body: {api_key: "sk-rotated"}});

    await settled(page);
    const supplierCard = card(page, "备用 API");
    await supplierCard.locator("summary").click();
    const manual = supplierCard.getByRole("button", {name: "手动设置可用模型"});
    const models = page.locator("#supplier-models-dialog");
    const model = (id) => models.locator(`input[type=checkbox][value="${id}"]`);
    assert.equal(await card(page, "主力 Plus").getByRole("button", {name: "手动设置可用模型"}).count(), 0);
    const beforeEdit = writes.length;
    await manual.click();
    await model("gpt-5.4-mini").waitFor();
    assert.equal(await model("gpt-5.4").isChecked(), false);
    assert.equal(await model("gpt-5.4-mini").isChecked(), true);
    await model("gpt-6.2-astra").check();
    await models.getByRole("button", {name: "取消", exact: true}).click();
    await manual.click();
    await model("gpt-6.2-astra").waitFor();
    assert.equal(await model("gpt-6.2-astra").isChecked(), false, "cancel discards the draft");
    await model("gpt-5.4-mini").uncheck();
    assert.ok(await models.getByRole("button", {name: "保存", exact: true}).isDisabled(), "cannot save an empty list");
    await model("gpt-6.2-astra").check();
    await models.screenshot({path: path.join(screenshots, "upstream-supplier-models-desktop.png"), animations: "disabled"});
    await models.getByRole("button", {name: "保存", exact: true}).click();
    await models.waitFor({state: "hidden"});
    await supplierCard.getByText("gpt-6.2-astra", {exact: false}).waitFor();
    assert.deepEqual(writes.slice(beforeEdit), [{path: "/admin/cpa/api/codex/suppliers/fedcba9876543210/models",
      method: "PUT", body: {revision: 1, models: ["gpt-6.2-astra"]}}]);

    await supplierCard.getByRole("button", {name: "获取可用模型"}).click();
    await page.locator("#upstream-account-action-message").filter({hasText: "可用模型已更新"}).waitFor();
    await settled(page);
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/suppliers/fedcba9876543210/models/refresh", method: "POST", body: {}});
    await supplierCard.getByText("gpt-4.1", {exact: false}).waitFor();
    await supplierCard.screenshot({path: path.join(screenshots, "upstream-supplier-refresh-desktop.png")});
    world.modelRefreshFails = true;
    await supplierCard.getByRole("button", {name: "获取可用模型"}).click();
    await page.locator("#upstream-account-action-message").filter({hasText: "可用模型刷新未完成"}).waitFor();
    assert.deepEqual(world.accounts.codex.find((account) => account.id === "fedcba9876543210").supplier_models, ["gpt-4.1"]);
    world.modelRefreshFails = false;

    // Refresh and delete on the card.
    await settled(page);
    await card(page, "主力 Plus").getByRole("button", {name: "刷新凭据"}).click();
    await page.locator("#upstream-account-action-message").filter({hasText: "凭据已刷新"}).waitFor();
    await settled(page);
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/accounts/0123456789abcdef/refresh", method: "POST", body: {}});
    await page.evaluate(() => { hide("notice"); window.scrollTo(0, 0); });
    await page.screenshot({path: path.join(screenshots, "upstream-credentials-desktop.png"), fullPage: true});
    await card(page, "主力 Plus").getByRole("button", {name: "删除凭据"}).click();
    await card(page, "主力 Plus").getByText("等待进行中的请求结束后再删除凭据", {exact: false}).waitFor();
    await card(page, "主力 Plus").getByRole("button", {name: "取消"}).click();
    assert.ok(await card(page, "主力 Plus").getByText("等待进行中的请求结束后再删除凭据", {exact: false}).isHidden());
    await card(page, "主力 Plus").getByRole("button", {name: "删除凭据"}).click();
    await card(page, "主力 Plus").locator(".upstream-credential-delete-note").scrollIntoViewIfNeeded();
    await page.screenshot({path: path.join(screenshots, "upstream-credentials-delete.png")});
    await card(page, "主力 Plus").getByRole("button", {name: "确认删除"}).click();
    await page.locator("#upstream-account-action-message").filter({hasText: "凭据已删除"}).waitFor();
    await settled(page);
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/codex/accounts/0123456789abcdef", method: "DELETE", body: {}});
    assert.equal(await card(page, "主力 Plus").count(), 0);
    const history = page.getByRole("checkbox", {name: "查看已删除", exact: true});
    await history.check();
    await card(page, "主力 Plus").getByText("已删除", {exact: true}).waitFor();
    assert.ok(await page.locator("#upstream-deleted-history-hint").isVisible());
    assert.equal(await card(page, "主力 Plus").locator("button, form, input, select").count(), 0);
    await page.locator(".upstream-history-filter summary").click();
    await page.locator("#upstream-account-filter select").selectOption("all");
    await page.locator("#upstream-account-filter button").click();
    await card(page, "主力 Plus").getByText("全部历史 · 42 次请求", {exact: false}).waitFor();
    assert.ok(await page.locator("#upstream-deleted-history-hint").isHidden());
    await page.locator(".upstream-history-filter summary").click();
    await page.locator("#upstream-add-details summary").click();
    await card(page, "主力 Plus").locator("summary").click();
    const supplierDetails = card(page, "备用 API").locator(".upstream-account-details[open] > summary");
    if (await supplierDetails.isVisible()) await supplierDetails.click();
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.screenshot({path: path.join(screenshots, "upstream-deleted-history.png"), fullPage: true, animations: "disabled"});
    await page.locator("#upstream-add-details summary").click();

    // Claude: its own title, login host and credential format.
    await page.evaluate(() => { location.hash = "anthropic-accounts"; });
    await page.locator(".upstream-account-card", {hasText: "Claude 团队账号"}).waitFor();
    assert.equal(await page.locator("#upstream-add-title").textContent(), "添加 Claude 账号");
    assert.equal(await history.isChecked(), false);
    assert.equal(await page.locator("#upstream-add-egress").inputValue(), "__preserve__", "an egress choice must not carry over to another provider");
    assert.ok(await page.locator("#upstream-oauth").isHidden());
    await page.getByRole("button", {name: "导入凭据", exact: true}).click();
    const importDialog = page.locator("#provider-import-dialog");
    await importDialog.locator("textarea").fill(JSON.stringify({claudeAiOauth: {refreshToken: "claude-refresh", accessToken: "claude-access", subscriptionType: "forged-max"}}));
    await importDialog.getByRole("button", {name: "导入", exact: true}).click();
    await importDialog.waitFor({state: "hidden"});
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/anthropic/credentials", method: "POST", body: {refresh_token: "claude-refresh", access_token: "claude-access"}});
    await page.getByRole("button", {name: "授权登录", exact: true}).click();
    await page.locator("#upstream-oauth").waitFor({state: "visible"});
    assert.match(await page.locator("#upstream-oauth-link").getAttribute("href"), /^https:\/\/claude\.ai\//);
    assert.deepEqual(writes.at(-1).body, {});

    // Antigravity: the Owner may import too; switching away ended the Claude login.
    await page.evaluate(() => { location.hash = "antigravity-accounts"; });
    await page.locator(".upstream-account-card", {hasText: "Gemini 主力"}).waitFor();
    assert.ok(await page.locator("#upstream-oauth").isHidden());
    assert.equal(await page.locator("#upstream-add-title").textContent(), "添加 Antigravity 账号");
    await page.getByRole("button", {name: "导入凭据", exact: true}).click();
    await importDialog.locator("textarea").fill(JSON.stringify({refresh_token: "gemini-refresh"}));
    await importDialog.getByRole("button", {name: "导入", exact: true}).click();
    await importDialog.waitFor({state: "hidden"});
    assert.deepEqual(writes.at(-1), {path: "/admin/cpa/api/antigravity/credentials", method: "POST", body: {refresh_token: "gemini-refresh"}});

    await page.evaluate(() => { location.hash = "upstream-accounts"; });
    await page.locator(".upstream-account-card", {hasText: "备用 API"}).waitFor();
    await settled(page);
    assert.ok(await history.isChecked(), "the history filter belongs to the Codex page");
    await page.setViewportSize({width: 390, height: 844});
    await card(page, "主力 Plus").locator("summary").click();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await history.uncheck();
    await card(page, "主力 Plus").waitFor({state: "detached"});
    await page.evaluate(() => { hide("notice"); window.scrollTo(0, 0); });
    await page.screenshot({path: path.join(screenshots, "upstream-credentials-mobile.png"), fullPage: true});
    // A phone that loads the page sees the accounts first; the add section is folded.
    const phone = await browser.newPage({viewport: {width: 390, height: 844}, locale: "zh-CN"});
    await phone.route("**/*", (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/manage") return route.fulfill({status: 200, contentType: "text/html", headers: {"Content-Security-Policy": csp}, body: dashboardAsset("index.html")});
      if (url.pathname === "/static/app.js") return route.fulfill({status: 200, contentType: "application/javascript", body: app});
      if (url.pathname.startsWith("/static/")) return route.fulfill({status: 200, contentType: url.pathname.endsWith(".css") ? "text/css" : "application/javascript", body: dashboardAsset(url.pathname.slice(8))});
      return route.fulfill({status: 204});
    });
    await serveDashboardArt(phone);
    await phone.goto(`${origin}/manage#upstream-accounts`);
    await phone.evaluate(() => bindUI());
    assert.equal(await phone.locator("#upstream-add-details").evaluate((node) => node.open), false, "a phone loads the add section folded");
    await phone.close();
    for (const width of [320, 390, 850, 1100]) {
      await page.setViewportSize({width, height: 844});
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${width}px layout must not overflow`);
    }
    assert.deepEqual(errors, []);
    await page.close();

    // Verification: a refused credential write opens the dashboard's dialog,
    // cancelling leaves it undone, and success repeats the same write once.
    const reauth = await open(browser, {width: 1440, height: 1100}, {verified: false});
    await card(reauth.page, "主力 Plus").getByRole("button", {name: "刷新凭据"}).click();
    const verify = reauth.page.locator("#reauth-dialog");
    await verify.waitFor({state: "visible"});
    await verify.getByRole("button", {name: "取消"}).click();
    await reauth.page.locator("#upstream-account-action-message").filter({hasText: "凭据刷新未完成"}).waitFor();
    await settled(reauth.page);
    assert.equal(reauth.writes.filter((write) => write.path.endsWith("/refresh")).length, 0);
    await card(reauth.page, "主力 Plus").getByRole("button", {name: "刷新凭据"}).click();
    await verify.waitFor({state: "visible"});
    await verify.locator("input[name=password]").fill("wrong");
    await verify.getByRole("button", {name: "验证", exact: true}).click();
    await verify.locator(".form-message").filter({hasText: "密码不正确"}).waitFor();
    await verify.locator("input[name=password]").fill("correct horse");
    await reauth.page.screenshot({path: path.join(screenshots, "upstream-credentials-reauth-desktop.png")});
    await verify.getByRole("button", {name: "验证", exact: true}).click();
    await reauth.page.locator("#upstream-account-action-message").filter({hasText: "凭据已刷新"}).waitFor();
    assert.equal(reauth.writes.filter((write) => write.path.endsWith("/refresh")).length, 1);
    assert.ok(!(await reauth.page.locator("body").textContent()).includes("correct horse"));
    assert.deepEqual(reauth.errors, []);
    await reauth.page.close();
    console.log("Upstream credentials browser: OAuth with egress, file import success/failure, suppliers and key rotation, refresh, delete confirmation, Claude and Antigravity tabs, reauthentication, desktop/mobile passed");
  } finally { await browser.close(); }
})().catch((error) => { console.error(error); process.exitCode = 1; });
