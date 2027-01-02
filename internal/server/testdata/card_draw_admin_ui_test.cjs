"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const {dashboardAsset} = require("./dashboard-assets.cjs");

const source = dashboardAsset("app.js");
const ctx = vm.createContext({location: {pathname: "/manage", hash: "#redemption-codes"}});
vm.runInContext(source.slice(0, source.lastIndexOf("\nstart().catch(")), ctx);

const gift = {kind: "GIFT", guga_amount: "10.000000000000"};
const prepaid = {kind: "TOPUP", cny_amount: "9.00", guga_amount: "18", guga_per_cny: "2"};
const subscription = {kind: "SUB", name: "订阅", model_ids: ["family:gpt"], allowance_usd: "20.000000", period_days: 3};
const rate = {kind: "RATE", channel_id: "channel-1", channel_name: "标准", rates: {gpt: "0.75"}, duration_days: 7};
const prize = (benefit, weight, extra) => ({benefit, weight, expiry: "forever", batch_id: "reserved", stock: 200, remaining: 50, ...extra});
const pool = () => ({
  name: " 百川映月 ", price: "10.000000000000", ten_price: "100", version: "server-version", daily_limit: 30, guarantee: 1,
  tiers: [
    {name: " 涟漪 ", weight: 9100, equal: true, prizes: [prize(gift, 0), prize(prepaid, 0, {receipt_ref: "confirmed"}), prize(rate, 0)]},
    {name: "星河", weight: 900, equal: false, prizes: [
      prize(gift, 4000, {expiry: "fixed", card_expires_at: "2099-01-01T00:00:00Z"}),
      prize(subscription, 6000, {expiry: "days", card_valid_days: 30}),
    ]},
  ],
});

test("percent input is converted to basis points without rounding invalid weights", () => {
  for (const [value, bps] of [["0.01", 1], ["0.29", 29], ["33.3", 3330], ["9", 900], ["100.00", 10000]]) {
    assert.equal(ctx.drawBasisPoints(value), bps);
  }
  for (const value of ["1e2", "1.234", "99.999", "100.01", "0", "-1", "", "%", "1.3.4"]) assert.equal(ctx.drawBasisPoints(value), 0);
});

test("admin single odds use exact equal splits and independent tier/prize weights", () => {
  const [equal, weighted] = pool().tiers;
  assert.equal(ctx.drawPrizePercent(equal, equal.prizes[0]), "33.333333%");
  assert.equal(ctx.drawPrizePercent(equal, equal.prizes[0], 91), "30.333333%");
  assert.equal(ctx.drawPrizePercent(weighted, weighted.prizes[1], 9), "5.4%");
  assert.equal(ctx.drawPrizePercent(weighted, weighted.prizes[1], 90), "54%");
  equal.prizes.pop();
  assert.equal(ctx.drawPrizePercent(equal, equal.prizes[0]), "50%");
});

test("republishing a live pool cannot submit calculated currency, stock, channel or version fields", () => {
  const live = pool();
  const draft = JSON.parse(JSON.stringify(ctx.drawPoolDraft(live)));
  const [a, b] = draft.tiers;
  assert.equal(draft.price, "10");
  // The new default only applies to a fresh pool. Preserve a previously published name.
  assert.equal(draft.name, "百川映月");
  assert.equal(a.name, "涟漪");
  assert.equal(draft.ten_price, undefined);
  assert.equal(draft.version, undefined);
  assert.deepEqual(a.prizes[1], {
    benefit: {kind: "TOPUP", cny_amount: "9"}, weight: 0, stock: 200, receipt_ref: "confirmed", expiry: "forever",
  });
  assert.equal(a.prizes[2].benefit.channel_name, undefined);
  assert.equal(a.prizes[2].benefit.channel_id, "channel-1");
  assert.equal(b.prizes[0].card_expires_at, "2099-01-01T00:00:00Z");
  assert.equal(b.prizes[1].card_valid_days, 30);
  // A stored zero period count may be omitted, but Owner input must be explicit.
  assert.equal(b.prizes[1].benefit.period_count, 0);
  assert.equal(b.prizes[1].benefit.allowance_usd, "20");
  assert.equal(b.prizes[1].weight, 6000);
  assert.equal(live.tiers[0].prizes[1].benefit.guga_amount, "18");
  assert.equal(ctx.drawPoolIssue(draft), "");
});

test("empty tiers, duplicate names or receipts, stale deadlines and invalid chances block review", () => {
  for (const [change, text] of [
    [p => { p.price = "1000000000.000000000001"; }, /单抽价格/],
    [p => { p.guarantee = -1; }, /门槛/],
    [p => { p.tiers[1].weight--; }, /各档概率/],
    [p => { p.tiers[1].name = "涟漪"; }, /名称/],
    [p => { p.tiers[0].prizes = []; }, /至少/],
    [p => { p.tiers[0].prizes.push(p.tiers[0].prizes[1]); }, /收款参考号/],
    [p => { p.tiers[1].prizes[0].weight--; }, /档内概率/],
    [p => { p.tiers[1].prizes[0].card_expires_at = "2001-01-01T00:00:00Z"; }, /过期/],
  ]) {
    const draft = pool();
    change(draft);
    assert.match(ctx.drawPoolIssue(draft), text);
  }
});
