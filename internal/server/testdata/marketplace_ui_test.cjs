"use strict";

const assert = require("node:assert/strict");
const {dashboardAsset} = require("./dashboard-assets.cjs");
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
  removeAttribute(key) { delete this.attributes[key]; }
  addEventListener(name, listener) { this.listeners[name] = listener; }
  matches(selector) { return selector.startsWith(".") ? this.classList.contains(selector.slice(1)) : this.tagName === selector; }
  querySelectorAll(selector) { return this.children.flatMap((child) => [...(child.matches(selector) ? [child] : []), ...child.querySelectorAll(selector)]); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  closest() { return null; }
  reset() {}
  showModal() { this.open = true; }
  close() { this.open = false; }
}

function dashboard(role = "member", marketplace = {enabled: true, max_accounts_per_user: 2, max_egress_servers_per_user: 1}) {
  const nodes = new Map(), root = new Element();
  const node = (id) => { if (!nodes.has(id)) { const value = new Element(); nodes.set(id, value); root.append(value); } return nodes.get(id); };
  const opened = [];
  let operationCount = 0;
  const context = vm.createContext({
    document: {getElementById: node, createElement: (tag) => new Element(tag), querySelectorAll: (selector) => root.querySelectorAll(selector)},
    location: {pathname: "/manage", hash: "#billing"}, URLSearchParams, URL, TextEncoder, DOMException, AbortController,
    window: {setTimeout: () => 0, clearTimeout: () => {}, open: (...args) => opened.push(args), confirm: () => true},
    crypto: {randomUUID: () => `op-${++operationCount}`},
  });
  const source = dashboardAsset("app.js");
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



const sellerPlan = {id: "s1", name: "Alice Pro", platform: false, seller_name: "Alice", description: "官方账号", price_usd: "2", tier: "day",
  period_days: 1, allowance_usd: "10", min_period_count: 1, active: true, version: 3, model_ids: ["gpt-test"],
  seller_user_id: "alice-id", seller_trusted: false,
  providers: [{provider: "codex", official: 2, third_party: 1}], third_party_api: true, own: false};
const platformPlan = {id: "p1", name: "平台月卡", platform: true, price_usd: "5", tier: "month", period_days: 31, allowance_usd: "50",
  min_period_count: 1, active: true, version: 1, model_ids: ["gpt-test"], providers: [], third_party_api: false, own: false};

test("the catalog merges marketplace plans by role", () => {
  const ui = dashboard("member");
  const merged = (platform, market, role) => JSON.parse(ui.run(`JSON.stringify(mergeMarketPlans(${JSON.stringify(platform)}, ${JSON.stringify(market)}, "${role}"))`));
  assert.deepEqual(merged([platformPlan], null, "member").map((plan) => plan.id), ["p1"]);
  assert.deepEqual(merged([platformPlan], [platformPlan, sellerPlan], "member").map((plan) => plan.id), ["p1", "s1"]);
  assert.deepEqual(merged([{...platformPlan, id: "p0", active: false}], [platformPlan, sellerPlan], "owner").map((plan) => plan.id), ["p0", "s1"]);
});

test("texts describe providers, review states and sales", () => {
  const ui = dashboard("member");
  assert.equal(ui.run(`marketPlanProviderText(${JSON.stringify(sellerPlan)})`), "供应商：Codex：官方账号 2、第三方 API 1");
  assert.equal(ui.run("marketPlanProviderText({providers: []})"), "供应商：当前没有可用账号");
  assert.equal(ui.run('sellerPlanStatusText({review_status: "draft"})'), "草稿");
  assert.equal(ui.run('sellerPlanStatusText({review_status: "pending"})'), "待审核");
  assert.equal(ui.run('sellerPlanStatusText({review_status: "approved", on_sale: true, active: true})'), "销售中");
  assert.equal(ui.run('sellerPlanStatusText({review_status: "approved", on_sale: false, active: false})'), "已通过 · 未上架");
  assert.equal(ui.run('sellerPlanStatusText({review_status: "approved", admin_suspended: true})'), "已被 Owner 下架");
  assert.equal(ui.run('marketSalesSummaryText({count: 0})'), "还没有成交记录。");
  assert.equal(ui.run('marketSalesSummaryText({count: 2, buyers: 1, gross_usd: "4", commission_usd: "0.4", net_usd: "3.6"})'),
    "共 2 笔 · 1 位买家 · 成交 Guga\u00a04.00 · 抽成 Guga\u00a00.40 · 到账 Guga\u00a03.60");
  assert.equal(ui.run('formatCommissionRate("0.125")'), "12.5%");
});

test("members load the marketplace and see seller plans with their warnings", async () => {
  const ui = dashboard("member");
  ui.responses.push({plans: [platformPlan]}, {plans: [platformPlan, sellerPlan, {...sellerPlan, id: "s2", own: true, third_party_api: false}]});
  await ui.run("loadBillingPlans()");
  assert.deepEqual(ui.calls.map((call) => call.path), ["/admin/billing/plans", "/admin/market/plans"]);
  const host = ui.node("billing-plans");
  assert.equal(host.children.length, 3);
  const text = host.textContent;
  assert.match(text, /卖家：Alice/);
  assert.match(text, /含第三方 API 供应商/);
  assert.match(text, /这是你发布的套餐/);
  assert.match(text, /只显示买家编号，看不到你的名称/);
  const buyButtons = host.querySelectorAll("button").filter((button) => button.dataset.billingBuy);
  assert.deepEqual(buyButtons.map((button) => button.dataset.billingBuy), ["p1", "s1"]);
  // With the marketplace off the platform list stays the catalog.
  const off = dashboard("member", {enabled: false});
  off.responses.push({plans: [platformPlan]});
  await off.run("loadBillingPlans()");
  assert.deepEqual(off.calls.map((call) => call.path), ["/admin/billing/plans"]);
});

test("a third-party plan needs the buyer's consent", async () => {
  const ui = dashboard("member");
  const form = ui.node("billing-purchase-form");
  form.elements = {confirmed: {checked: true}, acknowledge_third_party: {checked: false}, period_count: {value: "1"}, quantity: {value: "2"}};
  ui.run(`billingPurchaseDraft = {kind: "purchase", plan: ${JSON.stringify(sellerPlan)}, userID: "member-id", generation: identityGeneration, thirdParty: true};`);
  ui.run('billingDetail = {user: {id: "member-id"}}; billingDetailLoading = false;');
  await assert.rejects(ui.run("submitBillingPurchase()"), /第三方 API 供应商/);
  form.elements.acknowledge_third_party.checked = true;
  ui.run("refreshBillingPlanData = async () => true;");
  ui.responses.push({plan: sellerPlan, subscription: {id: "sub1"}, subscriptions: [{id: "sub1"}, {id: "sub2"}], total_usd: "4", balance_usd: "6"});
  await ui.run("submitBillingPurchase()");
  assert.equal(ui.calls[0].path, "/admin/billing/me/purchases");
  assert.equal(ui.calls[0].body.acknowledge_third_party, true);
  assert.equal(ui.calls[0].body.plan_id, "s1");
  assert.equal(ui.calls[0].body.quantity, 2);
});

const myPlans = {
  plans: [
    {...sellerPlan, id: "m1", name: "草稿", review_status: "draft", on_sale: false, active: true, admin_suspended: false, subscribers: 0},
    {...sellerPlan, id: "m2", name: "在售", review_status: "approved", on_sale: true, active: true, admin_suspended: false, subscribers: 2},
    {...sellerPlan, id: "m3", name: "被驳回", review_status: "rejected", review_note: "价格不清楚", on_sale: false, active: false, admin_suspended: false, subscribers: 0},
  ],
  scopes: {m2: {mode: "selected", revision: 1, accounts: [{id: "a000000000000001", provider: "codex", label: "主号", usable: true}]}},
  candidates: [{id: "a000000000000001", provider: "codex", label: "主号", usable: true}],
};
const mySalesResponse = {sales: [{id: 1, kind: "purchase", plan_name: "在售", buyer_number: 1, period_count: 1, gross_usd: "2",
  commission_rate: "0.2", commission_usd: "0.4", net_usd: "1.6", created_at: "2026-11-24T10:00:00Z"}],
  summary: {count: 1, buyers: 1, gross_usd: "2", commission_usd: "0.4", net_usd: "1.6"}, total: 1};
const soldUsage = {models: [{key: "gpt-test", label: "gpt-test", requests: 3, input_tokens: 10, output_tokens: 20, charged_usd: "5"}],
  accounts: [{key: "a000000000000001", label: "主号", provider: "codex", requests: 3, input_tokens: 10, output_tokens: 20, charged_usd: "5"}]};
const mySoldResponse = {buyer_names_visible: false, truncated: false, subscriptions: [
  {id: "sub-live", plan_id: "m2", plan_name: "在售", name: "在售", buyer_number: 1, status: "active", archived: false, enabled: true,
    period_days: 1, model_ids: ["gpt-test"], period_count: 3, current_period_number: 1, allowance_usd: "10", remaining_usd: "5",
    period_ends_at: "2026-11-25T10:00:00Z", expires_at: "2026-11-27T10:00:00Z", created_at: "2026-11-24T10:00:00Z",
    consumed_usd: "5", requests: 3, ...soldUsage},
  {id: "sub-done", plan_id: "m2", plan_name: "在售", name: "在售", buyer_number: 2, status: "exhausted", archived: true, enabled: true,
    period_days: 1, model_ids: ["gpt-test"], period_count: 1, current_period_number: 1, allowance_usd: "10", remaining_usd: "0",
    expires_at: "2026-11-25T10:00:00Z", created_at: "2026-11-24T09:00:00Z", consumed_usd: "10", requests: 6, models: [], accounts: []},
]};

test("members manage their plans and read anonymous sales", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.responses.push(myPlans, mySalesResponse, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  assert.deepEqual(ui.calls.map((call) => call.path), ["/admin/me/plans", "/admin/me/sales?limit=50", "/admin/me/sold-subscriptions"]);
  assert.match(ui.node("my-plans-summary").textContent, /已发布 3 \/ 3 个套餐 · 在售 1 个/);
  assert.equal(ui.node("seller-on-sale").textContent, "1 款");
  assert.equal(ui.node("seller-sold").textContent, "2 份");
  assert.equal(ui.node("seller-net").textContent, "Guga\u00a01.60");
  assert.equal(ui.node("my-plan-create").disabled, true);
  const cards = ui.node("my-plans-list").children;
  const labels = cards.map((card) => card.querySelectorAll("button").map((button) => button.textContent));
  assert.ok(labels[0].includes("提交审核"));
  assert.ok(!labels[1].includes("提交审核") && labels[1].includes("下架"));
  assert.ok(labels[2].includes("提交审核") && labels[2].includes("上架"));
  assert.match(cards[2].textContent, /驳回原因：价格不清楚/);
  assert.match(cards[1].textContent, /供应商：指定 1 个账号/);
  assert.match(ui.node("my-sales-body").textContent, /买家 #1/);
  assert.match(ui.node("my-sales-summary").textContent, /到账 Guga\u00a01\.60/);
  // The Owner never loads seller routes.
  const owner = dashboard("owner");
  await owner.run("loadMySellerPlans()");
  assert.equal(owner.calls.length, 0);
});

test("seller status filters only affect listed plans and reset with the account", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 4});
  const pending = {...myPlans.plans[0], id: "m4", name: "新日卡", review_status: "pending"};
  ui.responses.push({...myPlans, plans: [...myPlans.plans, pending]}, mySalesResponse, {...mySoldResponse, truncated: true});
  await ui.run("loadMySellerPlans()");
  ui.run('selectSellerPlanFilter("pending"); renderMySellerPlans()');
  assert.equal(ui.node("my-plans-list").children.length, 1);
  assert.match(ui.node("my-plans-list").textContent, /新日卡/);
  assert.equal(ui.node("my-plan-create").disabled, true);
  assert.equal(ui.node("seller-pending").textContent, "1 款待审核");
  assert.equal(ui.node("seller-on-sale").textContent, "1 款");
  assert.match(ui.node("seller-active").textContent, /仅统计最近 500 份/);
  ui.run("resetMySellerPlans()");
  assert.equal(ui.run("sellerPlanFilter"), "all");
  assert.equal(ui.node("seller-net").textContent, "");
  assert.equal(ui.node("seller-metrics").classList.contains("hidden"), true);
});

test("sales display buyer refunds, seller deductions and the resulting proceeds", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  const refund = {buyer_refund_usd: "1.60", seller_refund_usd: "1.80", actual_net_usd: "0.20"};
  const sales = {...mySalesResponse, summary: {...mySalesResponse.summary, ...refund},
    sales: [{...mySalesResponse.sales[0], ...refund, refunded_period_count: 1}]};
  ui.responses.push(myPlans, sales, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  assert.match(ui.node("my-sales-summary").textContent, /买家退款 Guga\u00a01\.60.*卖家扣回 Guga\u00a01\.80.*卖家实收 Guga\u00a00\.20/);
  assert.equal(ui.node("seller-net").textContent, "Guga\u00a00.20");
  assert.match(ui.node("my-sales-body").textContent, /买家 #1.*退 1 期 · Guga\u00a01\.60.*卖家扣回 Guga\u00a01\.80.*Guga\u00a00\.20/s);
});

test("mobile sales emphasize actual proceeds and only disclose buyer names with permission", async () => {
  const ui = dashboard();
  ui.run("navigationMedia = {matches: true}");
  const sale = {...mySalesResponse.sales[0], buyer_name: "Bob", refunded_period_count: 1,
    buyer_refund_usd: "1.60", seller_refund_usd: "1.20", actual_net_usd: "0.400000000001"};
  ui.responses.push(myPlans, {...mySalesResponse, sales: [sale], buyer_names_visible: false}, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  const body = ui.node("my-sales-body");
  const headline = body.querySelector("summary");
  assert.match(headline.textContent, /在售.*实收.*0\.400000000001/);
  assert.doesNotMatch(headline.textContent, /买家|抽成|退款/);
  assert.match(body.textContent, /买家 #1.*抽成.*20%.*退款.*1\.60.*卖家扣回.*1\.20/s);
  assert.doesNotMatch(body.textContent, /Bob/);
  ui.run("mySales.buyer_names_visible = true; renderMySales()");
  assert.match(body.textContent, /Bob（买家 #1）/);
  ui.run("resetMySellerPlans()");
  assert.equal(body.textContent, "");
});

test("sellers see sold subscriptions like the buyer, with used-up ones archived", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.responses.push(myPlans, mySalesResponse, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  const live = ui.node("my-sold-list").children;
  assert.equal(live.length, 1);
  assert.equal(live[0].dataset.subscriptionId, "sub-live");
  const text = live[0].textContent;
  assert.match(text, /买家 #1/);
  assert.match(text, /使用中/);
  assert.match(text, /本周期剩余额度/);
  assert.match(text, /US\$5\.00/);
  assert.doesNotMatch(text, /Guga/);
  assert.match(text, /第 1 \/ 3 期/);
  assert.match(text, /累计消耗 US\$5\.00 · 3 次请求/);
  assert.match(text, /gpt-test/);
  assert.match(text, /主号/);
  assert.equal(ui.node("my-sold-archive").classList.contains("hidden"), false);
  assert.match(ui.node("my-sold-archive-summary").textContent, /归档（1）/);
  const archived = ui.node("my-sold-archive-list").children;
  assert.equal(archived.length, 1);
  assert.match(archived[0].textContent, /买家 #2/);
  assert.match(archived[0].textContent, /已用完/);
  assert.match(ui.node("my-sold-summary").textContent, /使用中 1 个 · 已归档 1 个/);
  assert.match(ui.node("my-plans-buyer-visibility").textContent, /只看到买家编号/);
  assert.doesNotMatch(ui.node("my-sales-body").textContent, /Bob/);

  // With the Owner's permission the server sends names and the page shows them.
  const named = dashboard("member", {enabled: true, max_plans_per_user: 3, sellers_see_buyer_names: true});
  named.responses.push(myPlans, {...mySalesResponse, buyer_names_visible: true, sales: [{...mySalesResponse.sales[0], buyer_name: "Bob"}]},
    {...mySoldResponse, buyer_names_visible: true, subscriptions: mySoldResponse.subscriptions.map((item) => ({...item, buyer_name: "Bob"}))});
  await named.run("loadMySellerPlans()");
  assert.match(named.node("my-sales-body").textContent, /Bob（买家 #1）/);
  assert.match(named.node("my-sold-list").textContent, /Bob（买家 #1）/);
  assert.match(named.node("my-plans-buyer-visibility").textContent, /Owner 已允许/);

  // No sales yet: the archive stays hidden.
  const empty = dashboard("member", {enabled: true, max_plans_per_user: 3});
  empty.responses.push(myPlans, mySalesResponse, {buyer_names_visible: false, truncated: false, subscriptions: []});
  await empty.run("loadMySellerPlans()");
  assert.equal(empty.node("my-sold-archive").classList.contains("hidden"), true);
  assert.match(empty.node("my-sold-summary").textContent, /还没有人购买/);
});

test("seller plan edits compare with the seller catalog and never silently adopt a different version", async () => {
  const ui = dashboard("member");
  const form = ui.form("seller-plan-form", Object.fromEntries(["name", "description", "price_usd", "tier", "period_days", "allowance_usd",
    "purchase_limit", "active", "use_own_quota"].map((name) => [name, ""])));
  ui.node("seller-plan-models").modelPicker = {values: () => sellerPlan.model_ids};
  ui.context.original = {...sellerPlan, purchase_limit: 5};
  ui.run("loadFormModelPicker = () => {}; openSellerPlanEditor(original)");
  assert.equal(ui.run("hasUnsavedPlanEdits()"), false);
  form.elements.use_own_quota.checked = true;
  assert.equal(ui.run("hasUnsavedPlanEdits()"), true);
  form.elements.description.value = "本地套餐说明";
  const latest = {...sellerPlan, description: "服务端套餐说明", version: 4, purchase_limit: 7};
  ui.responses.push(Object.assign(new Error("changed"), {status: 409, code: "billing_plan_changed"}), {plans: [latest]});
  await ui.run("submitSellerPlan()");
  assert.deepEqual(ui.calls.map((call) => [call.method, call.path]), [["PUT", "/admin/me/plans/s1"], ["GET", "/admin/me/plans"]]);
  assert.equal("purchase_limit" in ui.calls[0].body, false);
  assert.equal(ui.node("seller-plan-dialog").open, true);
  assert.equal(ui.node("seller-plan-submit").disabled, true);
  assert.equal(ui.run("sellerPlanEdit.version"), 3);
  const panel = ui.node("seller-plan-conflict");
  assert.match(panel.textContent, /本地套餐说明.*服务端套餐说明/);
  await ui.run("submitSellerPlan()");
  assert.equal(ui.calls.length, 2);
  panel.querySelectorAll("button").at(-1).listeners.click();
  assert.equal(ui.run("sellerPlanEdit.version"), 4);
  assert.equal(form.elements.description.value, latest.description);
  assert.equal(ui.run("hasUnsavedPlanEdits()"), false);
  assert.equal(ui.calls.length, 2);
});

test("the seller editor defaults new plans on and restores each saved setting", () => {
  const ui = dashboard("member");
  ui.form("seller-plan-form", Object.fromEntries(["name", "description", "price_usd", "tier", "period_days", "allowance_usd",
    "purchase_limit", "active", "use_own_quota"].map(name => [name, ""])));
  ui.run("loadFormModelPicker = () => {}; openSellerPlanEditor({use_own_quota: false})");
  const checkbox = ui.node("seller-plan-form").elements.use_own_quota;
  assert.equal(checkbox.checked, false);
  ui.run("openSellerPlanEditor()");
  assert.equal(checkbox.checked, true);
  ui.run("openSellerPlanEditor({use_own_quota: true})");
  assert.equal(checkbox.checked, true);
});

test("the seller editor validates and keeps an unconfirmed operation for retry", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.responses.push(myPlans, mySalesResponse, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  const values = {use_own_quota: "", name: "新套餐", description: "说明", price_usd: "3", tier: "day", period_days: "1", allowance_usd: "20", purchase_limit: "10", active: "true"};
  ui.form("seller-plan-form", values);
  ui.node("seller-plan-models").modelPicker = {values: () => ["gpt-test"]};
  ui.node("seller-plan-form").elements.use_own_quota.checked = true;
  const payload = JSON.parse(ui.run('JSON.stringify(sellerPlanPayload(byId("seller-plan-form"), ["gpt-test"]))'));
  assert.deepEqual(payload, {name: "新套餐", description: "说明", price_usd: "3", tier: "day", period_days: 1, allowance_usd: "20",
    model_ids: ["gpt-test"], min_period_count: 1, purchase_limit: 10, use_own_quota: true, active: true});
  ui.node("seller-plan-form").elements.use_own_quota.checked = false;
  assert.equal(ui.run('sellerPlanPayload(byId("seller-plan-form"), ["gpt-test"]).use_own_quota'), false);
  assert.deepEqual(JSON.parse(ui.run('JSON.stringify(sellerPlanPayload(byId("seller-plan-form"), ["family:gpt"]))')).model_ids, ["family:gpt"]);
  ui.run('let pickerOptions; loadFormModelPicker = (_id, _scope, _selected, options) => { pickerOptions = options; };');
  ui.run(`openSellerPlanEditor(${JSON.stringify({...sellerPlan, price_usd: "10.000000000000", allowance_usd: "1.230000000000"})})`);
  assert.equal(ui.node("seller-plan-form").elements.price_usd.value, "10");
  assert.equal(ui.node("seller-plan-form").elements.allowance_usd.value, "1.23");
  assert.deepEqual(JSON.parse(ui.run("JSON.stringify(pickerOptions)")), {families: true}, "member plans enable family scopes");
  ui.run("sellerPlanEdit = null");
  ui.form("seller-plan-form", {...values, name: " "});
  assert.throws(() => ui.run('sellerPlanPayload(byId("seller-plan-form"), ["gpt-test"])'), /套餐名称/);
  ui.form("seller-plan-form", {...values, purchase_limit: "-3"});
  assert.throws(() => ui.run('sellerPlanPayload(byId("seller-plan-form"), ["gpt-test"])'), /限购数量/);
  ui.form("seller-plan-form", values);
  const lost = new Error("network"); lost.network = true;
  ui.responses.push(lost);
  await assert.rejects(ui.run("submitSellerPlan()"), /结果尚未确认/);
  const first = ui.calls.at(-1);
  assert.equal(first.path, "/admin/me/plans");
  assert.equal(first.method, "POST");
  ui.responses.push({id: "m4"}, myPlans, mySalesResponse, mySoldResponse);
  await ui.run("submitSellerPlan()");
  const retry = ui.calls.at(-4);
  assert.deepEqual(retry.body, first.body);
  assert.equal(ui.run("sellerPlanOperation"), null);
  assert.match(ui.node("my-plans-message").textContent, /草稿/);
});

async function sellerDashboard() {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 5});
  ui.responses.push(structuredClone(myPlans), mySalesResponse, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  ui.calls.length = 0;
  return ui;
}

test("lost listing blocks other writes and survives conflict until a successful read and explicit confirmation", async () => {
  const ui = await sellerDashboard();
  ui.responses.push(Object.assign(new Error("lost response"), {network: true}));
  await assert.rejects(ui.run("setMySellerPlanListing(mySellerPlans.plans[1], false)"), /结果尚未确认/);
  const first = ui.calls[0];
  assert.deepEqual(first, {method: "PUT", path: "/admin/me/plans/m2/listing", body: {version: 3, active: false, operation_id: "op-1"}});
  assert.match(ui.node("seller-plan-pending-summary").textContent, /下架「在售」/);
  assert.equal(ui.node("my-plan-create").disabled, true);
  for (const action of ["submitMySellerPlan", "deleteMySellerPlan", "resetMySellerPlanPurchases", "openSellerPlanEditor"]) {
    await ui.run(`${action}(mySellerPlans.plans[0])`);
  }
  ui.run("openBillingPlanScope(mySellerPlans.plans[1], true); finishSellerPlanCheck()");
  assert.equal(ui.run("billingPlanScopeEdit"), null);
  assert.equal(ui.calls.length, 1);
  ui.run("mySellerPlans.plans[1].version++");
  ui.responses.push(Object.assign(new Error("changed"), {code: "billing_plan_changed", status: 409}));
  await assert.rejects(ui.run("runSellerPlanOperation(sellerPlanOperation)"), /套餐版本已变化/);
  assert.deepEqual(ui.calls[1], first);
  ui.responses.push(new Error("offline"));
  await ui.run("checkSellerPlanOperation()");
  assert.equal(ui.node("seller-plan-finish").disabled, true);
  const latest = structuredClone(myPlans);
  Object.assign(latest.plans[1], {active: false, on_sale: false, version: 4});
  ui.responses.push(latest);
  await ui.run("checkSellerPlanOperation()");
  assert.match(ui.node("seller-plan-pending-check").textContent, /已选择下架/);
  ui.run("window.confirm = () => false; finishSellerPlanCheck()");
  assert.equal(ui.run("sellerPlanOperation.id"), first.body.operation_id);
  ui.run("window.confirm = () => true; finishSellerPlanCheck()");
  assert.equal(ui.run("sellerPlanOperation"), null);
  assert.equal(ui.node("my-plan-create").disabled, false);
  assert.deepEqual(ui.calls.slice(2).map(call => call.method), ["GET", "GET"]);
});

test("seller recovery shows changed quota settings and ignores an untouched purchase limit", () => {
  const ui = dashboard("member");
  ui.context.currentPlan = {...sellerPlan, use_own_quota: false, purchase_limit: 9};
  const result = ui.run(`sellerOperationSnapshot({planID: currentPlan.id, editor: true,
    body: JSON.stringify({...currentPlan, purchase_limit: undefined, use_own_quota: true})}, {plans: [currentPlan]})`);
  assert.match(result, /使用自己的额度.*提交：是，当前：否/);
  assert.doesNotMatch(result, /限购/);
});

test("writes without operation IDs allow checking only, never blind replay", async () => {
  for (const action of ["submitMySellerPlan", "resetMySellerPlanPurchases"]) {
    const ui = await sellerDashboard();
    ui.responses.push(Object.assign(new Error("timeout"), {status: 408}));
    await assert.rejects(ui.run(`${action}(mySellerPlans.plans[0])`), /结果尚未确认/);
    assert.equal(ui.node("seller-plan-retry").classList.contains("hidden"), true);
    await ui.run("runSellerPlanOperation(sellerPlanOperation)");
    assert.equal(ui.calls.length, 1);
    assert.equal("operation_id" in ui.calls[0].body, false);
    ui.responses.push(myPlans);
    await ui.run("checkSellerPlanOperation()");
    assert.equal(ui.node("seller-plan-finish").disabled, false);
    ui.run("finishSellerPlanCheck()");
    assert.equal(ui.run("sellerPlanOperation"), null);
  }
});

test("cancelling verification before a write releases the lock, but a previous uncertain write stays recoverable", async () => {
  const ui = await sellerDashboard();
  ui.run('reauthenticate = async () => { throw new Error("取消验证"); }');
  const verify = Object.assign(new Error("verify"), {code: "recent_identity_verification_required", status: 403});
  ui.responses.push(verify);
  await assert.rejects(ui.run("deleteMySellerPlan(mySellerPlans.plans[1])"), /取消验证/);
  assert.equal(ui.run("sellerPlanOperation"), null);
  ui.run("state.recently_verified = true");
  ui.responses.push(Object.assign(new Error("offline"), {network: true}), verify);
  await assert.rejects(ui.run("deleteMySellerPlan(mySellerPlans.plans[1])"), /结果尚未确认/);
  await assert.rejects(ui.run("runSellerPlanOperation(sellerPlanOperation)"), /结果尚未确认/);
  assert.deepEqual(ui.calls[2], ui.calls[1]);
  assert.equal(ui.node("seller-plan-retry").disabled, false);
  ui.run("state.recently_verified = true");
  let release;
  ui.responses.push(() => new Promise(resolve => { release = resolve; }));
  const sent = ui.run("runSellerPlanOperation(sellerPlanOperation)");
  await ui.run("runSellerPlanOperation(sellerPlanOperation)");
  assert.equal(ui.calls.length, 4);
  assert.deepEqual(ui.calls[3], ui.calls[1]);
  ui.run("identityGeneration++; state.user.id = 'other'; resetMySellerPlans()");
  release({id: "m2"});
  await sent;
  assert.equal(ui.calls.length, 4);
  assert.equal(ui.run("sellerPlanOperation"), null);
  assert.equal(ui.node("seller-plan-operation-id").textContent, "");
  assert.equal(ui.node("my-plans-message").textContent, "");
});

test("a successful seller write followed by a failed refresh cannot be replayed", async () => {
  const ui = await sellerDashboard();
  ui.responses.push({id: "m2"}, new Error("offline"), mySalesResponse, mySoldResponse);
  await ui.run("deleteMySellerPlan(mySellerPlans.plans[1])");
  assert.equal(ui.run("sellerPlanOperation"), null);
  assert.match(ui.node("my-plans-message").textContent, /已删除.*无需重复提交/);
});

test("listing, submission and usage call the seller routes", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.run("loadMySellerPlans = async () => {};");
  ui.responses.push({id: "m1"});
  await ui.run(`submitMySellerPlan(${JSON.stringify(myPlans.plans[0])})`);
  assert.deepEqual(ui.calls[0], {path: "/admin/me/plans/m1/submit", method: "POST", body: {version: 3}});
  ui.responses.push({id: "m2"});
  await ui.run(`setMySellerPlanListing(${JSON.stringify(myPlans.plans[1])}, false)`);
  assert.equal(ui.calls[1].path, "/admin/me/plans/m2/listing");
  assert.equal(ui.calls[1].body.active, false);
  assert.equal(ui.calls[1].body.version, 3);
  ui.responses.push({plan_id: "m2", subscribers: 2, consumed_usd: "5", accounts: [{account_id: "a000000000000001", label: "主号", provider: "codex", requests: 3, input_tokens: 10, output_tokens: 20, charged_usd: "5"}]});
  await ui.run(`showMySellerPlanUsage(${JSON.stringify(myPlans.plans[1])})`);
  assert.equal(ui.node("my-plan-usage").classList.contains("hidden"), false);
  assert.match(ui.node("my-plan-usage-body").textContent, /主号/);
  assert.doesNotMatch(ui.node("my-plan-usage-summary").textContent, /member-id/);
  ui.responses.push({plan_id: "m2", purchase_limit: 5, purchased_count: 0, purchases_remaining: 5});
  await ui.run(`resetMySellerPlanPurchases(${JSON.stringify(myPlans.plans[1])})`);
  assert.deepEqual(ui.calls[3], {path: "/admin/me/plans/m2/purchases/reset", method: "POST", body: {}});
  assert.match(ui.node("my-plans-message").textContent, /已购数量重设为 0/);
});

test("an automatically approved seller submission reports the approval", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.run("loadMySellerPlans = async () => {};");
  ui.responses.push({review_status: "approved"});
  await ui.run(`submitMySellerPlan(${JSON.stringify(myPlans.plans[0])})`);
  assert.match(ui.node("my-plans-message").textContent, /已自动通过/);
});

test("the seller edit receipt follows the server when trust changes during editing", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  ui.form("seller-plan-form", {name: "", description: "", price_usd: "", tier: "", period_days: "", allowance_usd: "",
    purchase_limit: "", active: "", use_own_quota: ""});
  ui.run("loadFormModelPicker = () => {}; loadMySellerPlans = async () => {};");
  ui.run(`openSellerPlanEditor(${JSON.stringify({...myPlans.plans[1], seller_trusted: true})})`);
  ui.node("seller-plan-models").modelPicker = {values: () => ["gpt-test"]};
  ui.node("seller-plan-form").elements.name.value = "新名称";
  ui.responses.push({...myPlans.plans[1], seller_trusted: false, review_status: "pending", on_sale: false});
  await ui.run("submitSellerPlan()");
  assert.match(ui.node("my-plans-message").textContent, /待审核/);
  assert.doesNotMatch(ui.node("my-plans-message").textContent, /自动通过/);
});

test("a seller sees each plan's purchased count and limit", async () => {
  const ui = dashboard("member", {enabled: true, max_plans_per_user: 3});
  const plans = structuredClone(myPlans);
  Object.assign(plans.plans[0], {purchase_limit: 4, purchased_count: 4, purchases_remaining: 0});
  ui.responses.push(plans, mySalesResponse, mySoldResponse);
  await ui.run("loadMySellerPlans()");
  const text = ui.node("my-plans-list").textContent;
  assert.match(text, /已购 4 \/ 限购 4 份/);
  assert.match(text, /已售罄/);
  assert.match(text, /已购 0 份 · 不限购/);
});

const reviews = {pending: [{...sellerPlan, id: "r1", review_status: "pending", submitted_at: "2026-11-24T09:00:00Z", subscribers: 0}],
  plans: [{...sellerPlan, id: "r1", review_status: "pending", subscribers: 0}, {...sellerPlan, id: "r2", review_status: "approved", on_sale: true, admin_suspended: false, subscribers: 4}]};
const allSales = {sales: [{...mySalesResponse.sales[0], seller_name: "Alice", buyer_name: "Bob"}], summary: mySalesResponse.summary, total: 1};

test("the Owner reviews plans, takes them down and reads every sale", async () => {
  const ui = dashboard("owner", {enabled: true, pending_reviews: 1});
  ui.run("renderMarketReviewBadge()");
  assert.equal(ui.node("market-review-badge").textContent, "1");
  ui.form("market-settings-form", {enabled: {}, commission_rate: {}, max_accounts_per_user: {}, max_plans_per_user: {}, max_egress_servers_per_user: {}, allow_member_suppliers: {}});
  ui.node("market-settings-form").elements = {enabled: {checked: false}, commission_rate: {value: ""}, max_accounts_per_user: {value: ""},
    max_plans_per_user: {value: ""}, max_egress_servers_per_user: {value: ""}, allow_member_suppliers: {checked: false}};
  ui.responses.push({enabled: true, commission_rate: "0.2", max_accounts_per_user: 4, max_plans_per_user: 2, max_egress_servers_per_user: 1,
    allow_member_suppliers: false, revision: 7}, reviews, allSales);
  await ui.run("loadMarketAdmin()");
  assert.deepEqual(ui.calls.map((call) => call.path), ["/admin/market/settings", "/admin/market/reviews", "/admin/market/sales?limit=50"]);
  assert.equal(ui.node("market-settings-form").elements.commission_rate.value, "0.2");
  assert.equal(ui.node("market-operations").classList.contains("hidden"), false);
  assert.match(ui.node("market-reviews-summary").textContent, /1 个套餐待审核/);
  assert.match(ui.node("market-sales-body").textContent, /Bob/);
  const sellerRows = ui.node("market-seller-plans-body").children;
  assert.equal(sellerRows.length, 2);
  const trustButtons = sellerRows.map((row) => row.querySelectorAll("button").find((button) => /信任成员/.test(button.textContent)));
  assert.equal(trustButtons.filter(Boolean).length, 1, "one trust switch is shown for each seller");
  assert.match(sellerRows[1].textContent, /同一卖家/);
  await assert.rejects(ui.run(`reviewMarketPlan(${JSON.stringify(reviews.pending[0])}, false, " ")`), /驳回时请填写原因/);
  ui.run("loadMarketAdmin = async () => {}; refreshState = async () => {};");
  ui.responses.push({id: "r1"});
  await ui.run(`reviewMarketPlan(${JSON.stringify(reviews.pending[0])}, true, "")`);
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/market/reviews/r1", method: "POST", body: {decision: "approve", note: "", version: 3}});
  await assert.rejects(ui.run(`suspendMarketPlan(${JSON.stringify(reviews.plans[1])}, true, "")`), /请填写原因/);
  ui.responses.push({id: "r2"});
  await ui.run(`suspendMarketPlan(${JSON.stringify(reviews.plans[1])}, true, "描述不符")`);
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/market/plans/r2/suspend", method: "PUT", body: {suspended: true, reason: "描述不符"}});
  ui.run("loadMarketAdmin = async () => {}; marketAdminMessage = () => {};");
  ui.responses.push({status: "ok"});
  await ui.run(`setMarketplaceSellerTrust(${JSON.stringify(reviews.plans[0])}, true)`);
  assert.deepEqual(ui.calls.at(-1), {path: "/admin/market/sellers/alice-id/trust", method: "PUT", body: {trusted: true}});
});

test("market settings are validated before saving", () => {
  const ui = dashboard("owner", {enabled: false});
  const form = ui.node("market-settings-form");
  form.elements = {enabled: {checked: true}, commission_rate: {value: "0.15"}, max_accounts_per_user: {value: "5"},
    max_plans_per_user: {value: "3"}, max_egress_servers_per_user: {value: "2"}, allow_member_suppliers: {checked: true},
    sellers_see_buyer_names: {checked: true}};
  assert.deepEqual(JSON.parse(ui.run('JSON.stringify(marketSettingsPayload(byId("market-settings-form"), 4))')),
    {enabled: true, commission_rate: "0.15", max_accounts_per_user: 5, max_plans_per_user: 3, max_egress_servers_per_user: 2,
      allow_member_suppliers: true, sellers_see_buyer_names: true, revision: 4});
  form.elements.commission_rate.value = "1.5";
  assert.throws(() => ui.run('marketSettingsPayload(byId("market-settings-form"), 4)'), /抽成比例/);
  form.elements.commission_rate.value = "0.1";
  form.elements.max_plans_per_user.value = "101";
  assert.throws(() => ui.run('marketSettingsPayload(byId("market-settings-form"), 4)'), /上限/);
  // A member's badge never shows.
  const member = dashboard("member", {enabled: true, pending_reviews: 3});
  member.run("renderMarketReviewBadge()");
  assert.equal(member.node("market-review-badge").classList.contains("hidden"), true);
});
