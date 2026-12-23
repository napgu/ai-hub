"use strict";
// Match the same-origin bundles served in assets.go, including in fixtures
// that replace the startup call with a synthetic session.
const fs = require("node:fs");
const path = require("node:path");
function dashboardAsset(name) {
  const parts = {
    "app.js": ["gallery.js", "app.js"],
    "style.css": ["style.css", "shell.css", "plan-admin.css", "gallery.css"],
  };
  return (parts[name] || [name]).map(part => fs.readFileSync(path.join(__dirname, "../assets", part), "utf8")).join("\n");
}
module.exports = {dashboardAsset};
