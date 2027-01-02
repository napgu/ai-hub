"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const application = source.slice(0, source.lastIndexOf("\nstart().catch("));
const html = fs.readFileSync(path.join(__dirname, "../assets/index.html"), "utf8");
const guideHTML = html.slice(html.indexOf('data-section="guide"'), html.indexOf("</section>", html.indexOf('data-section="guide"')));

const datasetName = (attribute) => attribute.replace(/^data-/, "").replace(/-([a-z])/g, (_, letter) => letter.toUpperCase());

class Element {
  constructor(attributes = {}) {
    this.attributes = {}; this.dataset = {}; this.listeners = {}; this.textContent = ""; this.focused = 0;
    const classes = new Set(String(attributes.class || "").split(/\s+/).filter(Boolean));
    this.classList = {
      add: (name) => classes.add(name), remove: (name) => classes.delete(name), contains: (name) => classes.has(name),
      toggle: (name, force) => { const next = force === undefined ? !classes.has(name) : Boolean(force); if (next) classes.add(name); else classes.delete(name); return next; },
    };
    for (const [name, value] of Object.entries(attributes)) {
      if (name === "class") continue;
      if (name.startsWith("data-")) this.dataset[datasetName(name)] = value;
      this.attributes[name] = value;
    }
    this.tabIndex = attributes.tabindex === undefined ? 0 : Number(attributes.tabindex);
  }
  get hidden() { return this.classList.contains("hidden"); }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name]; }
  addEventListener(name, handler) { this.listeners[name] = handler; }
  replaceChildren() {}
  focus() { this.focused++; }
}

// Build stub elements from the real guide markup so the test also checks the
// initial HTML state.
function guideElements() {
  const byAttribute = {"data-guide-provider-tab": [], "data-guide-provider-panel": [], "data-guide-os-tab": [], "data-guide-os": [],
    "data-guide-mode-tab": [], "data-guide-mode": []};
  for (const [tag] of guideHTML.matchAll(/<[a-z][^>]*\sdata-guide-[a-z-]+="[^"]*"[^>]*>/g)) {
    const attributes = {};
    for (const [, name, value] of tag.matchAll(/\s([a-z-]+)="([^"]*)"/g)) attributes[name] = value;
    const element = new Element(attributes);
    for (const name of Object.keys(byAttribute)) if (Object.hasOwn(attributes, name)) byAttribute[name].push(element);
  }
  return byAttribute;
}

function dashboard(navigator) {
  const elements = guideElements();
  const nodes = new Map();
  for (const list of Object.values(elements)) for (const element of list) if (element.attributes.id) nodes.set(element.attributes.id, element);
  const node = (id) => { if (!nodes.has(id)) nodes.set(id, new Element({id})); return nodes.get(id); };
  const context = vm.createContext({
    URL, URLSearchParams, TextEncoder, btoa,
    document: {
      getElementById: node, createElement: () => new Element(), addEventListener() {},
      querySelectorAll: (selector) => elements[selector.replace(/^\[|\]$/g, "")] || [],
    },
    window: {}, location: {hash: "#guide", origin: "https://ai.xxx.xx"},
    ...(navigator ? {navigator} : {}),
  });
  const run = (code) => vm.runInContext(code, context);
  run(application);
  return {run, node, elements};
}

const providerState = (ui) => ui.elements["data-guide-provider-tab"].map((tab) => [tab.dataset.guideProviderTab, tab.getAttribute("aria-selected"), tab.tabIndex, tab.classList.contains("active")]);
const visiblePanels = (ui) => ui.elements["data-guide-provider-panel"].filter((panel) => !panel.hidden).map((panel) => panel.dataset.guideProviderPanel);
const visibleOSBlocks = (ui, platform) => ui.elements["data-guide-os"].filter((block) => block.dataset.guideOs.split(" ").includes(platform));

test("detects the initial OS tab without confusing Darwin with Windows", () => {
  const ui = dashboard();
  const detect = (nav) => ui.run(`detectGuideOS(${JSON.stringify(nav)})`);
  assert.equal(ui.run("detectGuideOS()"), "windows", "no navigator falls back to Windows");
  assert.equal(detect({userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", platform: "Win32"}), "windows");
  assert.equal(detect({userAgentData: {platform: "Windows"}}), "windows");
  assert.equal(detect({userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5)", platform: "MacIntel"}), "macos");
  assert.equal(detect({userAgent: "CFNetwork Darwin/24.0", platform: "MacIntel"}), "macos");
  assert.equal(detect({userAgentData: {platform: "macOS"}}), "macos");
  assert.equal(detect({userAgent: "Mozilla/5.0 (X11; Linux x86_64)", platform: "Linux x86_64"}), "linux");
  assert.equal(detect({userAgent: "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0)"}), "linux");
  assert.equal(detect({userAgent: "UnknownAgent/1.0"}), "windows");
  assert.equal(dashboard({userAgent: "Mozilla/5.0 (X11; Linux x86_64)", platform: "Linux x86_64"}).run("guideOS"), "linux");
});

test("initial markup already shows the default OpenCode panel", () => {
  const ui = dashboard();
  const before = {
    providers: providerState(ui), panels: visiblePanels(ui),
    osTabs: ui.elements["data-guide-os-tab"].map((tab) => [tab.dataset.guideOsTab, tab.getAttribute("aria-selected"), tab.tabIndex]),
    blocks: ui.elements["data-guide-os"].map((block) => block.hidden),
  };
  ui.run('showGuideProvider("opencode"); showGuideOS("windows");');
  assert.deepEqual(providerState(ui), before.providers);
  assert.deepEqual(visiblePanels(ui), before.panels);
  assert.deepEqual(ui.elements["data-guide-os-tab"].map((tab) => [tab.dataset.guideOsTab, tab.getAttribute("aria-selected"), tab.tabIndex]), before.osTabs);
  assert.deepEqual(ui.elements["data-guide-os"].map((block) => block.hidden), before.blocks);
  assert.deepEqual(visiblePanels(ui), ["opencode"]);
  assert.equal(ui.node("guide-prepare").hidden, true);
  assert.equal(ui.node("guide-os-switcher").hidden, false);
});

test("OpenCode follows the detected system and keeps a manual choice across clients and data refreshes", () => {
  const ui = dashboard({platform: "MacIntel"});
  ui.run("state = null; renderGuide();");
  assert.equal(ui.run("guideOS"), "macos");
  assert.equal(ui.node("guide-opencode-desktop").hidden, true);
  ui.run('showGuideOS("windows"); showGuideProvider("codex"); showGuideProvider("opencode"); renderGuide();');
  assert.equal(ui.run("guideOS"), "windows");
  assert.equal(ui.node("guide-opencode-desktop").hidden, false);
  assert.equal(ui.node("guide-prepare").hidden, true);
});

test("quick setup is the default and manual mode persists independently of the client and system", () => {
  const ui = dashboard();
  const checkMode = (mode) => {
    assert.equal(ui.run("guideMode"), mode);
    const tabs = ui.elements["data-guide-mode-tab"];
    assert.equal(tabs.length, 2);
    assert.deepEqual(tabs.filter((tab) => tab.tabIndex === 0 && tab.getAttribute("aria-selected") === "true").map((tab) => tab.dataset.guideModeTab), [mode]);
    for (const block of ui.elements["data-guide-mode"]) assert.equal(block.hidden, block.dataset.guideMode !== mode);
  };
  checkMode("quick");
  ui.run('showGuideOS("windows"); showGuideMode("quick")');
  assert.equal(ui.node("guide-opencode-fields").hidden, true);
  ui.run('showGuideMode("manual"); showGuideMode("unknown"); showGuideProvider("claude"); state = null; renderGuide()');
  checkMode("manual");
  assert.equal(ui.node("guide-opencode-fields").hidden, false);
  assert.equal(ui.node("guide-node-install").hidden, true);
  ui.run('showGuideProvider("codex"); showGuideOS("macos"); renderGuide()');
  checkMode("manual");
  assert.equal(ui.node("guide-node-install").hidden, false);
  ui.run('showGuideMode("quick"); showGuideProvider("opencode")');
  checkMode("quick");
  assert.equal(ui.node("guide-opencode-fields").hidden, false);
});

test("provider tabs switch panels and ignore unknown names", () => {
  const ui = dashboard();
  ui.run('showGuideProvider("claude")');
  assert.deepEqual(providerState(ui), [["opencode", "false", -1, false], ["codex", "false", -1, false], ["claude", "true", 0, true], ["agy", "false", -1, false]]);
  assert.deepEqual(visiblePanels(ui), ["claude"]);
  assert.equal(ui.node("guide-prepare").hidden, false);
  assert.equal(ui.node("guide-os-switcher").hidden, false);
  ui.run('showGuideProvider("antigravity-desktop")');
  assert.equal(ui.run("guideProvider"), "claude");
  assert.deepEqual(visiblePanels(ui), ["claude"]);
});

test("OS tabs show only the blocks for the selected platform", () => {
  const ui = dashboard();
  for (const platform of ["linux", "macos", "windows"]) {
    ui.run(`showGuideOS(${JSON.stringify(platform)})`);
    for (const block of ui.elements["data-guide-os"]) {
      assert.equal(block.hidden, !block.dataset.guideOs.split(" ").includes(platform), `${block.dataset.guideOs} on ${platform}`);
    }
    assert.ok(visibleOSBlocks(ui, platform).length > 0);
    assert.deepEqual(ui.elements["data-guide-os-tab"].filter((tab) => tab.getAttribute("aria-selected") === "true").map((tab) => tab.dataset.guideOsTab), [platform]);
  }
  ui.run('showGuideOS("android")');
  assert.equal(ui.run("guideOS"), "windows");
});

test("arrow, Home and End keys move and activate guide tabs", () => {
  const ui = dashboard();
  const tabs = ui.elements["data-guide-provider-tab"];
  const press = (target, key) => {
    const event = {key, currentTarget: target, prevented: false, preventDefault() { this.prevented = true; }};
    ui.run("moveGuideTab")(event, "[data-guide-provider-tab]", "guideProviderTab", ui.run("showGuideProvider"));
    return event;
  };
  assert.equal(press(tabs[0], "ArrowLeft").prevented, true);
  assert.equal(ui.run("guideProvider"), "agy");
  assert.equal(tabs[3].focused, 1);
  press(tabs[3], "ArrowRight");
  assert.equal(ui.run("guideProvider"), "opencode");
  press(tabs[0], "End");
  assert.equal(ui.run("guideProvider"), "agy");
  press(tabs[3], "Home");
  assert.equal(ui.run("guideProvider"), "opencode");
  const ignored = press(tabs[0], "Enter");
  assert.equal(ignored.prevented, false);
  assert.equal(ui.run("guideProvider"), "opencode");
});

test("renderGuide keeps the selection and fills every configure command", () => {
  const ui = dashboard();
  ui.run('showGuideProvider("agy"); showGuideOS("linux"); state = null; renderGuide();');
  assert.equal(ui.run("guideProvider"), "agy");
  assert.equal(ui.run("guideOS"), "linux");
  assert.deepEqual(visiblePanels(ui), ["agy"]);
  assert.equal(ui.node("guide-base-url").textContent, "https://ai.xxx.xx");
  assert.equal(ui.node("guide-opencode-base-url").textContent, "https://ai.xxx.xx/v1");
  assert.equal(ui.node("guide-codex-base-url").textContent, "https://ai.xxx.xx/v1");
  assert.equal(ui.node("guide-chat-base-url").textContent, "https://ai.xxx.xx/v1");
  assert.equal(ui.run('usageEndpointPaths["chat.completions"]'), "/v1/chat/completions");
  assert.equal(ui.node("guide-claude-base-url").textContent, "https://ai.xxx.xx");
  assert.equal(ui.node("guide-agy-base-url").textContent, "https://ai.xxx.xx");
  for (const client of ["codex", "claude", "agy"]) {
    const command = ui.node(`guide-${client}-configure-code`).textContent;
    assert.ok(command.startsWith('node -e "'), client);
    assert.ok(command.includes(`'${client}'`), client);
  }
});

test("Codex monthly usage only offers the current HTTPS site and resets to the original setup on HTTP", () => {
  const ui = dashboard();
  const toggle = ui.node("guide-codex-usage");
  const command = ui.node("guide-codex-configure-code");
  const manual = ui.node("guide-codex-usage-manual-code");
  ui.run("state = null; renderGuide()");
  assert.match(command.textContent, /'codex'/);
  assert.equal(toggle.disabled, false);
  toggle.checked = true;
  const origin = "https://ai.xxx.xx:8443";
  ui.run('location.origin = "' + origin + '"; renderGuide()');
  assert.match(command.textContent, /'codex-usage'/);
  assert.equal(manual.textContent, require("../assets/configure-client.cjs").codexConfig("", origin, true).trim());
  ui.run('location.origin = "http://ai.xxx.xx"; renderGuide()');
  assert.equal(toggle.disabled, true);
  assert.equal(toggle.checked, false);
  assert.equal(ui.node("guide-codex-https").hidden, false);
  assert.equal(manual.textContent, "");
  assert.match(command.textContent, /'codex'/);
});

test("OpenCode preselects preferred models or falls back to an available model", () => {
  const {run} = dashboard();
  const defaults = (models) => Array.from(run(`openCodeSetupDefaults(${JSON.stringify(models)})`));
  const claude = {id: "claude-sonnet-5-5", group: "Claude"};
  const ordinary = {id: "gpt-6.1-sol", group: "GPT"};
  const plan = {id: "gpt-6.2-astra", group: "GPT"};
  const build = {id: "gpt-6-astra", group: "GPT"};
  assert.deepEqual(defaults([claude, ordinary, build, plan]), [plan.id, build.id]);
  assert.deepEqual(defaults([claude, ordinary, build]), [ordinary.id, build.id]);
  assert.deepEqual(defaults([claude]), [claude.id, claude.id]);
});

test("OpenCode download replaces the marker with a BOM-prefixed UTF-8 setup script", () => {
  const {run} = dashboard();
  const template = "$payload = '__OPENCODE_SETUP_PAYLOAD__'\n# 配置";
  const plan = {id: "gpt-plan", group: "GPT"};
  const build = {id: "claude-写代码'&", group: "Claude"};
  const models = [plan, build, {id: "gemini-extra", group: "Gemini"}];
  const origin = "https://ai.xxx.xx";
  const script = run(`openCodeSetupScript(...${JSON.stringify([template, origin, plan, build, models])})`);
  assert.equal(script.charCodeAt(0), 0xfeff);
  assert.equal(script.slice(script.indexOf("\n")), "\n# 配置");
  assert.equal(script.includes(build.id), false);
  const match = script.match(/'([A-Za-z0-9+/=]+)'/);
  assert.ok(match);
  assert.deepEqual(JSON.parse(Buffer.from(match[1], "base64").toString("utf8")), {origin, plan, build, models});
  assert.throws(() => run('openCodeSetupScript("missing marker", "", {}, {})'));
});

function usageTemplate(name, base = "https://ai.xxx.xx") {
  const ui = dashboard();
  ui.run("state = null; renderGuide()");
  const script = ui.node("guide-usage-" + name).textContent;
  assert.doesNotMatch(script, /cgk_v1_|document\.|location\.|state\./);
  assert.equal(ui.node("guide-usage-origin").textContent, "https://ai.xxx.xx");
  // Execute the actual clipboard content with CC Switch's local placeholders
  // replaced, in a fresh context with no dashboard helpers or network APIs.
  const config = vm.runInNewContext(script.replace("{{baseUrl}}", base).replace("{{apiKey}}", "sample-key"));
  assert.equal(config.request.url, "https://ai.xxx.xx/v1/usage");
  assert.equal(config.request.method, "GET");
  assert.equal(config.request.headers.Authorization, "Bearer sample-key");
  return response => JSON.parse(JSON.stringify(config.extractor(response)));
}

const today = {requests: 120, input_tokens: 40000, output_tokens: 8000, charged_usd: "1.250000000000"};
const keyUsage = {object: "watermiao.usage", scope: "key", isValid: true, planName: "仅当前 Key",
  key: {today, daily_requests: {limit: 1000, used: 120, remaining: 880, unlimited: false}}};
const week = {name: "周套餐", allowance_usd: "10", charge_enabled: true, expires_at: "2027-01-08T00:00:00Z"};
const accountUsage = {...keyUsage, scope: "account", planName: "账号参考额度（含共享）", unit: "USD", remaining: 21.5,
  account: {
    wallet: {charge_enabled: true, available_usd: "8.50", balance_guga: "8.500000000000"},
    personal_remaining_usd: "18.50", shared_reference_usd: "3.00",
    subscriptions: [
      {...week, id: "s_A", remaining_usd: "6", used_usd: "4", resets_at: week.expires_at, expires_at: "2027-01-15T00:00:00Z"},
      {...week, id: "s_B", remaining_usd: "4", used_usd: "6"},
      {...week, name: "月套餐", id: "s_C", charge_enabled: false, allowance_usd: "20", remaining_usd: "20", used_usd: "0"},
      {...week, name: "成员套餐", id: "s_D", unavailable_reason: "marketplace_disabled", remaining_usd: "10", used_usd: "0"},
    ],
    groups: [{id: "g_1", member_available_usd: "3", expires_at: null}, {id: "g_2", period_starts_at: "2027-01-03T00:00:00Z"}],
    today: {...today, requests: 1900}, daily_requests: {limit: 2000, used: 1900, remaining: 100, unlimited: false},
    effective_daily_requests_remaining: 100,
  }};

test("CC Switch summary uses the account reference without combining balances or inventing a hard cap", () => {
  for (const suffix of ["", "/", "/v1", "/v1/"]) {
    const extract = usageTemplate("total", "https://ai.xxx.xx" + suffix);
    assert.deepEqual(extract(accountUsage), {isValid: true, planName: accountUsage.planName, unit: "USD", remaining: 21.5});
    assert.equal(extract({...accountUsage, remaining: 0}).remaining, 0);
    assert.deepEqual(extract(keyUsage), {isValid: true, planName: "本 Key 今日请求", used: 120, unit: "次"});
    assert.throws(() => extract({error: {}}), /无效/);
  }
});

test("CC Switch details keep each subscription, real dates, disabled funding and effective request limits", () => {
  const extract = usageTemplate("details", "https://ai.xxx.xx/v1/");
  const rows = extract(accountUsage);
  assert.deepEqual(rows.map(row => row.remaining), [21.5, 8.5, 6, 4, 20, 10, 3, 100, 100, 880]);
  assert.match(rows[0].extra, /个人 18.50.*共享参考 3.00.*群组 g_2 开始 2027-01-03/);
  assert.equal(rows[1].extra, "余额 8.50 Guga");
  assert.match(rows[2].planName, /周套餐.*s_A/);
  assert.match(rows[2].extra, /重置 2027-01-08.*到期 2027-01-15/);
  assert.match(rows[3].planName, /周套餐.*s_B/);
  assert.doesNotMatch(rows[3].extra, /重置/);
  assert.match(rows[4].planName, /扣费已关闭/);
  assert.match(rows[5].planName, /成员商城已关闭/);
  assert.match(rows[6].planName, /g_1.*本人可用/);
  assert.match(rows[8].planName, /本 Key 今日可用/);
  assert.match(rows[9].extra, /120 请求.*40000.*8000.*实扣 1.25 USD/);
  for (const row of rows) {
    for (const field of ["used", "remaining", "total"]) if (field in row) assert.ok(Number.isFinite(row[field]));
  }
  const debt = extract({...accountUsage, account: {...accountUsage.account,
    wallet: {charge_enabled: false, available_usd: "0", balance_guga: "-3.21"}}});
  assert.equal(debt[1].remaining, 0);
  assert.match(debt[1].extra, /-3.21 Guga/);
  assert.match(debt[1].planName, /扣费已关闭/);
});

test("CC Switch only shows the current key with restricted access and omits unlimited values", () => {
  const extract = usageTemplate("details");
  const rows = extract({...keyUsage, account: accountUsage.account,
    key: {today, daily_requests: {unlimited: true, limit: null, remaining: null, used: 120}}});
  assert.equal(rows.length, 1);
  assert.match(rows[0].planName, /本 Key.*不限次数/);
  assert.equal(rows[0].used, 120);
  assert.equal(rows[0].remaining, undefined);
  assert.equal(rows[0].total, undefined);
  assert.throws(() => extract({isValid: false}), /无效/);
});
