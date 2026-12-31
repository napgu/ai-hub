"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");

const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const channelPath = "/admin/billing/channels";
const models = ["gpt-5.4", "gemini-3.8-flash-high", "claude-sonnet-4-6"];
const users = [
  {id: "lin", username: "lin", display_name: "小林"},
  {id: "zhou", username: "zhou", display_name: "小周"},
  {id: "su", username: "su", display_name: "苏晴"},
  {id: "owner", username: "admin", display_name: "管理员"},
];
const owner = {...users.at(-1), role: "owner", status: "active"};
const session = {user: owner, recently_verified: true, login_methods: {password: true}, projects: [], api_keys: [], passkeys: []};
const common = {
  visibility: "public", member_ids: [], default_user_ids: [], member_multipliers: [], key_counts: {},
  model_ids: models, provider_mode: "all", account_ids: [], revision: 1, families: {
    gpt: {enabled: true, multiplier: "1.5"}, gemini: {enabled: true, multiplier: "1"}, claude: {enabled: true, multiplier: "2"},
  },
};
const channels = [
  {...common, id: "standard", is_default: true, name: "标准渠道", member_multipliers: [{user_id: "lin", claude: "1.2"}]},
  {...common, id: "backup", is_default: false, name: "备用渠道", key_counts: {lin: 2, zhou: 3},
    default_user_ids: ["zhou"], member_multipliers: [{user_id: "lin", gpt: "1.2"}, {user_id: "zhou", claude: "1.5"}]},
];

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1100}, locale: "zh-CN"});
    page.setDefaultTimeout(10000);
    const writes = [], errors = [];
    let reads = 0;
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      if (url.pathname === "/manage") return route.fulfill({contentType: "text/html", body: dashboardAsset("index.html")});
      if (url.pathname.startsWith("/static/")) {
        const name = path.basename(url.pathname);
        return route.fulfill({body: name === "app.js" ? app : dashboardAsset(name),
          contentType: name.endsWith(".css") ? "text/css" : name.endsWith(".svg") ? "image/svg+xml" : "application/javascript"});
      }
      if (url.pathname === "/admin/state") return route.fulfill({json: session});
      if (url.pathname === channelPath && request.method() === "GET") {
        reads++;
        return route.fulfill({json: {users, models, channels, accounts: []}});
      }
      if (url.pathname.startsWith(channelPath + "/preview/")) {
        const id = path.basename(url.pathname);
        const visible = channels.filter((c) => c.visibility === "public" || c.member_ids.includes(id));
        const selected = visible.find((c) => c.default_user_ids.includes(id)) || visible.find((c) => c.is_default);
        return route.fulfill({json: {channels: visible.map((c) => {
          const families = {...c.families};
          if (id === "lin" && c.id === "standard") {
            families.gpt = {enabled: true, multiplier: "0.8", public_multiplier: "1.5"};
            families.claude = {enabled: true, multiplier: "0.7", public_multiplier: "2",
              rate_card: {regular_multiplier: "1.2", multiplier: "0.7", ends_at: "2099-02-03T04:05:06Z", applied: true}};
          }
          return {...c, is_default: c === selected, families};
        })}});
      }
      if (url.pathname.startsWith(channelPath)) {
        const body = request.postDataJSON();
        writes.push(body);
        assert.match(body.operation_id, /^[a-f0-9-]{36}$/);
        assert.equal("key_counts" in body, false);
        const create = request.method() === "POST";
        const channel = create ? {id: "dedicated", revision: 0} : channels.find((c) => c.id === path.basename(url.pathname));
        if (create) channels.push(channel);
        else assert.equal(body.revision, channel.revision);
        Object.assign(channel, body, {revision: channel.revision + 1});
        for (const other of channels) {
          if (other === channel) continue;
          const remaining = other.default_user_ids.filter((id) => !channel.default_user_ids.includes(id));
          if (remaining.length !== other.default_user_ids.length) {
            other.default_user_ids = remaining;
            other.revision++;
          }
        }
        return route.fulfill({json: {channel}});
      }
      return route.fulfill({json: {}});
    });
    await serveDashboardArt(page);
    await page.goto("http://127.0.0.1:8765/manage#billing-channels");
    await page.evaluate((value) => {
      bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); hide("notice");
    }, session);
    const dialog = page.locator("#billing-channel-dialog"), review = page.locator("#billing-channel-review");
    const field = (name) => dialog.locator(`[name="${name}"]`);
    const edit = (id) => page.locator(`.billing-channel-card[data-channel-id="${id}"]`).getByRole("button", {name: "编辑"}).click();
    const save = () => dialog.locator("#billing-channel-save").click();
    const row = (name) => dialog.locator(".channel-member-row").filter({hasText: name});
    const check = (name) => row(name).locator("input").first();
    const preferred = (name) => row(name).locator("input").last();
    const query = dialog.locator("#channel-member-query");
    const confirm = async () => {
      await review.waitFor();
      const count = reads;
      await save();
      await dialog.waitFor({state: "hidden"});
      await page.waitForFunction(() => !billingChannelsLoading);
      assert.equal(reads, count + 1);
    };
    const screenshot = async (name) => {
      fs.mkdirSync(screenshots, {recursive: true});
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (await dialog.isVisible()) assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
      await page.screenshot({animations: "disabled", path: path.join(screenshots, "billing-channel-members-" + name + ".png")});
    };

    // A filtered selection must keep hidden targets and unrelated overrides.
    await edit("standard");
    assert.ok(await field("visibility").isDisabled());
    await dialog.locator("#billing-channel-members > summary").click();
    await check("小林").check();
    await query.fill("zhou");
    await dialog.locator("#channel-member-all").check();
    assert.match(await dialog.locator("#channel-member-selection").innerText(), /已选 2 人.*隐藏的 1/);
    await query.clear();
    await preferred("小林").check();
    await field("member_gpt_mode").selectOption("set");
    await field("member_gpt_rate").fill("0");
    await save();
    assert.match(await dialog.locator(".form-message").innerText(), /GPT 个人倍率必须大于 0/);
    await field("member_gpt_rate").fill("0.8");
    await save();
    assert.match(await review.innerText(), /1\.5× → 0\.8×/);
    assert.equal(writes.length, 0);
    await dialog.locator("#channel-review-back").click();
    assert.ok(await check("小林").isChecked());
    await page.setViewportSize({width: 1280, height: 1480});
    await dialog.evaluate((el) => { el.scrollTop = 0; document.activeElement.blur(); });
    await screenshot("rates");
    await page.setViewportSize({width: 320, height: 640});
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
    assert.ok(await field("member_gpt_rate").isVisible());
    await page.setViewportSize({width: 1440, height: 1100});
    await save();
    await confirm();
    assert.deepEqual(writes.at(-1).member_multipliers, [{user_id: "lin", claude: "1.2", gpt: "0.8"}, {user_id: "zhou", gpt: "0.8"}]);
    assert.deepEqual(writes.at(-1).default_user_ids, ["lin"]);

    // An exclusive grant may replace a member's previous personal default.
    await page.locator("#billing-channel-create").click();
    await field("name").fill("研发专线");
    await field("visibility").selectOption("selected");
    assert.ok(await field("is_default").isDisabled());
    assert.ok(await preferred("小林").isDisabled());
    await check("小林").check();
    await preferred("小林").check();
    await field("gpt_multiplier").fill("0.6");
    await save();
    await confirm();
    assert.deepEqual(writes.at(-1).member_ids, ["lin"]);
    assert.deepEqual(writes.at(-1).member_multipliers, []);
    assert.deepEqual(writes.at(-1).default_user_ids, ["lin"]);
    await page.locator("#billing-channel-lookup > summary").click();
    const lookup = page.locator("#billing-channel-user"), preview = page.locator("#billing-channel-preview");
    await lookup.fill("小林");
    await lookup.press("ArrowDown");
    await lookup.press("Enter");
    await preview.locator(".channel-option").first().waitFor();
    assert.equal(await preview.locator(".channel-option").count(), 3);
    assert.match(await preview.innerText(), /Claude 倍率卡有效至 2099/);
    assert.match(await preview.locator('[data-visibility="selected"]').innerText(), /研发专线.*新 Key 默认/s);
    assert.match(await preview.locator(".channel-option").filter({hasText: "标准渠道"}).innerText(), /1\.5×.*0\.8×/s);
    await lookup.blur();
    await screenshot("lookup");
    await lookup.fill("小周");
    assert.equal(await preview.locator(".channel-option").count(), 0);
    await page.locator("#billing-channel-user-results [role=option]").first().click();
    await preview.locator(".channel-option").first().waitFor();
    assert.equal(await preview.locator(".channel-option").count(), 2);
    assert.doesNotMatch(await preview.innerText(), /研发专线/);

    await edit("standard");
    await dialog.locator("#billing-channel-members > summary").click();
    assert.equal(await preferred("小林").isChecked(), false);
    await check("小林").check();
    await check("小周").check();
    await field("member_gpt_mode").selectOption("reset");
    await save();
    assert.match(await review.innerText(), /0\.8× → 1\.5×（恢复公共）/);
    await confirm();
    assert.deepEqual(writes.at(-1).member_multipliers, [{user_id: "lin", claude: "1.2"}]);

    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({colorScheme: "dark"});
    await edit("backup");
    await field("visibility").selectOption("selected");
    await check("小林").check();
    await dialog.locator("#billing-channel-families").evaluate((e) => {
      e.scrollIntoView({block: "start"}); document.activeElement.blur();
    });
    await screenshot("grant-mobile");
    await save();
    assert.match(await review.innerText(), /3 人失去权限，3 把 Key/);
    assert.match(await review.innerText(), /清除 2 人的个人倍率/);
    assert.match(await review.innerText(), /小周.*清除个人默认/s);
    await screenshot("revoke-mobile");
    await confirm();
    assert.deepEqual(writes.at(-1).member_multipliers, []);
    assert.deepEqual(writes.at(-1).default_user_ids, []);
    assert.deepEqual(writes.at(-1).expected_revocations, {zhou: 3});
    assert.deepEqual(writes.at(-1).member_ids, ["lin"]);
    await edit("backup");
    await check("小林").uncheck();
    await save();
    assert.match(await review.innerText(), /1 人失去权限，2 把 Key/);
    await confirm();
    assert.deepEqual(writes.at(-1).member_ids, []);
    await edit("dedicated");
    await field("visibility").selectOption("public");
    await save();
    await confirm();
    assert.deepEqual(writes.at(-1).member_ids, []);
    assert.deepEqual(writes.at(-1).default_user_ids, ["lin"]);
    await page.evaluate(() => resetBillingChannels());
    assert.equal(await preview.innerText(), "");
    assert.equal(await lookup.inputValue(), "");
    assert.equal(await dialog.locator(".channel-member-row").count(), 0);
    assert.deepEqual(errors, []);
    console.log("Owner channel access, bulk rates, defaults, review, revocation, reset and responsive checks passed.");
  } finally {
    await browser.close();
  }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
