"use strict";
// Local signed-in member, intercepted resources and no external services.
// Report measurements rather than a hardware-specific pass/fail budget.
const assert = require("node:assert/strict");
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const {fixture, origin, settled} = require("./shuiyuan_theme_browser.cjs");

async function sample(browser) {
  // Only the intercepted test response carries marks. Binding the entire UI
  // puts an upper bound on the savings from deferring admin-only listeners.
  function instrument(source) {
    return source.replace("  bindUI();", '  performance.mark("binding-start"); bindUI(); performance.measure("ui-binding", "binding-start");');
  }
  const {context, page, errors, writes} = await fixture(browser, {viewport: {width: 390, height: 844}}, {authenticated: true, instrument});
  try {
    const cdp = await context.newCDPSession(page);
    await cdp.send("Performance.enable");
    await page.addInitScript(() => {
      const observe = new MutationObserver(() => {
        const dashboard = document.getElementById("dashboard");
        if (!dashboard || dashboard.classList.contains("hidden")) return;
        const button = document.getElementById("overview-start");
        if (!button || button.disabled || !button.getClientRects().length) return;
        performance.mark("overview-action-ready");
        observe.disconnect();
      });
      observe.observe(document, {attributes: true, childList: true, subtree: true});
    });
    await page.goto(origin);
    await settled(page);
    const {metrics} = await cdp.send("Performance.getMetrics");
    const script = metrics.find(entry => entry.name === "ScriptDuration").value;
    const timing = await page.evaluate(() => ({
      bindingMs: Math.round(performance.getEntriesByName("ui-binding")[0].duration * 10) / 10,
      loadMs: Math.round(performance.getEntriesByType("navigation")[0].loadEventEnd),
      actionReadyMs: Math.round(performance.getEntriesByName("overview-action-ready")[0].startTime),
    }));
    await page.locator("#overview-start").click();
    await page.waitForURL("**/guide");
    assert.deepEqual(errors, []);
    assert.deepEqual(writes, []);
    return {...timing, scriptMs: Math.round(script * 1000)};
  } finally {
    await context.close();
  }
}

async function main() {
  const browser = await chromium.launch({executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE});
  try {
    const samples = [];
    for (let i = 0; i < 5; ++i) samples.push(await sample(browser));
    const median = {};
    for (const key of Object.keys(samples[0])) median[key] = samples.map(item => item[key]).sort((a, b) => a - b)[2];
    console.log(JSON.stringify({chromium: browser.version(), samples, median}));
  } finally {
    await browser.close();
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
