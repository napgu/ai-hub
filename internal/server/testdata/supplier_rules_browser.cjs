"use strict";

// All requests stay on a synthetic origin, with no API keys or supplier calls.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const origin = "http://127.0.0.1:8771";
const screenshots = process.env.SCREENSHOT_DIR;
const {dashboardAsset: read, serveDashboardArt} = require("./dashboard-assets.cjs");
const source = read("app.js");
const script = source.slice(0, source.lastIndexOf("\nstart().catch("));
const catalog = [
  ["responses", "Responses 对话", "接口"], ["responses_compact", "Responses 上下文压缩", "接口"],
  ["alpha_search", "Alpha Search 独立联网搜索", "接口"],
  ["images_generations", "Images 文生图", "接口"], ["images_edits", "Images 图片编辑", "接口"],
  ["stream", "流式响应", "输出"],
  ["input_text", "文本输入", "输入"], ["input_image", "图片输入", "输入"], ["input_file", "文件输入", "输入"],
  ["input_audio", "音频输入", "输入"], ["input_video", "视频输入", "输入"], ["file_id", "已上传的文件 ID", "输入"],
  ["video_read", "视频读取", "工具", true], ["web_search", "网页搜索（含预览版）", "工具", true],
  ["reasoning_effort_disabled", "推理强度 disabled", "推理"],
].map(([id, label, group, declared = false]) => ({id, label, group, declared}));
const cheap = {id: "a000000000000001", alias: "日常对话", rule: {exclude: ["alpha_search", "input_audio", "video_read", "responses_compact"]}};
const premium = {id: "b000000000000002", alias: "音视频与搜索", rule: {}};

async function checkRules(browser, role, viewport) {
  const page = await browser.newPage({viewport, locale: "zh-CN", reducedMotion: "reduce"});
  page.setDefaultTimeout(15000);
  const errors = [], writes = [];
  const suppliers = [cheap, premium].map((item) => ({...item, enabled: true, revision: 7, models: ["gpt-6-sol", "gpt-image-2"],
    responses_ws_enabled: false, responses_ws_available: true}));
  const owner = role === "owner";
  const prefix = (owner ? "/admin/cpa/api" : "/admin/me/providers") + "/codex/suppliers";
  const listing = owner ? "/admin/upstream-accounts" : "/admin/me/providers";
  let conflict = true;
  page.on("pageerror", (error) => errors.push(error.message));
  await page.route("**/*", async route => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(url.origin, origin);
    const send = (data, status = 200) => route.fulfill({status, json: data});
    if (url.pathname === "/manage") return route.fulfill({body: read("index.html"), contentType: "text/html"});
    if (url.pathname === "/static/app.js") return route.fulfill({body: script, contentType: "application/javascript"});
    if (url.pathname === "/static/style.css") return route.fulfill({body: read("style.css"), contentType: "text/css"});
    if (url.pathname === "/static/theme.js") return route.fulfill({body: read("theme.js"), contentType: "application/javascript"});
    if (url.pathname === "/admin/upstream-accounts/concurrency") return send({sampled_at: new Date().toISOString(),
      accounts: suppliers.map(({id}) => ({id, active_requests: 0}))});
    if (url.pathname === listing) return send({all: true, providers: ["codex"], account_count: 2, max_accounts_per_user: 4,
      member_suppliers: true, suppliers_enabled: true, accounts: suppliers.map(({id, alias, models, rule, revision, responses_ws_enabled, responses_ws_available}) => ({
        id, alias, credential_kind: "supplier", supplier_models: models, supplier_rule: rule, provider: owner ? undefined : "codex", can_manage: true,
        supplier_revision: revision, responses_ws_enabled, responses_ws_available,
        status: "available", gateway_manual_status: "enabled", gateway_quota_status: "available", cliproxy_status: "disabled",
        plan: "unknown", display_name: "supplier-" + id, concurrent_limit: 10000, allocation_weight: 1, rolling_cost_usd: "0",
      }))});
    if (url.pathname === prefix + "/rules") return send({catalog, suppliers});
    if (request.method() === "GET") return send({});
    writes.push([url.pathname, request.method(), request.postDataJSON()]);
    if (url.pathname === prefix + "/simulate" && request.postDataJSON().websocket) return send({results: [
      {id: cheap.id, eligible: false, reason: "供应商未启用 Responses WebSocket"},
      {id: premium.id, eligible: true, reason: "符合规则，可参与常规调度"},
    ]});
    if (url.pathname === prefix + "/simulate") return send({results: [
      {id: cheap.id, eligible: false, reason: "命中排除规则"},
      {id: premium.id, eligible: true, reason: "命中仅接受规则"},
    ]});
    if (url.pathname === prefix + "/" + premium.id + "/websocket") {
      suppliers[1].responses_ws_enabled = request.postDataJSON().enabled;
      return send({status: "ok", account_id: premium.id, revision: ++suppliers[1].revision, responses_ws_enabled: suppliers[1].responses_ws_enabled});
    }
    assert.equal(url.pathname, prefix + "/" + premium.id + "/rule");
    if (conflict) return send({error: {code: "supplier_changed"}}, 409);
    suppliers[1].rule = request.postDataJSON().rule;
    return send({status: "ok", account_id: premium.id, revision: ++suppliers[1].revision, rule: suppliers[1].rule});
  });
  await serveDashboardArt(page);
  await page.goto(origin + (owner ? "/manage#upstream-accounts" : "/manage#providers"));
  await page.evaluate((role) => {
    bindUI();
    initializeDateFilters();
    renderState({user: {id: role, username: role, role, status: "active"}, recently_verified: true,
      marketplace: {enabled: true}, projects: [], api_keys: [], passkeys: []});
    setConnection("演示环境", "ok");
  }, role);
  const card = page.locator(`[data-account-id="${premium.id}"]`).first();
  const dialog = page.locator("#supplier-rule-dialog");
  const control = (id) => page.locator("#supplier-rule-" + id);
  const open = async () => {
    await card.locator(".supplier-rule-open").click();
    await control("copy").locator("summary").click();
    await control("invert").click();
    await control("copy").locator("summary").click();
    await control("policy").selectOption("strict");
    await control("match").selectOption("used");
  };
  await open();
  const fits = () => dialog.evaluate(el => el.scrollWidth <= el.clientWidth && el.querySelector("fieldset").scrollWidth <= el.querySelector("fieldset").clientWidth);
  assert.ok(await fits());
  await control("selected").check();
  assert.equal(await dialog.locator(".supplier-rule-item:visible").count(), 4);
  if (screenshots) await page.screenshot({path: path.join(screenshots, "supplier-rules-" + role + ".png")});
  await control("selected").uncheck();
  await control("query").fill("video_read");
  const checkbox = (label) => dialog.getByRole("checkbox", {name: label});
  assert.equal(await checkbox(/仅接受 视频读取/).isChecked(), true);
  await checkbox(/排除 视频读取/).click();
  assert.equal(await checkbox(/仅接受 视频读取/).isChecked(), false);
  await checkbox(/仅接受 视频读取/).click();
  await control("preview").click();
  await control("query").fill("video_read");
  await checkbox(/仅声明 视频读取/).click();
  await control("apply").click();
  await control("results").getByText("命中仅接受规则").waitFor();
  assert.equal(writes.length, 1);
  const rule = {only: ["alpha_search", "input_audio", "responses_compact", "video_read"], exclude: [], policy: "strict", match: "used"};
  assert.deepEqual(writes[0], [prefix + "/simulate", "POST", {id: premium.id, model: "gpt-6-sol", features: [], declared: ["video_read"], rule}]);
  await control("model").selectOption("gpt-image-2");
  await control("query").fill("images_");
  for (const [label, id] of [[/实际使用 Images 文生图/, "images_generations"], [/实际使用 Images 图片编辑/, "images_edits"]]) {
    await checkbox(label).check();
    await control("apply").click();
    await control("results").getByText("命中仅接受规则").waitFor();
    assert.deepEqual(writes.at(-1), [prefix + "/simulate", "POST", {id: premium.id, model: "gpt-image-2", features: [id], declared: [], rule}]);
  }
  assert.ok(await fits());
  await control("preview").click();
  await control("apply").click();
  await dialog.getByText(/供应商信息已变更/).waitFor();
  assert.deepEqual(writes.at(-1), [prefix + "/" + premium.id + "/rule", "PUT", {rule, revision: 7}]);
  await control("cancel").click();
  conflict = false;
  await open();
  await control("custom").locator("summary").click();
  await control("name").fill("web.run");
  await control("add").click();
  await checkbox(/排除 函数名 function:web.run/).click();
  await control("apply").click();
  await card.locator(".supplier-rule-caption").filter({hasText: "排除 1 项"}).waitFor();
  assert.deepEqual(writes.at(-1)[2].rule, {...rule, only: ["alpha_search", "input_audio", "video_read", "responses_compact"], exclude: ["function:web.run"]});
  const ws = card.getByRole("switch", {name: /Responses WebSocket/});
  assert.equal(await ws.getAttribute("aria-checked"), "false");
  await ws.click();
  await card.locator('[role="switch"][aria-checked="true"]').waitFor();
  assert.deepEqual(writes.at(-1), [prefix + "/" + premium.id + "/websocket", "PUT", {revision: 8, enabled: true}]);
  assert.ok(await card.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  if (screenshots) {
    await page.locator("#notice").waitFor({state: "hidden"});
    await ws.evaluate(el => el.scrollIntoView({block: "center"}));
    await page.screenshot({path: path.join(screenshots, "supplier-websocket-" + role + ".png")});
  }
  await card.locator(".supplier-rule-open").click();
  await control("reset").click();
  await control("preview").click();
  await control("websocket").check();
  assert.ok(await checkbox(/实际使用 Responses 对话/).isChecked());
  assert.ok(await checkbox(/实际使用 流式响应/).isDisabled());
  assert.ok(await checkbox(/实际使用 Images 图片编辑/).isDisabled());
  await control("query").fill("web_search");
  await checkbox(/实际使用 网页搜索/).check();
  await control("apply").click();
  await control("results").getByText("供应商未启用 Responses WebSocket").waitFor();
  assert.equal(writes.at(-1)[2].websocket, true);
  assert.deepEqual(writes.at(-1)[2].features, ["responses", "stream", "web_search"]);
  assert.ok(await fits());
  if (screenshots) await page.screenshot({path: path.join(screenshots, "supplier-websocket-preview-" + role + ".png")});
  await control("model").selectOption("gpt-image-2");
  assert.equal(await control("websocket").isChecked(), false);
  assert.ok(await control("websocket").isDisabled());
  assert.equal(await control("results").innerText(), "");
  await control("cancel").click();
  await ws.click();
  await card.locator('[role="switch"][aria-checked="false"]').waitFor();
  assert.deepEqual(writes.at(-1), [prefix + "/" + premium.id + "/websocket", "PUT", {revision: 9, enabled: false}]);
  assert.deepEqual(errors, []);
  await page.close();
}

(async () => {
  if (screenshots) fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    await checkRules(browser, "owner", {width: 1360, height: 950});
    await checkRules(browser, "member", {width: 390, height: 844});
  } finally { await browser.close(); }
})();
