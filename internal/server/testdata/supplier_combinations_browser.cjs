"use strict";

// Exercise both identity scopes with the actual bundled dashboard. No real
// credential, network, or upstream account is needed by this fixture.
const assert = require("node:assert/strict");
const {mkdirSync} = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset: read, serveDashboardArt} = require("./dashboard-assets.cjs");
const origin = "http://127.0.0.1:8771";
const source = read("app.js");
const script = source.slice(0, source.lastIndexOf("\nstart().catch("));
const catalog = [{id: "responses", label: "对话", group: "接口"}, {id: "alpha_search", label: "独立联网搜索", group: "接口"},
  {id: "responses_compact", label: "上下文压缩", group: "接口"}, {id: "video_read", label: "视频读取", group: "工具", declared: true}];
const models = ["gpt-5.4", "gpt-5.4-mini", "gpt-6.3-astra"];
const common = {provider: "codex", status: "available", can_manage: true, cliproxy_status: "active",
  gateway_manual_status: "enabled", gateway_quota_status: "available", allocation_weight: 1, concurrent_limit: 4};

async function exercise(browser, role, viewport) {
  const owner = role === "owner";
  const prefix = (owner ? "/admin/cpa/api" : "/admin/me/providers") + "/codex";
  const groups = prefix + "/supplier-combinations";
  const oauth = {...common, id: "a000000000000003", alias: "官方", credential_kind: "oauth", supplier_rule: {}};
  const suppliers = ["普通对话", "视频请求"].map((alias, index) => ({
    ...common, id: `b00000000000000${index}`, display_name: `supplier-b00000000000000${index}`, alias,
    credential_kind: "supplier", supplier_revision: 3, supplier_rule: {}, supplier_models: models,
    responses_ws_available: true, responses_ws_enabled: index === 0,
    request_count: index ? 20 : 80, input_tokens: 123, output_tokens: 456, equivalent_cost_usd: index ? "2" : "8",
    access_mode: index ? "shared" : "exclusive", authorized_user_ids: index ? [] : [role],
  }));
  let combination, suppliersEnabled = false;
  const id = "c000000000000001";
  const page = await browser.newPage({viewport, locale: "zh-CN", reducedMotion: "reduce"});
  const errors = [], writes = [];
  page.setDefaultTimeout(20000);
  page.on("pageerror", (error) => errors.push(error.message));
  await page.route("**/*", async route => {
    const req = route.request(), url = new URL(req.url()), target = url.pathname;
    assert.equal(url.origin, origin);
    const send = (json, status = 200) => route.fulfill({json, status});
    if (target === "/manage") return route.fulfill({body: read("index.html"), contentType: "text/html"});
    if (target === "/static/app.js") return route.fulfill({body: script, contentType: "application/javascript"});
    if (target === "/static/style.css") return route.fulfill({body: read("style.css"), contentType: "text/css"});
    if (target === "/static/theme.js") return route.fulfill({body: read("theme.js"), contentType: "application/javascript"});
    if (target === "/static/favicon.svg") return route.fulfill({body: read("favicon.svg"), contentType: "image/svg+xml"});
    if (target === (owner ? "/admin/upstream-accounts" : "/admin/me/providers")) {
      const accounts = [oauth, ...(suppliersEnabled ? combination ? [combination] : suppliers : [])];
      return send({all: true, providers: ["codex"], account_count: 3, max_accounts_per_user: 4, accounts,
        member_suppliers: suppliersEnabled, suppliers_enabled: suppliersEnabled});
    }
    if (target === prefix + "/oauth-accounts/rules") return send({catalog, models, suppliers: [{id: oauth.id, revision: 1, rule: oauth.supplier_rule}]});
    if (target === prefix + "/suppliers/rules") return send({catalog, models,
      suppliers: suppliers.map(({id, supplier_rule: rule, supplier_revision: revision}) => ({id, revision, rule, models}))});
    if (req.method() === "GET") return send({});
    const data = req.postDataJSON();
    writes.push([target, req.method(), data]);
    if (target === `${prefix}/oauth-accounts/${oauth.id}/rule`) {
      oauth.supplier_rule = data.rule;
      suppliersEnabled = true;
      return send({status: "ok", account_id: oauth.id, revision: 2});
    }
    if (target === prefix + "/suppliers/simulate") {
      if (data.features.includes("responses_compact")) return send({results: [{id, eligible: false, reason: "组合中没有同时支持该模型和请求功能的成员"}]});
      return send({results: [{id: "", matched_id: suppliers[0].id, eligible: true, reason: "命中规则"}]});
    }
    if (target === groups + "/coverage") {
      assert.equal(data.combination_id, id);
      assert.deepEqual(data.member_ids, suppliers.map((item) => item.id));
      const model = data.model || models[0];
      const hit = {matched_id: suppliers[model === models[0] ? 0 : 1].id, eligible:true, matched_rule:1, reason:"符合规则，可参与常规调度"};
      return send({model, models, labels:{responses:"Responses 对话", alpha_search:"Alpha Search 独立联网搜索", responses_compact:"Responses 上下文压缩", responses_ws:"Responses WebSocket"}, rows:[
        {...hit, endpoint:"responses", features:["responses"]},
        {endpoint:"responses_compact", features:["responses_compact"], eligible:false, reason:"组合中没有同时支持该模型和请求功能的成员",
          details:[{id:suppliers[0].id, reason:"未在仅接受中选择上下文压缩"}, {id:suppliers[1].id, reason:"模型不符合路由规则"}]},
        {...hit, endpoint:"alpha_search", features:["alpha_search"]},
        {...hit, endpoint:"responses_ws", features:["responses", "stream"]},
      ]});
    }
    if (target === `${prefix}/suppliers/${suppliers[0].id}/websocket`) {
      suppliers[0].responses_ws_enabled = data.enabled;
      return send({status: "ok", account_id: suppliers[0].id, revision: ++suppliers[0].supplier_revision, responses_ws_enabled: data.enabled});
    }
    if (target === groups + "/preview") {
      if (data.members.every((item) => item.rule)) return send({valid: true});
      return send({error: {code: "supplier_overlap", message: `供应商 ${suppliers[0].id} 和 ${suppliers[1].id} 可同时接收同一请求（responses）`}}, 409);
    }
    assert.ok(target === groups || target === groups + "/" + id);
    if (req.method() === "DELETE") {
      combination = null;
      return send({id, revision: 3});
    }
    data.members.forEach((item, i) => {
      if (item.rule) suppliers[i].supplier_rule = item.rule;
      suppliers[i].supplier_revision++;
    });
    combination = {...common, id, alias: data.name, display_name: data.name, members: suppliers,
      credential_kind: "combination", combination_revision: (data.revision || 0) + 1};
    return send({id, revision: combination.combination_revision});
  });
  await serveDashboardArt(page);
  await page.goto(origin + (owner ? "/manage#upstream-accounts" : "/manage#providers"));
  await page.evaluate((role) => {
    bindUI();
    initializeDateFilters();
    renderState({user: {id: role, username: role, role, status: "active"}, recently_verified: true,
      marketplace: {enabled: true}, projects: [], api_keys: [], passkeys: []});
  }, role);
  const fits = async locator => assert.ok(await locator.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
  const shot = async name => {
    if (!process.env.SCREENSHOT_DIR) return;
    mkdirSync(process.env.SCREENSHOT_DIR, {recursive: true});
    await page.screenshot({path: path.join(process.env.SCREENSHOT_DIR, `combination-${role}-${viewport.width}-${name}.png`)});
  };
  const rule = (key) => page.locator("#supplier-rule-" + key);
  const group = (key) => page.locator("#combination-" + key);
  const open = page.locator(owner ? "#upstream-combination-open" : "#provider-combination-open");
  const card = (key) => page.locator(`[data-account-id="${key}"]`).first();
  await card(oauth.id).locator(".supplier-rule-open").click();
  assert.equal(await open.isVisible(), false);
  await rule("model-mode").selectOption("exclude_models");
  await rule("apply").click();
  await rule("dialog").getByText(/请至少勾选一个模型/).waitFor();
  const model = rule("model-list").locator('input[value="gpt-5.4"]');
  await model.check();
  await fits(rule("fields"));
  await shot("oauth");
  await rule("apply").click();
  await rule("dialog").waitFor({state: "hidden"});
  if (owner && !(await page.locator("#upstream-add-details").evaluate(node => node.open))) {
    await page.locator("#upstream-add-details > summary").click();
  }
  await open.waitFor();
  await page.locator(owner ? "#upstream-supplier-open" : "#provider-supplier-open").click();
  const supplierForm = page.locator("#provider-supplier-form");
  await supplierForm.locator("input[name=alias]").fill("搜索与对话");
  await supplierForm.locator("#provider-supplier-rule").click();
  await rule("dialog").getByLabel(/仅接受 独立联网搜索/).check();
  await rule("new").click();
  await rule("dialog").getByLabel(/排除 独立联网搜索/).check();
  await rule("model-mode").selectOption("exclude_models");
  await rule("model-list").locator('input[value="gpt-6.3-astra"]').check();
  await rule("fields").evaluate(el => el.scrollTop = 0);
  await fits(rule("fields"));
  await shot("routes");
  await rule("apply").click();
  await supplierForm.getByText(/2 条路由/).waitFor();
  assert.equal(await supplierForm.locator("input[name=alias]").inputValue(), "搜索与对话");
  await supplierForm.locator("[data-close]").click();
  assert.deepEqual(writes[0], [`${prefix}/oauth-accounts/${oauth.id}/rule`, "PUT", {
    revision: 1, rule: {only: [], exclude: [], exclude_models: [models[0]], policy: "mixed", match: "declared"},
  }]);
  await open.click();
  await group("name").fill("日常对话");
  const options = group("candidates").locator(".combination-option");
  assert.equal(await options.count(), 2);
  for (const row of await options.all()) await row.locator("input").check();
  await group("preview").click();
  await group("dialog").getByText(/普通对话 和 视频请求 可同时接收/).waitFor();
  assert.equal(await group("candidates").locator(".combination-conflict").count(), 2);
  await fits(group("fields"));
  await shot("conflict");
  await options.first().getByRole("button").click();
  await rule("model-mode").selectOption("only_models");
  await model.check();
  await rule("apply").click();
  await options.last().getByRole("button").click();
  await rule("copy").locator("summary").click();
  await rule("invert").click();
  assert.equal(await rule("model-mode").inputValue(), "exclude_models");
  assert.ok(await model.isChecked());
  await rule("preview").click();
  await rule("websocket").check();
  await rule("apply").click();
  await rule("results").getByText(/匹配成员 普通对话/).waitFor();
  const simulation = writes.at(-1)[2];
  assert.equal(simulation.websocket, true);
  assert.deepEqual(simulation.features, ["responses", "stream"]);
  assert.deepEqual(simulation.member_ids, suppliers.map((item) => item.id));
  assert.deepEqual(simulation.rules[0].rule.only_models, [models[0]]);
  await rule("preview").click();
  await rule("apply").click();
  await group("preview").click();
  await group("dialog").getByText(/功能路由互不重合/).waitFor();
  await shot("draft");
  await group("save").click();
  const groupCard = card(id);
  await groupCard.waitFor();
  const create = writes.at(-1);
  assert.equal(create[0], groups);
  assert.equal(create[1], "POST");
  assert.equal(create[2].access_mode, owner ? "exclusive" : "shared");
  assert.deepEqual(create[2].members.map(item => item.revision), [3, 3]);
  assert.deepEqual(create[2].members[1].rule.exclude_models, [models[0]]);
  assert.equal(await groupCard.locator("h3").first().innerText(), "日常对话");
  if (owner) await groupCard.locator(".upstream-account-details > summary").click();
  const members = groupCard.locator(".combination-member");
  assert.equal(await members.count(), 2);
  assert.match(await members.first().innerText(), /80 次请求/);
  assert.match(await members.last().innerText(), /20 次请求/);
  assert.equal(await members.locator(".upstream-access-button, .upstream-allocation-input, input[name=concurrent_limit]").count(), 0);
  assert.equal(await groupCard.locator(".upstream-access-button").count(), owner ? 1 : 0);
  await groupCard.locator(".combination-inspect").click();
  await group("filters").getByText("未覆盖 1").waitFor();
  const gap = group("results").locator('[data-state="gap"]');
  await gap.locator("summary").click();
  await group("coverage").evaluate(el => el.scrollIntoView({block:"start"}));
  assert.doesNotMatch(await group("impact").innerText(), /null/);
  await fits(group("fields"));
  await shot("coverage");
  await group("filters").getByText("未覆盖 1").click();
  assert.equal(await group("results").locator("details").count(), 1);
  await gap.locator("summary").click();
  await gap.getByText("带入模拟器").click();
  await rule("results").getByText(/没有同时支持/).waitFor();
  assert.deepEqual(writes.at(-1)[2].features, ["responses_compact"]);
  await rule("cancel").click();
  await group("cancel").click();
  for (const supplier of suppliers) assert.equal(await card(supplier.id).count(), 0);
  await members.first().locator("summary").click();
  await members.first().locator(".supplier-rule-open").waitFor();
  assert.equal(await groupCard.locator(".supplier-ws-switch").count(), 2);
  assert.equal(await members.first().getByRole("switch", {name: /普通对话/}).getAttribute("aria-checked"), "true");
  assert.equal(await members.last().locator(".supplier-ws-switch").getAttribute("aria-checked"), "false");
  assert.match(await members.first().innerText(), /579/);
  await fits(groupCard);
  await members.first().scrollIntoViewIfNeeded();
  await shot("usage");
  if (process.env.SCREENSHOT_DIR && !owner && viewport.width === 390) {
    await page.locator("#notice").waitFor({state: "hidden"});
    await members.first().locator(".supplier-ws").evaluate(el => el.scrollIntoView({block: "center"}));
    await page.screenshot({path: path.join(process.env.SCREENSHOT_DIR, "supplier-websocket-combination-member.png")});
  }
  await members.first().getByRole("switch").click();
  await members.first().locator("summary").getByText(/WS 已关闭/).waitFor();
  assert.deepEqual(writes.at(-1), [`${prefix}/suppliers/${suppliers[0].id}/websocket`, "PUT", {revision: 4, enabled: false}]);
  await groupCard.locator(".combination-edit").click();
  await group("name").fill("新版组合");
  await group("save").click();
  await groupCard.getByText("新版组合", {exact: true}).first().waitFor();
  assert.deepEqual(writes.at(-1), [groups + "/" + id, "PUT", {name: "新版组合", revision: 1,
    members: suppliers.map(({id}, index) => ({id, revision: index === 0 ? 5 : 4}))}]);
  await groupCard.locator(".combination-edit").click();
  await group("remove").click();
  await group("impact").getByText(owner ? /成员将停用，仅授权给你/ : /成员将停用，仍归你所有/).waitFor();
  await group("save").click();
  await card(suppliers[0].id).waitFor();
  assert.deepEqual(writes.at(-1), [groups + "/" + id, "DELETE", {revision: 2}]);
  assert.deepEqual(errors, []);
  await page.close();
}

(async () => {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    for (const viewport of [{width: 390, height: 844}, {width: 1360, height: 950}]) {
      for (const role of ["owner", "member"]) await exercise(browser, role, viewport);
    }
  } finally { await browser.close(); }
})();
