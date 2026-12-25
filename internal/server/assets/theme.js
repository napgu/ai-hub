"use strict";

// Run before the stylesheet so the saved appearance is applied on first paint.
// Storage in this file is restricted to the theme and known usage column IDs.
(() => {
  const storageKey = "shuiyuan-theme";
  const choices = new Set(["light", "dark", "system"]);
  const systemTheme = typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  let storage = null;
  let preference = "system";
  const normalize = (value) => choices.has(value) ? value : "system";
  try {
    storage = window.localStorage;
    preference = normalize(storage.getItem(storageKey));
  } catch (_) { /* Appearance remains usable when browser storage is blocked. */ }

  function syncControls() {
    document.querySelectorAll("[data-theme-choice]").forEach((button) => {
      button.setAttribute("aria-pressed", String(button.dataset.themeChoice === preference));
    });
  }

  function applyTheme() {
    const theme = preference === "system"
      ? (systemTheme?.matches ? "dark" : "light") : preference;
    document.documentElement.dataset.theme = theme;
    document.documentElement.dataset.themePreference = preference;
    document.querySelector('meta[name="theme-color"]')?.setAttribute("content", theme === "dark" ? "#101e1c" : "#f2f3ec");
    syncControls();
  }

  applyTheme();
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", syncControls, {once: true});
  }
  document.addEventListener("click", (event) => {
    const button = event.target.closest?.("[data-theme-choice]");
    if (!button || !choices.has(button.dataset.themeChoice)) return;
    preference = button.dataset.themeChoice;
    applyTheme();
    try { storage?.setItem(storageKey, preference); } catch (_) { /* Saving is optional. */ }
  });
  const onSystemChange = () => {
    if (preference === "system") applyTheme();
  };
  if (systemTheme?.addEventListener) systemTheme.addEventListener("change", onSystemChange);
  else if (systemTheme?.addListener) systemTheme.addListener(onSystemChange);
  window.addEventListener("storage", (event) => {
    if (event.storageArea && event.storageArea !== storage) return;
    if (event.key !== null && event.key !== storageKey) return;
    preference = normalize(event.newValue);
    applyTheme();
  });
})();

// Like the theme, this is a device preference. Never persist filters, user
// identifiers or row values. The renderer independently enforces permissions.
window.usageColumnPreferences = (() => {
  const allowed = ["time", "key", "project", "model", "effort", "endpoint", "tokens",
    "cost", "performance", "tier", "status", "http", "request"];
  const key = (manage) => manage ? "shuiyuan-usage-columns-owner-v1" : "shuiyuan-usage-columns-v1";
  function sanitize(ids, manage) {
    if (!Array.isArray(ids)) return null;
    const known = manage ? [...allowed, "upstream"] : allowed;
    const selected = known.filter(id => ids.includes(id));
    return selected.length ? selected : null;
  }
  return {
    read(manage) {
      try {
        return sanitize(JSON.parse(window.localStorage.getItem(key(manage))), manage);
      } catch { return null; }
    },
    save(manage, ids) {
      const selected = sanitize(ids, manage);
      try {
        if (selected) window.localStorage.setItem(key(manage), JSON.stringify(selected));
        else window.localStorage.removeItem(key(manage));
      } catch { /* The current page still keeps its selection in memory. */ }
    },
  };
})();
