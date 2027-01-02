"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));

class Element {
  constructor(tag = "div") {
    this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.className = "";
    this.listeners = {}; this.value = ""; this.checked = false; this.disabled = false; this.open = false; this.elements = {};
    this.classList = {
      contains: (name) => this.className.split(/\s+/).includes(name),
      add: (name) => this.classList.toggle(name, true), remove: (name) => this.classList.toggle(name, false),
      toggle: (name, enabled) => {
        const names = new Set(this.className.split(/\s+/).filter(Boolean));
        if (enabled === undefined) enabled = !names.has(name);
        if (enabled) names.add(name); else names.delete(name);
        this.className = [...names].join(" ");
      },
    };
  }
  set textContent(value) { this.text = String(value); this.children = []; }
  get textContent() { return this.text || this.children.map((child) => child.textContent || "").join(" "); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.text = ""; this.children = children; }
  setAttribute(name, value) { this.attributes[name] = value; }
  setCustomValidity(message) { this.validationMessage = message; }
  getAttribute(name) { return this.attributes[name]; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  querySelector() { return this.control ||= new Element("button"); }
  querySelectorAll() { return []; }
  closest() { return null; }
  matches(selector) { return selector === "button" && this.tagName === "button"; }
  reset() { this.wasReset = true; }
  close() { this.open = false; }
  focus() { this.focused = true; }
}
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => {resolve = yes; reject = no;}); return {promise, resolve, reject}; }
const invitation = {id: "invite-one", kind: "member", status: "active", max_uses: 5, used_count: 2, requires_approval: true, expires_at: "2099-10-01T12:00:00Z"};
const registrationNotice = {version: "1.1", documents: ["terms", "privacy", "providers", "billing"],
  region_confirmed: true, terms_accepted: true, privacy_acknowledged: true};
const pending = (id = "app-one") => ({id, invitation_id: invitation.id, user_id: `user-${id}`, username: `name-${id}`, display_name: "申请人", status: "pending", registered_at: "2099-09-01T12:00:00Z", applied_at: "2099-09-01T12:00:00Z"});
function dashboard(handler = () => ({})) {
  const nodes = new Map(), calls = [], redirects = [], secrets = [];
  const node = (id) => { if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id); };
  for (const id of ["invitations-filter", "invitation-form"]) {
    for (const name of ["kind", "group_id", "expires_at", "max_uses", "requires_approval"]) node(id).elements[name] = new Element("input");
  }
  node("invitations-filter").elements.include_expired = node("invitation-include-expired");
  node("join-form").id = "join-form";
  node("join-form").elements.username = new Element("input");
  let accepted = false;
  const confirmNotice = (value = true) => {
    accepted = value;
    node("registration-notice").listeners.noticechange();
  };
  const RegistrationNotice = {mount: () => ({
    ready: () => accepted, value: () => accepted ? registrationNotice : null, reset: () => confirmNotice(false),
  })};
  node("invitations-filter").requestSubmit = () => node("invitations-filter").listeners.submit({preventDefault() {}});
  const context = vm.createContext({URL, URLSearchParams, FormData: class {constructor(form) {this.data = form.mockData || [];} [Symbol.iterator]() {return this.data[Symbol.iterator]();}},
    document: {getElementById: node, createElement: (tag) => new Element(tag), querySelectorAll: () => []},
    window: {RegistrationNotice, confirm: () => true, setTimeout: () => 0, clearTimeout: () => {}},
    history: {replaceState: (...args) => redirects.push(args.at(-1))}, location: {origin: "https://gateway.test", href: "https://gateway.test/join", assign: (value) => redirects.push(value)},
    request: async (pathname, options, current) => {calls.push({pathname, options, current}); return handler(pathname, options, current);},
    secret: (...args) => secrets.push(args),
  });
  vm.runInContext(application, context);
  const run = (code) => vm.runInContext(code, context);
  run('state = {user: {id: "owner", role: "owner"}, recently_verified: true}; api = request; showSecret = secret;');
  return {node, run, calls, redirects, secrets, context, confirmNotice};
}

test("registration needs current consent even on manual submission and invitation changes", async () => {
  for (const method of ["password", "passkey"]) {
    const ui = dashboard(() => invitation);
    await ui.run('configureInvitationView("first")');
    const form = ui.node("join-form");
    form.mockData = [["username", "applicant"], ["login_method", method]];
    const submit = form.querySelector("button[type=submit]");
    assert.equal(submit.disabled, true);
    await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'), /用户须知/);
    ui.confirmNotice();
    assert.equal(submit.disabled, false);
    ui.run('setBusy(byId("join-form"), true)');
    ui.confirmNotice(false);
    ui.confirmNotice();
    assert.equal(submit.disabled, true);
    ui.confirmNotice(false);
    ui.run('setBusy(byId("join-form"), false)');
    assert.equal(submit.disabled, true);
    ui.confirmNotice();
    await ui.run('configureInvitationView("second")');
    assert.equal(submit.disabled, true);
    await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'), /用户须知/);
    assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/invitations/inspect", "/auth/invitations/inspect"]);
  }
});

test("changing method or consent during registration cannot trigger native or duplicate submission", async () => {
  const pending = deferred();
  const ui = dashboard((path) => path.endsWith("/inspect") ? invitation : pending.promise);
  await ui.run('configureInvitationView("first")');
  const form = ui.node("join-form");
  form.mockData = [["username", "applicant"], ["login_method", "password"], ["password", "secret-one"], ["password_confirmation", "secret-one"]];
  ui.run('bindAsync("join-form", "submit", register, "提交中…", invitationRequestCurrent)');
  ui.confirmNotice();
  let prevented = 0;
  const event = {currentTarget: form, preventDefault() { prevented++; }};
  const first = form.listeners.submit(event);
  form.mockData = [["username", "applicant"], ["login_method", "passkey"]];
  ui.run('syncPasswordFields(byId("join-form"), false)');
  ui.confirmNotice(false);
  ui.confirmNotice();
  assert.equal(form.querySelector().disabled, true);
  await form.listeners.submit(event);
  assert.equal(prevented, 2);
  assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/invitations/inspect", "/auth/password/register"]);
  pending.resolve({status: "pending", recovery_codes: ["code"]});
  await first;
  assert.equal(ui.secrets.length, 1);
});

test("missing notices prevent registration and stale notices require a new confirmation", async () => {
  for (const missing of [true, false]) {
    const ui = dashboard((pathname) => {
      if (pathname.endsWith("/inspect")) return invitation;
      throw Object.assign(new Error(), {status: 400, code: "registration_notice_required"});
    });
    if (missing) delete ui.context.window.RegistrationNotice;
    await ui.run('configureInvitationView("first")');
    const form = ui.node("join-form");
    form.mockData = [["username", "applicant"], ["login_method", "password"]];
    if (missing) assert.match(ui.node("registration-notice").textContent, /加载失败/);
    else ui.confirmNotice();
    await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'), missing ? /用户须知/ : /最新版/);
    assert.equal(form.querySelector().disabled, true);
    assert.equal(ui.calls.length, missing ? 1 : 2);
  }
});

test("Passkey registration rechecks consent before finishing", async () => {
  const credential = deferred();
  const ui = dashboard((path) => path.endsWith("/inspect") ? invitation : {flow_id: "flow"});
  await ui.run('configureInvitationView("first")');
  ui.node("join-form").mockData = [["username", "applicant"], ["login_method", "passkey"]];
  ui.confirmNotice();
  ui.context.createPasskey = () => credential.promise;
  const work = ui.run('register({currentTarget: byId("join-form")})');
  ui.confirmNotice(false);
  credential.resolve({id: "credential"});
  await assert.rejects(work, /用户须知/);
  assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/invitations/inspect", "/auth/register/begin"]);
});

test("both registration methods preserve credentials and show codes before awaiting approval", async () => {
  for (const method of ["password", "passkey"]) {
    const ui = dashboard((pathname) => pathname.endsWith("/begin") ? {flow_id: "flow"} : {status: "pending", recovery_codes: ["recovery-code"]});
    ui.run('invitationToken = "private-token"; inspectedInvitation = {status: "active"}; createPasskey = async () => ({id: "credential"});');
    ui.run("prepareJoinNotice()");
    ui.confirmNotice();
    ui.node("join-form").mockData = [["username", "applicant"], ["display_name", "Applicant"], ["login_method", method], ["password", "password123"], ["password_confirmation", "password123"]];
    await ui.run('register({currentTarget: byId("join-form")})');
    assert.equal(ui.run("invitationToken"), "");
    assert.equal(ui.secrets.length, 1);
    assert.equal(ui.secrets[0][1], "recovery-code");
    assert.equal(ui.redirects.length, 0);
    ui.secrets[0][3]();
    assert.equal(ui.node("registration-pending-view").classList.contains("hidden"), false);
    assert.equal(ui.node("join-view").classList.contains("hidden"), true);
    assert.equal(ui.redirects.length, 0);
    const body = JSON.parse(ui.calls[0].options.body);
    assert.equal(body.invitation_token, "private-token");
    assert.equal(body.username, "applicant");
    assert.equal("password_confirmation" in body, false);
    if (method === "passkey") assert.equal("notice" in body, false);
    assert.deepEqual(JSON.parse(ui.calls.at(-1).options.body).notice, registrationNotice);
    assert.equal(ui.node("join-form").wasReset, true);
  }
});

test("group invitation cannot enter either registration endpoint", async () => {
  const ui = dashboard();
  ui.run('invitationToken = "group-token"; invitationKind = "group";');
  await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'), /已有账号/);
  assert.equal(ui.calls.length, 0);
});

test("password and Passkey login retain the group token until explicit confirmation", async () => {
  for (const method of ["password", "passkey"]) {
    const ui = dashboard((pathname) => {
      if (pathname.endsWith("/begin")) return {flow_id: "flow"};
      if (pathname === "/admin/state") return {user: {id: "member", username: "alice", display_name: "Alice"}};
      if (pathname === "/auth/invitations/join") return {status: "pending"};
      return {};
    });
    ui.run(`state = null; invitationToken = "group-token"; invitationKind = "group"; inspectedInvitation = ${JSON.stringify({...invitation, kind: "group", group_name: "产品团队"})}; getPasskey = async () => ({id: "credential"});`);
    ui.node("password-login-form").mockData = [["username", "alice"], ["password", "password123"]];
    await ui.run(method === "password" ? 'passwordLogin({currentTarget: byId("password-login-form")})' : "login()");
    assert.equal(ui.run("invitationToken"), "group-token");
    assert.equal(ui.redirects.length, 0);
    assert.match(ui.node("group-invitation-account").textContent, /Alice（alice）/);
    assert.equal(ui.calls.some((call) => call.pathname === "/auth/invitations/join"), false);
    await ui.run("joinInvitedGroup()");
    assert.equal(JSON.parse(ui.calls.at(-1).options.body).invitation_token, "group-token");
    assert.equal(ui.run("invitationToken"), "");
    assert.match(ui.node("group-invitation-title").textContent, /等待管理员审核/);
    assert.equal(ui.node("group-invitation-join").classList.contains("hidden"), true);
  }
});

test("logout invalidates delayed group confirmation and prevents secret presentation", async () => {
  const result = deferred();
  const ui = dashboard(() => result.promise);
  ui.run('invitationToken = "group-token"; invitationKind = "group"; groupInvitationUser = {id: "member"};');
  const work = ui.run("joinInvitedGroup()");
  ui.run('loggingOut = true; clearInvitationContext();');
  result.resolve({status: "approved"});
  await assert.rejects(work, (error) => error.code === "stale_request");
  assert.equal(ui.run("invitationToken"), "");
  assert.equal(ui.node("group-invitation-title").textContent, "");
  assert.equal(ui.secrets.length, 0);
});

test("pagination defaults to 50 and late list responses cannot restore a previous identity", async () => {
  const result = deferred();
  const ui = dashboard(() => result.promise);
  ui.node("invitations-filter").elements.kind.value = "group";
  ui.node("invitations-filter").elements.group_id.value = "group-id";
  const work = ui.run("loadInvitations(50)");
  assert.match(ui.calls[0].pathname, /limit=50&offset=50&kind=group&group_id=group-id&include_expired=false/);
  ui.run("identityGeneration++; state = null; resetInvitationManagement();");
  result.resolve({invitations: [invitation]});
  await assert.rejects(work, (error) => error.code === "stale_request");
  assert.equal(ui.run("invitationList.length"), 0);
  assert.match(ui.node("invitation-list").textContent, /登录后/);
});

test("collapsed invitation summaries show counts and keep the full ID and expiry in details", async () => {
  const ui = dashboard(() => ({invitations: [{...invitation, pending_count: 1}]}));
  await ui.run("loadInvitations()");
  const [details, button] = ui.node("invitation-list").children[0].children;
  assert.equal(details.tagName, "details");
  assert.equal(details.open, false);
  assert.match(details.children[0].textContent, /成员注册 .*2 \/ 5 人 待审 1 人 可申请/);
  assert.match(details.children[1].textContent, /编号 invite-one .*到期时间 .*需要审核/);
  assert.equal(button.textContent, "查看申请");
  assert.equal(ui.calls.length, 1);
});

test("the expired filter preserves kind and group, returns to page one and drops late applications", async () => {
  const result = deferred();
  const ui = dashboard((pathname) => pathname.includes("/applications?") ? result.promise : {invitations: []});
  ui.run("bindInvitationUI(); invitationOffset = 50;");
  ui.node("invitations-filter").elements.kind.value = "group";
  ui.node("invitations-filter").elements.group_id.value = "group-id";
  const stale = ui.run(`loadInvitationApplications(${JSON.stringify(invitation)})`);
  ui.node("invitation-include-expired").checked = true;
  await ui.node("invitation-include-expired").listeners.change();
  assert.match(ui.calls.at(-1).pathname, /offset=0&kind=group&group_id=group-id&include_expired=true/);
  assert.equal(ui.node("invitation-browser").open, true);
  assert.equal(ui.node("invitation-detail").classList.contains("hidden"), true);
  result.resolve({applications: [pending()]});
  await assert.rejects(stale, (error) => error.code === "stale_request");
  assert.equal(ui.run("selectedInvitation"), null);
  assert.equal(ui.run("invitationApplications.length"), 0);
  assert.equal(ui.run("invitationApplicationsLoading"), false);
});

test("pending queue ignores browse filters, reviews pending applications and restores the original page", async () => {
  let remaining = 2;
  const ui = dashboard((pathname) => {
    if (pathname.endsWith("/review")) { remaining--; return {updated_count: 1}; }
    if (pathname.includes("/applications?")) {
      assert.match(pathname, /pending_only=true/);
      return {applications: [pending("first"), pending("second")].slice(0, remaining)};
    }
    const query = new URL(pathname, "https://gateway.test").searchParams;
    if (query.get("pending_only") === "true") {
      assert.equal(query.has("kind") || query.has("group_id"), false);
      assert.equal(query.get("include_expired"), "true");
      return {invitations: remaining ? [{...invitation, status: "expired", pending_count: remaining}] : [], pending_total: remaining};
    }
    return {invitations: [], pending_total: remaining};
  });
  ui.run("bindInvitationUI()");
  ui.node("invitations-filter").elements.kind.value = "group";
  ui.node("invitations-filter").elements.group_id.value = "group-id";
  await ui.run("loadInvitations(50)");
  assert.equal(ui.node("invitations-pending-count").textContent, "2 条");
  await ui.node("invitations-pending").listeners.click();
  assert.equal(ui.node("invitations-filter").classList.contains("hidden"), true);
  assert.equal(ui.node("invitations-pending").getAttribute("aria-pressed"), "true");
  assert.match(ui.node("invitation-list").textContent, /已过期/);
  assert.equal(ui.run("invitationOffset"), 0);
  await ui.run("loadInvitationApplications(invitationList[0])");
  await ui.run('reviewInvitationApplications("approve", ["second"])');
  assert.equal(ui.node("invitations-pending-count").textContent, "1 条");
  assert.equal(ui.run("invitationApplications.length"), 1);
  await ui.run('reviewInvitationApplications("reject", ["first"])');
  assert.equal(ui.node("invitations-pending-count").textContent, "0 条");
  assert.equal(ui.run("selectedInvitation"), null);
  assert.equal(ui.node("invitation-browser").open, true);
  assert.match(ui.node("invitation-list").textContent, /暂无待审核申请/);
  assert.match(ui.node("invitations-message").textContent, /已拒绝/);
  await ui.node("invitations-browse").listeners.click();
  assert.match(ui.calls.at(-1).pathname, /offset=50&kind=group&group_id=group-id&include_expired=false/);
  assert.equal(ui.node("invitations-filter").classList.contains("hidden"), false);
});

test("a member cannot open the pending queue or inherit a late owner count", async () => {
  const result = deferred();
  const ui = dashboard(() => result.promise);
  const request = ui.run("switchInvitationView(true)");
  ui.run('identityGeneration++; state = {user: {id: "member", role: "member"}}; resetInvitationManagement()');
  result.resolve({pending_total: 8, invitations: [invitation]});
  await request;
  await ui.run("switchInvitationView(true)");
  assert.equal(ui.calls.length, 1);
  assert.equal(ui.node("invitations-pending-count").textContent, "—");
  assert.equal(ui.node("invitations-pending").disabled, true);
  assert.equal(ui.run("invitationPendingOnly"), false);
});

test("review uses immutable application IDs and refreshes released capacity", async () => {
  let applications = [pending(), pending("app-two")];
  const ui = dashboard((pathname, options) => {
    if (pathname.endsWith("/review")) { applications = []; return {updated_count: 2}; }
    if (pathname.includes("/applications?")) return {applications};
    if (pathname.startsWith("/admin/invitations?")) return {invitations: [{...invitation, used_count: 0}]};
    throw new Error(pathname);
  });
  ui.run(`selectedInvitation = ${JSON.stringify(invitation)}; invitationApplications = ${JSON.stringify(applications)};`);
  await ui.run('reviewInvitationApplications("reject", ["app-one", "app-two", "app-one"])');
  const body = JSON.parse(ui.calls[0].options.body);
  assert.deepEqual(body, {application_ids: ["app-one", "app-two"], decision: "reject"});
  assert.equal(ui.run("invitationApplications.length"), 0);
  assert.match(ui.node("invitation-detail-message").textContent, /名额已释放/);
  await assert.rejects(ui.run('reviewInvitationApplications("approve", Array.from({length: 101}, (_, i) => String(i)))'), /100/);
});

test("a stale detail page cannot replace the selected invite or expose its applicants", async () => {
  const result = deferred();
  const ui = dashboard((pathname) => pathname.includes("invite-one") ? result.promise : {applications: [pending("new")]});
  const old = ui.run(`loadInvitationApplications(${JSON.stringify(invitation)})`);
  await ui.run(`loadInvitationApplications(${JSON.stringify({...invitation, id: "invite-two"})})`);
  result.resolve({applications: [pending("old")]});
  await assert.rejects(old, (error) => error.code === "stale_request");
  assert.equal(ui.run("selectedInvitation.id"), "invite-two");
  assert.equal(ui.run("invitationApplications[0].id"), "new");
});

test("failed bulk review leaves the entire selection available for retry", async () => {
  const ui = dashboard(() => {throw new Error("群组已归档");});
  ui.run(`selectedInvitation = ${JSON.stringify({...invitation, kind: "group"})}; invitationSelectedApplications = new Set(["app-one", "app-two"]);`);
  await ui.run('runInvitationReview("approve")');
  assert.equal(ui.run("invitationSelectedApplications.size"), 2);
  assert.equal(ui.run("invitationOperation"), false);
  assert.match(ui.node("invitation-detail-message").textContent, /群组已归档/);
});

test("Owner bootstrap and recovery links keep both original credential flows", async () => {
  for (const kind of ["owner_bootstrap", "recovery"]) {
    for (const method of ["password", "passkey"]) {
      const ui = dashboard((pathname) => {
        if (pathname.endsWith("/inspect")) return {...invitation, kind};
        if (pathname.endsWith("/begin")) return {flow_id: "flow"};
        return {status: "approved", recovery_codes: ["bootstrap-recovery-code"]};
      });
      ui.context.location.hash = "#token=legacy-token&kind=group";
      ui.run('createPasskey = async () => ({id: "credential"});');
      await ui.run("configureInvitationView()");
      assert.equal(ui.run("invitationKind"), kind);
      assert.equal(ui.node("registration-notice").classList.contains("hidden"), kind === "recovery");
      if (kind === "owner_bootstrap") {
        assert.equal(ui.node("join-form").querySelector().disabled, true);
        ui.confirmNotice();
      }
      assert.equal(ui.node("join-form").querySelector().disabled, false);
      ui.node("join-form").mockData = [["login_method", method], ["password", "new-password"], ["password_confirmation", "new-password"]];
      if (kind === "owner_bootstrap") ui.node("join-form").mockData.push(["username", "first-owner"], ["display_name", "Owner"]);
      await ui.run('register({currentTarget: byId("join-form")})');
      const firstRegistration = ui.calls[1];
      assert.equal(firstRegistration.pathname, method === "passkey" ? "/auth/register/begin" : kind === "recovery" ? "/auth/password/recovery" : "/auth/password/register");
      assert.equal(JSON.parse(firstRegistration.options.body).invitation_token, "legacy-token");
      assert.deepEqual(JSON.parse(ui.calls.at(-1).options.body).notice, kind === "recovery" ? undefined : registrationNotice);
      ui.secrets[0][3]();
      assert.equal(ui.redirects.at(-1), "/#signed-in");
    }
  }
});

test("full, expired and revoked group invitations retain confirmation for an existing application", async () => {
  for (const status of ["full", "expired", "revoked"]) {
    const ui = dashboard((pathname) => {
      if (pathname.endsWith("/inspect")) return {...invitation, kind: "group", status};
      if (pathname === "/admin/state") return {user: {id: "member", username: "alice"}};
      return {status: "pending"};
    });
    ui.context.location.hash = "#token=used-group-token";
    await ui.run("configureInvitationView()");
    assert.equal(ui.node("group-invitation-join").classList.contains("hidden"), false);
    assert.match(ui.node("group-invitation-help").textContent, /无法提交新申请/);
    await ui.run("joinInvitedGroup()");
    assert.match(ui.node("group-invitation-title").textContent, /等待管理员审核/);
  }
});

test("legacy consumed recovery and Owner invitation status follows server metadata", () => {
  const ui = dashboard();
  for (const kind of ["owner_bootstrap", "recovery"]) assert.equal(ui.run(`invitationStatus(${JSON.stringify({...invitation, kind, used_count: 0, status: "full"})})`), "名额已满");
});

test("manual entry accepts codes and same-origin invitation links without navigating or storing input", () => {
  const ui = dashboard();
  const code = "cgi_v1_" + "A".repeat(43);
  const link = "https://gateway.test/join#token=" + code;
  for (const input of [code, "  " + code + " ", link, link + "&kind=group", link + "\n\n邀请码：" + code, "https://gateway.test/join#" + code]) {
    assert.equal(ui.run("parseInvitationInput(" + JSON.stringify(input) + ")"), code);
  }
  for (const input of ["", "有误", "https://wrong.test/join#token=" + code, "https://gateway.test/wrong#token=" + code,
    "https://gateway.test/join?token=" + code, "http://gateway.test/join#token=" + code, "https://user@gateway.test/join#token=" + code,
    link + "&token=other", link + "\n\n邀请码：other"]) {
    assert.equal(ui.run("parseInvitationInput(" + JSON.stringify(input) + ")"), "");
  }
  assert.equal(ui.calls.length, 0);
  assert.equal(ui.redirects.length, 0);
});

test("unusable or unknown invitations never enable the registration form or an auth write", async () => {
  for (const kind of ["member", "recovery", "owner_bootstrap"]) {
    for (const status of ["expired", "revoked", "full", "unexpected", undefined]) {
      const ui = dashboard(() => ({...invitation, kind, status}));
      await ui.run('configureInvitationView("private-token")');
      assert.equal(ui.node("join-form").classList.contains("hidden"), true);
      assert.equal(ui.node("join-form").querySelector().disabled, true);
      assert.equal(ui.node("invitation-entry").classList.contains("hidden"), false);
      assert.doesNotMatch(ui.node("join-help").textContent, /private-token/);
      await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'));
      assert.deepEqual(ui.calls.map((call) => call.pathname), ["/auth/invitations/inspect"]);
    }
  }
});

test("a stale invitation response cannot overwrite a newer code or reopen registration", async () => {
  const pending = deferred();
  const ui = dashboard((_, options) => JSON.parse(options.body).invitation_token === "older" ? pending.promise : {...invitation, status: "revoked"});
  const old = ui.run('configureInvitationView("older")');
  assert.equal(ui.node("join-form").classList.contains("hidden"), true);
  await ui.run('configureInvitationView("newer")');
  pending.resolve(invitation);
  await old;
  assert.match(ui.node("join-help").textContent, /撤销/);
  assert.equal(ui.run("invitationToken"), "");
  assert.equal(ui.node("join-form").classList.contains("hidden"), true);
});

test("username rules apply before registration and preserve normalized valid login names", async () => {
  const ui = dashboard(() => ({status: "pending", recovery_codes: []}));
  ui.run("prepareJoinNotice()");
  ui.confirmNotice();
  const form = ui.node("join-form");
  for (const name of ["a1", "1test", "test .", "某用户", "aa".repeat(17), "   ", "  Test_01-x  "]) {
    ui.run('invitationToken = "check"; inspectedInvitation = {status: "active"};');
    form.mockData = [["username", name], ["display_name", "姓名"], ["login_method", "password"], ["password", "secret-1"], ["password_confirmation", "secret-1"]];
    form.elements.username.value = name;
    ui.run('checkJoinUsername(byId("join-form").elements.username)');
    if (name.includes("Test_01")) {
      assert.equal(form.elements.username.validationMessage, "");
      await ui.run('register({currentTarget: byId("join-form")})');
      assert.equal(JSON.parse(ui.calls[0].options.body).username, "test_01-x");
    } else {
      assert.match(form.elements.username.validationMessage, /用户名/);
      await assert.rejects(ui.run('register({currentTarget: byId("join-form")})'), /用户名/);
      assert.equal(ui.calls.length, 0);
    }
  }
});
