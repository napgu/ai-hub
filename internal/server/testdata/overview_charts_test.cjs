"use strict";

const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const script = name => readFileSync(path.join(__dirname, "../assets", name), "utf8");
const app = script("app.js");
const source = script("overview-charts.js") + "\n" + app.slice(0, app.lastIndexOf("\nstart().catch("));

// Pin a window crossing the US spring time change. Calendar boundaries must
// match the browser's usage filters, not a rolling multiple of 24 hours.
process.env.TZ = "America/New_York";
class Clock extends Date {
  constructor(...args) { super(...(args.length ? args : ["2026-03-13T14:00:00-04:00"])); }
}

class Node {
  constructor(tag = "div") {
    this.tagName = tag;
    this.dataset = {};
    this.style = {setProperty(name, value) { this[name] = value; }};
    this.attributes = {};
    this.classList = {toggle() {}};
    this.children = [];
    this.clientWidth = 420;
    this.offsetWidth = 200;
    this.listeners = {};
  }
  set innerHTML(value) { assert.fail("chart metadata must not become markup"); }
  set textContent(value) { this.children = [String(value)]; }
  get textContent() { return this.children.map(item => item.textContent ?? item).join(""); }
  get firstElementChild() { return this.children.find(item => item instanceof Node); }
  append(...nodes) {
    nodes.forEach(item => { if (item instanceof Node) item.parentElement = this; });
    this.children.push(...nodes);
  }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  replaceWith(node) {
    const siblings = this.parentElement.children;
    siblings[siblings.indexOf(this)] = node;
    node.parentElement = this.parentElement;
  }
  remove() { this.parentElement.children = this.parentElement.children.filter(child => child !== this); }
  querySelector(tag) { return this.children.find(child => child.tagName === tag); }
  setAttribute(name, value) {
    assert.doesNotMatch(String(value), /NaN|Infinity/);
    this.attributes[name] = value;
  }
  addEventListener(name, handler) { this.listeners[name] = handler; }
}

function sample(overrides = {}) {
  return {requests: 0, tokens: 0, input_tokens: 0, output_tokens: 0, charged_usd: "0", ...overrides};
}

function breakdown(model = "example", requests = 1) {
  const total = sample({requests, tokens: requests * 8, charged_usd: "0.000000000001"});
  return {total, models: [{...total, model}]};
}

function fixture(trend, models = () => breakdown()) {
  const nodes = new Map();
  const byId = id => {
    if (!nodes.has(id)) nodes.set(id, new Node());
    return nodes.get(id);
  };
  byId("donut").append(byId("lake-wheel"), byId("lake-slices"));
  byId("lake-days").value = "7";
  byId("lake-measure").value = "requests";
  const series = ["tokens", "requests", "charged_usd"].map(name => {
    const node = new Node("button");
    node.dataset.series = name;
    return node;
  });
  const calls = [], records = [];
  const context = vm.createContext({
    Date: Clock, URLSearchParams, location: {pathname: "/"},
    document: {getElementById: byId, createElement: tag => new Node(tag),
      createElementNS: (_, tag) => new Node(tag), querySelectorAll: selector => selector === "[data-series]" ? series : []},
    lakeIcon: () => new Node("svg"),
    request: async url => {
      const call = new URL(url, "https://example.test");
      calls.push(call);
      assert.equal(call.searchParams.get("scope"), "self");
      assert.equal(call.searchParams.has("user_id"), false);
      if (call.pathname === "/admin/usage/trend") return trend();
      assert.equal(call.pathname, "/admin/usage/models");
      return models(call);
    },
    drill: (user, period, model) => records.push([user, period.from, period.until, model]),
  });
  vm.runInContext(source, context);
  vm.runInContext("api = request; openUsageRecords = drill; runButton = (_, action) => action()", context);
  return {api: context.overviewCharts, byId, calls, records, series, location: context.location};
}

test("overview uses personal calendar days, preserves exact cost and drills into the applied range", async () => {
  const daily = Array.from({length: 30}, () => sample());
  daily[29] = sample({requests: 25000, input_tokens: 130, output_tokens: 70, tokens: 200, charged_usd: "2.511100000001"});
  const name = 'test<img src=x>';
  const {api, byId, calls, records, series} = fixture(() => ({daily}), () => breakdown(name));
  await api.load(() => true);
  const days = calls[0].searchParams.getAll("boundary");
  assert.equal(days.length, 31);
  assert.equal(days.at(-1), "2026-03-14T04:00:00.000Z");
  assert.equal(days.at(-8), "2026-03-07T05:00:00.000Z");
  assert.equal(calls[1].searchParams.get("from"), days.at(-8));
  assert.equal(calls[1].searchParams.get("until"), days.at(-1));
  api.balance({account: {cash_balance_usd: "123.000000000001"}});
  const stats = byId("lake-stats");
  assert.match(stats.textContent, /≈123.00Guga/);
  assert.match(stats.textContent, /25,000较昨日新增/);
  assert.equal(stats.children[3].querySelector("strong").attributes.title, "US$2.511100000001");
  stats.children[1].listeners.click({button: 0, preventDefault() {}});
  assert.deepEqual(records[0], [null, "2026-03-13", "2026-03-13", undefined]);
  assert.match(byId("lake-slices").textContent, /test<img src=x>/);
  byId("lake-slices").firstElementChild.listeners.click();
  assert.deepEqual(records[1], [null, "2026-03-07", "2026-03-13", name]);
  series[2].listeners.click();
  byId("lake-graph").onkeydown({key: "ArrowRight", preventDefault() {}});
  assert.match(byId("lake-graph").textContent, /US\$2\.511100000001/);
  byId("lake-days").value = "30";
  byId("lake-days").listeners.change();
  assert.equal(calls.length, 3);
  assert.equal(calls[2].searchParams.get("from"), days[0]);
});

test("empty windows have finite coordinates and do not represent a failed read as zero usage", async () => {
  const {api, byId, series} = fixture(() => ({daily: Array.from({length: 30}, () => sample())}),
    () => ({total: sample(), models: []}));
  await api.load(() => true);
  for (const control of series) control.listeners.click();
  assert.match(byId("donut").textContent, /没有请求/);
  assert.match(byId("lake-stats").textContent, /今日请求0较昨日持平/);
  const failed = fixture(() => ({daily: []}), () => { throw Object.assign(new Error("denied"), {status: 403}); });
  await failed.api.load(() => true);
  assert.match(failed.byId("lake-graph").textContent, /加载失败/);
  assert.match(failed.byId("donut").textContent, /加载失败/);
  assert.doesNotMatch(failed.byId("lake-stats").textContent, /持平/);
});

test("the full model total includes exact small charges beyond the server's row limit", async () => {
  const summary = breakdown("first");
  summary.truncated = true;
  summary.total.charged_usd = "0.000000000003";
  const {api, byId} = fixture(() => ({daily: []}), () => summary);
  await api.load(() => true);
  const metric = byId("lake-measure");
  metric.value = "charged_usd";
  metric.listeners.change();
  const rows = byId("lake-slices");
  assert.equal(rows.textContent, "first33.3%其他模型66.7%");
  assert.match(rows.children[1].attributes.title, /US\$0\.000000000002/);
  assert.equal(rows.children[1].attributes["aria-disabled"], "true");
});

test("a late response cannot replace a newer range or repopulate an old account", async () => {
  let resolve, count = 0;
  const {api, byId, calls, location} = fixture(() => ({daily: []}), () =>
    ++count === 2 ? breakdown("new") : new Promise(done => { resolve = done; }));
  const older = api.load(() => true);
  byId("lake-days").value = "14";
  byId("lake-days").listeners.change();
  resolve(breakdown("old"));
  await older;
  assert.match(byId("lake-slices").textContent, /^new/);
  const pending = api.load(() => true);
  api.reset();
  resolve(breakdown("stale"));
  await pending;
  assert.equal(byId("lake-slices").textContent, "");
  assert.equal(byId("lake-stats").textContent, "");
  assert.equal(byId("lake-days").value, "7");
  location.pathname = "/manage";
  const before = calls.length;
  await api.load(() => true);
  assert.equal(calls.length, before);
});
