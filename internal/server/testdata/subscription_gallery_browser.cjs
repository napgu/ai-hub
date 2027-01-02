// Full dashboard startup, using only a synthetic member and synthetic plans.
"use strict";
const assert = require("node:assert/strict");
const path = require("node:path");
const fs = require("node:fs");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {dashboardAsset, serveDashboardArt} = require("./dashboard-assets.cjs");
const dir = process.env.SCREENSHOT_DIR;
const origin = "http://127.0.0.1:8765";
const member = {id: "member", username: "lin", display_name: "林同学", role: "member", status: "active"};

const plans = ["晨曦体验", "碧川标准", "云梦进阶", "星穹专业", "雪境旗舰", "天阙尊享"].map((name, i) => ({
  id: "plan-" + i, cover_level: i + 1, name, tier: "custom", period_days: 28,
  price_usd: String([8, 24, 40, 68, 120, 160][i]), allowance_usd: String([20, 100, 200, 400, 800, 1200][i]),
  model_ids: ["family:gpt"], min_period_count: 1, active: true, version: 1, platform: true,
}));
const ordinary = {...plans[0], id: "standard", cover_level: 0, name: "常规套餐"};
const capture = async (page, name, fullPage = false) => {
  if (!dir) return;
  fs.mkdirSync(dir, {recursive: true});
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all([...document.images].filter(img => img.closest(".offer-gallery")).map(img => img.decode()));
    await Promise.allSettled(document.getAnimations().filter(a => a.effect.getTiming().iterations === 1).map(a => a.finished));
  });
  await page.screenshot({path: path.join(dir, name + ".png"), fullPage});
};

async function main() {
  const browser = await chromium.launch({executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 980}, locale: "zh-CN", hasTouch: true});
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", e => errors.push(e.message));
    page.on("console", e => { if (e.type() === "error" && !(rejectPurchase && e.text().includes("409"))) errors.push(e.text()); });
    let offers = [...plans].reverse();
    let user = member, officialDiscount, rejectPurchase;
    const calls = [], purchases = [], subscriptions = [];
    await page.route("**/*", route => {
      const request = route.request(), url = new URL(request.url());
      const file = url.pathname;
      assert.equal(url.origin, origin);
      const send = json => route.fulfill({json});
      if (file === "/admin/billing/me/purchases" && request.method() === "POST") {
        if (rejectPurchase) return rejectPurchase(request, route);
        purchases.push(request.postDataJSON());
        const plan = plans[1];
        const subscription = {id: "owned", enabled: true, name: plan.name, plan, quota_usd: "100", remaining_usd: "100",
          period_days: 28, period_count: 1, current_period_number: 1, expires_at: "2099-01-01T00:00:00Z"};
        subscriptions.push(subscription);
        return send({plan, subscription, balance_usd: "234", total_usd: "24"});
      }
      assert.equal(request.method(), "GET");
      if (file === "/purchase" || file === "/balance" || file === "/subscriptions" || file === "/") {
        return route.fulfill({contentType: "text/html", body: dashboardAsset("index.html"), headers: {
          "Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'",
        }});
      }
      if (file.startsWith("/static/covers/")) return route.fulfill({path: path.join(__dirname, "../assets/covers", path.basename(file))});
      if (file.startsWith("/static/")) return route.fulfill({body: dashboardAsset(path.basename(file)),
        contentType: file.endsWith(".svg") ? "image/svg+xml" : file.endsWith(".css") ? "text/css" : "application/javascript"});
      calls.push(file + url.search);
      if (file === "/admin/state") return send({user, projects: [], passkeys: [], api_keys: [], recently_verified: true, login_methods: {password: true}});
      if (file === "/admin/billing/plans") return send({plans: [ordinary, ...offers], official_discount: officialDiscount});
      if (file === "/admin/billing/me") return send({user, cash_balance_usd: purchases.length ? "234" : "258", subscriptions,
        cash_preferences: {priority: 100, charge_enabled: true}, ledger_entries: [], pagination: {offset: 0, has_more: false}});
      if (file === "/admin/model-routes") return send({routes: [], max_routes: 32});
      if (file === "/admin/model-catalog") return send({models: []});
      if (file === "/public/gateway-status") return send({enabled: true});
      if (file === "/site/community") return send({community: null});
      if (file === "/auth/oidc/config") return send({enabled: false});
      if (file === "/admin/usage") return send({summary: {}, requests: []});
      return send({});
    });
    await serveDashboardArt(page);
    const selected = () => page.locator(".offer-title").textContent();
    const deck = page.locator(".offer-gallery");
    const catalogReads = () => calls.filter(url => url.startsWith("/admin/billing/plans")).length;
    const noOverflow = async () => assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    const go = async () => {
      const before = catalogReads();
      await page.goto(origin + "/purchase");
      await deck.waitFor().catch(async e => { console.error(errors, calls, (await page.locator("body").innerText()).slice(0, 400)); throw e; });
      assert.equal(catalogReads() - before, 1, "member startup fetches the catalog once");
    };
    await go();
    assert.equal(await selected(), plans[0].name);
    await page.locator("#plans-balance").waitFor();
    assert.equal(await page.locator("#plans-balance-amount").textContent(), "Guga\u00a0258.00");
    assert.deepEqual(await deck.locator("[data-billing-buy]").evaluateAll(buttons =>
      buttons.map(button => button.dataset.billingBuy)), ["plan-0", "plan-1", "plan-2"]);
    await deck.locator('[data-billing-buy="plan-2"]').click();
    await page.locator("#billing-purchase-dialog").waitFor();
    assert.match(await page.locator("#billing-purchase-plan").innerText(), /云梦进阶/);
    assert.equal(await page.locator('#billing-purchase-form [name="confirmed"]').isChecked(), false);
    await page.keyboard.press("Escape");
    assert.equal(purchases.length, 0);
    await page.getByRole("button", {name: "下一款"}).click();
    assert.equal(await selected(), plans[1].name);
    const activeCard = deck.locator('[data-slot="0"]');
    const checkSavings = async (headline, wallet) => {
      const result = await activeCard.evaluate(card => {
        const value = card.querySelector(".art-saving strong"), note = card.querySelector(".art-saving small");
        const size = el => parseFloat(getComputedStyle(el).fontSize);
        const box = card.getBoundingClientRect(), top = value.getBoundingClientRect(), line = note.getBoundingClientRect();
        const discount = card.querySelector(".art-discount")?.getBoundingClientRect();
        const separate = rect => !discount || rect.left >= discount.right || rect.top >= discount.bottom;
        return {
          headline: value.textContent, wallet: note.textContent,
          emphasized: getComputedStyle(value).color === "rgb(255, 255, 255)" &&
            size(value) > size(card.querySelector(".art-name")) && size(note) < size(value),
          stacked: top.top >= box.top && top.left > box.left + box.width / 2 && top.right <= box.right &&
            line.top >= top.bottom && Math.abs(line.right - top.right) <= 1 && line.height < 2 * size(note),
          fits: line.left >= box.left && note.scrollWidth <= note.clientWidth && separate(top) && separate(line) &&
            line.bottom <= card.querySelector(".art-inscription").getBoundingClientRect().top,
        };
      });
      assert.deepEqual(result, {headline: headline + "%", wallet: "相比不买套餐更省 " + wallet + "%",
        emphasized: true, stacked: true, fits: true});
    };
    assert.equal(await activeCard.locator(".art-price .guga-amount").textContent(), "Guga\u00a024.00");
    assert.equal(await activeCard.locator(".art-benefits span").textContent(), "每期额度 US$100.00");
    assert.equal(await page.locator(".offer-price .guga-mark").count(), 1);
    assert.match(await page.locator(".offer-facts").textContent(), /每期可用额度US\$100\.00/);
    assert.doesNotMatch(await page.locator("#billing-plans").textContent(), /人民币|¥|实付占额度|额度比实付多|每期额度 Guga/);
    await capture(page, "gallery", true);
    const toggle = page.locator("#offer-compare-toggle");
    const comparison = page.locator(".offer-compare");
    const choose = comparison.locator("select");
    const selectedIDs = () => choose.evaluateAll(inputs => inputs.map(input => input.value));
    await toggle.press("Enter");
    await comparison.waitFor();
    assert.ok(await toggle.evaluate(button => document.activeElement === button));
    assert.deepEqual(await selectedIDs(), ["plan-0", "plan-1", "plan-2"]);
    assert.match(await comparison.textContent(), /钱包实付.*24\.00.*API 额度.*US\$100\.00.*28 天.*GPT 全系/s);
    assert.doesNotMatch(await comparison.textContent(), /渠道倍率/);
    assert.match(await comparison.textContent(), /比参考价省.*7:1.*97%.*比余额直付省.*1:1.*76%/s);
    await capture(page, "comparison-desktop", true);
    await choose.first().focus();
    await choose.first().selectOption("plan-4");
    assert.deepEqual(await selectedIDs(), ["plan-4", "plan-1", "plan-2"]);
    assert.ok(await choose.first().evaluate(select => document.activeElement === select));
    await choose.first().selectOption("plan-1");
    assert.deepEqual(await selectedIDs(), ["plan-1", "plan-4", "plan-2"]);
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
    for (const width of [851, 850, 390, 320, 1440]) {
      await page.setViewportSize({width, height: 844});
      await page.waitForFunction(n => document.querySelectorAll(".offer-compare select").length === n, width > 850 ? 3 : 2);
      await noOverflow();
      assert.ok(await comparison.evaluate(el => el.scrollWidth <= el.clientWidth));
      if (width === 390) await capture(page, "comparison-mobile", true);
    }
    await page.emulateMedia({colorScheme: "light", reducedMotion: "no-preference"});
    await page.setViewportSize({width: 1440, height: 980});
    await comparison.locator('[data-billing-buy="plan-1"]').click();
    await page.locator("#billing-purchase-dialog").waitFor();
    assert.match(await page.locator("#billing-purchase-plan").innerText(), /碧川标准/);
    assert.equal(await page.locator('#billing-purchase-form [name="confirmed"]').isChecked(), false);
    await page.keyboard.press("Escape");
    assert.equal(purchases.length, 0);
    await toggle.click();
    assert.equal(await selected(), plans[1].name);

    await deck.press("ArrowRight");
    assert.equal(await selected(), plans[2].name);
    await deck.press("End");
    assert.equal(await selected(), plans[5].name);
    await deck.press("ArrowRight");
    assert.equal(await selected(), plans[0].name);
    const box = await page.locator(".offer-track").boundingBox();
    await page.mouse.move(box.x + 120, box.y + 100);
    await page.mouse.down();
    await page.mouse.move(box.x + 25, box.y + 100, {steps: 8});
    await page.mouse.up();
    assert.equal(await selected(), plans[1].name);
    await page.locator(".offer-buy").click();
    await page.locator("#billing-purchase-dialog").waitFor();
    assert.match(await page.locator("#billing-purchase-plan").innerText(), /碧川标准/);
    assert.match(await page.locator(".billing-purchase-quote").textContent(), /本次金额：Guga\u00a024\.00.*每份每期可用额度：US\$100\.00/);
    await capture(page, "confirmation");
    await page.locator('#billing-purchase-form [name="confirmed"]').check();
    await page.locator("#billing-purchase-submit").click();
    await page.locator("#billing-plan-message a").click();
    await page.waitForURL("**/subscriptions");
    assert.equal(purchases.length, 1);
    assert.equal(purchases[0].plan_id, plans[1].id);
    assert.equal(purchases[0].cover_level, undefined);
    await page.locator(".subscription-thumb").waitFor();
    assert.equal(await page.locator(".subscription-thumb").getAttribute("src"), "/static/covers/2.webp");
    assert.equal(await page.locator(".billing-ledger-panel").isVisible(), false);
    await page.locator("#profile-menu > summary").click();
    await page.locator('#profile-menu a[href="/balance"]').click();
    await page.waitForURL("**/balance");
    assert.equal(await page.locator(".billing-period-panel").isVisible(), false);
    assert.equal(await page.locator(".billing-ledger-panel").isVisible(), true);
    await page.goBack();
    await page.waitForURL("**/subscriptions");
    const refresh = page.waitForRequest(origin + "/admin/billing/plans");
    await page.goBack();
    await page.waitForURL("**/purchase");
    await refresh;
    await page.waitForFunction(() => !billingPlansLoading);
    await page.locator('[data-catalog-tab="regular"]').click();
    assert.equal(await page.locator(".billing-plan-card").count(), 1);
    await page.locator("#plan-filter-drawer > summary").click();
    await page.locator("#plan-filter-family-claude").check();
    assert.equal(await page.locator(".billing-plan-card").count(), 0);
    await page.locator('[data-catalog-tab="official"]').click();
    await toggle.click();
    assert.equal(await choose.count(), 3);
    await page.locator('[data-catalog-tab="regular"]').click();
    assert.equal(await page.locator("#plan-filter-family-claude").isChecked(), true);
    assert.equal(await page.locator(".billing-plan-card").count(), 0);
    await page.locator('[data-catalog-tab="official"]').click();
    assert.equal(await selected(), plans[1].name);
    await go();
    await deck.press("ArrowRight");
    await page.emulateMedia({colorScheme: "dark", reducedMotion: "reduce"});
    for (const width of [1920, 851, 850, 390, 320]) {
      await page.setViewportSize({width, height: 920});
      await noOverflow();
      for (const [i, plan] of plans.entries()) {
        await deck.press(i ? "ArrowRight" : "Home");
        const metrics = await activeCard.evaluate(card => {
          const quota = card.querySelector(".art-benefits span");
          const price = card.querySelector(".art-price");
          const size = el => parseFloat(getComputedStyle(el).fontSize);
          const box = card.getBoundingClientRect();
          // Inline SVG baselines can round the line box and its scroll height one pixel apart.
          const fits = el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight + 1 &&
            el.getBoundingClientRect().top >= box.top && el.getBoundingClientRect().bottom <= box.bottom;
          return {
            quota: quota.textContent, price: price.textContent,
            quotaSize: size(quota), priceSize: size(price), titleSize: size(card.querySelector(".art-name")),
            fits: fits(price) && fits(quota) && quota.getBoundingClientRect().bottom <= price.getBoundingClientRect().top,
          };
        });
        assert.equal(metrics.quota, `每期额度 US$${Number(plan.allowance_usd).toLocaleString("en-US")}.00`);
        assert.equal(metrics.price, `Guga\u00a0${plan.price_usd}.00 / 28 天`);
        assert.ok(metrics.quotaSize >= 12 && metrics.titleSize > metrics.priceSize && metrics.fits, JSON.stringify({width, metrics}));
        await checkSavings([94, 97, 97, 98, 98, 98][i], [60, 76, 80, 83, 85, 87][i]);
      }
      await deck.press("Home");
      await deck.press("ArrowRight");
      if (width === 390) {
        await page.locator(".offer-arrow[data-step='1']").tap();
        assert.equal(await selected(), plans[2].name);
        await capture(page, "mobile", true);
      }
    }
    offers = [{...plans[1], purchase_limit: 1, purchases_remaining: 0}];
    await go();
    assert.equal(await page.locator(".offer-arrow").count(), 0);
    assert.ok(await page.locator(".offer-buy").isDisabled());
    assert.equal(await activeCard.locator(".art-discount").count(), 0);
    assert.equal(await activeCard.locator(".art-saving").count(), 0);
    assert.equal(await activeCard.locator(".art-benefits strong").innerText(), "已售罄");
    // Even at 320px the icon and full quote should fit inside the card.
    offers = [{...plans[0], price_usd: "999999999999999998.999999999999", allowance_usd: "999999999999999999.999999999999"}];
    await go();
    await noOverflow();
    assert.equal(await activeCard.locator(".art-benefits span").textContent(), "每期额度 US$999,999,999,999,999,999.999999999999");
    assert.equal(await activeCard.locator(".art-price .guga-amount").textContent(), "Guga\u00a0999,999,999,999,999,998.999999999999");
    assert.ok(await activeCard.locator(".art-price, .art-benefits span").evaluateAll(amounts =>
      amounts.length === 2 && amounts.every(amount => amount.scrollWidth <= amount.clientWidth && amount.scrollHeight <= amount.clientHeight + 1)));
    await checkSavings(86, "<1");
    await capture(page, "large-amount-mobile", true);
    // Savings compare the two Guga prices. The USD quota stays unchanged.
    offers = [plans[1]];
    officialDiscount = {enabled: true, ratio: "0.8", revision: 2};
    await go();
    assert.equal(await activeCard.locator(".art-discount").textContent(), "官方 8 折");
    await checkSavings(97, 81);
    assert.equal(await activeCard.locator(".art-price .guga-amount").textContent(), "Guga\u00a019.20");
    assert.equal(await activeCard.locator(".art-benefits span").textContent(), "每期额度 US$100.00");
    assert.equal(await page.locator(".offer-saving").textContent(), "官方 8 折 · 每期立省 Guga\u00a04.80");
    assert.equal(await page.locator(".offer-price del").textContent(), "Guga\u00a024.00");
    await noOverflow();
    await capture(page, "discount-mobile", true);
    offers = [{...plans[1], amount_tiers: [{threshold_usd: "20", multiplier: "2"}]}];
    await go();
    assert.match(await activeCard.locator(".art-price").textContent(), /自选咕嘎币金额/);
    assert.equal(await activeCard.locator(".art-saving").count(), 0);
    assert.match(await page.locator(".offer-sheet").textContent(), /达到 Guga\u00a020\.00 时，每 Guga\u00a01\.00 提供 US\$2\.00 额度/);
    assert.equal(await page.locator(".offer-price del, .offer-saving").count(), 0);
    await noOverflow();
    // At the smallest width, custom amounts and large exact values still fit.
    offers.push({...plans[0], price_usd: "123456789123456.123456789012", allowance_usd: "12345678912345.000000000001"},
      {...plans[2], purchase_limit: 1, purchases_remaining: 0});
    await go();
    await toggle.click();
    assert.equal(await choose.first().locator("option").count(), 2);
    assert.match(await comparison.textContent(), /自选金额/);
    assert.doesNotMatch(await comparison.textContent(), /%|云梦进阶/);
    assert.match(await comparison.textContent(), /12,345,678,912,345\.000000000001/);
    await noOverflow();
    offers = [plans[0], {...plans[1], purchase_limit: 5, purchases_remaining: 3}];
    await go();
    await toggle.click();
    assert.match(await comparison.textContent(), /19\.20.*限购 5 份.*剩余 3 份/s);
    await comparison.locator('[data-billing-buy="plan-1"]').click();
    await page.locator('#billing-purchase-form [name="confirmed"]').check();
    let attempts = 0;
    rejectPurchase = (request, route) => {
      attempts++;
      const body = request.postDataJSON();
      assert.deepEqual([body.plan_id, body.plan_version, body.discount_ratio], ["plan-1", 1, "0.8"]);
      offers[1] = {...plans[1], price_usd: "30", version: 2};
      return route.fulfill({status: 409, json: {error: {code: "billing_plan_changed", message: "套餐已变化"}}});
    };
    await page.locator("#billing-purchase-submit").click();
    await page.locator("#billing-plan-message", {hasText: "重新选择并确认"}).waitFor();
    assert.equal(attempts, 1);
    rejectPurchase = null;
    await comparison.locator('[data-billing-buy="plan-1"]').click();
    assert.equal(await page.locator('#billing-purchase-form [name="confirmed"]').isChecked(), false);
    assert.match(await page.locator(".billing-purchase-quote").textContent(), /24\.00/);
    await page.keyboard.press("Escape");
    offers[1] = {...plans[1], purchase_limit: 1, purchases_remaining: 0};
    await page.locator("#billing-plans-refresh").click();
    await deck.waitFor();
    assert.equal(await toggle.isVisible(), false);
    assert.equal(await page.locator('[data-billing-buy="plan-1"]').count(), 0);
    assert.equal(purchases.length, 1);
    officialDiscount = undefined;
    await page.setViewportSize({width: 1440, height: 940});
    await page.emulateMedia({colorScheme: "light", reducedMotion: "reduce"});
    offers = plans.slice(0, 2);
    await go();
    await capture(page, "pair");
    await deck.locator('[data-slot="1"]').click();
    assert.equal(await selected(), plans[1].name);
    await noOverflow();
    offers = plans.slice(0, 3);
    await go();
    for (let i = 0; i < 7; i++) {
      await deck.press("ArrowLeft");
      const shown = await deck.locator(".offer-tile").evaluateAll(cards => cards
        .filter(card => getComputedStyle(card).opacity === "1").map(card => card.dataset.index));
      assert.deepEqual(shown, ["0", "1", "2"], "keyboard order follows the visible offers");
      assert.equal(await selected(), plans[2 - i % 3].name);
    }
    offers = Array.from({length: 14}, (_, i) => ({...plans[0], name: "同级订阅 " + i, id: "many-" + i}));
    await go();
    await deck.press("End");
    assert.equal(await deck.locator(".offer-position").innerText(), "14 / 14");
    assert.equal(await deck.locator(".subscription-art-card").count(), 7);
    user = {...member, role: "owner"};
    offers = [];
    const before = catalogReads();
    await page.goto(origin + "/purchase");
    await page.locator(".billing-plan-card").waitFor();
    assert.equal(catalogReads() - before, 1, "Owner as buyer fetches the catalog once");
    assert.equal(await page.locator("#plan-catalog-picker").isVisible(), false);
    assert.equal(await page.locator("#billing-plan-create").isVisible(), false);
    assert.deepEqual(calls.filter(c => /include_inactive|billing\/users|usage\/global|billing\/settings/.test(c)), []);
    assert.deepEqual(errors, []);
    console.log("Subscription gallery passed");
  } finally { await browser.close(); }
}
main().catch(error => {console.error(error); process.exitCode = 1;});
