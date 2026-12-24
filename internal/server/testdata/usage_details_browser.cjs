"use strict";
const {dashboardAsset} = require("./dashboard-assets.cjs");

// Synthetic usage metadata only. No live gateway, credentials or billing.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const read = (name) => dashboardAsset(name);
const source = read("app.js");
const script = source.slice(0, source.lastIndexOf("\nstart().catch("));
const requestID = "0123456789abcdef0123456789abcdef";
const initial = {user: {id: "self", username: "demo", role: "member", status: "active"}, projects: [], api_keys: [], passkeys: []};

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1080}, locale: "zh-CN"});
    page.setDefaultTimeout(6000);
    const errors = [], lists = [], exports = [];
    let actor = "self", failExport = false, failure = "", release;
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, contentType = "application/json", status = 200) => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (url.pathname === "/") return send(read("index.html"), "text/html");
      if (url.pathname === "/static/style.css") return send(read("style.css"), "text/css");
      if (url.pathname === "/static/theme.js") return send(read("theme.js"), "application/javascript");
      if (url.pathname === "/static/app.js") return send(script, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(read("favicon.svg"), "image/svg+xml");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/admin/usage/models") return send({models: [], total: {charged_usd: "0"}});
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
        UpstreamRequestID: "private-upstream", upstream_account_id: "private-account", upstream_alias: "private-alias"};
      const funding = {group_usd: "0", subscription_usd: "0.01", wallet_guga: "0.000001", wallet_usd: "0.000001"};
      return send({summary: {requests: 503, tokens: 50000, original_cost_usd: "0.105", charged_usd: "0.110001",
        funding: {...funding, group_usd: "0.10"}}, requests: [
        row, {...row, Model: "example-model", ErrorCode: "cgk_v1_secret", RequestID: "private-secret", HTTPStatus: 502},
        {...row, State: "degraded", HTTPStatus: 200, ErrorCode: null, RequestedModel: "gpt-original"},
        ...["images.generations", "images.edits"].map(Endpoint => ({...row, Endpoint, Model: "gpt-image-2", State: "completed",
          HTTPStatus: 200, ErrorCode: null, original_cost_usd: "0.05", charged_usd: "0.05"})),
        {...row, State: "completed", HTTPStatus: 200, ErrorCode: null, Endpoint: "alpha.search", funding, original_cost_usd: "0.005", charged_usd: "0.010001"},
      ]});
    });
    await page.goto("http://127.0.0.1:8765/#usage");
    await page.evaluate((value) => {
      bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok");
      window.copied = [];
      copyText = async (value) => { window.copied.push(value); };
    }, initial);
    const csv = page.locator("#csv-link"), rows = page.locator("#usage-rows");
    const filter = page.locator("#usage-filter"), hints = page.locator("#usage-filter-status");
    const model = filter.locator("[name=model]"), apply = filter.locator("[type=submit]");
    const href = () => csv.getAttribute("href");
    const done = () => page.waitForFunction(() => !document.querySelector("#usage-filter button[type=submit]").disabled);
    assert.equal(await href(), null);
    failure = "offline";
    await page.click("#usage-details-toggle");
    await rows.getByText(/检查网络/).waitFor();
    assert.equal(await href(), null);
    failure = "";
    await apply.click(); await done();
    const original = lists.at(-1);
    assert.equal(await href(), "/admin/usage.csv" + original);
    assert.match(await filter.innerText(), /最多导出最近 500 条/);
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
        }
        assert.match(await costs.innerText(), /原价 US\$0\.005\s+实际扣费 US\$0\.010001/);
      }
      await page.screenshot({path: path.join(screenshots, "usage-details-" + width + ".png"), fullPage: true, animations: "disabled"});
    }
    const download = page.waitForEvent("download");
    await csv.click();
    assert.equal((await download).suggestedFilename(), "codex-gateway-usage.csv");
    assert.deepEqual(exports, [original]);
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
    assert.match(await href(), /user_id=other/);
    assert.match(await rows.textContent(), /private-alias/);
    assert.equal(await rows.locator('a[href="#billing"]').count(), 0);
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
    assert.doesNotMatch(await rows.textContent(), /private/);
    assert.equal(await page.locator("#usage-original-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-charged-usd").textContent(), "—");
    assert.equal(await page.locator("#usage-funding").textContent(), "");
    assert.ok(await page.locator("#usage-funding").isHidden());
    assert.deepEqual(errors, []);
    console.log("usage details browser checks passed");
  } finally {
    await browser.close();
  }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
