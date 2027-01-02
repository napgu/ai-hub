"use strict";

// Synthetic browser fixtures only; no database or upstream account is contacted.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const {acceptNotices, notice} = require("./registration_notices_browser.cjs");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const owner = {user: {id: "owner", username: "owner", display_name: "团队管理员", role: "owner", status: "active"}, recent_verification_required: false, recently_verified: false, login_methods: {password: true}, projects: [], api_keys: [], passkeys: []};
const member = {...owner, user: {id: "member", username: "alice", display_name: "林舟", role: "member", status: "active"}};
const group = {id: "design", name: "产品设计团队", members: [], period: "month", limit_usd: "100", used_usd: "0", remaining_usd: "100"};
const base = {kind: "member", group_id: null, group_name: "", created_at: "2026-09-29T12:00:00Z", expires_at: "2099-10-01T12:00:00Z", max_uses: 20, used_count: 3, requires_approval: true};
const makeApplication = (index) => ({id: `application-${index}`, invitation_id: "invite-member", user_id: `user-${index}`, username: `applicant-${index}`, display_name: `新同事 ${index}`, registered_at: "2026-09-29T13:00:00Z", applied_at: "2026-09-29T13:02:00Z", status: "pending"});

async function checkUnavailableNotices(page) {
  let release;
  const held = new Promise((resolve) => {release = resolve;});
  await page.route("**/notices", async (route) => {
    await held;
    await route.fulfill({status: 503, body: "unavailable"});
  }, {times: 1});
  const block = page.locator("#registration-notice");
  const submit = page.locator("#join-form button[type=submit]");
  const boxes = block.locator('input[type="checkbox"]');
  try {
    for (const box of await boxes.all()) await box.check();
    assert.ok(await submit.isDisabled(), "no submission until the version is available");
  } finally { release(); }
  await block.getByText(/加载失败/).waitFor();
  assert.ok(await submit.isDisabled());
  await block.getByRole("button", {name: "重新加载须知"}).click();
  await page.locator("#join-form button[type=submit]:enabled").waitFor();
  // The reader is optional. Opening and closing it never accepts a statement.
  await boxes.first().uncheck();
  const reader = page.locator("#notice-reader");
  const body = reader.locator("#notice-reader-body");
  for (const id of notice.documents) {
    await block.locator('[data-notice-doc="' + id + '"]').click();
    await body.locator("article").waitFor();
    assert.match(await reader.locator("h2").first().innerText(), /v1\.1/);
    assert.ok(await body.evaluate(node => node.scrollWidth <= node.clientWidth + 1), id + " fits the reader");
    await reader.locator("[data-notice-close]").click();
    await reader.waitFor({state: "hidden"});
    assert.ok(await submit.isDisabled());
    assert.equal(await boxes.first().isChecked(), false);
  }
  await boxes.first().check();
  assert.ok(await submit.isEnabled());
}

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1080}, locale: "zh-CN"});
    const errors = [], writes = [], inspections = [];
    const invitations = [{...base, id: "invite-member", pending_count: 3}, {...base, id: "invite-group", kind: "group", group_id: group.id, group_name: group.name, used_count: 0}];
    for (let i = 1; i <= 51; i++) {
      invitations.push({...base, id: `old-${i}`, status: "expired", expires_at: "2020-10-01T12:00:00Z", used_count: 1, pending_count: i === 49 ? 1 : 0});
    }
    let applications = [makeApplication(1), makeApplication(2), makeApplication(3)];
    let authenticated = false, currentKind = "group", currentStatus = "active", reviewDelay = false, joinDelay = false, releaseReview, releaseJoin;
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (event) => { if (/is not focusable/.test(event.text())) errors.push(event.text()); });
    page.on("dialog", (dialog) => dialog.accept());
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      assert.ok(!url.search.includes("cgi_v1_"), "invitation codes never appear in query parameters");
      if (["/", "/manage", "/join", "/recover"].includes(url.pathname)) return send(dashboardAsset("index.html"), 200, "text/html");
      if (url.pathname === "/notices") return send(dashboardAsset("notices.html"), 200, "text/html");
      if (url.pathname === "/auth/oidc/config") return send({enabled: true});
      if (url.pathname === "/site/community") return send({community: null});
      if (url.pathname === "/public/gateway-status") return send({enabled: true});
      if (url.pathname === "/static/style.css") return send(dashboardAsset("style.css"), 200, "text/css");
      if (url.pathname === "/static/theme.js") return send(dashboardAsset("theme.js"), 200, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(dashboardAsset("favicon.svg"), 200, "image/svg+xml");
      if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/admin/state") return authenticated ? send(member) : send({error: {code: "session_required", message: "请登录"}}, 401);
      if (url.pathname === "/admin/groups") return send({groups: [group]});
      if (url.pathname === "/admin/invitations" && request.method() === "GET") {
        assert.equal(url.searchParams.get("limit"), "50");
        const includeExpired = url.searchParams.get("include_expired"), kind = url.searchParams.get("kind"), offset = Number(url.searchParams.get("offset"));
        assert.ok(["false", "true"].includes(includeExpired));
        const pendingOnly = url.searchParams.get("pending_only") === "true";
        const filtered = invitations.filter((item) => (!kind || item.kind === kind) && (includeExpired === "true" || item.status !== "expired") && (!pendingOnly || item.pending_count));
        const pending_total = invitations.reduce((sum, item) => sum + (item.pending_count || 0), 0);
        return send({invitations: filtered.slice(offset, offset + 50), pending_total, limit: 50, offset});
      }
      if (url.pathname === "/admin/invitations" && request.method() === "POST") {
        const body = request.postDataJSON(); writes.push({path: url.pathname, body});
        const created = {...base, ...body, id: "invite-created", group_name: body.group_id ? group.name : "", used_count: 0};
        invitations.push(created);
        return send({...created, token: "only-once-invite-token", link: "http://127.0.0.1:8765/join#token=only-once-invite-token"});
      }
      if (/\/admin\/invitations\/[^/]+\/applications/.test(url.pathname)) {
        assert.equal(url.searchParams.get("limit"), "50");
        if (url.pathname.includes("/old-")) {
          const id = url.pathname.split("/")[3], pending = invitations.find((item) => item.id === id).pending_count;
          const rows = pending ? [{...makeApplication(6), invitation_id: id}] : [];
          return send({applications: rows, limit: 50, offset: 0});
        }
        return send({applications: url.pathname.includes("invite-member") ? applications : [], limit: 50, offset: 0});
      }
      if (url.pathname.endsWith("/review")) {
        const body = request.postDataJSON(); writes.push({path: url.pathname, body});
        if (reviewDelay) await new Promise((resolve) => { releaseReview = resolve; });
        if (url.pathname.includes("/old-49/")) {
          assert.deepEqual(body.application_ids, ["application-6"]);
          invitations[50].pending_count = 0;
          return send({updated_count: 1});
        }
        applications = body.decision === "approve" ? applications.map((item) => body.application_ids.includes(item.id) ? {...item, status: "approved", reviewed_at: "2026-09-30T08:00:00Z"} : item) : applications.filter((item) => !body.application_ids.includes(item.id));
        invitations[0].used_count = applications.length;
        invitations[0].pending_count = applications.filter((item) => item.status === "pending").length;
        return send({updated_count: body.application_ids.length});
      }
      if (url.pathname.endsWith("/revoke")) {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        invitations.find((item) => url.pathname.includes(item.id)).revoked_at = "2026-09-30T08:00:00Z";
        return send({ok: true});
      }
      if (url.pathname === "/auth/invitations/inspect") {
        assert.ok(request.postDataJSON().invitation_token);
        inspections.push(request.postDataJSON().invitation_token);
        if (currentStatus === "offline") return route.abort("failed");
        if (currentStatus === "invalid") return send({error: {code: "invitation_invalid", message: "invalid " + inspections.at(-1)}}, 400);
        return send({...base, status: currentStatus, kind: currentKind, group_id: currentKind === "group" ? group.id : null, group_name: currentKind === "group" ? group.name : ""});
      }
      if (url.pathname === "/auth/password/login" || url.pathname === "/auth/login/finish") {
        writes.push({path: url.pathname, body: request.postDataJSON()}); authenticated = true; return send({ok: true});
      }
      if (url.pathname === "/auth/login/begin" || url.pathname === "/auth/register/begin") {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        return send({flow_id: "fake-passkey-flow"});
      }
      if (url.pathname === "/auth/password/recovery") {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        return send({recovery_codes: ["RECOVERY-FIXTURE"]});
      }
      if (url.pathname === "/auth/recovery/begin") {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        return send({flow_id: "fake-recovery-flow"});
      }
      if (url.pathname === "/auth/recovery/finish") return send({recovery_codes: ["RECOVERY-FIXTURE"]});
      if (url.pathname === "/auth/password/register" || url.pathname === "/auth/register/finish") {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        return send({status: "pending", requires_approval: true, recovery_codes: ["SAVE-THIS-RECOVERY-CODE"]});
      }
      if (url.pathname === "/auth/invitations/join") {
        writes.push({path: url.pathname, body: request.postDataJSON()});
        if (joinDelay) await new Promise((resolve) => { releaseJoin = resolve; });
        return send({status: "pending", application: {id: "joined-application", status: "pending"}});
      }
      if (url.pathname === "/auth/logout") { authenticated = false; return send({ok: true}); }
      throw new Error(`Unexpected mocked request: ${request.method()} ${url.pathname}`);
    });
    await serveDashboardArt(page);

    await page.goto("http://127.0.0.1:8765/manage#invitations");
    await page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); }, owner);
    await page.waitForFunction(() => invitationList.length === 2 && !invitationListLoading);
    const expired = page.getByLabel("显示已过期邀请");
    const listToggle = page.locator("#invitation-browser > summary");
    const cards = page.locator(".invitation-card");
    assert.equal(await expired.isChecked(), false);
    assert.equal(await page.locator("#invitations-pending-count").textContent(), "4 条");
    assert.equal(await cards.locator("details[open]").count(), 0);
    assert.match(await cards.first().innerText(), /待审 3 人/);
    assert.equal(await cards.first().locator("dl").isVisible(), false);
    await cards.first().locator("summary").click();
    assert.match(await cards.first().locator("dl").innerText(), /到期时间/);
    await page.screenshot({path: path.join(screenshots, "invitation-list-desktop.png"), fullPage: true});
    await page.setViewportSize({width: 390, height: 844});
    await page.screenshot({path: path.join(screenshots, "invitation-list-mobile.png"), fullPage: true});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));

    // A full page must not push the application list out of reach on mobile.
    const kind = page.locator("#invitations-filter select[name=kind]");
    await kind.selectOption("member");
    await expired.check();
    await page.waitForFunction(() => invitationList.length === 50 && !invitationListLoading);
    assert.match(await cards.last().innerText(), /已过期/);
    await cards.last().locator("summary").click();
    await cards.last().getByRole("button").click();
    await page.getByLabel("选择 applicant-6 的申请").waitFor();
    assert.equal(await page.locator("#invitation-browser").evaluate((node) => node.open), false);
    assert.ok(await page.evaluate(() => {
      const title = byId("invitation-detail-title");
      return document.activeElement === title && title.getBoundingClientRect().top >= document.querySelector(".workspace-header").getBoundingClientRect().bottom &&
        byId("invitation-applications").getBoundingClientRect().top < window.innerHeight;
    }));
    assert.equal(await page.getByRole("button", {name: "批准 applicant-6 的申请"}).isEnabled(), true);
    await listToggle.click();
    assert.equal(await cards.locator("details[open]").count(), 0);
    await page.locator("#invitations-next").click();
    await page.waitForFunction(() => invitationOffset === 50 && !invitationListLoading);
    await cards.last().getByRole("button").click();
    await page.waitForFunction(() => selectedInvitation?.id === "old-51" && !invitationApplicationsLoading);
    await listToggle.click();
    assert.equal(await cards.count(), 2);
    assert.equal(await kind.inputValue(), "member");
    assert.equal(await expired.isChecked(), true);
    await kind.selectOption("");
    await expired.uncheck();
    await page.waitForFunction(() => invitationOffset === 0 && !invitationListLoading);
    assert.equal(await cards.count(), 2);
    assert.equal(await page.locator("#invitation-detail").isVisible(), false);
    await page.setViewportSize({width: 1440, height: 1080});
    await page.locator("#invitation-create").click();
    await page.locator('#invitation-form input[name="max_uses"]').fill("6");
    await page.locator('#invitation-form input[name="requires_approval"]').check();
    await page.locator('#invitation-form input[name="expires_at"]').fill("2099-10-01T12:00");
    await page.locator('#invitation-form button[type="submit"]').click();
    await page.locator("#secret-dialog[open]").waitFor();
    assert.match(await page.locator("#secret-value").textContent(), /only-once-invite-token/);
    assert.equal(writes[0].body.max_uses, 6);
    assert.equal(writes[0].body.requires_approval, true);
    await page.locator("#save-secret").click();
    await page.waitForFunction(() => byId("secret-value").textContent === "");
    assert.equal(await page.locator("#secret-value").textContent(), "");
    assert.equal((await page.locator("body").innerText()).includes("only-once-invite-token"), false);

    await page.getByRole("button", {name: "查看 成员注册 invite-member 的申请", exact: true}).click();
    await page.getByLabel("选择 applicant-1 的申请", {exact: true}).check();
    await page.getByLabel("选择 applicant-2 的申请", {exact: true}).check();
    await page.locator("#invitation-approve").click();
    await page.waitForFunction(() => invitationApplications.filter((item) => item.status === "approved").length === 2 && !invitationOperation);
    assert.deepEqual(writes.at(-1).body.application_ids, ["application-1", "application-2"]);
    assert.equal(await cards.first().isVisible(), false);
    await cards.first().getByText("待审 1 人").waitFor({state: "attached"});
    await page.getByRole("button", {name: "拒绝 applicant-3 的申请", exact: true}).click();
    await page.waitForFunction(() => invitationApplications.length === 2 && !invitationOperation);
    assert.match(await page.locator("#invitation-detail-summary").textContent(), /2 \/ 20/);
    await page.locator("#invitation-revoke").click();
    await page.waitForFunction(() => Boolean(selectedInvitation.revoked_at) && !invitationOperation);
    assert.equal(await page.locator("#invitation-revoke").isDisabled(), true);

    // Only the expired invitation in position 51 still has a pending review.
    await page.setViewportSize({width: 390, height: 844});
    await kind.selectOption("group");
    await page.locator('#invitations-filter button[type="submit"]').click();
    await page.waitForFunction(() => invitationList.length === 1 && !invitationListLoading);
    assert.equal(await page.locator("#invitations-pending-count").textContent(), "1 条");
    await page.locator("#invitations-pending").click();
    await page.waitForFunction(() => invitationList[0]?.id === "old-49" && !invitationListLoading);
    assert.equal(await cards.count(), 1);
    assert.equal(await kind.isVisible(), false);
    assert.match(await cards.first().innerText(), /已过期/);
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
    await page.screenshot({path: path.join(screenshots, "invitation-pending-mobile.png"), fullPage: true});
    await cards.first().getByRole("button").click();
    await page.getByRole("button", {name: "批准 applicant-6 的申请"}).click();
    await page.getByText("暂无待审核申请。").waitFor();
    assert.equal(await page.locator("#invitations-pending-count").textContent(), "0 条");
    assert.equal(await page.locator("#invitation-detail").isVisible(), false);
    await page.locator("#invitations-browse").click();
    await page.waitForFunction(() => !invitationListLoading);
    assert.equal(await kind.inputValue(), "group");
    assert.equal(await expired.isChecked(), false);
    await kind.selectOption("");
    await page.setViewportSize({width: 1440, height: 1080});

    // Restock fixture applications for useful approval screenshots, including after expiry/revocation.
    applications.push(makeApplication(4), makeApplication(5));
    invitations[0].pending_count = 2;
    await page.evaluate(() => loadInvitations());
    await page.getByRole("button", {name: "查看 成员注册 invite-member 的申请", exact: true}).click();
    await page.waitForFunction(() => !invitationApplicationsLoading);
    await page.evaluate(() => {byId("content").focus({preventScroll: true}); window.scrollTo(0, 0);});
    await page.screenshot({path: path.join(screenshots, "invitations-desktop.png"), fullPage: true});
    await page.setViewportSize({width: 390, height: 844});
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.screenshot({path: path.join(screenshots, "invitations-mobile.png"), fullPage: true});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
    await page.setViewportSize({width: 1440, height: 1080});
    await page.evaluate((value) => {managedGroup = value; location.hash = "groups"; show("group-detail"); syncGroupControls();}, group);
    await page.locator("#group-invitation-create").click();
    await page.locator("#invitation-dialog[open]").waitFor();
    assert.equal(await page.locator('#invitation-form select[name="kind"]').inputValue(), "group");
    assert.equal(await page.locator('#invitation-form select[name="group_id"]').inputValue(), group.id);
    assert.equal(await page.locator('#invitation-form select[name="group_id"]').isDisabled(), true);
    await page.locator('#invitation-form button[data-close]').click();

    // Late review responses must not repopulate a cleared owner session.
    await page.evaluate(() => {location.hash = "invitations";});
    await listToggle.click();
    await page.getByRole("button", {name: "查看 成员注册 invite-member 的申请", exact: true}).click();
    reviewDelay = true;
    await page.getByRole("button", {name: "批准 applicant-4 的申请", exact: true}).click();
    await page.waitForFunction(() => invitationOperation);
    await page.evaluate(() => {loggingOut = true; identityGeneration++; resetInvitationManagement(); state = null;});
    while (!releaseReview) await new Promise((resolve) => setTimeout(resolve, 10));
    releaseReview();
    await page.waitForTimeout(100);
    assert.equal(await page.evaluate(() => invitationApplications.length), 0);
    assert.equal(await page.locator("#invitation-applications").textContent(), "");
    reviewDelay = false;

    for (const method of ["password", "passkey"]) {
      authenticated = false; currentKind = "group";
      await page.goto(`http://127.0.0.1:8765/join?scenario=group-${method}#token=group-private-token&kind=member`);
      await page.evaluate(async () => {getPasskey = async () => ({id: "credential"}); await start();});
      assert.equal(new URL(page.url()).hash, "");
      assert.equal(await page.evaluate(() => invitationToken), "group-private-token");
      assert.equal(await page.locator("#join-view").isVisible(), false);
      assert.equal(await page.locator("#login-view").isVisible(), true);
      assert.equal(await page.locator("#registration-notice").isVisible(), false);
      await page.locator("#show-local-login").click();
      assert.equal(await page.evaluate(() => invitationToken), "group-private-token");
      if (method === "password") {
        await page.locator('#password-login-form input[name="username"]').fill("alice");
        await page.locator('#password-login-form input[name="password"]').fill("correct-password");
        await page.locator('#password-login-form button[type="submit"]').click();
      } else {
        await page.locator('#password-login-form input[name="password"]').fill("unused-password");
        await page.locator("#login").click();
      }
      await page.locator("#group-invitation-join").waitFor({state: "visible"});
      assert.equal(await page.locator('#password-login-form input[name="password"]').inputValue(), "");
      assert.match(await page.locator("#group-invitation-account").textContent(), /alice/);
      assert.equal(await page.evaluate(() => invitationToken), "group-private-token");
      assert.equal(await page.locator("#login-view").isVisible(), false);
      if (method === "password") {
        await page.setViewportSize({width: 390, height: 844});
        await page.screenshot({path: path.join(screenshots, "group-invitation-mobile.png"), fullPage: true});
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
      }
      await page.locator("#group-invitation-join").click();
      await page.waitForFunction(() => invitationToken === "");
      assert.equal(writes.at(-1).body.invitation_token, "group-private-token");
      assert.match(await page.locator("#group-invitation-title").textContent(), /等待管理员审核/);
    }

    for (const method of ["password", "passkey"]) {
      authenticated = false; currentKind = "member";
      await page.goto(`http://127.0.0.1:8765/join?scenario=register-${method}#token=member-private-token`);
      await page.evaluate(async () => {bindUI(); createPasskey = async () => ({id: "credential"}); await configureInvitationView();});
      await page.locator('#join-form input[name="username"]').fill("new-member");
      await page.locator('#join-form input[name="display_name"]').fill("新同事");
      await page.locator(`#join-form input[name="login_method"][value="${method}"]`).check();
      if (method === "password") {
        await page.locator('#join-form input[name="password"]').fill("new-password");
        await page.locator('#join-form input[name="password_confirmation"]').fill("new-password");
      }
      const before = writes.length;
      await acceptNotices(page, page.locator("#join-form"));
      assert.equal(writes.length, before, "unchecked notices block registration and Passkey prompts");
      await page.locator('#join-form button[type="submit"]').click();
      await page.locator("#secret-dialog[open]").waitFor();
      const profile = {username: "new-member", display_name: "新同事", invitation_token: "member-private-token"};
      assert.deepEqual(writes.slice(before), method === "password" ? [
        {path: "/auth/password/register", body: {...profile, password: "new-password", notice}},
      ] : [
        {path: "/auth/register/begin", body: profile},
        {path: "/auth/register/finish", body: {flow_id: "fake-passkey-flow", credential: {id: "credential"}, notice}},
      ]);
      assert.match(await page.locator("#secret-value").textContent(), /SAVE-THIS-RECOVERY-CODE/);
      await page.locator("#save-secret").click();
      await page.waitForFunction(() => byId("secret-value").textContent === "");
      assert.equal(await page.locator("#registration-pending-view").isVisible(), true);
      assert.equal(await page.locator("#login-view").isVisible(), false);
      assert.equal(await page.locator("#secret-value").textContent(), "");
      assert.equal(new URL(page.url()).pathname, "/join");
    }

    // A join response arriving after explicit logout cannot restore invitation context.
    currentKind = "group"; authenticated = true; joinDelay = true;
    await page.goto("http://127.0.0.1:8765/join?scenario=logout#token=old-group-token");
    await page.evaluate(async () => {bindUI(); await configureInvitationView();});
    await page.locator("#group-invitation-join").click();
    while (!releaseJoin) await new Promise((resolve) => setTimeout(resolve, 10));
    await page.locator("#group-invitation-logout").click();
    await page.waitForURL("http://127.0.0.1:8765/");
    releaseJoin();
    await page.waitForTimeout(100);
    assert.equal(await page.evaluate(() => invitationToken), "");
    assert.equal(await page.locator("#group-invitation-view").isVisible(), false);

    // Exercise the real signed-out start path, including the no-token state
    // reached from the login footer or after reloading a sanitized link.
    const origin = "http://127.0.0.1:8765";
    const code = "cgi_v1_" + "A".repeat(43);
    currentKind = "member";
    await page.setViewportSize({width: 320, height: 780});
    await page.evaluate(() => start());
    await page.locator("#show-local-login").click();
    await page.getByRole("link", {name: "已有邀请码"}).click();
    await page.waitForURL(origin + "/join");
    await page.evaluate(() => start());
    const input = page.locator("#invitation-input");
    const join = page.locator("#join-form");
    const enterCode = async (value) => {
      await input.fill(value);
      await input.press("Enter");
    };
    assert.equal(await join.isVisible(), false);
    const previous = inspections.length;
    await enterCode("https://other.invalid/join#token=" + code);
    await page.locator("#invitation-input-error").waitFor();
    assert.equal(inspections.length, previous);
    assert.equal(await input.inputValue(), "");

    for (const [status, message] of [["expired", "已过期"], ["revoked", "已撤销"], ["full", "名额已满"], ["invalid", "邀请无效"], ["offline", "重新检查"]]) {
      currentStatus = status;
      await enterCode(code);
      await page.locator("#join-help").filter({hasText: message}).waitFor();
      assert.equal(inspections.at(-1), code);
      assert.equal(await join.isVisible(), false);
      assert.equal(await join.locator("button[type=submit]").isDisabled(), true);
      assert.equal(page.url(), origin + "/join");
      assert.equal(await input.inputValue(), "");
      assert.equal(await page.evaluate((value) => [document.documentElement.outerHTML, JSON.stringify(history.state), JSON.stringify(localStorage), JSON.stringify(sessionStorage)].some((text) => text.includes(value)), code), false);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (status === "expired") await page.screenshot({path: path.join(screenshots, "invite-expired-mobile.png"), fullPage: true});
    }
    currentStatus = "active";
    await page.locator("#invitation-retry").click();
    await join.waitFor();
    assert.equal(inspections.at(-1), code);
    assert.equal(await input.isVisible(), false);
    assert.equal(await join.locator("#registration-notice").isVisible(), true);
    assert.equal(await join.locator("button[type=submit]").isDisabled(), true);
    await page.evaluate(() => { webAuthnSupported = () => false; applyWebAuthnSupport(); });
    for (const form of [join, page.locator("#recover-form")]) {
      assert.ok(await form.locator('[name="login_method"][value="passkey"]').isDisabled());
      assert.ok(await form.locator('[name="login_method"][value="password"]').isChecked());
      assert.ok(await form.locator('[name="password"]').isEnabled());
    }
    currentKind = "owner_bootstrap";
    await page.reload();
    await page.evaluate(() => start());
    await enterCode(code);
    await join.waitFor();
    assert.equal(await join.locator("#registration-notice").isVisible(), true);
    assert.equal(await join.locator("button[type=submit]").isDisabled(), true);
    await checkUnavailableNotices(page);
    currentKind = "recovery";
    currentStatus = "full";
    await page.reload();
    await page.evaluate(() => start());
    await enterCode(code);
    await page.locator("#join-help").filter({hasText: "已使用"}).waitFor();
    assert.equal(await join.isVisible(), false);
    currentStatus = "active";
    await enterCode(code);
    await join.waitFor();
    await join.locator('[name="login_method"][value="password"]').check();
    assert.match(await page.locator("#join-title").textContent(), /设置新的登录凭据/);
    assert.equal(await join.locator('[name="username"]').isDisabled(), true);
    assert.equal(await join.locator('[name="password"]').isEnabled(), true);
    assert.equal(await join.locator("#registration-notice").isVisible(), false);
    await join.locator('[name="password"]').fill("recovered-password");
    await join.locator('[name="password_confirmation"]').fill("recovered-password");
    await join.locator("button[type=submit]").click();
    await page.locator("#secret-dialog[open]").waitFor();
    assert.deepEqual(writes.at(-1), {path: "/auth/password/recovery", body: {invitation_token: code, password: "recovered-password"}});
    currentKind = "member";
    await page.reload();
    await page.evaluate(() => start());
    assert.match(await page.locator("#join-help").innerText(), /重新打开原邀请链接/);
    assert.equal(await input.inputValue(), "");
    await enterCode(origin + "/join#token=" + code + "&kind=group");
    await join.waitFor();
    assert.equal(inspections.at(-1), code);
    assert.equal(await input.inputValue(), "");
    assert.equal(page.url(), origin + "/join");
    const username = join.locator('[name="username"]');
    await username.fill("123");
    assert.equal(await username.getAttribute("aria-invalid"), "true");
    assert.match(await page.locator("#join-username-error").innerText(), /英文字母开头/);
    await page.screenshot({path: path.join(screenshots, "invite-username-mobile.png"), fullPage: true});
    await username.fill(" Test_user ");
    assert.equal(await username.getAttribute("aria-invalid"), "false");
    await join.locator('[name="display_name"]').fill("用户");

    // An incomplete password must not make a hidden input block Passkey.
    for (const form of [join, page.locator("#recover-form")]) {
      if (form !== join) {
        await page.goto(origin + "/recover");
        await page.evaluate(() => start());
        await form.locator('[name="username"]').fill("test_user");
        await form.locator('[name="recovery_code"]').fill("synthetic-recovery-code");
      }
      await page.evaluate(() => {createPasskey = async () => ({id: "fixture"});});
      const password = form.locator('[name="password"]');
      await form.locator('[name="login_method"][value="password"]').check();
      await password.pressSequentially("123");
      assert.equal(await password.evaluate((field) => field.validity.tooShort), true);
      await form.locator('[name="login_method"][value="passkey"]').check();
      assert.equal(await password.isDisabled(), true);
      assert.equal(await password.inputValue(), "");
      if (form === join) await acceptNotices(page, form);
      assert.equal(await form.evaluate((target) => target.checkValidity()), true);
      const begin = page.waitForRequest((request) => request.url() === origin + (form === join ? "/auth/register/begin" : "/auth/recovery/begin"));
      await form.locator("button[type=submit]").click();
      const body = (await begin).postDataJSON();
      assert.equal(body.username, "test_user");
      assert.equal("password" in body || "password_confirmation" in body, false);
      assert.equal("notice" in body, false);
      await page.locator("#secret-dialog[open]").waitFor();
    }
    await page.goto(origin + "/notices");
    await page.getByRole("button", {name: "星夜模式"}).click();
    assert.equal(await page.locator("html").getAttribute("data-theme"), "dark");
    for (const id of notice.documents) {
      await page.locator(`#notices nav a[href="#${id}"]`).click();
      assert.equal(new URL(page.url()).hash, "#" + id);
      assert.equal(await page.locator("article:target").getAttribute("id"), id);
    }
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    assert.deepEqual(errors, []);
    console.log("Invitation browser regressions passed (desktop, mobile, approval, both authentication methods, and stale responses).");
  } finally { await browser.close(); }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
