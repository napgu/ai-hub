"use strict";

const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const source = readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const target = "a".repeat(40), previous = "b".repeat(40);
const job = {id: "1", action: "upgrade", status: "running", logs: ["下载中"]};
const latest = {name: "gateway-20261212T040000Z.dump.age", size: 1024, is_latest: true};
const older = {name: "gateway-20261211T040000Z.dump.age", size: 512, is_latest: false};

function dashboard() {
  const nodes = new Map();
  function createElement() {
    const classes = new Set();
    return {
      value: "", dataset: {}, children: [], listeners: {},
      classList: {
        add(key) { classes.add(key); }, remove(key) { classes.delete(key); },
        toggle(key, on) { if (on) classes.add(key); else classes.delete(key); },
        contains(key) { return classes.has(key); },
      },
      setAttribute(key, value) { this[key] = value; }, removeAttribute(key) { delete this[key]; },
      addEventListener(type, fn) { this.listeners[type] = fn; },
      append(...children) { this.children.push(...children); },
      replaceChildren(...children) { this.textContent = ""; this.children = children; },
    };
  }
  const getElementById = id => {
    if (!nodes.has(id)) nodes.set(id, createElement());
    return nodes.get(id);
  };
  const buttons = () => getElementById("versions-backups").children.flatMap(row => row.children.at(-1)?.children || []);
  const timers = new Map(), posts = [], prompts = [], reads = [];
  let seq = 0;
  const context = vm.createContext({
    document: {getElementById, createElement, querySelectorAll: selector => selector === "[data-version-action]" ? buttons() : []},
    window: {
      setTimeout(fn) { timers.set(++seq, fn); return seq; },
      clearTimeout(id) { timers.delete(id); },
      confirm(message) { prompts.push(message); return true; },
    },
    location: {pathname: "/manage", hash: "#versions"}, URLSearchParams,
    snapshot: {previous, supports_online_upgrade: true, jobs: [], services: [], backups: [], commits: [{revision: target, subject: "test"}]},
    async fetch(url, options) {
      if (options.method === "POST") {
        assert.equal(url, "/admin/versions/jobs");
        posts.push(JSON.parse(options.body));
        return {ok: true, status: 202, json: async () => job};
      }
      reads.push(url);
      assert.match(url, /^\/admin\/versions(?:\?backup_offset=\d+)?$/);
      return {ok: true, json: async () => ({...context.snapshot})};
    },
  });
  const run = code => vm.runInContext(code, context);
  run(source.slice(0, source.lastIndexOf("\nstart().catch(")));
  run(`state = {user: {id: "owner", role: "owner"}, recently_verified: true};
       renderVersionJobs = () => {}; notice = () => {}; bindVersions();`);
  getElementById("versions-revision").value = target;
  return {context, run, posts, prompts, timers, reads, buttons, node: getElementById};
}

test("member cannot open the page, fetch status or submit work", async () => {
  const {run} = dashboard();
  run('state.user.role = "member";');
  assert.equal(run('sectionAllowed("versions")'), false);
  await run("loadVersions()");
  assert.equal(run("versionSnapshot"), null);
  await run('submitVersionJob({versionAction: "backup"})');
  assert.equal(run("versionPending"), null);
});

test("deletion requires a confirmed, visible historical backup and a capable host", async () => {
  const {context, run, node, buttons, prompts, posts} = dashboard();
  const submit = name => run(`submitVersionJob({versionAction: "delete_backup", backup: "${name}"})`);
  context.snapshot.backups = [latest, older];
  await run("loadVersions()");
  assert.deepEqual(buttons().map(button => button.dataset.versionAction), ["drill", "drill"]);
  assert.equal(node("versions-backup-legacy").classList.contains("hidden"), false);
  await submit(older.name);
  context.snapshot.can_delete_backup = true;
  await run("loadVersions()");
  assert.equal(node("versions-backup-legacy").classList.contains("hidden"), true);
  assert.deepEqual(buttons().map(button => button.dataset.versionAction), ["drill", "drill", "delete_backup"]);
  assert.equal(buttons().at(-1).dataset.backup, older.name);
  await submit(latest.name);
  await submit("gateway-20261210T040000Z.dump.age");
  assert.deepEqual(prompts, []);
  const confirm = context.window.confirm;
  context.window.confirm = () => false;
  await submit(older.name);
  assert.deepEqual(posts, []);
  context.window.confirm = confirm;
  context.snapshot.backups = [latest];
  await submit(older.name);
  assert.equal(prompts.length, 1);
  assert.ok(prompts[0].includes(older.name) && prompts[0].includes("不可撤销"));
  assert.deepEqual(posts, [{action: "delete_backup", backup: older.name}]);
  assert.deepEqual(buttons().map(button => button.dataset.versionAction), ["drill"]);
  await submit(older.name);
  assert.equal(posts.length, 1);
});

test("polling keeps the selected backup page and deleting its last item returns to the previous page", async () => {
  const {context, run, node, reads, buttons, timers, posts} = dashboard();
  const prev = node("versions-backup-prev"), next = node("versions-backup-next");
  const fetch = context.fetch;
  let removed = false;
  context.fetch = (url, options) => {
    const first = url === "/admin/versions";
    context.snapshot = {...context.snapshot, can_delete_backup: true,
      backups: first ? [latest] : removed ? [] : [older], has_more_backups: first && !removed};
    return fetch(url, options);
  };
  await run("loadVersions()");
  assert.ok(prev.disabled && !next.disabled);
  const page = next.listeners.click();
  assert.ok(next.disabled && buttons().every(button => button.disabled));
  await page;
  assert.equal(reads.at(-1), "/admin/versions?backup_offset=30");
  assert.equal(node("versions-backup-page").textContent, "第 2 页");
  assert.ok(!prev.disabled && next.disabled);
  assert.equal(buttons()[1].dataset.versionAction, "delete_backup");
  context.snapshot.jobs = [{...job, action: "delete_backup"}];
  await run(`submitVersionJob({versionAction: "delete_backup", backup: "${older.name}"})`);
  assert.equal(reads.at(-1), "/admin/versions?backup_offset=30");
  assert.ok(prev.disabled && buttons().every(button => button.disabled));
  removed = true;
  context.snapshot.jobs = [{...job, action: "delete_backup", status: "succeeded"}];
  await [...timers.values()][0]();
  assert.deepEqual(reads.slice(-2), ["/admin/versions?backup_offset=30", "/admin/versions"]);
  assert.equal(node("versions-backup-page").textContent, "第 1 页");
  assert.equal(node("versions-backup-pagination").classList.contains("hidden"), true);
  assert.equal(buttons()[0].dataset.backup, latest.name);
  assert.equal(posts.length, 1);
});

test("confirmed jobs send only the requested fields, with the selected full SHA or previous deployment", async () => {
  const {run, posts, prompts} = dashboard();
  await run("loadVersions()");
  for (const command of [
    {action: "fetch"}, {action: "select", revision: target}, {action: "pull", revision: target},
    {action: "upgrade", revision: target}, {action: "upgrade", revision: target, service: "gateway"},
    {action: "online_upgrade", revision: target},
    {action: "rollback", revision: previous}, {action: "backup"},
    {action: "drill", backup: "gateway-20261212T040000Z.dump.age"}, {action: "restart", service: "codex-compat"},
  ]) {
    const {action: versionAction, service, backup} = command;
    await run(`submitVersionJob(${JSON.stringify({versionAction, service, backup})})`);
    assert.deepEqual(posts.at(-1), command);
  }
  assert.equal(prompts.length, 5);
  assert.ok(prompts[1].includes("gateway") && prompts[1].includes(target));
  assert.ok(prompts[2].includes("旧服务") && prompts[2].includes("短暂中断") && prompts[2].includes("不执行隔离恢复演练"));
  assert.ok(prompts[3].includes(previous));
  run("window.confirm = () => false");
  await run('submitVersionJob({versionAction: "upgrade"})');
  assert.equal(posts.length, 10);
});

test("online upgrade requires host capability and remains hidden for an older manager", async () => {
  const {run, context, posts, node} = dashboard();
  await run("loadVersions()");
  assert.equal(node("versions-online-upgrade").hidden, undefined);
  context.snapshot.supports_online_upgrade = false;
  await run("loadVersions()");
  assert.equal(node("versions-online-upgrade").hidden, "");
  assert.equal(node("versions-online-upgrade-legacy").classList.contains("hidden"), false);
  await run('submitVersionJob({versionAction:"online_upgrade"})');
  assert.equal(posts.length, 0);
});

test("reauthentication locks the selected operation and rejects stale identities", async () => {
  const {run, posts} = dashboard();
  await run("loadVersions()");
  run("state.recently_verified = false; let done; reauthenticate = () => new Promise(resolve => {done = resolve;})");
  const pending = run('submitVersionJob({versionAction: "upgrade"})');
  await run('submitVersionJob({versionAction: "backup"})');
  assert.equal(run("versionPending.action"), "upgrade");
  run('identityGeneration++; resetVersions(); done();');
  await pending;
  assert.deepEqual(posts, []);
});

test("a gateway outage during an accepted upgrade retries only reads and blocks concurrent writes", async () => {
  const {run, context, posts, timers, node} = dashboard();
  await run("loadVersions()");
  const fetch = context.fetch;
  context.fetch = (url, options) => options.method === "POST" ? fetch(url, options) : Promise.reject(new Error("offline"));
  await run('submitVersionJob({versionAction: "upgrade"})');
  assert.match(node("versions-message").textContent, /重连/);
  await run('submitVersionJob({versionAction: "backup"})');
  assert.equal(timers.size, 1);
  context.fetch = fetch;
  context.snapshot.jobs = [job];
  await [...timers.values()][0]();
  assert.equal(run("versionBusy()"), true);
  context.snapshot.jobs = [{...job, status: "succeeded"}];
  await [...timers.values()][0]();
  assert.equal(run("versionBusy()"), false);
  assert.equal(timers.size, 0);
  assert.equal(posts.length, 1);
});

test("late status after a user change cannot render private history or restart polling", async () => {
  const {run, context, timers, node} = dashboard();
  let resolve;
  context.fetch = () => new Promise(done => { resolve = done; });
  const pending = run("loadVersions()");
  node("versions-current").title = target;
  run('identityGeneration++; resetVersions(); state.user.role = "member";');
  resolve({ok: true, json: async () => ({...context.snapshot, jobs: [job]})});
  await pending;
  assert.equal(run("versionSnapshot"), null);
  assert.equal(node("versions-current").title, undefined);
  assert.equal(timers.size, 0);
});
