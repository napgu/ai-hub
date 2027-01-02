"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const callback = fs.readFileSync(path.join(__dirname, "../assets/oidc-callback.js"), "utf8");
const callbackHTML = fs.readFileSync(path.join(__dirname, "../assets/oidc-callback.html"), "utf8");
const source = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));
const deferred = () => {let resolve; const promise = new Promise((value) => {resolve = value;}); return {promise, resolve};};
const settle = () => new Promise((resolve) => setImmediate(resolve));
const registrationNotice = {version: "1.1", documents: ["terms", "privacy", "providers", "billing"],
  region_confirmed: true, terms_accepted: true, privacy_acknowledged: true};
class Element {
  constructor() {
    this.listeners = {}; this.hidden = true; this.disabled = false; this.value = ""; this.elements = {}; this.open = false;
    this.classList = {add: () => {this.hidden = true;}, remove: () => {this.hidden = false;}, toggle: (_, value) => {this.hidden = value;}};
  }
  addEventListener(name, handler) {this.listeners[name] = handler;}
  removeAttribute(name) {delete this[name];}
  reset() {}
  showModal() {this.open = true;}
  close() {this.open = false;}
  closest() {return null;}
  querySelector() {return new Element();}
  querySelectorAll() {return this.options || [];}
  focus() {}
  reportValidity() {return Boolean(this.elements.display_name?.value);}
}
function setup(script, handler, query = "?state=original-state&code=secret-code") {
  const nodes = new Map(), calls = [], navigation = [], storage = new Map(), listeners = {};
  const node = (id) => {if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id);};
  node("oidc-register-form").elements = {username: new Element(), display_name: new Element()};
  node("oidc-register-form").hidden = false;
  let accepted = false;
  const confirmNotice = (value = true) => {
    accepted = value;
    node("registration-notice").listeners.noticechange();
  };
  const RegistrationNotice = {mount: () => ({
    ready: () => accepted, value: () => accepted ? registrationNotice : null, reset: () => confirmNotice(false),
  })};
  const context = vm.createContext({URL, URLSearchParams, Object, setTimeout, clearTimeout,
    document: {getElementById: node, querySelectorAll: () => []},
    history: {replaceState() {}}, location: {href: "https://gateway.test/", search: query, hash: "#billing", replace: (url) => navigation.push(url), assign: (url) => navigation.push(url)},
    sessionStorage: {getItem: (key) => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: (key) => storage.delete(key)},
    window: {RegistrationNotice, addEventListener: (name, handler) => {listeners[name] = handler;}}, navigator: {},
    fetch: async (pathname, options) => {
      calls.push({pathname, body: options.body ? JSON.parse(options.body) : undefined, keepalive: options.keepalive});
      const value = await handler(pathname);
      return {ok: !value.httpStatus || value.httpStatus < 400, status: value.httpStatus || 200, json: async () => value};
    },
  });
  const run = (code) => vm.runInContext(code, context);
  run(script);
  return {node, run, context, calls, navigation, storage, listeners, confirmNotice};
}
const registration = {result: "registration_required", flow_id: "registration-flow", masked_email: "s***@example.test",
  suggested_username: "sample_a1b2c3", suggested_display_name: "Sample User", expires_at: "2099-01-01T00:00:00Z"};
const groupLogin = () => ({result: "login", group_invitation: {group_name: "设计组", status: "active", requires_approval: true,
  user: {username: "lin", display_name: "林同学"}, flow_id: "group-only-flow", expires_at: new Date(Date.now() + 60000).toISOString()}});

test("Water5 is the default login, with local fallback for unavailable or linking flows", async () => {
  for (const [config, linking, water5] of [
    [{enabled: true}, false, true],
    [{enabled: false}, false, false],
    [{httpStatus: 503}, false, false],
    [{enabled: true}, true, false],
  ]) {
    const ui = setup(application, () => config);
    ui.run(`oidcLinkRequested = ${linking}`);
    assert.equal(await ui.run("loadOIDCConfig()"), water5);
    assert.equal(ui.node("oidc-login-panel").hidden, !water5);
    assert.equal(ui.node("local-login-panel").hidden, water5);
    assert.equal(ui.node("oidc-link-guidance").hidden, !linking);
    assert.equal(ui.node("show-oidc-login").hidden, !water5);
    assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/oidc/config"]);
  }
});

test("group login waits for explicit confirmation, submits only once and never stores the handoff", async () => {
  const pending = deferred();
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? groupLogin() : pending.promise);
  await settle();
  assert.equal(ui.calls.length, 1);
  assert.equal(ui.node("oidc-group").hidden, false);
  assert.match(ui.node("oidc-group-name").textContent, /设计组/);
  assert.match(ui.node("oidc-group-account").textContent, /林同学.*lin/);
  assert.equal(ui.storage.size, 0);
  assert.equal(ui.navigation.length, 0);
  const first = ui.node("oidc-group-confirm").listeners.click();
  await ui.node("oidc-group-confirm").listeners.click();
  assert.equal(ui.calls.length, 2);
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "group-only-flow"});
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/group/confirm");
  pending.resolve({status: "pending"});
  await first;
  assert.match(ui.node("oidc-message").textContent, /等待管理员审核/);
  ui.listeners.pagehide();
  assert.equal(ui.calls.length, 2);
});

test("page departure cancels only the group preview, never the completed login", async () => {
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? groupLogin() : {ok: true});
  await settle();
  ui.listeners.pagehide();
  ui.listeners.pageshow({persisted: true});
  await ui.node("oidc-group-confirm").listeners.click();
  assert.equal(ui.calls.length, 2);
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/group/cancel");
  assert.equal(ui.calls.at(-1).keepalive, true);
  assert.equal(ui.node("oidc-group").hidden, true);
  assert.equal(ui.node("oidc-group-account").textContent, "");
  assert.equal(ui.node("oidc-group-return").hidden, false);
});

test("invalid, expired or wrong-session handoffs require reopening the group invitation", async () => {
  for (const group of [null, {...groupLogin().group_invitation, expires_at: "2000-01-01"}, {...groupLogin().group_invitation, flow_id: ""}]) {
    const ui = setup(callback, () => ({result: "login", group_invitation: group}));
    await settle();
    await ui.node("oidc-group-confirm").listeners.click();
    assert.equal(ui.node("oidc-group").hidden, true);
    assert.equal(ui.calls.length, 1);
    assert.match(ui.node("oidc-message").textContent, /重新打开原群组邀请链接/);
  }
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? groupLogin() :
    {httpStatus: 400, error: {code: "group_confirmation_invalid", message: "group-only-flow"}});
  await settle();
  await ui.node("oidc-group-confirm").listeners.click();
  await ui.node("oidc-group-confirm").listeners.click();
  assert.equal(ui.calls.length, 2);
  assert.doesNotMatch(ui.node("oidc-message").textContent, /group-only-flow/);
  assert.match(ui.node("oidc-message").textContent, /重新打开原群组邀请链接/);
});
function fillRegistration(ui, username = "member", displayName = "中文用户") {
  ui.node("oidc-register-form").elements.username.value = username;
  ui.node("oidc-register-form").elements.display_name.value = displayName;
  ui.confirmNotice();
}

test("first login opens the new-account form directly with suggested profile values", async () => {
  const pending = deferred();
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : pending.promise);
  await settle();
  assert.equal(ui.node("oidc-registration").hidden, false);
  assert.equal(ui.node("oidc-register-form").hidden, false);
  assert.equal(ui.node("oidc-register-form").elements.username.value, registration.suggested_username);
  assert.equal(ui.node("oidc-register-form").elements.display_name.value, registration.suggested_display_name);
  assert.doesNotMatch(callbackHTML, /id="oidc-register-link"/);
  assert.equal(ui.node("oidc-register-submit").disabled, true);
  await ui.run('oidcRegister("create")');
  assert.equal(ui.calls.length, 1);
  ui.confirmNotice();
  assert.equal(ui.node("oidc-register-submit").disabled, false);
  ui.confirmNotice(false);
  assert.equal(ui.node("oidc-register-submit").disabled, true);
  await ui.run('oidcRegister("create")');
  assert.equal(ui.calls.length, 1);
  ui.confirmNotice();
  const first = ui.run('oidcRegister("create")');
  ui.confirmNotice(false);
  ui.confirmNotice();
  assert.equal(ui.node("oidc-register-submit").disabled, true);
  await ui.run('oidcRegister("create")');
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "registration-flow", username: "sample_a1b2c3", display_name: "Sample User", notice: registrationNotice});
  assert.equal(ui.calls.length, 2);
  pending.resolve({result: "login"}); await first;
  assert.deepEqual(ui.navigation, ["/#signed-in"]);
});

test("username may be left blank and callback directs existing users to account management", async () => {
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : {ok: true});
  await settle();
  fillRegistration(ui, "", "保留显示名");
  await ui.run('oidcRegister("create")');
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "registration-flow", username: "", display_name: "保留显示名", notice: registrationNotice});

  const cancel = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : {ok: true});
  await settle(); await cancel.node("oidc-register-cancel").listeners.click();
  assert.equal(cancel.calls.at(-1).pathname, "/auth/oidc/cancel");
  assert.match(cancel.node("oidc-message").textContent, /「账号管理」绑定吾水阁账号/);
  assert.match(callbackHTML, /「账号管理」绑定吾水阁账号/);
  assert.doesNotMatch(callbackHTML, /绑定已有账号/);
  assert.match(fs.readFileSync(path.join(__dirname, "../assets/index.html"), "utf8"), /identity-link-begin/);
});

test("explicit cancellation leaves no account and never retries a consumed flow", async () => {
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : {ok: true});
  await settle();
  ui.confirmNotice();
  await ui.node("oidc-register-cancel").listeners.click();
  assert.equal(ui.run("oidcNotice.ready()"), false);
  ui.node("oidc-register-form").listeners.submit({preventDefault() {}});
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/cancel");
  assert.equal(ui.calls.length, 2);
  assert.match(ui.node("oidc-message").textContent, /未创建水源喵账号/);
  assert.equal(ui.navigation.length, 0);
});

test("missing notices prevent SSO account creation without preventing cancellation", async () => {
  const ui = setup(callback, (path) => path.endsWith("/complete") ? registration : {ok: true});
  delete ui.context.window.RegistrationNotice;
  await settle();
  assert.equal(ui.node("oidc-register-submit").disabled, true);
  assert.match(ui.node("registration-notice").textContent, /加载失败/);
  await ui.run('oidcRegister("create")');
  await ui.node("oidc-register-cancel").listeners.click();
  assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/oidc/complete", "/auth/oidc/cancel"]);
});

test("expired authorization and stale notices require a fresh login without retrying", async () => {
  for (const expired of [true, false]) {
    const ui = setup(callback, (path) => path.endsWith("/complete")
      ? {...registration, expires_at: expired ? "2000-01-01T00:00:00Z" : registration.expires_at}
      : {httpStatus: 400, error: {code: "registration_notice_required"}});
    await settle();
    ui.confirmNotice();
    await ui.run('oidcRegister("create")');
    await ui.run('oidcRegister("create")');
    assert.equal(ui.calls.length, expired ? 1 : 2);
    assert.equal(ui.node("oidc-registration").hidden, true);
    assert.equal(ui.node("oidc-group-return").hidden, true);
    assert.equal(ui.run("oidcNotice.ready()"), false);
    assert.match(ui.node("oidc-message").textContent, expired ? /过期/ : /最新版/);
  }
});

test("pagehide cancels the exact in-flight exchange and rejects its late registration response", async () => {
  const pending = deferred();
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? pending.promise : {ok: true});
  ui.listeners.pagehide();
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/cancel");
  assert.equal(ui.calls.at(-1).keepalive, true);
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "original-state"});
  pending.resolve(registration); await settle();
  assert.equal(ui.node("oidc-registration").hidden, true);
  assert.equal(ui.navigation.length, 0);
});

test("leaving an unconsumed registration page cancels the original authorization state", async () => {
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : {ok: true});
  await settle(); ui.listeners.pagehide();
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "original-state"});
});

test("safe profile failures rotate tokens while preserving input and the original deadline", async () => {
  for (const [httpStatus, code] of [[400, "invalid_profile"], [409, "username_taken"]]) {
    let attempts = 0;
    const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : ++attempts === 1
      ? {httpStatus, error: {code, message: "请修改名称"}, flow_id: "retry-flow", expires_at: registration.expires_at} : {result: "login"});
    await settle(); fillRegistration(ui, "taken", "保留名称");
    await ui.run('oidcRegister("create")');
    assert.equal(ui.node("oidc-registration").hidden, false);
    assert.equal(ui.node("oidc-register-form").elements.display_name.value, "保留名称");
    assert.equal(ui.node("oidc-register-message").hidden, false);
    ui.node("oidc-register-form").elements.username.value = "available";
    await ui.run('oidcRegister("create")');
    assert.deepEqual(ui.calls.at(-1).body, {flow_id: "retry-flow", username: "available", display_name: "保留名称", notice: registrationNotice});
    assert.deepEqual(ui.navigation, ["/#signed-in"]);
  }
});

test("cancellation after token rotation uses the original state and discards a late retry", async () => {
  const pending = deferred(); let attempts = 0;
  const ui = setup(callback, (pathname) => pathname === "/auth/oidc/complete" ? registration : pathname === "/auth/oidc/cancel" ? {ok: true} : ++attempts === 1
    ? {httpStatus: 409, error: {code: "username_taken"}, flow_id: "retry-flow", expires_at: registration.expires_at} : pending.promise);
  await settle(); fillRegistration(ui);
  await ui.run('oidcRegister("create")');
  const retry = ui.run('oidcRegister("create")');
  ui.listeners.pagehide();
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "original-state"});
  pending.resolve({result: "login"}); await retry;
  assert.equal(ui.navigation.length, 0);
  assert.equal(ui.node("oidc-registration").hidden, true);
});

test("network, binding, expiry and malformed retry responses terminate registration", async () => {
  for (const result of [new Error("network"), {httpStatus: 409, error: {code: "identity_already_linked"}, flow_id: "retry-flow", expires_at: registration.expires_at},
    {httpStatus: 400, error: {code: "invalid_profile"}, flow_id: "retry-flow", expires_at: "2000-01-01T00:00:00Z"},
    {httpStatus: 409, error: {code: "username_taken"}},
    {httpStatus: 409, error: {code: "username_taken"}, flow_id: "registration-flow", expires_at: registration.expires_at}]) {
    const ui = setup(callback, (pathname) => {if (pathname === "/auth/oidc/complete") return registration; if (result instanceof Error) throw result; return result;});
    await settle(); fillRegistration(ui);
    await ui.run('oidcRegister("create")'); await ui.run('oidcRegister("create")');
    assert.equal(ui.calls.length, 2);
    assert.equal(ui.node("oidc-registration").hidden, true);
    assert.equal(ui.navigation.length, 0);
  }
});

test("reauthentication consumes navigation metadata and returns to the original feature without a mutation", async () => {
  const pending = deferred();
  const ui = setup(callback, () => pending.promise);
  ui.storage.set("cg_oidc_reauth_return", JSON.stringify({section: "billing"}));
  pending.resolve({result: "reauthenticated"}); await settle();
  assert.deepEqual(ui.navigation, ["/?verified=water5#billing"]);
  assert.equal(ui.storage.size, 0);
  ui.listeners.pagehide();
  assert.equal(ui.calls.length, 1, "successful return must not cancel its verification");
});

test("reauthentication started on an upstream account page returns to that page", async () => {
  const pending = deferred(); const ui = setup(callback, () => pending.promise);
  ui.storage.set("cg_oidc_reauth_return", JSON.stringify({section: "anthropic-accounts"}));
  pending.resolve({result: "reauthenticated"}); await settle();
  assert.deepEqual(ui.navigation, ["/?verified=water5#anthropic-accounts"]);
  assert.equal(ui.storage.size, 0);
});

test("untrusted return metadata cannot redirect away from the gateway", async () => {
  const pending = deferred(); const ui = setup(callback, () => pending.promise);
  ui.storage.set("cg_oidc_reauth_return", JSON.stringify({section: "//evil.test/path", page: "//evil.test/cpa"}));
  pending.resolve({result: "reauthenticated"}); await settle();
  assert.deepEqual(ui.navigation, ["/?verified=water5#security"]);
});

function setupReauth(handler) {
  const ui = setup(application, handler);
  const form = ui.node("reauth-form");
  form.elements.method = new Element(); form.elements.password = new Element();
  form.elements.method.options = ["passkey", "password", "oidc"].map((value) => Object.assign(new Element(), {value}));
  ui.run(`state = {user: {id: "member"}, recently_verified: false, login_methods: {oidc: true}};
    notice = setLocalMessage = setBusy = () => {};`);
  return ui;
}

test("SSO verification rejects the waiting sensitive operation before navigating", async () => {
  const ui = setupReauth(() => ({authorization_url: "https://accounts.test/authorize?state=reauth-flow"}));
  ui.run('globalThis.mutations = 0; globalThis.failure = ""; sensitiveAction(async () => {mutations++;}).catch((error) => {failure = error.code;});');
  assert.equal(ui.node("reauth-form").elements.method.value, "oidc");
  await ui.run('submitReauthentication({currentTarget: document.getElementById("reauth-form")})'); await settle();
  assert.equal(ui.run("mutations"), 0);
  assert.equal(ui.run("failure"), "reauth_cancelled");
  assert.deepEqual(ui.navigation, ["https://accounts.test/authorize?state=reauth-flow"]);
  assert.deepEqual(JSON.parse(ui.storage.get("cg_oidc_reauth_return")), {section: "billing"});
});

test("cancelled begin response only cancels its exact flow and cannot redirect or verify", async () => {
  const pending = deferred();
  const ui = setupReauth((pathname) => pathname === "/auth/oidc/reauth/begin" ? pending.promise : {ok: true});
  ui.run('reauthenticate().catch(() => {})');
  const request = ui.run('submitReauthentication({currentTarget: document.getElementById("reauth-form")})');
  ui.run("cancelReauthentication()");
  pending.resolve({authorization_url: "https://accounts.test/authorize?state=old-flow"});
  await assert.rejects(request, {code: "stale_request"});
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "old-flow"});
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/cancel");
  assert.equal(ui.navigation.length, 0);
  assert.equal(ui.run("state.recently_verified"), false);
});

test("only allowlisted navigation survives leaving the app; credentials and mutation inputs do not", async () => {
  const ui = setupReauth(() => ({authorization_url: "https://accounts.test/authorize?state=private-flow"}));
  ui.run('location.hash = "#billing?password=private&operation=buy"; reauthenticate().catch(() => {});');
  ui.node("reauth-form").elements.password.value = "private-password";
  await ui.run('submitReauthentication({currentTarget: document.getElementById("reauth-form")})');
  assert.deepEqual([...ui.storage], [["cg_oidc_reauth_return", '{"section":"security"}']]);
  assert.equal(callback.includes("sessionStorage.setItem"), false, "authorization callback must never persist credentials");
});

test("restoring the original page cancels its exact pending reauthentication without replay", async () => {
  const ui = setupReauth(() => ({authorization_url: "https://accounts.test/authorize?state=abandoned-flow"}));
  ui.run('reauthenticate().catch(() => {});');
  await ui.run('submitReauthentication({currentTarget: document.getElementById("reauth-form")})');
  ui.run("cancelOIDCReauthenticationRedirect()");
  assert.equal(ui.calls.at(-1).pathname, "/auth/oidc/cancel");
  assert.deepEqual(ui.calls.at(-1).body, {flow_id: "abandoned-flow"});
  assert.equal(ui.run("state.recently_verified"), false);
  ui.run("cancelOIDCReauthenticationRedirect()");
  assert.equal(ui.calls.filter((item) => item.pathname === "/auth/oidc/cancel").length, 1);
});

test("manual unlink after an SSO return uses the existing verification window", async () => {
  const ui = setupReauth(() => ({logged_out: true}));
  ui.run(`state.login_methods.password = true; state.recently_verified = true;
    state.recent_verification_expires_at = new Date(Date.now() + 60000).toISOString();
    window.confirm = () => true;
    reauthenticate = async () => {throw new Error("must reuse completed SSO verification");};`);
  await ui.run("unlinkIdentity()");
  assert.deepEqual(ui.calls.map((value) => value.pathname), ["/admin/identity-link"]);
  assert.deepEqual(ui.navigation, ["/"]);
});

test("unlink still needs confirmation and an expired window cannot send the deletion before SSO verification", async () => {
  const ui = setupReauth(() => ({authorization_url: "https://accounts.test/authorize?state=unlink-flow"}));
  ui.run("state.login_methods.password = true; window.confirm = () => false;");
  await ui.run("unlinkIdentity()");
  assert.equal(ui.calls.length, 0);
  ui.run("window.confirm = () => true;");
  const unlink = ui.run("unlinkIdentity()");
  const cancelled = assert.rejects(unlink, {code: "reauth_cancelled"});
  ui.node("reauth-form").elements.method.value = "oidc";
  await ui.run('submitReauthentication({currentTarget: document.getElementById("reauth-form")})');
  await cancelled;
  assert.deepEqual(ui.calls.map((value) => value.pathname), ["/auth/oidc/reauth/begin"]);
  assert.deepEqual(ui.navigation, ["https://accounts.test/authorize?state=unlink-flow"]);
});

async function loginWorkspace(role, entry, marketplace = false) {
  const ui = setup(application, () => ({}), "");
  const navigate = (path) => {
    const {pathname, hash} = new URL(path, "https://gateway.test");
    Object.assign(ui.context.location, {pathname, hash});
  };
  navigate(entry);
  ui.context.document.body = {dataset: {}};
  ui.context.history.replaceState = (_, __, path) => navigate(path);
  ui.context.identity = {user: {role, id: role}, marketplace: {enabled: marketplace}};
  ui.run("loadDashboard = async () => {state = identity; resolveWorkspace();};");
  await ui.run("finishLogin()");
  return ui;
}

test("default login uses the role once, and an Owner can return to a personal deep link", async () => {
  const owner = await loginWorkspace("owner", "/");
  assert.equal(owner.context.location.pathname, "/manage");
  assert.equal(owner.context.location.hash, "");
  assert.ok(owner.run('isManagementOwner() && sectionAllowed("site-settings") && sectionAllowed("official-plans")'));
  assert.equal(owner.run('sectionAllowed("providers") || sectionAllowed("my-plans")'), false);
  owner.run('location.pathname = "/"; resolveWorkspace();');
  assert.equal(owner.context.location.pathname, "/");
  assert.equal(owner.run('isManagementOwner() || sectionAllowed("site-settings") || sectionAllowed("official-plans")'), false);
  assert.ok(owner.run('sectionAllowed("plans") && sectionAllowed("subscriptions")'));
  const buyer = await loginWorkspace("owner", "/purchase");
  assert.equal(buyer.context.location.pathname, "/purchase");
  assert.equal(buyer.run("isManagementOwner()"), false);
  const member = await loginWorkspace("member", "/");
  assert.equal(member.context.location.pathname, "/");
  assert.equal(member.context.location.hash, "");
});

test("legacy management links preserve seller access while Owner tools stay unavailable to members", async () => {
  const seller = await loginWorkspace("member", "/#providers", true);
  assert.equal(seller.context.location.pathname, "/manage");
  assert.equal(seller.context.location.hash, "#providers");
  assert.ok(seller.run('sectionAllowed("my-plans") && sectionAllowed("egress-servers") && sectionAllowed("providers")'));
  assert.equal(seller.run('sectionAllowed("plans") || sectionAllowed("official-plans") || sectionAllowed("tenant-providers")'), false);
  assert.equal(seller.run("egressBase()"), "/admin/me/egress-servers");
  const disabled = await loginWorkspace("member", "/manage#my-plans");
  assert.equal(disabled.run('sectionAllowed("my-plans") || sectionAllowed("providers") || sectionAllowed("egress-servers")'), false);
  const legacy = await loginWorkspace("owner", "/#site-settings");
  assert.equal(legacy.context.location.pathname, "/manage");
  assert.equal(legacy.context.location.hash, "#site-settings");
});

test("management reauthentication restores the official catalog in its own workspace", async () => {
  const owner = await loginWorkspace("owner", "/manage#official-plans");
  const pending = deferred();
  const ui = setup(callback, () => pending.promise);
  ui.storage.set("cg_oidc_reauth_return", owner.run("JSON.stringify(dashboardReturn())"));
  pending.resolve({result: "reauthenticated"});
  await settle();
  assert.deepEqual(ui.navigation, ["/manage?verified=water5#official-plans"]);
  assert.equal(ui.storage.size, 0);
});
