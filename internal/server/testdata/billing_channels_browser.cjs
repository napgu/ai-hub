"use strict";
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const screenshots = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const owner = {id: "synthetic-owner", username: "lin", display_name: "林同学", role: "owner", status: "active"};
const key = {id: "api-old", name: "工作凭证", key_prefix: "gw_test", status: "active", secret_available: true,
  channel_id: "standard", channel_name: "标准渠道", allow_member_channel: true};
const session = {user: owner, recently_verified: true, login_methods: {password: true}, projects: [], api_keys: [key], passkeys: []};
const accounts = [
  {id: "oauth", label: "写作", credential_kind: "oauth", provider: "codex", usable: true},
  {id: "combo", label: "多模态", credential_kind: "combination", provider: "codex", usable: true},
  {id: "claude", label: "推理", credential_kind: "supplier", provider: "anthropic", usable: false},
];
const models = ["gpt-5.4", "gpt-image-2", "claude-sonnet-4-6", "gemini-3.8-flash-high"];
const channelPath = "/admin/billing/channels";
const standard = {id: "standard", name: "默认渠道", is_default: true, revision: 1, families: {
  gpt: {enabled: true, multiplier: "1"}, gemini: {enabled: true, multiplier: "1"}, claude: {enabled: true, multiplier: "1"},
}};
const discount = {id: "discount", name: "轻量创作", is_default: false, revision: 2, families: {
  gpt: {enabled: true, multiplier: "0.8"}, gemini: {enabled: true, multiplier: "0.75"}, claude: {enabled: false, multiplier: "1"},
}};
const premium = {id: "premium", name: "高级推理", is_default: false, revision: 1, families: {
  gpt: {enabled: true, multiplier: "1.2"}, gemini: {enabled: false, multiplier: "1"}, claude: {enabled: true, multiplier: "1.5"},
}};
const userChannels = [
  {id: "standard", visibility: "public", name: "标准渠道", model_ids: models, families: {
    gpt: {enabled: true, multiplier: "0.8", public_multiplier: "1.5"},
    gemini: {enabled: true, multiplier: "1.0", public_multiplier: "1"},
    claude: {enabled: true, multiplier: "1.2", public_multiplier: "1"},
  }},
  {id: "discount", visibility: "selected", name: "轻量创作", is_default: true, model_ids: [models[0], models[3]], families: discount.families},
  {id: "premium", visibility: "public", name: premium.name, model_ids: models, families: premium.families},
];

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1000}, locale: "zh-CN", timezoneId: "Asia/Shanghai"});
    page.setDefaultTimeout(7000);
    const errors = [], writes = [], events = [], channels = [standard, discount, premium];
    for (const channel of channels) Object.assign(channel, {model_ids: [...models], provider_mode: "all", account_ids: []});
    let failSave = false;
    let reads = 0;
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("dialog", (dialog) => dialog.accept());
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (value, status = 200, contentType = "application/json") =>
        route.fulfill({status, contentType, body: typeof value === "string" ? value : JSON.stringify(value)});
      if (["/manage", "/keys", "/channels"].includes(url.pathname)) return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
      if (url.pathname.startsWith("/static/")) {
        const name = path.basename(url.pathname);
        return send(name === "app.js" ? app : dashboardAsset(name), 200,
          name.endsWith(".css") ? "text/css" : name.endsWith(".svg") ? "image/svg+xml" : "application/javascript");
      }
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === channelPath && request.method() === "GET") {
        reads++;
        return send({channels, models, accounts});
      }
      if (url.pathname === "/admin/state") return send(session);
      if (url.pathname === "/admin/api-keys/channels") return send({channels: userChannels});
      if (url.pathname === "/admin/api-keys/api-old/channel") {
        assert.equal(request.method(), "PUT");
        const body = request.postDataJSON();
        assert.deepEqual(body, {channel_id: "discount", allow_member_channel: false});
        Object.assign(key, body, {channel_name: "轻量创作", channel_revoked: false});
        return send(key);
      }
      if (url.pathname === "/admin/model-access/models") {
        return send({models: models.map((model) => ({model, default_enabled: true, enabled_user_count: 1, disabled_user_count: 0}))});
      }
      if (url.pathname === "/admin/model-catalog") {
        return send({models: models.map((id) => ({id, group: id.startsWith("gpt") ? "GPT" : id.startsWith("gemini") ? "Gemini" : "Claude"}))});
      }
      if (url.pathname === "/admin/model-access/users") return send({models: [models[0]], users: []});
      if (url.pathname === channelPath + "/models") {
        assert.equal(request.method(), "PUT");
        const body = request.postDataJSON();
        assert.equal(body.model, "gpt-5.4");
        assert.deepEqual(body.channel_ids.sort(), ["discount", "standard"]);
        assert.deepEqual(body.revisions, Object.fromEntries(channels.map((item) => [item.id, item.revision])));
        assert.match(body.operation_id, /^[a-f0-9-]{36}$/);
        for (const channel of channels) if (!body.channel_ids.includes(channel.id)) {
          channel.model_ids = channel.model_ids.filter((item) => item !== body.model);
          channel.revision++;
        }
        return route.fulfill({status: 204});
      }
      if (url.pathname === "/auth/password/reauth") {
        events.push("verified");
        return send({ok: true});
      }
      if (url.pathname === channelPath || url.pathname.startsWith(channelPath + "/")) {
        const method = request.method(), body = request.postDataJSON();
        const id = method === "POST" ? "created" : url.pathname.split("/").pop();
        assert.match(body.operation_id, /^[a-f0-9-]{36}$/);
        writes.push({method, id, body, raw: request.postData()});
        events.push("write");
        if (failSave) return send({error: {message: "模拟保存失败"}}, 503);
        const index = channels.findIndex((channel) => channel.id === id);
        if (method === "DELETE") {
          assert.equal(body.revision, channels[index].revision);
          if (channels[index].model_ids.length) return send({error: {message: "仍有 API Key 或模型使用此渠道"}}, 409);
          channels.splice(index, 1);
          return route.fulfill({status: 204});
        }
        if (method === "PUT") assert.equal(body.revision, channels[index].revision);
        if (body.is_default) for (const channel of channels) if (channel.is_default && channel.id !== id) {
          channel.is_default = false;
          channel.revision++;
        }
        const saved = {id, name: body.name, families: body.families, is_default: body.is_default,
          provider_mode: body.provider_mode, account_ids: body.account_ids, model_ids: body.model_ids,
          revision: method === "POST" ? 1 : body.revision + 1};
        if (method === "POST") channels.push(saved);
        else channels[index] = saved;
        return send({channel: saved});
      }
      if (url.pathname === "/admin/billing/me") return send({user: owner, cash_balance_usd: "0", subscriptions: []});
      if (url.pathname === "/admin/usage") return send({summary: {requests: 0, tokens: 0, error_rate: 0}, requests: []});
      return send({});
    });
    await serveDashboardArt(page);
    await page.goto("http://127.0.0.1:8765/manage#billing-channels");
    await page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, session);
    const card = (id) => page.locator('.billing-channel-card[data-channel-id="' + id + '"]');
    const dialog = page.locator("#billing-channel-dialog");
    const field = (name) => dialog.locator('[name="' + name + '"]');
    const save = () => dialog.locator("#billing-channel-save").click();
    const message = page.locator("#billing-channels-message");
    await card("standard").waitFor();
    assert.match(await card("standard").textContent(), /GPT1\.0×Gemini1\.0×Claude1\.0×/);
    assert.equal(await card("standard").getByRole("button", {name: "删除"}).count(), 0);
    await card("standard").getByRole("button", {name: "编辑"}).click();
    assert.equal(await field("name").isDisabled(), false);
    await field("name").fill("标准渠道");
    assert.equal(await field("is_default").isDisabled(), true);
    assert.equal(await field("gemini_enabled").isDisabled(), false);
    assert.equal(await field("gemini_enabled").isChecked(), true);
    await field("gpt_multiplier").fill("0");
    await save();
    assert.match(await dialog.locator(".form-message").textContent(), /GPT 倍率必须大于 0/);
    assert.equal(writes.length, 0);
    await page.evaluate(() => { state.recently_verified = false; });
    await field("gpt_multiplier").fill("0.950000000001");
    await save();
    await page.locator("#reauth-dialog").waitFor({state: "visible"});
    assert.equal(writes.length, 0);
    await page.locator('#reauth-form input[name="password"]').fill("synthetic-password");
    await page.locator('#reauth-form button[type="submit"]').click();
    await dialog.waitFor({state: "hidden"});
    assert.deepEqual(events.slice(0, 2), ["verified", "write"]);
    assert.equal(writes[0].body.families.gpt.multiplier, "0.950000000001");
    assert.equal(writes[0].body.families.gemini.enabled, true);
    assert.match(await card("standard").textContent(), /0\.950000000001×/);

    await page.locator("#billing-channel-create").click();
    await field("name").fill("临时渠道");
    await field("claude_enabled").uncheck();
    await field("gemini_multiplier").fill("1.125");
    await dialog.locator("#billing-channel-model-details > summary").click();
    await dialog.getByRole("button", {name: "清空", exact: true}).click();
    assert.match(await dialog.locator("#billing-channel-warning").textContent(), /未开放任何模型/);
    await dialog.locator("#billing-channel-model-details > summary").click();
    failSave = true;
    await save();
    await dialog.getByText("模拟保存失败").waitFor();
    failSave = false;
    await save();
    await dialog.waitFor({state: "hidden"});
    assert.equal(writes[1].raw, writes[2].raw);
    assert.deepEqual(writes[2].body.families.claude, {enabled: false, multiplier: "1.0"});
    assert.match(await card("created").textContent(), /Claude关闭/);
    await card("created").getByRole("button", {name: "删除"}).click();
    await card("created").waitFor({state: "detached"});
    assert.match(await message.textContent(), /已删除/);
    await card("discount").getByRole("button", {name: "删除"}).click();
    await message.getByText(/仍有 API Key 或模型使用此渠道/).waitFor();
    assert.equal(await card("discount").count(), 1);
    assert.deepEqual(writes[2].body.model_ids, []);
    await card("discount").getByRole("button", {name: "编辑"}).click();
    await field("is_default").check();
    await field("provider_mode").selectOption("selected");
    assert.match(await dialog.locator("#billing-channel-warning").textContent(), /没有可用的指定供应商/);
    await dialog.locator("#billing-channel-accounts [aria-label='全选 Codex 账号']").check();
    await dialog.locator("#billing-channel-accounts .plan-scope-provider").filter({hasText: "Codex"}).locator("summary").click();
    assert.equal(await dialog.locator("#billing-channel-warning").isVisible(), false);
    await dialog.locator("#billing-channel-model-details > summary").click();
    await dialog.locator("#billing-channel-models [data-brand='GPT'] summary").click();
    await dialog.locator("#billing-channel-models [value='gpt-image-2']").uncheck();
    await dialog.locator("#billing-channel-model-details > summary").click();
    fs.mkdirSync(screenshots, {recursive: true});
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "billing-channel-edit-desktop.png")});
    await page.setViewportSize({width: 390, height: 844});
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "billing-channel-edit-mobile.png")});
    await save();
    await dialog.waitFor({state: "hidden"});
    await page.waitForFunction(() => !billingChannelsLoading);
    assert.equal(writes.at(-1).body.is_default, true);
    assert.equal(writes.at(-1).body.provider_mode, "selected");
    assert.deepEqual(writes.at(-1).body.account_ids, ["oauth", "combo"]);
    assert.deepEqual(writes.at(-1).body.model_ids, ["gpt-5.4", "claude-sonnet-4-6", "gemini-3.8-flash-high"]);
    assert.equal(await card("discount").getByRole("button", {name: "删除"}).count(), 0);
    assert.equal(await card("standard").getByRole("button", {name: "删除"}).count(), 1);
    await page.setViewportSize({width: 1440, height: 1000});
    await page.locator("#billing-channels-refresh").click();
    await page.waitForFunction(() => !billingChannelsLoading);
    await page.evaluate(() => hide("notice"));

    fs.mkdirSync(screenshots, {recursive: true});
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "billing-channels-desktop.png"), fullPage: true});
    await page.setViewportSize({width: 390, height: 844});
    await page.evaluate(() => window.scrollTo(0, 0));
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "billing-channels-mobile.png"), fullPage: true});

    await page.evaluate(() => { location.hash = "model-access"; });
    await page.locator("#model-channel-edit").click();
    const model = page.locator("#model-channel-dialog");
    await model.locator("select").selectOption("gpt-5.4");
    await model.locator('[value="premium"]').uncheck();
    await model.locator("#model-channel-save:enabled").waitFor();
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "model-channels-mobile.png")});
    await model.locator("#model-channel-save").click();
    await model.waitFor({state: "hidden"});
    assert.equal(channels.find((c) => c.id === "premium").model_ids.includes("gpt-5.4"), false);
    await page.evaluate(() => { location.hash = "billing-channels"; });
    await page.waitForFunction(() => !billingChannelsLoading && location.hash === "#billing-channels");
    const ownerReads = reads;
    await page.evaluate(() => { renderState({...state, user: {...state.user, role: "member"}}); });
    assert.equal(await page.locator('nav [data-view="billing-channels"]').isVisible(), false);
    assert.equal(await page.locator('[data-section="billing-channels"]').isVisible(), false);
    assert.equal(await page.evaluate(() => location.pathname + location.hash), "/manage");
    assert.equal(reads, ownerReads);
    session.user = {...owner, role: "member"};
    const initPersonal = () => page.evaluate((value) => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, session);
    const catalog = page.locator("#my-channels");
    const checkRates = async (host) => {
      const options = host.locator(".channel-option");
      await options.first().waitFor();
      assert.equal(await options.count(), 3);
      assert.match(await options.first().textContent(), /轻量创作专属新 Key 默认/);
      assert.equal(await host.locator(".channel-default").count(), 1);
      assert.equal(await options.nth(1).locator(".channel-kind").textContent(), "公共");
      assert.equal(await options.nth(1).locator("del").count(), 2);
      assert.equal(await options.nth(1).locator('[data-change="lower"] del').textContent(), "1.5×");
      assert.equal(await options.nth(1).locator('[data-change="lower"] strong').textContent(), "0.8×");
      assert.equal(await options.nth(1).locator('[data-change="higher"] strong').textContent(), "1.2×");
      assert.equal(await options.last().locator("del").count(), 0);
      assert.ok(await options.evaluateAll((cards) => cards.every((el) => el.scrollWidth <= el.clientWidth)));
    };
    await page.goto("http://127.0.0.1:8765/channels");
    await initPersonal();
    await checkRates(catalog);
    await page.reload();
    await initPersonal();
    await checkRates(catalog);
    await page.locator("#navigation-toggle").click();
    await page.locator('#sidebar [data-view="channels"][aria-current="page"]').waitFor();
    await page.keyboard.press("Escape");
    await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; document.activeElement.blur(); });
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "my-channels-mobile.png"), fullPage: true});
    await page.setViewportSize({width: 1440, height: 1000});
    await page.evaluate(() => { document.documentElement.dataset.theme = "light"; });
    await catalog.locator("summary").first().click();
    assert.match(await catalog.innerText(), /gpt-5.4/);
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "my-channels-desktop.png"), fullPage: true});
    await page.locator(".user-navigation [data-view=resources]").click();
    await page.waitForURL("http://127.0.0.1:8765/keys");
    await page.locator("#new-key").click();
    const create = page.locator("#key-dialog");
    const selected = (host) => host.locator("[name=channel_id]:checked");
    await checkRates(create);
    assert.equal(await selected(create).inputValue(), "discount");
    assert.equal(await create.locator("[name=allow_member_channel]").isChecked(), true);
    assert.match(await create.innerText(), /未开放/);
    await selected(create).focus();
    await page.keyboard.press("ArrowDown");
    assert.equal(await selected(create).inputValue(), "standard");
    await create.locator("summary").click();
    assert.match(await create.innerText(), /claude-sonnet-4-6/);
    await create.locator("[value=discount]").check();
    await create.locator("summary").click();
    assert.match(await create.innerText(), /gpt-5.4/);
    assert.doesNotMatch(await create.innerText(), /claude-sonnet-4-6|gpt-image-2/);
    assert.ok(await create.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await create.locator("summary").click();
    await create.evaluate((el) => { el.scrollTop = 0; document.activeElement.blur(); });
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "key-channels-desktop.png")});
    await page.setViewportSize({width: 390, height: 1040});
    await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; });
    await checkRates(create);
    await create.evaluate((el) => { el.scrollTop = 0; });
    await page.screenshot({animations: "disabled", path: path.join(screenshots, "key-channels-mobile.png")});
    await page.setViewportSize({width: 320, height: 640});
    await checkRates(create);
    assert.ok(await create.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await create.locator("[data-close]").click();
    await page.getByRole("button", {name: "修改渠道"}).first().click();
    const edit = page.locator("#key-channel-dialog");
    await checkRates(edit);
    assert.equal(await selected(edit).inputValue(), "standard");
    await edit.locator("[data-close]").click();
    Object.assign(key, {channel_id: "revoked", channel_name: "", channel_revoked: true});
    await page.evaluate((value) => renderState(value), session);
    await page.locator("#keys").getByText(/请重新选择渠道/).waitFor();
    await page.getByRole("button", {name: "修改渠道"}).first().click();
    await edit.getByText(/请重新选择渠道/).waitFor();
    assert.equal(await selected(edit).count(), 0);
    await edit.locator("[value=discount]").check();
    await edit.locator("[name=allow_member_channel]").uncheck();
    await edit.locator("[type=submit]").click();
    await edit.waitFor({state: "hidden"});
    await page.locator("#keys").getByText(/轻量创作 · 成员渠道已关闭/).waitFor();
    assert.equal(key.allow_member_channel, false);
    // A role-preserving account switch must forget hidden catalogs and pickers.
    userChannels.splice(0, userChannels.length, {...userChannels[2], is_default: true});
    await page.evaluate((value) => renderState(value), {...session, user: {...session.user, id: "other"}, api_keys: []});
    assert.doesNotMatch(await catalog.textContent(), /轻量创作|标准渠道/);
    assert.doesNotMatch(await create.textContent(), /轻量创作|标准渠道/);
    assert.doesNotMatch(await edit.textContent(), /轻量创作|标准渠道/);
    await page.locator("#new-key").click();
    await selected(create).waitFor();
    assert.equal(await selected(create).inputValue(), "premium");
    assert.equal(await create.locator(".channel-option").count(), 1);
    assert.equal(await create.locator("del").count(), 0);
    assert.equal(reads, ownerReads);
    assert.deepEqual(errors, []);
    console.log("Billing channels: default switch, provider and model scopes, key creation and edit, reauthentication, retry, deletion and responsive checks passed.");
  } finally {
    await browser.close();
  }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
