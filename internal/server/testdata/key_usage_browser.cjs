"use strict";
// Synthetic sessions only. The dashboard never retrieves a secret to build a
// usage query. Exercise the actual clipboard text and both authorization scopes.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {fixture, origin} = require("./shuiyuan_theme_browser.cjs");
const {keyChannels} = require("./dashboard-assets.cjs");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots/key-usage");

async function check(browser, width) {
  const desktop = width > 600;
  const {page, context, errors, writes} = await fixture(browser, {
    viewport: {width, height: desktop ? 1000 : 844}, colorScheme: desktop ? "light" : "dark",
  }, {authenticated: true});
  const apiKey = {id: "key-a", name: "桌面工作站", key_prefix: "cgk_v1_demo", secret_available: true,
    status: "active", channel_id: "standard", channel_name: "标准渠道", allow_member_channel: true, allow_account_usage: true};
  const state = {user: {id: "member", username: "lin", display_name: "林同学", role: "member", status: "active"},
    recently_verified: true, browser_client_enabled: true, login_methods: {password: true}, passkeys: [], projects: [],
    api_keys: [apiKey, {...apiKey, id: "key-b", app_id: "thirdparty_writer", name: "写作助手",
      key_prefix: "cgk_v1_writer", created_at: "2026-12-23T00:00:00Z", allow_account_usage: false}]};
  const capture = async name => {
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth &&
      [...document.querySelectorAll("dialog[open]")].every(dialog => dialog.scrollWidth <= dialog.clientWidth)), name);
    if (width === 320) return;
    if (!desktop && name === "guide") await page.setViewportSize({width, height: 1110});
    if (!desktop && name === "keys") await page.setViewportSize({width, height: 906});
    if (desktop && name !== "access") await page.evaluate(() => window.scrollTo({top: 0, behavior: "instant"}));
    await page.mouse.move(0, 0);
    await page.screenshot({animations: "disabled", path: path.join(screenshots, name + (desktop ? "-desktop.png" : "-mobile.png"))});
    if (!desktop && name === "keys") await page.setViewportSize({width, height: 844});
  };
  page.setDefaultTimeout(6000);
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {value: {writeText: async text => {window.lastCopy = text;}}});
  });
  await page.route(url => url.pathname === "/admin/state", route => route.fulfill({json: state}));
  await page.route("**/admin/api-keys/channels", route => route.fulfill({json: keyChannels}));
  await page.route("**/admin/api-keys/*/usage-access", route => {
    const request = route.request();
    const body = request.postDataJSON();
    const key = state.api_keys.find(row => request.url().endsWith("/" + row.id + "/usage-access"));
    assert.equal(request.method(), "PUT");
    assert.deepEqual(Object.keys(body), ["allow_account_usage"]);
    assert.equal(typeof body.allow_account_usage, "boolean");
    writes.push(key.id);
    key.allow_account_usage = body.allow_account_usage;
    return route.fulfill({json: body});
  });
  await page.route("**/admin/api-keys", route => {
    const body = route.request().postDataJSON();
    assert.equal(route.request().method(), "POST");
    assert.equal(body.allow_account_usage, false);
    assert.equal(body.allow_member_channel, true);
    writes.push("created");
    return route.fulfill({json: {id: "new-key", prefix: "gw_demo", api_key: "fake-secret", allow_account_usage: false}});
  });
  try {
    await page.goto(origin + "/#keys");
    const keys = page.locator("#keys .key-usage-edit");
    await keys.first().waitFor();
    await page.evaluate(() => document.fonts.ready);
    assert.match(await keys.first().innerText(), /全账号/);
    assert.match(await keys.last().innerText(), /仅本 Key/);
    await capture("keys");
    await keys.last().click();
    const edit = page.locator("#key-usage-edit");
    assert.equal(await edit.isChecked(), false);
    await edit.check();
    await page.keyboard.press("Escape");
    assert.deepEqual(writes, []);
    await keys.first().click();
    assert.equal(await edit.isChecked(), true);
    await edit.uncheck();
    await capture("access");
    await page.locator("#key-usage-form button[type=submit]").click();
    await page.locator("#key-usage-dialog").waitFor({state: "hidden"});
    assert.deepEqual(writes, ["key-a"]);
    assert.match(await keys.first().innerText(), /仅本 Key/);
    await keys.last().click();
    await edit.check();
    await page.locator("#key-usage-form button[type=submit]").click();
    await page.locator("#key-usage-dialog").waitFor({state: "hidden"});
    assert.deepEqual(writes, ["key-a", "key-b"]);
    assert.match(await keys.last().innerText(), /全账号/);
    await page.locator("#new-key").click();
    await page.locator("#key-channel [name=allow_member_channel]").waitFor();
    const newUsage = page.locator("#key-usage");
    assert.equal(await newUsage.isChecked(), true);
    await newUsage.uncheck();
    await page.locator("#key-form [name=name]").fill("单独统计");
    await page.locator("#key-form button[type=submit]").click();
    await page.locator("#secret-dialog").waitFor();
    assert.deepEqual(writes, ["key-a", "key-b", "created"]);
    await page.keyboard.press("Escape");
    assert.equal(await newUsage.isChecked(), true);
    await page.locator('a[href="#usage-query"]').click();
    await page.locator("#guide-usage-query[open]").waitFor();
    for (const os of ["windows", "macos", "linux"]) {
      await page.locator("#guide-os-" + os).click();
      await page.locator('#guide-usage-query [data-guide-os]:visible .copy-button').click();
      const command = await page.evaluate(() => window.lastCopy);
      assert.ok(await page.locator('#guide-usage-query [data-guide-os]:visible pre').evaluate(pre => pre.scrollWidth <= pre.clientWidth));
      assert.match(command, /AI_HUB_ORIGIN\/v1\/usage/);
      assert.ok(command.includes(os === "windows" ? "$env:GATEWAY_API_KEY" : "$GATEWAY_API_KEY"));
      assert.doesNotMatch(command, /fake-secret|cgk_v1/);
    }
    for (const id of ["guide-usage-total", "guide-usage-details"]) {
      await page.locator('[data-copy-target="' + id + '"]').click();
      const copy = await page.evaluate(() => window.lastCopy);
      assert.match(copy, /Bearer \{\{apiKey\}\}/);
      assert.match(copy, /\{\{baseUrl\}\}/);
      assert.doesNotMatch(copy, /fake-secret|cgk_v1/);
      await page.locator("#" + id).evaluate(code => {code.closest("details").open = true;});
      assert.equal(copy, await page.locator("#" + id).textContent());
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    }
    await page.evaluate(() => {
      const guide = document.querySelector("#guide-usage-query");
      guide.querySelectorAll("details").forEach(details => {details.open = false;});
      guide.scrollIntoView({block: "start", behavior: "instant"});
      document.activeElement.blur();
    });
    if (width !== 320) await page.locator("#notice").waitFor({state: "hidden", timeout: 9000});
    await capture("guide");
    assert.deepEqual(errors, []);
  } finally { await context.close(); }
}

async function main() {
  const browser = await chromium.launch({executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    fs.mkdirSync(screenshots, {recursive: true});
    for (const width of [1440, 390, 320]) await check(browser, width);
    console.log("Key usage access, creation, clipboard templates and guide fit at 1440/390/320px.");
  } finally { await browser.close(); }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
