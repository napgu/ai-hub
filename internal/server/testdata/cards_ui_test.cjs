"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const {dashboardAsset} = require("./dashboard-assets.cjs");

const source = dashboardAsset("app.js");
function dashboard() {
  const context = vm.createContext({location: {pathname: "/cards", hash: ""}});
  vm.runInContext(source.slice(0, source.lastIndexOf("\nstart().catch(")), context);
  return context;
}

test("personal wallet and owner-only batch pages are isolated by workspace and role", () => {
  const ctx = dashboard();
  vm.runInContext('state = {user: {id: "owner", role: "owner"}}', ctx);
  assert.equal(ctx.currentSection(), "cards");
  assert(ctx.sectionAllowed("cards"));
  ctx.location.pathname = "/card-draw";
  assert.equal(ctx.currentSection(), "card-draw");
  assert(ctx.sectionAllowed("card-draw"));
  assert(!ctx.sectionAllowed("redemption-codes"));
  ctx.location.pathname = "/manage";
  assert(!ctx.sectionAllowed("cards"));
  assert(!ctx.sectionAllowed("card-draw"));
  assert(ctx.sectionAllowed("redemption-codes"));
  vm.runInContext('state.user.role = "member"', ctx);
  assert(!ctx.sectionAllowed("redemption-codes"));
  assert(!ctx.sectionAllowed("card-draw"));
  ctx.location.pathname = "/cards";
  assert(ctx.sectionAllowed("cards"));
  assert(ctx.sectionAllowed("card-draw"));
});

test("Guga, CNY and allowance sums, ledger labels and rate precision", () => {
  const ctx = dashboard();
  assert.equal(ctx.cardAmountTotal("9007199254740993.000000000001", 3), "27021597764222979.000000000003");
  assert.equal(ctx.cardAmountTotal("0.000000000001", 1000), "0.000000001000");
  assert.equal(ctx.cardAmountTotal("0.08", 3), "0.240000000000");
  assert.equal(ctx.cardAmountTotal("0.08", 1.2), null);
  assert.equal(ctx.cardRateLines({claude: "0.600000000000", gpt: "0.000000000001"}), "Claude 0.6×、GPT 0.000000000001×");
  assert.equal(ctx.billingTypeLabel("recharge", "GIFT"), "赠送卡入账");
  assert.equal(ctx.billingTypeLabel("recharge", "TOPUP"), "充值卡入账");
  assert.equal(ctx.billingTypeLabel("subscription_set", "SUB"), "订阅卡开通");
  assert.equal(ctx.billingTypeLabel("recharge"), "充值");
});

test("card use deadline is distinct from the benefit duration", () => {
  const ctx = dashboard();
  const custom = {kind: "RATE", duration_days: 7, channel_name: "标准", rates: {gpt: "0.7"}};
  assert.equal(ctx.cardSummary(custom), "标准 · GPT 0.7× · 7 天");
  assert.equal(ctx.cardExpiryLabel({benefit: custom, card_valid_days: 30}), "入包后 30 天内");
  assert.equal(ctx.cardExpiryLabel({benefit: custom, card_expires_at: null}), "永久可用");
  assert.match(ctx.cardSummary({kind: "SUB", name: "试用", period_days: 28, allowance_usd: "100"}), /每 28 天 US\$100\.00 · 无限期/);
});

test("CSV includes only issued codes and six safe columns", () => {
  const ctx = dashboard();
  const batch = {id: "batch", receipt_ref: "private-order", reason: "private-reason", benefit: {
    kind: "SUB", name: " \t=1+2,\"name\"\r\n@foo", period_days: 28, allowance_usd: "100", model_ids: ["private-model"],
  }};
  const csv = ctx.cardExportCSV(batch, [{sequence: 9, id: "private-id", code: "SUB-EXAMPLE"}]);
  assert(csv.startsWith("\uFEFF"));
  const [header, data, empty] = csv.split("\r\n");
  assert.equal(header, '\uFEFF"批次号","序号","卡种","权益摘要","可兑换截止","兑换码"');
  assert.equal(empty, "");
  assert.equal(data, '"batch","9","订阅卡","\'  =1+2,""name""  @foo · 每 28 天 US$100.00 · 无限期","永久","SUB-EXAMPLE"');
  assert(!csv.includes("private"));
  for (const prefix of ["+", "=", "@", "-", "\u3000=", "\t+"]) {
    batch.benefit.name = prefix + "1";
    assert(ctx.cardExportCSV(batch, [{sequence: 1, code: "SUB-EXAMPLE"}]).includes('"订阅卡","\''));
  }
});

test("only failed, expired direct TOPUP groups are eligible for recipient-wide reissue", () => {
  const ctx = dashboard();
  const batch = {benefit: {kind: "TOPUP"}, delivery_mode: "direct", card_expires_at: "2000-01-01T12:00:00Z"};
  const failed = {status: "failed"};
  assert(ctx.cardGroupReissue(batch, failed));
  for (const status of ["pending", "expired", "available", "used"]) assert(!ctx.cardGroupReissue(batch, {status}));
  for (const change of [{delivery_mode: "code"}, {benefit: {kind: "GIFT"}}, {card_expires_at: null},
    {card_expires_at: "2099-01-01T12:00:00Z"}]) assert(!ctx.cardGroupReissue({...batch, ...change}, failed));
});
