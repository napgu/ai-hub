"use strict";
const {keyChannels} = require("./dashboard-assets.cjs");
const assert = require("node:assert/strict");
const {webcrypto} = require("node:crypto");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const asset = (name) => readFileSync(path.join(__dirname, "../assets", name), "utf8");
const source = asset("app.js");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));
const params = {id: "thirdparty_writer", name: "新版", state: "client-state", code_challenge: "A".repeat(43),
  redirect_uri: "https://app.test/done?return=1"};
const info = {user_id: "member", id: params.id, name: params.name, official: false, key: null};
const key = {id: "old-key", name: "原名", created_at: "2026-01-01", expires_at: null, status: "active"};

class Element {
  constructor() {
    this.dataset = {};
    this.children = [];
    this.classList = {add: () => {this.hidden = true;}, remove: () => {this.hidden = false;}, toggle: (_, flag) => {this.hidden = flag;}};
  }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
  get textContent() { return this.text || this.children.map((child) => child.textContent).join(" "); }
  set textContent(value) { this.text = value; }
  setAttribute() {}
  addEventListener() {}
  querySelectorAll() { return []; }
  focus() {}
  reset() { this.wasReset = true; }
}

function setup(overrides = {}, query = params) {
  const nodes = new Map(), calls = [], storage = new Map(), navigation = [], secrets = [];
  const node = (id) => {if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id);};
  const context = vm.createContext({URL, URLSearchParams, crypto: webcrypto, TextEncoder,
    document: {getElementById: node, createElement: () => new Element(), querySelectorAll: () => []},
    location: {pathname: "/connect/authorize", search: "?" + new URLSearchParams(query), replace: (url) => navigation.push(url)},
    sessionStorage: {setItem: (k, v) => storage.set(k, v), getItem: (k) => storage.get(k), removeItem: (k) => storage.delete(k)},
    message: (host, text) => {host.message = text;}, reveal: (_, code) => secrets.push(code),
    request: async (url, options = {}) => {
      calls.push({url, method: options.method || "GET", body: options.body && JSON.parse(options.body)});
      if (url.startsWith("/api/connect/info?")) return {...info, ...overrides};
      if (url === "/admin/api-keys/channels") return keyChannels;
      if (url === "/admin/state") return {user: {id: "member", username: "alice"}, recent_verification_required: false};
      if (url === "/api/connect/confirm") return {code: "single-use"};
    }});
  const run = (script) => vm.runInContext(script, context);
  run(application);
  run("api = request; setBusy = () => {}; setLocalMessage = message; showSecret = reveal;");
  const submit = () => run('confirmConnect({preventDefault() {}, currentTarget: byId("connect-form")})');
  return {context, run, node, submit, calls, storage, navigation, secrets};
}

test("login returns to an explicit review, defaults to permanent and submits only once", async () => {
  const ui = setup();
  await ui.run("finishLogin()");
  assert.equal(ui.node("password-login-form").wasReset, true);
  assert.match(ui.node("connect-identity").textContent, /非官方应用/);
  assert.match(ui.node("connect-warning").textContent, /官方渠道/);
  assert.match(ui.node("connect-destination").textContent, /https:\/\/app.test$/);
  assert.equal(ui.node("connect-days").value, "0");
  assert.equal(ui.node("connect-days").disabled, false);
  assert.equal(ui.node("connect-usage").checked, true);
  assert.equal(ui.node("connect-usage-new").hidden, false);
  assert.equal(ui.calls.every((call) => call.method === "GET"), true);
  await Promise.all([ui.submit(), ui.submit()]);
  assert.equal(ui.calls.length, 4);
  assert.deepEqual(ui.calls.at(-1).body, {channel_id: "standard", allow_member_channel: true, allow_account_usage: true, user_id: info.user_id, id: params.id, name: params.name, expires_days: 0, reset_expiry: false, code_challenge: params.code_challenge});
  assert.deepEqual(ui.navigation, ["https://app.test/done?return=1#code=single-use&state=client-state"]);
});

test("a new app key can opt out before any credential is issued", async () => {
  const ui = setup();
  await ui.run("loadConnect()");
  ui.node("connect-usage").checked = false;
  await ui.submit();
  assert.equal(ui.calls.at(-1).body.allow_account_usage, false);
});

test("reusable Key keeps its expiry and shows both names and the official listing", async () => {
  const ui = setup({official: true, official_name: "官方名称", key: {...key, allow_account_usage: false}});
  await ui.run("loadConnect()");
  assert.match(ui.node("connect-identity").textContent, /官方名称/);
  assert.match(ui.node("connect-warning").textContent, /官方渠道/);
  assert.match(ui.node("connect-key").textContent, /原名.*永久有效/);
  assert.equal(ui.node("connect-days").disabled, true);
  assert.equal(ui.node("connect-usage-new").hidden, true);
  assert.match(ui.node("connect-usage-existing").textContent, /只能查询本 Key/);
  await ui.submit();
  assert.equal(ui.calls.at(-1).body.expected_key_id, key.id);
  assert.equal(ui.calls.at(-1).body.channel_id, undefined);
  assert.equal(ui.calls.at(-1).body.allow_member_channel, undefined);
  assert.equal(ui.calls.at(-1).body.allow_account_usage, undefined);
  assert.equal(ui.calls.at(-1).body.reset_expiry, false);
});

test("usage access changes only the selected key and requires a matching server acknowledgement", async () => {
  const ui = setup();
  ui.run(`state = {user: {id: "member"}, projects: [], recent_verification_required: false,
    api_keys: [{id: "app", name: "应用", app_id: "thirdparty_a", allow_account_usage: true},
               {id: "other", name: "另一把", allow_account_usage: true}]};
    renderAPIKeyMutation = notice = refreshAfterMutation = () => {};
    openDialog = id => {byId(id).open = true; byId(id).close = () => {byId(id).open = false;};};
    editKeyUsage(state.api_keys[0]);`);
  assert.equal(ui.node("key-usage-edit").checked, true);
  ui.node("key-usage-edit").checked = false;
  const save = () => ui.run('updateKeyUsage({currentTarget: byId("key-usage-form")})');
  ui.run('api = async () => ({allow_account_usage: true})');
  await assert.rejects(save(), /不一致/);
  assert.equal(ui.run("state.api_keys[0].allow_account_usage"), true);
  ui.run('api = async (uri, options) => {await request(uri, options); return JSON.parse(options.body);}');
  await save();
  assert.deepEqual(ui.calls, [{url: "/admin/api-keys/app/usage-access", method: "PUT", body: {allow_account_usage: false}}]);
  assert.equal(ui.run("state.api_keys[0].allow_account_usage"), false);
  assert.equal(ui.run("state.api_keys[1].allow_account_usage"), true);
  assert.equal(ui.node("key-usage-dialog").open, false);
});

test("a reusable key with a revoked channel needs re-selection before authorization", async () => {
  const ui = setup({key: {...key, channel_revoked: true}});
  await ui.run("loadConnect()");
  assert.match(ui.node("connect-summary").textContent, /重新选择渠道/);
  await ui.submit();
  assert.equal(ui.node("connect-confirm").disabled, true);
  assert.equal(ui.calls.length, 2);
});

test("expired Keys require an explicit reset, disabled Keys cannot be issued", async () => {
  for (const status of ["active", "disabled"]) {
    const ui = setup({key: {...key, status, expires_at: "2000-02-01"}});
    await ui.run("loadConnect()");
    await ui.submit();
    assert.equal(ui.node("connect-confirm").disabled, true);
    assert.equal(ui.calls.length, 2);
    ui.node("connect-reset").checked = true;
    ui.run("syncConnectExpiry()");
    ui.node("connect-days").value = "14";
    await ui.submit();
    if (status === "disabled") assert.equal(ui.calls.length, 2);
    else {
      assert.equal(ui.calls.at(-1).body.reset_expiry, true);
      assert.equal(ui.calls.at(-1).body.expires_days, 14);
    }
  }
});

test("manual flow never navigates, cancelling automatic flow never writes", async () => {
  const manual = setup({}, {id: params.id, name: params.name});
  await manual.run("loadConnect()");
  await manual.submit();
  assert.deepEqual(manual.secrets, ["single-use"]);
  assert.deepEqual(manual.navigation, []);
  const cancelled = setup({key});
  await cancelled.run("loadConnect()");
  cancelled.run("finishConnect()");
  await cancelled.submit();
  assert.deepEqual(cancelled.navigation, ["https://app.test/done?return=1#error=access_denied&state=client-state"]);
  assert.equal(cancelled.calls.length, 2);
});

test("unsafe callbacks, duplicate fields and changed accounts block review", async () => {
  for (const redirect_uri of ["javascript:alert(1)", "https://user@app.test", "https://app.test/#", "http://server.test", "data:text/plain,x"]) {
    const ui = setup({}, {...params, redirect_uri});
    await ui.run("loadConnect()");
    await ui.submit();
    assert.equal(ui.calls.length, 0);
  }
  const ui = setup({user_id: "other"});
  await ui.run("loadConnect()");
  assert.match(ui.node("connect-result").textContent, /登录账号/);
  assert.equal(ui.run("connectDraft"), null);
  ui.context.location.search += "&id=other";
  assert.throws(() => ui.run("connectParameters()"), /重复/);
  assert.throws(() => ui.run('connectCallback({redirect_uri:"https://app.test"})'), /校验参数/);
});

test("OIDC round trip stores only public fields and binds the review to the exact login", async () => {
  const ui = setup({}, {...params, code: "never-save", expires_days: 5, api_key: "never-save"});
  const callback = asset("oidc-callback.js");
  ui.run(callback.slice(callback.indexOf("async function takeConnectReturn"), callback.indexOf("function finishLogin")));
  for (const flow of ["wrong", "correct"]) {
    await ui.run('rememberConnectReturn("https://identity.test/?state=correct")');
    const saved = ui.storage.get("cg_connect_return");
    assert.doesNotMatch(saved, /never-save|correct/);
    assert.deepEqual(JSON.parse(saved).params, params);
    const target = await ui.run(`takeConnectReturn("${flow}")`);
    assert.equal(target, flow === "correct" ? "/connect/authorize?" + new URLSearchParams(JSON.parse(saved).params) : "");
    assert.equal(ui.storage.size, 0);
  }
});

test("the key list separates app grants and reuses the permanent deletion path", async () => {
  const ui = setup();
  ui.run(`state = {user: {id: "member"}, projects: [], recent_verification_required: false,
    api_keys: [{id: "app", name: "应用", app_id: "thirdparty_a", status: "active"}, {id: "manual", name: "普通", status: "active"}]};
    renderAPIKeyMutation = notice = refreshAfterMutation = () => {}; window = {confirm: () => true};`);
  for (const [filter, count] of [["all", 2], ["manual", 1], ["apps", 1]]) {
    ui.node("key-filter").value = filter;
    ui.run("renderAPIKeys()");
    assert.equal(ui.node("keys").children.length, count);
    if (filter === "manual") assert.doesNotMatch(ui.node("keys").textContent, /撤销授权/);
  }
  assert.match(ui.node("keys").textContent, /非官方应用.*thirdparty_a.*撤销授权/);
  await ui.run("deleteKey(state.api_keys[0])");
  assert.equal(ui.calls.at(-1).method, "DELETE");
  assert.equal(ui.calls.at(-1).url, "/admin/api-keys/app");
});
