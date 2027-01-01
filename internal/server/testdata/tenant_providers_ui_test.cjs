"use strict";

const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

class Element {
  constructor(tag = "div") {
    this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.className = "";
    this.value = ""; this.disabled = false; this.listeners = {}; this.text = ""; this.title = ""; this.href = "";
    this.classList = {
      contains: (name) => this.className.split(/\s+/).includes(name),
      add: (name) => this.classList.toggle(name, true), remove: (name) => this.classList.toggle(name, false),
      toggle: (name, active) => { const set = new Set(this.className.split(/\s+/).filter(Boolean)); if (active) set.add(name); else set.delete(name); this.className = [...set].join(" "); },
    };
  }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(""); }
  set textContent(value) { this.text = value; this.children = []; }
  append(...children) { children.filter(Boolean).forEach((child) => { if (typeof child === "string") { const text = new Element("#text"); text.text = child; child = text; } child.parent = this; this.children.push(child); }); }
  replaceChildren(...children) { this.text = ""; this.children = []; this.append(...children); }
  setAttribute(key, value) { this.attributes[key] = value; }
  getAttribute(key) { return this.attributes[key]; }
  addEventListener(name, listener) { this.listeners[name] = listener; }
  matches(selector) { return selector.startsWith(".") ? this.classList.contains(selector.slice(1)) : this.tagName === selector; }
  querySelectorAll(selector) { return this.children.flatMap((child) => [...(child.matches(selector) ? [child] : []), ...child.querySelectorAll(selector)]); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  closest() { return null; }
  reset() {}
}

function dashboard(role = "member", marketplace = {enabled: true, max_accounts_per_user: 2, max_egress_servers_per_user: 1}) {
  const nodes = new Map(), root = new Element();
  const node = (id) => { if (!nodes.has(id)) { const value = new Element(); nodes.set(id, value); root.append(value); } return nodes.get(id); };
  const opened = [];
  const context = vm.createContext({
    document: {getElementById: node, createElement: (tag) => new Element(tag), querySelectorAll: (selector) => root.querySelectorAll(selector)},
    location: {pathname: "/manage", hash: "#providers"}, URLSearchParams, URL, TextEncoder, DOMException, AbortController,
    window: {setTimeout: () => 0, clearTimeout: () => {}, open: (...args) => opened.push(args)},
  });
  const source = readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
  vm.runInContext(source.slice(0, source.lastIndexOf("\nstart().catch")), context);
  const run = (code) => vm.runInContext(code, context);
  context.initialState = {user: {id: role === "owner" ? "owner-id" : "member-id", role}, recently_verified: true, marketplace};
  run("state = initialState; notice = () => {};");
  const calls = [];
  const responses = [];
  context.respond = async (requestPath, options = {}) => {
    calls.push({path: requestPath, method: options.method || "GET", body: options.body ? JSON.parse(options.body) : null});
    const next = responses.shift();
    if (!next) throw new Error(`unexpected ${requestPath}`);
    if (next instanceof Error) throw next;
    return typeof next === "function" ? next(requestPath, options) : next;
  };
  run("api = respond;");
  const form = (id, values) => {
    const host = node(id);
    host.elements = Object.fromEntries(Object.entries(values).map(([key, value]) => [key, {value}]));
    return host;
  };
  return {run, node, calls, responses, opened, form, context};
}

const listing = {
  max_accounts_per_user: 2, max_egress_servers_per_user: 1, member_suppliers: false, account_count: 1, providers: ["codex", "anthropic"],
  accounts: [{id: "a000000000000001", provider: "codex", credential_kind: "oauth", alias: "主力", email_masked: "a***@example.com", plan: "plus",
    status: "available", cliproxy_status: "active", gateway_manual_status: "enabled", gateway_quota_status: "available", admin_suspended: false,
    can_manage: true, concurrent_limit: 2, allocation_weight: 1, egress_server_id: "", request_count: 3, equivalent_cost_usd: "0.12"}],
};

test("members reach their providers and egress nodes only while the marketplace is enabled", () => {
  const member = dashboard();
  assert.equal(member.run('sectionAllowed("providers")'), true);
  assert.equal(member.run('sectionAllowed("egress-servers")'), true);
  assert.equal(member.run('sectionAllowed("tenant-providers")'), false);
  assert.equal(member.run('sectionAllowed("upstream-accounts")'), false);
  assert.equal(member.run("egressBase()"), "/admin/me/egress-servers");
  const closed = dashboard("member", {enabled: false});
  assert.equal(closed.run('sectionAllowed("providers")'), false);
  assert.equal(closed.run('sectionAllowed("egress-servers")'), false);
  assert.equal(closed.run("egressAllowed()"), false);
  const owner = dashboard("owner");
  assert.equal(owner.run('sectionAllowed("providers")'), false);
  assert.equal(owner.run('sectionAllowed("tenant-providers")'), true);
  assert.equal(owner.run('sectionAllowed("egress-servers")'), true);
  assert.equal(owner.run("egressBase()"), "/admin/egress-servers");
});

test("a member's egress page lists their own nodes", async () => {
  const ui = dashboard();
  ui.run("renderEgressServers = () => {}; syncUpstreamAccountControls = () => {};");
  ui.responses.push({servers: [{id: "n1", name: "home"}], version: 1, runtime: {}});
  await ui.run("loadEgressServers()");
  assert.equal(ui.calls[0].path, "/admin/me/egress-servers");
  assert.equal(ui.run("egressServers[0].id"), "n1");
});

test("the provider list shows the member's accounts, limits and suppliers switch", async () => {
  const ui = dashboard();
  ui.responses.push(listing);
  await ui.run("loadMyProviders()");
  assert.equal(ui.calls[0].path, "/admin/me/providers");
  assert.match(ui.node("providers-summary").textContent, /已添加 1 \/ 2 个账号/);
  const cards = ui.node("providers-list").querySelectorAll(".provider-card");
  assert.equal(cards.length, 1);
  assert.match(cards[0].textContent, /主力/);
  assert.equal(ui.node("provider-add-provider").children.map((option) => option.attributes.value).join(","), "codex,anthropic");
  assert.equal(ui.node("provider-supplier-open").classList.contains("hidden"), true);
  assert.equal(ui.node("provider-supplier-hint").classList.contains("hidden"), true);
  ui.responses.push({...listing, member_suppliers: true});
  await ui.run("loadMyProviders()");
  assert.equal(ui.node("provider-supplier-hint").classList.contains("hidden"), false);
  // Reauthorization is possible at the limit. The server checks new seats on registration.
  ui.responses.push({...listing, account_count: 2});
  await ui.run("loadMyProviders()");
  assert.equal(ui.node("provider-oauth-start").disabled, false);
  assert.equal(ui.node("provider-import-open").disabled, false);
  assert.equal(ui.node("provider-supplier-open").disabled, true);
});

const deletedSupplier = {...listing.accounts[0], id: "a000000000000002", credential_kind: "supplier", deleted_at: "2026-10-10T09:18:00Z",
  owner_username: "alice", owner_display_name: "Alice", request_count: 38, equivalent_cost_usd: "12.45"};

test("member history shows retained usage without changing account limits or exposing controls", async () => {
  const ui = dashboard();
  const response = {...listing, accounts: [...listing.accounts, deletedSupplier]};
  ui.responses.push(response, {...response, all: true}, new Error("读取失败"), listing);
  await ui.run("loadMyProviders()");
  const filter = ui.node("providers-include-deleted");
  const list = ui.node("providers-list");
  assert.equal(list.children.length, 1);
  ui.run('bindAccountHistoryFilter("providers-include-deleted", loadMyProviders, providersIdentityCurrent)');
  filter.checked = true;
  await filter.listeners.change();
  assert.equal(ui.calls[1].path, "/admin/me/providers?include_deleted=true&all=true");
  assert.match(ui.node("providers-summary").textContent, /已添加 1 \/ 2 个账号/);
  assert.equal(list.children.length, 2);
  const removed = list.querySelector(".deleted-account");
  assert.match(removed.textContent, /已删除.*API Key 供应商.*a000000000000002.*全部历史.*38 次请求.*12\.45/);
  assert.equal(removed.querySelectorAll("button").length, 0);
  assert.equal(removed.querySelectorAll("form").length, 0);
  assert.equal(ui.run('liveCredentialAccounts("member").length'), 1);
  filter.checked = false;
  await filter.listeners.change();
  assert.ok(filter.checked && !filter.disabled, "a failed reload keeps the last successful filter");
  filter.checked = false;
  await filter.listeners.change();
  assert.equal(ui.calls[3].path, "/admin/me/providers");
  assert.equal(list.children.length, 1);
  assert.match(list.textContent, /本月请求/);
});

test("deleted accounts show only the surviving ledger or seller totals, including zero", () => {
  const ui = dashboard();
  const usage = (fields) => {
    ui.context.historyAccount = {...deletedSupplier, ...fields};
    return ui.run('deletedAccountCard(historyAccount, "全部历史", true)').querySelector(".deleted-account-usage").textContent;
  };
  assert.equal(usage({billing_only_tokens: 12345}), "全部历史 · 38 次计费请求 · 总 Token 12,345 · 原价 US$12.45");
  assert.equal(usage({billing_only_tokens: 0, seller_charged_usd: null}), "全部历史 · 38 次计费请求 · 总 Token 0 · 原价 US$12.45");
  assert.equal(usage({billing_only_tokens: null, seller_charged_usd: "3.50"}), "全部历史 · 卖家汇总扣费 US$3.50");
  assert.equal(usage({seller_charged_usd: 0}), "全部历史 · 卖家汇总扣费 US$0.00");
  assert.equal(usage({billing_only_tokens: 1, seller_charged_usd: "3.50"}), "全部历史 · 38 次计费请求 · 总 Token 1 · 原价 US$12.45 · 卖家汇总扣费 US$3.50");
  assert.match(usage({billing_only_tokens: null, seller_charged_usd: null}), /38 次请求.*错误.*输入 Token.*输出 Token/);
});

test("owner can inspect historical tenant usage without suspending or transferring the deleted supplier", async () => {
  const ui = dashboard("owner");
  const filter = ui.node("tenant-providers-include-deleted");
  filter.checked = true;
  ui.responses.push({accounts: [deletedSupplier], egress_servers: []});
  await ui.run("loadTenantProviders()");
  assert.equal(ui.calls[0].path, "/admin/tenant-providers?include_deleted=true");
  const row = ui.node("tenant-providers-body").querySelector(".deleted-account");
  assert.match(row.textContent, /Alice.*已删除.*全部历史.*38 次请求.*12\.45/);
  assert.equal(row.querySelectorAll("button").length, 0);
  ui.run("resetTenantProviders()");
  assert.equal(filter.checked, false);
});

test("provider account limit defaults distinguish OAuth accounts from API key suppliers", () => {
  const ui = dashboard();
  const oauth = ui.run(`providerAccountCard({...${JSON.stringify(listing.accounts[0])}, concurrent_limit: undefined})`);
  const supplier = ui.run(`providerAccountCard({...${JSON.stringify(listing.accounts[0])}, credential_kind: "supplier", concurrent_limit: undefined})`);
  assert.equal(oauth.querySelectorAll("input").find((input) => input.attributes.name === "concurrent_limit").value, "3");
  assert.equal(supplier.querySelectorAll("input").find((input) => input.attributes.name === "concurrent_limit").value, "10000");
});

test("a member refreshes a supplier model catalog and sees the updated list", async () => {
  const ui = dashboard();
  ui.run('notice = (message) => { lastNotice = message; };');
  const supplier = {...listing, accounts: [{...listing.accounts[0], credential_kind: "supplier", supplier_models: ["gpt-old"]}]};
  ui.responses.push(supplier);
  await ui.run("loadMyProviders()");
  const card = ui.node("providers-list").querySelector(".provider-card");
  const refresh = card.querySelectorAll("button").find((button) => button.textContent === "获取可用模型");
  assert.ok(refresh);
  ui.responses.push({status: "ok", models: ["gpt-new"]}, supplier);
  await refresh.listeners.click();
  assert.deepEqual(ui.calls.slice(-2), [
    {path: "/admin/me/providers/codex/suppliers/a000000000000001/models/refresh", method: "POST", body: {}},
    {path: "/admin/me/providers", method: "GET", body: null},
  ]);
  assert.equal(ui.run("lastNotice"), "可用模型已更新。");
});

test("a failed member supplier refresh reports the error and keeps the saved catalog", async () => {
  const ui = dashboard();
  ui.run('notice = (message) => { lastNotice = message; };');
  const supplier = {...listing, accounts: [{...listing.accounts[0], credential_kind: "supplier", supplier_models: ["gpt-old"]}]};
  ui.responses.push(supplier);
  await ui.run("loadMyProviders()");
  const card = ui.node("providers-list").querySelector(".provider-card");
  const refresh = card.querySelectorAll("button").find((button) => button.textContent === "获取可用模型");
  ui.responses.push(new Error("供应商模型列表暂不可用"));
  await refresh.listeners.click();
  assert.equal(ui.run("lastNotice"), "供应商模型列表暂不可用");
  assert.deepEqual(ui.calls.slice(-1), [
    {path: "/admin/me/providers/codex/suppliers/a000000000000001/models/refresh", method: "POST", body: {}},
  ]);
  assert.match(card.textContent, /gpt-old/);
});

test("a suspended account cannot be re-enabled by its member", async () => {
  const ui = dashboard();
  ui.responses.push({...listing, accounts: [{...listing.accounts[0], admin_suspended: true, gateway_manual_status: "manual_disabled"}]});
  await ui.run("loadMyProviders()");
  const card = ui.node("providers-list").querySelector(".provider-card");
  assert.match(card.textContent, /管理员已停用/);
  const toggle = card.querySelectorAll("button").find((button) => button.textContent === "启用");
  assert.equal(toggle.disabled, true);
});

test("logins start with the chosen egress, poll, and explain a refusal", async () => {
  const ui = dashboard();
  ui.form("provider-add-form", {provider: "codex", egress_server_id: "node-1"});
  ui.responses.push({id: "flow", url: "https://auth.openai.com/oauth/authorize?state=s", expires_in: 300});
  await ui.run("startProviderOAuth()");
  assert.deepEqual(ui.calls[0], {path: "/admin/me/providers/codex/oauth", method: "POST", body: {egress_server_id: "node-1"}});
  assert.equal(ui.node("provider-oauth-link").href, "https://auth.openai.com/oauth/authorize?state=s");
  assert.equal(ui.opened.length, 1);
  ui.responses.push({status: "wait"});
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.equal(ui.calls[1].path, "/admin/me/providers/oauth/flow/status");
  ui.responses.push({status: "error", error: "account_owned_elsewhere"});
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.match(ui.node("provider-oauth-status").textContent, /已归平台或其他用户所有/);
  // A foreign authorization host is never opened.
  ui.responses.push({id: "flow2", url: "https://auth.openai.com.attacker.example/?state=s", expires_in: 300});
  await assert.rejects(ui.run("startProviderOAuth()"), /授权地址无效/);
});

for (const [present, message] of [[true, "该账号已存在，已重新授权。"], [false, "账号已添加。"]]) test(`a completed login reports ${message}`, async () => {
  const ui = dashboard();
  ui.form("provider-add-form", {provider: "anthropic", egress_server_id: ""});
  ui.responses.push({id: "flow", url: "https://claude.ai/oauth/authorize?state=s", expires_in: 300});
  await ui.run("startProviderOAuth()");
  assert.deepEqual(ui.calls[0].body, {});
  ui.run("notice = (text) => { globalThis.lastNotice = text; };");
  ui.responses.push({status: "ok", account_id: "a000000000000001", already_present: present}, listing);
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.equal(ui.calls.at(-1).path, "/admin/me/providers");
  assert.equal(ui.run("providerOAuth"), null);
  assert.equal(ui.run("lastNotice"), message);
});

test("callback addresses must be the local redirect with one code and state", () => {
  const ui = dashboard();
  assert.equal(ui.run('JSON.stringify(providerCallbackFields("http://localhost:1455/auth/callback?code=c&state=s"))'), '{"code":"c","state":"s"}');
  for (const bad of ["https://localhost/cb?code=c&state=s", "http://evil.example/cb?code=c&state=s", "http://localhost/cb?code=c",
    "http://localhost/cb?code=c&state=s&error=denied", "http://localhost/cb?code=c&code=d&state=s", "not a url"]) {
    assert.throws(() => ui.run(`providerCallbackFields(${JSON.stringify(bad)})`), /本地回调地址|授权码/, bad);
  }
});

test("imports send only the tokens", () => {
  const ui = dashboard();
  const codex = ui.run(`JSON.stringify(providerImportFields('{"refresh_token":" rt ","email":"x@example.com","proxy_url":"http://evil"}', "codex"))`);
  assert.equal(codex, '{"refresh_token":"rt"}');
  const nested = ui.run(`JSON.stringify(providerImportFields('{"tokens":{"refresh_token":"rt","id_token":"id"}}', "codex"))`);
  assert.equal(nested, '{"refresh_token":"rt","id_token":"id"}');
  const claude = ui.run(`JSON.stringify(providerImportFields('{"claudeAiOauth":{"refreshToken":"r","accessToken":"a","subscriptionType":"max"}}', "anthropic"))`);
  assert.equal(claude, '{"refresh_token":"r","access_token":"a"}');
  assert.throws(() => ui.run(`providerImportFields('{"access_token":"a"}', "codex")`), /refresh_token/);
  assert.throws(() => ui.run(`providerImportFields('[1]', "codex")`), /JSON 对象/);
});

test("the Owner suspends and transfers tenant accounts", async () => {
  const ui = dashboard("owner");
  ui.responses.push({accounts: [{id: "a000000000000001", provider: "codex", owner_user_id: "alice-id", owner_username: "alice", owner_display_name: "Alice",
    alias: "", display_name: "", email_masked: "a***@example.com", status: "available", admin_suspended: false, egress_server_name: ""}],
  egress_servers: [{id: "n1", name: "home", server: "8.8.8.8", port: 8388, protocol: "ss", owner_username: "alice", bound_accounts: 1}]});
  await ui.run("loadTenantProviders()");
  assert.equal(ui.calls[0].path, "/admin/tenant-providers");
  assert.equal(ui.node("tenant-providers-body").children.length, 1);
  assert.match(ui.node("tenant-egress-body").textContent, /8\.8\.8\.8:8388/);
  ui.responses.push({}, {accounts: [], egress_servers: []});
  await ui.run('setTenantProviderSuspension(tenantProviders.accounts[0], true)');
  assert.deepEqual(ui.calls[1], {path: "/admin/tenant-providers/a000000000000001/suspension", method: "PUT", body: {suspended: true}});
  // Transfer to the platform.
  ui.run('ownerTransferTarget = {provider: "anthropic", id: "b000000000000002", owner: "alice-id", label: "x"};');
  const form = ui.form("owner-transfer-form", {target: "platform"});
  ui.node("owner-transfer-dialog").close = () => {};
  ui.context.event = {currentTarget: form};
  ui.responses.push({egress_reset: true});
  await ui.run("submitOwnerTransfer(event)");
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/anthropic-accounts/b000000000000002/owner", method: "PUT", body: {owner_user_id: null, expected_owner_user_id: "alice-id"}});
  // A member target needs a chosen member.
  ui.run('ownerTransferTarget = {provider: "codex", id: "c000000000000003", owner: "", label: "x"}; ownerTransferUserSearch = {selectedID: () => ""};');
  form.elements.target.value = "member";
  await assert.rejects(ui.run("submitOwnerTransfer(event)"), /请选择新主人/);
  ui.run('ownerTransferUserSearch = {selectedID: () => "bob-id"};');
  ui.responses.push({egress_reset: false});
  await ui.run("submitOwnerTransfer(event)");
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/upstream-accounts/c000000000000003/owner", method: "PUT", body: {owner_user_id: "bob-id", expected_owner_user_id: null}});
});

test("the Owner deletes a disabled member's egress node after confirming", async () => {
  const ui = dashboard("owner");
  const node = {id: "n2", name: "office", server: "8.8.4.4", port: 8388, protocol: "ss", owner_username: "carol", owner_status: "disabled", bound_accounts: 0};
  ui.responses.push({accounts: [], egress_servers: [node]});
  await ui.run("loadTenantProviders()");
  const body = ui.node("tenant-egress-body");
  assert.match(body.textContent, /成员已停用/);
  const remove = body.querySelectorAll("button").find((button) => button.dataset.tenantEgressDelete === "n2");
  // The first click only asks for confirmation.
  remove.listeners.click();
  assert.equal(remove.textContent, "确认删除");
  assert.equal(ui.calls.length, 1);
  ui.responses.push({deleted: true}, {accounts: [], egress_servers: []});
  await ui.run("deleteTenantEgressServer(tenantProviders.egress_servers[0])");
  assert.deepEqual(ui.calls[1], {path: "/admin/tenant-providers/egress-servers/n2", method: "DELETE", body: {}});
  assert.equal(ui.calls[2].path, "/admin/tenant-providers");
  assert.match(ui.node("tenant-providers-message").textContent, /已删除 carol 的出口服务器“office”/);
  assert.match(ui.node("tenant-egress-body").textContent, /成员还没有添加出口服务器/);
});

test("the Owner logs in through the CPA routes, keeping or choosing an egress", async () => {
  const ui = dashboard("owner");
  ui.run("loadUpstreamAccounts = async () => { globalThis.reloaded = (globalThis.reloaded || 0) + 1; }; upstreamAccountQueryFromForm = () => ({});");
  ui.run('upstreamAccountProvider = "codex";');
  for (const [choice, body] of [["__preserve__", {}], ["", {egress_server_id: ""}], ["node-1", {egress_server_id: "node-1"}]]) {
    ui.form("upstream-add-form", {egress_server_id: choice});
    ui.responses.push({id: "flow", url: "https://auth.openai.com/oauth/authorize?state=s", expires_in: 300});
    await ui.run('startProviderOAuth("owner")');
    assert.deepEqual(ui.calls.at(-1), {path: "/admin/cpa/api/codex/oauth", method: "POST", body});
  }
  assert.equal(ui.node("upstream-oauth-link").href, "https://auth.openai.com/oauth/authorize?state=s");
  assert.equal(ui.run("providerOAuth.scope"), "owner");
  ui.responses.push({status: "wait"});
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.equal(ui.calls.at(-1).path, "/admin/cpa/api/oauth/flow/status");
  ui.responses.push({status: "ok", account_id: "a000000000000001"});
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.equal(ui.run("providerOAuth"), null);
  assert.equal(ui.run("reloaded"), 1);
  // A login started for one provider is not finished after switching to another.
  ui.responses.push({id: "flow2", url: "https://claude.ai/oauth/authorize?state=s", expires_in: 300});
  ui.run('upstreamAccountProvider = "anthropic";');
  await ui.run('startProviderOAuth("owner")');
  const calls = ui.calls.length;
  ui.run('upstreamAccountProvider = "codex";');
  await ui.run("pollProviderOAuth(providerOAuth)");
  assert.equal(ui.calls.length, calls);
});

test("only the Owner imports Antigravity credentials", async () => {
  const member = dashboard();
  member.run("openDialog = () => {};");
  member.form("provider-add-form", {provider: "antigravity", egress_server_id: ""});
  assert.throws(() => member.run('openProviderImport("member")'), /只能授权登录/);
  const ui = dashboard("owner");
  ui.run('openDialog = () => {}; upstreamAccountProvider = "antigravity"; loadUpstreamAccounts = async () => {}; upstreamAccountQueryFromForm = () => ({});');
  ui.form("upstream-add-form", {egress_server_id: "__preserve__"});
  ui.run('openProviderImport("owner")');
  const form = ui.node("provider-import-form");
  assert.equal(form.dataset.scope, "owner");
  assert.equal(ui.node("provider-import-title").textContent, "导入 Antigravity 凭据");
  form.elements = {credentials: {value: '{"refresh_token":"rt","email":"x@example.com"}'}, file: {value: "", files: []}};
  ui.node("provider-import-dialog").close = () => {};
  ui.context.event = {currentTarget: form};
  ui.responses.push({status: "ok", account_id: "a000000000000001"});
  await ui.run("submitProviderImport(event)");
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/cpa/api/antigravity/credentials", method: "POST", body: {refresh_token: "rt"}});
});

test("the Owner replaces a supplier's key without resending its address or egress", async () => {
  const ui = dashboard("owner");
  ui.run('upstreamAccountProvider = "codex"; loadUpstreamAccounts = async () => {}; upstreamAccountQueryFromForm = () => ({}); openDialog = () => {};');
  ui.form("upstream-add-form", {egress_server_id: "node-1"});
  const form = ui.form("provider-supplier-form", {api_key: "", url: ""});
  ui.run('openProviderSupplier("owner", {provider: "codex", id: "f000000000000001", label: "备用"})');
  assert.equal(form.dataset.accountId, "f000000000000001");
  assert.equal(form.elements.url.disabled, true);
  assert.equal(ui.node("provider-supplier-url").classList.contains("hidden"), true);
  form.elements.api_key.value = "sk-new";
  ui.node("provider-supplier-dialog").close = () => {};
  ui.context.event = {currentTarget: form};
  ui.responses.push({status: "ok", account_id: "f000000000000001"});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/cpa/api/codex/suppliers/f000000000000001", method: "PUT", body: {api_key: "sk-new"}});
  // Adding one sends the address and the chosen egress.
  ui.run('openProviderSupplier("owner")');
  form.elements.api_key.value = "sk-add";
  form.elements.url.value = " https://api.example.test/v1 ";
  ui.responses.push({status: "ok", account_id: "f000000000000002"});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/cpa/api/codex/suppliers", method: "POST",
    body: {api_key: "sk-add", url: "https://api.example.test/v1", egress_server_id: "node-1"}});
});

const featureCatalog = [
  {id: "responses", label: "Responses 对话", group: "接口"},
  {id: "stream", label: "流式响应", group: "输出"},
  {id: "responses_compact", label: "Responses 上下文压缩", group: "接口"},
  {id: "alpha_search", label: "独立联网搜索", group: "接口"},
  {id: "video_read", label: "视频读取", group: "工具", declared: true},
  {id: "input_audio", label: "音频输入", group: "输入"},
];

function supplierRulesUI(role) {
  const ui = dashboard(role);
  const dialog = ui.node("supplier-rule-dialog");
  dialog.showModal = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; };
  ui.run('upstreamAccountProvider = "codex"; loadUpstreamAccounts = async () => {}; upstreamAccountQueryFromForm = () => ({}); loadMyProviders = async () => {}; bindSupplierRules();');
  const button = (name) => ui.node("supplier-rule-" + name).listeners.click();
  return {...ui, button, dialog};
}

const geminiModel = "gemini-4-neon-xhigh";
const geminiAlias = "gemini-4-neon";
const geminiCatalog = {
  catalog: [{id: "stream", label: "流式响应", group: "输出"}, {id: "function", label: "函数调用", group: "工具", declared: true}],
  models: [geminiModel, "gemini-4-carbon", "gemini-4-carbon-high"], gemini_aliases: {[geminiModel]: [geminiAlias]},
};

function changeControl(control, value) {
  if (typeof value === "boolean") control.checked = value;
  else control.value = value;
  control.listeners.change({target: control});
}

for (const role of ["member", "owner"]) for (const oauth of [false, true]) test(role + " edits and simulates Gemini formats for " + (oauth ? "OAuth" : "API Key"), async () => {
  const ui = supplierRulesUI(role);
  ui.run('upstreamAccountProvider = "antigravity"');
  const id = listing.accounts[0].id;
  const node = (key) => ui.node("supplier-rule-" + key);
  const source = {id: "b000000000000002", rule: {gemini_formats: ["responses"], exclude: ["stream"]}};
  const prefix = (role === "member" ? "/admin/me/providers" : "/admin/cpa/api") + "/antigravity/" + (oauth ? "oauth-accounts" : "suppliers");
  ui.responses.push({...geminiCatalog, suppliers: [{id, revision: 2, rule: {}}, source]});
  await ui.run(`openSupplierRules("${role}", "antigravity", "${id}", {oauth: ${oauth}})`);
  assert.equal(node("native").checked, true);
  assert.equal(node("responses").checked, oauth);
  assert.equal(node("gemini").classList.contains("hidden"), false);
  node("source").value = source.id;
  ui.button("invert");
  assert.equal(node("native").checked, true);
  assert.equal(node("responses").checked, oauth, "inversion keeps the target's formats");
  assert.match(node("summary").textContent, /仅接受 1 项/);
  ui.button("clone");
  assert.equal(node("native").checked, false);
  assert.equal(node("responses").checked, true);
  assert.match(node("summary").textContent, /OpenAI 兼容格式.*排除 1 项/);
  changeControl(node("responses"), false);
  await ui.button("apply");
  assert.equal(ui.calls.length, 1, "an empty format selection cannot be saved");
  ui.button("reset");
  assert.equal(node("responses").checked, oauth);
  changeControl(node("responses"), true);
  changeControl(node("native"), false);
  ui.button("preview");
  assert.equal(node("format").value, "responses");
  node("model").value = geminiModel;
  ui.run('setSupplierRuleFeature(supplierRuleView, "features", "stream", true); setSupplierRuleFeature(supplierRuleView, "declared", "function", true)');
  for (const format of ["responses", "native"]) {
    changeControl(node("format"), format);
    ui.responses.push({results: []});
    await ui.button("apply");
    const preview = ui.calls.at(-1);
    assert.equal(preview.path, prefix + "/simulate");
    assert.equal(preview.body.gemini_format, format);
    assert.deepEqual(preview.body.rule.gemini_formats, ["responses"]);
    assert.deepEqual(preview.body.features, ["stream"]);
    assert.deepEqual(preview.body.declared, ["function"]);
  }
  ui.button("preview");
  ui.responses.push({status: "ok", account_id: id, revision: 3});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1), {path: prefix + "/" + id + "/rule", method: "PUT", body: {
    revision: 2, rule: {only: [], exclude: [], match: "declared", policy: "mixed", gemini_formats: ["responses"]},
  }});
  assert.deepEqual(source.rule.gemini_formats, ["responses"]);
});

for (const role of ["member", "owner"]) test(role + " edits upstream Gemini names per format and submits the canonical union", async () => {
  const ui = supplierRulesUI(role);
  const id = listing.accounts[0].id;
  const dialog = ui.node("supplier-models-dialog");
  dialog.id = "supplier-models-dialog";
  dialog.showModal = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; };
  ui.run('upstreamAccountProvider = "antigravity"');
  ui.responses.push({...geminiCatalog, suppliers: [{id, revision: 6, models: [geminiModel],
    rule: {gemini_formats: ["native", "responses"]}, gemini_models: {native: {[geminiModel]: geminiAlias}}}]});
  await ui.run(`openSupplierModels("${role}", {id: "${id}", provider: "antigravity", can_manage: true})`);
  const selects = ui.node("supplier-models-list").querySelectorAll("select");
  const choice = (id, format) => selects.find((item) => item.attributes["aria-label"].startsWith(id + " · " + format));
  const native = choice(geminiModel, "Gemini");
  assert.equal(native.value, geminiAlias);
  assert.equal(choice(geminiModel, "OpenAI").value, "");
  assert.deepEqual(choice("gemini-4-carbon-high", "Gemini").children.map((item) => item.attributes.value), ["", "gemini-4-carbon-high"]);
  changeControl(native, "");
  assert.equal(ui.node("supplier-models-save").disabled, true);
  changeControl(native, geminiModel);
  changeControl(choice(geminiModel, "OpenAI"), geminiAlias);
  changeControl(choice("gemini-4-carbon", "OpenAI"), "gemini-4-carbon");
  assert.equal(ui.node("supplier-models-save").disabled, false);
  ui.responses.push({status: "ok", account_id: id, revision: 7});
  await ui.run("saveSupplierModels()");
  const prefix = role === "member" ? "/admin/me/providers" : "/admin/cpa/api";
  assert.deepEqual(ui.calls.at(-1), {path: prefix + "/antigravity/suppliers/" + id + "/models", method: "PUT", body: {
    revision: 6, models: ["gemini-4-carbon", geminiModel],
    gemini_models: {native: {[geminiModel]: geminiModel}, responses: {[geminiModel]: geminiAlias, "gemini-4-carbon": "gemini-4-carbon"}},
  }});
});

test("creating a Gemini supplier keeps partial discovery and recomputes manual choices on format changes", async () => {
  const ui = supplierRulesUI("member");
  ui.form("provider-add-form", {provider: "antigravity", egress_server_id: ""});
  const form = ui.form("provider-supplier-form", {url: "https://api.example.test/v1", api_key: "fake"});
  ui.context.event = {currentTarget: form};
  const dialog = ui.node("provider-supplier-dialog");
  dialog.showModal = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; };
  ui.run('openProviderSupplier("member")');
  assert.match(ui.node("provider-supplier-rule-summary").textContent, /Gemini 原生/);
  ui.responses.push({...geminiCatalog, suppliers: []});
  await ui.run('openSupplierRules("member", "antigravity")');
  changeControl(ui.node("supplier-rule-responses"), true);
  await ui.button("apply");
  ui.responses.push({...geminiCatalog, status: "models_required", gemini_formats: ["native", "responses"],
    gemini_models: {native: {[geminiModel]: geminiModel}}});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1).body.rule.gemini_formats, ["native", "responses"]);
  const list = ui.node("provider-supplier-model-list");
  assert.deepEqual(JSON.parse(JSON.stringify(list.modelPicker.mappings())), {native: {[geminiModel]: geminiModel}});
  changeControl(list.querySelectorAll("select").find((entry) => entry.attributes["aria-label"].startsWith(geminiModel + " · OpenAI")), geminiAlias);
  ui.responses.push({...geminiCatalog, suppliers: []});
  await ui.run('openSupplierRules("member", "antigravity")');
  changeControl(ui.node("supplier-rule-native"), false);
  await ui.button("apply");
  ui.responses.push({status: "ok"});
  await ui.run("submitProviderSupplier(event)");
  const {models, gemini_models, rule} = ui.calls.at(-1).body;
  assert.deepEqual(models, [geminiModel]);
  assert.deepEqual(gemini_models, {responses: {[geminiModel]: geminiAlias}});
  assert.deepEqual(rule.gemini_formats, ["responses"]);
});

test("rotating a Gemini key honors the server's enabled format without resending the rule", async () => {
  const ui = supplierRulesUI("owner");
  const id = listing.accounts[0].id;
  const form = ui.form("provider-supplier-form", {url: "", api_key: "fake"});
  ui.context.event = {currentTarget: form};
  ui.node("provider-supplier-dialog").close = () => {};
  ui.run(`upstreamAccountProvider = "antigravity"; openDialog = () => {}; openProviderSupplier("owner", {id: "${id}", provider: "antigravity"})`);
  ui.responses.push({...geminiCatalog, status: "models_required", gemini_formats: ["responses"]});
  await ui.run("submitProviderSupplier(event)");
  const choices = ui.node("provider-supplier-model-list").querySelectorAll("select");
  assert.ok(choices.every((item) => item.attributes["aria-label"].includes("OpenAI")));
  changeControl(choices.find((item) => item.attributes["aria-label"].startsWith(geminiModel)), geminiAlias);
  ui.responses.push({status: "ok"});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1).body, {api_key: "fake", models: [geminiModel], gemini_models: {responses: {[geminiModel]: geminiAlias}}});
});

for (const role of ["member", "owner"]) test(role + " switches only an external Codex credential, independent of its routing rule", async () => {
  const ui = supplierRulesUI(role);
  const member = {...listing.accounts[0], credential_kind: "supplier", supplier_revision: 3, supplier_rule: {only: ["stream"]},
    responses_ws_available: true, responses_ws_enabled: false};
  const group = {...member, id: "c000000000000002", credential_kind: "combination", members: [member]};
  ui.context.group = group;
  ui.run("upstreamAccounts = [group]; myProviders = {member_suppliers: true, accounts: [group]}; syncUpstreamAccountControls = () => {};");
  const getControl = (extra = {}) => ui.run(`supplierWebSocketControl("${role}", {...group.members[0], ...${JSON.stringify(extra)}})`);
  for (const extra of [{responses_ws_available: false}, {credential_kind: "oauth"}, {supplier_revision: 0}, {credential_kind: "combination"}]) {
    assert.equal(getControl(extra), null);
  }
  assert.ok(getControl({can_manage: false}).querySelector("button").disabled);
  const button = ui.run(`combinationMembers("${role}", group)`).querySelector(".supplier-ws-switch");
  assert.equal(button.attributes["aria-checked"], "false");
  ui.responses.push({status: "ok", account_id: member.id, revision: 4, responses_ws_enabled: true});
  await button.listeners.click();
  const prefix = role === "owner" ? "/admin/cpa/api" : "/admin/me/providers";
  assert.deepEqual(ui.calls, [{path: `${prefix}/codex/suppliers/${member.id}/websocket`, method: "PUT", body: {revision: 3, enabled: true}}]);
  assert.deepEqual(member.supplier_rule, {only: ["stream"]});
  assert.equal(getControl({responses_ws_enabled: true}).querySelector("button").attributes["aria-checked"], "true");
  ui.run("identityGeneration++");
  await button.listeners.click();
  assert.equal(ui.calls.length, 1);
  ui.run('upstreamAccountProvider = "anthropic"');
  assert.equal(getControl({provider: "anthropic"}), null);
});

test("a supplier switch rejects mismatched confirmations without reporting success", async () => {
  const ui = supplierRulesUI("member");
  ui.context.supplier = {...listing.accounts[0], credential_kind: "supplier", supplier_revision: 4, responses_ws_available: true, responses_ws_enabled: true};
  ui.run("myProviders = {member_suppliers: true, accounts: [supplier]}; notice = (text) => { globalThis.lastNotice = text; }");
  const control = ui.run('supplierWebSocketControl("member", supplier)').querySelector("button");
  ui.responses.push({status: "ok", account_id: ui.context.supplier.id, revision: 5, responses_ws_enabled: true});
  await control.listeners.click();
  assert.deepEqual(ui.calls[0].body, {revision: 4, enabled: false});
  assert.match(ui.run("lastNotice"), /无法确认 WebSocket 设置/);
  assert.equal(control.attributes["aria-checked"], "true");
  ui.run("myProviders.member_suppliers = false");
  assert.equal(ui.run('supplierWebSocketControl("member", supplier)'), null);
});

test("WebSocket simulation forces streaming Responses without changing the feature rule or HTTP draft", async () => {
  const ui = supplierRulesUI("owner");
  const id = listing.accounts[0].id;
  ui.responses.push({catalog: featureCatalog, suppliers: [{id, revision: 7, rule: {}, models: ["gpt-test", "gpt-image-2"]}]});
  await ui.run(`openSupplierRules("owner", "codex", "${id}")`);
  ui.button("preview");
  const model = ui.node("supplier-rule-model");
  model.value = "gpt-test";
  ui.run('setSupplierRuleFeature(supplierRuleView, "features", "alpha_search", true); setSupplierRuleFeature(supplierRuleView, "declared", "video_read", true)');
  const ws = ui.node("supplier-rule-websocket");
  ws.listeners.change({target: {checked: true}});
  const checkbox = (id) => ui.run(`supplierRuleView.groups.flatMap(group => group.rows).find(row => row.id === "${id}").inputs.features`);
  for (const id of ["responses", "stream", "alpha_search", "responses_compact"]) {
    assert.equal(checkbox(id).disabled, true);
    assert.equal(checkbox(id).checked, id === "responses" || id === "stream");
  }
  ui.responses.push({results: [{id, reason: "未启用 WebSocket", eligible: false}]});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1).body, {id, model: "gpt-test", websocket: true, features: ["responses", "stream"], declared: ["video_read"],
    rule: {only: [], exclude: [], match: "declared", policy: "mixed"}});
  assert.match(ui.node("supplier-rule-results").textContent, /未启用 WebSocket/);
  ws.listeners.change({target: {checked: false}});
  assert.equal(checkbox("alpha_search").checked, true);
  assert.equal(checkbox("stream").checked, false);
  assert.equal(ui.node("supplier-rule-results").textContent, "");
  ws.listeners.change({target: {checked: true}});
  model.value = "gpt-image-2";
  model.listeners.change();
  assert.equal(ws.disabled, true);
  assert.equal(ws.checked, false);
  assert.equal(checkbox("responses_compact").disabled, false);
});

for (const role of ["member", "owner"]) test(role + " edits isolated rule drafts with revision, copy, inverse and preview", async () => {
  const ui = supplierRulesUI(role);
  const first = {id: "a000000000000001", revision: 2, rule: {exclude: ["alpha_search", "video_read"], match: "used"}};
  const second = {id: "b000000000000002", revision: 4, rule: {}, models: ["gpt-test"]};
  const prefix = (role === "member" ? "/admin/me/providers" : "/admin/cpa/api") + "/codex/suppliers";
  ui.responses.push({catalog: featureCatalog, suppliers: [first, second]});
  await ui.run(`openSupplierRules("${role}", "codex", "${second.id}")`);
  assert.equal(ui.calls.at(-1).path, prefix + "/rules");
  ui.node("supplier-rule-source").value = first.id;
  ui.button("clone");
  assert.equal(ui.node("supplier-rule-summary").textContent, "排除 2 项");
  ui.button("invert");
  assert.equal(ui.node("supplier-rule-summary").textContent, "仅接受 2 项");
  const policy = ui.node("supplier-rule-policy");
  assert.equal(policy.disabled, false);
  policy.listeners.change({target: {value: "strict"}});
  assert.match(ui.node("supplier-rule-summary").textContent, /严格分流/);
  ui.button("preview");
  ui.node("supplier-rule-model").value = "gpt-test";
  ui.run('setSupplierRuleFeature(supplierRuleView, "declared", "video_read", true)');
  ui.responses.push({results: [{id: second.id, reason: "命中规则", eligible: true}]});
  await ui.button("apply");
  const rule = {match: "used", policy: "strict", only: ["alpha_search", "video_read"], exclude: []};
  assert.deepEqual(ui.calls.at(-1), {path: prefix + "/simulate", method: "POST",
    body: {id: second.id, model: "gpt-test", rule, declared: ["video_read"], features: []}});
  assert.match(ui.node("supplier-rule-results").textContent, /命中规则/);
  ui.button("preview");
  ui.responses.push({status: "ok", account_id: second.id, revision: 5, rule});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1), {path: prefix + "/" + second.id + "/rule", method: "PUT", body: {revision: 4, rule}});
  assert.equal(ui.dialog.open, false);
  assert.deepEqual(first.rule, {exclude: ["alpha_search", "video_read"], match: "used"});
  assert.deepEqual(second.rule, {});
});

test("the new supplier carries its feature rule on creation, never on key replacement", async () => {
  const ui = supplierRulesUI("member");
  ui.form("provider-add-form", {provider: "codex", egress_server_id: ""});
  const form = ui.form("provider-supplier-form", {url: "https://api.example.com/v1", api_key: "fake"});
  ui.context.event = {currentTarget: form};
  const addDialog = ui.node("provider-supplier-dialog");
  addDialog.showModal = () => { addDialog.open = true; };
  addDialog.close = () => { addDialog.open = false; };
  ui.run('openProviderSupplier("member")');
  ui.responses.push({catalog: featureCatalog, suppliers: [{id: "a000000000000001", rule: {}, models: ["gpt-test"]}]});
  await ui.run('openSupplierRules("member", "codex")');
  ui.run('setSupplierRuleFeature(supplierRuleView, "only", "input_audio", true); setSupplierRuleFeature(supplierRuleView, "exclude", "input_audio", true)');
  ui.button("preview");
  ui.node("supplier-rule-model").value = "gpt-test";
  ui.run('setSupplierRuleFeature(supplierRuleView, "features", "responses", true); setSupplierRuleFeature(supplierRuleView, "features", "alpha_search", true)');
  ui.responses.push({results: [{id: "", reason: "符合规则，可参与常规调度", eligible: true}]});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1).body.features, ["alpha_search"]);
  ui.run('setSupplierRuleFeature(supplierRuleView, "features", "responses_compact", true)');
  ui.responses.push({results: [{id: "", reason: "符合规则，可参与常规调度", eligible: true}]});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1).body.features, ["responses_compact"]);
  assert.equal(ui.calls.at(-1).body.features.includes("responses"), false);
  assert.equal(ui.calls.at(-1).body.id, "");
  assert.match(ui.node("supplier-rule-results").textContent, /新供应商（模拟）/);
  ui.button("preview");
  await ui.button("apply");
  assert.equal(ui.node("provider-supplier-rule-summary").textContent, "排除 1 项");
  ui.responses.push({status: "ok"});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1).body.rule, {match: "declared", policy: "mixed", only: [], exclude: ["input_audio"]});
  ui.run('openProviderSupplier("member", {id: "a000000000000001", provider: "codex"})');
  ui.responses.push({status: "ok"});
  await ui.run("submitProviderSupplier(event)");
  assert.deepEqual(ui.calls.at(-1).body, {api_key: "fake"});
});

test("a late feature catalog cannot restore a previous identity's supplier data", async () => {
  const ui = supplierRulesUI("owner");
  ui.responses.push(() => {
    ui.run("identityGeneration++");
    return {catalog: featureCatalog, suppliers: [{id: "a000000000000001", rule: {only: ["function:secret"]}}]};
  });
  await ui.run('openSupplierRules("owner", "codex", "a000000000000001")');
  assert.equal(ui.node("supplier-rule-catalog").textContent, "");
  assert.equal(ui.node("supplier-rule-apply").classList.contains("hidden"), true);
});

for (const role of ["member", "owner"]) test(role + " can restrict OAuth models with API Key suppliers switched off", async () => {
  const ui = supplierRulesUI(role);
  const id = listing.accounts[0].id;
  const prefix = (role === "member" ? "/admin/me/providers" : "/admin/cpa/api") + "/codex/oauth-accounts";
  ui.responses.push({catalog: featureCatalog, models: ["gpt-current"], suppliers: [
    {id, revision: 2, rule: {only_models: ["gpt-legacy"]}},
  ]});
  await ui.run(`openSupplierRules("${role}", "codex", "${id}", {oauth: true})`);
  assert.equal(ui.calls[0].path, prefix + "/rules");
  const mode = ui.node("supplier-rule-model-mode");
  assert.equal(mode.value, "only_models");
  // A disappearing model may not silently turn a saved allow list into all models.
  assert.equal(ui.node("supplier-rule-model-list").modelPicker.values().join(), "gpt-legacy");
  mode.listeners.change({target: {value: "exclude_models"}});
  ui.responses.push({status: "ok", account_id: id, revision: 3});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1), {path: `${prefix}/${id}/rule`, method: "PUT", body: {revision: 2,
    rule: {only: [], exclude: [], match: "declared", policy: "mixed", exclude_models: ["gpt-legacy"]}}});
});

function combinationFixture(role, provider = "codex") {
  const ui = dashboard(role);
  const node = name => ui.node("combination-" + name);
  const dialog = node("dialog");
  dialog.showModal = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; };
  const base = {...listing.accounts[0], provider, credential_kind: "supplier", supplier_revision: 6, supplier_rule: {}, supplier_models: [provider === "antigravity" ? geminiModel : "gpt-test"]};
  const suppliers = [base, {...base, id: "b000000000000002", alias: "备用"}];
  const entries = [...suppliers, {...base, id: "c000000000000003", status: "unavailable"},
    {...base, id: "d000000000000004", credential_kind: "oauth"}];
  if (role === "member") entries.push({...base, id: "e000000000000005", provider: "anthropic"});
  ui.node("provider-add-provider").value = provider;
  ui.context.entries = entries;
  ui.run('upstreamAccountProvider = entries[0].provider; upstreamAccounts = entries; myProviders = {member_suppliers:true, accounts:entries}; bindCombinations();');
  ui.run(`openCombination("${role}")`);
  const options = node("candidates").children;
  assert.equal(options.length, 2);
  node("name").value = "分流组合";
  const choose = (index) => {
    const input = options[index].querySelector("input");
    input.checked = !input.checked;
    input.listeners.change();
  };
  return {...ui, node, choose, suppliers};
}

test("a Gemini combination labels each saved or drafted format and sends the draft to overlap checks", async () => {
  const ui = combinationFixture("owner", "antigravity");
  ui.choose(0);
  ui.choose(1);
  ui.run('combinationView.drafts.set(entries[1].id, {gemini_formats: ["responses"]}); renderCombinationSelection(combinationView)');
  const rows = ui.node("candidates").querySelectorAll(".combination-coverage");
  assert.equal(rows[0].textContent, "Gemini 原生");
  assert.match(rows[1].textContent, /草稿.*OpenAI 兼容格式/);
  ui.responses.push({valid: true});
  await ui.node("preview").listeners.click();
  assert.deepEqual(ui.calls.at(-1).body.members[1].rule, {gemini_formats: ["responses"]});
});

for (const role of ["owner", "member"]) test(role + " previews one revisioned combination and invalidates it after logout", async () => {
  const ui = combinationFixture(role);
  const preview = ui.node("preview").listeners.click;
  ui.choose(0);
  await preview();
  assert.equal(ui.calls.length, 0);
  ui.choose(1);
  ui.run('combinationView.drafts.set(entries[0].id, {exclude: ["input_audio"]}); combinationView.drafts.set(entries[1].id, {only: ["input_audio"]})');
  ui.responses.push({valid: true});
  await preview();
  const prefix = role === "owner" ? "/admin/cpa/api" : "/admin/me/providers";
  assert.deepEqual(ui.calls.at(-1), {path: prefix + "/codex/supplier-combinations/preview", method: "POST", body: {
    name: "分流组合", access_mode: role === "owner" ? "exclusive" : "shared",
    members: [{id: ui.suppliers[0].id, revision: 6, rule: {exclude: ["input_audio"]}}, {id: ui.suppliers[1].id, revision: 6, rule: {only: ["input_audio"]}}],
  }});
  assert.deepEqual(ui.suppliers[0].supplier_rule, {});
  ui.run("identityGeneration++");
  await ui.node("save").listeners.click();
  assert.equal(ui.calls.length, 1);
});

test("tenant combinations expose member usage but only one set of allocation controls", async () => {
  const ui = dashboard();
  const members = [20, 80].map((request_count, index) => ({...listing.accounts[0], credential_kind: "supplier",
    id: `b00000000000000${index}`, request_count, supplier_rule: {}, supplier_revision: 1}));
  const account = {...listing.accounts[0], credential_kind: "combination", alias: "分流组合", display_name: "分流组合", members};
  ui.responses.push({...listing, member_suppliers: true, account_count: 2, accounts: [account]});
  await ui.run("loadMyProviders()");
  const card = ui.node("providers-list").querySelector(".provider-card");
  assert.equal(card.querySelector("h3").textContent, "分流组合");
  assert.equal(card.querySelectorAll(".combination-member").length, 2);
  assert.match(card.textContent, /20 次请求/);
  assert.match(card.textContent, /80 次请求/);
  assert.doesNotMatch(card.textContent, /100 次请求/);
  assert.equal(card.querySelectorAll("input").filter(node => node.attributes.name === "concurrent_limit").length, 1);
  const weight = card.querySelectorAll("input").find(node => node.attributes.name === "allocation_weight");
  weight.value = "0";
  ui.responses.push({status: "ok"}, {...listing, accounts: [account]});
  await weight.parent.parent.listeners.submit({preventDefault() {}});
  assert.deepEqual(ui.calls[1], {path: `/admin/me/providers/codex/accounts/${account.id}/allocation-weight`, method: "PUT", body: {weight: 0}});
});

test("usage details show recorded feature identifiers and explain strict routing misses", () => {
  const ui = dashboard();
  assert.equal(ui.run("usageRouteDetails({})"), null);
  const details = ui.run('usageRouteDetails({route_features: ["input_audio"], route_reason: "strict"})');
  assert.match(details.textContent, /严格分流/);
  assert.match(details.textContent, /input_audio/);
  assert.match(ui.run('usageFailureAdvice("upstream_feature_unavailable", 503, "failed")[1]'), /功能路由/);
  assert.match(ui.run('usageFailureAdvice("upstream_resource_conflict", 409, "failed")[0]'), /无法复用/);
  assert.match(ui.run('usageFailureAdvice("invalid_feature_request", 400, "failed")[0]'), /功能参数无效/);
});

test("Images simulator selects one dedicated endpoint and clears incompatible tool declarations", () => {
  const ui = dashboard("owner");
  const select = (key, id) => ui.run(`setSupplierRuleFeature(view, "${key}", "${id}", true)`);
  ui.run('const view = {simulating:true,request:{features:["responses","input_image","stream"],declared:["image_generation"]}}');
  select("features", "images_edits");
  assert.equal(ui.run("view.request.features.join()"), "input_image,stream,images_edits");
  assert.equal(ui.run("view.request.declared.length"), 0);
  select("features", "images_generations");
  assert.equal(ui.run("view.request.features.join()"), "stream,images_generations");
  select("features", "responses");
  assert.equal(ui.run("view.request.features.join()"), "stream,responses");
});

for (const role of ["member", "owner"]) test(role + " creates, edits and simulates independent supplier routes", async () => {
  const ui = supplierRulesUI(role);
  const id = listing.accounts[0].id;
  const astra = "gpt-6.3-astra";
  const node = key => ui.node("supplier-rule-" + key);
  const original = {only: ["alpha_search"]};
  ui.responses.push({catalog: featureCatalog, models: [astra], suppliers: [{id, rule: original, revision: 3}]});
  await ui.run(`openSupplierRules("${role}", "codex", "${id}")`);
  ui.button("duplicate");
  assert.equal(node("route").children.length, 2);
  ui.button("remove");
  assert.equal(node("remove").disabled, true);
  ui.button("new");
  ui.run('setSupplierRuleFeature(supplierRuleView, "exclude", "alpha_search", true)');
  changeControl(node("model-mode"), "exclude_models");
  changeControl(node("route"), "0");
  await ui.button("apply");
  assert.equal(ui.calls.length, 1);
  assert.equal(node("route").value, "1", "locate invalid route before saving");
  ui.run('supplierRuleView.rule.exclude_models = ["gpt-6.3-astra"]');
  changeControl(node("route"), "0");
  ui.button("preview");
  node("model").value = astra;
  ui.responses.push({results: [{id, eligible: true, reason: "匹配", matched_rule: 1}]});
  await ui.button("apply");
  assert.match(node("results").textContent, /路由 1/);
  const simulated = ui.calls.at(-1).body.rule;
  assert.deepEqual(simulated.routes.map(r => [r.only, r.exclude, r.exclude_models]), [
    [["alpha_search"], [], undefined], [[], ["alpha_search"], [astra]],
  ]);
  ui.button("preview");
  ui.responses.push({status:"ok", account_id:id, revision:4});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1).body, {revision:3, rule:simulated});
  assert.deepEqual(original, {only: ["alpha_search"]});
  ui.responses.push({catalog: featureCatalog, models: [astra], suppliers: [{id, rule:simulated, revision:4}]});
  await ui.run(`openSupplierRules("${role}", "codex", "${id}")`);
  changeControl(node("route"), "1");
  assert.equal(node("model-mode").value, "exclude_models");
  ui.button("remove");
  ui.responses.push({status:"ok", account_id:id, revision:5});
  await ui.button("apply");
  assert.deepEqual(ui.calls.at(-1).body.rule, simulated.routes[0]);
});

test("returning from a coverage simulation edits the matched route", async () => {
  const ui = supplierRulesUI("owner");
  const id = listing.accounts[0].id;
  const rule = {routes:[{only:["alpha_search"]}, {only:["responses"]}]};
  ui.responses.push({catalog:featureCatalog, models:["gpt-test"], suppliers:[{id, rule, revision:3}]},
    {results:[{id, eligible:true, reason:"匹配", matched_rule:2}]});
  await ui.run(`openSupplierRules("owner", "codex", "${id}", {simulation:{model:"gpt-test", features:["responses"], matched_rule:2}})`);
  ui.button("preview");
  assert.equal(ui.node("supplier-rule-route").value, "1");
});

test("coverage selects from live Gemini models even if a saved mapping is no longer enabled", async () => {
  const ui = combinationFixture("owner", "antigravity");
  ui.choose(0);
  ui.choose(1);
  ui.node("coverage").open = true;
  ui.responses.push({model:"gemini-4-carbon", models:["gemini-4-carbon"], labels:{generate_content:"生成内容"},
    rows:[{endpoint:"generate_content", features:["generate_content"], eligible:false, reason:"未覆盖"}]});
  await ui.run("refreshCombinationCoverage(combinationView)");
  assert.equal(ui.calls.at(-1).body.model, "");
  assert.equal(ui.node("model").value, "gemini-4-carbon");
  assert.equal(ui.node("model").children.length, 1);
});

test("combination coverage follows the draft, filters gaps and clears stale results", async () => {
  const ui = combinationFixture("owner");
  const {node} = ui;
  ui.choose(0);
  ui.choose(1);
  node("coverage").open = true;
  const report = {model:"gpt-test", models:["gpt-test"], labels:{responses:"对话", input_audio:"音频输入", video_read:"视频读取"}, rows:[
    {endpoint:"responses", features:["responses"], eligible:true, matched_id:ui.suppliers[0].id, matched_rule:2},
    {endpoint:"responses", features:["responses","input_audio","video_read"], eligible:false, reason:"没有匹配"},
  ]};
  ui.responses.push(report);
  ui.run('combinationView.drafts.set(entries[0].id, {routes:[{only:["responses"]}, {only:["alpha_search"]}]})');
  await ui.run("refreshCombinationCoverage(combinationView)");
  assert.match(ui.calls.at(-1).path, /supplier-combinations\/coverage$/);
  assert.equal(ui.calls.at(-1).body.rules[0].rule.routes.length, 2);
  assert.match(node("results").textContent, /路由 2/);
  node("filters").children[2].listeners.click();
  assert.equal(node("results").children.length, 1);
  assert.match(node("results").textContent, /音频输入 ＋ 视频读取/);
  ui.responses.push(() => { ui.choose(1); return report; });
  await ui.run("refreshCombinationCoverage(combinationView)");
  assert.equal(node("results").textContent, "");
});

test("supplier creation retains a trimmed alias during manual model selection", async () => {
  const ui = supplierRulesUI("member");
  ui.form("provider-add-form", {provider:"codex", egress_server_id:""});
  const form = ui.form("provider-supplier-form", {url:"https://api.example.com/v1", api_key:"fake", alias:"  独立搜索  "});
  ui.context.event = {currentTarget:form};
  ui.run('openDialog = () => {}; openProviderSupplier("member")');
  ui.responses.push({status:"models_required", models:["gpt-test"]});
  await ui.run("submitProviderSupplier(event)");
  assert.equal(ui.calls.at(-1).body.alias, "独立搜索");
  assert.equal(form.elements.alias.value, "  独立搜索  ");
  form.elements.alias.value = "invalid@name";
  await assert.rejects(ui.run("submitProviderSupplier(event)"), /供应商名称/);
  assert.equal(ui.calls.length, 1);
});
