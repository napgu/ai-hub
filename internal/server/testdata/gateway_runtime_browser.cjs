"use strict";

// Invoked by TestGatewayRuntimeBrowser with a disposable TLS server and DB.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const origin = process.argv[2];
const output = process.env.SCREENSHOT_DIR;
const keyID = "fae63871-0af5-40e4-8d13-703b6d9b6c0f";

async function checkLayout(page, name) {
  await page.evaluate(() => {
    document.activeElement.blur();
    if (innerWidth > 850) document.querySelector("#links-operations")?.scrollIntoView({block: "end"});
    scrollTo(0, 0);
  });
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), name);
  if (output) {
    fs.mkdirSync(output, {recursive: true});
    await page.screenshot({path: path.join(output, name + ".png"), fullPage: true});
  }
}

async function save(page, group, expected = 200) {
  const form = page.locator("#runtime-" + group);
  await form.locator("button[type=submit]").click();
  const response = page.waitForResponse((res) => res.url() === origin + "/admin/gateway-runtime/" + group);
  await form.locator("#runtime-" + group + "-confirm").click();
  const res = await response;
  assert.equal(res.status(), expected);
  if (expected === 200) await form.locator(".form-message").filter({hasText: "已保存"}).waitFor();
  return res.json();
}

(async () => {
  assert.match(origin, /^https:\/\/127\.0\.0\.1:\d+$/);
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const ctx = await browser.newContext({ignoreHTTPSErrors: true, locale: "zh-CN", viewport: {width: 1440, height: 1000}});
    await ctx.addCookies([{name:"__Host-cg_session", value:fs.readFileSync(0,"utf8"), url:origin + "/", httpOnly:true, secure:true}]);
    const errors = [];
    ctx.on("page", page => {
      page.setDefaultTimeout(8000);
      page.on("pageerror", error => errors.push(error.message));
      page.on("response", res => { if (res.status() >= 500) errors.push(res.url()); });
    });
    const page = await ctx.newPage();
    await page.goto(origin + "/manage#site-settings");
    assert.equal(await page.locator("#site-settings-title").innerText(), "界面设置");
    await page.locator("#site-settings-form fieldset:enabled").first().waitFor();
    assert.ok(!await page.locator("#gateway-settings-toggle").isVisible());
    await checkLayout(page, "interface");
    await page.locator('a[data-view="gateway-settings"]').click();
    await page.locator("#runtime-limits").waitFor();
    assert.ok(!await page.locator("#site-settings-form").isVisible());

    // A draft in another group must survive a save, a conflict and maintenance.
    const field = name => page.locator('#gateway-runtime [name="' + name + '"]');
    await page.locator("#runtime-add-app").click();
    await field("app_id").fill("writer");
    await field("app_name").fill("水源喵写作助手");
    const other = await ctx.newPage();
    await other.goto(origin + "/manage#gateway-settings");
    await other.locator("#runtime-limits [name=user_concurrent]").fill("22");
    await save(other, "limits");
    await other.close();
    await field("key_concurrent").fill("8");
    await save(page, "limits", 409);
    await page.locator("#runtime-limits-keep").click();
    assert.equal(await field("user_concurrent").inputValue(), "22");
    const saved = await save(page, "limits");
    assert.equal(saved.overrides.key_concurrent, 8);
    assert.equal(saved.overrides.global_concurrent, null);
    await page.locator('[data-inherit="key_concurrent"]').click();
    assert.equal((await save(page,"limits")).overrides.key_concurrent, null);
    page.once("dialog", dialog => dialog.accept());
    await page.locator("#gateway-settings-toggle").click();
    await page.locator("#gateway-maintenance").waitFor();
    assert.equal(await field("app_id").inputValue(), "writer");
    assert.deepEqual((await save(page,"connect")).overrides.connect_apps, {writer:"水源喵写作助手"});
    await page.locator("#gateway-settings-toggle").click();
    await page.locator("#gateway-maintenance").waitFor({state:"hidden"});

    await field("gemini_models").selectOption("selected");
    await page.locator("#runtime-gemini-save").click();
    await page.locator("#runtime-gemini .form-message").filter({hasText:"不能为空"}).waitFor();
    await page.locator('#runtime-gemini input[value="gemini-3.8-flash-high"]').check();
    await page.locator('#runtime-gemini input[value="gemini-4-argon-high"]').check();
    assert.equal((await save(page,"gemini")).overrides.gemini_models.length,2);
    await field("ws_enabled").selectOption("true");
    await field("ws_suppliers").selectOption("true");
    await field("ws_models").selectOption("selected");
    await page.locator('#runtime-websocket input[value="gpt-6.1-sol"]').check();
    await field("ws_key_ids").selectOption("selected");
    const [ownID] = await field("ws_my_key").selectOption({index: 1});
    assert.match(ownID, /^[a-f0-9-]{36}$/);
    assert.equal(await field("ws_key_id").inputValue(), ownID);
    assert.equal(await field("ws_my_key").locator(`option[value="${ownID}"]`).count(), 0);
    assert.deepEqual((await save(page,"websocket")).overrides.ws_key_ids, [ownID]);
    await field("ws_key_id").fill(keyID);
    await field("ws_idle_timeout").fill("90");
    const ws = await save(page,"websocket");
    assert.deepEqual(ws.overrides.ws_key_ids,[keyID]);
    assert.equal(ws.overrides.ws_idle_timeout, "1m30s");
    await page.reload();
    await page.locator("#runtime-websocket").waitFor();
    assert.equal(await field("ws_idle_timeout").inputValue(),"90");
    assert.equal(await field("ws_key_id").inputValue(),keyID);
    await checkLayout(page,"gateway-desktop");
    await page.emulateMedia({colorScheme:"dark"});
    for (const width of [850,390,320]) {
      await page.setViewportSize({width,height:844});
      await checkLayout(page,"gateway-" + width);
    }
    await field("ws_key_ids").selectOption("all");
    await page.locator("#runtime-websocket-save").click();
    await page.locator("#runtime-websocket .runtime-review .runtime-warning").waitFor();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch(error => {console.error(error); process.exitCode=1;});
