"use strict";

// Run manually with PLAYWRIGHT_MODULE and PLAYWRIGHT_CHROMIUM_EXECUTABLE as needed.
// Intercept all requests locally. Fixtures have no credentials or usable codes.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const output = process.env.SCREENSHOT_DIR || path.join(__dirname, "../../../docs/screenshots");
const source = dashboardAsset("app.js");
const app = source.slice(0, source.lastIndexOf("\nstart().catch("));
const origin = "http://127.0.0.1:8765";
const owner = {id: "owner", role: "owner", username: "yunzhou", display_name: "云舟", status: "active"};
const users = [owner, {id: "alice", username: "alice", display_name: "青溪"}, {id: "bob", username: "bob", display_name: "听澜"}];
const standard = {id: "standard", name: "标准渠道", visibility: "public", is_default: true, model_ids: ["gpt-5.4", "gemini-pro"],
  families: {gpt: {enabled: true, multiplier: "1"}, gemini: {enabled: true, multiplier: "1.2"}, claude: {enabled: false}}};
const session = {user: owner, recently_verified: true, recent_verification_required: false, login_methods: {password: true},
  projects: [], passkeys: [], api_keys: [{id: "key", status: "active", name: "工作凭证", key_prefix: "gw_test", channel_id: "standard"}]};
const instant = days => new Date(Date.now() + days * 86400000).toISOString();
const gift = {kind: "GIFT", guga_amount: "20"};
const topup = {kind: "TOPUP", cny_amount: "20", guga_per_cny: "2", guga_amount: "40"};
const sub = {kind: "SUB", name: "云帆月卡", period_days: 28, period_count: 1, allowance_usd: "100", model_ids: ["family:gpt"]};
const rate = {kind: "RATE", channel_id: "standard", channel_name: "标准渠道", duration_days: 7, rates: {gpt: "0.7"}};
const cards = [
  {id: "gift", source: "code", benefit: gift, received_at: instant(-4), expires_at: instant(3)},
  {id: "topup", source: "direct", benefit: topup, received_at: instant(-1)},
  {id: "subscription", source: "code", benefit: sub, received_at: instant(-1), expires_at: instant(14)},
  {id: "rate", source: "direct", benefit: rate, received_at: instant(-1), expires_at: instant(30)},
  {id: "old", source: "code", benefit: gift, received_at: instant(-30), used_at: instant(-15), result: {balance_after: "20"}},
  {id: "expired", source: "direct", benefit: sub, received_at: instant(-30), expires_at: instant(-1)},
];
const wallet = "/admin/billing/me/cards", batches = "/admin/billing/redemption-batches";
const fixtures = [], writes = [], errors = [];
let overlap = true, stale = true, lost = false, batchRetry;
const listRequests = [];
const code = "GIFT-TEST-SECRET";
const cardStatus = card => card.used_at ? "used" : Date.parse(card.expires_at) < Date.now() ? "expired" : "available";

async function routeRequest(route) {
  const req = route.request(), url = new URL(req.url()), pathname = url.pathname;
  const send = (json, status = 200) => route.fulfill({json, status});
  assert.equal(url.origin, origin);
  assert(!url.href.includes("SECRET"));
  if (["/cards", "/manage"].includes(pathname)) return route.fulfill({path: path.join(__dirname, "../assets/index.html"), contentType: "text/html"});
  if (pathname.startsWith("/static/")) {
    const name = path.basename(pathname);
    return route.fulfill({body: name === "app.js" ? app : dashboardAsset(name),
      contentType: name.endsWith(".css") ? "text/css" : name.endsWith(".svg") ? "image/svg+xml" : "application/javascript"});
  }
  if (pathname === "/admin/state") return send(session);
  if (pathname === "/admin/model-catalog") return send({models: [{id: "gpt-5.4", group: "GPT"}]});
  if (pathname === "/admin/billing/me") return send({user: owner, cash_balance_usd: "15", subscriptions: []});
  if (pathname === "/admin/billing/channels") return send({channels: [standard], accounts: [], users, models: standard.model_ids});
  if (pathname === "/admin/api-keys/channels") return send({channels: [standard]});
  if (pathname === "/admin/billing/settings") return send({settings: {usd_per_cny: "2"}});
  if (req.method() === "POST") {
    const body = req.postDataJSON();
    if (pathname === wallet + "/batch-preview") {
      assert.deepEqual(Object.keys(body), ["card_ids"]);
      const previews = body.card_ids.map(id => {
        const card = cards.find(c => c.id === id);
        if (id === "removed") return {card: {id, benefit: {kind: ""}}, blocked: "卡片已失效，请移除后重试。"};
        if (id === "rate") return {card, current_rates: {gpt: "0.6"}, rates: {gpt: "0.6"},
          warnings: ["GPT 已有倍率卡，重叠期间只取最低倍率。使用后不会立即降价，仍会消耗有效期。"]};
        return {card};
      });
      return send({previews, ...(!previews.some(q => q.blocked) && {quote_token: "batch-token"})});
    }
    assert.match(body.operation_id, /^[a-f0-9-]{36}$/);
    writes.push({pathname, body});
    if (pathname === wallet + "/batch-use") {
      assert.deepEqual(body.card_ids, ["extra-0", "extra-11"]);
      assert.equal(body.quote_token, "batch-token");
      if (!batchRetry) {
        batchRetry = body;
        return route.abort("failed");
      }
      assert.deepEqual(body, batchRetry);
      const used_at = instant(0);
      return send({cards: body.card_ids.map(id => Object.assign(cards.find(card => card.id === id),
        {used_at, result: {balance_after: "40"}}))});
    }
    if (pathname === wallet + "/expired/delete") {
      const index = cards.findIndex(c => c.id === "expired");
      assert(index >= 0 && cardStatus(cards[index]) === "expired");
      cards.splice(index, 1);
      return send({deleted: true});
    }
    if (pathname === wallet + "/redeem") {
      assert.deepEqual(Object.keys(body).sort(), ["code", "operation_id"]);
      if (body.code !== code || cards.some(c => c.id === "new")) return send({error: {message: "兑换码不可用"}}, 400);
      const card = {id: "new", benefit: gift, source: "code", received_at: instant(0)};
      cards.push(card);
      return send({card});
    }
    if (pathname.startsWith(wallet + "/")) {
      const card = cards.find(c => c.id === pathname.split("/").at(-2));
      assert.equal(body.quote_token, "preview-" + card.id);
      assert(!card.used_at);
      if (stale) { stale = false; return send({error: {message: "余额已变化，请重新核对"}}, 409); }
      card.used_at = instant(0);
      card.result = card.id === "rate" ? {ends_at: instant(7), rates: {gpt: "0.7"}} :
        card.id === "subscription" ? {subscription_id: "new-sub", ends_at: instant(28)} :
        {balance_after: card.id === "topup" ? "55" : "15", ledger_id: 7};
      return send({card});
    }
    if (pathname === batches + "/preview") {
      const total = body.quantity || body.user_ids.length * body.cards_per_user;
      const benefit = body.benefit.kind === "TOPUP" ? topup : body.benefit.kind === "RATE" ? {...body.benefit, channel_name: "标准渠道"} : body.benefit;
      return send({total, benefit, quote_token: "ok", invalid_user_ids: body.user_ids?.includes("bob") ? ["bob"] : []});
    }
    if (pathname === batches) {
      assert.equal(body.quote_token, "ok");
      const batch = {...body, id: "batch-" + fixtures.length, created_at: instant(0), total: body.quantity || body.user_ids.length * body.cards_per_user};
      const direct = body.delivery_mode === "direct";
      batch.counts = direct ? {available: body.cards_per_user, failed: body.cards_per_user} : {unclaimed: batch.total};
      if (body.benefit.kind === "TOPUP") Object.assign(batch, {benefit: topup, total_cny: "60", credited_cny: "0", outstanding_cny: "60"});
      fixtures.unshift(batch);
      if (lost) { lost = false; return route.abort("failed"); }
      return send({batch, codes: direct ? [] : Array.from({length: batch.total}, (_, index) =>
        ({sequence: index + 1, code: batch.benefit.kind + "-TEST-SECRET-" + (index + 1)}))});
    }
    const batch = fixtures[0];
    if (pathname.endsWith("/retry")) batch.counts = {available: batch.total};
    else if (pathname.endsWith("/revoke")) batch.counts = {revoked: batch.counts.unclaimed};
    else if (pathname.endsWith("/reissue")) {
      if (pathname.includes("redemption-codes")) return send({batch, codes: [{sequence: 1, code: "TOPUP-TEST-REPLACEMENT"}]});
      batch.counts = {available: batch.total};
    } else throw new Error("unexpected request " + pathname);
    return send({batch});
  }
  if (pathname === wallet) {
    const query = Object.fromEntries(url.searchParams);
    listRequests.push(query);
    const filtered = cards.filter(c => !query.kind || c.benefit.kind === query.kind);
    const available = filtered.filter(c => cardStatus(c) === query.status);
    const counts = Object.fromEntries(["available", "used", "expired"].map(s => [s, filtered.filter(c => cardStatus(c) === s).length]));
    return send({cards: available.slice(+query.offset, +query.offset + +query.limit), total: available.length, counts});
  }
  if (pathname.endsWith("/preview")) {
    const card = cards.find(c => c.id === pathname.split("/").at(-2));
    if (card.id === "rate") return send(overlap ? {card, quote_token: "preview-rate", warnings: ["已有同类权益，使用后不会立即降价。"]} :
      {card, quote_token: "preview-rate", current_rates: {gpt: "1.0"}, rates: {gpt: "0.7"}});
    return send({card, quote_token: "preview-" + card.id, balance_before: card.id === "topup" ? "15" : "-5",
      balance_after: card.id === "topup" ? "55" : "15"});
  }
  if (pathname === batches) {
    const op = url.searchParams.get("operation_id");
    const list = fixtures.filter(batch => !op || batch.operation_id === op);
    return send({batches: list, total: list.length});
  }
  if (pathname.endsWith("/items")) {
    const batch = fixtures.find(b => b.id === pathname.split("/").at(-2));
    const items = Object.entries(batch.counts).flatMap(([status, count]) =>
      Array.from({length: count}, () => ({status, username: batch.delivery_mode === "direct" ? "alice" : "",
        card_id: status === "expired" ? "old-card" : undefined,
        code_hint: batch.delivery_mode === "code" ? "TOPUP-••••-0123" : "", code_id: "code-id", failure: status === "failed" ? "成员已停用" : ""})))
      .map((item, i) => ({...item, sequence: i + 1, id: String(i)}));
    return send({batch, total: items.length, items});
  }
  return send({});
}

async function main() {
  fs.mkdirSync(output, {recursive: true});
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 1050}, locale: "zh-CN", timezoneId: "Asia/Shanghai"});
    page.setDefaultTimeout(6000);
    page.on("pageerror", error => { errors.push(error.message); console.error(error.message); });
    page.on("dialog", dialog => dialog.accept());
    await page.route("**/*", async route => {
      try { await routeRequest(route); } catch (error) { errors.push(error.message); console.error(error); await route.abort(); }
    });
    await serveDashboardArt(page);
    const shot = async name => {
      await page.evaluate(async () => {
        await document.fonts.ready;
        document.activeElement?.blur();
        window.scrollTo({top: 0, behavior: "instant"});
      });
      await page.screenshot({path: path.join(output, "cards-" + name + ".jpg"), quality: 85, fullPage: true, animations: "disabled"});
    };
    const go = async path => {
      await page.goto(origin + path);
      await page.evaluate(value => { bindUI(); initializeDateFilters(); renderState(value); setConnection("已连接", "ok"); }, session);
    };
    const checkWidth = async (width, height = 880) => {
      await page.setViewportSize({width, height});
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth &&
        [...document.querySelectorAll(".rc-face")].every(node => node.scrollHeight <= node.clientHeight + 1)), "overflow at " + width);
    };
    const dlg = page.locator("#rc-dialog"), submit = dlg.locator("button[type=submit]");
    const close = () => page.click("#rc-close");
    const label = (target, text) => target.getByText(text, {exact: true}).first();
    const find = text => page.locator("#rc-content").getByText(text, {exact: false}).first().waitFor();
    const field = name => page.locator('#rc-form [name="' + name + '"]');
    const tag = kind => page.locator("#cards-list article").filter({has: page.locator(".rc-" + kind)}).first().getByRole("button");
    const choose = value => field("kind").selectOption(value);
    const fill = (key, value) => field(key).fill(value);
    const review = () => page.locator("#rc-form button[type=submit]").click();
    const confirm = async text => {
      await dlg.getByRole("button", {name: text, exact: true}).click();
    };
    const reason = () => page.locator("#rc-content [name=reason]").fill("清单复核");
    const closeSecret = async () => { await close(); assert(!await page.locator("body").textContent().then(t => t.includes("SECRET"))); };
    await go("/cards");
    await tag("RATE").waitFor();
    assert.equal(await page.locator(".rc-GIFT .rc-value").textContent(), "20.00Guga");
    assert.equal(await page.locator(".rc-SUB .rc-value").textContent(), "US$100.00");
    assert.equal(await page.locator(".rc-SUB .rc-caption").textContent(), "每期 28 天 · 共 1 期");
    assert.equal(await page.locator("#cards-list article").count(), 4);
    await page.waitForLoadState("networkidle");
    await page.check('.rc-pick input[value="subscription"]');
    await page.check('.rc-pick input[value="rate"]');
    await shot("wallet");
    await page.click("#cards-review");
    await find("使用后不会立即降价");
    await find("不会顺延");
    assert.equal(await submit.count(), 1);
    await page.screenshot({path: path.join(output, "cards-activate.jpg"), quality: 87, animations: "disabled"});
    await close();
    await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; });
    await shot("wallet-dark");
    await page.evaluate(() => { document.documentElement.dataset.theme = "light"; });
    await checkWidth(390);
    await shot("mobile");
    await checkWidth(320);
    await page.selectOption("#cards-kind", "GIFT");
    await page.getByText(/其中 2 张不在当前页/).waitFor();
    await page.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 1);
    assert.equal(await page.locator("#cards-filters [data-status=available] span").innerText(), "1");
    await page.click("#cards-clear");
    await page.selectOption("#cards-kind", "");
    for (const choice of ["amount-desc", "duration-asc", "expiry-desc", "received-asc", ""]) {
      await page.selectOption("#cards-sort", choice);
      await page.locator('#cards-list[aria-busy="false"]').waitFor();
      const [sort, order] = choice.split("-");
      assert.equal(listRequests.at(-1).sort, sort || undefined);
      assert.equal(listRequests.at(-1).order, order);
    }
    await tag("RATE").click();
    await find("已有同类权益");
    assert.equal(await submit.count(), 1);
    await close();
    overlap = false;
    await tag("RATE").click();
    await find("1× → 0.7×");
    await find("工作凭证");
    await close();
    await tag("SUB").click();
    await find("GPT 全系");
    await close();
    assert.equal(writes.length, 0);
    await page.click("#cards-redeem");
    await dlg.locator("input").fill(code);
    await confirm("领取到卡包");
    await confirm("稍后使用");
    assert.equal(writes.length, 1);
    await page.click("#cards-redeem");
    await dlg.locator("input").fill(code);
    await confirm("领取到卡包");
    await dlg.getByText("兑换码不可用").waitFor();
    await close();
    await tag("GIFT").click();
    await find("15.00");
    await confirm("确认使用");
    await confirm("重新核对");
    await confirm("确认使用");
    await find("流水编号");
    await close();
    await page.click('#cards-filters [data-status="used"]');
    await page.locator('.rc-tile[data-status="used"]').first().waitFor();
    await tag("GIFT").click();
    await find("入账后余额");
    await close();
    await page.click('#cards-filters [data-status="expired"]');
    await page.locator('.rc-tile[data-status="expired"]').first().waitFor();
    await tag("SUB").click();
    await find("这张卡未使用");
    await close();
    assert(await tag("SUB").isVisible());
    await tag("SUB").click();
    await confirm("确认删除");
    await page.waitForFunction(() => document.querySelector("#cards-filters [data-status=expired] span").textContent === "0");
    assert.equal(await page.locator("#cards-list article").count(), 0);
    await page.click('#cards-filters [data-status="available"]');
    for (const [kind, label] of [["TOPUP", "55.00"], ["SUB", "new-sub"], ["RATE", "启用时倍率"]]) {
      await tag(kind).click();
      await confirm("确认使用");
      await find(label);
      await close();
    }
    assert.equal(cards.filter(c => c.used_at).length, 5);
    cards.push(...Array.from({length: 12}, (_, i) => ({id: "extra-" + i, benefit: gift, received_at: instant(0)})),
      {id: "removed", benefit: sub, received_at: instant(0)});
    await page.click("#cards-refresh");
    await page.check('.rc-pick input[value="extra-0"]');
    await page.getByRole("button", {name: "下一页"}).click();
    await page.check("#cards-page");
    await page.getByText(/其中 1 张不在当前页/).waitFor();
    await page.click("#cards-review");
    await find("卡片已失效");
    assert.equal(await submit.count(), 0);
    await page.locator(".rc-batch-item").filter({hasText: "卡片已失效"}).getByRole("button", {name: "移除"}).click();
    await confirm("确认激活");
    await dlg.getByText(/结果尚未核实/).waitFor();
    await confirm("确认激活");
    await dlg.getByText("已激活 2 张卡").waitFor();
    await close();
    assert(await page.locator("#cards-review").isDisabled());
    await page.evaluate(() => {
      const host = document.getElementById("cards-list");
      host.replaceChildren(...[
        {kind: "GIFT", guga_amount: "123456789012345678.123456789123"},
        {kind: "SUB", period_days: 3650, period_count: 99, allowance_usd: "123456789012345678.123456"},
        {kind: "RATE", channel_name: "很长的渠道名称为了做边界验证", rates: {gpt: "0.123456789123", claude: "0.9"}, duration_days: 36500},
      ].map(cardArtwork));
    });
    await checkWidth(320);
    assert.match(await page.locator(".rc-GIFT .rc-value").textContent(), /123,456,789,012,345,678\.123456789123/);
    assert.equal(await page.locator(".rc-SUB .rc-value").textContent(), "US$123,456,789,012,345,678.123456");
    await checkWidth(768);

    await checkWidth(1440, 1100);
    await go("/manage#redemption-codes");
    await page.waitForSelector("#rc-matches input");
    await fill("guga_amount", "20");
    await fill("reason", "春季活动奖励");
    await fill("quantity", "2");
    await page.check("#rc-all");
    await page.fill("#rc-search", "alice");
    assert.match(await page.locator("#rc-selected-count").textContent(), /隐藏 2 人/);
    await review();
    await find("账号或渠道权限无效");
    assert.equal(await submit.count(), 0);
    await close();
    await page.click("#rc-clear-hidden");
    await page.fill("#rc-search", "");
    await page.check('#rc-matches [value="owner"]');
    await shot("direct");
    await review();
    await find("共 4 张");
    await confirm("确认发放");
    await find("失败 1 人");
    await close();
    assert.deepEqual(writes.at(-1).body.user_ids.sort(), ["alice", "owner"]);
    assert(!("quantity" in writes.at(-1).body));
    await label(page.locator("#rc-results"), "重试失败成员").click();
    await reason();
    await confirm("确认重试失败成员");
    await find("成功 2 人");
    await close();
    await page.click("#rc-new");
    await page.click("[data-mode=code]");
    await choose("SUB");
    assert.equal(await page.locator("#rc-art .rc-value").textContent(), "—");
    await fill("name", "云帆月卡");
    await fill("allowance_usd", "100");
    await fill("period_count", "0");
    assert.match(await page.locator("#rc-art .rc-caption").textContent(), /无限期/);
    await page.locator("#rc-models input[type=checkbox]").first().check();
    await fill("reason", "订阅体验");
    await review();
    await find("无限期");
    await close();
    await choose("RATE");
    await field("channel_id").selectOption("standard");
    await fill("rate_gpt", "0.7");
    await fill("rate_gemini", "0.8");
    await review();
    await find("分家族倍率");
    await close();
    await choose("TOPUP");
    await fill("cny_amount", "20");
    await fill("receipt_ref", "receipt-test");
    await fill("quantity", "3");
    await field("expiry_mode").selectOption("fixed");
    await fill("card_expires_at", "2099-07-01T16:00");
    await review();
    await page.locator("#rc-form .form-message").filter({hasText: /固定用卡截止/}).waitFor();
    await fill("code_expires_at", "2099-06-30T16:00");
    await checkWidth(320);
    await review();
    await find("¥60.00");
    assert.equal(writes.at(-1).body.code_expires_at, "2099-06-30T08:00:00.000Z");
    assert.equal(writes.at(-1).body.card_expires_at, "2099-07-01T08:00:00.000Z");
    await confirm("确认生成");
    assert(!("user_ids" in writes.at(-1).body));
    const [download] = await Promise.all([page.waitForEvent("download"), confirm("导出 CSV")]);
    const csv = fs.readFileSync(await download.path(), "utf8");
    assert.match(csv, /TOPUP-TEST-SECRET-3/);
    assert(!csv.includes("receipt-test"));
    await closeSecret();
    await label(page.locator("#rc-results"), "撤销未领码").click();
    await reason();
    await confirm("确认撤销未领码");
    await find("已撤销 3");
    await close();
    await label(page.locator("#rc-results"), "补发新码").click();
    await reason();
    await confirm("确认补发新码");
    await find("TOPUP-TEST-REPLACEMENT");
    await closeSecret();
    fixtures[0].counts = {expired: 1, available: 2};
    await label(page.locator("#rc-results"), "刷新进度").click();
    await label(page.locator("#rc-results"), "向原用户补卡").click();
    await reason();
    await confirm("确认向原用户补卡");
    await find("待使用 3");
    assert.equal(writes.at(-1).body.expected_card_id, "old-card");
    await close();
    Object.assign(fixtures[0], {counts: {failed: 3}, delivery_mode: "direct", cards_per_user: 3, card_expires_at: instant(-1)});
    await label(page.locator("#rc-results"), "刷新进度").click();
    await label(page.locator("#rc-results"), "补发该成员全部未送达充值卡").click();
    await find("补发全部 3 张");
    await reason();
    await confirm("确认补发该成员全部未送达充值卡");
    await find("待使用 3");
    assert(!("expected_card_id" in writes.at(-1).body));
    await close();
    await page.click("#rc-new");
    await page.click("[data-mode=code]");
    await fill("guga_amount", "10");
    await fill("reason", "网络异常查单");
    await review();
    lost = true;
    await confirm("确认生成");
    await dlg.getByText(/结果尚未核实/).waitFor();
    await confirm("按操作 ID 查单");
    await page.locator("#rc-results").getByText(/网络异常查单/).waitFor();
    assert.equal(await page.inputValue("#rc-query"), fixtures[0].operation_id);
    assert.deepEqual(errors, []);
    console.log("Card wallet, batch controls, retries, receipts and CSV passed.");
  } finally {
    await browser.close();
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
