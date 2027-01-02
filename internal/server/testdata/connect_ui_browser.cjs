"use strict";
const {dashboardAsset, keyChannels, serveDashboardArt} = require("./dashboard-assets.cjs");
// Optional screenshots and browser checks. All sessions, codes and data are synthetic.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots/connect");

async function main() {
  const browser = await chromium.launch({executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    fs.mkdirSync(screenshots, {recursive: true});
    const page = await browser.newPage({viewport: {width: 1440, height: 960}, locale: "zh-CN", timezoneId: "Asia/Shanghai"});
    const errors = [], writes = [];
    let signedIn = true, verified = true;
    const user = {id: "user", username: "lin", role: "member"};
    const key = {id: "old-key", name: "写作助手", status: "active", created_at: "2026-01-01T02:00:00Z", expires_at: null};
    const callback = "https://writer.example.com/done";
    const challenge = "A".repeat(43);
    const open = (id, name, automatic = true) => page.goto("https://ai.xxx.xx/connect/authorize?" +
      new URLSearchParams({id, name, ...automatic && {state: "request", code_challenge: challenge, redirect_uri: callback}}));
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const {pathname, searchParams} = new URL(route.request().url());
      if (pathname === "/connect/authorize") return route.fulfill({path: path.join(__dirname, "../assets/index.html")});
      if (pathname === "/static/app.js") return route.fulfill({contentType: "application/javascript", body: dashboardAsset("app.js")});
      if (pathname === "/static/style.css") return route.fulfill({contentType: "text/css", body: dashboardAsset("style.css")});
      if (pathname.startsWith("/static/")) return route.fulfill({path: path.join(__dirname, "../assets", path.basename(pathname))});
      if (pathname === "/auth/oidc/config") return route.fulfill({json: {enabled: true}});
      if (pathname === "/auth/password/login") signedIn = true;
      if (pathname === "/auth/password/reauth") verified = true;
      if (pathname === "/api/connect/info") {
        if (!signedIn) return route.fulfill({status: 401, json: {error: {code: "session_required"}}});
        const id = searchParams.get("id"), name = searchParams.get("name"), official = id === "baichuan_writer";
        return route.fulfill({json: {id, name, user_id: user.id, official, official_name: official ? "水源喵写作助手" : "", key: official ? key : null}});
      }
      if (pathname === "/admin/api-keys/channels") return route.fulfill({json: keyChannels});
      if (pathname === "/admin/state") return route.fulfill({json: {user, recently_verified: verified, recent_verification_required: true, login_methods: {password: true}}});
      if (pathname === "/api/connect/confirm") {
        writes.push(route.request().postDataJSON());
        return route.fulfill({json: {code: "sample-code", expires_in: 3600}});
      }
      return route.fulfill({json: {}});
    });
    await serveDashboardArt(page);
    page.setDefaultTimeout(5000);
    await open("thirdparty_writer", "墨笺写作");
    await page.locator("#connect-confirm").waitFor();
    assert.match(await page.locator("#connect-warning").textContent(), /未经水源喵官方认证.*费用由你承担/);
    assert.equal(await page.locator("#connect-destination").textContent(), new URL(callback).origin);
    assert.equal(await page.locator("#connect-user").textContent(), user.username);
    assert.equal(await page.locator("#connect-usage").isChecked(), true);
    await page.screenshot({path: path.join(screenshots, "third-party-desktop.png"), fullPage: true});
    await page.locator("#connect-cancel").click();
    await page.waitForURL(callback + "#error=access_denied&state=request");
    assert.equal(writes.length, 0);
    await page.setViewportSize({width: 390, height: 844});
    await open("baichuan_writer", "写作助手");
    await page.locator("#connect-confirm").waitFor();
    assert.equal(await page.locator("#connect-id").textContent(), "baichuan_writer");
    assert.match(await page.locator("#connect-identity").textContent(), /水源喵写作助手/);
    assert.equal(await page.locator("#connect-days").isVisible(), false);
    assert.equal(await page.locator("#connect-channel").isVisible(), false);
    assert.equal(await page.locator("#connect-usage").isVisible(), false);
    assert.match(await page.locator("#connect-usage-existing").textContent(), /沿用原有权限/);
    await page.screenshot({path: path.join(screenshots, "reuse-mobile.png"), fullPage: true});
    await page.locator("#connect-reset").check();
    await page.locator("#connect-days").fill("7");
    await page.locator("#connect-confirm").click();
    await page.waitForURL(callback + "#code=sample-code&state=request");
    assert.deepEqual(writes, [{id: "baichuan_writer", name: "写作助手", user_id: user.id, expected_key_id: key.id, reset_expiry: true, expires_days: 7, code_challenge: challenge}]);
    await page.setViewportSize({width: 320, height: 640});
    signedIn = verified = false;
    await open("thirdparty_" + "a".repeat(50), "笔".repeat(80), false);
    const authorizationURL = page.url();
    await page.locator("#show-local-login").click();
    assert.equal(page.url(), authorizationURL, "switching login methods preserves the application request");
    assert.equal(await page.locator("#connect-login-intro").isVisible(), true);
    await page.locator("#password-login-form input[name=username]").fill(user.username);
    await page.locator("#password-login-form input[name=password]").fill("example");
    await page.locator("#password-login-form button[type=submit]").click();
    await page.locator("#connect-confirm").waitFor();
    await page.locator("#connect-channel [name=channel_id][value=light]").check();
    await page.locator("#connect-channel [name=allow_member_channel]").uncheck();
    await page.locator("#connect-usage").uncheck();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.locator("#connect-confirm").click();
    await page.locator("#reauth-form input[name=password]").fill("example");
    assert.equal(writes.length, 1);
    await page.locator("#reauth-form button[type=submit]").click();
    await page.getByText("一次性领取码", {exact: true}).waitFor();
    assert.equal(writes.length, 2);
    assert.equal(writes[0].channel_id, undefined);
    assert.equal(writes[1].channel_id, "light");
    assert.equal(writes[1].allow_member_channel, false);
    assert.equal(writes[1].allow_account_usage, false);
    assert.equal(await page.locator("#secret-value").textContent(), "sample-code");
    assert.deepEqual(errors, []);
  } finally { await browser.close(); }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
