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

function subscriptionCard(plan, storefront = false) {
  const level = plan.cover_level;
  const quote = subscriptionQuote(plan);
  const savings = subscriptionSavings(plan, quote);
  const custom = Boolean(plan.amount_tiers?.length);
  const period = billingPeriodDays(plan);
  const price = custom ? "自选咕嘎币金额" : formatGuga(quote?.unit);
  const sold = planSoldOut(plan);
  const amount = element("span", {className: "art-price", moneyText: price},
    element("small", {text: period ? ` / ${period} 天` : " / 期"}));
  const art = element(storefront ? "div" : "article", {className: "subscription-art-card"},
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
      storefront ? null : amount,
      element("div", {className: "art-benefits"},
        element("span", {text: custom ? "每期额度按金额分档（USD）" : `每期额度 ${formatUSD(plan.allowance_usd)}`}),
        sold ? element("strong", {text: "已售罄"}) : null)));
  if (!storefront) return art;
  const models = billingPlanModelText(plan);
  return element("article", {className: "offer-tile"}, art,
    element("div", {className: "offer-body"}, amount,
      element("span", {className: "offer-models", text: models, attributes: {title: models}}),
      element("div", {className: "offer-action"})));
}

function subscriptionPurchaseButton(plan, className, label = "立即购买") {
  const sold = planSoldOut(plan);
  const action = element("button", {type: "button", className,
    dataset: sold ? {} : {billingBuy: plan.id}, text: sold ? "已售罄" : label,
    attributes: {"aria-label": sold ? "已售罄" : `${label} ${plan.name}`}});
  action.disabled = sold || !billingSourceReady() || Boolean(billingPlanOperation) || billingPlansLoading;
  if (!sold) action.addEventListener("click", () => openBillingPurchase(plan, "purchase"));
  return action;
}

function galleryDetails(plan) {
  const quote = subscriptionQuote(plan);
  const savings = subscriptionSavings(plan, quote);
  const custom = Boolean(plan.amount_tiers?.length);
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
  return element("div", {className: "offer-sheet"},
    element("h3", {className: "offer-title", text: plan.name}),
    heading,
    quote?.discount ? element("div", {className: "offer-saving",
      moneyText: `官方 ${discountZheText(quote.discount.ratio)} · 每期立省 ${formatGuga(quote.saving)}`}) : null,
    savings ? element("small", {className: "offer-comparison",
      text: `比参考价省 ${savings.reference}（7:1）` + (savings.wallet ? ` · 比余额直付省 ${savings.wallet}（1:1）` : "") +
        "。按 1× 渠道用满额度估算。"}) : null,
    plan.description ? element("p", {className: "offer-description", text: plan.description}) : null,
    facts,
    custom ? element("p", {moneyText: billingAmountTierText(plan)}) : null,
    custom && activeOfficialDiscount() && billingPlanOfficial(plan) ?
      element("p", {text: `官方 ${discountZheText(activeOfficialDiscount().ratio)}，按折前金额计算额度。`}) : null,
    billingPlanCoverage(plan),
    element("small", {className: "offer-terms", text: "从咕嘎币余额扣款。每份订阅独立生效，额度仅限适用模型，当期未用完的额度不结转。"}));
}

// Only the current window has purchase controls. Adjacent illustrations
// remain ready to slide into view as the user swipes through the catalog.
function renderSubscriptionGallery(host, plans) {
  host.replaceChildren();
  if (!plans.length) return;
  const count = plans.length;
  let index = Math.max(0, plans.findIndex(plan => plan.id === host.dataset.selectedOffer));
  const gallery = element("section", {className: "offer-gallery", attributes: {
    "aria-label": "官方订阅", "aria-roledescription": "轮播", tabindex: count > 1 ? 0 : null,
  }});
  const stage = element("div", {className: "offer-stage"});
  const track = element("div", {className: "offer-track"});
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
    if (count === 2) delta = Math.max(index - 1, Math.min(index, delta));
    for (const card of nodes.values()) {
      const slot = Number(card.dataset.slot) + delta;
      card.style.transform = `translate3d(calc(${slot * 105}% + var(--align)),0,0)`;
    }
  }

  function select(next) {
    let step = wrap(next - index);
    if (step > count / 2) step -= count;
    index = wrap(next);
    cursor = count <= 2 ? index : cursor + step;
    const plan = plans[index];
    host.dataset.selectedOffer = plan.id;
    // On wide screens preserve the published order, including the first
    // and last offers. Narrow screens center the selection instead.
    const start = Math.max(0, Math.min(index - 1, count - 3));
    const size = Math.min(count, 3);
    track.style.setProperty("--desktop-align", `${(index - start - (size - 1) / 2) * 105}%`);
    const first = count <= 2 ? 0 : cursor - edge;
    const last = count <= 2 ? count - 1 : cursor + edge;
    let previous = null;
    for (let key = first; key <= last; key++) {
      const i = wrap(key);
      let card = nodes.get(key);
      if (!card) {
        card = subscriptionCard(plans[i], true);
        card.dataset.index = String(i);
        nodes.set(key, card);
        // New cards can enter from either edge. Keep tab order left to right.
        track.insertBefore(card, previous ? previous.nextSibling : track.firstChild);
      }
      previous = card;
      const slot = key - cursor;
      card.dataset.slot = String(slot);
      const visible = index + slot >= start && index + slot < start + size;
      card.classList.toggle("in-window", visible);
      card.inert = !visible;
      const action = card.querySelector(".offer-action");
      if (visible) {
        action.replaceChildren(subscriptionPurchaseButton(plans[i], slot ? "offer-side-buy" : "offer-buy", "查看并购买"));
      } else action.replaceChildren();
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
    const controls = element("div", {className: "offer-controls"});
    for (const [step, label] of [[-1, "上一款"], [1, "下一款"]]) {
      const arrow = element("button", {type: "button", className: "offer-arrow", dataset: {step}, attributes: {"aria-label": label}});
      arrow.addEventListener("click", () => select(index + step));
      controls.append(arrow);
      if (step === -1) controls.append(position);
    }
    if (count <= 9) plans.forEach((plan, i) => {
      const dot = element("button", {type: "button", dataset: {index: i}, attributes: {"aria-label": `选择${plan.name}`}});
      dot.addEventListener("click", () => select(i));
      position.append(dot);
    });
    gallery.append(controls);
    gallery.addEventListener("keydown", event => {
      if (event.altKey || event.metaKey || event.ctrlKey) return;
      const keys = {ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: count - 1};
      if (!Object.hasOwn(keys, event.key)) return;
      event.preventDefault();
      if (track.contains(event.target)) gallery.focus({preventScroll: true});
      select(keys[event.key]);
    });
    track.addEventListener("pointerdown", event => {
      if (!event.isPrimary || event.button !== 0 || event.target.closest("button")) return;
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

// Keep the selected card in view on first opening, then preserve explicit
// choices by ID, including the third desktop slot during a mobile resize.
function renderOfferComparison(host, plans) {
  const count = Math.min(plans.length, navigationMedia?.matches ? 2 : 3);
  const byID = new Map(plans.map(plan => [plan.id, plan]));
  if (!comparedOfferIDs.length) {
    const anchor = plans.findIndex(plan => plan.id === host.dataset.selectedOffer);
    const start = Math.max(0, Math.min(anchor - 1, plans.length - count));
    comparedOfferIDs = plans.slice(start, start + count).map(plan => plan.id);
  }
  comparedOfferIDs = comparedOfferIDs.filter(id => byID.has(id));
  for (const id of byID.keys()) {
    if (comparedOfferIDs.length >= 3) break;
    if (!comparedOfferIDs.includes(id)) comparedOfferIDs.push(id);
  }
  const offers = comparedOfferIDs.slice(0, count).map(id => {
    const plan = byID.get(id);
    const quote = subscriptionQuote(plan);
    return {plan, quote, savings: subscriptionSavings(plan, quote)};
  });
  const table = element("table", {className: "offer-compare-table", attributes: {"aria-label": "官方订阅每期对比"}});
  const header = element("tr", {}, element("th", {text: "每期对比", attributes: {scope: "col"}}));
  const selectors = offers.map(({plan}, index) => {
    const select = element("select", {attributes: {"aria-label": `第 ${index + 1} 款套餐`}},
      ...plans.map(item => element("option", {text: item.name, attributes: {value: item.id}})));
    select.value = plan.id;
    select.addEventListener("change", () => {
      const previous = comparedOfferIDs.indexOf(select.value);
      if (previous >= 0) comparedOfferIDs[previous] = plan.id;
      comparedOfferIDs[index] = select.value;
      renderBillingPlans();
    });
    header.append(element("th", {attributes: {scope: "col"}},
      element("img", {attributes: {src: subscriptionArt(plan.cover_level), alt: ""}}), select));
    return select;
  });
  const body = element("tbody");
  table.append(element("thead", {}, header), body);
  function row(label, content, className = "") {
    body.append(element("tr", {className}, element("th", {text: label, attributes: {scope: "row"}}),
      ...offers.map(offer => element("td", {}, content(offer)))));
  }
  const value = text => element("span", {text});
  row("钱包实付", ({plan, quote}) => {
    const discount = quote?.discount || (billingPlanOfficial(plan) && activeOfficialDiscount());
    return element("div", {},
      element("strong", {moneyText: quote ? formatGuga(quote.unit) : "自选金额"}),
      discount ? element("small", {text: `官方 ${discountZheText(discount.ratio)} `},
        quote ? element("del", {moneyText: formatGuga(quote.list)}) : null) : null);
  }, "offer-compare-price");
  row("API 额度", ({plan, quote}) => quote ? element("strong", {text: formatUSD(plan.allowance_usd)})
    : element("details", {}, element("summary", {text: "按金额分档"}), element("small", {moneyText: billingAmountTierText(plan)})));
  row("每期时长", ({plan}) => value(`${billingPeriodDays(plan)} 天`));
  row("适用模型", ({plan}) => value(billingPlanModelText(plan)));
  row("购买条件", ({plan}) => element("div", {},
    value(billingPlanSinglePeriod(plan) ? "每份 1 期" : `${plan.min_period_count || 1} 期起购`),
    element("small", {text: planPurchaseLimitText(plan) || "不限购"})));
  if (offers.some(offer => offer.savings)) {
    row("比参考价省（7:1）", ({savings}) => value(savings?.reference || "—"));
    row("比余额直付省（1:1）", ({savings}) => value(savings?.wallet || "—"));
  }
  row("选购", ({plan}) => element("div", {}, element("span", {text: plan.name}),
    subscriptionPurchaseButton(plan, "offer-compare-buy")), "offer-compare-actions");

  const focus = Array.from(host.querySelectorAll("select")).indexOf(document.activeElement);
  host.replaceChildren(element("div", {className: "offer-compare"}, table,
    element("small", {className: "offer-compare-terms",
      text: "实付与额度均按每份每期展示，剩余额度不结转。节省比例按 1× 渠道用满额度估算，7:1 仅供参考。"})));
  if (focus >= 0) selectors[Math.min(focus, count - 1)].focus({preventScroll: true});
}
