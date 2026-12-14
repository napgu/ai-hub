"use strict";

// Optional real-browser regression. All HTTP traffic is intercepted locally.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assets = path.join(__dirname, "../assets");
const source = fs.readFileSync(path.join(assets, "app.js"), "utf8");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const models = ["gpt-alpha", "gpt-beta", "gpt-gamma"];
const users = [
  {user_id: "user-1", username: "alice", display_name: "Alice", role: "owner", status: "active"},
  {user_id: "user-2", username: "bob", display_name: "Bob", role: "member", status: "disabled"},
];
const permissions = new Map(models.flatMap((model) => users.map((user) => [`${model}/${user.user_id}`, model !== "gpt-beta"])));
const defaults = new Map(models.map((model) => [model, model !== "gpt-beta"]));
const initialState = {user: {id: "user-1", username: "alice", display_name: "Alice", role: "owner", status: "active"}, recently_verified: true,
  login_methods: {password: true}, devices: [], projects: [], api_keys: [], passkeys: []};

async function main() {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const context = await browser.newContext({viewport: {width: 1440, height: 1080}, locale: "zh-CN"});
    const page = await context.newPage();
    const errors = [], writes = [];
    const screenshots = process.env.SCREENSHOT_DIR || "/tmp/codex-gateway-feature-screenshots";
    fs.mkdirSync(screenshots, {recursive: true});
    let failWrite = false, failCatalog = false, nextRead = null;
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", async (route) => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, "http://127.0.0.1:8765");
      const send = (body, status = 200, contentType = "application/json") => route.fulfill({status, contentType, body: typeof body === "string" ? body : JSON.stringify(body)});
      if (url.pathname === "/") return send(fs.readFileSync(path.join(assets, "index.html"), "utf8"), 200, "text/html");
      if (url.pathname === "/static/style.css") return send(fs.readFileSync(path.join(assets, "style.css"), "utf8"), 200, "text/css");
      if (url.pathname === "/static/theme.js") return send(fs.readFileSync(path.join(assets, "theme.js"), "utf8"), 200, "application/javascript");
      if (url.pathname === "/static/favicon.svg") return send(fs.readFileSync(path.join(assets, "favicon.svg"), "utf8"), 200, "image/svg+xml");
      if (url.pathname === "/static/app.js") return send(app, 200, "application/javascript");
      if (url.pathname === "/favicon.ico") return route.fulfill({status: 204});
      if (url.pathname === "/auth/password/reauth" && request.method() === "POST") return send({});
      if (url.pathname === "/admin/model-catalog") return send({models: models.map((id) => ({id, group: "GPT"}))});
      if (url.pathname === "/admin/protocol-conversion" && request.method() === "GET") return send({claude_responses_enabled: false, revision: 1, updated_at: "2026-11-09T08:00:00Z"});
      if (url.pathname === "/admin/model-access/models" && failCatalog) return send({error: {message: "模拟目录失败"}}, 503);
      if (url.pathname === "/admin/model-access/models") return send({models: models.map((model) => ({model, default_enabled: defaults.get(model), enabled_user_count: users.filter((user) => permissions.get(`${model}/${user.user_id}`)).length, disabled_user_count: users.filter((user) => !permissions.get(`${model}/${user.user_id}`)).length}))});
      if (url.pathname === "/admin/model-access/users" && request.method() === "GET") {
        const selected = url.searchParams.getAll("models");
        const handler = nextRead;
        nextRead = null;
        if (handler && await handler(send, selected)) return;
        return send({models: selected, users: users.flatMap((user) => selected.map((model) => ({...user, model, enabled: permissions.get(`${model}/${user.user_id}`)})))});
      }
      if (request.method() === "PUT" && ["/admin/model-access/users", "/admin/model-access/defaults"].includes(url.pathname)) {
        const body = request.postDataJSON();
        writes.push({path: url.pathname, body});
        if (failWrite) return send({error: {message: "模拟批量操作失败"}}, failWrite === "conflict" ? 409 : 503);
        let changed = 0, target = 0;
        for (const model of body.models) {
          if (url.pathname.endsWith("/defaults")) { target++; changed += defaults.get(model) !== body.enabled ? 1 : 0; defaults.set(model, body.enabled); continue; }
          for (const user of users) {
            if (body.scope !== "all" && !body.user_ids.includes(user.user_id)) continue;
            const key = `${model}/${user.user_id}`;
            target++; changed += permissions.get(key) !== body.enabled ? 1 : 0;
            permissions.set(key, body.enabled);
          }
        }
        return send({target_count: target, changed_count: changed, results: []});
      }
      throw new Error(`Unexpected request: ${request.method()} ${url.pathname}`);
    });
    await page.goto("http://127.0.0.1:8765/#model-access");
    await page.evaluate(async (value) => { bindUI(); initializeDateFilters(); renderState(value); await loadModelAccess(); }, initialState);
    const row = (id) => page.locator("#model-access-user-rows tr").filter({has: page.locator(`input[value="${id}"]`)});
    const userCheck = (id) => page.locator(`#model-access-user-rows input[value="${id}"]`);
    const ready = () => page.waitForFunction(() => !byId("model-access-controls").disabled &&
      byId("model-access-user-rows").closest("table").parentElement.getAttribute("aria-busy") === "false");
    const beta = page.locator('#model-access-model-select .model-picker-checkbox[value="gpt-beta"]');
    const search = page.locator("#model-access-user-search");
    const retry = page.locator("#model-access-users-retry");
    const defaultEnable = page.locator("#model-access-default-enabled");
    const defaultDisable = page.locator("#model-access-default-disabled");
    const defaultReason = page.locator('#model-access-default-form input[name="reason"]');
    const defaultSave = page.locator('#model-access-default-form button[type="submit"]');
    const impact = page.locator("#model-access-default-impact");
    const capture = async (name) => {
      await page.evaluate(() => window.scrollTo({top: 0, behavior: "instant"}));
      await page.screenshot({path: path.join(screenshots, name), fullPage: true});
    };
    const assertLocked = async () => {
      assert.equal(await page.locator("#model-access-user-rows .model-access-toggle").count(), 0);
      for (const id of ["select-all", "enable-selected", "disable-selected", "enable-all", "disable-all"]) {
        assert.ok(await page.locator(`#model-access-${id}`).isDisabled(), id);
      }
      assert.ok(await defaultSave.isDisabled());
      await page.evaluate(() => {
        byId("model-access-enable-selected").dispatchEvent(new Event("click"));
        byId("model-access-disable-all").dispatchEvent(new Event("click"));
      });
    };
    await userCheck("user-1").check();
    // Model groups start collapsed; expand them before picking single models.
    await page.locator("#model-access-model-select .model-picker-brand").evaluateAll((groups) => groups.forEach((group) => { group.open = true; }));
    assert.equal(await defaultEnable.isChecked(), true);
    assert.ok(await defaultSave.isDisabled(), "unchanged default is not a save action");
    await page.locator('#model-access-users-form input[name="reason"]').fill("调整测试用户的模型权限");
    let release, started;
    const waiting = new Promise((resolve) => { started = resolve; });
    nextRead = () => new Promise((resolve) => { release = resolve; started(); });
    await beta.check();
    await waiting;
    await search.fill("alice");
    await assertLocked();
    assert.match(await page.locator("#model-access-user-rows").innerText(), /正在加载用户权限/);
    await capture("model-access-pending.png");
    // The second response must win, even when the earlier response finally succeeds.
    await beta.uncheck(); await ready();
    assert.match(await row("user-1").textContent(), /1 \/ 1 个模型/);
    const late = page.waitForResponse((response) => response.url().includes("models=gpt-beta"));
    release();
    await (await late).finished();
    await search.fill("");
    assert.match(await row("user-1").textContent(), /1 \/ 1 个模型/);
    nextRead = async (send) => { await send({error: {message: "模拟权限失败"}}, 503); return true; };
    await beta.check(); await retry.waitFor();
    await search.fill("alice");
    await assertLocked();
    assert.match(await page.locator("#model-access-user-rows").innerText(), /模拟权限失败/);
    await capture("model-access-retry.png");
    nextRead = async (send) => { await send({models: ["gpt-alpha"], users: []}); return true; };
    await retry.click(); await ready();
    assert.match(await page.locator("#model-access-user-rows").innerText(), /与所选模型不一致/);
    await assertLocked();
    await retry.click(); await ready();
    assert.equal(await search.inputValue(), "alice");
    assert.equal(await userCheck("user-2").count(), 0);
    await search.fill("");
    assert.equal(writes.length, 0);
    assert.equal(await userCheck("user-1").isChecked(), true, "model changes preserve users");
    await userCheck("user-2").check();
    await search.fill("bob");
    assert.match(await page.locator("#model-access-user-visibility").innerText(), /可见 1，隐藏 1/);
    await page.locator("#model-access-user-review summary").click();
    assert.match(await page.locator("#model-access-user-names").innerText(), /Alice.*已隐藏/);
    assert.match(await page.locator("#model-access-users-impact").innerText(), /已选 2 人，预计可启用 2 项，或禁用 2 项/);
    const cancelHidden = page.waitForEvent("dialog").then(async (dialog) => {
      assert.match(dialog.message(), /隐藏的 1 位用户.*预计禁用 2 项权限/s);
      await dialog.dismiss();
    });
    await page.locator("#model-access-disable-selected").click();
    await cancelHidden;
    assert.equal(writes.length, 0);
    await page.locator("#model-access-user-remove-hidden").click();
    assert.equal(await userCheck("user-2").isChecked(), true);
    await search.fill("");
    assert.equal(await userCheck("user-1").isChecked(), false);
    await page.locator("#model-access-user-clear").click();
    assert.equal(await userCheck("user-2").isChecked(), false);
    await userCheck("user-1").check();
    assert.match(await row("user-1").textContent(), /部分启用/);
    assert.match(await page.locator("#model-access-selected-count").textContent(), /2 个模型 × 1 位用户.*2 项权限/);
    assert.equal(await defaultEnable.isChecked(), false);
    assert.equal(await defaultDisable.isChecked(), false);
    assert.match(await impact.innerText(), /请先选择/);
    await defaultReason.fill("为新用户开放模型试用");
    assert.ok(await defaultSave.isDisabled());
    await defaultReason.press("Enter");
    await page.locator("#model-access-default-form").dispatchEvent("submit");
    assert.equal(writes.length, 0, "mixed defaults require a decision");
    await defaultDisable.check();
    assert.match(await impact.innerText(), /将禁用 1 个模型，1 个保持不变/);
    assert.ok(await defaultSave.isEnabled());
    await defaultEnable.check();
    assert.match(await impact.innerText(), /将启用 1 个模型，1 个保持不变/);
    await capture("model-access-impact.png");
    await page.locator('#model-access-model-select input[type="search"]').fill("gamma");
    assert.equal(await page.locator("#model-access-model-select .model-picker-choice:visible").count(), 1);
    assert.match(await page.locator("#model-access-model-count").textContent(), /已选 2/);
    assert.match(await page.locator("#model-access-model-visibility").textContent(), /可见 0，隐藏 2/);
    page.once("dialog", (dialog) => dialog.dismiss());
    await page.locator("#model-access-model-remove-hidden").click();
    assert.equal(await defaultEnable.isChecked(), true);
    assert.equal(await page.locator("#model-access-model-select .model-picker-checkbox:checked").count(), 2);
    await page.locator('#model-access-model-select input[type="search"]').fill("");
    await page.locator('#model-access-users-form input[name="reason"]').fill("Enable selected pairs");
    await page.locator("#model-access-enable-selected").click();
    await page.waitForFunction(() => !byId("model-access-users-form").elements.reason.value); await ready();
    assert.deepEqual(writes[0].body, {models: ["gpt-alpha", "gpt-beta"], enabled: true, scope: "selected", reason: "Enable selected pairs", user_ids: ["user-1"]});
    assert.equal(permissions.get("gpt-beta/user-2"), false, "unselected users are unaffected");
    assert.equal(await userCheck("user-1").isChecked(), true, "successful refresh preserves users");
    assert.equal(await page.locator("#model-access-model-select .model-picker-checkbox:checked").count(), 2);
    assert.ok(await page.evaluate(() => hasUnsavedAccessChanges()));
    assert.equal(await defaultReason.inputValue(), "为新用户开放模型试用");
    assert.ok(await defaultEnable.isChecked(), "saving user permissions preserves a different default draft");
    await page.locator("#model-access-refresh").click(); await ready();
    assert.ok(await defaultEnable.isChecked(), "refresh preserves the default draft");
    page.once("dialog", (dialog) => dialog.accept());
    await page.locator("#model-access-model-select button", {hasText: "清空"}).click(); await ready();
    assert.equal(await defaultReason.inputValue(), "");
    await search.fill("bob"); await assertLocked();
    await search.fill("");
    await page.getByLabel("全选当前目录模型", {exact: true}).check(); await ready();
    assert.equal(await userCheck("user-1").isChecked(), true, "clearing models preserves users");
    await page.locator('#model-access-users-form input[name="reason"]').fill("Disable all selected models");
    page.once("dialog", (dialog) => { assert.match(dialog.message(), /全部现有用户.*2 人 × 3 个模型.*预计禁用 5 项/s); dialog.accept(); });
    await page.locator("#model-access-disable-all").click();
    await page.waitForFunction(() => !byId("model-access-users-form").elements.reason.value); await ready();
    assert.equal(writes[1].body.scope, "all");
    assert.equal("user_ids" in writes[1].body, false);
    assert.equal(writes[1].body.models.length, 3);
    assert.ok(await defaultSave.isDisabled(), "a new mix clears the previous decision");
    await defaultEnable.check();
    assert.match(await impact.innerText(), /将启用 1 个模型，2 个保持不变/);
    await defaultReason.fill("Enable future users");
    await page.evaluate(() => { state.recently_verified = false; });
    await defaultSave.click();
    await page.locator("#reauth-dialog[open]").waitFor();
    assert.equal(writes.length, 2);
    assert.ok(await beta.isDisabled(), "the verification is bound to its model selection");
    await page.keyboard.press("Escape"); await ready();
    assert.equal(writes.length, 2);
    assert.equal(await defaultReason.inputValue(), "Enable future users");
    assert.ok(await defaultEnable.isChecked());
    await defaultSave.click();
    await page.locator('#reauth-form input[name="password"]').fill("local-only");
    await page.locator('#reauth-form button[type="submit"]').click();
    await page.waitForFunction(() => !byId("model-access-default-form").elements.reason.value); await ready();
    assert.equal(writes[2].path, "/admin/model-access/defaults");
    assert.ok([...defaults.values()].every(Boolean));
    assert.ok([...permissions.values()].every((enabled) => !enabled), "defaults do not change existing users");
    assert.equal(await page.evaluate(() => hasUnsavedAccessChanges()), false);
    assert.ok(await page.locator("#model-access-disable-selected").isDisabled());
    assert.ok(await page.locator("#model-access-disable-all").isDisabled());
    failWrite = true;
    await page.locator('#model-access-users-form input[name="reason"]').fill("Failure preserves selection");
    await page.locator("#model-access-enable-selected").click();
    await page.waitForFunction(() => !byId("model-access-enable-selected").disabled);
    assert.equal(await userCheck("user-1").isChecked(), true);
    assert.equal(await page.locator("#model-access-model-select .model-picker-checkbox:checked").count(), 3);
    assert.match(await row("user-1").textContent(), /全部禁用/);
    failWrite = "conflict";
    await page.locator("#model-access-enable-selected").click();
    await page.waitForFunction(() => modelAccessConflict && !modelAccessSaving);
    assert.ok(await page.locator("#model-access-enable-selected").isDisabled());
    assert.equal(await page.locator('#model-access-users-form input[name="reason"]').inputValue(), "Failure preserves selection");
    permissions.set("gpt-beta/user-1", true);
    await page.locator("#model-access-refresh").click(); await ready();
    assert.match(await page.locator("#model-access-users-impact").innerText(), /已选 1 人，预计可启用 2 项，或禁用 1 项/);
    assert.equal(await page.locator('#model-access-users-form input[name="reason"]').inputValue(), "Failure preserves selection");
    assert.ok(await page.locator("#model-access-enable-selected").isEnabled());
    failWrite = false;
    await page.evaluate(async () => {
      await loadModelAccess();
      setLocalMessage(byId("model-access-users-form"));
      setLocalMessage(byId("model-access-default-form"));
      byId("model-access-users-form").elements.reason.value = "";
      byId("model-access-default-form").elements.reason.value = "";
      hide("notice");
    });
    assert.equal(await userCheck("user-1").isChecked(), true, "manual refresh preserves users");
    failCatalog = true;
    await page.evaluate(() => loadModelAccess());
    await page.locator("#model-access-models-retry").waitFor();
    await search.fill("alice"); await assertLocked();
    failCatalog = false;
    await page.locator("#model-access-models-retry").click(); await ready();
    assert.ok(await userCheck("user-1").isChecked());
    await search.fill("");
    await capture("model-access-desktop.png");
    await page.setViewportSize({width: 390, height: 844});
    await capture("model-access-mobile.png");
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, "mobile should not overflow viewport");
    await page.setViewportSize({width: 320, height: 720});
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, "small mobile should not overflow viewport");
    // Reload during verification invalidates the operation, even if the same model ids are selected.
    await defaultDisable.check();
    await defaultReason.fill("Review defaults");
    const beforeReload = writes.length;
    await page.evaluate(() => { state.recently_verified = false; });
    await defaultSave.click();
    await page.locator("#reauth-dialog[open]").waitFor();
    await page.evaluate(() => loadModelAccess());
    await ready();
    assert.ok(await page.locator("#reauth-dialog").isHidden());
    assert.equal(writes.length, beforeReload);
    await page.evaluate(() => handleUnauthorized());
    assert.equal(await page.evaluate(() => hasUnsavedAccessChanges()), false);
    assert.equal(await page.locator("#model-access-user-names").textContent(), "");
    assert.equal(await defaultReason.inputValue(), "");
    assert.equal(await userCheck("user-1").count(), 0);
    assert.deepEqual(errors, []);
    console.log("Model batch browser regression passed; screenshots:", screenshots);
  } finally { await browser.close(); }
}
main().catch((error) => { console.error(error); process.exitCode = 1; });
