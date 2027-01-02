"use strict";
// Real browser, full dashboard startup, synthetic identities and intercepted
// same-origin requests. No external service, account or credential is used.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const {dashboardAsset, serveDashboardArt, trendFixture} = require("./dashboard-assets.cjs");
const {notice} = require("./registration_notices_browser.cjs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots/shuiyuan");
const origin = "http://127.0.0.1:8765";
const csp = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'";
const member = {id: "member", username: "lin", display_name: "林同学", role: "member", status: "active"};
const state = {user: member, recently_verified: true, login_methods: {password: true}, passkeys: [], projects: [],
  api_keys: [{id: "key", name: "工作凭证", key_prefix: "gw_synthetic", status: "active"}]};
const billing = {user: member, cash_balance_usd: "12.345678", source_disabled: {day: false, week: false, month: false, cash: false},
  subscriptions: [{id: "subscription-month", name: "标准月额度", tier: "month", enabled: true, quota_usd: "200",
    remaining_usd: "165.25", period_count: 1, current_period_number: 1, period_started_at: "2026-12-01T00:00:00+08:00",
    period_ends_at: "2027-01-01T00:00:00+08:00", expires_at: "2027-01-01T00:00:00+08:00"}],
  ledger_entries: [], pagination: {offset: 0, limit: 50, has_more: false}};
const requests = [
  ["2026-12-12T21:15:00+08:00", "gpt-6.3-astra", 200],
  ["2026-12-12T21:13:00+08:00", "gemini-3.8-flash-high", 200],
  ["2026-12-12T20:50:00+08:00", "gpt-6.3-astra", 429],
];
const usage = {summary: {requests: 128, tokens: 987650, error_rate: 0.0156, charged_usd: "4.00235", cache_rate: 0.62},
  requests: requests.map(([at, model, status], index) => ({requested_at: at, completed_at: at, request_id: `request-${index + 1}`,
    user_id: member.id, model, state: status === 200 ? "completed" : "failed", http_status: status, api_key_id: "key", input_tokens: 4200, output_tokens: 760}))};

async function fixture(browser, options = {}, {authenticated = false, instrument = source => source} = {}) {
  const context = await browser.newContext({viewport: {width: 1440, height: 1080}, locale: "zh-CN", timezoneId: "Asia/Shanghai", colorScheme: "light", ...options});
  const page = await context.newPage();
  if (!authenticated) await page.clock.setFixedTime(new Date("2026-12-13T10:24:00+08:00"));
  const errors = [], writes = [];
  let signedIn = authenticated;
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (event) => {
    if (event.type() === "error" && !event.text().includes("401 (Unauthorized)")) errors.push(event.text());
  });
  await context.route("**/*", async (route) => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(url.origin, origin, "all assets and requests remain same-origin");
    const send = (value, status = 200, contentType = "application/json") => route.fulfill({status, contentType,
      headers: {"Content-Security-Policy": csp}, body: typeof value === "string" ? value : JSON.stringify(value)});
    if (["/", "/recover"].includes(url.pathname)) return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
    if (url.pathname === "/notices") return send(dashboardAsset("notices.html"), 200, "text/html");
    if (url.pathname === "/auth/oidc/callback") return send(fs.readFileSync(path.join(assets, "oidc-callback.html"), "utf8"), 200, "text/html");
    const files = {"/static/app.js": ["app.js", "application/javascript"], "/static/theme.js": ["theme.js", "application/javascript"],
      "/static/oidc-callback.js": ["oidc-callback.js", "application/javascript"],
      "/static/style.css": ["style.css", "text/css"], "/static/favicon.svg": ["favicon.svg", "image/svg+xml"]};
    if (files[url.pathname]) {
      const [name, type] = files[url.pathname];
      const content = dashboardAsset(name);
      return send(name === "app.js" ? instrument(content) : content, 200, type);
    }
    if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
    if (url.pathname === "/auth/oidc/config") return send({enabled: true});
    if (url.pathname === "/auth/oidc/complete") return send({status: "registration_required", flow_id: "fixture-flow",
      masked_email: "li***@example.test", expires_at: "2026-12-13T10:30:00+08:00"});
    if (url.pathname === "/site/community") return send({community: null});
    if (url.pathname === "/public/gateway-status") return send({enabled: true});
    if (url.pathname === "/admin/site") return send({community: null, recharge: null});
    if (url.pathname === "/admin/model-catalog") return send({models: [{id: "gpt-example"}]});
    if (url.pathname === "/admin/model-routes") return send({routes: [], max_routes: 32});
    if (url.pathname === "/admin/state") return signedIn ? send(state) : send({error: {message: "请先登录"}}, 401);
    if (url.pathname === "/auth/password/login") { writes.push(request.postDataJSON()); signedIn = true; return send({ok: true}); }
    if (url.pathname === "/admin/billing/me") return send(billing);
    if (url.pathname === "/admin/billing/plans") return send({plans: []});
    if (url.pathname === "/admin/usage") return send(usage);
    if (url.pathname === "/admin/usage/trend") return send(trendFixture());
    if (url.pathname === "/admin/usage/models") return send({models: [], total: {requests: 0, tokens: 0, charged_usd: "0"}});
    throw new Error(`Unexpected fixture request: ${request.method()} ${url.pathname}`);
  });
  await serveDashboardArt(context);
  return {context, page, errors, writes};
}

const currentTheme = (page) => page.locator("html").getAttribute("data-theme");
const choice = (page, value) => page.locator(`[data-theme-choice="${value}"]:visible`).first();
const settled = (page) => page.waitForFunction(() => ["overview-subscriptions", "overview-recent-requests"].every((id) => document.getElementById(id).getAttribute("aria-busy") === "false"));
const noOverflow = async (page, label) => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, label);
async function checkNotices(page, container) {
  const [tab] = await Promise.all([
    page.context().waitForEvent("page"),
    page.locator(`${container} a[href="/notices"]`).click(),
  ]);
  try {
    await tab.waitForURL(origin + "/notices");
    await tab.setViewportSize(page.viewportSize());
    assert.equal(await tab.evaluate(() => window.opener === null), true);
    assert.equal(await tab.locator("#notices").getAttribute("data-notice-version"), notice.version);
    assert.equal(await currentTheme(tab), await currentTheme(page));
    await noOverflow(tab, "notices page fits");
    for (const id of notice.documents) {
      const link = tab.locator(`nav a[href="#${id}"]`);
      await link.click();
      await tab.waitForURL(`${origin}/notices#${id}`);
      assert.equal(await tab.locator(`article#${id}:target h2`).innerText(), (await link.innerText()).replace(/^0[1-4]\s*/, ""));
    }
  } finally {await tab.close();}
}
async function checkBrandImage(page, selector) {
  const image = page.locator(selector);
  assert.equal(await image.getAttribute("src"), "/static/art/watermiao-128.png");
  await image.evaluate((img) => img.decode());
  const box = await image.boundingBox();
  assert.ok(box && box.width > 0 && box.height > 0 && box.x >= 0 && box.x + box.width <= page.viewportSize().width,
    `${selector} is visible and fits the viewport width`);
}
async function checkArtwork(page, selector, pseudo = null) {
  const theme = await currentTheme(page);
  const expected = theme === "dark" ? "night" : "day";
  const image = await page.locator(selector).evaluate(async (node, pseudo) => {
    const style = getComputedStyle(node, pseudo);
    const image = new Image();
    image.src = style.backgroundImage.slice(5, -2);
    await image.decode();
    return {src: image.src, pointerEvents: style.pointerEvents};
  }, pseudo);
  assert.equal(image.src, origin + "/static/art/" + expected + ".webp?v=watermiao");
  if (pseudo) assert.equal(image.pointerEvents, "none");
}
async function checkAuthBrand(page) {
  assert.equal(await page.locator('link[rel="icon"]').getAttribute("href"), "/static/art/watermiao-32.png");
  await checkBrandImage(page, ".auth-brand img");
}
// Computed sRGB colors from the styles actually served to Chromium.
const luminance = (color) => (color.match(/[\d.]+/g) || []).slice(0, 3)
  .map((channel) => Number(channel) / 255)
  .map((channel) => channel <= .04045 ? channel / 12.92 : ((channel + .055) / 1.055) ** 2.4)
  .reduce((total, channel, index) => total + [.2126, .7152, .0722][index] * channel, 0);
const assertContrast = (ink, backing, minimum, label) => {
  const [low, high] = [luminance(ink), luminance(backing)].sort((a, b) => a - b);
  const ratio = (high + .05) / (low + .05);
  assert.ok(ratio >= minimum, `${label} needs ${minimum}:1, got ${ratio.toFixed(2)}:1 (${ink} on ${backing})`);
};
async function settleTransitions(region) {
  // A closed profile menu can suspend unrelated transitions indefinitely.
  await region.evaluate(async (node) => {
    await new Promise(requestAnimationFrame);
    await Promise.allSettled(node.getAnimations({subtree: true}).filter((motion) => motion instanceof CSSTransition).map((motion) => motion.finished));
  });
}
async function checkAuthContrast(page, theme) {
  const login = page.locator("#login-view");
  await settleTransitions(login);
  const colors = await login.evaluate((card) => {
    const input = getComputedStyle(card.querySelector("input"));
    const placeholder = getComputedStyle(card.querySelector("input"), "::placeholder");
    const action = getComputedStyle(card.querySelector('button[type="submit"]'));
    const oidc = getComputedStyle(card.querySelector("#oidc-login"));
    const cardStyle = getComputedStyle(card);
    return {paper: cardStyle.backgroundColor, title: getComputedStyle(card.querySelector("h1")).color, field: input.backgroundColor,
      oidc: oidc.backgroundColor, oidcInk: oidc.color, loginSwitch: getComputedStyle(card.querySelector("#show-local-login")).color,
      border: input.borderTopColor, placeholder: placeholder.color, button: action.backgroundColor, buttonInk: action.color};
  });
  assertContrast(colors.title, colors.paper, 4.5, `${theme} login title`);
  assertContrast(colors.placeholder, colors.field, 4.5, `${theme} field placeholder`);
  assertContrast(colors.border, colors.field, 3, `${theme} field border`);
  assertContrast(colors.buttonInk, colors.button, 4.5, `${theme} password action`);
  assertContrast(colors.oidcInk, colors.oidc, 4.5, `${theme} Water5 login`);
  assertContrast(colors.loginSwitch, colors.paper, 4.5, `${theme} local login switch`);
}
async function checkOverviewContrast(page, theme) {
  const welcome = page.locator("#overview-welcome");
  await settleTransitions(welcome);
  await checkArtwork(page, ".lake-scene");
  const colors = await welcome.evaluate((hero) => {
    const body = getComputedStyle(hero.querySelector(".lake-copy p"));
    const action = getComputedStyle(hero.querySelector("#lake-key"));
    return {paper: getComputedStyle(hero).backgroundColor, text: body.color, actionInk: action.color,
      action: action.backgroundColor, gradient: action.backgroundImage, caption: getComputedStyle(hero.querySelector("h2")).color};
  });
  assertContrast(colors.text, colors.paper, 4.5, theme + " overview summary");
  assertContrast(colors.caption, colors.paper, 4.5, theme + " overview caption");
  assertContrast(colors.actionInk, colors.action, 4.5, theme + " setup action");
  for (const stop of colors.gradient.match(/rgb\([^)]+\)/g) || []) {
    assertContrast(colors.actionInk, stop, 4.5, theme + " setup gradient");
  }
}
const capture = async (page, name) => {
  await page.evaluate(() => {document.activeElement?.blur(); window.scrollTo(0, 0);});
  await page.screenshot({path: path.join(screenshots, name), fullPage: true, animations: "disabled"});
};
const select = async (page, value, expected = value) => {
  const openMenu = await page.locator("#profile-menu").isVisible();
  if (openMenu) await page.click("#lake-theme");
  const button = choice(page, value);
  assert.equal(await button.evaluate((node) => node.tagName), "BUTTON", "theme choices are keyboard-operable native buttons");
  await button.click();
  assert.equal(await currentTheme(page), expected);
  if (openMenu) await page.click("#lake-theme");
  assert.equal(await button.getAttribute("aria-pressed"), "true");
  for (const other of ["light", "dark", "system"].filter((name) => name !== value)) {
    assert.equal(await choice(page, other).getAttribute("aria-pressed"), "false");
  }
  if (openMenu) await page.keyboard.press("Escape");
};

async function main() {
  fs.mkdirSync(screenshots, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const {context, page, errors, writes} = await fixture(browser);
    await page.goto(origin);
    await page.locator("#oidc-login").waitFor({state: "visible"});
    assert.match(await page.title(), /水源喵/);
    assert.match(await page.locator("#auth").textContent(), /水源喵[\s\S]*一声喵，[\s\S]*百川应。/);
    await checkAuthBrand(page);
    await checkArtwork(page, "#login-picture");
    assert.equal(await currentTheme(page), "light");
    assert.equal(await choice(page, "system").getAttribute("aria-pressed"), "true");
    assert.equal(await page.evaluate(() => localStorage.length), 0, "system default does not write storage");
    await checkNotices(page, ".auth-header");

    assert.match(await page.locator("#show-local-login").textContent(), /未绑定吾水阁？使用密码或 Passkey 登录/);
    await page.click("#login-picture");
    await page.locator("#lake-art[open]").waitFor();
    await page.keyboard.press("Escape");
    assert.equal(await page.locator("#lake-art").isVisible(), false);
    // Follow system updates until the user explicitly chooses a mode.
    await page.emulateMedia({colorScheme: "dark"});
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await page.emulateMedia({colorScheme: "light"});
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
    await page.locator("#show-local-login").press("Enter");
    await page.locator('#password-login-form input[name="username"]').fill("lin");
    await page.locator('#password-login-form input[name="password"]').fill("synthetic-password");
    await choice(page, "dark").focus();
    await page.keyboard.press("Enter");
    assert.equal(await currentTheme(page), "dark");
    assert.equal(await choice(page, "dark").getAttribute("aria-pressed"), "true");
    assert.equal(await page.locator('#password-login-form input[name="password"]').inputValue(), "synthetic-password");
    assert.deepEqual(writes, [], "theme changes never submit authentication forms");
    await page.emulateMedia({colorScheme: "light"});
    assert.equal(await currentTheme(page), "dark", "explicit preference overrides system");
    await page.reload();
    await page.locator("#oidc-login").waitFor({state: "visible"});
    assert.equal(await currentTheme(page), "dark", "preference survives reload");
    assert.equal(await page.evaluate(() => localStorage.getItem("shuiyuan-theme")), "dark");
    assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).colorScheme), "dark");
    await noOverflow(page, "desktop dark login fits");
    await capture(page, "login-dark-desktop.png");
    const darkSurface = await page.locator("#login-view").evaluate((node) => getComputedStyle(node).backgroundColor);
    await choice(page, "light").focus();
    await page.keyboard.press("Space");
    assert.equal(await currentTheme(page), "light");
    assert.notEqual(await page.locator("#login-view").evaluate((node) => getComputedStyle(node).backgroundColor), darkSurface, "theme changes visible surfaces");
    await capture(page, "login-light-desktop.png");
    for (const theme of ["light", "dark"]) {
      await select(page, theme);
      await checkAuthContrast(page, theme);
      for (const width of [320, 390, 768, 1024]) {
        await page.setViewportSize({width, height: 844});
        await noOverflow(page, `${width} ${theme} login fits`);
        await checkBrandImage(page, ".auth-brand img");
        await checkArtwork(page, "#login-picture");
        const control = await choice(page, theme).boundingBox();
        assert.ok(control.width >= 44 && control.height >= 44, "mode controls have usable touch targets");
        if (width === 390) await capture(page, `login-${theme}-mobile.png`);
        await page.locator("#show-local-login").click();
        await noOverflow(page, `${width} ${theme} local login fits`);
        if (width === 390) await capture(page, `login-local-${theme}-mobile.png`);
        await page.locator("#show-oidc-login").press("Space");
        assert.equal(await page.locator("#oidc-login").isVisible(), true);
      }
    }

    // Windows-style high contrast should still show a keyboard focus indicator.
    await page.setViewportSize({width: 320, height: 600});
    await page.emulateMedia({forcedColors: "active", reducedMotion: "reduce"});
    assert.equal(await page.locator("#login-picture").evaluate(node => getComputedStyle(node).display), "none");
    await page.locator("#show-local-login").click();
    const username = page.locator('#password-login-form input[name="username"]');
    await username.focus();
    assert.equal(await username.evaluate((input) => getComputedStyle(input).outlineStyle), "solid");
    await noOverflow(page, "320 high contrast login fits");
    await page.emulateMedia({forcedColors: "none", reducedMotion: "no-preference"});

    // Authenticate through the real form handlers and retain the chosen mode.
    await page.locator('#password-login-form input[name="username"]').fill("lin");
    await page.locator('#password-login-form input[name="password"]').fill("synthetic-password");
    await page.locator('#password-login-form button[type="submit"]').click();
    await page.locator("#dashboard").waitFor({state: "visible"});
    await settled(page);
    assert.equal(writes.length, 1);
    assert.equal(await currentTheme(page), "dark");
    await checkNotices(page, "#site-footer");
    assert.match(await page.locator("#sidebar .brand").textContent(), /水源喵\s*WaterMiao/);
    assert.match(await page.locator("#overview-cash button").getAttribute("title"), /12\.345678/);
    assert.match(await page.locator("#overview-subscriptions").textContent(), /标准月额度.*165\.25/);
    await page.locator('#overview-welcome a[href="/guide"]').click();
    await page.locator('[data-section="guide"]').waitFor({state: "visible"});
    await page.goBack();
    await page.locator('[data-section="overview"]').waitFor({state: "visible"});
    for (const theme of ["dark", "light"]) {
      await select(page, theme);
      await checkOverviewContrast(page, theme);
      for (const width of [1440, 1024, 851, 850, 390, 320]) {
        await page.setViewportSize({width, height: width < 600 ? 844 : 1080});
        await noOverflow(page, `${width} ${theme} overview fits`);
        await checkBrandImage(page, width > 850 ? ".lake-brand img" : ".user-brand img");
        if (width === 1440 || width === 390) await capture(page, `dashboard-${theme}-${width === 1440 ? "desktop" : "mobile"}.png`);
      }
      for (const section of ["resources", "guide", "billing", "security", "usage"]) {
        await page.evaluate((value) => {location.hash = value;}, section);
        await page.locator(`[data-section="${section}"]`).waitFor({state: "visible"});
        await noOverflow(page, `320 ${theme} ${section} fits`);
      }
      await page.evaluate(() => {location.hash = "overview";});
      await page.locator('[data-section="overview"]').waitFor({state: "visible"});
      await settled(page);
    }
    await select(page, "system", "light");
    await page.emulateMedia({colorScheme: "dark"});
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await page.reload();
    await page.locator("#dashboard").waitFor({state: "visible"});
    await page.click("#lake-theme");
    assert.equal(await choice(page, "system").getAttribute("aria-pressed"), "true");
    assert.equal(await currentTheme(page), "dark");
    await page.goto(`${origin}/recover`);
    await page.locator("#recover-view").waitFor({state: "visible"});
    assert.equal(await currentTheme(page), "dark");
    await noOverflow(page, "320 recovery fits");
    await capture(page, "recovery-dark-mobile.png");
    await page.goto(`${origin}/auth/oidc/callback`);
    await page.locator("#oidc-registration").waitFor({state: "visible"});
    assert.equal(await currentTheme(page), "dark");
    await checkAuthBrand(page);
    await noOverflow(page, "320 authorization fits");
    await page.setViewportSize({width: 1440, height: 900});
    await capture(page, "callback-dark-desktop.png");
    assert.deepEqual(errors, []);
    await context.close();

    // Storage restrictions and invalid old preferences must not break login.
    for (const blocked of [false, true]) {
      const probe = await fixture(browser, {colorScheme: "dark", viewport: {width: 320, height: 844}});
      await probe.context.addInitScript((deny) => {
        if (deny) Object.defineProperty(window, "localStorage", {get() {throw new DOMException("Storage blocked", "SecurityError");}});
        else localStorage.setItem("shuiyuan-theme", "invalid-old-value");
      }, blocked);
      await probe.page.goto(origin);
      await probe.page.locator("#oidc-login").waitFor({state: "visible"});
      assert.equal(await currentTheme(probe.page), "dark");
      await select(probe.page, "light");
      await noOverflow(probe.page, `320 login with ${blocked ? "blocked" : "invalid"} storage fits`);
      await probe.page.locator("#show-local-login").click();
      await probe.page.locator('#password-login-form input[name="username"]').fill("lin");
      await probe.page.locator('#password-login-form input[name="password"]').fill("synthetic-password");
      await probe.page.locator('#password-login-form button[type="submit"]').click();
      await probe.page.locator("#dashboard").waitFor({state: "visible"});
      assert.equal(await currentTheme(probe.page), "light");
      assert.deepEqual(probe.errors, []);
      await probe.context.close();
    }
    console.log(JSON.stringify({browser: browser.version(), checks: "branding, full login/startup, same-origin CSP, WCAG contrast checks, forced colors, system changes, explicit preference/reload, Enter/Space, storage failures, 320–1440px login/workspace/recovery and member views, OIDC callback", screenshots}));
  } finally {await browser.close();}
}
module.exports = {fixture, origin, settled};
if (require.main === module) main().catch((error) => {console.error(error); process.exitCode = 1;});
