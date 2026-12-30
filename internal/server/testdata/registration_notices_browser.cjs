"use strict";

// Shared by the invitation and SSO browser fixtures. Keep the expected payload
// independent of the page script so that a version or document mismatch fails.
const assert = require("node:assert/strict");
const notice = {
  version: "1.0", documents: ["terms", "privacy", "providers", "billing"],
  region_confirmed: true, terms_accepted: true, privacy_acknowledged: true,
};

async function acceptNotices(page, form) {
  const block = form.locator("#registration-notice");
  const submit = form.locator("button[type=submit]");
  const boxes = block.locator("input[type=checkbox]");
  const reader = page.locator("dialog#notice-reader");
  const body = reader.locator("#notice-reader-body");
  const read = reader.locator("button[data-notice-read]");
  const open = (id) => block.locator(`button[data-notice-doc="${id}"]`).click();
  await block.waitFor();
  assert.equal(await block.locator("button[data-notice-doc]").count(), 4);
  assert.equal(await boxes.count(), 3);
  assert.equal(await submit.isDisabled(), true);
  // Exercise the form's submit handler independently of the disabled button.
  await form.evaluate((node) => node.requestSubmit());

  // Closing without confirming must leave the first document unread.
  await open("terms");
  await reader.locator("[data-notice-close]").click();
  await reader.waitFor({state: "hidden"});
  for (const id of ["privacy", "providers", "billing", "terms"]) {
    assert.equal(await boxes.evaluateAll((nodes) => nodes.every((box) => box.matches(":disabled") && !box.checked)), true);
    assert.equal(await submit.isDisabled(), true);
    await open(id);
    await body.locator("article").waitFor();
    assert.match(await reader.locator("h2").first().innerText(), /v1\.0/);
    assert.ok(await body.evaluate((node) => node.scrollWidth <= node.clientWidth + 1), `${id} fits the reader`);
    if (await body.evaluate((node) => node.scrollHeight > node.clientHeight + 2)) {
      assert.equal(await read.isDisabled(), true, `${id} requires scrolling to the end`);
      await body.evaluate((node) => {node.scrollTop = node.scrollHeight;});
    }
    await read.click();
    await reader.waitFor({state: "hidden"});
  }
  assert.equal(await boxes.evaluateAll((nodes) => nodes.every((box) => box.matches(":enabled") && !box.checked)), true);
  assert.equal(await submit.isDisabled(), true);
  await form.evaluate((node) => node.requestSubmit());
  for (const box of await boxes.all()) await box.check();
  assert.equal(await submit.isEnabled(), true);
  for (const box of await boxes.all()) {
    await box.uncheck();
    assert.equal(await submit.isDisabled(), true, "each confirmation is required");
    await box.check();
  }
  assert.equal(await submit.isEnabled(), true);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
}

module.exports = {acceptNotices, notice};
