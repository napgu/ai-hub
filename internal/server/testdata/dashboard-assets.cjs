"use strict";
// Match the same-origin bundles served in assets.go, including in fixtures
// that replace the startup call with a synthetic session.
const fs = require("node:fs");
const path = require("node:path");
function dashboardAsset(name) {
  const parts = {
    "app.js": ["notices.js", "gallery.js", "icons.js", "overview-charts.js", "cards.js", "card-draw.js", "card-draw-admin.js", "app.js"],
    "oidc-callback.js": ["notices.js", "oidc-callback.js"],
    "style.css": ["style.css", "shell.css", "plan-admin.css", "gallery.css", "notices.css", "lake.css", "cards.css", "card-draw.css", "card-draw-admin.css", "watermiao.css", "auth-flows.css", "role-pages.css"],
  };
  return (parts[name] || [name]).map(part => fs.readFileSync(path.join(__dirname, "../assets", part), "utf8")).join("\n");
}
// Both channel selection and account model permissions are checked per Key.
const keyChannels = {channels: [
  {id: "light", name: "轻量创作", is_default: false, model_ids: ["gpt-example"], families: {
    gpt: {enabled: true, multiplier: "0.75"}, gemini: {enabled: false, multiplier: "1"}, claude: {enabled: false, multiplier: "1"}}},
  {id: "standard", name: "标准渠道", is_default: true, model_ids: ["gpt-example", "claude-opus-5-5", "gemini-example", "gpt-6.2-astra"], families: {
    gpt: {enabled: true, multiplier: "1"}, gemini: {enabled: true, multiplier: "1.2"}, claude: {enabled: true, multiplier: "1.5"}}},
]};
module.exports = {dashboardAsset, keyChannels};

// Register after a catch-all route. Browser tests must not fetch outside the
// local fixture, and the web font and both background images are binary.
async function serveDashboardArt(page) {
  for (const name of ["day.webp", "night.webp", "cards.webp", "draw-lake.webp", "watermiao-draw-back.svg", "watermiao-32.png", "watermiao-128.png", "watermiao-180.png", "inter.woff2"]) {
    await page.route(url => url.pathname === "/static/art/" + name, route => route.fulfill({
      path: path.join(__dirname, "../assets/art", name),
      contentType: name.endsWith(".woff2") ? "font/woff2" : name.endsWith(".svg") ? "image/svg+xml" :
        name.endsWith(".png") ? "image/png" : "image/webp",
    }));
  }
}

function trendFixture() {
  return {daily: Array.from({length: 30}, (_, i) => {
    const requests = 14 + i % 7 + i % 5 * 3;
    const input = 1400 * requests, output = 470 * requests;
    return {requests, input_tokens: input, output_tokens: output, tokens: input + output, charged_usd: (requests / 10).toFixed(2)};
  })};
}

module.exports.serveDashboardArt = serveDashboardArt;
module.exports.trendFixture = trendFixture;
