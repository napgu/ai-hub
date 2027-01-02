"use strict";

// All probabilities are advisory. Money comes from the versioned server quote
// and the only input to the reveal is a completed receipt.
function drawPercent(fraction, places = 6) {
  const percent = fraction * 100;
  if (percent > 0 && percent < 10 ** -places) return "<" + (10 ** -places).toFixed(places) + "%";
  if (percent < 100 && percent > 100 - 10 ** -places) return ">" + (100 - 10 ** -places).toFixed(places) + "%";
  return Number(percent.toFixed(places)) + "%";
}

function drawOdds(pool) {
  const eligible = pool.tiers.slice(pool.guarantee).reduce((sum, tier) => sum + tier.weight, 0);
  const base = eligible / 10000, trigger = (1 - base) ** 9;
  return {
    base, trigger, tenth: trigger + (1 - trigger) * base,
    tiers: pool.tiers.map((tier, index) => ({
      forced: index < pool.guarantee ? 0 : tier.weight / eligible,
      prizes: tier.prizes.map(prize => {
        const within = tier.equal ? 1 / tier.prizes.length : prize.weight / 10000;
        return {within, single: tier.weight * within / 10000};
      }),
    })),
  };
}

function drawCost(offer, count) {
  const {pool, balance, remaining} = offer;
  const total = count === 1 ? pool.price : pool.ten_price;
  const price = decimalUnits(pool.price), cost = decimalUnits(total), funds = decimalUnits(balance);
  let blocked = count === 1 ? offer.single_blocked : offer.ten_blocked;
  if (!pool.version || !(price > 0n) || ![1, 10].includes(count) || cost !== price * BigInt(count) ||
      balance == null || funds == null || !Number.isInteger(remaining)) blocked = "无法核对价格或余额，请刷新奖池。";
  else if (remaining < count) blocked ||= "今日剩余抽数不足";
  else if (cost > funds) blocked ||= "余额不足，还差 " + formatGuga(decimalString(cost - funds));
  return {total, blocked, after: blocked ? null : decimalString(funds - cost)};
}

// Positions start at one. Don't sort by tier: the first card at the highest
// tier is the only card to leave the grid, even when replaying an old order.
function drawReceiptValid(order, actor, request) {
  if (!order?.id || order.user_id !== actor || ![1, 10].includes(order.count) ||
      order.results?.length !== order.count || !Array.isArray(order.results) ||
      !(decimalUnits(order.total) > 0n) || !order.operation_id || !order.version) return false;
  if (request && (order.operation_id !== request.operation_id || order.version !== request.version ||
      order.count !== request.count || decimalUnits(order.total) !== decimalUnits(request.total))) return false;
  const cards = new Set();
  let highest = -1, first = 0;
  for (const [index, result] of order.results.entries()) {
    if (result?.position !== index + 1 || !Number.isInteger(result.tier) || result.tier < 0 ||
        !result.tier_name || !result.card?.id || !Object.hasOwn(cardTitles, result.card.benefit?.kind) ||
        cards.has(result.card.id)) return false;
    cards.add(result.card.id);
    if (result.tier > highest) {
      highest = result.tier;
      first = result.position;
    }
  }
  return first === order.highlight && (!order.guaranteed || (first === 10 && order.count === 10));
}

function drawTone(index) {
  return ["#66ffd9", "#85caff", "#d7a1ff", "#ffd470", "#ff9ab3", "#78edff", "#eac2ff", "#ffad80"][index] || "#ffd470";
}

function createCardDrawUI({personal, benefitRows, facts, hint, note, button, stack, pager}) {
  const path = "/admin/billing/me/card-draw";
  const dialog = () => byId("draw-dialog");
  const entry = () => byId("card-draw");
  let catalogVersion = 0, screen = 0, busy = false, pending, stopAnimation;
  const action = (id, text, run, className = "secondary") => {
    const control = button(text, run, className);
    if (id) control.id = id;
    return control;
  };
  const currentScreen = () => {
    const sameUser = modelSelectionIdentityCurrent(), version = screen;
    return () => sameUser() && personal() && screen === version && dialog().open;
  };
  const line = (className, ...nodes) => element("div", {className}, ...nodes);
  const tag = (name, index) => {
    const node = element("span", {text: name, className: "draw-tag"});
    node.style.setProperty("--tier", drawTone(index));
    return node;
  };
  const historyButton = () => action("draw-history", "抽卡记录", () => history(), "draw-link");
  const modeLabel = count => count === 10 ? "十连抽" : "单抽";
  const threshold = pool => pool.tiers[pool.guarantee].name;
  const guarantee = pool => `至少 1 张为${threshold(pool)}或更高档`;
  const exactTime = value => value ? formatDataTime(value) + "（" + Intl.DateTimeFormat().resolvedOptions().timeZone + "）" : "永久可用";
  const expiry = prize => prize.expiry === "days" ? `中奖起 ${prize.card_valid_days} 天内使用` :
    prize.expiry === "fixed" ? exactTime(prize.card_expires_at) + "前使用" : "永久可用";

  function clearScreen() {
    ++screen;
    stopAnimation?.();
    stopAnimation = null;
    busy = false;
  }

  function close() {
    if (busy) return;
    clearScreen();
    if (dialog().open) dialog().close();
    dialog().replaceChildren();
    entry().querySelector("button:enabled")?.focus({preventScroll: true});
  }

  function showScreen(title, mode, ...content) {
    clearScreen();
    const host = dialog();
    const closeButton = action("draw-close", "", close, "draw-close");
    closeButton.append(lakeIcon("x"));
    closeButton.setAttribute("aria-label", "关闭");
    const heading = element("h2", {text: title, attributes: {tabindex: -1, id: "draw-title"}});
    host.dataset.mode = mode;
    host.replaceChildren(line("draw-header", heading, closeButton), ...content);
    if (!host.open) host.showModal();
    host.scrollTop = 0;
    heading.focus({preventScroll: true});
  }

  function offerPanel(offer) {
    const {pool, balance, remaining} = offer;
    const cost1 = drawCost(offer, 1), cost10 = drawCost(offer, 10);
    function start(count, cost) {
      const control = action(count === 1 ? "draw-single" : "draw-ten", modeLabel(count),
        () => confirm(offer, count), "draw-start");
      control.append(element("span", {text: formatGuga(cost.total)}));
      control.disabled = !!cost.blocked;
      if (cost.blocked) control.title = cost.blocked;
      return control;
    }
    const blocked = cost1.blocked === cost10.blocked ? cost1.blocked :
      [cost1.blocked && "单抽 · " + cost1.blocked, cost10.blocked && "十连 · " + cost10.blocked].filter(Boolean).join("　");
    // A preview is always the same real prize. It never starts a draw.
    const example = pool.tiers[pool.guarantee].prizes[0].benefit;
    const preview = action("draw-preview", "", () => {
      const flipped = preview.getAttribute("aria-pressed") === "true";
      preview.setAttribute("aria-pressed", String(!flipped));
    }, "draw-preview");
    preview.setAttribute("aria-label", "翻转预览 · " + cardTitles[example.kind] + " · " + cardSummary(example));
    preview.setAttribute("aria-pressed", "false");
    preview.append(line("draw-preview-turn", line("draw-preview-back"), cardArtwork(example)),
      element("span", {text: "点击翻转 · 仅预览卡面"}));
    return line("draw-pool",
      line("draw-quota", element("span", {}, lakeIcon("wallet"), " 可用余额　",
        element("strong", {moneyText: formatGuga(balance)})), historyButton()),
      line("draw-banner",
        line("draw-copy", element("span", {text: "当前奖池"}),
          element("h3", {text: pool.name}),
          element("p", {text: "十连" + guarantee(pool) + "。"}),
          line("draw-pair", start(1, cost1), start(10, cost10)),
          element("small", {text: `今日剩余 ${remaining} / ${pool.daily_limit} 抽 · 北京时间 00:00 重置`}),
          blocked && element("p", {className: "draw-blocked", text: blocked})),
        preview));
  }

  function prizeGallery(offer) {
    const {pool} = offer;
    const rates = drawOdds(pool);
    const tiers = pool.tiers.map((tier, i) => tier.prizes.map((prize, j) => {
      const b = prize.benefit;
      return element("article", {className: "draw-sample"},
        cardArtwork(b),
        line("rc-row", tag(tier.name, i), hint("单抽概率 " + drawPercent(rates.tiers[i].prizes[j].single))),
        hint((b.kind === "SUB" ? b.name + " · " : "") + expiry(prize)));
    }));
    return line("draw-gallery",
      line("rc-row", element("h3", {text: "奖品一览"}),
        action("draw-odds", "全部奖品与概率", () => odds(offer), "draw-link")),
      line("draw-samples", ...tiers.flat()));
  }

  async function refresh() {
    if (!personal()) return;
    const sameUser = modelSelectionIdentityCurrent(), version = ++catalogVersion;
    const current = () => sameUser() && personal() && catalogVersion === version;
    const host = entry();
    if (pending) {
      host.hidden = false;
      host.replaceChildren(line("draw-compact", hint("上次抽卡结果尚未核实，请先查询原订单。"),
        action("", "核对原订单", () => uncertain(pending))));
      return;
    }
    try {
      const offer = await api(path, {}, current);
      if (!current()) return;
      host.hidden = false;
      if (offer.pool) host.replaceChildren(offerPanel(offer), prizeGallery(offer));
      else host.replaceChildren(line("draw-compact", hint("当前暂无开放的奖池"), offer.has_history && historyButton()));
    } catch (error) {
      if (!current()) return;
      host.hidden = false;
      host.replaceChildren(line("draw-compact", hint("奖池暂时无法加载。"),
        action("", "重试", refresh), historyButton()));
    }
  }

  function odds(offer, back) {
    const {pool} = offer, rates = drawOdds(pool);
    const tiers = pool.tiers.map((tier, index) => {
      const rate = rates.tiers[index];
      return element("section", {className: "draw-tier"},
        line("draw-tier-title", tag(tier.name, index),
          element("strong", {text: "档次概率 " + drawPercent(tier.weight / 10000)}),
          rate.forced && hint("触发保底时 " + drawPercent(rate.forced))),
        ...tier.prizes.map((prize, i) => {
          const {within, single} = rate.prizes[i], benefit = prize.benefit;
          return line("draw-prize", element("div", {},
            element("strong", {text: cardTitles[benefit.kind] + " · " + cardSummary(benefit)}),
            benefit.kind === "SUB" && hint("适用模型 " + billingModelText(benefit.model_ids)),
            hint(expiry(prize))),
          line("draw-odds", element("span", {text: "档内 " + (tier.equal ? `均分 1/${tier.prizes.length} · ` : "") + drawPercent(within)}),
            element("strong", {text: "单抽 " + drawPercent(single)})));
        }));
    });
    showScreen("全部奖品与概率", "list", stack(
      line("draw-costs", element("strong", {text: pool.name}),
        hint(`单抽 ${formatGuga(pool.price)} · 十连 ${formatGuga(pool.ten_price)}`)),
      note(`每抽得 1 张，可重复。十连${guarantee(pool)}。前 9 张都低于${threshold(pool)}时，第 10 张只在达标档中按原概率比例抽取，档内概率不变。否则照常抽。单抽不累计，保底不跨订单。`),
      line("draw-stats", ...[["常规达标", drawPercent(rates.base)], ["触发保底", drawPercent(rates.trigger, 2)],
        ["十连达标", "100%"]].map(([label, value]) => line("", hint(label), element("strong", {text: value})))),
      hint(`第 10 张综合达标概率约 ${drawPercent(rates.tenth, 2)}。每人每天最多 ${pool.daily_limit} 抽，北京时间 0 时重置。`),
      ...tiers.reverse(),
      hint("先抽档次，再抽档内奖品。单抽概率为两者相乘，页面舍入不影响实际概率。订阅和倍率卡从激活时独立计时。同渠道同模型家族按常规倍率和有效卡中的最低倍率计费。"),
      hint("奖池版本 " + pool.version),
      action("", back ? "返回确认" : "知道了", back || close)));
  }

  function confirm(offer, count) {
    const {pool, balance, remaining} = offer;
    const {blocked, total, after} = drawCost(offer, count);
    if (blocked || pending) return;
    const charge = {version: pool.version, count, total, operation_id: crypto.randomUUID()};
    showScreen("确认" + modeLabel(count), "confirm", stack(
      line("draw-costs", element("strong", {text: pool.name}),
        action("", "全部奖品与概率", () => odds(offer, () => confirm(offer, count)), "text-button")),
      facts([["可用余额", formatGuga(balance)], ["本次消耗", formatGuga(total)], ["扣款后预计余额", formatGuga(after)]]),
      note((count === 10 ? "必得 10 张，" + guarantee(pool) + "。" : "必得 1 张。") + "卡片可能重复，放入卡包后需确认使用才会生效。"),
      line("draw-decision", action("draw-confirm", `确认消耗 ${formatGuga(total)} 抽${count === 10 ? "十" : "一"}次`,
        () => submit(charge), "draw-primary"),
      hint(`今日剩余 ${remaining} 抽，本次使用 ${count} 抽`))));
  }

  function accept(order) {
    pending = null;
    refresh();
    loadBillingDetail(state.user.id, 0).catch(() => notice("卡片已入包，账务信息暂时无法刷新。", "error"));
    reveal(order, true);
  }

  async function submit(charge) {
    if (busy) return;
    const current = currentScreen();
    if (!current()) return;
    busy = true;
    const retry = !!pending;
    const body = JSON.stringify(charge);
    const controls = all("button:enabled", dialog());
    controls.forEach(control => { control.disabled = true; });
    setBusy(byId(retry ? "draw-retry" : "draw-confirm"), true);
    let posted = false, order;
    try {
      order = await sensitiveAction(() => {
        posted = true;
        return api(path, {method: "POST", body, signal: AbortSignal.timeout(30000)}, current);
      }, current);
      if (!current()) return;
      if (!drawReceiptValid(order, state.user.id, charge)) throw new Error("网关未返回完整的抽卡回执。");
    } catch (error) {
      if (!current()) return;
      if (posted && (error.network || !error.status || error.status >= 500 || error.status === 408) ||
          retry && (!posted || error.status === 429)) {
        pending = charge;
        refresh();
        return uncertain(charge, friendlyError(error));
      }
      pending = null;
      refresh();
      return showScreen("请重新核对", "confirm", stack(note(friendlyError(error), true),
        hint("已重新加载奖池，请确认当前价格、余额和奖品后再操作。"), action("", "返回奖池", close)));
    }
    accept(order);
  }

  function uncertain(charge, error = "") {
    showScreen("核对原订单", "confirm", stack(
      error && note(error, true),
      hint("结果尚未确认。请先查单，若没有记录可用原操作号重试。重试会继续原申请，已完成的订单不会重复扣款。"),
      facts([["原申请", modeLabel(charge.count)], ["金额", formatGuga(charge.total)], ["操作号", charge.operation_id]]),
      action("draw-lookup", "查询原订单", async () => {
        if (busy) return;
        const current = currentScreen();
        const control = byId("draw-lookup");
        setBusy(control, true, "查询中…");
        byId("draw-retry").disabled = true;
        try {
          const response = await api(path + "/orders?operation_id=" + encodeURIComponent(charge.operation_id), {}, current);
          if (!current()) return;
          if (!response.orders?.length) return uncertain(charge, "暂未查到订单，请稍后再查或重试原申请。");
          const order = response.orders[0];
          if (!drawReceiptValid(order, state.user.id, charge)) return uncertain(charge, "回执与原申请不符，请联系管理员核对。");
          accept(order);
        } catch (e) {
          if (current()) uncertain(charge, friendlyError(e));
        }
      }, "draw-primary"),
      action("draw-retry", "重试原申请", () => submit(charge))));
  }

  async function history(offset = 0) {
    showScreen("抽卡记录", "list", hint("正在查询…"));
    const current = currentScreen();
    try {
      const data = await api(path + "/orders?limit=12&offset=" + offset, {}, current);
      if (!current()) return;
      if (offset > 0 && offset >= data.total) return history();
      const orders = data.orders || [];
      if (!orders.length) return showScreen("抽卡记录", "list", hint("还没有抽卡记录。"));
      const rows = orders.map(order => {
        if (!drawReceiptValid(order, state.user.id)) throw new Error("未能核对抽卡记录，请刷新后重试。");
        const top = order.results[order.highlight - 1];
        return line("rc-line", element("div", {},
          element("strong", {text: `${order.name} · ${modeLabel(order.count)} · ${formatGuga(order.total)}`}),
          hint(`${formatDataTime(order.created_at)} · ${top.tier_name}${guaranteeText(order)}`),
          hint("奖池版本 " + order.version), hint("订单号 " + order.id)),
        action("", "查看结果", () => reveal(order, false, offset)));
      });
      const pages = pager(offset, data.total, history);
      showScreen("抽卡记录", "list", line("draw-orders", ...rows, pages));
    } catch (error) {
      if (current()) showScreen("抽卡记录", "list", stack(note(friendlyError(error), true), action("", "重试", () => history(offset))));
    }
  }

  function guaranteeText(order) {
    if (order.count === 1) return "";
    return order.guaranteed ? " · 第 10 张触发保底" : " · 未触发保底";
  }

  function wallet() {
    close();
    location.hash = "cards";
  }

  function detail(order, item, offset) {
    const {card, position, tier_name} = item;
    const special = position === order.highlight && order.count === 10;
    showScreen(`第 ${position} 张 · ${tier_name}`, "confirm", stack(cardArtwork(card.benefit),
      facts([["档次", tier_name + (special ? " · 本次最高档展示卡" : "") +
        (order.guaranteed && position === 10 ? " · 保底" : "")],
      ...benefitRows(card.benefit), ["中奖时间", exactTime(order.created_at)],
      ["用卡截止", exactTime(card.expires_at)], ["卡片编号", card.id]]),
      hint("这是抽卡时的记录，当前使用状态请在卡包查看。"),
      line("draw-pair", action("", "返回结果", () => reveal(order, false, offset)), action("", "去我的卡包", wallet, "draw-primary"))));
  }

  function face(card) {
    const b = card.benefit, front = cardArtwork(b);
    if (b.kind === "GIFT" || b.kind === "TOPUP") {
      const value = front.querySelector(".rc-value"), caption = front.querySelector(".rc-caption");
      value.replaceChildren(cardNumber(b.guga_amount), element("small", {text: "Guga"}));
      caption.textContent = card.expires_at ? formatDate(card.expires_at) + " 前使用" : "永久可用";
    }
    return front;
  }

  function reveal(order, animate, offset = null) {
    const top = order.results[order.highlight - 1], ten = order.count === 10;
    const reduced = matchMedia("(prefers-reduced-motion: reduce)");
    const title = ten ? "十连结果" : top.tier_name;
    const caption = ten ? `最高档 ${top.tier_name} · 第 ${order.highlight} 张${guaranteeText(order)}` :
      `${top.tier_name} · ${cardTitles[top.card.benefit.kind]}`;
    const controls = order.results.map(item => {
      const {position, tier_name, tier, card} = item;
      const manual = order.guaranteed && position === 10, lead = order.highlight === position;
      const control = action("", "", () => detail(order, item, offset), "draw-card");
      control.style.setProperty("--tier", drawTone(tier));
      const label = tier_name + (manual ? " · 保底" : "");
      Object.assign(control.dataset, {position, highlight: lead, guaranteed: manual});
      control.setAttribute("aria-label", `第 ${position} 张，${label}，${cardTitles[card.benefit.kind]}，${cardSummary(card.benefit)}，查看详情`);
      control.append(line("draw-frame", line("draw-turn", line("draw-back"), line("draw-front", face(card)))));
      if (ten) control.append(tag(label, tier));
      return control;
    });
    const deck = line("draw-deck", ...controls);
    const sky = element("canvas", {attributes: {"aria-hidden": true}});
    const head = line("draw-crown", element("strong", {text: title}), line("draw-stars", ...order.results.map(item => {
      const dot = element("i");
      dot.style.setProperty("--tier", drawTone(item.tier));
      return dot;
    })));
    const message = line("draw-caption", element("strong"), element("span"));
    const stage = element("div", {className: "draw-stage", attributes: {id: "draw-result"}, dataset: {count: order.count}},
      sky, head, deck, message);
    const actions = line("draw-actions",
      offset != null && action("", "返回记录", () => history(offset), "draw-link"),
      !reduced.matches && action("draw-replay", "重播动画", () => reveal(order, true, offset), "draw-link"),
      action("draw-wallet", "去我的卡包", wallet, "draw-primary"));
    const skip = action("draw-skip", "跳过动画", finish, "draw-link");
    const status = element("div", {className: "draw-sr", attributes: {role: "status", "aria-live": "polite", "aria-atomic": true}});
    showScreen(order.name, "reveal", stage, actions, status);
    const header = dialog().querySelector(".draw-header");
    header.insertBefore(skip, byId("draw-close"));

    function finish() {
      stopAnimation?.();
      stopAnimation = null;
      skip.remove();
      actions.hidden = false;
      sky.remove();
      stage.classList.remove("playing", "lit");
      stage.removeAttribute("aria-hidden");
      deck.inert = false;
      head.firstChild.textContent = title;
      head.style.setProperty("--tier", ten ? drawTone(3) : drawTone(top.tier));
      for (const node of [head, head.lastChild, message, ...controls, ...head.lastChild.children]) node.style.opacity = "";
      for (const card of controls) {
        card.style.zIndex = "";
        const turn = card.querySelector(".draw-turn");
        turn.style.transform = "";
        turn.style.removeProperty("--shine");
        turn.classList.remove("draw-sharp");
        card.lastChild.style.opacity = "";
      }
      message.firstChild.textContent = `${order.count} 张卡已放入「我的卡包」`;
      message.lastChild.textContent = `本次消耗 ${formatGuga(order.total)} · ${caption}`;
      status.textContent = message.firstChild.textContent + "。" + message.lastChild.textContent;
      if (animate) byId("draw-wallet").focus({preventScroll: true});
    }

    if (!animate || reduced.matches) return finish();
    stage.classList.add("playing");
    controls.forEach(control => { control.style.opacity = 0; });
    stage.setAttribute("aria-hidden", "true");
    actions.hidden = true;
    deck.inert = true;
    skip.focus({preventScroll: true});
    reduced.addEventListener("change", finish, {once: true});
    const stop = playDrawScene({order, controls, head, message, sky, stage, finish});
    stopAnimation = () => {
      reduced.removeEventListener("change", finish);
      stop();
    };
  }

  function reset() {
    ++catalogVersion;
    pending = null;
    busy = false;
    if (dialog().open) close();
    entry().hidden = true;
    entry().replaceChildren();
  }

  function bind() {
    byId("draw-refresh").addEventListener("click", refresh);
    dialog().addEventListener("cancel", event => {
      event.preventDefault();
      if (!busy && stopAnimation) byId("draw-skip").click();
      else close();
    });
  }

  return {bind, reset, refresh};
}

// Measure each slot once. The same flight path then fits both the 5×2 desktop
// and 2×5 portrait layouts. Only the transparent sky is rasterized on Canvas.
function playDrawScene({order, controls, head, message, sky, stage, finish}) {
  const surface = sky.getContext("2d");
  const box = stage.getBoundingClientRect();
  const {width, height} = box;
  if (!surface || !width || !height) {
    queueMicrotask(finish);
    return () => {};
  }
  const ten = order.count === 10, portrait = height > width;
  const top = order.results[order.highlight - 1], color = drawTone(top.tier);
  const ties = order.results.filter(item => item.tier === top.tier).map(item => item.position);
  const x0 = width / 2, y0 = height * .486, lake = height * .69;
  const unit = Math.min(width / 1000, height / 570);
  const heroWidth = Math.min(width * (portrait ? .85 : .455), height * .89);
  const slots = controls.map((control, i) => {
    const card = control.querySelector(".draw-turn"), rect = card.getBoundingClientRect();
    const m = ten ? i / 4.5 - 1 : 0;
    return {
      control, card, label: control.lastChild, dot: head.lastChild.children[i],
      x: rect.left + rect.width / 2 - box.left, y: rect.top + rect.height / 2 - box.top,
      w: rect.width, tone: drawTone(order.results[i].tier),
      fanX: x0 + width * .43 * Math.sin(m * 1.1), fanY: y0 - width * .085 + (1 - Math.cos(m * 1.1)) * width * .2,
      m, start: ten ? 2.13 + .18 * i + (i > 4 ? .16 : 0) : 1.53,
    };
  });
  const dpi = Math.min(window.devicePixelRatio || 1, 1.75, 1750 / width);
  sky.width = Math.round(width * dpi);
  sky.height = Math.round(height * dpi);
  const g = surface;
  g.scale(dpi, dpi);
  const ice = "#89dbff", gold = "#ffd58a", tau = 2 * Math.PI;
  const limit = value => Math.max(0, Math.min(1, value));
  const lerp = (start, end, t) => start + (end - start) * t;
  const curve = (a, b, t) => {
    const p = limit((t - a) / (b - a));
    return p * p * (3 - 2 * p);
  };
  const flare = (t, at, length) => Math.exp(-(((t - at) / length) ** 2));
  const {sin, cos, abs, PI} = Math;
  // Stamp the small repeating glows from a local sprite, with no external
  // spritesheet or per-particle gradients in the hot path.
  const lights = new Map();
  function light(x, y, w, h, tint, strength) {
    if (strength < .005 || w < .1 || h < .1) return;
    if (!lights.has(tint)) {
      const sprite = document.createElement("canvas");
      sprite.width = sprite.height = 160;
      const c = sprite.getContext("2d");
      const gradient = c.createRadialGradient(80, 80, 0, 80, 80, 80);
      gradient.addColorStop(0, tint);
      gradient.addColorStop(.23, tint + "99");
      gradient.addColorStop(.53, tint + "33");
      gradient.addColorStop(1, tint + "00");
      c.fillStyle = gradient;
      c.fillRect(0, 0, 160, 160);
      lights.set(tint, sprite);
    }
    g.globalAlpha = limit(strength);
    g.drawImage(lights.get(tint), x - w, y - h, 2 * w, 2 * h);
  }

  function spark(x, y, radius, tint, strength) {
    if (strength < .01) return;
    const r = radius * unit;
    light(x, y, r * 2.4, r * 2.4, tint, strength * .75);
    g.fillStyle = "#fff";
    g.globalAlpha = limit(strength);
    g.beginPath();
    g.moveTo(x, y - r);
    for (const sign of [1, -1]) {
      g.quadraticCurveTo(x + sign, y - sign, x + sign * r, y);
      g.quadraticCurveTo(x + sign, y + sign, x, y + sign * r);
    }
    g.fill();
  }

  function hoop(x, y, rx, ry, angle, tint, alpha, start = 0, end = tau, thick = 1) {
    if (alpha < .005) return;
    g.globalAlpha = limit(alpha);
    g.strokeStyle = tint;
    g.lineWidth = thick * unit;
    g.beginPath();
    g.ellipse(x, y, rx, ry, angle, start, end);
    g.stroke();
  }

  function night(t, zoom) {
    g.clearRect(0, 0, width, height);
    g.globalCompositeOperation = "source-over";
    g.globalAlpha = .45 * curve(1.21, 2.07, t) + .47 * zoom;
    g.fillStyle = "#020721";
    g.fillRect(0, 0, width, height);
    g.globalCompositeOperation = "lighter";
    for (let i = 1; i <= 154; i++) {
      const x = (i * .618 % 1) * width + 10 * cos(.66 * t + i);
      const y = (i * .3571 + 1 - t * (.009 + i % 3 * .007)) % 1 * height;
      const alpha = .52 + .46 * sin(t * 2.4 + i);
      if (i % 5 === 0) spark(x, y, 3 + i % 6, i % 3 ? ice : gold, alpha);
      else {
        g.globalAlpha = alpha;
        g.fillStyle = i % 3 ? ice : gold;
        g.fillRect(x, y, 1.5 * unit, 1.5 * unit);
      }
    }
    const mood = curve(.32, 1.11, t), tone = zoom > .15 ? color : ice;
    const power = mood * (1 - .77 * curve(1.3, 2.1, t)) + .56 * zoom;
    const radius = width * (portrait ? .56 : .32) * (.45 + mood * .55 - .18 * zoom);
    for (let j = 0; j < 5; j++) {
      const r = radius * (1 + j * .041);
      hoop(x0, y0, r, r, 0, tone, power * (j % 2 ? .57 : .31));
      for (let n = 0; n < 6; n++) {
        const angle = t * (.23 + j * .06) * (j % 2 ? 1 : -1) + n * PI / 3;
        hoop(x0, y0, r, r, 0, tone, .69 * power, angle - .19, angle, 1.7);
        spark(x0 + r * cos(angle), y0 + r * sin(angle), j % 2 ? 10 : 6, tone, .97 * power);
      }
    }
    for (const side of [-1, 1]) {
      g.strokeStyle = tone;
      for (let i = 0; i < 14; i++) {
        g.globalAlpha = (.08 + .2 * power) * (i % 5 ? .47 : 1);
        g.lineWidth = unit;
        g.beginPath();
        g.moveTo(x0 + side * width * .56, height * (.43 + .11 * sin(t + i * .1)));
        g.bezierCurveTo(x0 + side * width * .3, height * (.22 + .3 * sin(t * 1.4 + i * .16)),
          x0 + side * width * .39, height * (.93 - i * .014), x0, lake + 28 * sin(t + i * .12));
        g.stroke();
      }
    }
  }

  function water(t) {
    if (t < .36) {
      const y = lake * (t / .36) ** 2;
      light(x0, y - 34, 8 * unit, 120 * unit, ice, .8);
      light(x0, y, 85 * unit, 85 * unit, ice, .65);
      spark(x0, y, 29, ice, 1);
      g.globalAlpha = .86;
      g.fillStyle = "#dffcff";
      g.beginPath();
      g.moveTo(x0, y - 42 * unit);
      for (const s of [1, -1]) g.bezierCurveTo(x0 + 4 * unit * s, y - 24 * unit,
        x0 + 29 * unit * s, y + 13 * unit, x0, y + (s === 1 ? 12 : -42) * unit);
      g.fill();
    }
    light(x0, lake, width * .45, height * .06, ice, flare(t, .39, .13));
    for (let i = 0; i < 8; i++) {
      const a = limit((t - .32 - .14 * i) / 2.4);
      if (a <= 0 || a >= 1) continue;
      const radius = width * .43 * (1 - (1 - a) ** 3), alpha = (1 - a) ** 1.4;
      hoop(x0, lake, radius, radius * .145, 0, ice, .37 * alpha, 0, tau, 8);
      hoop(x0, lake, radius, radius * .145, 0, "#dcf8ff", alpha, 0, tau, 1.5);
      for (let k = 0; k < 4; k++) {
        const phase = k * PI * .5 + t * 2.1 + i * .6;
        spark(x0 + radius * cos(phase), lake + radius * .145 * sin(phase), 9, ice, alpha);
      }
    }
    for (let i = 0; i < 58; i++) {
      const s = t - .34 - i % 6 * .008;
      const y = lake + unit * (650 * s * s - (208 + i * 21 % 283) * s);
      if (s > 0 && y < lake) spark(x0 + width * .38 * s * cos(i * 1.13), y, 4, ice, .86);
    }
  }

  function burst(t, power) {
    light(x0, y0, width * .6, height * .65, color, .31 * power);
    const n = Math.min(top.tier + 1, 5), flash = flare(t, .02, .13);
    light(x0, y0, width * .49, 7 * unit, "#ffffff", .8 * flash);
    for (let i = 0; i < n; i++) {
      const a = (.28 + i * .12) * (i % 2 ? -1 : 1) + .12 * sin(t * 3 + i);
      const r = heroWidth * (.64 + .047 * i), ry = r * .27;
      hoop(x0, y0, r, ry, a, color, .38 * power);
      for (let k = 0; k <= 1; k++) {
        const phase = t * (3.8 + .26 * i) + .54 * i * PI + k * PI;
        for (let j = 0; j < 8; j++) {
          hoop(x0, y0, r, ry, a, color, power * (1 - j / 8), phase - .145 * (j + 1), phase - .145 * j, 1 + (8 - j) * .23);
        }
        const u = r * cos(phase), v = ry * sin(phase);
        spark(x0 + u * cos(a) - v * sin(a), y0 + u * sin(a) + v * cos(a), 20, color, power);
      }
    }
    if (t < -.07) return;
    const wave = limit((t + .07) / .99), radius = heroWidth * (.3 + .9 * (1 - (1 - wave) ** 3));
    hoop(x0, y0, radius, radius * .8, 0, color, (1 - wave) * .75, 0, tau, 2);
    for (let i = 0; i < 50 + 19 * n; i++) {
      const a = i * 2.4, delay = t + .07 - i % 9 * .017;
      if (delay < 0) continue;
      const d = 1 - (1 - limit(delay / (1.2 + i % 11 * .074))) ** 3;
      const reach = heroWidth * (.47 + .66 * (i * .356 % 1));
      const x = x0 + cos(a) * d * reach + unit * sin(i + t * 3) * 21;
      const y = y0 + (sin(a) * .62 - .17) * d * reach + delay * delay * 75 * unit;
      const glow = power * (.72 + .25 * sin(i + t * 6));
      if (i % 4 === 0 && top.tier >= 2) {
        g.globalAlpha = glow;
        g.fillStyle = "#ffa6c9";
        g.beginPath();
        g.ellipse(x, y, 3.1 * unit, 8 * unit * abs(cos(i + t * 4)), i + t * 2.9, 0, tau);
        g.fill();
      } else spark(x, y, 3 + i % 9, color, glow);
      if (wave < 1) {
        g.globalAlpha = .46 * (1 - wave);
        g.strokeStyle = color;
        g.lineWidth = unit;
        g.beginPath();
        g.moveTo(x, y);
        g.lineTo(lerp(x, x0, .27 * (1 - wave)), lerp(y, y0, .27 * (1 - wave)));
        g.stroke();
      }
    }
  }

  function flight(slot, index, t, zoom) {
    const {control, card, dot, label, m, tone, w, x, y} = slot;
    const appear = curve(.36 + abs(m) * .15, .68 + abs(m) * .15, t);
    const fan = 1 - (1 - limit((t - .42 - abs(m) * .12) / .81)) ** 3;
    const land = ten ? curve(1.26 + index * .022, 1.92 + index * .022, t) : curve(.72, 1.4, t);
    const p = t - slot.start, turn = curve(0, ten ? .42 : .65, p);
    const focused = order.highlight === index + 1, a = ten && focused ? zoom : 0, tilt = sin(PI * a);
    let cx = lerp(lerp(x0, slot.fanX, fan), x, land);
    let cy = lerp(lerp(lake, slot.fanY, appear) - sin(fan * PI) * 30 * unit, y, land) - sin(PI * land) * 42 * unit;
    if (ten && fan > 0 && fan < 1) {
      const tint = index % 2 ? gold : ice;
      g.strokeStyle = tint;
      g.globalAlpha = sin(fan * PI);
      g.lineWidth = 2 * unit;
      g.beginPath();
      g.moveTo(x0, lake);
      g.quadraticCurveTo(cx + 71 * m * unit, cy - 119 * unit, cx, cy);
      g.stroke();
      spark(cx, cy - 48 * unit, 24, tint, 1);
    }
    cx = lerp(cx, x0, a) - tilt * 35 * unit;
    cy = lerp(cy, y0, a) - tilt * (y > y0 ? 74 : 40) * unit;
    const unfold = flare(p, ten ? .3 : .5, .12);
    const scale = lerp(lerp(lerp(.58, ten && portrait ? .66 : 1.21, fan), 1, land), heroWidth / w, a) *
      (1 + .086 * unfold + a * .066 * flare(t, 5.62, .145));
    const roll = m * 39 * fan * (1 - land) + sin(tau * turn) * 2.4 + tilt * 8 * (y > y0 ? 1 : -1);
    const yaw = -m * 27 * (1 - land) + (turn - 1) * 180 + tilt * (t < 7 ? 27 : -27);
    const pitch = (1 - appear) * 66 - 9 * (1 - land) * appear + sin(PI * turn) * 8 + tilt * 9;
    control.style.opacity = appear * (focused ? 1 : 1 - .9 * zoom);
    control.style.zIndex = a > 0 ? "3" : String(land < 1 ? 12 - Math.round(10 * abs(m)) : 1);
    // Rasterize the flying card at full size, not as an enlarged thumbnail.
    card.classList.toggle("draw-sharp", a > 0);
    card.style.transform = `translate3d(${cx-x}px,${cy-y}px,0) perspective(${Math.max(480, width)}px) ` +
      `rotateZ(${roll}deg) rotateX(${pitch}deg) rotateY(${yaw}deg) scale(${scale / (a > 0 ? 3 : 1)})`;
    const shine = a > 0 ? curve(5.33, 6.13, t) : turn;
    card.style.setProperty("--shine", (shine * 150 - 30) + "%");
    if (ten) label.style.opacity = curve(.32, .52, p) * (1 - a);
    dot.style.opacity = .21 + .79 * curve(.13, .33, p);
    if (p >= 0 && p < .97) {
      const flash = flare(p, ten ? .225 : .335, .085);
      light(cx, cy, w * .85, w * .4, tone, .7 * flash);
      light(cx, cy, w * .2, w * .6, "#ffffff", flash);
      const open = curve(.17, .84, p);
      hoop(cx, cy, w * (.36 + open * .55), w * (.23 + open * .42), 0, tone, .7 * (1 - open));
      for (let j = 0; j < 21; j++) {
        const d = (.3 + .56 * open) * w * (.8 + j % 4 * .1), angle = j * tau / 21;
        spark(cx + d * cos(angle), cy + .64 * d * sin(angle), 8, tone, (1 - open) * turn);
      }
    }
    if (turn === 1) {
      spark(cx + .47 * sin(index + t * 2) * w * scale, cy - .284 * w * scale, 14, tone, .75 * (focused ? 1 : 1 - zoom));
      if (focused && t > 4.33) {
        for (const s of [-1, 1]) spark(cx + s * w * scale * .48, cy + s * w * scale * .28, 21, tone, .98);
      }
    }
  }

  let handle, start, phase = "";
  function tick(now) {
    start ??= now;
    const time = (now - start) / 1000;
    if (time >= (ten ? 7.81 : 3.84 + .21 * Math.min(top.tier, 4))) return finish();
    const zoom = ten ? curve(4.9, 5.65, time) * (1 - curve(7.06, 7.81, time)) : curve(1.6, 1.95, time);
    night(time, zoom);
    if (time < 3.8) water(time);
    if (zoom > 0) burst(time - (ten ? 5.6 : 1.93), zoom);
    for (const [i, slot] of slots.entries()) flight(slot, i, time, zoom);
    const next = zoom >= .52 ? "focus" : ten && time >= 4.33 ? "highest" : "open";
    if (phase !== next) {
      phase = next;
      stage.classList.toggle("lit", ten && time >= 4.33);
      const showTier = phase === "focus";
      const showWinner = showTier || phase === "highest";
      head.firstChild.textContent = showTier ? top.tier_name : ten ? "十连抽" : "单抽";
      head.style.setProperty("--tier", showTier ? color : gold);
      message.firstChild.textContent = showWinner ? (ten ? "本次最高档 · 第 " + order.highlight + " 张" : cardTitles[top.card.benefit.kind]) :
        ten ? "每组十连至少有 1 张达到保底档" : "";
      message.lastChild.textContent = !showWinner ? "" : !ten ? "已放入「我的卡包」" :
        order.guaranteed ? "前 9 张均未达标，第 10 张触发保底" :
        ties.length > 1 ? `第 ${ties.join("、")} 张同为${top.tier_name}，展示先抽到的第 ${order.highlight} 张` : "本次未触发保底";
    }
    head.lastChild.style.opacity = ten ? curve(1.3, 2, time) * (1 - zoom) : 0;
    const fade = 1 - sin(PI * zoom);
    head.style.opacity = fade;
    message.style.opacity = fade * (ten ? 1 - flare(time, 4.33, .075) : zoom);
    handle = requestAnimationFrame(tick);
  }
  handle = requestAnimationFrame(tick);
  const resized = () => finish();
  window.addEventListener("resize", resized, {once: true});
  return () => {
    cancelAnimationFrame(handle);
    window.removeEventListener("resize", resized);
  };
}
