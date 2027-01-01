"use strict";
const {keyChannels} = require("./dashboard-assets.cjs");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const test = require("node:test");
const source = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
class Element {
  constructor(tag = "div") {
    this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this.value = ""; this.className = "";
    this.classList = {add: (name) => { this.className += " " + name; }, toggle: () => {}};
  }
  set textContent(text) { this.text = text; this.children = []; }
  get textContent() { return (this.text || "") + this.children.map((child) => child.textContent).join(" "); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.text = ""; this.children = children; }
  setAttribute(name, value) { this.attributes[name] = value; if (name === "value") this.value = value; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  dispatchEvent(event) { return this.listeners[event.type]?.(event); }
}
function dashboard() {
  const nodes = new Map();
  const node = (id) => { if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id); };
  const context = vm.createContext({document: {getElementById: node, createElement: (tag) => new Element(tag)}, Event: class {constructor(type) { this.type = type; }}});
  vm.runInContext(app, context);
  const run = (code) => vm.runInContext(code, context);
  run('state = {user: {id: "self", role: "owner"}}');
  return {run, node, context, values: (id = "picker") => JSON.parse(run(`JSON.stringify(byId("${id}").modelPicker.values())`))};
}
const candidates = [{id: "opaque-one", group: "GPT"}, {id: "opaque-two", group: "GPT"}, {id: "different-id", group: "Gemini"}, {id: "final-id", group: "Claude"}];
function descendants(node) { return node.children.flatMap((child) => [child, ...descendants(child)]); }
const find = (node, label) => descendants(node).find((child) => child.attributes["aria-label"] === label);
const change = (node, checked) => { node.checked = checked; node.listeners.change(); };

test("brand groups come from catalog metadata; full and partial states use explicit model IDs", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('renderModelPicker(byId("picker"), candidates, {selected: ["opaque-one"]})');
  const host = ui.node("picker"), gpt = find(host, "全选 GPT 模型"), all = find(host, "全选当前目录模型");
  assert.equal(gpt.indeterminate, true); assert.equal(all.indeterminate, true);
  assert.equal(gpt.attributes["aria-checked"], "mixed");
  change(gpt, true); assert.deepEqual(ui.values(), ["opaque-one", "opaque-two"]);
  assert.equal(gpt.checked, true); assert.equal(gpt.indeterminate, false); assert.equal(all.indeterminate, true);
  change(all, true); assert.deepEqual(ui.values(), candidates.map((item) => item.id));
  candidates.push({id: "future-model", group: "GPT"});
  assert.equal(ui.values().includes("future-model"), false, "all means the saved candidate set"); candidates.pop();
  descendants(host).find((child) => child.textContent === "清空").listeners.click();
  assert.deepEqual(ui.values(), []); assert.throws(() => ui.run('selectedPickerModels("picker")'), /至少选择一个/);
});

test("family scopes cover a brand including later models and never shrink silently", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('renderModelPicker(byId("picker"), candidates, {families: true, selected: ["family:gpt", "opaque-one", "final-id", "family:unknown"]})');
  const host = ui.node("picker");
  const gptFamily = find(host, "GPT 全系"), claudeFamily = find(host, "Claude 全系"), gpt = find(host, "全选 GPT 模型");
  // Explicit IDs covered by a family are not submitted twice; unknown tokens are dropped.
  assert.deepEqual(ui.values(), ["family:gpt", "final-id"]);
  assert.equal(gptFamily.checked, true); assert.equal(claudeFamily.checked, false);
  const opaqueTwo = descendants(host).find((node) => node.value === "opaque-two");
  assert.equal(opaqueTwo.checked, true); assert.equal(opaqueTwo.disabled, true); assert.equal(gpt.disabled, true);
  assert.match(descendants(host).find((node) => node.className === "model-picker-count").textContent, /已选 3 \/ 4 · GPT 全系/);
  change(claudeFamily, true);
  assert.deepEqual(ui.values(), ["family:gpt", "family:claude"]);
  change(gptFamily, false);
  assert.deepEqual(ui.values(), ["family:claude", "opaque-one", "opaque-two"], "leaving a family keeps today's models");
  assert.equal(opaqueTwo.disabled, false);
  descendants(host).find((child) => child.textContent === "清空").listeners.click();
  assert.deepEqual(ui.values(), []);
  ui.run('byId("picker").modelPicker.set(["family:gemini", "opaque-one"])');
  assert.deepEqual(ui.values(), ["family:gemini", "opaque-one"]);
  assert.deepEqual(JSON.parse(ui.run('JSON.stringify(selectedPickerModels("picker"))')), ["family:gemini", "opaque-one"]);
});

test("family scopes are offered only to billing pickers", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('renderModelPicker(byId("picker"), candidates, {selected: ["family:gpt", "opaque-one"]})');
  assert.equal(find(ui.node("picker"), "GPT 全系"), undefined);
  assert.deepEqual(ui.values(), ["opaque-one"]);
  ui.run('renderModelPicker(byId("single"), candidates, {single: true, families: true})');
  assert.equal(find(ui.node("single"), "GPT 全系"), undefined);
});

test("scope text names families first and hides the models they cover", () => {
  const ui = dashboard();
  assert.equal(ui.run('billingModelText(["claude-a", "family:claude", "family:gpt", "gpt-a", "gemini-x"])'), "GPT 全系、Claude 全系、gemini-x");
  assert.equal(ui.run('billingModelText(["gpt-a", "claude-b"])'), "gpt-a、claude-b");
  assert.equal(ui.run('billingModelText([])'), "");
  assert.equal(ui.run('modelFamilyGroup("gemini-4-argon-high") + modelFamilyGroup("o9") + modelFamilyGroup("codex-auto-review")'), "GeminiGPT");
});

test("new group scopes default to every family; other defaults stay explicit", async () => {
  const ui = dashboard();
  ui.context.request = async () => ({models: candidates}); ui.run('api = request');
  await ui.run('loadFormModelPicker("group", "manageable", undefined, {defaultAll: true, families: true})');
  assert.deepEqual(ui.values("group"), ["family:gpt", "family:gemini", "family:claude"]);
  await ui.run('loadFormModelPicker("plain", "manageable", undefined, {defaultAll: true})');
  assert.deepEqual(ui.values("plain"), candidates.map((item) => item.id));
});

test("search preserves selections and single mode cannot accumulate selections", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('renderModelPicker(byId("picker"), candidates, {single: true, selected: ["opaque-one", "opaque-two"]})');
  assert.deepEqual(ui.values(), ["opaque-one"]);
  const host = ui.node("picker");
  assert.equal(find(host, "全选 GPT 模型"), undefined);
  change(descendants(host).find((node) => node.value === "different-id"), true);
  assert.deepEqual(ui.values(), ["different-id"]);
  ui.run('byId("picker").modelPicker.filter("opaque")');
  assert.deepEqual(ui.values(), ["different-id"]);
  assert.match(host.textContent, /其中 1 项已隐藏/);
  assert.equal(descendants(host).find((node) => node.textContent === "清除选择").disabled, true);
  assert.equal(descendants(host).find((node) => node.className === "model-picker-family-group" && descendants(node).some((child) => child.dataset.brand === "Gemini")).hidden, true);
  ui.run('byId("picker").modelPicker.filter("")');
  assert.equal(descendants(host).find((node) => node.className === "model-picker-family-group" && descendants(node).some((child) => child.dataset.brand === "Gemini")).hidden, false);
});

test("filtered toolbar, group toggles and clear keep unmatched models unchanged", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  const changes = [];
  ui.context.onChange = (ids) => changes.push([...ids]);
  ui.run('renderModelPicker(byId("picker"), candidates, {selected: ["opaque-two", "different-id"], onChange})');
  const host = ui.node("picker");
  const all = find(host, "全选当前目录模型"), gpt = find(host, "全选 GPT 模型");
  const clear = descendants(host).find((node) => node.textContent === "清空");
  host.modelPicker.filter(" ONE ");
  assert.equal(changes.length, 0);
  assert.equal(find(host, "全选匹配的 1 项"), all);
  assert.equal(find(host, "全选 GPT 匹配的 1 项"), gpt);
  assert.equal(all.indeterminate, false);
  assert.equal(gpt.checked, false);
  assert.equal(clear.disabled, true);
  assert.match(host.textContent, /其中 2 项已隐藏/);
  change(all, true);
  assert.equal(gpt.checked, true);
  assert.deepEqual(changes.at(-1), ["opaque-two", "different-id", "opaque-one"]);
  change(gpt, false);
  assert.deepEqual(ui.values(), ["opaque-two", "different-id"]);
  host.modelPicker.filter("-id");
  assert.equal(all.indeterminate, true);
  assert.equal(all.attributes["aria-checked"], "mixed");
  assert.match(host.textContent, /其中 1 项已隐藏/);
  change(all, true);
  assert.deepEqual(ui.values(), ["opaque-two", "different-id", "final-id"]);
  assert.equal(clear.textContent, "清空匹配项");
  clear.listeners.click();
  assert.deepEqual(ui.values(), ["opaque-two"]);
  host.modelPicker.filter("");
  assert.equal(all.attributes["aria-label"], "全选当前目录模型");
  assert.equal(gpt.indeterminate, true);
  assert.equal(clear.disabled, false);
  assert.doesNotMatch(host.textContent, /已隐藏/);
  assert.equal(changes.length, 4);
});

test("a search cannot change family scope or select pending or absent matches", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('modelsPendingPricing.push("gemini-future")');
  ui.run('renderModelPicker(byId("picker"), candidates, {families: true, selected: ["family:gpt", "final-id"]})');
  const host = ui.node("picker");
  const all = find(host, "全选当前目录模型"), family = find(host, "GPT 全系");
  const clear = descendants(host).find((node) => node.textContent === "清空");
  host.modelPicker.filter("opaque");
  assert.equal(family.disabled, true);
  assert.equal(family.checked, true);
  assert.equal(all.disabled, true);
  assert.equal(all.checked, true);
  assert.equal(clear.disabled, true);
  host.modelPicker.filter("t"); // Both GPT models, plus the editable Gemini model.
  assert.equal(all.attributes["aria-label"], "全选匹配的 1 项");
  change(all, true);
  assert.deepEqual(ui.values(), ["family:gpt", "final-id", "different-id"]);
  change(all, false);
  assert.deepEqual(ui.values(), ["family:gpt", "final-id"]);
  host.modelPicker.filter("gemini-future");
  assert.equal(all.disabled, true);
  assert.match(host.textContent, /匹配的模型均待定价/);
  host.modelPicker.filter("does-not-exist");
  assert.equal(all.disabled, true);
  assert.equal(clear.disabled, true);
  assert.match(host.textContent, /没有匹配的模型/);
  host.modelPicker.filter("");
  assert.equal(family.disabled, false);
  assert.deepEqual(ui.values(), ["family:gpt", "final-id"]);
});

test("late catalog response after replacing a form or identity cannot overwrite the current selection", async () => {
  const ui = dashboard(); let resolve;
  ui.context.request = () => new Promise((done) => { resolve = done; });
  ui.run('api = request');
  const pending = ui.run('loadFormModelPicker("picker", "manageable")');
  ui.run('identityGeneration++; state.user.id = "next-user"');
  resolve({models: candidates}); await pending;
  assert.equal(ui.node("picker").modelPicker, null);
  ui.context.request = async () => ({models: candidates}); ui.run('api = request');
  await ui.run('loadFormModelPicker("picker", "manageable", ["final-id"])');
  assert.deepEqual(ui.values(), ["final-id"]);
});

test("same-period subscriptions remain independent; expired and stopped records are hidden", () => {
  const ui = dashboard();
  ui.context.detail = {subscriptions: [
    {id: "one", name: "First", tier: "day", enabled: true, expires_at: "2099-01-01", charge_enabled: false},
    {id: "two", name: "Second", tier: "day", enabled: true, expires_at: "2099-01-01"},
    {id: "old", enabled: true, expires_at: "2000-01-01"}, {id: "stopped", enabled: false},
  ]};
  assert.equal(ui.run('billingSubscriptions(detail).filter(billingSubscriptionEnabled).length'), 2);
  assert.equal(ui.run('billingSubscription(detail, "two").name'), "Second");
  assert.equal(ui.run('billingSubscription(detail, "day")'), null);
});

test("custom cycles validate integer days and renewal uses the purchased plan length", () => {
  const ui = dashboard();
  ui.context.form = {elements: {tier: {value: "custom"}, period_days: {value: "3650"}}};
  assert.equal(ui.run('billingFormPeriodDays(form)'), 3650);
  for (const invalid of ["0", "3651", "1.5", "1e2", "-1"]) {
    ui.context.form.elements.period_days.value = invalid;
    assert.throws(() => ui.run('billingFormPeriodDays(form)'), /1–3650/);
  }
  assert.equal(ui.run('billingRenewalExpiry({expires_at: "2099-01-01T00:00:00Z"}, {tier: "custom", period_days: 10}, 2)'), "2099-01-21T00:00:00.000Z");
});

async function loadKeyChannel(ui, key = null) {
  ui.context.channels = keyChannels;
  ui.context.key = key;
  await ui.run('api = async () => channels; loadKeyChannelPicker("key-channel", key)');
}

test("API Key channel defaults, explicit member opt-out and existing bindings are independent", async () => {
  const ui = dashboard();
  const payload = () => JSON.parse(ui.run('JSON.stringify(keyChannelPayload("key-channel"))'));
  assert.throws(payload, /选择渠道/);
  await loadKeyChannel(ui);
  assert.deepEqual(payload(), {channel_id: "standard", allow_member_channel: true});
  const picker = ui.node("key-channel").keyChannel;
  for (const radio of picker.radios) radio.checked = radio.value === "light";
  picker.radios.find((radio) => radio.checked).listeners.change();
  picker.member.checked = false;
  assert.deepEqual(payload(), {channel_id: "light", allow_member_channel: false});
  assert.match(ui.node("key-channel").textContent, /0\.75×/);
  assert.doesNotMatch(ui.node("key-channel").textContent, /claude-opus/);
  await loadKeyChannel(ui, payload());
  assert.deepEqual(payload(), {channel_id: "light", allow_member_channel: false});
  ui.node("key-channel").keyChannel.radios.find((radio) => radio.checked).value = "unknown";
  assert.throws(payload, /选择渠道/);
  await loadKeyChannel(ui);
  assert.deepEqual(payload(), {channel_id: "standard", allow_member_channel: true});
  ui.run('identityGeneration++; state.user.id = "replacement"');
  assert.throws(payload, /选择渠道/);
});

test("a revoked or missing channel requires an explicit new choice and preserves the member switch", async () => {
  for (const key of [{channel_id: "private"}, {channel_id: "standard", channel_revoked: true}]) {
    const ui = dashboard();
    await loadKeyChannel(ui, {...key, allow_member_channel: false});
    const host = ui.node("key-channel");
    assert.match(host.textContent, /请重新选择渠道/);
    assert.throws(() => ui.run('keyChannelPayload("key-channel")'), /选择渠道/);
    change(host.keyChannel.radios[0], true);
    assert.doesNotMatch(host.textContent, /请重新选择渠道/);
    assert.deepEqual(JSON.parse(ui.run('JSON.stringify(keyChannelPayload("key-channel"))')),
      {channel_id: "light", allow_member_channel: false});
  }
});

test("personal rates compare exact decimals and never reopen a family", () => {
  const ui = dashboard();
  const rate = (actual, base, opened = true) => {
    ui.context.row = {family: {id: "gpt", group: "GPT", enabled: true, multiplier: actual, public_multiplier: base}, models: opened ? ["gpt-example"] : []};
    return ui.run("channelFamilyRate(row)");
  };
  const down = rate("0.8", "1.5");
  assert.equal(down.dataset.change, "lower");
  assert.match(down.textContent, /公共倍率 1\.5× 你的倍率 0\.8×/);
  assert.equal(down.children.find((child) => child.tagName === "del").textContent, "1.5×");
  assert.equal(rate("100000000000000001.000000000001", "100000000000000001").dataset.change, "higher");
  for (const value of [rate("1.00", "1"), rate("1")]) {
    assert.doesNotMatch(value.textContent, /公共倍率/);
    assert.equal(value.dataset.change, undefined);
  }
  assert.match(rate("0.8", "1", false).textContent, /未开放/);
  assert.doesNotMatch(rate("0.8", "1", false).textContent, /×/);
});

test("a late channel catalog cannot restore the previous user's personal rates", async () => {
  const ui = dashboard();
  ui.run('let finishChannels; api = () => new Promise(resolve => {finishChannels = resolve})');
  const previous = ui.run("loadMyChannels()");
  await ui.run('identityGeneration++; state.user.id = "replacement"; api = async () => ({channels: [{name:"公共列表", id:"x"}]}); loadMyChannels()');
  ui.run('finishChannels({channels: [{name:"原身份专线", id:"y", visibility:"selected"}]})');
  await previous;
  assert.match(ui.node("my-channels").textContent, /公共列表/);
  assert.doesNotMatch(ui.node("my-channels").textContent, /原身份专线/);
});

test("a failed channel read never falls back to a hidden default or an old choice", async () => {
  const ui = dashboard();
  await loadKeyChannel(ui);
  await ui.run('api = async () => ({channels: []}); loadKeyChannelPicker("key-channel")');
  assert.match(ui.node("key-channel").textContent, /重新加载渠道/);
  assert.throws(() => ui.run('keyChannelPayload("key-channel")'), /选择渠道/);
});

test("restricted API Key creation rejects empty selections before any write", async () => {
  const ui = dashboard(); let writes = 0;
  await loadKeyChannel(ui);
  ui.context.form = {elements: {model_scope: {value: "restricted"}}};
  ui.context.FormData = class { *[Symbol.iterator]() { yield ["name", "limited"]; yield ["expires_days", "90"]; } };
  ui.context.request = async () => { writes++; return {}; };
  ui.run('api = request; sensitiveAction = async (action) => action()');
  await assert.rejects(ui.run('createKey({currentTarget: form})'), /至少选择一个/);
  assert.equal(writes, 0);
});

test("late API Key creation cannot expose a key to a replacement identity", async () => {
  const ui = dashboard(); let resolve, shown = 0;
  await loadKeyChannel(ui);
  ui.context.form = {elements: {model_scope: {value: "unrestricted"}}};
  ui.context.FormData = class { *[Symbol.iterator]() { yield ["name", "unrestricted"]; yield ["expires_days", "90"]; } };
  ui.context.request = () => new Promise((done) => { resolve = done; });
  ui.context.secret = () => { shown++; };
  ui.run('api = request; sensitiveAction = async (action) => action(); showSecret = secret');
  const pending = ui.run('createKey({currentTarget: form})');
  ui.run('identityGeneration++; state.user.id = "replacement"');
  resolve({api_key: "synthetic-secret"}); await pending;
  assert.equal(shown, 0);
});

test("family scope stays above collapsed groups and group select-all appears inside the expanded group", () => {
  const ui = dashboard(); ui.context.candidates = candidates;
  ui.run('renderModelPicker(byId("picker"), candidates, {families: true, selected: ["family:gpt", "different-id"]})');
  const host = ui.node("picker");
  const wrappers = descendants(host).filter((node) => node.className === "model-picker-family-group");
  const groups = wrappers.map((wrapper) => wrapper.children.find((node) => node.className === "model-picker-brand"));
  assert.deepEqual(groups.map((group) => group.open), [false, false, false]);
  const gptWrapper = wrappers[0], gpt = groups[0];
  const family = gptWrapper.children[0], details = gptWrapper.children[1];
  const groupAll = find(details, "全选 GPT 模型");
  assert.equal(family.className, "model-picker-select-all model-picker-family");
  assert.equal(details.tagName, "details");
  assert.ok(groupAll, "group select-all stays inside the collapsed details element");
  assert.equal(details.open, false);
  assert.equal(groupAll.disabled, true, "a family selection disables the redundant model selection");
  assert.equal(find(host, "全选当前目录模型") !== undefined, true, "directory select-all stays in the toolbar");
  assert.equal(find(gptWrapper, "GPT 全系").checked, true);
  assert.match(gpt.children[0].textContent, /2 个/);
  gpt.open = true;
  change(family.children[0], false);
  assert.deepEqual(ui.values(), ["different-id", "opaque-one", "opaque-two"]);
  assert.equal(groupAll.disabled, false);
  assert.equal(groupAll.checked, true, "group state follows family selection");
  change(groupAll, false);
  assert.deepEqual(ui.values(), ["different-id"]);
  assert.equal(find(gptWrapper, "GPT 全系").checked, false, "family state follows model selection");
  change(family.children[0], true);
  assert.deepEqual(ui.values(), ["family:gpt", "different-id"]);
  assert.equal(groupAll.checked, true, "group state follows family selection");
  assert.equal(groupAll.disabled, true);
  assert.equal(gpt.open, true, "changing a scope does not collapse the group");
});

const repo = path.join(__dirname, "../../..");
const pricedModels = Object.keys(JSON.parse(fs.readFileSync(path.join(repo, "internal/config/data/pricing.json"), "utf8")).models)
  .filter((id) => id !== "codex-auto-review");
const group = (id) => id.startsWith("claude-") ? "Claude" : id.startsWith("gemini-") ? "Gemini" : "GPT";

test("display names use x.x versions and the catalog sorts newest first by tier", () => {
  const ui = dashboard();
  const name = (id) => ui.run(`modelDisplayName(${JSON.stringify(id)})`);
  assert.deepEqual(["claude-opus-5-6", "claude-sonnet-5-6"].map(name), ["Claude Opus 5.6", "Claude Sonnet 5.6"]);
  assert.deepEqual(["claude-opus-5-5", "claude-haiku-4-5-20251001", "gpt-6-astra", "gpt-6.2-sol", "gpt-5.4-mini", "gemini-3-flash", "gemini-4-neon-xhigh", "opaque-one"].map(name),
    ["Claude Opus 5.5", "Claude Haiku 4.5", "GPT-6.0 Astra", "GPT-6.2 Sol", "GPT-5.4 Mini", "Gemini 3.0 Flash", "Gemini 4.0 Neon XHigh", "opaque-one"]);
  ui.context.ids = pricedModels;
  const sorted = JSON.parse(ui.run("JSON.stringify([...ids].sort(compareModels))"));
  const byGroup = (brand) => sorted.filter((id) => group(id) === brand);
  assert.deepEqual(byGroup("GPT"), ["gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna",
    "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.4", "gpt-5.4-mini"]);
  assert.deepEqual(byGroup("Claude"), ["claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
    "claude-fable-5-2", "claude-fable-5-1", "claude-haiku-4-5-20251001"]);
  assert.deepEqual(byGroup("Gemini"), ["gemini-4-argon", "gemini-4-argon-high", "gemini-4-carbon", "gemini-4-carbon-high", "gemini-4-hydrogen-xhigh", "gemini-4-neon-xhigh",
    "gemini-3.8-flash-high", "gemini-3.8-flash-tiered", "gemini-3.7-flash", "gemini-3.6-flash-high",
    "gemini-3.5-flash-lite", "gemini-3.1-flash-lite", "gemini-3.1-pro-low", "gemini-3-flash", "gemini-pro-agent"]);
});

test("pickers hide unchosen snapshots and allow only priced Gemini models in the user's catalog", () => {
  const ui = dashboard();
  ui.run('modelsPendingPricing.push("gemini-future")');
  ui.context.catalog = pricedModels.map((id) => ({id, group: group(id)}));
  ui.run('renderModelPicker(byId("picker"), catalog, {})');
  const host = ui.node("picker");
  const choice = (id) => descendants(host).find((node) => node.dataset?.model === id);
  assert.equal(choice("claude-haiku-4-5-20251001"), undefined, "dated snapshot hidden");
  for (const id of ["gemini-4-carbon", "gemini-4-carbon-high", "gemini-4-hydrogen-xhigh", "gemini-4-neon-xhigh", "gemini-3.8-flash-tiered"]) {
    assert.equal(choice(id).children[0].disabled, false, id);
    assert.doesNotMatch(choice(id).textContent, /待定价/);
    change(choice(id).children[0], true);
    assert.ok(ui.values().includes(id), id);
  }
  const pending = choice("gemini-future");
  assert.ok(pending, "pending model listed");
  assert.match(pending.className, /model-picker-pending/);
  assert.match(pending.textContent, /gemini-future.*待定价/);
  assert.equal(pending.children[0].attributes.disabled, "");
  change(find(host, "全选 Gemini 模型"), true);
  assert.deepEqual(ui.values().sort(), pricedModels.filter((id) => group(id) === "Gemini").sort(), "select-all never picks pending models");
  ui.run('renderModelPicker(byId("picker"), catalog, {selected: ["claude-haiku-4-5-20251001"]})');
  assert.ok(choice("claude-haiku-4-5-20251001"), "a chosen snapshot stays visible so saving keeps it");
  assert.deepEqual(ui.values(), ["claude-haiku-4-5-20251001"]);
  ui.run('renderModelPicker(byId("picker"), [], {})');
  assert.equal(choice("gemini-4-neon-xhigh"), undefined, "unavailable models must not reappear as pending");
});

test("pending models are exactly unpriced models that CPA still excludes", () => {
  const ui = dashboard();
  const pending = JSON.parse(ui.run("JSON.stringify(modelsPendingPricing)"));
  const entrypoint = fs.readFileSync(path.join(repo, "deploy/codex-compat/plugin-entrypoint.sh"), "utf8");
  for (const id of pending) {
    assert.ok(entrypoint.includes(`- "${id}"`), `${id} is no longer excluded by CPA; remove it from modelsPendingPricing`);
    assert.equal(pricedModels.includes(id), false, `${id} now has a price; remove it from modelsPendingPricing`);
  }
});

test("member prices identify the winning source, share card expiry and preserve the default banner", async () => {
  const ui = dashboard();
  ui.context.previewChannel = {
    id: "public", name: "标准", is_default: true, revision: 5,
    model_ids: ["gpt-example", "claude-example", "gemini-example"],
    families: {
      gpt: {enabled: true, multiplier: "0.7", public_multiplier: "1.5",
        rate_card: {regular_multiplier: "0.8", multiplier: "0.7", applied: true, ends_at: "2099-01-01T00:00:00Z"}},
      claude: {enabled: true, multiplier: "0.5", public_multiplier: "1.5",
        rate_card: {regular_multiplier: "0.5", multiplier: "0.6", applied: false, ends_at: "2099-01-01T00:00:00Z"}},
      gemini: {enabled: true, multiplier: "1.2",
        rate_card: {regular_multiplier: "1.4", multiplier: "1.2", applied: true, ends_at: "2099-01-01T00:00:00Z"}},
    },
  };
  const card = ui.run("memberChannelSummary(previewChannel)");
  assert.match(card.textContent, /常规倍率 0\.8× 你的倍率 0\.7× 倍率卡/);
  assert.match(card.textContent, /你的倍率 0\.5× 个人倍率/);
  assert.match(card.textContent, /卡面 0\.6×/);
  assert.equal(descendants(card).filter((node) => node.className === "channel-card-expiry").length, 1);
  ui.run("adoptDefaultChannel(previewChannel); renderPromotionBanner()");
  assert.match(ui.node("promotion-banner").textContent, /倍率卡有效至 20/);
  assert.match(ui.node("promotion-banner").textContent, /Gemini 1\.2×/);
  assert.doesNotMatch(ui.node("promotion-banner").textContent, /12 折/);
  assert.match(ui.run("outstandingChannelCards({codes: 1, cards: 2, pending: 3, active: 4})"), /1 个可兑换码.*2 张待使用.*4 张权益生效中.*3 张待发放/);
});

test("Owner channel preview uses server prices and ignores a late response for a previous selection", async () => {
  const ui = dashboard();
  ui.context.location = {pathname: "/manage"};
  const reads = [];
  ui.context.request = (path) => new Promise((resolve) => {reads.push({path, resolve});});
  ui.run('api = request; let selectedMember = "alice"; billingChannelUserSearch = {selectedID: () => selectedMember}');
  const first = ui.run("renderBillingChannelPreview()");
  const next = ui.run('selectedMember = "bob"; renderBillingChannelPreview()');
  assert.deepEqual(reads.map((item) => item.path), ["/admin/billing/channels/preview/alice", "/admin/billing/channels/preview/bob"]);
  reads[1].resolve({channels: [{name: "乙渠道"}]}); await next;
  reads[0].resolve({channels: [{name: "甲渠道"}]}); await first;
  assert.match(ui.node("billing-channel-preview").textContent, /乙渠道/);
  assert.doesNotMatch(ui.node("billing-channel-preview").textContent, /甲渠道/);
});

test("card expiry refreshes prices from the server and keeps the Key picker selection", async () => {
  const ui = dashboard();
  const scheduled = new Map();
  let timerID = 0;
  ui.context.window = {
    clearTimeout: (id) => scheduled.delete(id),
    setTimeout: (callback, delay) => {scheduled.set(++timerID, {callback, delay}); return timerID;},
  };
  const normal = structuredClone(keyChannels);
  const standard = normal.channels.find((c) => c.is_default);
  standard.revision = 5;
  const discount = structuredClone(normal);
  const gpt = discount.channels.find((c) => c.is_default).families.gpt;
  gpt.multiplier = "0.7";
  gpt.rate_card = {applied: true, regular_multiplier: "1", multiplier: "0.7",
    ends_at: new Date(Date.now() + 120000).toISOString()};
  let currentPrices = discount;
  ui.context.request = async () => currentPrices;
  ui.run("api = request");
  await ui.run('loadKeyChannelPicker("key-channel")');
  const host = ui.node("key-channel");
  host.getClientRects = () => [{}];
  assert.match(host.textContent, /倍率卡有效至/);
  assert.match(ui.node("promotion-banner").textContent, /倍率卡有效至/);
  host.keyChannel.radios.forEach((radio) => {radio.checked = radio.value === "light";});
  host.keyChannel.member.checked = false;
  // When the lowest grant expires, another overlapping grant may remain.
  currentPrices = structuredClone(discount);
  const next = currentPrices.channels.find(c => c.is_default).families.gpt;
  next.multiplier = next.rate_card.multiplier = "0.8";
  next.rate_card.ends_at = new Date(Date.now() + 240000).toISOString();
  const expiry = scheduled.get(host.rateExpiryTimer);
  assert.ok(expiry.delay > 0 && expiry.delay < 121000);
  expiry.callback();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(host.textContent, /你的倍率 0\.8× 倍率卡/);
  assert.match(ui.node("promotion-banner").textContent, /GPT 0\.8×/);
  currentPrices = normal;
  const finalExpiry = scheduled.get(host.rateExpiryTimer);
  assert.ok(finalExpiry.delay > expiry.delay && finalExpiry.delay < 241000);
  finalExpiry.callback();
  await new Promise(resolve => setImmediate(resolve));
  assert.doesNotMatch(ui.node("promotion-banner").textContent, /倍率卡/);
  assert.doesNotMatch(host.textContent, /倍率卡有效至/);
  assert.deepEqual(JSON.parse(ui.run('JSON.stringify(keyChannelPayload("key-channel"))')),
    {channel_id: "light", allow_member_channel: false});
});
