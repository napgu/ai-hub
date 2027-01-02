"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const {dashboardAsset} = require("./dashboard-assets.cjs");

const source = dashboardAsset("app.js");
const ctx = vm.createContext({location: {pathname: "/card-draw", hash: ""}});
vm.runInContext(source.slice(0, source.lastIndexOf("\nstart().catch(")), ctx);

function offer() {
  return {
    pool: {
      name: "喵湖映月", version: "v1", guarantee: 2, price: "10", ten_price: "100",
      tiers: [6000, 3000, 900, 100].map((weight, i) => ({
        name: ["涟漪", "映月", "星河", "天阙"][i], weight, equal: i !== 2,
        prizes: (i === 2 ? [4000, 6000] : i === 3 ? [0] : [0, 0, 0]).map(weight => ({weight})),
      })),
    },
    balance: "138", remaining: 30, single_blocked: "", ten_blocked: "",
  };
}

test("odds include every tier at or above the threshold, then use unchanged within-tier shares", () => {
  const odds = ctx.drawOdds(offer().pool);
  assert.equal(ctx.drawPercent(odds.base), "10%");
  assert.equal(ctx.drawPercent(odds.trigger, 2), "38.74%");
  assert.equal(ctx.drawPercent(odds.tenth, 2), "44.87%");
  assert.deepEqual(Array.from(odds.tiers, t => t.forced), [0, 0, .9, .1]);
  const prizes = odds.tiers[2].prizes;
  assert.equal(ctx.drawPercent(prizes[0].within), "40%");
  assert.equal(ctx.drawPercent(prizes[1].within), "60%");
  assert.equal(ctx.drawPercent(prizes[0].single), "3.6%");
  assert.equal(ctx.drawPercent(prizes[1].single), "5.4%");
  assert.equal(ctx.drawPercent(odds.tiers[0].prizes[0].within), "33.333333%");
  assert.equal(ctx.drawPercent(odds.tiers[0].prizes[0].single), "20%");
});

test("minimum basis-point probabilities never display as zero", () => {
  const {pool} = offer();
  pool.guarantee = 0;
  pool.tiers = [{weight: 1, equal: false, prizes: [{weight: 1}, {weight: 9999}]}, pool.tiers[1]];
  pool.tiers[1].weight = 9999;
  const odds = ctx.drawOdds(pool);
  assert.equal(ctx.drawPercent(odds.tiers[0].prizes[0].single), "0.000001%");
  assert.equal(odds.trigger, 0);
  assert.equal(odds.tenth, 1);
  pool.guarantee = 1;
  assert.equal(ctx.drawPercent(ctx.drawOdds(pool).trigger, 2), "<0.01%");
});

test("check both prices, funds, daily allowance and availability before showing a confirm action", () => {
  const data = offer();
  assert.equal(ctx.drawCost(data, 10).after, "38.000000000000");
  data.balance = "99.999999999999";
  assert.match(ctx.drawCost(data, 10).blocked, /余额不足/);
  assert.equal(ctx.drawCost(data, 1).after, "89.999999999999");
  data.balance = "100";
  assert.equal(ctx.drawCost(data, 10).after, "0.000000000000");
  data.remaining = 9;
  assert.match(ctx.drawCost(data, 10).blocked, /剩余抽数/);
  data.remaining = 10;
  data.ten_blocked = "库存不足";
  assert.equal(ctx.drawCost(data, 10).blocked, "库存不足");
  assert.equal(ctx.drawCost(data, 1).blocked, "");
  data.ten_blocked = "";
  data.pool.ten_price = "99";
  assert.match(ctx.drawCost(data, 10).blocked, /核对价格/);
  data.pool.price = "0.000000000001";
  data.pool.ten_price = "0.000000000010";
  assert.equal(ctx.drawCost(data, 10).after, "99.999999999990");
  data.balance = null;
  assert.equal(ctx.drawCost(data, 1).after, null);
});

const request = {operation_id: "attempt", version: "old", total: "100.00", count: 10};

function receipt(tiers, highlight, guaranteed = false) {
  return {
    id: "order", user_id: "member", ...request, total: String(tiers.length * 10), count: tiers.length, guaranteed, highlight,
    results: tiers.map((tier, i) => ({
      position: i + 1, tier, tier_name: "旧档次" + tier,
      card: {id: "card" + i, benefit: {kind: "GIFT", guga_amount: "20"}},
    })),
  };
}

test("a receipt always highlights the earliest highest card, including ties, a natural tenth or a forced tenth", () => {
  for (const [tiers, highlight, guaranteed] of [
    [[0, 1, 0, 0, 3, 0, 1, 3, 0, 1], 5, false],
    [Array(10).fill(3), 1, false],
    [[0, 0, 2, 0, 1, 1, 1, 1, 0, 3], 10, false],
    [[0, 1, 0, 0, 0, 1, 0, 0, 0, 2], 10, true],
  ]) {
    const order = receipt(tiers, highlight, guaranteed);
    assert(ctx.drawReceiptValid(order, "member", request));
    assert(ctx.drawReceiptValid(order, "member")); // no current pool needed to replay
    assert(!ctx.drawReceiptValid({...order, highlight: highlight === 10 ? 1 : 8}, "member"));
  }
  const single = receipt([3], 1);
  assert(ctx.drawReceiptValid(single, "member"));
  assert(!ctx.drawReceiptValid({...single, guaranteed: true}, "member"));
});

test("an unknown, partial or different operation must not trigger the success animation", () => {
  const order = receipt([0, 1, 0, 0, 3, 0, 1, 3, 0, 1], 5);
  for (const change of [
    {user_id: "other"}, {version: "new"}, {operation_id: "wrong"}, {count: 1}, {total: "100.000000000001"},
    {guaranteed: true}, {results: order.results.slice(1)}, {results: [...order.results].reverse()},
    {results: order.results.map(item => ({...item, card: order.results[0].card}))},
  ]) assert(!ctx.drawReceiptValid({...order, ...change}, "member", request));
  assert(!ctx.drawReceiptValid({}, "member", request));
});
