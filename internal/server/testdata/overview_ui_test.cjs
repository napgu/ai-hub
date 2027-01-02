"use strict";

const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const source = readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));

class Element {
  constructor(tag = "div") {
    this.tagName = tag;
    this.children = [];
    this.dataset = {};
    this.attributes = {};
    this.className = "";
    this.listeners = {};
    this.open = false;
    this.classList = {
      contains: (name) => this.className.split(/\s+/).includes(name),
      add: (name) => this.classList.toggle(name, true),
      remove: (name) => this.classList.toggle(name, false),
      toggle: (name, enabled) => {
        const names = new Set(this.className.split(/\s+/).filter(Boolean));
        if (enabled === undefined) enabled = !names.has(name);
        if (enabled) names.add(name); else names.delete(name);
        this.className = [...names].join(" ");
      },
    };
  }
  set textContent(value) { this.text = String(value); this.children = []; }
  get textContent() { return this.text || this.children.map((child) => typeof child === "string" ? child : child.textContent).join(" "); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.text = ""; this.children = children; }
  setAttribute(name, value) { this.attributes[name] = value; }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  showModal() { this.open = true; }
  close() { this.open = false; this.listeners.close?.(); }
  reset() {}
  closest() { return this; }
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return {promise, resolve, reject};
}

const billing = (id = "owner") => ({user: {id}, cash_balance_usd: "123.000000000123", subscriptions: [
  {id: "day", name: "日订阅",enabled: true, remaining_usd: "9.000000000001", expires_at: "2099-10-01T12:00:00Z"},
  {id: "week", name: "周订阅",enabled: false, remaining_usd: "87", expires_at: "2099-09-30T12:00:00Z"},
  {id: "month", name: "月订阅",enabled: true, remaining_usd: "201", expires_at: null, period_count: 0},
]});
const available = {status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available"};

function fixture(pathname) {
  const url = new URL(pathname, "http://dashboard.test");
  if (url.pathname === "/admin/billing/me") return billing();
  if (url.pathname === "/admin/usage") return {summary: {requests: 7, tokens: 1700, error_rate: 1 / 7, original_cost_usd: "4", charged_usd: "2.5"}, requests: Array.from({length: 7}, (_, index) => ({Model: `model-${index}`, State: "completed", HTTPStatus: 200, RequestedAt: "2099-09-29T12:00:00Z"}))};
  if (url.pathname === "/admin/usage/global") return {summary: {usage: {requests: 107, tokens: 17000, actual_cost_usd: "15", original_cost_usd: "10.123456789123", charged_usd: "12.75", unpriced_tokens: 0}, active_users: 2, total_users: 4, pricing_coverage: "1"}};
  if (url.pathname === "/admin/upstream-accounts") return {accounts: [available]};
  if (url.pathname === "/admin/antigravity-accounts") return {accounts: [{...available, status: "unavailable", gateway_manual_status: "manual_disabled"}]};
  if (url.pathname === "/admin/anthropic-accounts") return {accounts: [available]};
  if (url.pathname === "/admin/alerts") return {alerts: [{Severity: "critical"}]};
  throw new Error(`Unexpected API ${pathname}`);
}

function dashboard(role = "owner", handler = fixture) {
  const nodes = new Map();
  const node = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Element());
    return nodes.get(id);
  };
  const calls = [];
  const context = vm.createContext({URLSearchParams, role, location: {pathname: "/"}, document: {getElementById: node, createElement: (tag) => new Element(tag), querySelectorAll: () => []},
    request: async (pathname, options, current) => {
      calls.push({pathname, options, current});
      return handler(pathname, options, current);
    },
  });
  vm.runInContext(application, context, {filename: "assets/app.js"});
  const run = (code) => vm.runInContext(code, context);
  run(`state = {user: {id: "owner", role}, projects: [],
    api_keys: [{id: "key", status: "active", has_successful_request: true, last_used_at: "2099-01-01"}]}; api = request;`);
  return {run, node, calls, context};
}

// Each entry point has its own startup reads. Exercise both against the same
// synthetic identity and assert no management request occurs on the user page.
async function loadBoth(ui) {
  ui.context.location.pathname = "/";
  const start = ui.calls.length;
  await ui.run("loadOverview()");
  assert.equal(ui.calls.length - start, 2);
  assert.match(ui.calls.at(-1).pathname, /usage[?]scope=self/);
  assert.ok(ui.calls.slice(start).every(({current}) => current()));
  ui.context.location.pathname = "/manage";
  await ui.run("loadOverview()");
  assert.equal(ui.calls.length - start, 7);
  assert.ok(ui.calls.slice(start + 2).every(({current}) => current()));
}

test("overview uses independent self and monthly snapshots despite other-user filters and provider selection", async () => {
  const ui = dashboard();
  ui.run(`billingUserID = "another-user"; billingDetail = {user: {id: "another-user"}, cash_balance_usd: "999999"}; upstreamAccountProvider = "antigravity"; upstreamAccounts = [{id: "editing-account"}];`);
  await loadBoth(ui);
  assert.equal(ui.node("overview-cash").textContent, "≈Guga\u00a0123.00");
  assert.match(ui.node("overview-cash").children[0].attributes.title, /Guga\u00a0123\.000000000123/);
  assert.match(ui.node("overview-subscriptions").textContent, /≈US\$9\.00/);
  assert.match(ui.node("overview-subscriptions").children[0].children[1].children[0].attributes.title, /US\$9\.000000000001/);
  assert.doesNotMatch(ui.node("overview-subscriptions").textContent, /周订阅/);
  assert.match(ui.node("overview-next-expiry").textContent, /2099\/10\/01/);
  assert.equal(ui.node("metric-requests").textContent, "7");
  assert.equal(ui.node("metric-global-tokens").textContent, "17,000");
  assert.equal(ui.node("metric-original").textContent, "US$4.00");
  assert.equal(ui.node("metric-charged").textContent, "US$2.50");
  assert.equal(ui.node("metric-global-original").textContent, "≈US$10.12");
  assert.equal(ui.node("metric-global-charged").textContent, "US$12.75");
  assert.match(ui.node("metric-global-original").children[0].attributes.title, /US\$10\.123456789123/);
  assert.equal(ui.node("overview-recent-requests").children.length, 5);
  assert.match(ui.node("overview-codex-accounts").textContent, /1 可用 \/ 1 个账号/);
  assert.match(ui.node("overview-antigravity-accounts").textContent, /0 可用 \/ 1 个账号 · 1 不可用/);
  assert.equal(ui.run("billingUserID"), "another-user");
  assert.equal(ui.run("billingDetail.cash_balance_usd"), "999999");
  assert.equal(ui.run("upstreamAccounts[0].id"), "editing-account");
  assert.equal(ui.calls.length, 7);
  assert.match(ui.node("overview-anthropic-accounts").textContent, /1 可用 \/ 1 个账号/);
  for (const {pathname, current} of ui.calls) {
    assert.equal(typeof current, "function");
    const url = new URL(pathname, "http://dashboard.test");
    assert.equal(url.searchParams.has("user_id"), false);
    assert.equal(url.searchParams.has("model"), false);
    if (url.pathname === "/admin/usage") {
      const days = (new Date(url.searchParams.get("until")) - new Date(url.searchParams.get("from"))) / 86400000;
      assert.ok(days >= 6.95 && days <= 7.05);
    }
    if (url.pathname === "/admin/usage/global") assert.equal(new Date(url.searchParams.get("from")).getDate(), 1);
  }
  assert.equal(ui.node("onboarding-complete").classList.contains("hidden"), false);
  assert.equal(ui.node("onboarding").classList.contains("hidden"), true);
});

test("management overview distinguishes a null or empty alert list from unavailable data", async () => {
  let result = {alerts: null};
  const ui = dashboard("owner", (pathname) => {
    if (!pathname.startsWith("/admin/alerts")) return fixture(pathname);
    if (result instanceof Error) throw result;
    return result;
  });
  ui.context.location.pathname = "/manage";
  const panel = ui.node("alert-summary");
  for (const alerts of [null, []]) {
    result = {alerts};
    await ui.run("loadOverview()");
    assert.match(panel.textContent, /目前没有开放告警/);
  }
  for (const invalid of [{}, {alerts: false}, new Error("offline")]) {
    result = invalid;
    await ui.run("loadOverview()");
    assert.match(panel.textContent, /告警加载失败/);
    assert.doesNotMatch(panel.textContent, /目前没有开放告警/);
    const retry = panel.children[0].children.find((child) => child.tagName === "button");
    assert.match(retry.textContent, /重试/);
    const before = ui.calls.length;
    result = {alerts: Array.from({length: 200}, () => ({severity: "critical"}))};
    await retry.listeners.click({currentTarget: retry});
    assert.equal(ui.calls.length, before + 1);
    assert.match(panel.textContent, /至少 200/);
    assert.equal(panel.attributes["aria-busy"], "false");
  }
});

test("member overview requests only their billing and usage", async () => {
  const ui = dashboard("member");
  await ui.run("loadOverview()");
  assert.equal(ui.calls.length, 2);
  assert.deepEqual(ui.calls.map(({pathname}) => new URL(pathname, "http://dashboard.test").pathname).sort(), ["/admin/billing/me", "/admin/usage"]);
  assert.equal(ui.node("metric-global-tokens").textContent, "");
  assert.equal(ui.node("metric-global-original").textContent, "");
  assert.equal(ui.node("metric-global-charged").textContent, "");
  assert.equal(ui.node("metric-original").textContent, "US$4.00");
  assert.equal(ui.node("metric-charged").textContent, "US$2.50");
});

test("a failed provider and billing identity mismatch do not overwrite successful independent snapshots", async () => {
  const ui = dashboard("owner", (pathname) => {
    if (pathname.startsWith("/admin/billing/me")) return billing("someone-else");
    if (pathname === "/admin/antigravity-accounts") throw new Error("AGY unreachable");
    return fixture(pathname);
  });
  await loadBoth(ui);
  assert.equal(ui.node("overview-cash").textContent, "加载失败");
  assert.match(ui.node("overview-billing-updated").textContent, /身份/);
  assert.match(ui.node("overview-codex-accounts").textContent, /1 可用/);
  assert.match(ui.node("overview-antigravity-accounts").textContent, /加载失败/);
  assert.doesNotMatch(ui.node("overview-antigravity-accounts").textContent, /0 可用/);
  assert.equal(ui.node("metric-requests").textContent, "7");
});

test("a failed usage refresh clears both original prices and charges on the overview", async () => {
  let fail = false;
  const ui = dashboard("owner", (pathname) => {
    if (fail && pathname.startsWith("/admin/usage")) throw new Error("unavailable");
    return fixture(pathname);
  });
  await loadBoth(ui);
  fail = true;
  await loadBoth(ui);
  for (const id of ["metric-original", "metric-charged", "metric-global-original", "metric-global-charged"]) {
    assert.equal(ui.node(id).textContent, "—");
  }
});

test("sync failures expose unknown availability instead of claiming cached accounts available", async () => {
  const ui = dashboard("owner", (pathname) => pathname === "/admin/upstream-accounts" ? {sync_warning: "upstream_account_sync_unavailable", accounts: [available]} : fixture(pathname));
  await loadBoth(ui);
  assert.match(ui.node("overview-codex-accounts").textContent, /同步失败.*未知/);
  assert.doesNotMatch(ui.node("overview-codex-accounts").textContent, /1 可用/);
  assert.equal(ui.node("overview-codex-accounts").children.some((child) => child.tagName === "progress"), false);
  assert.match(ui.node("overview-antigravity-accounts").textContent, /1 不可用/);
  assert.ok(ui.node("overview-antigravity-accounts").children.some((child) => child.tagName === "progress"));
});

test("identity changes discard every late overview response and invalidate API guards", async () => {
  const pending = deferred();
  const ui = dashboard("owner", async (pathname) => { await pending.promise; return fixture(pathname); });
  const loading = ui.run("loadOverview()");
  ui.run(`identityGeneration++; state = {user: {id: "replacement", role: "member"}}; resetOverview();`);
  for (const call of ui.calls) assert.equal(call.current(), false);
  pending.resolve();
  await loading;
  assert.equal(ui.node("overview-cash").textContent, "—");
  assert.equal(ui.node("metric-requests").textContent, "—");
  for (const id of ["metric-original", "metric-charged", "metric-global-original", "metric-global-charged"]) {
    assert.equal(ui.node(id).textContent, "—");
  }
  assert.equal(ui.node("overview-recent-requests").children.length, 0);
  assert.equal(ui.run("Object.keys(overviewSnapshots).length"), 0);
});

test("a newer refresh wins and late failure cannot replace its successful result", async () => {
  const pending = deferred();
  let reads = 0;
  const ui = dashboard("member", async (pathname) => {
    if (++reads <= 2) return pending.promise;
    return fixture(pathname);
  });
  const old = ui.run("loadOverview()");
  await ui.run("loadOverview()");
  pending.reject(new Error("old request failure"));
  await old;
  assert.match(ui.node("overview-cash").children[0].attributes.title, /Guga\u00a0123\.000000000123/);
  assert.equal(ui.node("metric-requests").textContent, "7");
  assert.equal(ui.node("overview-recent-requests").attributes["aria-busy"], "false");
});

test("money summaries round decimal strings, distinguish tiny amounts and keep full detail available", () => {
  const ui = dashboard();
  for (const [raw, preview] of [
    ["0", "US$0.00"], ["0.100000000000", "US$0.10"], ["0.0001", "US$0.0001"],
    ["0.000000000001", "< US$0.0001"], ["-0.000000000001", "> -US$0.0001"],
    ["0.000199999999", "≈US$0.0002"], ["0.999990000000", "≈US$1.00"], ["10.005", "≈US$10.01"],
    ["-8.995", "≈-US$9.00"], ["999999999999999999.999999999999", "≈US$1,000,000,000,000,000,000.00"],
  ]) {
    const control = ui.run(`moneySummary("${raw}")`);
    assert.equal(control.textContent, preview, raw);
    assert.equal(control.attributes["aria-haspopup"], "dialog");
    assert.ok(control.attributes.title.startsWith(ui.run(`formatUSD("${raw}")`)));
  }
  assert.equal(ui.run('moneySummary("9.995", "CNY")').textContent, "≈¥10.00");
  assert.equal(ui.run("moneySummary(null)").textContent, "—");
  assert.equal(ui.run('moneySummary("invalid", "USD", "数据不可用")').textContent, "数据不可用");
  assert.equal(ui.run('formatUSD("123.456789123456")'), "US$123.456789123456");
});

test("unlimited subscriptions, missing remaining values and incomplete onboarding stay distinct", () => {
  const ui = dashboard("member");
  ui.context.detail = {subscriptions: [{id: "day", name: "日订阅", enabled: true, expires_at: null, period_count: 0}]};
  ui.run("renderOverviewBilling(detail)");
  assert.equal(ui.node("overview-cash").textContent, "—");
  assert.match(ui.node("overview-subscriptions").textContent, /日订阅 数据不可用/);
  assert.match(ui.node("overview-next-expiry").textContent, /无限期/);
  ui.run('renderOverviewBilling({subscriptions: [{id: "day", name: "日订阅", enabled: true, expires_at: null}]})');
  assert.match(ui.node("overview-next-expiry").textContent, /数据不可用/);
  ui.run("renderOverviewBilling({})");
  assert.doesNotMatch(ui.node("overview-subscriptions").textContent, /未启用/);
  ui.run(`state.api_keys = []; renderOnboarding();`);
  assert.equal(ui.node("onboarding-complete").classList.contains("hidden"), true);
  assert.equal(ui.node("onboarding").children.length, 2);
  assert.equal(ui.node("onboarding").classList.contains("hidden"), false);
});

test("onboarding requires a current usable key even with historical success", () => {
  const ui = dashboard();
  const step = (change) => ui.run(`${change}; renderOnboarding(); onboardingStatus().step`);
  assert.equal(step('state.api_keys[0].status = "disabled"'), 0);
  assert.equal(step('state.api_keys[0].status = "active"; state.api_keys[0].expires_at = "2000-01-01"'), 0);
  assert.equal(step('state.api_keys[0].expires_at = "invalid"'), 0);
  assert.equal(step('state.api_keys[0].expires_at = "2099-01-01"'), 2);
  assert.equal(ui.node("overview-onboarding").classList.contains("hidden"), true);
  assert.equal(step("state.api_keys[0].has_successful_request = false"), 1);
  assert.match(ui.node("overview-hint").textContent, /已尝试/);
});

test("counts, failed calls, catalog requests and calls with other keys do not complete setup", () => {
  const ui = dashboard();
  ui.run("state.api_keys[0].has_successful_request = false");
  const show = (rows) => ui.run(`renderOverviewUsage({summary:{requests:500},requests:${JSON.stringify(rows)}})`);
  const success = {APIKeyID: "key", State: "completed", HTTPStatus: 200, Endpoint: "responses"};
  for (const overrides of [{State: "cancelled"}, {State: "in_progress"}, {APIKeyID: "other"}, {UserID: "other"},
    {Endpoint: "models"}, {Endpoint: "messages.count_tokens"}, {Endpoint: "alpha.search"}, {HTTPStatus: 429}, {ErrorCode: "stream_error"}]) {
    show([{...success, ...overrides}]);
    assert.equal(ui.node("onboarding-progress").textContent, "1 / 2");
  }
  const failure = {api_key_id: "key", state: "failed", http_status: 200};
  show([failure]);
  assert.equal(ui.node("overview-start").textContent, "查看调用记录");
  show([failure, {...success, State: "degraded"}]);
  assert.equal(ui.node("onboarding-progress").textContent, "2 / 2");
});

test("Guga keeps signs before the prefix and full decimal precision in the accessible detail", () => {
  const ui = dashboard();
  for (const [raw, exact, preview] of [
    ["-0.000000000001", "-Guga\u00a00.000000000001", "> -Guga\u00a00.0001"],
    ["-8.995", "-Guga\u00a08.995", "≈-Guga\u00a09.00"],
    ["999999999999999999.999999999999", "Guga\u00a0999,999,999,999,999,999.999999999999", "≈Guga\u00a01,000,000,000,000,000,000.00"],
  ]) {
    assert.equal(ui.run(`formatGuga("${raw}")`), exact);
    const control = ui.run(`moneySummary("${raw}", "Guga")`);
    assert.equal(control.textContent, preview);
    assert.ok(control.attributes.title.startsWith(exact));
    assert.ok(control.attributes["aria-label"].startsWith(preview));
  }
  assert.equal(ui.run('formatGuga("invalid")'), "—");
  assert.equal(ui.run('formatGuga(null, "未加载")'), "未加载");
});

test("guide checks use the newest model call of this key, identity and guide visit", () => {
  const ui = dashboard("member");
  const since = Date.parse("2026-10-01T01:02:03.000Z");
  const called = {UserID: "owner", APIKeyID: "key", Endpoint: "responses", Model: "demo",
    State: "completed", HTTPStatus: 200, RequestedAt: "2026-10-01T01:02:04Z", RequestID: "a".repeat(32)};
  const latest = (...requests) => ui.run(`guideCallResult(${JSON.stringify(requests)}, "key", ${since})`);
  for (const invalid of [{UserID: "another"}, {UserID: null}, {APIKeyID: "other"}, {Endpoint: "models"},
    {Endpoint: "messages.count_tokens"}, {Endpoint: "alpha.search"}, {Endpoint: null}, {RequestedAt: "invalid"},
    {RequestedAt: "2026-10-01T01:02:02.999Z"}]) {
    assert.equal(latest({...called, ...invalid}), null);
  }
  assert.equal(latest(called).kind, "success");
  assert.equal(latest({...called, State: "degraded"}).kind, "success");
  const newer = {user_id: "owner", api_key_id: "key", endpoint: "messages", state: "failed", http_status: 429,
    model: "other-model", requested_at: "2026-10-01T01:02:05Z", request_id: "b".repeat(32)};
  assert.equal(latest(newer, called).kind, "failure");
  assert.equal(latest(newer, called).requestID, newer.request_id);
  for (const failed of [{State: "cancelled"}, {HTTPStatus: 503}, {ErrorCode: "stream_error"}]) {
    assert.equal(latest({...called, ...failed}).kind, "failure");
  }
  assert.equal(latest({...newer, state: "in_progress", http_status: null}, called).kind, "pending");
  assert.notEqual(latest({...called, HTTPStatus: null}).kind, "success");
});

test("guide visits discard late responses after leaving, changing identity or replacing a key", async () => {
  for (const change of ["endGuideVisit()", "identityGeneration++; resetOverview()", "state.api_keys = []; renderGuideKeys()"]) {
    const pending = deferred();
    const ui = dashboard("member", () => pending.promise);
    ui.run("beginGuideVisit(); renderGuideKeys()");
    const loading = ui.run("checkGuideCall()");
    assert.equal(ui.calls.length, 1);
    const request = ui.calls[0];
    assert.equal(request.current(), true);
    assert.deepEqual(Object.keys(request.options), []);
    const url = new URL(request.pathname, "https://dashboard.test");
    assert.equal(url.pathname, "/admin/usage");
    assert.equal(url.searchParams.get("scope"), "self");
    assert.equal(url.searchParams.get("api_key_id"), "key");
    assert.equal(Date.parse(url.searchParams.get("from")), ui.run("guideVisit.since"));
    ui.run(change);
    assert.equal(request.current(), false);
    pending.resolve({requests: [{UserID: "owner", APIKeyID: "key", State: "completed", Endpoint: "responses",
      HTTPStatus: 200, RequestedAt: new Date().toISOString()}]});
    await loading;
    assert.equal(ui.node("guide-check-result").textContent, "");
  }
});

test("guide selects a newly copied key but never assumes which of several existing keys is used", async () => {
  const ui = dashboard("member", () => { throw new Error("old response body"); });
  ui.run('state.api_keys.push({id: "second", status: "active"}); beginGuideVisit(); renderGuideKeys()');
  assert.equal(ui.node("guide-check-key").value, "");
  assert.equal(ui.node("guide-check").disabled, true);
  await ui.run("checkGuideCall()");
  assert.equal(ui.calls.length, 0);
  ui.run('preferredGuideKey = "second"; beginGuideVisit(); renderGuideKeys()');
  assert.equal(ui.node("guide-check-key").value, "second");
  await ui.run("checkGuideCall()");
  assert.equal(ui.calls.length, 1);
  assert.equal(ui.node("guide-check").disabled, false);
  assert.match(ui.node("guide-check-result").textContent, /查询失败/);
  assert.doesNotMatch(ui.node("guide-check-result").textContent, /old response body/);
});

test("the compact overview links directly to the most recent personal failure", () => {
  const ui = dashboard("member");
  ui.run(`overviewSnapshots.usage = {requests: [
      {UserID: "other", State: "failed", HTTPStatus: 409},
      {UserID: "owner", State: "completed", HTTPStatus: 200},
      {UserID: "owner", State: "failed", HTTPStatus: 429, APIKeyID: "key", Model: "model", RequestID: "f".repeat(32)},
    ]};
    let target;
    runButton = (_, handler) => handler();
    openOverviewUsage = (...args) => {target = args;};
    renderOnboarding();
    bindOverview();`);
  const shortcut = ui.node("overview-failure");
  assert.equal(shortcut.classList.contains("hidden"), false);
  assert.match(shortcut.textContent, /429/);
  shortcut.listeners.click({currentTarget: shortcut});
  assert.deepEqual(Array.from(ui.run("target")), ["model", "key", "f".repeat(32)]);
  ui.run("renderOnboarding([])");
  assert.equal(shortcut.classList.contains("hidden"), true);
});
