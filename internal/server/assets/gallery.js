"use strict";

function subscriptionArt(level) {
  return Number.isInteger(level) && level >= 1 && level <= 6 ? `/static/covers/${level}.webp` : "";
}

function subscriptionQuote(plan) {
  if (plan.amount_tiers?.length || !(decimalUnits(plan.price_usd) > 0n)) return null;
  try { return billingPlanQuote(plan, activeOfficialDiscount()); }
  catch (_) { return null; } // Invalid discounts must not hide other offers.
}

// Display only. At 1×, paying directly uses one Guga per USD of usage.
// The 7:1 reference is independent of both wallet debits and recharge rates.
function subscriptionSavings(plan, quote) {
  const paid = decimalUnits(quote?.unit);
  const allowance = decimalUnits(plan.allowance_usd);
  if (!(paid > 0n && allowance > 0n) || planSoldOut(plan)) return null;
  function percent(baseline) {
    if (paid >= baseline) return null;
    const rounded = ((baseline - paid) * 100n + baseline / 2n) / baseline;
    return rounded === 100n ? ">99%" : rounded === 0n ? "<1%" : `${rounded}%`;
  }
  const reference = percent(allowance * 7n);
  return reference ? {reference, wallet: percent(allowance)} : null;
}

function subscriptionCard(plan) {
  const level = plan.cover_level;
  const quote = subscriptionQuote(plan);
  const savings = subscriptionSavings(plan, quote);
  const custom = Boolean(plan.amount_tiers?.length);
  const period = billingPeriodDays(plan);
  const price = custom ? "自选咕嘎币金额" : formatGuga(quote?.unit);
  const sold = planSoldOut(plan);
  return element("article", {className: "subscription-art-card"},
    element("img", {attributes: {src: subscriptionArt(level), draggable: "false", alt: ""}}),
    quote?.discount && !sold ? element("span", {className: "art-discount",
      text: `官方 ${discountZheText(quote.discount.ratio)}`}) : null,
    savings ? element("div", {className: "art-saving"},
      element("span", {text: "省"}),
      element("strong", {text: savings.reference}),
      savings.wallet ? element("small", {text: "相比不买套餐更省 "},
        element("b", {text: savings.wallet})) : null) : null,
    element("div", {className: "art-inscription"},
      element("span", {className: "art-volume", text: `卷 0${level}   /   ${planCoverNames[level]}`}),
      element("strong", {className: "art-name", text: plan.name || "官方订阅"}),
      element("span", {className: "art-price", moneyText: price},
        element("small", {text: period ? ` / ${period} 天` : " / 期"})),
      element("div", {className: "art-benefits"},
        element("span", {text: custom ? "每期额度按金额分档（USD）" : `每期额度 ${formatUSD(plan.allowance_usd)}`}),
        sold ? element("strong", {text: "已售罄"}) : null)));
}

function galleryDetails(plan) {
  const quote = subscriptionQuote(plan);
  const savings = subscriptionSavings(plan, quote);
  const custom = Boolean(plan.amount_tiers?.length);
  const sold = planSoldOut(plan);
  const limit = planPurchaseLimitText(plan);
  const heading = element("div", {className: "offer-price"},
    element("strong", {moneyText: custom ? "自选咕嘎币金额" : formatGuga(quote?.unit)}),
    element("small", {text: ` / ${billingPeriodDays(plan)} 天`}),
    quote?.discount ? element("del", {moneyText: formatGuga(quote.list)}) : null);
  const facts = element("dl", {className: "offer-facts"});
  function row(label, value) {
    facts.append(element("div", {}, element("dt", {text: label}), element("dd", {text: value})));
  }
  if (!custom) row("每期可用额度", formatUSD(plan.allowance_usd));
  row("购买周期", billingPlanSinglePeriod(plan) ? "每份 1 期" : `${plan.min_period_count || 1} 期起购，单次最多 99 期`);
  if (limit) row("限购", limit);
  const action = element("button", {type: "button", className: "offer-buy",
    dataset: sold ? {} : {billingBuy: plan.id}, text: sold ? "已售罄" : "立即购买",
    attributes: {"aria-label": sold ? "已售罄" : `立即购买 ${plan.name}`}});
  action.disabled = sold || !billingSourceReady() || Boolean(billingPlanOperation) || billingPlansLoading;
  if (!sold) action.addEventListener("click", () => openBillingPurchase(plan, "purchase"));
  return element("div", {className: "offer-sheet"},
    element("h3", {className: "offer-title", text: plan.name}),
    heading,
    quote?.discount ? element("div", {className: "offer-saving",
      moneyText: `官方 ${discountZheText(quote.discount.ratio)} · 每期立省 ${formatGuga(quote.saving)}`}) : null,
    savings ? element("small", {className: "offer-comparison",
      text: "按 1× 渠道用满额度估算。参考价按 7:1，余额直付按 1:1。"},
      element("span", {className: "sr-only", text: `比参考价省 ${savings.reference}。` +
        (savings.wallet ? `相比不买套餐更省 ${savings.wallet}。` : "")})) : null,
    plan.description ? element("p", {className: "offer-description", text: plan.description}) : null,
    facts,
    custom ? element("p", {moneyText: billingAmountTierText(plan)}) : null,
    custom && activeOfficialDiscount() && billingPlanOfficial(plan) ?
      element("p", {text: `官方 ${discountZheText(activeOfficialDiscount().ratio)}，按折前金额计算额度。`}) : null,
    billingPlanCoverage(plan),
    action,
    element("small", {className: "offer-terms", text: "从咕嘎币余额扣款。每份订阅独立生效，额度仅限适用模型，当期未用完的额度不结转。"}));
}

// Rotate a small window of real cards. No cloned buttons, timers or global
// input listeners. Moving a pointer interpolates depth, angle and translation
// together; releasing lets CSS settle them onto the nearest slot.
function renderSubscriptionGallery(host, plans) {
  host.replaceChildren();
  if (!plans.length) return;
  const count = plans.length;
  let index = Math.max(0, plans.findIndex(plan => plan.id === host.dataset.selectedOffer));
  const gallery = element("section", {className: "offer-gallery", attributes: {
    "aria-label": "官方订阅", "aria-roledescription": "轮播", tabindex: count > 1 ? 0 : null,
  }});
  const stage = element("div", {className: "offer-stage"});
  const track = element("div", {className: "offer-track" + (count === 2 ? " offer-pair" : "")});
  const position = element("div", {className: "offer-position"});
  const live = element("span", {className: "sr-only", attributes: {"aria-live": "polite", "aria-atomic": "true"}});
  const details = element("div", {className: "offer-details"});
  const nodes = new Map();
  const wrap = i => ((i % count) + count) % count;
  // Slots past the visible edge are ready to slide in on wraparound. For a
  // short catalog they may share an illustration with the opposite edge.
  const edge = count < 5 ? 2 : 3;
  let cursor = index;
  let pointer = null;

  function place(delta = 0) {
    if (count === 2) {
      delta = Math.max(index - 1, Math.min(index, delta));
      track.style.setProperty("--pair-offset", `${(index - delta - .5) * 84}%`);
    }
    for (const card of nodes.values()) {
      const slot = Number(card.dataset.slot) + delta;
      const distance = Math.abs(slot);
      const x = Math.sign(slot) * (Math.min(1, distance) * 90 + Math.max(0, distance - 1) * 77);
      const angle = -Math.sign(slot) * Math.min(1, distance) * 26;
      card.style.transform = `translate3d(${x}%,0,0) perspective(1050px) rotateY(${angle}deg) scale(${1 - Math.min(2.5, distance) * .135})`;
      card.style.zIndex = String(100 - Math.round(distance * 25));
      card.style.opacity = String(Math.max(0, Math.min(1, edge - distance)));
      card.style.pointerEvents = distance >= edge ? "none" : "";
    }
  }

  function select(next) {
    let step = wrap(next - index);
    if (step > count / 2) step -= count;
    index = wrap(next);
    cursor = count <= 2 ? index : cursor + step;
    const plan = plans[index];
    host.dataset.selectedOffer = plan.id;
    const first = count <= 2 ? 0 : cursor - edge;
    const last = count <= 2 ? count - 1 : cursor + edge;
    for (let key = first; key <= last; key++) {
      const i = wrap(key);
      let card = nodes.get(key);
      if (!card) {
        card = subscriptionCard(plans[i]);
        card.dataset.index = String(i);
        card.setAttribute("aria-hidden", "true");
        nodes.set(key, card);
        track.append(card);
      }
      card.dataset.slot = String(key - cursor);
    }
    for (const [i, node] of nodes) if (i < first || i > last) {
      node.remove();
      nodes.delete(i);
    }
    place();
    for (const dot of position.children) dot.setAttribute("aria-current", String(Number(dot.dataset.index) === index));
    if (count > 9) position.textContent = `${index + 1} / ${count}`;
    details.replaceChildren(galleryDetails(plan));
    live.textContent = `第 ${index + 1} 项，共 ${count} 项，${plan.name}，${details.querySelector(".offer-price").textContent}`;
  }

  stage.append(track);
  gallery.append(stage);
  if (count > 1) {
    for (const [step, label] of [[-1, "上一款"], [1, "下一款"]]) {
      const arrow = element("button", {type: "button", className: "offer-arrow", dataset: {step}, attributes: {"aria-label": label}});
      arrow.addEventListener("click", () => select(index + step));
      stage.append(arrow);
    }
    if (count <= 9) plans.forEach((plan, i) => {
      const dot = element("button", {type: "button", dataset: {index: i}, attributes: {"aria-label": `选择${plan.name}`}});
      dot.addEventListener("click", () => select(i));
      position.append(dot);
    });
    gallery.append(position);
    gallery.addEventListener("keydown", event => {
      if (event.altKey || event.metaKey || event.ctrlKey) return;
      const keys = {ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: count - 1};
      if (!Object.hasOwn(keys, event.key)) return;
      event.preventDefault();
      select(keys[event.key]);
    });
    track.addEventListener("pointerdown", event => {
      if (!event.isPrimary || event.button !== 0) return;
      const card = event.target.closest("[data-index]");
      pointer = {id: event.pointerId, x: event.clientX, target: card ? Number(card.dataset.index) : index};
      track.setPointerCapture(event.pointerId);
      track.classList.add("dragging");
    });
    track.addEventListener("pointermove", event => {
      if (pointer?.id !== event.pointerId) return;
      const fraction = (event.clientX - pointer.x) / track.offsetWidth;
      place(Math.max(-1, Math.min(1, fraction)));
    });
    track.addEventListener("pointerup", event => {
      if (pointer?.id !== event.pointerId) return;
      const dx = event.clientX - pointer.x;
      let next = Math.abs(dx) > Math.min(54, track.offsetWidth * .15) ? index - Math.sign(dx) : pointer.target;
      if (count === 2) next = Math.max(0, Math.min(1, next));
      pointer = null;
      track.classList.remove("dragging");
      if (next !== index) select(next);
      else place();
    });
    track.addEventListener("lostpointercapture", () => {
      pointer = null;
      track.classList.remove("dragging");
      place();
    });
  }
  gallery.append(live);
  host.append(gallery, details);
  select(index);
}
