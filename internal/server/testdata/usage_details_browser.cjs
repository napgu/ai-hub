"use strict";
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");

// Synthetic usage metadata only. No live gateway, credentials or billing.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const read = (name) => dashboardAsset(name);
const source = read("app.js");
const script = source.slice(0, source.lastIndexOf("\nstart().catch("));
const requestID = "0123456789abcdef0123456789abcdef";
const physicalID = "a123456789abcdef";
const initial = {user: {id: "self", username: "demo", role: "member", status: "active"}, projects: [], api_keys: [], passkeys: []};
const defaultColumns = ["time", "model", "tokens", "cost", "performance", "status"];
const ownerColumns = ["time", "model", "tokens", "cost", "performance", "upstream", "status"];
const memberColumns = ["time", "key", "project", "model", "effort", "endpoint", "tokens", "cost", "performance", "tier", "status", "http", "request"];
const preference = "shuiyuan-usage-columns-v1";
const samples = [
  [255, 9510, 3410, "26.8"], [398, 12270, 1240, "32.4"], [387, 9510, 1210, "40.7"],
  [371, 7910, 1250, "46.9"], [372, 16900, 7960, "22.0"], [102, 4450, 1930, "22.9"],
];
const successful = {State: "completed", HTTPStatus: 200, ErrorCode: null, Endpoint: "responses",
  InputTokens: 10000, CachedInputTokens: 8000, ReasoningTokens: 50};
const sampleRows = samples.map(([OutputTokens, DurationMillis, TTFTMillis]) => ({...successful, OutputTokens, DurationMillis, TTFTMillis}));
const streamed = {...sampleRows[0], route_features: ["stream", "reasoning_effort_xhigh"], ContextClass: "long",
  CacheWriteTokensPresent: true, CacheWriteTokens: 300, CacheWriteTTLPresent: true, CacheWrite5mTokens: 240, CacheWrite1hTokens: 60,
  RequestedServiceTier: "auto", ActualServiceTier: "priority", PricingServiceTier: "priority",
  original_cost_usd: "0.005", charged_usd: "0.01"};

async function initialize(page, session = initial) {
  await page.evaluate((value) => {
    bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok");
    window.copied = [];
    copyText = async (value) => { window.copied.push(value); };
  }, session);
}

async function checkColumns(page, expected) {
  const ids = (selector) => page.locator(selector).evaluateAll((cells) => cells.map((cell) => cell.dataset.column));
  assert.deepEqual(await ids(".usage-record-table th[data-column]"), expected);
  assert.deepEqual(await ids("#usage-rows tr:first-child td[data-column]"), expected);
}

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1080}, locale: "zh-CN"});
    page.setDefaultTimeout(20000);
    await page.clock.setFixedTime(new Date("2026-12-14T11:00:00Z"));
    const errors = [], lists = [], modelLists = [], exports = [];
    let actor = "self", failExport = false, failure = "", release, customRows;
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, contentType = "application/json", status = 200) => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (url.pathname === "/usage" || url.pathname === "/manage") return send(read("index.html"), "text/html");
      if (url.pathname === "/static/style.css") return send(read("style.css"), "text/css");
      if (url.pathname === "/static/theme.js") return send(read("theme.js"), "application/javascript");
      if (url.pathname === "/static/app.js") return send(script, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(read("favicon.svg"), "image/svg+xml");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/admin/usage/models") {
        modelLists.push(url.search);
        return send({from: url.searchParams.get("from"), until: url.searchParams.get("until"),
          models: [{model: "gpt-example", charged_usd: "0.01", requests: 1, tokens: 100}], total: {charged_usd: "0.01"}});
      }
      if (url.pathname === "/admin/usage.csv") {
        exports.push(url.search);
        if (failExport) return send({error: {message: "secret response"}}, "application/json", 503);
        return send("request_id\n" + requestID + "\n", "text/csv; charset=utf-8");
      }
      assert.equal(url.pathname, "/admin/usage");
      lists.push(url.search);
      const user = url.searchParams.get("user_id") || actor;
      if (failure === "offline") return route.abort("internetdisconnected");
      if (failure === "slow") await new Promise((resolve) => { release = resolve; });
      if (failure === "forbidden") return send({error: {message: "无权查看"}}, "application/json", 403);
      const row = {UserID: user, State: "failed", Model: url.searchParams.get("model") || "gpt-example",
        RequestedAt: "2026-12-14T10:30:45Z", RequestID: requestID, HTTPStatus: 429, ErrorCode: "upstream_rate_limited",
        UpstreamRequestID: "private-upstream", upstream_account_id: url.searchParams.get("scope") === "manage" ? physicalID : "private-account", upstream_alias: "private-alias"};
      if (customRows) return send({summary: {requests: customRows.length}, requests: customRows.map((data) => ({...row, ...data}))});
      const funding = {group_usd: "0", subscription_usd: "0.01", wallet_guga: "0.000001", wallet_usd: "0.000001"};
      return send({summary: {requests: 503, tokens: 50000, original_cost_usd: "0.105", charged_usd: "0.110001",
        funding: {...funding, group_usd: "0.10"}}, requests: [
        row, {...row, Model: "example-model", ErrorCode: "cgk_v1_secret", RequestID: "private-secret", HTTPStatus: 502},
        {...row, State: "degraded", HTTPStatus: 200, ErrorCode: null, RequestedModel: "gpt-original"},
        ...[streamed, ...sampleRows.slice(1)].map((data) => ({...row, ...data})),
        ...["images.generations", "images.edits"].map(Endpoint => ({...row, Endpoint, Model: "gpt-image-2", State: "completed",
          HTTPStatus: 200, ErrorCode: null, original_cost_usd: "0.05", charged_usd: "0.05"})),
        {...row, State: "completed", HTTPStatus: 200, ErrorCode: null, Endpoint: "alpha.search", funding, original_cost_usd: "0.005", charged_usd: "0.010001"},
      ]});
    });
    await serveDashboardArt(page);
    await page.goto("http://127.0.0.1:8765/usage");
    await initialize(page);
    const csv = page.locator("#csv-link"), rows = page.locator("#usage-rows");
    const filter = page.locator("#usage-filter"), hints = page.locator("#usage-filter-status");
    const execution = filter.locator("[name=upstream_account_id]");
    assert.ok(await execution.isHidden() && await execution.isDisabled());
    const model = filter.locator("[name=model]"), apply = filter.locator("[type=submit]");
    const toggle = page.locator("#usage-columns-toggle"), panel = page.locator("#usage-columns-panel");
    const option = (name) => panel.locator(`input[type=checkbox][value="${name}"]`);
    const performance = rows.locator('td[data-column="performance"]');
    const href = () => csv.getAttribute("href");
    const done = () => page.waitForFunction(() => !usagePending && !document.querySelector("#usage-filter button[type=submit]").disabled);
    const settings = async (open) => {
      if ((await panel.isVisible()) !== open) await toggle.click();
      assert.equal(await toggle.getAttribute("aria-expanded"), String(open));
    };
    const requestScope = async (scope, userID = null) => {
      assert.equal(await href(), "/admin/usage.csv" + lists.at(-1));
      await page.click("#usage-models-toggle"); await done();
      assert.equal(modelLists.at(-1), lists.at(-1));
      await page.click("#usage-details-toggle"); await done();
      for (const query of [lists.at(-1), modelLists.at(-1)]) {
        const params = new URLSearchParams(query);
        assert.equal(params.get("scope"), scope);
        assert.equal(params.get("user_id"), userID);
      }
    };
    await page.waitForSelector("#usage-models-time[data-state=ready]");
    assert.equal(lists.length, 0);
    const window24h = new URLSearchParams(modelLists.at(-1));
    assert.equal(Date.parse(window24h.get("until")) - Date.parse(window24h.get("from")), 86400000);
    assert.equal(await href(), null);
    failure = "offline";
    await page.click("#usage-details-toggle");
    await rows.getByText(/检查网络/).waitFor();
    assert.equal(modelLists.at(-1), lists.at(-1));
    assert.equal(await href(), null);
    assert.equal(await rows.locator("td.table-message").getAttribute("colspan"), String(defaultColumns.length));
    failure = "";
    await apply.click(); await done();
    const original = lists.at(-1);
    assert.equal(await href(), "/admin/usage.csv" + original);
    assert.equal(new URLSearchParams(original).get("scope"), "self");
    await checkColumns(page, defaultColumns);
    assert.deepEqual(await performance.locator(".usage-tps").allTextContents(),
      ["—", "—", "—", ...samples.map((sample) => sample[3] + " tok/s"), "—", "—", "—"]);
    assert.equal(await performance.nth(3).locator(".usage-ttft").textContent(), "3.41s");
    assert.equal(await performance.nth(3).locator(".usage-duration").textContent(), "9.51s");
    const streamRow = rows.locator("tr").nth(3), normalRow = rows.locator("tr").nth(4);
    const speed = streamRow.locator(".usage-rate-detail");
    await speed.locator("summary").click();
    assert.match(await speed.innerText(), /首 Token 后估算 41\.8 tok\/s/);
    assert.equal(await normalRow.locator(".usage-rate-detail").count(), 0);
    const tokens = streamRow.locator('td[data-column="tokens"] .usage-token-details');
    await tokens.locator("summary").click();
    assert.match(await tokens.textContent(), /未命中输入 2,000.*缓存命中率 80.*缓存写入 300.*推理 50.*总计 10,255.*5 分钟 240.*1 小时 60/);
    assert.match(await normalRow.locator('td[data-column="tokens"]').textContent(), /缓存写入 未观测/);
    assert.match(await streamRow.locator('td[data-column="cost"]').textContent(), /长上下文.*原价 US\$0\.005.*实际扣费 US\$0\.01.*计价服务层 priority/);
    assert.match(await page.locator("#usage-export-limit").innerText(), /最多导出最近 500 条/);
    assert.doesNotMatch(await rows.textContent(), /cgk_v1|private|secret/);
    assert.match(await rows.textContent(), /Alpha Search 联网搜索/);
    for (const label of ["Images 文生图 · 按次", "Images 图片编辑 · 按次"]) {
      const image = rows.locator("tr").filter({hasText: label});
      assert.match(await image.textContent(), /gpt-image-2/);
      assert.match(await image.locator(".usage-cost-details").first().textContent(), /原价 US\$0\.05实际扣费 US\$0\.05/);
    }
    assert.equal(await rows.locator(".usage-help").count(), 2);
    assert.equal(await page.locator("#usage-original-usd").textContent(), "US$0.105");
    assert.equal(await page.locator("#usage-charged-usd").textContent(), "≈US$0.11");
    assert.match(await page.locator("#usage-funding").textContent(), /群组支付 US\$0\.10.*订阅消耗 US\$0\.01.*余额扣款 Guga\u00a00\.000001（抵扣 US\$0\.000001）/);
    assert.equal(await page.locator("#usage-funding .guga-mark").count(), 1);
    const first = rows.locator("tr").first();
    assert.match(await first.locator(".usage-cost-details").first().textContent(), /原价 —实际扣费 —/);
    const costs = rows.locator("tr").last().locator(".usage-cost-details:visible");
    await costs.locator("summary").click();
    assert.match(await costs.textContent(), /订阅消耗 US\$0\.01.*余额扣款 Guga\u00a00\.000001（抵扣 US\$0\.000001）/);
    assert.equal(await costs.locator(".guga-mark").count(), 1);
    assert.match(await costs.innerText(), /原价 US\$0\.005\s+实际扣费 US\$0\.010001/);
    await first.locator(".usage-help summary").press("Enter");
    assert.equal(await first.getByText("查看额度").getAttribute("href"), "#billing");
    await first.getByText("复制请求编号").click();
    assert.deepEqual(await page.evaluate(() => window.copied), [requestID]);
    assert.match(await first.textContent(), /上游服务已限流.*请求编号已复制/);
    await model.fill("draft");
    assert.match(await hints.innerText(), /筛选条件尚未应用/);
    assert.equal(await href(), "/admin/usage.csv" + original);
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({width, height: width === 1440 ? 1080 : 844});
      await page.evaluate((width) => {
        document.documentElement.dataset.theme = width === 390 ? "dark" : "light";
        document.activeElement.blur();
        window.scrollTo({top: 0, behavior: "instant"});
      }, width);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      assert.equal(await first.locator(".usage-help").evaluate((node) => node.scrollWidth <= node.clientWidth + 1), true);
      if (width < 850) {
        assert.match(await first.innerText(), /HTTP 429/);
        const details = rows.locator("tr").last().locator(".record-details");
        if (width === 390) {
          await details.locator("summary").first().click();
          await costs.locator("summary").click();
          await rows.locator("tr").nth(3).locator(".record-details > summary").click();
        }
        assert.match(await costs.innerText(), /原价 US\$0\.005\s+实际扣费 US\$0\.010001/);
        assert.match(await rows.locator("tr").nth(3).innerText(), /26\.8 tok\/s/);
      }
      await page.screenshot({path: path.join(screenshots, "usage-details-" + width + ".png"), fullPage: true, animations: "disabled"});
    }
    // Changing columns on a narrow screen must not apply the draft or repeat a request.
    const listCount = lists.length;
    await settings(true);
    for (const name of ["time", "status"]) {
      assert.ok(await option(name).isChecked());
      assert.ok(await option(name).isDisabled());
    }
    assert.equal(await option("upstream").count(), 0);
    await page.click("#usage-columns-all");
    await checkColumns(page, memberColumns);
    assert.equal(await streamRow.locator('td[data-column="effort"]').textContent(), "XHigh");
    assert.equal(await normalRow.locator('td[data-column="effort"]').textContent(), "—");
    assert.equal(await streamRow.locator('td[data-column="endpoint"]').textContent(), "/v1/responses");
    assert.match(await streamRow.locator('td[data-column="tier"]').textContent(), /实际 priority.*请求 auto/);
    assert.doesNotMatch(await rows.textContent(), /private-account|private-alias|private-upstream|cgk_v1/);
    await option("request").press("Escape");
    assert.ok(await panel.isHidden());
    assert.ok(await toggle.evaluate((button) => button === document.activeElement));
    const phoneDetails = streamRow.locator(".record-details");
    assert.equal(await phoneDetails.evaluate(node => node.open), true);
    assert.equal(await costs.evaluate(node => node.open), true);
    await phoneDetails.getByRole("button", {name: "复制请求编号"}).click();
    assert.deepEqual(await page.evaluate(() => window.copied), [requestID, requestID]);
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await settings(true);
    await option("model").uncheck();
    assert.equal(await rows.locator("[data-column=model]").count(), 0);
    await option("performance").uncheck();
    assert.equal(await rows.locator(".usage-performance").count(), 0, "hidden columns must also leave the mobile details");
    await settings(true);
    await page.click("#usage-columns-reset");
    await checkColumns(page, defaultColumns);
    await settings(false);
    assert.equal(lists.length, listCount);
    assert.match(await hints.innerText(), /尚未应用/);
    assert.equal(await href(), "/admin/usage.csv" + original);
    await page.click("#usage-refresh"); await done();
    assert.equal(lists.length, listCount + 1);
    assert.equal(lists.at(-1), original);
    assert.equal(await model.inputValue(), "draft");
    assert.match(await hints.innerText(), /尚未应用/);
    const download = page.waitForEvent("download");
    await csv.click();
    assert.equal((await download).suggestedFilename(), "codex-gateway-usage.csv");
    assert.deepEqual(exports, [original]);
    await page.setViewportSize({width: 1440, height: 1080});
    failExport = true;
    await csv.click();
    await filter.getByText(/导出失败/).waitFor();
    assert.doesNotMatch(await filter.textContent(), /secret/);
    failure = "offline";
    await apply.click(); await done();
    assert.match(await filter.innerText(), /检查网络.*仍显示上次/);
    assert.equal(await href(), "/admin/usage.csv" + original);
    assert.match(await first.innerText(), /gpt-example/);
    failure = "slow";
    const pending = page.waitForRequest((req) => new URL(req.url()).pathname === "/admin/usage");
    await apply.click();
    await pending;
    assert.equal(await href(), null);
    await model.fill("new-draft");
    release();
    await done();
    assert.match(await hints.innerText(), /尚未应用/);
    assert.equal(new URL(await href(), page.url()).searchParams.get("model"), "draft");
    assert.equal(new URL(await href(), page.url()).searchParams.get("scope"), "self");
    await model.fill("draft");
    assert.equal(await hints.textContent(), "");

    actor = "admin";
    await page.evaluate(async (value) => {
      history.replaceState(null, "", "/manage#usage");
      renderState({...value, user: {...value.user, role: "owner", id: "admin"}});
    }, initial);
    assert.equal(await href(), null);
    failure = "";
    await page.evaluate(() => drillDownUser({id: "other", username: "other"}));
    await requestScope("manage", "other");
    await checkColumns(page, ownerColumns);
    assert.match(await rows.textContent(), /private-alias/);
    assert.equal(await rows.locator('a[href="#billing"]').count(), 0);
    await execution.focus();
    assert.equal(await page.locator("#usage-execution-accounts option").count(), 1);
    assert.equal(await page.locator("#usage-execution-accounts option").getAttribute("value"), physicalID);
    await execution.fill("g123");
    assert.equal(await execution.evaluate(input => input.checkValidity()), false);
    await execution.fill(physicalID.toUpperCase());
    await apply.click(); await done();
    await requestScope("manage", "other");
    assert.equal(new URLSearchParams(lists.at(-1)).get("upstream_account_id"), physicalID);
    await page.locator('[data-remove-filter="upstream_account_id"]').click(); await done();
    assert.equal(await execution.inputValue(), "");
    assert.equal(new URLSearchParams(lists.at(-1)).has("upstream_account_id"), false);
    await execution.fill(physicalID);
    // A monitor link must start with the request's own day and model,
    // even if the global tab is filtered to an unrelated month and model.
    await page.evaluate((id) => {
      byId("global-filter").elements.model.value = "unrelated";
      return drillDownUser({id: "other", username: "other"}, {
        RequestedAt: "2026-12-14T10:30:45Z", Model: "gpt-example", RequestID: id,
      });
    }, requestID);
    assert.equal(new URLSearchParams(lists.at(-1)).get("model"), "gpt-example");
    assert.equal(await execution.inputValue(), "");
    assert.equal(await filter.locator("[name=from]").inputValue(), "2026-12-14");
    assert.equal(await filter.locator("[name=until]").inputValue(), "2026-12-14");
    assert.ok(await first.evaluate(el => el === document.activeElement));
    await settings(true);
    await option("upstream").uncheck();
    await settings(false);
    await model.fill("unsaved");
    await execution.fill(physicalID);
    await page.click("#usage-reset"); await done();
    assert.equal(await execution.inputValue(), "");
    await requestScope("manage", "other");
    assert.equal(await model.inputValue(), "");
    assert.equal(await filter.locator("[name=user_id]").inputValue(), "other");
    await checkColumns(page, defaultColumns);
    assert.doesNotMatch(await rows.textContent(), /private-alias/);
    await settings(true);
    await page.click("#usage-columns-reset");
    await settings(false);
    assert.match(await rows.textContent(), /private-alias/);
    failExport = false;
    const ownerDownload = page.waitForEvent("download");
    await csv.click(); await ownerDownload;
    assert.equal(exports.at(-1), lists.at(-1));
    assert.equal(new URLSearchParams(exports.at(-1)).get("scope"), "manage");
    failure = "forbidden";
    await apply.click(); await done();
    assert.equal(await href(), null);
    assert.doesNotMatch(await rows.textContent(), /private/);
    assert.equal(await page.locator("#usage-original-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-charged-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-funding").textContent(), "");
    assert.ok(await page.locator("#usage-funding").isHidden());
    failure = "slow";
    const waiting = page.waitForRequest((req) => new URL(req.url()).pathname === "/admin/usage");
    await apply.click();
    await waiting;
    actor = "self";
    await page.evaluate((value) => { history.replaceState(null, "", "/usage"); renderState(value); }, initial);
    release();
    await done();
    assert.equal(await href(), null);
    assert.equal(await filter.locator("[name=user_id]").inputValue(), "");
    assert.ok(await execution.isHidden() && await execution.isDisabled());
    assert.equal(await page.locator("#usage-execution-accounts option").count(), 0);
    assert.doesNotMatch(await rows.textContent(), /private/);
    assert.equal(await page.locator("#usage-original-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-charged-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-funding").textContent(), "");
    assert.ok(await page.locator("#usage-funding").isHidden());

    // Only successful output counts towards throughput. Missing timing must not
    // be coerced to zero, and a missing TTFT does not change the denominator.
    failure = "";
    const sample = sampleRows[0];
    customRows = [
      {...sample, State: "degraded"}, {...sample, TTFTMillis: null}, {...sample, State: "failed", HTTPStatus: 502},
      {...sample, State: "cancelled", HTTPStatus: 499}, {...sample, State: "in_progress"},
      {...sample, OutputTokens: 0}, {...sample, DurationMillis: 0}, {...sample, DurationMillis: null},
      {...sample, DurationMillis: -1}, {...sample, OutputTokens: null},
      {...streamed, TTFTMillis: streamed.DurationMillis}, {...streamed, TTFTMillis: null},
      {...sample, Endpoint: "images.generations"}, {...sample, Endpoint: "alpha.search"},
    ];
    await page.setViewportSize({width: 1440, height: 1080});
    const reopen = async (session) => {
      await page.reload(); await initialize(page, session);
      await page.click("#usage-details-toggle");
      await rows.locator("td[data-column=time]").first().waitFor();
    };
    await reopen(initial);
    await requestScope("self");
    assert.deepEqual(await performance.locator(".usage-tps").allTextContents(),
      ["26.8 tok/s", "26.8 tok/s", "—", "—", "—", "—", "—", "—", "—", "—", "26.8 tok/s", "26.8 tok/s", "—", "—"]);
    assert.equal(await rows.locator(".usage-rate-detail").count(), 0);
    assert.equal(await performance.nth(1).locator(".usage-ttft").textContent(), "—");
    assert.equal(await performance.nth(2).locator(".usage-duration").textContent(), "9.51s");
    assert.equal(await performance.nth(7).locator(".usage-duration").textContent(), "—");
    assert.doesNotMatch(await rows.textContent(), /NaN|Infinity/);

    await settings(true);
    await option("endpoint").check();
    const preferred = ["time", "model", "endpoint", "tokens", "cost", "performance", "status"];
    await checkColumns(page, preferred);
    assert.deepEqual(await page.evaluate((key) => JSON.parse(localStorage.getItem(key)), preference), preferred);
    await reopen(initial);
    await checkColumns(page, preferred);

    // Even a signed-in Owner on /usage must not see /manage data, including
    // through forged column preferences, injected response fields or CSV links.
    await page.evaluate((key) => localStorage.setItem(key, JSON.stringify(["upstream", "unknown", "model", "model", "performance"])), preference);
    actor = "admin";
    const owner = {...initial, user: {...initial.user, role: "owner", id: actor}};
    customRows = Array.from({length: 500}, (_, index) => ({...sample, Model: "model-" + index}));
    await reopen(owner);
    await requestScope("self");
    assert.ok(await execution.isHidden() && await execution.isDisabled());
    assert.equal(await rows.locator("tr").count(), 500);
    assert.doesNotMatch(await page.locator(".usage-record-table caption").textContent(), /上游账号/);
    await settings(true);
    assert.equal(await option("upstream").count(), 0);
    assert.equal(await option("unknown").count(), 0);
    assert.equal(await page.locator(".usage-record-table [data-column=upstream]").count(), 0);
    assert.equal(await page.locator(".usage-record-table th[data-column=model]").count(), 1);
    assert.equal(await page.locator(".usage-record-table th[data-column=time], .usage-record-table th[data-column=status]").count(), 2);
    const readsBeforeAll = lists.length;
    await page.click("#usage-columns-all");
    await checkColumns(page, memberColumns);
    assert.equal(lists.length, readsBeforeAll);
    assert.equal(await performance.count(), 500);
    assert.match(await rows.locator("tr").last().textContent(), /model-499/);
    assert.doesNotMatch(await rows.textContent(), /private-account|private-alias|private-upstream/);
    await settings(false);
    customRows = [];
    await apply.click(); await done();
    assert.equal(await rows.locator("td.table-message").getAttribute("colspan"), String(memberColumns.length));
    await page.setViewportSize({width: 390, height: 844});
    customRows = null;
    actor = "self";
    await page.reload(); await initialize(page, initial);
    await page.waitForSelector("#usage-models-time[data-state=ready]");
    await page.click("#usage-details-toggle"); await done();
    await page.evaluate(() => window.scrollTo({top: 0, behavior: "instant"}));
    const unfiltered = Math.round((await first.boundingBox()).y);
    console.log("first request before filters at 390", unfiltered);
    assert.ok(unfiltered < 844);
    await page.screenshot({path: path.join(screenshots, "usage-default-390.png")});
    await page.click("#usage-models-toggle"); await done();
    // A composing Enter must never select a suggestion or submit the drawer.
    await page.evaluate(() => {
      const host = byId("usage-model-picker");
      bindModelCombobox(host, byId("usage-filter").elements.model, updateCSVLink);
      host.comboModels = [{id: "gpt-example"}];
    });
    const readCount = lists.length;
    const drawer = page.locator("#usage-drawer"), open = page.locator("#usage-filter-open");
    await open.click();
    await page.keyboard.press("Escape");
    await drawer.waitFor({state: "hidden"});
    assert.ok(await open.evaluate(el => el === document.activeElement));
    await open.click();
    await page.setViewportSize({width: 320, height: 844});
    await page.selectOption("#usage-range", "custom");
    assert.ok(await drawer.locator("[name=from]").isVisible());
    assert.ok(await drawer.evaluate(el => el.scrollWidth <= el.clientWidth));
    await page.selectOption("#usage-range", "day");
    await page.setViewportSize({width: 390, height: 844});
    await model.focus();
    await model.press("ArrowUp");
    await model.dispatchEvent("keydown", {key: "Enter", isComposing: true});
    assert.equal(await model.inputValue(), "");
    assert.equal(await model.getAttribute("aria-expanded"), "true");
    await model.press("Escape");
    assert.ok(await drawer.isVisible());
    await drawer.locator("[name=state]").selectOption("failed");
    await page.screenshot({path: path.join(screenshots, "usage-drawer.png")});
    await apply.click(); await done();
    await drawer.waitFor({state: "hidden"});
    const scope = new URLSearchParams(modelLists.at(-1));
    assert.equal(scope.get("state"), "failed");
    assert.equal(lists.length, readCount);
    await page.click("[data-usage-model]");
    await first.waitFor(); await done();
    scope.set("model", "gpt-example");
    assert.deepEqual(Object.fromEntries(new URLSearchParams(lists.at(-1))), Object.fromEntries(scope));
    assert.equal(await href(), "/admin/usage.csv" + lists.at(-1));
    for (const width of [390, 320, 850, 851, 1440]) {
      await page.setViewportSize({width, height: 844});
      await page.evaluate(() => window.scrollTo({top: 0, behavior: "instant"}));
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), String(width));
      const top = Math.round((await first.boundingBox()).y);
      console.log("first request at", width, top);
      if (width === 390) assert.ok(top < 844);
      await page.screenshot({path: path.join(screenshots, "usage-result-" + width + ".png")});
    }
    await page.setViewportSize({width: 390, height: 844});
    assert.ok(await page.locator("#usage-original-usd").isHidden());
    await page.click("#usage-metrics-toggle");
    assert.ok(await page.locator("#usage-original-usd").isVisible());
    await page.click("#usage-models-toggle"); await done();
    await page.click('[data-remove-filter=model]'); await done();
    scope.delete("model");
    assert.deepEqual(Object.fromEntries(new URLSearchParams(modelLists.at(-1))), Object.fromEntries(scope));
    assert.equal(await model.inputValue(), "");
    await page.clock.setFixedTime(new Date("2026-12-14T11:15:00Z"));
    await page.click("#usage-models-refresh"); await done();
    const refreshed = new URLSearchParams(modelLists.at(-1));
    assert.equal(refreshed.get("state"), "failed");
    assert.equal(Date.parse(refreshed.get("until")) - Date.parse(scope.get("until")), 15 * 60000);
    assert.deepEqual(errors, []);
    console.log("usage details browser checks passed");
  } finally {
    await browser.close();
  }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
