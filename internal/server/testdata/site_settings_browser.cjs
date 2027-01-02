"use strict";

// Synthetic fixtures only: the QR-like images are generated noise, not real
// group or payment codes, and no account, balance or credential is used.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const zlib = require("node:zlib");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt, trendFixture} = require("./dashboard-assets.cjs");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const origin = "http://127.0.0.1:8765";
const output = process.env.SCREENSHOT_DIR || "/tmp/gateway-site-settings-screenshots";

// A grayscale PNG with three finder squares and seeded noise. It only looks
// like a QR code and decodes to nothing.
function syntheticCode(seed, cell = 8) {
  const modules = 25, border = 2, cells = modules + border * 2, size = cells * cell;
  const finders = [[0, 0], [modules - 7, 0], [0, modules - 7]];
  let state = seed;
  const random = () => ((state = (state * 1103515245 + 12345) >>> 0) >>> 16) & 1;
  const dark = (x, y) => {
    for (const [fx, fy] of finders) {
      if (x < fx - 1 || y < fy - 1 || x > fx + 7 || y > fy + 7) continue;
      const dx = x - fx, dy = y - fy;
      if (dx < 0 || dy < 0 || dx > 6 || dy > 6) return false;
      return dx === 0 || dy === 0 || dx === 6 || dy === 6 || (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4);
    }
    return random() === 1;
  };
  const grid = Array.from({length: cells}, (_, y) => Array.from({length: cells}, (_, x) => {
    const mx = x - border, my = y - border;
    return mx >= 0 && my >= 0 && mx < modules && my < modules && dark(mx, my);
  }));
  const raw = Buffer.alloc((size + 1) * size);
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) raw[y * (size + 1) + 1 + x] = grid[Math.floor(y / cell)][Math.floor(x / cell)] ? 24 : 255;
  }
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type), data]), length = Buffer.alloc(4), crc = Buffer.alloc(4);
    length.writeUInt32BE(data.length);
    crc.writeUInt32BE(zlib.crc32(body));
    return Buffer.concat([length, body, crc]);
  };
  const header = Buffer.alloc(13);
  header.writeUInt32BE(size, 0);
  header.writeUInt32BE(size, 4);
  header[8] = 8;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", header), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

const owner = {id: "synthetic-owner", username: "miao", display_name: "水源喵", role: "owner", status: "active"};
const member = {id: "synthetic-member", username: "lin", display_name: "林同学", role: "member", status: "active"};
const session = (user) => ({user, recently_verified: true, login_methods: {password: true}, projects: [], api_keys: [], passkeys: []});
const gateway = {enabled: true, revision: 1, updated_at: "2026-11-03T08:00:00Z"};
const site = {revision: 1, updated_at: "2026-11-03T08:00:00Z", images: {}, settings: {
  community_enabled: false, community_title: "", community_qq_group: "", community_join_url: "", community_note: "",
  recharge_enabled: false, recharge_contact: "", recharge_note: "",
}};
const imageBytes = new Map(), writes = [];
let failNextSave = false;
let rechargeRate = "2.000000000000";
const labels = {recharge_wechat: "微信支付", recharge_alipay: "支付宝"};

function communityView() {
  if (!site.settings.community_enabled) return null;
  const qr = site.images.community_qr;
  return {title: site.settings.community_title, qq_group: site.settings.community_qq_group, join_url: site.settings.community_join_url,
    note: site.settings.community_note, qr_image: qr ? {...qr, url: qr.url.replace("/admin/site/", "/site/")} : null};
}

function rechargeView() {
  if (!site.settings.recharge_enabled) return null;
  return {guga_per_cny: rechargeRate, contact: site.settings.recharge_contact, note: site.settings.recharge_note,
    methods: Object.keys(labels).filter((slot) => site.images[slot]).map((slot) => ({slot, label: labels[slot], image: site.images[slot]}))};
}

async function routes(page) {
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(url.origin, origin);
    const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType,
      body: Buffer.isBuffer(body) || typeof body === "string" ? body : JSON.stringify(body)});
    if (["/", "/manage"].includes(url.pathname)) return send(dashboardAsset("index.html"), 200, "text/html");
    if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
    for (const [name, contentType] of [["style.css", "text/css"], ["theme.js", "application/javascript"], ["favicon.svg", "image/svg+xml"]]) {
      if (url.pathname === `/static/${name}`) return send(dashboardAsset(name), 200, contentType);
    }
    if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
    const image = url.pathname.match(/^\/(?:admin\/)?site\/images\/([a-z_]+)$/);
    if (image && request.method() === "GET") {
      return imageBytes.has(image[1]) ? send(imageBytes.get(image[1]), 200, "image/png") : send({error: {code: "site_image_not_found"}}, 404);
    }
    if (url.pathname === "/site/community") return send({community: communityView()});
    if (url.pathname === "/public/gateway-status") return send({enabled: gateway.enabled});
    if (url.pathname === "/admin/gateway-settings" && request.method() === "GET") return send(gateway);
    if (url.pathname === "/admin/gateway-settings" && request.method() === "PUT") {
      const {enabled, revision} = request.postDataJSON();
      assert.equal(revision, gateway.revision);
      assert.equal(enabled, !gateway.enabled);
      Object.assign(gateway, {enabled, revision: revision + 1});
      return send(gateway);
    }
    // A failure loading runtime policy must never prevent emergency recovery.
    if (url.pathname === "/admin/gateway-runtime") return send({error: {message: "运行设置不可用"}}, 503);
    if (url.pathname === "/admin/site") return send({community: communityView(), recharge: rechargeView()});
    if (url.pathname === "/admin/site-settings" && request.method() === "GET") return send(site);
    if (url.pathname === "/admin/site-settings" && request.method() === "PUT") {
      const {revision, ...settings} = request.postDataJSON();
      writes.push({path: url.pathname, body: {revision, ...settings}});
      if (failNextSave) {
        failNextSave = false;
        return send({error: {code: "internal_error", message: "设置保存失败"}}, 500);
      }
      if (revision !== site.revision) return send({error: {code: "site_settings_conflict", message: "站点设置已在其他页面修改"}}, 409);
      Object.assign(site, {revision: site.revision + 1, settings});
      return send(site);
    }
    const upload = url.pathname.match(/^\/admin\/site-settings\/images\/([a-z_]+)$/);
    if (upload && request.method() === "PUT") {
      assert.equal(request.headers()["content-type"], "image/png");
      const bytes = request.postDataBuffer();
      writes.push({path: url.pathname, bytes: bytes.length});
      imageBytes.set(upload[1], bytes);
      site.revision++;
      site.images[upload[1]] = {url: `/admin/site/images/${upload[1]}?v=${String(site.revision).padStart(16, "0")}`, width: 232, height: 232, updated_at: site.updated_at};
      return send(site);
    }
    if (url.pathname === "/admin/billing/me") {
      return send({user: member, subscriptions: [], cash_preferences: {priority: 100, charge_enabled: true}, cash_balance_usd: "3.5", ledger_entries: [], pagination: {offset: 0, limit: 50, has_more: false}});
    }
    if (url.pathname === "/admin/usage") return send({summary: {requests: 42, tokens: 182340, error_rate: 0.02}, requests: []});
    if (url.pathname === "/admin/usage/trend") return send(trendFixture());
    if (url.pathname === "/admin/usage/models") return send({models: [], total: {requests: 0, tokens: 0, charged_usd: "0"}});
    if (request.method() === "GET") return send({});
    throw new Error(`Unexpected fixture request ${request.method()} ${url.pathname}`);
  });
  await serveDashboardArt(page);
  return errors;
}

async function snapshot(page, name, fullPage = true) {
  // Full-page captures of a scrolled page misplace the sticky sidebar.
  await page.evaluate(() => { hide("notice"); document.activeElement?.blur(); scrollTo(0, 0); });
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${name} overflows horizontally`);
  await page.screenshot({path: path.join(output, `${name}.png`), fullPage});
}

(async () => {
  fs.mkdirSync(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const viewport = {viewport: {width: 1440, height: 1000}, locale: "zh-CN", timezoneId: "Asia/Shanghai"};

    // The Owner edits both cards and uploads three synthetic codes.
    const ownerPage = await browser.newPage(viewport);
    const ownerErrors = await routes(ownerPage);
    await ownerPage.goto(origin + "/manage#site-settings");
    await ownerPage.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, session(owner));
    await ownerPage.waitForFunction(() => siteSettingsLoaded);
    const form = ownerPage.locator("#site-settings-form");
    assert.deepEqual(await form.locator(".role-visibility").allTextContents(), ["公开可见", "登录后可见"]);
    assert.equal(await form.locator('[name="recharge_contact"]').getAttribute("placeholder"), "例如：群主 @水源喵");
    await form.getByLabel("在登录页和概览页显示交流群卡片").check();
    await form.getByLabel("卡片标题").fill("水源喵交流群");
    await form.getByLabel("QQ 群号").fill("123456789");
    await form.getByLabel("加群链接（可选）").fill("https://qm.qq.com/q/example");
    await form.getByLabel("说明（可选）", {exact: true}).fill("使用问题、公告与充值客服都在群里。");
    await form.getByLabel("在账户余额页显示充值卡片").check();
    await form.getByLabel("客服联系方式（可选）").fill("群主 @水源喵");
    await form.getByLabel("补充说明（可选）").fill("最低充值 ¥10，通常 24 小时内到账。\n到账以结算流水为准。");
    await form.getByRole("button", {name: "保存文字设置"}).click();
    await form.getByText("已保存，各页面立即显示新内容。").waitFor();
    assert.equal(writes[0].body.revision, 1);
    assert.equal(writes[0].body.community_qq_group, "123456789");
    const note = form.locator('[name="community_note"]');
    const save = form.getByRole("button", {name: "保存文字设置"});
    const review = ownerPage.locator("#site-settings-review");
    const keep = review.getByRole("button", {name: "保留我的改动"});
    const draft = "群内公告待发布";
    await note.fill(draft);
    await form.getByText(/文字改动尚未保存/).waitFor();
    for (const [slot, seed] of [["community_qr", 7], ["recharge_wechat", 11], ["recharge_alipay", 23]]) {
      const host = ownerPage.locator(`[data-site-image-slot="${slot}"]`);
      await host.locator("[data-site-image-file]").setInputFiles({name: `${slot}.png`, mimeType: "image/png", buffer: syntheticCode(seed)});
      await host.getByRole("button", {name: "上传"}).click();
      await host.getByText("图片已上传并立即生效。").waitFor();
      await host.locator("img").waitFor();
    }
    assert.equal(writes.filter((write) => write.bytes).length, 3);
    await ownerPage.waitForFunction(() => !siteSettingsOperation && siteSettingsRevision === siteSettingsResult.revision);
    assert.equal(await note.inputValue(), draft);
    assert.equal(await ownerPage.evaluate(() => hasUnsavedSiteSettings()), true);
    await ownerPage.locator("#site-settings-refresh").click();
    await review.waitFor({state: "visible"});
    assert.equal(await save.isVisible(), false);
    assert.equal(await note.inputValue(), draft);
    await keep.click();
    failNextSave = true;
    await save.click();
    await form.getByText(/设置保存失败.*草稿已保留/).waitFor();
    assert.equal(await note.inputValue(), draft);
    site.revision++;
    site.settings.community_note = "另一位管理员修改的公告";
    site.settings.recharge_note = "工作日内到账，请保留付款凭证。";
    await save.click();
    await review.waitFor({state: "visible"});
    assert.match(await review.innerText(), /另一位管理员修改的公告/);
    assert.match(await review.innerText(), /双方已修改/);
    assert.equal(await ownerPage.evaluate(() => document.activeElement.id), "site-settings-review");
    await snapshot(ownerPage, "site-settings-conflict-desktop");
    await ownerPage.setViewportSize({width: 390, height: 844});
    await snapshot(ownerPage, "site-settings-conflict-mobile");
    const before = writes.length;
    await keep.focus();
    await ownerPage.keyboard.press("Enter");
    await review.waitFor({state: "hidden"});
    assert.equal(writes.length, before);
    assert.equal(await note.inputValue(), draft);
    assert.equal(await form.locator('[name="recharge_note"]').inputValue(), site.settings.recharge_note);
    const revision = site.revision;
    await save.click();
    await form.getByText("已保存，各页面立即显示新内容。").waitFor();
    assert.equal(writes.at(-1).body.revision, revision);
    assert.equal(site.settings.community_note, draft);
    assert.equal(await ownerPage.evaluate(() => hasUnsavedSiteSettings()), false);
    await note.fill("本地草稿待放弃");
    await ownerPage.locator("#site-settings-refresh").click();
    await review.getByRole("button", {name: /放弃草稿/}).click();
    assert.equal(await note.inputValue(), draft);
    assert.equal(await ownerPage.evaluate(() => hasUnsavedSiteSettings()), false);
    assert.deepEqual(await ownerPage.evaluate(() => [localStorage.length, sessionStorage.length]), [0, 0]);
    await ownerPage.setViewportSize({width: 1440, height: 1000});
    await snapshot(ownerPage, "site-settings-desktop");
    await ownerPage.setViewportSize({width: 390, height: 844});
    await snapshot(ownerPage, "site-settings-mobile");
    assert.deepEqual(ownerErrors, []);

    // Anonymous visitors see the community card on the login page.
    const loginPage = await browser.newPage(viewport);
    const loginErrors = await routes(loginPage);
    await loginPage.goto(origin + "/");
    await loginPage.evaluate(async () => { bindUI(); show("login-view"); await loadPublicCommunity(); });
    const loginCard = loginPage.locator("#auth-community");
    await loginCard.getByText("123456789").waitFor();
    assert.equal(await loginCard.getByRole("link", {name: /一键加群/}).getAttribute("rel"), "noopener noreferrer");
    await loginCard.locator("img").waitFor();
    await snapshot(loginPage, "site-community-login-desktop", false);
    await loginPage.setViewportSize({width: 390, height: 844});
    await snapshot(loginPage, "site-community-login-mobile");
    assert.deepEqual(loginErrors, []);

    // A member sees the community card on the overview and recharge on billing.
    const memberPage = await browser.newPage(viewport);
    const memberErrors = await routes(memberPage);
    await memberPage.goto(origin + "/");
    await memberPage.evaluate(async (value) => {
      bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok");
      await Promise.all([loadSiteContent(), loadBillingDetail()]);
    }, session(member));
    await memberPage.locator("#overview-community").getByText("水源喵交流群").waitFor();
    await snapshot(memberPage, "site-community-overview-desktop", false);
    await memberPage.evaluate(() => { location.hash = "billing"; });
    const recharge = memberPage.locator("#billing-recharge");
    await recharge.locator("#billing-recharge-username").getByText("lin", {exact: true}).waitFor();
    assert.equal(await recharge.locator("img").count(), 2);
    assert.match(await recharge.textContent(), /人民币充值[\s\S]*实付 ¥1\.00 · 预计到账 Guga\u00a02\.00/);
    assert.match(await recharge.textContent(), /充值比例决定咕嘎币到账数量/);
    assert.doesNotMatch(await recharge.textContent(), /管理员发放/);
    assert.match(await memberPage.locator("#billing-wallet-rate").textContent(), /Guga\u00a01\.00 可抵扣 US\$1\.00 的 API 费用/);
    assert.equal(await recharge.locator(".guga-mark").count(), 1);
    assert.match(await recharge.textContent(), /充值需要管理员确认后才会到账/);
    assert.match(await recharge.textContent(), /客服：群主 @水源喵。交流群号：123456789。/);
    await snapshot(memberPage, "site-recharge-billing-desktop", false);
    await memberPage.setViewportSize({width: 390, height: 844});
    await snapshot(memberPage, "site-recharge-billing-mobile");
    rechargeRate = undefined;
    await recharge.getByRole("button", {name: "刷新充值比例"}).click();
    await recharge.getByText(/请联系管理员确认到账数量/).waitFor();
    rechargeRate = "3";
    await recharge.getByRole("button", {name: "刷新充值比例"}).click();
    await memberPage.waitForFunction(() => document.getElementById("billing-recharge-rate").textContent.includes("Guga\u00a03.00"));
    assert.match(await memberPage.locator("#billing-wallet-rate").textContent(), /Guga\u00a01\.00 可抵扣 US\$1\.00 的 API 费用/);
    assert.equal(await memberPage.locator("#plans-recharge-hint").evaluate((node) => node.classList.contains("hidden")), false);
    assert.deepEqual(memberErrors, []);

    // Simulate the next visible poll on the other pages, without waiting for timers.
    assert.equal(await ownerPage.locator("#site-settings-title").innerText(), "界面设置");
    assert.ok(!await ownerPage.locator("#gateway-settings-toggle").isVisible());
    await ownerPage.evaluate(() => { location.hash = "gateway-settings"; });
    await ownerPage.locator("#gateway-runtime-status").filter({hasText: "运行设置不可用"}).waitFor();
    assert.ok(!await form.isVisible());
    ownerPage.once("dialog", (dialog) => dialog.accept());
    await ownerPage.getByRole("button", {name: "关闭网关服务"}).click();
    await ownerPage.locator("#gateway-maintenance").waitFor();
    for (const page of [ownerPage, loginPage, memberPage]) {
      if (page !== ownerPage) await page.evaluate(() => pollGatewayStatus());
      const banner = page.locator("#gateway-maintenance");
      assert.equal((await banner.innerText()).trim(), "网关维护中，停止服务");
      await page.evaluate(() => scrollTo(0, 400));
      assert.equal((await banner.boundingBox()).y, 0);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (page !== loginPage) {
        const header = await page.locator(".workspace-header").boundingBox();
        assert.ok(header.y >= (await banner.boundingBox()).height);
      }
    }
    await ownerPage.getByRole("button", {name: "恢复网关服务"}).click();
    await ownerPage.locator("#gateway-maintenance").waitFor({state: "hidden"});
    for (const page of [loginPage, memberPage]) {
      await page.evaluate(() => pollGatewayStatus());
      assert.equal(await page.locator("#gateway-maintenance").isVisible(), false);
    }
    assert.deepEqual([...ownerErrors, ...memberErrors, ...loginErrors], []);
    console.log("Site settings browser: owner edit/upload, login, overview and billing cards, maintenance, desktop/mobile passed");
  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error); process.exitCode = 1; });
