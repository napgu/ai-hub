"use strict";

const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

// Run the production functions without bootstrapping the dashboard or a browser.
const source = readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return {promise, resolve, reject};
}

function node() {
  return {
    value: "", dataset: {}, disabled: false, textContent: "",
    classList: {add() {}, remove() {}, toggle() {}},
    setAttribute() {}, removeAttribute() {}, append() {}, replaceChildren() {},
    addEventListener() {}, reset() {}, focus() {},
    querySelector() { return null; }, querySelectorAll() { return []; },
    matches() { return false; }, closest() { return this; },
  };
}

function picker() {
  return {
    users: [], disabled: true,
    setUsers(users) { this.users = users; this.disabled = false; },
    unavailable() { this.users = []; this.disabled = true; },
    reset() { this.unavailable(); },
  };
}

function reply(pathname, options) {
  if (options.method === "POST") {
    const payload = JSON.parse(options.body);
    return {operation_id: payload.operation_id, user_id: pathname.split("/").at(-2),
      entry_type: pathname.endsWith("/recharges") ? "recharge" : "adjustment",
      amount_usd: payload.usd_amount || payload.guga_amount || payload.cny_amount, balance_after_usd: "6.00"};
  }
  if (pathname === "/admin/billing/settings") return {usd_per_cny: "1.000000000000"};
  if (pathname === "/admin/billing/users?view=summary") return {users: [{id: "target-user", username: "target"}]};
  const userID = decodeURIComponent(pathname.split("?")[0].split("/").pop());
  return {user: {id: userID, username: userID}, cash_balance_usd: "10.15", subscriptions: {}, ledger: []};
}

function app(respond = reply) {
  const nodes = new Map();
  const getNode = (id) => {
    if (!nodes.has(id)) nodes.set(id, node());
    return nodes.get(id);
  };
  const requests = [];
  const search = picker();
  const globalSearch = picker();
  const form = {
    values: {recharge_mode: "cny", cny_amount: " 1000000000.123456 ", reason: " 指定用户充值 "},
    resets: 0,
    reset() { this.resets++; this.values = {}; },
  };
  const context = vm.createContext({
    location: {pathname: "/manage", hash: ""},
    document: {getElementById: getNode, querySelectorAll: () => [], createElement: node},
    URLSearchParams, crypto: {randomUUID: () => "9fb20881-d775-4f61-b9b3-bd7fdc0361f8"},
    FormData: class {
      constructor(value) { this.values = {...value.values}; }
      get(name) { return this.values[name] ?? null; }
    },
    form, search, globalSearch,
    request: async (pathname, options = {}) => {
      requests.push({pathname, options});
      return respond(pathname, options);
    },
  });
  vm.runInContext(application, context, {filename: "assets/app.js"});
  const run = (code) => vm.runInContext(code, context);
  run(`
    state = {user: {id: "owner", username: "owner", role: "owner"}};
    billingSettings = {usd_per_cny: "1"};
    billingUserID = "target-user";
    billingUserSearch = search;
    globalUserSearch = globalSearch;
    const productionAPI = api;
    api = request;
    sensitiveAction = (operation) => operation();
    notice = () => {};
    renderBillingDetail = (detail) => { billingDetail = detail; };
  `);
  return {run, getNode, requests, search, globalSearch, form};
}

function dashboard(readUsers) {
  const ui = app((path) => path === "/admin/groups" ? {ok: true, json: async () => ({groups: []})} : readUsers());
  ui.run(`
    globalThis.fetch = request;
    api = productionAPI;
    const notices = [];
    notice = (message) => notices.push(message);
    refreshState = loadUsageModelPickers = loadFormModelPicker = globalQueryFromForm = () => {};
    loadBillingDetail = loadBillingPlans = loadBillingSettings = loadSiteContent = loadModelRoutes =
      loadGlobalUsage = loadModelAccess = async () => {};
  `);
  return ui;
}

function summaryResponse(id) {
  return {ok: true, json: async () => ({users: [{id, username: id, cash_balance_usd: "5.00", group_ids: ["team"]}]})};
}

test("dashboard shares a single user summary read across owner panels, but members never request it", async () => {
  const ui = dashboard(() => summaryResponse("alice"));
  await ui.run("loadDashboard()");
  assert.deepEqual(ui.requests.map(({pathname}) => pathname).sort(), ["/admin/billing/users?view=summary", "/admin/groups"]);
  assert.equal(ui.search.users.find((user) => user.id === "alice").cash_balance_usd, "5.00");
  assert.equal(ui.run("groupUsers[0].group_ids[0]"), "team");
  assert.equal(ui.run("notices.length"), 0);
  const member = dashboard(() => summaryResponse("alice"));
  await member.run('state.user.role = "member"; loadDashboard()');
  assert.equal(member.requests.length, 0);
});

test("a panel refresh supersedes its startup read without cancelling the other panel", async () => {
  for (const panel of ["billing", "groups"]) {
    const initial = deferred();
    let reads = 0;
    const ui = dashboard(() => ++reads === 1 ? initial.promise : summaryResponse("new"));
    const startup = ui.run("loadDashboard()");
    await new Promise(setImmediate);
    await ui.run(panel === "billing" ? "loadBillingUsers()" : "loadGroups()");
    initial.resolve(summaryResponse("old"));
    await startup;
    assert.equal(reads, 2);
    assert.equal(ui.search.users.find((user) => user.id !== "owner").id, panel === "billing" ? "new" : "old");
    assert.equal(ui.run("groupUsers[0].id"), panel === "groups" ? "new" : "old");
  }
});

test("a failed shared read reports to both panels and does not block a retry", async () => {
  let reads = 0;
  const ui = dashboard(() => ++reads === 1
    ? {ok: false, status: 500, json: async () => ({error: {message: "unavailable"}})}
    : summaryResponse("retry"));
  await ui.run("loadDashboard()");
  assert.match(ui.run("notices[0]"), /账务用户列表加载失败.*unavailable/);
  assert.match(ui.getNode("groups-message").textContent, /群组加载失败.*unavailable/);
  assert.equal(ui.search.disabled, true);
  await ui.run("loadBillingUsers()");
  assert.equal(reads, 2);
  assert.equal(ui.search.disabled, false);
});

test("late shared results cannot populate or invalidate a replacement session", async () => {
  for (const status of [200, 401]) {
    const response = deferred();
    const ui = dashboard(() => response.promise);
    ui.run("let invalidations = 0; handleUnauthorized = () => invalidations++");
    const startup = ui.run("loadDashboard()");
    await new Promise(setImmediate);
    ui.run("identityGeneration++");
    response.resolve(status === 200 ? summaryResponse("old")
      : {ok: false, status, json: async () => ({error: {code: "invalid_session"}})});
    await startup;
    assert.equal(ui.run("invalidations"), 0);
    assert.equal(ui.search.disabled, true);
    assert.equal(ui.run("groupUsers.length"), 0);
    assert.equal(ui.run("notices.length"), 0);
  }
});

test("recharge requires successfully loaded details for the selected user", async (t) => {
  for (const state of ["unloaded", "loading", "failed", "mismatched"]) {
    await t.test(state, async () => {
      const response = deferred();
      const harness = app(() => response.promise);
      let loading;
      if (state !== "unloaded") loading = harness.run("loadBillingDetail()");
      if (state === "failed") {
        response.reject(new Error("billing unavailable"));
        await assert.rejects(loading, /billing unavailable/);
      } else if (state === "mismatched") {
        response.resolve({user: {id: "another-user"}});
        await assert.rejects(loading, /与所选用户不一致/);
      }
      await assert.rejects(harness.run("rechargeBillingUser({currentTarget: form})"), /加载成功后再操作/);
      assert.equal(harness.requests.filter(({options}) => options.method === "POST").length, 0);
      if (state === "loading") {
        response.resolve({user: {id: "target-user"}});
        await loading;
      }
    });
  }
});

test("search text cannot change the loaded recharge target or exact amount", async () => {
  const harness = app();
  await harness.run("loadBillingDetail()");
  harness.getNode("billing-user-search").value = "another-user";
  assert.equal(harness.run("selectedBillingUserID()"), "target-user");
  harness.getNode("billing-user-search").value = "";
  await harness.run("rechargeBillingUser({currentTarget: form})");
  const writes = harness.requests.filter(({options}) => options.method === "POST");
  assert.equal(writes.length, 1);
  assert.equal(writes[0].pathname, "/admin/billing/users/target-user/recharges");
  assert.deepEqual(JSON.parse(writes[0].options.body), {
    cny_amount: "1000000000.123456", expected_usd_per_cny: "1", reason: "指定用户充值",
    operation_id: "9fb20881-d775-4f61-b9b3-bd7fdc0361f8",
  });
  assert.equal(harness.form.resets, 1);
});

test("an old recharge completion preserves the newly selected user's details and form", async () => {
  const write = deferred();
  const harness = app((pathname, options) => options.method === "POST" ? write.promise : reply(pathname, options));
  await harness.run("loadBillingDetail()");
  const recharge = harness.run("rechargeBillingUser({currentTarget: form})");
  await new Promise(setImmediate);
  const {pathname, options} = harness.requests.at(-1);
  assert.equal(options.method, "POST");
  harness.run('billingUserID = "new-user"');
  await harness.run("loadBillingDetail()");
  const beforeCompletion = harness.requests.length;
  write.resolve(reply(pathname, options));
  await recharge;
  assert.deepEqual(harness.requests.slice(beforeCompletion).map(({pathname}) => pathname), ["/admin/billing/users?view=summary"]);
  assert.equal(harness.run("billingDetail.user.id"), "new-user");
  assert.equal(harness.form.resets, 0);
});

test("late billing and global lists cannot refill search after session invalidation", async () => {
  const response = deferred();
  const harness = app(() => response.promise);
  harness.search.setUsers([{id: "old-user"}]);
  harness.globalSearch.setUsers([{id: "old-user"}]);
  const billing = harness.run("loadBillingUsers()");
  const global = harness.run("loadGlobalUsage(new URLSearchParams())");
  harness.run("handleUnauthorized()");
  response.resolve({users: [{id: "late-user", username: "late"}]});
  await Promise.all([billing, global]);
  for (const search of [harness.search, harness.globalSearch]) {
    assert.deepEqual(search.users, []);
    assert.equal(search.disabled, true);
  }
});

test("global usage reports query and display failures and restores user search on retry", async () => {
  const users = [
    {id: "member", username: "user-a", display_name: "张三", pinyin_initials: "zs",
      usage: {requests: 1, tokens: 0, actual_cost_usd: "0.010000"}},
    {id: "idle", username: "user-b", pricing_status: "no_usage", usage: {requests: 0, tokens: 0}},
  ];
  let fail = true;
  const ui = app(() => {
    if (fail) throw new Error("全员统计区间或模型筛选无效");
    return {users, summary: {active_users: 1, total_users: 2, usage: {requests: 1, tokens: 0}},
      breakdown: {service_tiers: [], context_classes: [], fallbacks: []}};
  });
  ui.run(`document.addEventListener = () => {};
    globalUserSearch = createUserSearch("global-user-search", drillDownUser);`);
  const input = ui.getNode("global-user-search");
  const status = ui.getNode("global-user-search-status");
  const load = () => ui.run('loadGlobalUsage(new URLSearchParams({all: "true"}))');
  ui.getNode("global-request-users").textContent = "previous report";
  await assert.rejects(load(), /区间或模型筛选无效/);
  assert.match(status.textContent, /全员汇总加载失败.*区间或模型筛选无效/);
  assert.equal(ui.getNode("global-request-users").textContent, "—");
  assert.equal(input.disabled, true);

  fail = false;
  ui.run('const originalRender = renderGlobalUsage; renderGlobalUsage = () => { throw new Error("render error"); }');
  await assert.rejects(load(), /全员汇总显示失败/);
  assert.match(status.textContent, /全员汇总显示失败/);
  assert.equal(input.disabled, true);

  ui.run("renderGlobalUsage = originalRender");
  await load();
  assert.equal(ui.requests.at(-1).pathname, "/admin/usage/global?all=true");
  assert.equal(input.disabled, false);
  assert.equal(status.textContent, "共 2 位用户");
  assert.match(ui.getNode("global-request-users").textContent, /1 \/ 1 · 2/);
  input.value = "zs";
  ui.run("globalUserSearch.render()");
  assert.equal(ui.run("globalUserSearch.matches[0].id"), "member");
  assert.equal(status.textContent, "找到 1 位用户");
});

test("recharge completion during logout cannot start new reads or refill search", async () => {
  const write = deferred();
  const harness = app((pathname, options) => options.method === "POST" ? write.promise : reply(pathname, options));
  await harness.run("loadBillingDetail()");
  const recharge = harness.run("rechargeBillingUser({currentTarget: form})");
  await new Promise(setImmediate);
  assert.equal(harness.requests.at(-1).options.method, "POST");
  harness.run("loggingOut = true; resetBillingUserSearch(); globalUserSearch.reset()");
  const beforeCompletion = harness.requests.length;
  write.resolve({});
  await recharge;
  await harness.run("loadBillingUsers()");
  await harness.run('loadBillingDetail("owner")');
  assert.equal(harness.requests.length, beforeCompletion);
  assert.deepEqual(harness.search.users, []);
  assert.equal(harness.search.disabled, true);
});

test("direct Guga credits need no rate and replay without switching to CNY", async () => {
  let failed = false;
  const ui = app((path, options) => {
    if (!failed && options.method === "POST") {
      failed = true;
      throw Object.assign(new Error("offline"), {network: true});
    }
    return reply(path, options);
  });
  ui.run("billingSettings = null");
  await ui.run("loadBillingDetail()");
  Object.assign(ui.form.values, {recharge_mode: "guga", guga_amount: "20"});
  const action = () => ui.run("rechargeBillingUser({currentTarget: form})");
  await assert.rejects(action(), /offline/);
  ui.form.values.recharge_mode = "cny";
  await action();
  assert.ok(!ui.requests.some(({pathname}) => pathname.endsWith("/settings")));
  const writes = ui.requests.filter(({options}) => options.method === "POST");
  assert.equal(writes.length, 2);
  assert.deepEqual(writes[0], writes[1]);
  assert.deepEqual(JSON.parse(writes[0].options.body), {
    guga_amount: "20", reason: "指定用户充值", operation_id: "9fb20881-d775-4f61-b9b3-bd7fdc0361f8",
  });
});

test("a concurrent rate change at commit shows a new quote before the next CNY submission", async () => {
  let rate = "1";
  const ui = app((path, options) => {
    if (path.endsWith("/settings")) return {usd_per_cny: rate};
    if (options.method === "POST" && rate === "1") {
      rate = "2";
      throw Object.assign(new Error("rate changed"), {status: 409, code: "recharge_rate_changed"});
    }
    return reply(path, options);
  });
  ui.form.values.cny_amount = "20";
  await ui.run("loadBillingDetail()");
  const action = () => ui.run("rechargeBillingUser({currentTarget: form})");
  await assert.rejects(action(), /充值比例已变化/);
  assert.equal(ui.run("billingCashRate()"), "2");
  assert.equal(ui.requests.filter(({options}) => options.method === "POST").length, 1);
  assert.equal(ui.run('billingCashQuote(billingCashAmounts(form, "recharge"), "0").after'), "Guga\u00a040.00");
  await action();
  assert.deepEqual(ui.requests.filter(({options}) => options.method === "POST")
    .map(({options}) => JSON.parse(options.body).expected_usd_per_cny), ["1", "2"]);
});

test("single cash previews use exact signed Guga, half-up CNY rounding and debt", () => {
  const {run} = app();
  assert.equal(run('billingCashQuote({cny_amount: "100", expected_usd_per_cny: "2"}, "0").summary'), "实收 ¥100.00 · 预计到账 Guga\u00a0200.00");
  assert.equal(run('rechargeReceiptText({cny_amount: "100"}, "200")'), "实收 ¥100.00 · 已到账 Guga\u00a0200.00");
  assert.equal(run('rechargeReceiptText({guga_amount: "100"}, "100")'), "管理员已发放 Guga\u00a0100.00");
  assert.equal(run('billingCashQuote({guga_amount: "20"}, "-1.25").after'), "Guga\u00a018.75");
  assert.equal(run('billingCashQuote({cny_amount: "0.5", expected_usd_per_cny: "0.000000000001"}, "0.000000000002").after'), "Guga\u00a00.000000000003");
  assert.equal(run('billingCashQuote({cny_amount: "9007199254740993.000001", expected_usd_per_cny: "1"}, "0.000000000001").after'),
    "Guga\u00a09,007,199,254,740,993.000001000001");
  assert.equal(run('billingCashQuote({usd_amount: "+0.123456"}, "-0.123456000001").after'), "-Guga\u00a00.000000000001");
  assert.equal(run('billingCashQuote({usd_amount: "-1.5"}, "1.49").debt'), true);
  for (const amount of ["0", "-1", "+1", "1.0000001", "01", "8e3", "1000000000000000000"]) {
    assert.throws(() => run(`billingCashQuote({guga_amount: "${amount}"}, "1")`), /发放数量/);
    assert.throws(() => run(`billingCashQuote({cny_amount: "${amount}", expected_usd_per_cny: "1"}, "1")`), /实收金额/);
  }
  assert.throws(() => run('billingCashQuote({cny_amount: "0.1", expected_usd_per_cny: "0.000000000001"}, "0")'), /最小入账/);
  assert.throws(() => run('billingCashQuote({cny_amount: "10", expected_usd_per_cny: ""}, "0")'), /比例不可用/);
  assert.throws(() => run('billingCashQuote({usd_amount: "1"}, null)'), /余额不可用/);
  assert.throws(() => run('billingCashQuote({usd_amount: "-1"}, "-999999999999999999")'), /超出支持范围/);
});

test("selection changes during verification or a rate check cancel the original write, even after returning", async (t) => {
  for (const phase of ["verification", "rate"]) {
    await t.test(phase, async () => {
      const wait = deferred();
      const ui = app((path, options) => phase === "rate" && path.endsWith("/settings") ? wait.promise : reply(path, options));
      await ui.run("loadBillingDetail()");
      if (phase === "verification") {
        ui.form.wait = wait.promise;
        ui.run("sensitiveAction = async (operation) => { await form.wait; return operation(); }");
      }
      const action = ui.run("rechargeBillingUser({currentTarget: form})");
      await ui.run('selectBillingUser({id: "another-user"})');
      await ui.run('selectBillingUser({id: "target-user"})');
      wait.resolve({usd_per_cny: "1"});
      await action;
      assert.equal(ui.requests.filter(({options}) => options.method === "POST").length, 0);
      assert.equal(ui.run("billingCashOperations.size"), 0);
    });
  }
});

test("cash retries keep the exact target and original body through further errors, duplicate clicks and editing", async (t) => {
  for (const kind of ["recharge", "adjustment"]) {
    await t.test(kind, async () => {
      let count = 0;
      const ui = app((path, options) => {
        if (options.method === "POST") {
          if (++count === 1) return {}; // unusable receipt is not a confirmed write
          if (count === 2) throw Object.assign(new Error("timeout"), {status: 408});
        }
        return reply(path, options);
      });
      ui.run('let ids = 0; crypto.randomUUID = () => "operation-" + ++ids');
      ui.form.values.usd_amount = "-3.50";
      await ui.run("loadBillingDetail()");
      const action = () => ui.run(`submitBillingCash(form, "${kind}")`);
      const first = action();
      await action();
      await assert.rejects(first, /无法核对/);
      assert.equal(ui.run("billingCashOperations.size"), 1);
      await ui.run('selectBillingUser({id: "another-user"})');
      await assert.rejects(action(), /返回原用户/);
      await ui.run('selectBillingUser({id: "target-user"})');
      ui.form.values = {usd_amount: "-888", cny_amount: "999", reason: "later draft"};
      await assert.rejects(action(), /timeout/);
      await action();
      const writes = ui.requests.filter(({options}) => options.method === "POST");
      assert.equal(writes.length, 3);
      assert.deepEqual(writes[0], writes[1]);
      assert.deepEqual(writes[0], writes[2]);
      assert.equal(ui.run("ids"), 1);
      assert.equal(ui.run("billingCashOperations.size"), 0);
      assert.equal(ui.form.resets, 1);
    });
  }
});

test("recovering a lost CNY receipt never requires a valid quote at the new rate", async () => {
  for (const [amount, newRate] of [["0.1", "0.000000000001"], ["20", "999999999999999999"], ["1", ""]]) {
    let posts = 0;
    const ui = app((path, options) => {
      if (options.method === "POST" && ++posts === 1) throw Object.assign(new Error("response lost"), {network: true});
      if (path.endsWith("/settings") && posts) return {usd_per_cny: newRate};
      return reply(path, options);
    });
    ui.form.values.cny_amount = amount;
    await ui.run("loadBillingDetail()");
    const action = () => ui.run("rechargeBillingUser({currentTarget: form})");
    await assert.rejects(action(), /response lost/);
    ui.form.values.cny_amount = "999";
    ui.run(`billingSettings = {usd_per_cny: "${newRate}"}`);
    await action();
    const writes = ui.requests.filter(({options}) => options.method === "POST");
    assert.equal(writes.length, 2);
    assert.deepEqual(writes[1], writes[0]);
    assert.equal(ui.requests.filter(({pathname}) => pathname.endsWith("/settings")).length, 1);
    assert.equal(ui.run("billingCashOperations.size"), 0);
  }
});

test("a definitive rate rejection after a lost response releases the form for review", async () => {
  let posts = 0;
  const ui = app((path, options) => {
    if (path.endsWith("/settings")) return {usd_per_cny: posts ? "0.000000000001" : "1"};
    if (options.method === "POST") {
      if (!posts++) throw Object.assign(new Error("response lost"), {network: true});
      throw Object.assign(new Error("rate changed"), {status: 409, code: "recharge_rate_changed"});
    }
    return reply(path, options);
  });
  ui.form.values.cny_amount = "0.1";
  await ui.run("loadBillingDetail()");
  const action = () => ui.run("rechargeBillingUser({currentTarget: form})");
  await assert.rejects(action(), /response lost/);
  await assert.rejects(action(), /充值比例已变化/);
  assert.equal(ui.run("billingCashOperations.size"), 0);
  await assert.rejects(action(), /不足最小入账/);
  assert.equal(posts, 2);
});

test("a definitive rejection leaves the form editable, a late failure cannot restore a logged-out operation", async () => {
  const wait = deferred();
  let posts = 0;
  const ui = app((path, options) => {
    if (options.method !== "POST") return reply(path, options);
    if (++posts === 1) throw Object.assign(new Error("invalid amount"), {status: 400});
    return wait.promise;
  });
  await ui.run("loadBillingDetail()");
  ui.form.values.usd_amount = "-3.50";
  await assert.rejects(ui.run("adjustBillingUser({currentTarget: form})"), /invalid amount/);
  assert.equal(ui.run("billingCashOperations.size"), 0);
  assert.equal(ui.form.resets, 0);
  const action = ui.run("adjustBillingUser({currentTarget: form})");
  ui.run("handleUnauthorized()");
  wait.reject(Object.assign(new Error("network"), {network: true}));
  await action;
  assert.equal(ui.run("billingCashOperations.size"), 0);
});
