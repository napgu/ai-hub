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
    this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {};
    this.className = ""; this.listeners = {}; this.value = ""; this.disabled = false; this.checked = false;
    this.classList = {
      contains: (name) => this.className.split(/\s+/).includes(name),
      toggle: (name, on) => {
        const names = new Set(this.className.split(/\s+/).filter(Boolean));
        if (on === undefined) on = !names.has(name);
        if (on) names.add(name); else names.delete(name);
        this.className = [...names].join(" ");
      },
      add: (name) => this.classList.toggle(name, true), remove: (name) => this.classList.toggle(name, false),
    };
  }
  get childElementCount() { return this.children.length; }
  set textContent(value) { this.text = String(value); this.children = []; }
  get textContent() { return (this.text || "") + this.children.map((child) => child.textContent).join(""); }
  append(...children) {
    for (const child of children) {
      if (typeof child === "string") { const text = new Element("#text"); text.text = child; this.children.push(text); continue; }
      child.parentElement = this; this.children.push(child);
    }
  }
  replaceChildren(...children) { this.text = ""; this.children = []; this.append(...children.filter(Boolean)); }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name] ?? null; }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  reset() { for (const control of Object.values(this.elements || {})) { control.value = ""; control.checked = false; } }
  matches(selector) {
    if (selector.includes(",")) return selector.split(",").some((item) => this.matches(item.trim()));
    if (selector.startsWith(".")) return this.classList.contains(selector.slice(1));
    const data = selector.match(/^\[data-([a-z-]+)(?:="([^"]*)")?\]$/);
    if (data) {
      const key = data[1].replace(/-([a-z])/g, (_, letter) => letter.toUpperCase());
      return key in this.dataset && (data[2] === undefined || this.dataset[key] === data[2]);
    }
    if (selector === "button[type=submit]") return this.tagName === "button" && this.type === "submit";
    return this.tagName === selector;
  }
  querySelectorAll(selector) { return this.children.flatMap((child) => [...(child.matches(selector) ? [child] : []), ...child.querySelectorAll(selector)]); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector) || null; }
}

const fields = {community_enabled: true, community_title: "水源喵交流群", community_qq_group: "123456789", community_join_url: "",
  community_note: "", recharge_enabled: true, recharge_contact: "群主", recharge_note: ""};

function dashboard({role = "member", handler} = {}) {
  const root = new Element(), nodes = new Map(), calls = [];
  const node = (id, tag = "div") => {
    if (!nodes.has(id)) { const value = new Element(tag); value.id = id; nodes.set(id, value); root.append(value); }
    return nodes.get(id);
  };
  const form = node("site-settings-form", "form");
  form.elements = {};
  for (const name of Object.keys(fields)) {
    const input = new Element("input");
    input.type = name.endsWith("_enabled") ? "checkbox" : "text";
    form.elements[name] = input; form.append(input);
  }
  const message = new Element("p"); message.className = "form-message"; form.append(message);
  for (const slot of ["community_qr", "recharge_wechat", "recharge_alipay"]) {
    const host = new Element(); host.dataset.siteImageSlot = slot;
    for (const marker of ["siteImagePreview", "siteImageFile", "siteImageMessage", "siteImageUpload", "siteImageRemove"]) {
      const child = new Element(marker === "siteImageFile" ? "input" : marker.endsWith("Message") ? "p" : marker.endsWith("Preview") ? "div" : "button");
      child.dataset[marker] = ""; host.append(child);
    }
    root.append(host);
  }
  const context = vm.createContext({
    role, calls,
    document: {getElementById: node, createElement: (tag) => new Element(tag), querySelectorAll: (selector) => root.querySelectorAll(selector)},
    window: {setTimeout, clearTimeout}, location: {pathname: "/manage", hash: "#site-settings"}, URLSearchParams,
    request: async (url, options = {}) => {
      calls.push({url, options});
      if (handler) return handler(url, options);
      return {};
    },
  });
  vm.runInContext(application, context, {filename: "assets/app.js"});
  const run = (code) => vm.runInContext(code, context);
  run(`state = {user: {id: "self", username: "lin", role}, recently_verified: true}; api = request; notice = () => {};`);
  return {run, node, form, calls, context, slot: (name) => root.querySelectorAll(`[data-site-image-slot="${name}"]`)[0]};
}

function links(element) {
  return element.querySelectorAll("a");
}

function images(element) {
  return element.querySelectorAll("img");
}

test("community card renders only HTTPS links and same-origin images as plain text", () => {
  const page = dashboard();
  const host = page.node("auth-community");
  host.className = "hidden";
  page.context.community = {title: "<b>群</b>", qq_group: "123456789", join_url: "javascript:alert(1)", note: "<img src=x onerror=alert(1)>",
    qr_image: {url: "https://evil.example/qr.png", width: 8, height: 8}};
  page.run('renderSiteCommunity(byId("auth-community"), community)');
  assert.equal(host.classList.contains("hidden"), false);
  assert.equal(links(host).length, 0);
  assert.equal(images(host).length, 0);
  assert.match(host.textContent, /<b>群<\/b>/);
  assert.match(host.textContent, /123456789/);

  for (const url of ["//evil.example/qr.png", "data:image/png;base64,AA=="]) {
    page.context.community.qr_image.url = url;
    page.run('renderSiteCommunity(byId("auth-community"), community)');
    assert.equal(images(host).length, 0, url);
  }

  page.context.community = {title: "", qq_group: "", join_url: "https://qm.qq.com/q/abc", note: "", qr_image: {url: "/site/images/community_qr?v=0123456789abcdef", width: 8, height: 8}};
  page.run('renderSiteCommunity(byId("auth-community"), community)');
  const [link] = links(host);
  assert.equal(link.attributes.href, "https://qm.qq.com/q/abc");
  assert.equal(link.attributes.target, "_blank");
  assert.equal(link.attributes.rel, "noopener noreferrer");
  assert.equal(images(host)[0].attributes.src, "/site/images/community_qr?v=0123456789abcdef");
  assert.match(host.textContent, /加入交流群/);

  page.run('renderSiteCommunity(byId("auth-community"), null)');
  assert.equal(host.classList.contains("hidden"), true);
  assert.equal(host.children.length, 0);
});

test("recharge card shows the signed-in username only on the user's own billing view", () => {
  const page = dashboard({role: "owner"});
  page.run(`siteContent = {community: {qq_group: "123456789"}, recharge: {contact: "群主", note: "最低 10 元",
    methods: [{slot: "recharge_wechat", label: "微信支付", image: {url: "/admin/site/images/recharge_wechat?v=0123456789abcdef", width: 8, height: 8}}]}};
    billingUserID = "self"; renderSiteRecharge();`);
  const card = page.node("billing-recharge");
  assert.equal(card.classList.contains("hidden"), false);
  assert.equal(page.node("plans-recharge-hint").classList.contains("hidden"), false);
  assert.equal(page.node("billing-recharge-username").textContent, "lin");
  assert.match(page.node("billing-recharge-rate").textContent, /请联系管理员确认到账数量/);
  assert.match(page.node("billing-recharge-contact").textContent, /客服：群主。交流群号：123456789。/);
  assert.equal(page.node("billing-recharge-note").textContent, "最低 10 元");
  assert.equal(images(page.node("billing-recharge-methods")).length, 1);

  page.run('billingUserID = "someone-else"; renderSiteRecharge();');
  assert.equal(card.classList.contains("hidden"), true);
  assert.equal(page.node("billing-recharge-rate").textContent, "");
  assert.equal(page.node("plans-recharge-hint").classList.contains("hidden"), true);

  page.run('billingUserID = "self"; resetSiteContent();');
  assert.equal(card.classList.contains("hidden"), true);
  assert.equal(page.node("billing-recharge-methods").children.length, 0);
});

test("member recharge rates refresh from the signed-in site card only, without a fallback conversion", async () => {
  let rate = "2.000000000001";
  const page = dashboard({handler: () => {
    if (rate === "offline") throw new Error("offline");
    return {recharge: {guga_per_cny: rate, methods: []}};
  }});
  const text = () => page.node("billing-recharge-rate").textContent;
  await page.run('billingSettings = {usd_per_cny: "88"}; loadSiteContent()');
  assert.match(text(), /实付 ¥1\.00 · 预计到账 Guga\u00a02\.000000000001/);
  rate = "offline";
  await assert.rejects(page.run("loadSiteContent()"), /offline/);
  assert.match(text(), /请联系管理员确认到账数量/);
  for (rate of ["", "0", "-1", "5e3", null, undefined]) {
    await page.run("loadSiteContent()");
    assert.match(text(), /请联系管理员确认到账数量/);
  }
  rate = "3.000000000000";
  await page.run("loadSiteContent()");
  assert.match(text(), /实付 ¥1\.00 · 预计到账 Guga\u00a03\.00/);
  assert.ok(page.calls.every(({url}) => url === "/admin/site"));
});

test("a late site content response cannot repopulate another login", async () => {
  let resolve;
  const pending = new Promise((done) => { resolve = done; });
  const page = dashboard({handler: () => pending});
  const request = page.run("loadSiteContent()");
  page.run('identityGeneration++; state = {user: {id: "other", username: "other", role: "member"}};');
  resolve({community: {qq_group: "123456789"}, recharge: {methods: []}});
  await request;
  assert.equal(page.run("siteContent"), null);
});

test("saving sends the loaded revision with every trimmed field", async () => {
  const page = dashboard({role: "owner", handler: (url, options) => options.method ? {revision: 8, updated_at: "2026-11-03T00:00:00Z", settings: JSON.parse(options.body), images: {}} : {}});
  page.context.loaded = {revision: 7, updated_at: "2026-11-03T00:00:00Z", settings: {...fields}, images: {}};
  page.run("applySiteSettings(loaded, true); siteSettingsLoaded = true; loadSiteContent = async () => {};");
  page.form.elements.community_title.value = "  新标题  ";
  page.form.elements.recharge_enabled.checked = false;
  page.context.event = {currentTarget: page.form};
  await page.run("saveSiteSettings(event)");
  const write = page.calls.find((call) => call.options.method === "PUT");
  assert.equal(write.url, "/admin/site-settings");
  const body = JSON.parse(write.options.body);
  assert.deepEqual(Object.keys(body).sort(), ["revision", ...Object.keys(fields)].sort());
  assert.equal(body.revision, 7);
  assert.equal(body.community_title, "新标题");
  assert.equal(body.recharge_enabled, false);
  assert.equal(page.run("siteSettingsRevision"), 8);

  page.form.elements.community_qq_group.value = "";
  await assert.rejects(page.run("saveSiteSettings(event)"), /至少填写 QQ 群号或加群链接/);
});

test("an image write adopts the new revision only while text fields are unchanged", () => {
  const page = dashboard({role: "owner"});
  page.context.loaded = {revision: 3, updated_at: "2026-11-03T00:00:00Z", settings: {...fields}, images: {}};
  page.run("applySiteSettings(loaded, true);");
  page.context.next = {revision: 4, settings: {...fields}, images: {recharge_wechat: {url: "/admin/site/images/recharge_wechat?v=0123456789abcdef", width: 8, height: 8}}};
  page.run("applySiteSettings(next, false);");
  assert.equal(page.run("siteSettingsRevision"), 4);
  assert.equal(images(page.slot("recharge_wechat")).length, 1);
  assert.equal(page.slot("recharge_wechat").querySelector("[data-site-image-remove]").disabled, false);

  page.context.concurrent = {revision: 6, settings: {...fields, community_title: "另一个标签页"}, images: {}};
  page.run("applySiteSettings(concurrent, false);");
  assert.equal(page.run("siteSettingsRevision"), 4);
  assert.match(page.node("site-settings-status").textContent, /其他页面修改/);
  assert.equal(page.slot("recharge_wechat").querySelector("[data-site-image-remove]").disabled, true);
});

test("uploads send only PNG or JPEG bodies with their own content type", async () => {
  const page = dashboard({role: "owner", handler: () => ({revision: 2, settings: {...fields}, images: {}})});
  page.context.loaded = {revision: 1, updated_at: "2026-11-03T00:00:00Z", settings: {...fields}, images: {}};
  page.run("applySiteSettings(loaded, true); siteSettingsLoaded = true; loadSiteContent = async () => {};");
  const host = page.slot("recharge_alipay");
  const input = host.querySelector("[data-site-image-file]");
  page.context.host = host;

  input.files = [{type: "image/svg+xml", size: 10}];
  await assert.rejects(page.run("uploadSiteImage(host)"), /仅支持 PNG 或 JPEG/);
  input.files = [{type: "image/png", size: 5 * 1024 * 1024 + 1}];
  await assert.rejects(page.run("uploadSiteImage(host)"), /不能超过 5 MiB/);
  assert.equal(page.calls.length, 0);

  const file = {type: "image/jpeg", size: 1024};
  input.files = [file];
  await page.run("uploadSiteImage(host)");
  assert.equal(page.calls.length, 1);
  assert.equal(page.calls[0].url, "/admin/site-settings/images/recharge_alipay");
  assert.equal(page.calls[0].options.method, "PUT");
  assert.equal(page.calls[0].options.body, file);
  assert.equal(page.calls[0].options.headers["Content-Type"], "image/jpeg");
  assert.equal(input.value, "");
});

function loadedOwner(handler) {
  const page = dashboard({role: "owner", handler});
  page.context.loaded = {revision: 10, settings: {...fields}, images: {}};
  page.context.event = {currentTarget: page.form};
  page.run("applySiteSettings(loaded, true); loadSiteContent = async () => {};");
  return page;
}

test("refresh compares edits started in flight, accepts server only by choice, and clears drafts on reset", async () => {
  let finish;
  const page = loadedOwner(() => new Promise((resolve) => { finish = resolve; }));
  const request = page.run("loadSiteSettings()");
  const input = page.form.elements.community_note;
  assert.equal(page.run("hasUnsavedSiteSettings()"), false);
  input.value = "<img src=x> 尚未保存";
  finish({revision: 11, settings: {...fields, community_note: "线上版本"}});
  await request;
  assert.equal(page.run("hasUnsavedSiteSettings() && siteSettingsReview"), true);
  const differences = page.node("site-review-differences");
  assert.match(differences.textContent, /双方已修改.*<img src=x> 尚未保存.*线上版本/);
  assert.equal(images(differences).length, 0);
  await assert.rejects(page.run("saveSiteSettings(event)"), /请先核对/);
  page.run("resolveSiteReview(false)");
  assert.equal(input.value, "线上版本");
  assert.equal(page.run("hasUnsavedSiteSettings()"), false);
  assert.equal(page.calls.length, 1);
  page.form.elements.recharge_enabled.checked = false;
  assert.equal(page.run("hasUnsavedSiteSettings()"), true);
  page.run("applySiteSettings(loaded, false); resetSiteSettings()");
  assert.equal(page.run("hasUnsavedSiteSettings() || siteSettingsReview"), false);
  assert.equal(differences.textContent, "");
  assert.equal(input.value, "");
});

test("a conflict fetches server fields and rebases only the Owner's edits after explicit review", async () => {
  const server = {revision: 12, settings: {...fields, community_title: "服务端标题", recharge_contact: "新客服"}};
  const page = loadedOwner((url, options) => {
    if (!options.method) return server;
    const {revision, ...settings} = JSON.parse(options.body);
    if (revision !== server.revision) throw Object.assign(new Error("conflict"), {code: "site_settings_conflict", status: 409});
    return {revision: 13, settings};
  });
  page.form.elements.community_title.value = "本地标题";
  page.form.elements.community_enabled.checked = false;
  await page.run("saveSiteSettings(event)");
  assert.equal(page.run("siteSettingsReview"), true);
  assert.equal(page.run("siteSettingsRevision"), 10);
  assert.equal(page.form.elements.community_title.value, "本地标题");
  page.run("resolveSiteReview(true)");
  assert.equal(page.calls.length, 2);
  assert.equal(page.form.elements.community_enabled.checked, false);
  assert.equal(page.form.elements.recharge_contact.value, "新客服");
  assert.equal(page.run("hasUnsavedSiteSettings()"), true);
  await page.run("saveSiteSettings(event)");
  const body = JSON.parse(page.calls.at(-1).options.body);
  assert.equal(body.revision, 12);
  assert.equal(body.community_title, "本地标题");
  assert.equal(body.recharge_contact, "新客服");
  assert.equal(page.run("hasUnsavedSiteSettings()"), false);
});

test("failed saves, an image revision, and edits typed while saving preserve live form values", async () => {
  let finish, calls = 0;
  const page = loadedOwner(() => {
    if (++calls === 1) throw new Error("写入失败");
    return new Promise((resolve) => { finish = resolve; });
  });
  const input = page.form.elements.community_title;
  input.value = "提交内容";
  await assert.rejects(page.run("saveSiteSettings(event)"), /草稿已保留/);
  page.run("applySiteSettings({...loaded,revision:11}, false)");
  assert.equal(page.run("siteSettingsRevision"), 11);
  assert.equal(input.value, "提交内容");
  const request = page.run("saveSiteSettings(event)");
  input.value = "后续修改";
  finish({revision: 12, settings: {...fields, community_title: "提交内容"}});
  await request;
  assert.equal(input.value, "后续修改");
  assert.equal(page.run("siteSettingsBase.community_title"), "提交内容");
  assert.equal(page.run("hasUnsavedSiteSettings()"), true);
});

function gatewayPage(options) {
  const page = dashboard(options);
  const banner = page.node("gateway-maintenance");
  banner.className = "hidden";
  const message = new Element("p");
  message.className = "form-message";
  page.node("gateway-switch").append(message);
  page.context.location.hash = "#gateway-settings";
  page.context.window.setTimeout = (callback) => { page.nextPoll = callback; return 1; };
  page.context.window.clearTimeout = () => { page.nextPoll = null; };
  return Object.assign(page, {banner, message, toggle: page.node("gateway-settings-toggle", "button")});
}

test("maintenance polling is anonymous, pauses when hidden and preserves the last confirmed state on errors", async () => {
  const page = gatewayPage();
  page.run("state = null");
  let request;
  page.context.fetch = async (url, options) => {
    request = {url, options};
    return {ok: true, json: () => ({enabled: false})};
  };
  await page.run("pollGatewayStatus()");
  assert.equal(request.url, "/public/gateway-status");
  assert.equal(request.options.credentials, "omit");
  assert.equal(request.options.cache, "no-store");
  assert.equal(page.banner.classList.contains("hidden"), false);
  page.context.fetch = async () => { throw new Error("offline"); };
  await page.nextPoll();
  assert.equal(page.banner.classList.contains("hidden"), false);
  page.context.document.visibilityState = "hidden";
  await page.nextPoll();
  assert.equal(page.nextPoll, null);
  page.context.document.visibilityState = "visible";
  page.context.fetch = async () => ({ok: true, json: () => ({enabled: true})});
  await page.run("pollGatewayStatus()");
  assert.equal(page.banner.classList.contains("hidden"), true);
  assert.equal(page.calls.length, 0);
});

test("only the Owner can switch service, with confirmation, verification, revision checks and immediate banner updates", async () => {
  const member = gatewayPage();
  await member.run("loadGatewaySettings()");
  await member.run("toggleGatewaySettings()");
  assert.equal(member.calls.length, 0);
  let revision = 1, confirmations = 0, verify = 0, finish;
  const page = gatewayPage({role: "owner", handler: (_, options) => options.method
    ? {enabled: JSON.parse(options.body).enabled, revision: ++revision} : {enabled: true, revision}});
  page.context.window.confirm = () => ++confirmations > 1;
  page.context.fetch = () => new Promise((resolve) => { finish = resolve; });
  page.context.verify = () => { verify++; };
  await page.run("loadGatewaySettings()");
  assert.equal(page.toggle.textContent, "关闭网关服务");
  await page.run("toggleGatewaySettings()");
  assert.equal(page.calls.length, 1, "cancelled shutdown");
  page.run("state.recently_verified = false; reauthenticate = verify;");
  const stale = page.run("pollGatewayStatus()");
  const saving = page.run("toggleGatewaySettings()");
  assert.equal(page.toggle.disabled, true);
  await page.run("toggleGatewaySettings()");
  await saving;
  assert.equal(verify, 1);
  assert.equal(page.calls[1].url, "/admin/gateway-settings");
  assert.equal(page.calls[1].options.method, "PUT");
  assert.deepEqual(JSON.parse(page.calls[1].options.body), {enabled: false, revision: 1});
  finish({ok: true, json: () => ({enabled: true})});
  await stale;
  assert.equal(page.banner.classList.contains("hidden"), false);
  assert.equal(page.toggle.textContent, "恢复网关服务");
  await page.run("toggleGatewaySettings()");
  assert.deepEqual(JSON.parse(page.calls[2].options.body), {enabled: true, revision: 2});
  assert.equal(page.banner.classList.contains("hidden"), true);
  assert.equal(confirmations, 2);
});

test("a conflicting switch reloads without retrying the write or replacing site drafts, and other tabs stay in sync", async () => {
  let server = {enabled: true, revision: 1};
  const page = gatewayPage({role: "owner", handler: (_, options) => {
    if (!options.method) return server;
    server = {enabled: false, revision: 2};
    throw Object.assign(new Error("conflict"), {code: "gateway_settings_conflict", status: 409});
  }});
  page.context.window.confirm = () => true;
  page.form.elements.community_title.value = "本地草稿";
  await page.run("loadGatewaySettings()");
  await page.run("toggleGatewaySettings()");
  assert.deepEqual(page.calls.map(({options}) => options.method || "GET"), ["GET", "PUT", "GET"]);
  assert.match(page.message.textContent, /其他页面/);
  assert.equal(page.banner.classList.contains("hidden"), false);
  server = {enabled: true, revision: 3};
  page.context.fetch = async () => ({ok: true, json: () => ({enabled: true})});
  await page.run("pollGatewayStatus()");
  assert.equal(page.run("gatewaySettings.revision"), 3);
  assert.equal(page.banner.classList.contains("hidden"), true);
  assert.equal(page.form.elements.community_title.value, "本地草稿");
});

test("an invalid or late Owner response cannot enable a switch after logout", async () => {
  let finish;
  const page = gatewayPage({role: "owner", handler: () => new Promise((resolve) => { finish = resolve; })});
  const invalid = page.run("loadGatewaySettings()");
  finish({enabled: "false", revision: 1});
  await invalid;
  assert.equal(page.toggle.disabled, true);
  assert.match(page.message.textContent, /格式异常/);
  const late = page.run("loadGatewaySettings()");
  page.run("identityGeneration++; state = null; resetGatewaySettings();");
  finish({enabled: false, revision: 2});
  await late;
  assert.equal(page.toggle.disabled, true);
  assert.equal(page.run("gatewaySettings"), null);
});

const runtimeFixture = () => {
  const defaults = {
    key_concurrent: 16, user_concurrent: 16, global_concurrent: 32,
    connect_apps: {example: "测试应用"}, gemini_models: ["gemini-4-argon"],
    ws_enabled: false, ws_suppliers: false, ws_models: [], ws_key_ids: [],
    ws_max_connections: 64, ws_max_per_key: 4, ws_idle_timeout: "5m0s",
  };
  return {
    defaults, overrides: Object.fromEntries(Object.keys(defaults).map((name) => [name, null])),
    revisions: {limits: 2, connect: 1, gemini: 1, websocket: 3},
    gemini_models: ["gemini-4-argon", "gemini-3.8-flash-high"], codex_models: ["gpt-5.6", "gpt-6"],
    suppliers_enabled: true, errors: {}, invalid_defaults: [], hidden_overrides: {},
  };
};

function runtimePage(data = runtimeFixture(), handler) {
  const page = gatewayPage({role: "owner", handler});
  page.context.data = data;
  page.run("gatewaySettings = {enabled: true, revision: 1}; applyGatewayRuntime(data)");
  const view = (group) => page.run('runtimeForms.get("' + group + '")');
  const input = (group, name, value, index = 0) => {
    const control = view(group).form.querySelectorAll("input,select").filter((el) => el.attributes.name === name)[index];
    assert.ok(control, name);
    control.value = value;
    (control.listeners.input || control.listeners.change)();
    return control;
  };
  const button = (group, id) => view(group).form.querySelectorAll("button").find((el) => el.attributes.id === id).listeners.click();
  const preview = (group) => view(group).form.listeners.submit({preventDefault() {}});
  return Object.assign(page, {view, input, button, preview});
}

test("gateway policy is management-only, loads independently, and cannot return after logout", async () => {
  const member = gatewayPage();
  assert.equal(member.run('sectionAllowed("gateway-settings") || sectionAllowed("site-settings")'), false);
  await member.run("loadGatewayRuntime()");
  assert.equal(member.calls.length, 0);
  let finish;
  const page = gatewayPage({role: "owner", handler: () => new Promise((resolve) => { finish = resolve; })});
  page.context.location.pathname = "/";
  await page.run("loadGatewayRuntime()");
  assert.equal(page.calls.length, 0);
  page.context.location.pathname = "/manage";
  assert.equal(page.run('sectionAllowed("gateway-settings") && sectionAllowed("site-settings")'), true);
  assert.equal(page.run('sectionTitles["site-settings"]'), "界面设置");
  const pending = page.run("loadGatewayRuntime()");
  page.run("identityGeneration++; state = null; resetGatewaySettings()");
  finish(runtimeFixture());
  await pending;
  assert.equal(page.run("runtimeForms.size"), 0);
  assert.equal(page.node("gateway-runtime").childElementCount, 0);
});

test("preview only submits one verified group and explicit reset restores null without changing other drafts", async () => {
  const data = runtimeFixture();
  data.overrides.user_concurrent = 21;
  const page = runtimePage(data, (url, options) => {
    assert.equal(url, "/admin/gateway-runtime/limits");
    const payload = JSON.parse(options.body);
    assert.deepEqual(payload, {revision: 2, overrides: {key_concurrent: 31, user_concurrent: null, global_concurrent: null}});
    return {...data, revisions: {...data.revisions, limits: 3}, overrides: {...data.overrides, ...payload.overrides}};
  });
  let verified = 0;
  page.context.verify = () => { verified++; };
  page.run("state.recently_verified = false; reauthenticate = verify;");
  page.input("connect", "app_name", "未提交的应用");
  page.form.elements.community_title.value = "未提交的文字";
  const limits = page.view("limits");
  for (const number of ["0", "3.5", "2147483648"]) {
    page.input("limits", "key_concurrent", number);
    page.preview("limits");
    assert.match(limits.form.querySelector(".form-message").textContent, /整数/);
  }
  page.input("limits", "key_concurrent", "31");
  limits.form.querySelector('[data-inherit="user_concurrent"]').listeners.click();
  page.preview("limits");
  assert.match(limits.review.textContent, /21 · 网页覆盖 → 16 · 继承部署默认值/);
  assert.match(limits.review.textContent, /提高并发上限/);
  assert.equal(page.calls.length, 0);
  await page.button("limits", "runtime-limits-confirm");
  assert.equal(verified, 1);
  assert.equal(page.calls.length, 1);
  assert.equal(limits.data.revisions.limits, 3);
  assert.equal(limits.save.disabled, true);
  assert.equal(page.run("hasUnsavedGatewayRuntime()"), true);
  assert.equal(page.view("connect").draft.connect_apps[0][1], "未提交的应用");
  assert.equal(page.form.elements.community_title.value, "未提交的文字");
  assert.equal(page.run("gatewaySettings.enabled"), true);
  page.run("resetSiteSettings()");
  assert.equal(page.run("hasUnsavedGatewayRuntime()"), true);
  page.run("resetGatewaySettings()");
  assert.equal(page.run("hasUnsavedGatewayRuntime()"), false);
});

test("runtime conflict offers a field-level rebase, preserves edits on refresh, and never retries writes", async () => {
  const data = runtimeFixture();
  let server = data;
  const page = runtimePage(data, (_, options) => {
    if (!options.method) return server;
    server = {...data, revisions: {...data.revisions, limits: 3}, overrides: {...data.overrides, user_concurrent: 12}};
    throw Object.assign(new Error("conflict"), {status: 409, code: "gateway_runtime_conflict"});
  });
  page.input("limits", "global_concurrent", "51");
  await page.run("loadGatewayRuntime()");
  const view = page.view("limits");
  assert.equal(view.draft.global_concurrent, "51");
  page.preview("limits");
  await page.button("limits", "runtime-limits-confirm");
  assert.equal(view.fields.disabled, true);
  assert.match(view.review.textContent, /服务器设置已更新.*12 · 网页覆盖/);
  page.button("limits", "runtime-limits-keep");
  assert.equal(view.fields.disabled, false);
  page.preview("limits");
  assert.equal(view.preview.revision, 3);
  assert.equal(view.preview.overrides.global_concurrent, 51);
  assert.equal(view.preview.overrides.user_concurrent, 12);
  server = {...data, revisions: {...data.revisions, limits: 4}};
  await page.run("loadGatewayRuntime()");
  page.button("limits", "runtime-limits-discard");
  assert.equal(view.draft.global_concurrent, null);
  assert.equal(page.run("hasUnsavedGatewayRuntime()"), false);
  assert.equal(page.calls.filter(({options}) => options.method === "PUT").length, 1);
});

test("Connect rows validate official IDs, distinguish clearing from inheritance and preserve drafts after failure", async () => {
  const page = runtimePage(runtimeFixture(), () => { throw new Error("网络中断"); });
  const view = page.view("connect");
  page.button("connect", "runtime-add-app");
  page.input("connect", "app_name", "另一个应用", 1);
  page.input("connect", "app_id", "thirdparty_reserved", 1);
  page.preview("connect");
  assert.match(view.form.querySelector(".form-message").textContent, /thirdparty_/);
  page.input("connect", "app_id", "example", 1);
  page.preview("connect");
  assert.match(view.form.querySelector(".form-message").textContent, /重复/);
  page.input("connect", "app_id", "another", 1);
  page.preview("connect");
  assert.equal(view.preview.overrides.connect_apps.another, "另一个应用");
  await page.button("connect", "runtime-connect-confirm");
  assert.match(view.form.querySelector(".form-message").textContent, /草稿已保留.*网络中断/);
  assert.equal(view.draft.connect_apps.length, 2);
  view.form.querySelectorAll("button").find((el) => el.textContent === "清空名单").listeners.click();
  page.preview("connect");
  assert.equal(JSON.stringify(view.preview.overrides.connect_apps), "{}");
  view.form.querySelector('[data-inherit="connect_apps"]').listeners.click();
  assert.equal(view.draft.connect_apps, null);
  assert.equal(view.save.disabled, true);
});

test("Gemini and WebSocket scopes require intentional unrestricted access and never accept bearer tokens", () => {
  const data = runtimeFixture();
  data.overrides.ws_enabled = true;
  const page = runtimePage(data);
  const gemini = page.view("gemini"), ws = page.view("websocket");
  assert.match(ws.availability.textContent, /须开启混合供应商/);
  page.input("gemini", "gemini_models", "selected");
  const checkbox = gemini.form.querySelector("input");
  checkbox.checked = false;
  checkbox.listeners.change();
  page.preview("gemini");
  assert.equal(gemini.preview, null);
  assert.match(gemini.form.textContent, /不能为空/);
  page.input("gemini", "gemini_models", "all");
  page.preview("gemini");
  assert.equal(gemini.preview.overrides.gemini_models.length, 0);
  assert.match(gemini.review.textContent, /扩大 Gemini/);
  page.input("websocket", "ws_models", "selected");
  page.preview("websocket");
  assert.match(ws.form.textContent, /不能为空/);
  page.input("websocket", "ws_models", "all");
  page.input("websocket", "ws_key_ids", "selected");
  const invalid = page.input("websocket", "ws_key_id", "Bearer invalid-secret");
  assert.equal(invalid.value, "");
  assert.doesNotMatch(ws.form.textContent, /invalid-secret/);
  page.preview("websocket");
  assert.equal(ws.preview, null);
  page.input("websocket", "ws_key_id", "11111111-2222-4333-8444-555555555555");
  page.input("websocket", "ws_suppliers", "true");
  page.input("websocket", "ws_idle_timeout", "0.125");
  page.preview("websocket");
  assert.equal(ws.preview.overrides.ws_key_ids.length, 1);
  assert.equal(ws.preview.overrides.ws_models.length, 0);
  assert.equal(ws.preview.overrides.ws_suppliers, true);
  assert.equal(ws.preview.overrides.ws_idle_timeout, "0.125s");
  assert.equal(page.run('runtimeSeconds("1h2m3.000000001s")'), "3723.000000001");
  assert.equal(page.run('runtimeSeconds("3.24µs")'), "0.00000324");
  assert.equal(page.run('runtimeSeconds("5m0s")'), "300");
  assert.equal(page.run('runtimeSeconds("2562047h47m16.854775807s")'), "9223372036.854775807");
});

test("hidden invalid configuration is repairable and malformed responses never overwrite active drafts", async () => {
  const data = runtimeFixture();
  data.invalid_defaults = ["ws_key_ids"];
  data.errors.websocket = "部分部署名单无效，已隐藏。";
  data.errors.gemini = "请重新设置或恢复继承。";
  data.hidden_overrides.gemini_models = true;
  const page = runtimePage(data, () => ({...data, overrides: {...data.overrides, ws_key_ids: ["secret-value"]}}));
  assert.match(page.view("websocket").form.querySelector('[data-field="ws_key_ids"]').textContent, /无效，已隐藏/);
  const gemini = page.view("gemini");
  gemini.form.querySelectorAll("button").find((el) => el.textContent === "恢复整组继承").listeners.click();
  assert.equal(gemini.preview.overrides.gemini_models, null);
  page.input("limits", "key_concurrent", "19");
  await page.run("loadGatewayRuntime()");
  assert.equal(page.view("limits").draft.key_concurrent, "19");
  assert.match(page.node("gateway-runtime-status").textContent, /格式异常/);
  assert.doesNotMatch(page.node("gateway-runtime").textContent, /secret-value/);
});

test("repairing a retired socket model retains Key restrictions and hidden lists require explicit consent", () => {
  const data = runtimeFixture();
  const id = "11111111-2222-4333-8444-555555555555";
  data.defaults.ws_enabled = true;
  data.overrides.ws_key_ids = [id];
  data.errors.websocket = "模型已失效";
  data.hidden_overrides.ws_models = true;
  const page = runtimePage(data);
  const ws = page.view("websocket");
  page.input("websocket", "ws_max_per_key", "2");
  page.preview("websocket");
  assert.equal(ws.preview, null);
  assert.match(ws.form.textContent, /原设置已隐藏/);
  page.input("websocket", "ws_models", "selected");
  const model = ws.form.querySelector('[data-field="ws_models"]').querySelector("input");
  model.checked = true;
  model.listeners.change();
  page.preview("websocket");
  assert.equal(ws.preview.overrides.ws_key_ids[0], id);
  assert.equal(ws.preview.overrides.ws_models.length, 1);
  assert.match(ws.review.textContent, /原设置待修复/);
  ws.form.querySelector('[data-inherit="ws_models"]').listeners.click();
  page.preview("websocket");
  assert.equal(ws.preview.overrides.ws_models, null);
  assert.equal(ws.preview.overrides.ws_key_ids[0], id);
  ws.form.querySelectorAll("button").find((el) => el.textContent === "恢复整组继承").listeners.click();
  assert.equal(ws.preview.overrides.ws_key_ids, null);
  assert.match(ws.review.textContent, /API Key 范围.*全部符合条件/);
  assert.match(ws.review.textContent, /扩大接入范围/);
});

test("a mismatched save response never clears edits and verification cannot submit after a session change", async () => {
  const data = runtimeFixture();
  const page = runtimePage(data, () => ({...data, revisions: {...data.revisions, limits: 3}}));
  page.input("limits", "global_concurrent", "40");
  page.preview("limits");
  await page.button("limits", "runtime-limits-confirm");
  const view = page.view("limits");
  assert.equal(view.draft.global_concurrent, "40");
  assert.equal(view.data.revisions.limits, 2);
  assert.match(view.form.querySelector(".form-message").textContent, /草稿已保留/);
  let finish;
  page.context.verify = () => new Promise((resolve) => { finish = resolve; });
  page.run("state.recently_verified = false; reauthenticate = verify;");
  page.preview("limits");
  const pending = page.button("limits", "runtime-limits-confirm");
  assert.equal(view.fields.disabled, true);
  page.run("identityGeneration++; state = null; resetGatewaySettings()");
  finish();
  await pending;
  assert.equal(page.calls.length, 1);
  assert.equal(page.node("gateway-runtime").childElementCount, 0);
});
