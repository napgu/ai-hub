"use strict";

// Optional real-browser regression suite. All traffic is intercepted at the
// synthetic origin; no account, database, or upstream service is contacted.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const initialState = {user: {id: "owner", username: "owner", display_name: "团队管理员", role: "owner", status: "active"},
  recently_verified: true, login_methods: {password: true}, projects: [], api_keys: [], passkeys: []};
const cutoff = "2026-11-24T00:00:00Z";
const settings = {
  policies: ["runtime", "consumption", "summaries", "finance"].map((category, i) => ({
    category, retention_days: [30, 60, 180, 180][i], enabled: true,
  })),
  run_time: "04:00", next_run_at: "2026-12-24T20:00:00Z", revision: 1,
};
const storage = settings.policies.map(({category}, i) => ({
  category, row_count: [1064531, 234967, 18542, 5941][i], bytes: [2314457088, 645790720, 35790848, 8312832][i],
  oldest_at: ["2026-11-12", "2026-09-21", "2026-06-10", "2026-02-16"][i] + "T00:00:00Z",
}));
const report = {category: "runtime", retention_days: 30, cutoff, affected_users: 43,
  delete_counts: {usage_requests: 12408, quota_reservations: 12317, billing_reservations: 82, quota_counters: 140, concurrency_leases: 0},
  retained_counts: {usage_requests: 2, quota_reservations: 2, billing_reservations: 0, concurrency_leases: 2},
  retained_reasons: {unsettled_billing: 2, running_requests: 2}};
const prior = {id: "cleanup-test-0", category: "finance", automatic: true, retention_days: 180,
  status: "completed", cutoff: "2026-06-26T00:00:00Z", batch_count: 3, created_at: "2026-12-23T20:00:00Z", updated_at: "2026-12-23T20:00:55Z",
  report: {delete_counts: {marketplace_sales: 26}, retained_counts: {marketplace_sales: 1}, retained_reasons: {active_subscriptions: 1}}};
const candidates = [
  {id: "user-alpha", username: "alpha", display_name: "测试成员甲", status: "active", created_at: "2026-08-12T09:00:00Z"},
  {id: "user-beta", username: "beta", display_name: "测试成员乙", status: "disabled", created_at: "2026-08-13T09:00:00Z"},
];
const blockedUsers = [
  {id: "user-carol", username: "carol", display_name: "测试卖家丙", status: "disabled", created_at: "2026-08-14T09:00:00Z",
    reasons: ["providers", "egress_servers", "seller_plans", "marketplace_sales"]},
  {id: "user-carl", username: "carl", display_name: "测试成员丁", status: "active", created_at: "2026-08-15T09:00:00Z",
    reasons: ["balance", "ledger"]},
];
const accounts = [
  {id: "a1b2c3d4e5f60001", email_masked: "al***@example.test", status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available", can_manage: true, plan: "Plus", allocation_weight: 1},
  {id: "a1b2c3d4e5f60002", email_masked: "be***@example.test", status: "unavailable", cliproxy_status: "active", gateway_manual_status: "manual_disabled", gateway_quota_status: "available", can_manage: true, plan: "Pro", allocation_weight: 2},
  {id: "a1b2c3d4e5f60003", email_masked: "ga***@example.test", status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available", can_manage: true, plan: "Plus", allocation_weight: 1},
].map((account) => ({last_synced_at: "2026-12-24T09:00:00Z", request_count: 384, input_tokens: 78000, output_tokens: 24500,
  equivalent_cost_usd: "18.732", rolling_cost_usd: "2.43", rolling_cost_share: "0.25", target_share: "0.25", ...account}));

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    fs.mkdirSync(screenshots, {recursive: true});
    const context = await browser.newContext({viewport: {width: 1440, height: 1100}, deviceScaleFactor: 1, locale: "zh-CN"});
    const page = await context.newPage();
    const errors = [], previews = [], jobs = [], deletions = [], events = [], confirms = [];
    let users = [...candidates], latestJob = prior, failCreate = true, blockDeletion = false, jobReads = 0;
    let concurrencyReads = 0, failConcurrency = false;
    let estimates = 0;
    const policyWrites = [], controls = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("dialog", async (dialog) => { confirms.push(dialog.message()); await dialog.accept(); });
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (url.pathname === "/admin/egress-servers") return send({servers: [], version: 1, runtime: {ready: true, applied_version: 1}});
      if (url.pathname === "/manage") return send(dashboardAsset("index.html"), 200, "text/html");
      if (url.pathname === "/static/style.css") return send(dashboardAsset("style.css"), 200, "text/css");
      if (url.pathname === "/static/theme.js") return send(dashboardAsset("theme.js"), 200, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(dashboardAsset("favicon.svg"), 200, "image/svg+xml");
      if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/admin/billing/me") return send({user: initialState.user, cash_balance_usd: "0", subscriptions: {}});
      if (url.pathname === "/admin/usage") return send({summary: {requests: 0, tokens: 0, error_rate: 0}, requests: []});
      if (url.pathname === "/admin/usage/models") return send({models: [], total: {requests: 0, tokens: 0, charged_usd: "0"}});
      if (url.pathname === "/admin/information") {
        if (url.searchParams.get("history_only") === "true") return send({latest_job: latestJob, history: [latestJob, prior]});
        const estimate = url.searchParams.get("estimate") === "true";
        if (estimate) estimates++;
        return send({latest_job: latestJob, cleaned_before: null, settings, history: latestJob === prior ? [prior] : [latestJob, prior],
          storage: estimate ? storage.map((item, i) => ({...item, estimated_delete_count: [24947, 15002, 420, 163][i]})) : storage});
      }
      if (url.pathname === "/admin/information/settings") {
        assert.equal(request.method(), "PUT");
        const body = request.postDataJSON();
        assert.equal(body.revision, settings.revision);
        policyWrites.push(body);
        Object.assign(settings, body);
        settings.revision++;
        return send(settings);
      }
      if (url.pathname.endsWith("/cleanup-test-1/pause") || url.pathname.endsWith("/cleanup-test-1/resume")) {
        assert.deepEqual(request.postDataJSON(), {});
        controls.push(url.pathname.split("/").at(-1));
        latestJob.status = controls.at(-1) === "pause" ? "paused" : "running";
        return send(latestJob);
      }
      if (url.pathname === "/admin/information/preview") { previews.push(request.postDataJSON()); return send(report); }
      if (url.pathname === "/admin/information/jobs") {
        jobs.push(request.postDataJSON()); events.push("job");
        if (failCreate) return send({error: {message: "模拟网络结果未确认"}}, 503);
        latestJob = {id: "cleanup-test-1", category: "runtime", retention_days: 30, cutoff, status: "running", report, batch_count: 25,
          created_at: "2026-12-24T09:00:00Z", updated_at: "2026-12-24T09:00:00Z"};
        return send(latestJob);
      }
      if (url.pathname === "/admin/information/jobs/cleanup-test-1") {
        jobReads++;
        latestJob.status = "completed";
        latestJob.updated_at = "2026-12-24T09:01:00Z";
        return send(latestJob);
      }
      if (url.pathname === "/admin/information/deletable-users") {
        const query = url.searchParams.get("q");
        const blocked = query ? blockedUsers.filter((user) => `${user.username} ${user.display_name}`.includes(query)) : [];
        const disabledOnly = url.searchParams.get("disabled_only") === "true";
        return send({users: users.filter((user) => (!disabledOnly || user.status === "disabled") &&
          (!query || `${user.username} ${user.display_name}`.includes(query))), limit: 100, offset: 0, blocked});
      }
      if (url.pathname === "/admin/information/users/delete") {
        const body = request.postDataJSON(); deletions.push(body);
        if (blockDeletion) {
          users = [candidates[1]];
          return send({error: {code: "users_not_deletable", message: "用户状态已变化，整批取消"},
            blockers: [{user_id: candidates[0].id, reasons: ["nonzero_balance", "providers", "marketplace_sales"]}]}, 409);
        }
        users = users.filter((user) => !body.user_ids.includes(user.id));
        return send({deleted_count: body.user_ids.length, user_ids: body.user_ids});
      }
      if (url.pathname === "/auth/password/reauth") { events.push("verified"); return send({ok: true}); }
      if (url.pathname === "/admin/upstream-accounts") return send({accounts, all: true});
      if (url.pathname === "/admin/upstream-accounts/concurrency") {
        concurrencyReads++;
        if (failConcurrency) return send({error: {message: "旧兼容服务暂不支持"}}, 503);
        return send({sampled_at: new Date().toISOString(), accounts: [{id: accounts[0].id, active_requests: 3 + concurrencyReads}, {id: accounts[1].id, active_requests: 0}]});
      }
      throw new Error(`Unexpected mocked request: ${request.method()} ${url.pathname}`);
    });
    await serveDashboardArt(page);
    await page.goto("http://127.0.0.1:8765/manage#information");
    await page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, initialState);
    await page.waitForFunction(() => informationUsersReady);
    await page.waitForFunction(() => informationSettings);
    assert.equal(await page.locator("#information-user-rows tr").count(), 1);
    assert.equal(estimates, 0);
    assert.match(await page.locator("#information-next-run").textContent(), /04:00/);
    await page.locator("#information-estimate").click();
    await page.waitForFunction(() => document.getElementById("information-policies").textContent.includes("24,947"));
    assert.equal(estimates, 1);
    const days = page.locator('[name="finance_days"]');
    await days.fill("36501");
    await page.locator("#information-settings-save").click();
    assert.equal(policyWrites.length, 0);
    await days.fill("185");
    await page.locator("#information-refresh").click();
    await page.waitForFunction(() => byId("information-refresh").dataset.busy === "false");
    assert.equal(await days.inputValue(), "185");
    await page.locator("#information-settings-save").click();
    await page.waitForFunction(() => informationSettings.revision === 2);
    assert.equal(policyWrites[0].policies[3].retention_days, 185);
    await days.fill("180");
    await page.locator("#information-settings-save").click();
    await page.waitForFunction(() => informationSettings.revision === 3);
    await page.locator("#information-category").selectOption("finance");
    assert.equal(await page.locator('[name="retention_days"]').inputValue(), "180");
    await page.locator("#information-category").selectOption("runtime");
    assert.equal(await page.locator('[name="retention_days"]').inputValue(), "30");
    for (const invalid of ["0", "-1", "1.5", "1e2", "", "9007199254740993"]) {
      await page.locator('[name="retention_days"]').fill(invalid);
      await page.locator("#information-preview-button").click();
      await page.waitForFunction(() => byId("information-preview-form").dataset.busy === "false");
      assert.match(await page.locator("#information-preview-form .form-message").textContent(), /正整数/);
    }
    assert.equal(previews.length, 0);
    await page.locator('[name="retention_days"]').fill("30");
    await page.locator("#information-preview-button").click();
    await page.locator("#information-preview").waitFor({state: "visible"});
    assert.deepEqual(previews, [{category: "runtime", retention_days: 30}]);
    assert.match(await page.locator("#information-preview-cutoff").textContent(), /2026-11-24 00:00:00 UTC/);
    assert.match(await page.locator("#information-preview-report").textContent(), /资金预留尚未结算/);
    await page.evaluate(() => { state.recently_verified = false; });
    await page.locator("#information-create-job").click();
    await page.locator("#reauth-dialog").waitFor({state: "visible"});
    assert.equal(jobs.length, 0);
    await page.locator('#reauth-form input[name="password"]').fill("synthetic-test-password");
    await page.locator('#reauth-form button[type="submit"]').click();
    await page.waitForFunction(() => !informationOperation);
    assert.deepEqual(events.slice(0, 2), ["verified", "job"]);
    assert.match(confirms.at(-1), /2026-11-24 00:00:00 UTC/);
    failCreate = false;
    await page.locator("#information-create-job").click();
    await page.waitForFunction(() => informationJob?.status === "running");
    assert.equal(jobs[0].operation_id, jobs[1].operation_id, "ambiguous result retry must reuse the operation ID");
    assert.equal(jobs[1].cutoff, cutoff);
    assert.equal(await page.locator("#information-preview-button").isDisabled(), true);
    await page.locator("#information-job-action").click();
    await page.waitForFunction(() => informationJob.status === "paused");
    assert.equal(await page.locator("#information-job-action").textContent(), "恢复任务");
    await page.locator("#information-job-action").click();
    await page.waitForFunction(() => informationJob.status === "running");
    assert.deepEqual(controls, ["pause", "resume"]);
    // Execute the existing timer callback after its actual five-second interval.
    await page.waitForFunction(() => informationJob?.status === "completed", {timeout: 12000});
    assert.equal(jobReads, 1);
    assert.equal(await page.locator("#information-preview-button").isDisabled(), false);

    await page.locator("#information-include-active").check();
    await page.waitForFunction(() => informationUsersReady && informationUsers.length === 2);
    await page.locator("#information-select-all").check();
    assert.match(await page.locator("#information-selected-count").textContent(), /2 \/ 100/);
    blockDeletion = true;
    await page.locator("#information-delete-users").click();
    assert.equal(await page.locator("#information-confirm-delete").isDisabled(), true);
    assert.equal(await page.locator("#information-delete-list li").count(), 2);
    await page.screenshot({path: path.join(screenshots, "information-delete-review.png")});
    await page.locator("#information-confirm-active").check();
    await page.locator("#information-confirm-delete").click();
    await page.waitForFunction(() => informationUsersReady && informationUsers.length === 1);
    assert.equal(deletions[0].disabled_only, false);
    assert.deepEqual(deletions[0].user_ids, ["user-alpha", "user-beta"]);
    assert.match(await page.locator("#information-message").textContent(), /整批删除未完成.*余额不为零、仍有供应商账号、仍有商城成交记录/);
    await page.evaluate(() => { hide("notice"); window.scrollTo(0, 0); });
    await page.screenshot({path: path.join(screenshots, "information-deletion-blocked-desktop.png")});
    assert.equal(await page.locator("#information-delete-users").isDisabled(), true);
    blockDeletion = false;
    await page.locator("#information-select-all").check();
    await page.locator("#information-delete-users").click();
    await page.locator("#information-confirm-delete").click();
    await page.waitForFunction(() => informationUsersReady && informationUsers.length === 0);
    assert.equal(deletions[1].disabled_only, true);
    assert.match(await page.locator("#information-message").textContent(), /已永久删除 1 位用户/);
    users = [...candidates];
    await page.locator("#information-include-active").uncheck();
    await page.waitForFunction(() => informationUsersReady && informationUsers.length === 1);
    await page.locator("#information-preview-button").click();
    await page.locator("#information-preview").waitFor({state: "visible"});
    await page.evaluate(() => { hide("notice"); window.scrollTo(0, 0); });
    await page.locator("#information-estimate").click();
    await page.waitForFunction(() => document.getElementById("information-policies").textContent.includes("24,947"));
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.screenshot({path: path.join(screenshots, "information-desktop.png"), fullPage: true});
    await page.emulateMedia({colorScheme: "dark"});
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await page.screenshot({path: path.join(screenshots, "information-dark.png"), fullPage: true});
    for (const width of [320, 390, 640, 768, 900, 1100, 1180]) {
      await page.setViewportSize({width, height: 844});
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, "horizontal overflow at width " + width);
    }
    await page.emulateMedia({colorScheme: "light"});
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
    await page.setViewportSize({width: 390, height: 844});
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.screenshot({path: path.join(screenshots, "information-mobile.png"), fullPage: true});

    // A search explains the matching users the candidate list leaves out.
    await page.setViewportSize({width: 1440, height: 1100});
    await page.locator("#information-user-search").fill("car");
    await page.locator("#information-users-form button[type=submit]").click();
    await page.locator("#information-blocked").waitFor({state: "visible"});
    assert.match(await page.locator("#information-blocked-users").textContent(), /仍有出口服务器.*由 Owner 在“租户供应商”中删除/);
    assert.equal(await page.locator("#information-blocked-users > li").count(), 2);
    await page.locator("#information-blocked").scrollIntoViewIfNeeded();
    await page.locator(".information-users-panel").screenshot({path: path.join(screenshots, "information-blocked-users-desktop.png")});
    await page.setViewportSize({width: 390, height: 844});
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.locator(".information-users-panel").screenshot({path: path.join(screenshots, "information-blocked-users-mobile.png")});
    await page.locator("#information-user-search").fill("");
    await page.locator("#information-users-form button[type=submit]").click();
    await page.locator("#information-blocked").waitFor({state: "hidden"});

    if (process.env.INFORMATION_ONLY) {
      assert.deepEqual(errors, []);
      console.log(JSON.stringify({previews: previews.length, jobs: jobs.length, deletions: deletions.length, controls, estimates, errors}));
      return;
    }
    await page.setViewportSize({width: 1440, height: 1100});
    await page.evaluate(async () => { location.hash = "upstream-accounts"; await loadUpstreamAccounts(new URLSearchParams("all=true")); });
    await page.waitForFunction(() => upstreamConcurrencySnapshot !== null);
    const card = (id) => page.locator(`[data-account-id="${id}"]`);
    assert.deepEqual(await card(accounts[1].id).locator(".upstream-concurrency-count").allTextContents(), ["0", "0"]);
    assert.deepEqual(await card(accounts[2].id).locator(".upstream-concurrency-count").allTextContents(), ["暂不可用", "暂不可用"]);
    await card(accounts[0].id).locator(".upstream-account-details > summary").click();
    await card(accounts[0].id).locator(".upstream-allocation-input").fill("37");
    const sampled = concurrencyReads;
    await page.waitForFunction((previous) => Number(document.querySelector(".upstream-concurrency-count").textContent) > previous + 3, sampled, {timeout: 12000});
    assert.equal(await card(accounts[0].id).locator(".upstream-allocation-input").inputValue(), "37");
    failConcurrency = true;
    await page.waitForFunction(() => document.querySelector(".upstream-concurrency-count").textContent === "暂不可用", {timeout: 12000});
    failConcurrency = false;
    await page.evaluate(() => { stopUpstreamConcurrency(); startUpstreamConcurrency(); });
    await page.waitForFunction(() => upstreamConcurrencySnapshot !== null);
    await page.screenshot({path: path.join(screenshots, "upstream-concurrency-desktop.png"), fullPage: true});
    await page.setViewportSize({width: 390, height: 844});
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.screenshot({path: path.join(screenshots, "upstream-concurrency-mobile.png"), fullPage: true});
    await page.evaluate(() => { location.hash = "usage"; });
    await page.waitForFunction(() => !upstreamConcurrencyPolling);
    const callsAfterLeave = concurrencyReads;
    await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 5100)));
    assert.equal(concurrencyReads, callsAfterLeave);

    await page.evaluate(() => renderPersonalUsage({summary: {p95_ttft_ms: null, p95_duration_ms: null}, requests: [
      {State: "failed", Model: "test-model", upstream_account_id: "a1b2c3d4e5f60001", upstream_masked_email: "al***@example.test"},
      {State: "completed", Model: "test-model", upstream_account_id: null, upstream_masked_email: null},
    ]}));
    const usageColumns = () => page.locator("#usage-rows tr").first().locator("td[data-column]").evaluateAll((cells) => cells.map((cell) => cell.dataset.column));
    assert.deepEqual(await usageColumns(), ["time", "model", "tokens", "cost", "performance", "upstream", "status"]);
    assert.match(await page.locator("#usage-rows").textContent(), /al\*\*\*@example.test.*a1b2c3d4e5f60001.*未归因/);
    assert.equal(await page.locator("#metric-ttft").textContent(), "—");
    await page.evaluate((value) => {
      renderState({...value, user: {...value.user, role: "member"}});
      renderPersonalUsage({summary: {}, requests: [{State: "completed", upstream_account_id: "private-account", upstream_masked_email: "private-email"}]});
      location.hash = "information";
    }, initialState);
    await page.waitForFunction(() => location.pathname === "/manage" && !location.hash);
    assert.equal(await page.locator('nav a[href="#information"]').isVisible(), false);
    assert.deepEqual(await usageColumns(), ["time", "model", "tokens", "cost", "performance", "status"]);
    assert.doesNotMatch(await page.locator("#usage-rows").textContent(), /private-account|private-email/);
    assert.deepEqual(errors, []);
    console.log(JSON.stringify({browser: await browser.version(), previews: previews.length, jobs: jobs.length, deletions: deletions.length, concurrencyReads, errors}));
  } finally { await browser.close(); }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
