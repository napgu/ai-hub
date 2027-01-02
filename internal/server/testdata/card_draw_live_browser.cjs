"use strict";

// Run through TestCardDrawBrowser against a migrated disposable database.
const assert = require("node:assert/strict");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const origin = process.argv[2];
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);

async function shot(page, name) {
  if (process.env.DRAW_SCREENSHOTS) {
    await page.screenshot({path: process.env.DRAW_SCREENSHOTS + "/" + name + ".jpg", quality: 90});
  }
}

async function configure(owner) {
  await owner.click("#rc-pool");
  const editor = owner.locator("#rc-pool-editor"), tiers = editor.locator(".da-tier"), dialog = owner.locator("#rc-confirm");
  assert.equal(await editor.locator('[name="name"]').inputValue(), "喵湖映月");
  const click = (scope, name) => scope.getByRole("button", {name, exact: true}).click();
  const field = name => dialog.locator('[name="' + name + '"]');
  const add = async (tier, gift, days = 0) => {
    await click(tier, "＋ 添加奖品卡");
    if (gift) {
      await field("guga_amount").fill(gift);
      await field("expiry").selectOption(days ? "days" : "forever");
    } else {
      await field("kind").selectOption("SUB");
      await field("name").fill("云帆体验卡");
      await field("period_days").fill(String(days));
      await field("allowance_usd").fill(days === 7 ? "20" : "3");
      await dialog.getByRole("checkbox", {name: "全选当前目录模型"}).check();
    }
    await click(dialog, "添加到草稿");
    await dialog.waitFor({state: "hidden"});
  };
  const names = ["涟漪", "映月", "星河", "天阙"], weights = ["60", "30", "9", "1"];
  for (const [i, name] of names.entries()) {
    if (i) await click(editor, "＋ 新增档次");
    const tier = tiers.nth(i);
    await tier.locator("[name=tier_name]").fill(name);
    await tier.locator("[name=tier_weight]").fill(weights[i]);
    await add(tier, ["5", "10", "25", "100"][i], i === 2 ? 30 : 0);
    if (i === 0 || i === 2) await add(tier, "", i === 0 ? 3 : 7);
  }
  const star = tiers.nth(2);
  await star.locator("[name=weight_mode]").selectOption("manual");
  await star.locator("[name=prize_weight]").nth(0).fill("40");
  await star.locator("[name=prize_weight]").nth(1).fill("60");
  await editor.locator("[name=guarantee]").selectOption("2");
  await editor.locator("[name=reason]").fill("核对十连抽奖池");
  await click(editor, "保存草稿");
  await owner.waitForFunction(() => document.querySelector("#rc-pool-editor [name=reason]")?.value === "");
  await editor.locator("[name=reason]").fill("开放喵湖映月奖池");
  await click(editor, "预览并发布");
  await click(dialog, "确认发布");
  await editor.getByRole("button", {name: "暂停抽卡"}).waitFor();
}

async function run(browser) {
  const errors = [];
  async function open(role) {
    const context = await browser.newContext({locale: "zh-CN", viewport: {width: 1440, height: 1000},
      serviceWorkers: "block", extraHTTPHeaders: {"X-Card-Test": role}});
    await context.route("**/*", route => new URL(route.request().url()).origin === origin ? route.continue() : route.abort());
    const page = await context.newPage();
    page.setDefaultTimeout(12000);
    page.on("pageerror", e => errors.push(e.message));
    page.on("response", r => {
      if (r.status() >= 400) errors.push([r.status(), new URL(r.url()).pathname]);
    });
    return page;
  }

  const owner = await open("owner"), member = await open("member");
  try {
    await member.goto(origin + "/card-draw");
    await member.getByText("当前暂无开放的奖池").waitFor();
    await owner.goto(origin + "/manage#redemption-codes");
    await configure(owner);
    if (process.env.DRAW_SCREENSHOTS) {
      await owner.setViewportSize({width: 1440, height: 1610});
      await owner.locator("#notice").waitFor({state: "hidden"});
      await owner.evaluate(() => window.scrollTo(0, 0));
      await shot(owner, "draw-pool");
    }
    let drawReads = 0;
    member.on("request", req => { if (req.url().endsWith("/me/card-draw")) drawReads++; });
    await member.goto(origin + "/cards");
    await member.locator('#cards-list[aria-busy="false"]').waitFor();
    assert.equal(drawReads, 0, "the wallet does not load the draw offer");
    await member.locator('a[data-view="card-draw"]:visible').first().click();
    await member.waitForSelector("#draw-ten:enabled");
    assert.equal(member.url(), origin + "/card-draw");
    assert.equal(await member.locator('#cards-list:visible').count(), 0);
    const preview = member.locator("#draw-preview");
    assert.equal(await member.locator(".draw-copy h3").textContent(), "喵湖映月");
    assert.match(await preview.locator(".draw-preview-back").evaluate(el => getComputedStyle(el).backgroundImage),
      /watermiao-draw-back\.svg/);
    const readsBeforePreview = drawReads;
    await preview.click();
    assert.equal(await preview.getAttribute("aria-pressed"), "true");
    assert.equal(await member.locator("#draw-dialog").isVisible(), false);
    await preview.press("Enter");
    assert.equal(await preview.getAttribute("aria-pressed"), "false");
    assert.equal(drawReads, readsBeforePreview, "flipping the preview must not submit an order");
    for (const width of [320, 390, 850, 851, 1440]) {
      await member.setViewportSize({width, height: width < 850 ? 844 : 1000});
      assert(await member.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "pool overflow at " + width);
      if (width === 390) await shot(member, "draw-offer-mobile");
    }
    await member.evaluate(() => { document.activeElement?.blur(); window.scrollTo(0, 0); });
    await shot(member, "draw-wallet");
    await member.click("#draw-odds");
    assert.match(await member.locator("#draw-dialog").innerText(), /38\.74%/);
    await member.click("#draw-close");
    await member.click("#draw-ten");
    const response = member.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/me/card-draw"));
    await member.click("#draw-confirm");
    const order = await (await response).json();
    const cards = member.locator("#draw-result .draw-card");
    await member.waitForSelector("#draw-skip");
    assert.equal(await cards.count(), 10);
    const max = Math.max(...order.results.map(r => r.tier));
    assert(max >= 2);
    const first = order.results.find(r => r.tier === max);
    assert.equal(order.highlight, first.position);
    assert.equal(await member.locator(".draw-card[data-highlight=true]").getAttribute("data-position"), String(first.position));
    assert.equal(await member.locator(".draw-card[data-guaranteed=true]").count(), Number(order.guaranteed));
    await member.waitForFunction(name => document.querySelector(".draw-crown strong")?.textContent === name, first.tier_name);
    if (process.env.DRAW_SCREENSHOTS) await member.waitForTimeout(700);
    await shot(member, "draw-highlight");
    await member.waitForSelector("#draw-wallet:visible");
    await shot(member, "draw-ten");
    await member.click("#draw-replay");
    await member.click("#draw-skip");
    await member.click("#draw-wallet");
    await member.waitForURL(origin + "/cards");
    await member.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 10);
    await member.goBack();
    await member.waitForURL(origin + "/card-draw");
    await member.setViewportSize({width: 390, height: 844});
    await member.emulateMedia({reducedMotion: "reduce", colorScheme: "dark"});
    await member.click("#draw-history");
    await member.getByRole("button", {name: "查看结果"}).click();
    await member.waitForSelector("#draw-result");
    await shot(member, "draw-mobile");
    assert.equal(await member.locator("#draw-skip").count(), 0);
    assert.equal(await cards.count(), 10);
    await member.click("#draw-close");
    await member.click("#draw-single");
    await member.click("#draw-confirm");
    await member.waitForSelector("#draw-wallet:visible");
    assert.equal(await cards.count(), 1);
    await member.click("#draw-wallet");
    await member.waitForURL(origin + "/cards");
    await member.reload();
    await member.waitForFunction(() => document.querySelectorAll("#cards-list article").length === 11);
    await member.goBack();
    await member.waitForSelector("#draw-ten:disabled");
    await member.goForward();
    await member.waitForSelector("#cards-list article");
    await member.goBack();
    await member.waitForSelector("#draw-ten:disabled");
    const editor = owner.locator("#rc-pool-editor");
    await editor.getByRole("button", {name: "抽卡记录"}).click();
    const summary = owner.locator("#rc-confirm");
    await summary.getByRole("button", {name: "当前版本"}).click();
    await summary.getByText(/共 2 笔 · 11 张卡/).waitFor();
    assert.equal(await summary.locator('[name="version"]').inputValue(), order.version);
    assert.match(await summary.innerText(), /110\.00/);
    await owner.click("#rc-close");
    for (const status of ["暂停抽卡", "恢复抽卡"]) {
      await editor.getByRole("button", {name: status}).click();
      await summary.locator('[name="reason"]').fill("联调" + status);
      await summary.getByRole("button", {name: "确认" + status}).click();
      await summary.waitFor({state: "hidden"});
      await member.reload();
      await member.waitForSelector("#draw-history");
      assert.equal(await member.locator("#draw-single").count(), Number(status === "恢复抽卡"));
    }
    assert.deepEqual(errors, []);
  } catch (err) {
    await shot(owner, "owner-failure");
    await shot(member, "member-failure");
    console.error(errors);
    throw err;
  }
}

(async () => {
  const browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try { await run(browser); } finally { await browser.close(); }
})().catch(error => {
  console.error(error.stack);
  process.exitCode = 1;
});
