"use strict";

// Shared by the invitation and SSO browser fixtures. Keep the expected payload
// independent of the page script so that a version or document mismatch fails.
const assert = require("node:assert/strict");
const notice = {
  version: "1.1", documents: ["terms", "privacy", "providers", "billing"],
  region_confirmed: true, terms_accepted: true, privacy_acknowledged: true,
};

async function acceptNotices(page, form) {
  const block = form.locator("#registration-notice");
  const submit = form.locator("button[type=submit]");
  const boxes = block.locator("input[type=checkbox]");
  await block.waitFor();
  assert.equal(await block.locator("button[data-notice-doc]").count(), 4);
  assert.equal(await boxes.count(), 3);
  assert.equal(await submit.isDisabled(), true);
  // Exercise the form's submit handler independently of the disabled button.
  await form.evaluate((node) => node.requestSubmit());

  // A fresh form can be submitted without opening even one document.
  assert.ok(await boxes.evaluateAll(nodes => nodes.every(box => !box.disabled && !box.checked)));
  for (const box of await boxes.all()) await box.check();
  await form.locator('button[type="submit"]:enabled').waitFor();
  assert.equal(await page.locator("#notice-reader").isVisible(), false);
  assert.equal(await block.getByText("已确认 3 / 3").isVisible(), true);
  assert.equal(await block.locator(".notice-version").textContent(), "v" + notice.version);
  assert.equal(await block.getByRole("button", {name: "重新加载须知"}).isVisible(), false);
  for (const box of await boxes.all()) {
    await box.uncheck();
    assert.equal(await submit.isDisabled(), true, "each confirmation is required");
    await box.check();
  }
  assert.equal(await submit.isEnabled(), true);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
}

module.exports = {acceptNotices, notice};
