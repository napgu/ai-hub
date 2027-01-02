"use strict";

// The card face is shared by the wallet, batch draft, confirmation and receipt.
// Keep monetary values as strings through formatting, aggregation and export.
const cardTitles = {GIFT: "余额赠送卡", TOPUP: "余额充值卡", SUB: "订阅卡", RATE: "渠道倍率卡"};
const cardFamilyNames = {gpt: "GPT", gemini: "Gemini", claude: "Claude"};
const cardItemLabels = {
  pending: "待确认", failed: "发放失败", unclaimed: "未领取", revoked: "已撤销", code_expired: "码已过期",
  available: "待使用", used: "已使用", expired: "卡已过期",
};

function cardNumber(value) {
  return value ? String(value).replace(/(\.\d*?)0+$/, "$1").replace(/\.$/, "") : "—";
}

function cardRateLines(rates) {
  return Object.entries(rates || {}).map(([key, rate]) => `${cardFamilyNames[key]} ${cardNumber(rate)}×`).join("、");
}

function cardSummary(b) {
  if (b.kind === "SUB") return `${b.name} · 每 ${b.period_days} 天 ${formatUSD(b.allowance_usd)} · ${b.period_count ? b.period_count + " 期" : "无限期"}`;
  if (b.kind === "RATE") return `${b.channel_name} · ${cardRateLines(b.rates)} · ${b.duration_days} 天`;
  return formatGuga(b.guga_amount);
}

function cardArtwork(b) {
  const icons = {GIFT: "card-GIFT", TOPUP: "wallet", SUB: "layers", RATE: "card-RATE"};
  let value, unit, caption, amount;
  if (b.kind === "SUB") {
    value = formatUSD(b.allowance_usd);
    const prefix = currencyPrefix("USD");
    if (value.startsWith(prefix)) {
      // Keep the exact amount and allow long values to wrap at thousands separators.
      const groups = value.slice(prefix.length).split(",");
      amount = [element("span", {className: "rc-currency", text: prefix}),
        ...groups.flatMap((group, i) => i ? [",", element("wbr"), group] : [group])];
    }
    caption = `每期 ${b.period_days || "—"} 天 · ${b.period_count ? "共 " + b.period_count + " 期" : "无限期"}`;
  } else if (b.kind === "RATE") {
    const rates = new Set(Object.values(b.rates || {}).map(cardNumber));
    value = rates.size > 1 ? "分家族倍率" : rates.size ? [...rates][0] + "×" : "—";
    const families = Object.keys(b.rates || {}).map(key => cardFamilyNames[key]);
    const name = b.channel_name || "选择渠道";
    caption = `${[...name].length > 8 ? [...name].slice(0, 7).join("") + "…" : name} · ${families.length > 1 ? families.length + " 个家族" : families[0] || "选择家族"} · ${b.duration_days || "—"} 天`;
  } else {
    value = b.guga_amount && decimalUnits(b.guga_amount) != null ? formatGuga(b.guga_amount).replace(currencyPrefix("Guga"), "") : "—";
    unit = "Guga";
    caption = b.kind === "GIFT" ? "直接存入账户余额" : "已核实充值金额";
  }
  const width = String(value).length + (unit ? 3 : 0);
  const size = width > 12 ? "long" : width > 9 || value === "分家族倍率" ? "medium" : "normal";
  return element("div", {className: "rc-face rc-" + b.kind},
    element("div", {className: "rc-copy"},
      element("div", {className: "rc-type"}, lakeIcon(icons[b.kind]), cardTitles[b.kind]),
      element("div", {},
        b.kind === "SUB" && element("div", {className: "rc-allowance-label", text: "每期额度"}),
        element("div", {className: "rc-value", dataset: {size}},
          ...(amount || [String(value)]), unit ? element("small", {text: unit}) : null),
        element("div", {className: "rc-caption", text: caption})),
      element("div", {className: "rc-prefix"}, lakeIcon("card-star"), b.kind)));
}

function cardAmountTotal(amount, count) {
  const units = decimalUnits(amount);
  return units == null || !Number.isSafeInteger(count) ? null : decimalString(units * BigInt(count));
}

function cardExpiryLabel(batch) {
  if (batch.card_valid_days) return `入包后 ${batch.card_valid_days} 天内`;
  return formatDataTime(batch.card_expires_at, "永久可用");
}

function cardGroupReissue(batch, item) {
  return batch.delivery_mode === "direct" && batch.benefit.kind === "TOPUP" &&
    item.status === "failed" && Date.parse(batch.card_expires_at) <= Date.now();
}

function cardExportCSV(batch, codes) {
  // Quoting alone does not disable spreadsheet formula evaluation.
  function cell(value) {
    const clean = String(value ?? "").replace(/[\r\n\t]/g, " ");
    const escaped = /^\s*[=+\-@＝＋－＠]/u.test(clean) ? "'" + clean : clean;
    return '"' + escaped.replace(/"/g, '""') + '"';
  }
  const summary = cardSummary(batch.benefit);
  return "\uFEFF" + [
    ["批次号", "序号", "卡种", "权益摘要", "可兑换截止", "兑换码"],
    ...codes.map(({sequence, code}) => [batch.id, sequence, cardTitles[batch.benefit.kind], summary,
      batch.code_expires_at || "永久", code]),
  ].map(row => row.map(cell).join(",")).join("\r\n") + "\r\n";
}

function createCardUI() {
  const wallet = "/admin/billing/me/cards", batches = "/admin/billing/redemption-batches";
  const pageSize = 12, day = 86400000;
  let section = "", walletStatus = "available", walletOffset = 0, recordOffset = 0;
  const chosenCards = new Map(), maxCards = 100;
  let visibleCards = [];
  let delivery = "direct", users = [], channels = [], selected = new Set();
  let listVersion = 0, dialogVersion = 0, catalogVersion = 0, draftVersion = 0;
  let modalAction = null, busy = false, hasCodes = false, expiryTimer;
  const form = () => byId("rc-form");
  const modal = () => byId("rc-dialog");
  const confirmForm = () => byId("rc-confirm");
  const hint = text => element("p", {text, className: "rc-hint"});
  const note = (text, warning = false) => element("p", {text, className: "rc-note" + (warning ? " rc-warning" : "")});
  const button = (text, action, className = "secondary") => {
    const node = element("button", {type: "button", text, className});
    node.addEventListener("click", action);
    return node;
  };
  const link = (text, href) => element("a", {text, attributes: {href}});
  const facts = rows => element("div", {className: "rc-facts"},
    ...rows.filter(Boolean).map(([label, value]) => element("div", {},
      element("span", {text: label}), element("strong", {text: value ?? "—"}))));
  const row = (...children) => element("div", {className: "rc-row"}, ...children);
  const stack = (...children) => element("div", {className: "rc-stack"}, ...children);
  const fieldInput = (text, name, attributes = {}, type = "text") =>
    element("label", {}, text, element("input", {type, attributes: {name, required: "", autocomplete: "off", ...attributes}}));
  const whole = (text, name, value, max = 3650, min = 1) =>
    fieldInput(text, name, {value, min, max, step: 1, inputmode: "numeric"}, "number");
  const option = (text, value) => element("option", {text, attributes: {value}});
  const personal = () => section === "cards";
  const drawUI = createCardDrawUI({personal: () => section === "card-draw", benefitRows, facts, hint, note, button, stack, pager});
  const active = () => {
    const workspace = section, identity = personal() ? modelSelectionIdentityCurrent() : billingOwnerCurrent();
    return () => identity() && section === workspace;
  };

  function pager(offset, total, load) {
    if (total <= pageSize) return null;
    const prev = button("上一页", () => load(offset - pageSize)), next = button("下一页", () => load(offset + pageSize));
    prev.disabled = offset < pageSize;
    next.disabled = offset + pageSize >= total;
    return element("div", {className: "rc-pages"}, prev, hint(`${offset + 1}–${Math.min(offset + pageSize, total)} / ${total}`), next);
  }

  // Discard stale responses when switching pages, tabs, dialogs or accounts.
  async function loadList(path, offset, draw, retry) {
    const host = byId(personal() ? "cards-list" : "rc-results");
    const version = ++listVersion, identity = active();
    const current = () => identity() && version === listVersion;
    host.setAttribute("aria-busy", "true");
    try {
      const url = path + (path.includes("?") ? "&" : "?") + `limit=${pageSize}&offset=${offset}`;
      const result = await api(url, {}, current);
      if (!current()) return;
      if (offset && offset >= result.total) return retry(0);
      host.replaceChildren(draw(result));
      const pages = pager(offset, result.total, retry);
      if (pages) host.append(pages);
    } catch (error) {
      if (current()) host.replaceChildren(emptyState(friendlyError(error), "重新加载", () => retry(offset)));
    } finally {
      if (current()) {
        host.setAttribute("aria-busy", "false");
        if (personal()) syncCards();
      }
    }
  }

  function clearDialog() {
    ++dialogVersion;
    modalAction = null;
    hasCodes = false;
    busy = false;
    byId("rc-close").disabled = false;
    byId("rc-content").replaceChildren();
    byId("rc-actions").replaceChildren();
    setLocalMessage(confirmForm());
  }

  function closeDialog(force = false) {
    if (!force && (busy || (hasCodes && !window.confirm("关闭后无法再次查看明文兑换码。确认已妥善保存？")))) return;
    clearDialog();
    modal().close();
  }

  function popup(title, nodes, submit = "", action = null, cancel = "取消", extras = []) {
    clearDialog();
    modalAction = action;
    byId("rc-dialog-title").textContent = title;
    byId("rc-content").append(...nodes.filter(Boolean));
    byId("rc-actions").append(...extras, button(action ? cancel : "关闭", () => closeDialog()));
    if (action) byId("rc-actions").append(element("button", {type: "submit", text: submit}));
    if (!modal().open) modal().showModal();
    modal().scrollTop = 0;
    byId("rc-dialog-title").focus({preventScroll: true});
  }

  async function runDialog(event) {
    event.preventDefault();
    if (!modalAction || busy) return;
    const version = dialogVersion, identity = active();
    const current = () => identity() && version === dialogVersion && modal().open;
    const submit = confirmForm().querySelector("[type=submit]");
    const controls = all("button:enabled, input:enabled, select:enabled", modal());
    setLocalMessage(confirmForm());
    busy = true;
    try {
      // Read the controls inside the action before disabling them.
      const pending = modalAction(current);
      if (current()) {
        controls.forEach(node => { node.disabled = true; });
        setBusy(submit, true);
      }
      await pending;
    } catch (error) {
      if (current()) {
        const unsure = error.network || error.status >= 500;
        setLocalMessage(confirmForm(), friendlyError(error) + (unsure ? " 结果尚未核实，请在此重试原操作或查询记录。" : ""));
      }
    } finally {
      if (current()) {
        controls.forEach(node => { node.disabled = false; });
        setBusy(submit, false);
        busy = false;
      }
    }
  }

  function write(path, data, current) {
    const body = JSON.stringify(data);
    return sensitiveAction(() => api(path, {method: "POST", body}, current), current);
  }

  function benefitRows(b) {
    if (b.kind === "SUB") return [
      ["订阅名称", b.name], ["每期额度", formatUSD(b.allowance_usd)],
      ["订阅周期", `每期 ${b.period_days} 天 · ${b.period_count ? b.period_count + " 期" : "无限期"}`],
      ["适用模型", billingModelText(b.model_ids) || "尚未选择"],
    ];
    if (b.kind === "RATE") return [
      ["适用渠道", b.channel_name || "尚未选择"], ["专属倍率", cardRateLines(b.rates) || "尚未选择"],
      ["优惠时长", `用卡后 ${b.duration_days || "—"} 天`],
    ];
    return [["每张到账", formatGuga(b.guga_amount)]];
  }

  function cardDetails(card) {
    return [cardArtwork(card.benefit), facts([
      ...benefitRows(card.benefit),
      ["领取方式", card.source === "draw" ? "抽卡获得" : card.source === "code" ? "兑换码领取" : "管理员直发"],
      ["入包时间", formatDataTime(card.received_at)],
      ["用卡截止", formatDataTime(card.expires_at, "永久可用")],
    ])];
  }

  function usedSummary(card) {
    if (["GIFT", "TOPUP"].includes(card.benefit.kind)) return "已到账 " + formatGuga(card.benefit.guga_amount);
    if (card.result?.ends_at && new Date(card.result.ends_at).getTime() <= Date.now()) return "权益已结束";
    return card.benefit.kind === "SUB" ? "订阅已开通" : "倍率卡计时中";
  }

  function receiptFacts(card) {
    const result = card.result || {};
    return facts([
      ["使用时间", formatDataTime(card.used_at)], ["使用结果", usedSummary(card)],
      result.balance_after != null && ["入账后余额", formatGuga(result.balance_after)],
      result.ledger_id && ["流水编号", result.ledger_id],
      result.subscription_id && ["订阅编号", result.subscription_id],
      result.rates && ["启用时倍率", cardRateLines(result.rates)],
      result.ends_at && ["权益截止", formatDataTime(result.ends_at)],
    ]);
  }

  function showReceipt(card, title = "使用详情") {
    const destination = card.benefit.kind === "RATE" ? ["查看我的渠道", "/channels"] :
      card.benefit.kind === "SUB" ? ["查看我的订阅", "/subscriptions"] : ["查看账户余额", "/balance"];
    popup(title, [...cardDetails(card), receiptFacts(card), link(...destination)]);
  }

  function inspectCard(card, status) {
    if (card.used_at) return showReceipt(card);
    if (status === "expired") {
      const operation = {operation_id: crypto.randomUUID()};
      popup("卡片已过期", [...cardDetails(card), note("这张卡未使用，未发放权益。删除后将从卡包移除，发卡和抽卡记录仍会保留。")],
        "确认删除", async current => {
          const result = await write(wallet + "/" + encodeURIComponent(card.id) + "/delete", operation, current);
          if (!current()) return;
          if (!result.deleted) throw new Error("删除结果未确认，请刷新卡包。");
          chosenCards.delete(card.id);
          closeDialog(true);
          loadCards(walletStatus, walletOffset);
          notice("已删除过期卡片。", "ok");
        });
      return;
    }
    previewCards([card]);
  }

  function previewItem(q, card, batch, index) {
    // A removed or replaced card may now have only its ID and a refusal reason.
    const b = card.benefit;
    const nodes = batch ? [row(
      element("strong", {text: `${index + 1}. ${cardTitles[b.kind]} · ${cardSummary(b)}`}),
      button("移除", () => {
        chosenCards.delete(card.id);
        syncCards();
        if (chosenCards.size) reviewCards();
        else closeDialog();
      }, "text-button")),
      b.kind === "SUB" && hint("适用模型 " + billingModelText(b.model_ids)),
      hint("用卡截止 " + formatDataTime(card.expires_at, "永久可用"))] : cardDetails(card);
    if (b.kind === "RATE") {
      if (q.current_rates && q.rates) nodes.push(facts(Object.keys(b.rates).map(key => [
        cardFamilyNames[key] + " 计费倍率", `${cardNumber(q.current_rates[key])}× → ${cardNumber(q.rates[key])}×`,
      ])));
      const keys = usableAPIKeys().filter(key => key.channel_id === b.channel_id);
      nodes.push(facts([["已绑定的密钥", keys.map(key => key.name || key.key_prefix).join("、") || "暂无"]]));
    }
    for (const message of q.warnings || []) nodes.push(note(message, true));
    if (q.blocked) nodes.push(note(q.blocked, true));
    return batch ? element("div", {className: "rc-batch-item rc-stack"}, ...nodes) : stack(...nodes);
  }

  function reviewCards() {
    if (chosenCards.size) return previewCards([...chosenCards.values()], true);
  }

  async function previewCards(cards, batch = false) {
    const title = batch ? `确认激活 ${cards.length} 张卡` : "确认使用";
    popup(title, [hint("正在核对权益…")]);
    const version = dialogVersion, identity = active();
    const current = () => identity() && version === dialogVersion;
    const ids = cards.map(card => card.id);
    const path = batch ? wallet + "/batch-" : wallet + "/" + encodeURIComponent(ids[0]) + "/";
    const retry = () => previewCards(cards, batch);
    try {
      const data = await api(path + "preview", batch ? {method: "POST", body: JSON.stringify({card_ids: ids})} : {}, current);
      if (!current()) return;
      const previews = batch ? data.previews : [data];
      if (!Array.isArray(previews) || previews.length !== ids.length ||
          previews.some((q, i) => q?.card?.id !== ids[i] || (!q.blocked && q.card.benefit?.kind !== cards[i].benefit.kind))) {
        throw new Error("无法核对卡片，请刷新后重试。");
      }
      const blocked = previews.some(q => q.blocked);
      if (!blocked && !data.quote_token) throw new Error("无法核对卡片，请刷新后重试。");
      const nodes = [];
      const hasRate = cards.some(card => card.benefit.kind === "RATE");
      if (blocked && batch) nodes.push(note("有卡片无法激活，整批尚未生效。请移除下方标注的卡片后再确认。", true));
      if (data.balance_before != null && data.balance_after != null) {
        nodes.push(facts([["账户余额", `${formatGuga(data.balance_before)} → ${formatGuga(data.balance_after)}`]]));
      }
      if (cards.some(card => card.benefit.kind === "SUB")) {
        nodes.push(note("确认后，本次所有订阅同时开始，独立计时，不会顺延到已有订阅结束后。保留扣费偏好，不自动扣款续费。"));
      }
      if (hasRate) {
        const warnings = previews.filter(q => q.warnings?.length).length;
        const alert = warnings ? `有 ${warnings} 张倍率卡与其他优惠重叠或暂不降价。` : "";
        nodes.push(note(alert + "确认后，倍率卡同时开始计时，即使暂未降价也会消耗有效期。同渠道同模型家族的优惠不叠加，按常规倍率和有效卡中的最低倍率计费。不会改绑密钥或授予渠道权限。", warnings > 0));
      }
      const items = previews.map((q, i) => previewItem(q, q.card.benefit?.kind ? q.card : cards[i], batch, i));
      nodes.push(batch ? element("div", {className: "rc-batch-list"}, ...items) : items[0]);
      if (hasRate) nodes.push(link("查看密钥绑定", "/keys"));
      if (blocked) return popup("暂时无法使用", nodes);
      const payload = {operation_id: crypto.randomUUID(), quote_token: data.quote_token};
      if (batch) payload.card_ids = ids;
      popup(title, nodes, batch ? "确认激活" : "确认使用", async valid => {
        let result;
        try {
          result = await write(path + "use", payload, valid);
        } catch (error) {
          if (valid() && error.status === 409) {
            loadCards(walletStatus, walletOffset);
            return popup("请重新确认", [note(friendlyError(error), true)], "重新核对", retry);
          }
          throw error;
        }
        if (!valid()) return;
        const used = batch ? result.cards : [result.card];
        if (!Array.isArray(used) || used.length !== ids.length || used.some((card, i) => card?.id !== ids[i] || !card.used_at)) {
          throw new Error("无法确认用卡结果，请在已使用列表核对。");
        }
        for (const id of ids) chosenCards.delete(id);
        if (batch) {
          popup(`已激活 ${used.length} 张卡`, [element("div", {className: "rc-batch-list"},
            ...used.map((card, i) => element("div", {className: "rc-batch-item rc-stack"},
              element("strong", {text: `${i + 1}. ${cardTitles[card.benefit.kind]} · ${cardSummary(card.benefit)}`}),
              receiptFacts(card))))]);
        } else showReceipt(used[0], "使用成功");
        loadCards("available");
        loadBillingDetail(state.user.id, 0).catch(() => notice("权益已生效，账务刷新失败，请稍后刷新。", "error"));
        if (hasRate) loadMyChannels();
      });
    } catch (error) {
      if (current()) popup("暂时无法核对", [note(friendlyError(error), true)], "重新核对", retry);
    }
  }

  function redeem() {
    const input = element("input", {attributes: {required: "", maxlength: "100", autocomplete: "off",
      autocapitalize: "characters", spellcheck: "false", placeholder: "粘贴或输入完整兑换码"}});
    const message = hint("每个兑换码可领取一张卡，确认使用后才会生效。");
    let operation, previous;
    input.addEventListener("input", () => {
      const kind = input.value.trim().toUpperCase().match(/^(GIFT|TOPUP|SUB|RATE)/)?.[1];
      message.textContent = kind ? `${cardTitles[kind]} · 具体权益以领取结果为准。` : "每个兑换码可领取一张卡，确认使用后才会生效。";
    });
    popup("兑换领卡", [element("label", {}, "兑换码", input), message], "领取到卡包", async current => {
      const code = input.value.trim();
      if (!code) throw new Error("请输入兑换码。");
      if (previous !== code) { previous = code; operation = crypto.randomUUID(); }
      const {card} = await write(wallet + "/redeem", {operation_id: operation, code}, current);
      if (!current()) return;
      if (!card?.id) throw new Error("无法确认领取结果，请刷新卡包核对。");
      input.value = "";
      byId("cards-kind").value = "";
      loadCards("available");
      if (card.used_at) return showReceipt(card);
      popup("已放入卡包", cardDetails(card), "立即使用", () => previewCards([card]), "稍后使用");
    });
    input.focus();
  }

  function selectCards(cards, checked) {
    const added = cards.filter(card => !chosenCards.has(card.id)).length;
    if (checked && chosenCards.size + added > maxCards) {
      notice(`每次最多激活 ${maxCards} 张卡，请减少选择。`, "error");
    } else {
      for (const card of cards) {
        if (checked) chosenCards.set(card.id, card);
        else chosenCards.delete(card.id);
      }
    }
    syncCards();
  }

  function syncCards() {
    const size = chosenCards.size, available = walletStatus === "available";
    const page = byId("cards-page");
    const count = visibleCards.filter(card => chosenCards.has(card.id)).length;
    page.checked = count > 0 && count === visibleCards.length;
    page.indeterminate = count > 0 && count < visibleCards.length;
    page.disabled = visibleCards.length === 0;
    byId("cards-selection").hidden = !available;
    byId("cards-clear").hidden = !size;
    byId("cards-review").disabled = !size;
    byId("cards-review").textContent = size ? `批量激活 (${size})` : "批量激活";
    byId("cards-selection-info").textContent = available && size > count ?
      `已选 ${size} 张，其中 ${size - count} 张不在当前页。确认前可逐张查看或移除。` : "";
    for (const input of all("#cards-list .rc-pick input")) {
      input.checked = chosenCards.has(input.value);
      input.closest("article").classList.toggle("rc-chosen", input.checked);
    }
  }

  function tile(card, status) {
    const deadline = status === "used" ? card.result?.ends_at : card.expires_at;
    const remaining = Date.parse(card.expires_at) - Date.now();
    const soon = status === "available" && remaining > 0 && remaining <= day * 3;
    const text = status === "used" ? usedSummary(card) : status === "expired" ? formatDateTime(deadline) + " 已过期" :
      !card.expires_at ? "永久可用" : soon ? `剩余 ${Math.ceil(remaining / day)} 天可用` : formatDateTime(card.expires_at) + " 前使用";
    const action = button(status === "available" ? "去使用" : status === "expired" ? "删除" : "查看详情", () => inspectCard(card, status), "");
    action.setAttribute("aria-label", (status === "available" ? "使用" : status === "expired" ? "删除" : "查看") + cardTitles[card.benefit.kind]);
    let pick;
    if (status === "available") {
      const input = element("input", {type: "checkbox", attributes: {value: card.id,
        "aria-label": `选择${cardTitles[card.benefit.kind]}，${cardSummary(card.benefit)}`}});
      input.addEventListener("change", () => selectCards([card], input.checked));
      pick = element("label", {className: "rc-pick"}, input);
    }
    return element("article", {className: "rc-tile lake-card", dataset: {status}}, cardArtwork(card.benefit),
      row(pick, element("span", {className: "rc-status" + (soon ? " rc-soon" : ""), attributes: {title: deadline && formatDataTime(deadline)}},
        lakeIcon(!deadline && status === "available" ? "card-infinity" : "card-clock"),
        element("span", {}, text, status === "used" && deadline && element("small", {text: "权益截止 " + formatDateTime(deadline)}))), action));
  }

  function loadCards(status = walletStatus, offset = 0) {
    clearTimeout(expiryTimer);
    walletStatus = status;
    walletOffset = offset;
    visibleCards = [];
    syncCards();
    const kind = byId("cards-kind").value, sortControl = byId("cards-sort");
    const [sort, order] = sortControl.value.split("-");
    const params = new URLSearchParams({status});
    if (kind) params.set("kind", kind);
    if (sort) {
      params.set("sort", sort);
      params.set("order", order);
    }
    sortControl.querySelector('[value="expiry-asc"]').textContent = status === "expired" ? "最早过期" : "有效期剩余最短";
    sortControl.querySelector('[value="expiry-desc"]').textContent = status === "expired" ? "最近过期" : "有效期剩余最长";
    const help = byId("cards-sort-help");
    help.textContent = ({
      amount: "按余额到账 Guga、订阅每期 USD 分组排序，倍率卡排在最后。",
      duration: "订阅按每期天数、倍率卡按优惠天数排序，余额卡排在最后。",
      expiry: status === "used" ? "按权益截止时间排序，无截止时间的卡排在最后。" :
        status === "available" ? "按用卡截止时间排序，永久可用的卡排在最后。" : "",
    })[sort] || "";
    help.hidden = !help.textContent;
    const tabs = all("#cards-filters [data-status]");
    for (const tab of tabs) tab.setAttribute("aria-pressed", String(tab.dataset.status === status));
    return loadList(wallet + "?" + params, offset, result => {
      for (const tab of tabs) tab.querySelector("span").textContent = result.counts[tab.dataset.status] || 0;
      const cards = result.cards || [];
      if (status === "available") visibleCards = cards;
      if (!cards.length) return emptyState(!kind && status === "available" ? "暂无待使用的卡片。可输入兑换码领取，或由管理员直接发到卡包。" : "暂无此类卡片。");
      const deadlines = cards.map(c => Date.parse(status === "used" ? c.result?.ends_at : c.expires_at) - Date.now()).filter(ms => ms > 0);
      if (deadlines.length) expiryTimer = setTimeout(() => loadCards(status, offset), Math.min(day, ...deadlines) + 500);
      return element("div", {className: "rc-grid"}, ...cards.map(card => tile(card, status)));
    }, next => loadCards(status, next));
  }

  // Batch composition. Reuse the billing directory search, selection review,
  // decimal validators and model picker, but never share their mutable drafts.
  const selectedUsers = () => users.filter(user => selected.has(user.id));
  const matches = () => matchingUsers(byId("rc-search").value, users);

  function syncSelection() {
    const visible = matches(), checked = visible.filter(user => selected.has(user.id));
    const toggle = byId("rc-all");
    toggle.disabled = !visible.length;
    toggle.checked = Boolean(visible.length && visible.length === checked.length);
    toggle.indeterminate = checked.length > 0 && checked.length < visible.length;
    byId("rc-clear").disabled = !selected.size;
    renderUserSelection("rc", selectedUsers(), new Set(visible.map(user => user.id)), false);
    if (delivery === "direct") draftChanged();
  }

  function drawUsers() {
    const rows = matches().map(user => {
      const box = element("input", {type: "checkbox", attributes: {value: user.id}});
      box.checked = selected.has(user.id);
      box.addEventListener("change", () => {
        if (box.checked) selected.add(user.id); else selected.delete(user.id);
        syncSelection();
      });
      return element("label", {className: "rc-check"}, box, element("span", {text: billingCashName(user)}));
    });
    byId("rc-matches").replaceChildren(...(rows.length ? rows : [hint("没有匹配的成员。")]));
    syncSelection();
  }

  async function loadCatalog() {
    const version = ++catalogVersion, identity = active();
    const current = () => identity() && version === catalogVersion;
    byId("rc-matches").replaceChildren(hint("正在加载成员…"));
    try {
      const result = await fetchBillingChannels(current);
      if (!current()) return;
      if (!Array.isArray(result.users)) throw new Error("成员列表加载失败。");
      users = Array.from(new Map(result.users.map(user => [user.id, user])).values());
      channels = result.channels;
      drawUsers();
      if (form().elements.kind.value === "RATE") renderChannels();
    } catch (error) {
      if (current()) {
        byId("rc-matches").replaceChildren(emptyState(friendlyError(error), "重新加载", loadCatalog));
        setLocalMessage(form(), "成员和渠道加载失败，请刷新页面后重试。");
      }
    }
  }

  function renderChannels() {
    const picker = form().elements.channel_id;
    picker.replaceChildren(option("请选择渠道", ""), ...channels.map(c =>
      option(`${ordinaryChannelName(c)} · ${c.visibility === "selected" ? "专属" : "公共"}`, c.id)));
    renderRates();
  }

  function renderRates() {
    const channel = channels.find(c => c.id === form().elements.channel_id.value);
    const rows = Object.entries(cardFamilyNames).map(([key, name]) => {
      const available = channel?.families?.[key]?.enabled &&
        channel.model_ids?.some(id => modelFamilyGroup(id) === name);
      return fieldInput(name + " 倍率", "rate_" + key, {
        required: null, inputmode: "decimal", disabled: available ? null : "",
        placeholder: available ? "例如 0.7" : "未开放", maxlength: 31,
      });
    });
    byId("rc-rates").replaceChildren(...rows);
  }

  function renderBenefit() {
    const kind = form().elements.kind.value, host = byId("rc-benefit");
    const amount = (label, name) => fieldInput(label, name, {maxlength: "25", inputmode: "decimal", placeholder: "0.00"});
    if (kind === "SUB") {
      host.replaceChildren(fieldInput("订阅名称", "name", {maxlength: 100}), amount("每期额度（USD）", "allowance_usd"),
        element("div", {className: "rc-columns"}, whole("每期天数", "period_days", 28), whole("期数（0 为无限期）", "period_count", 1, 99, 0)),
        hint("适用模型 · 用卡时新开独立订阅，不改变已有订阅。"),
        element("fieldset", {attributes: {id: "rc-models", "aria-label": "订阅适用模型"}}));
      loadFormModelPicker("rc-models", "manageable", null, {families: true, onChange: draftChanged});
    } else if (kind === "RATE") {
      host.replaceChildren(element("label", {}, "适用渠道", element("select", {attributes: {name: "channel_id", required: ""}})),
        hint("至少填写一项，留空表示该家族不参加。仅适用于已获渠道授权的成员。"),
        element("div", {className: "rc-columns", attributes: {id: "rc-rates"}}), whole("用卡后优惠天数", "duration_days", 7, 36500));
      renderChannels();
    } else if (kind === "TOPUP") {
      const refresh = button("刷新比例", async () => {
        const current = active();
        try {
          await fetchRechargeRate(current);
          if (current()) draftChanged();
        } catch (error) {
          if (current()) setLocalMessage(form(), friendlyError(error));
        }
      }, "text-button");
      host.replaceChildren(amount("每张实收（人民币）", "cny_amount"),
        row(element("span", {className: "rc-hint", attributes: {id: "rc-rate"}}), refresh),
        fieldInput("唯一收款参考号", "receipt_ref", {maxlength: 128}),
        note("仅为已核实的收款发卡，请勿再为同一笔收款手动充值。", true));
      if (!billingCashRate()) refresh.click();
    } else {
      host.replaceChildren(amount("每张赠送（Guga）", "guga_amount"), hint("赠送余额不产生人民币实收。"));
    }
    byId("rc-validity").replaceChildren(validityFields(kind, delivery === "code"));
    draftChanged();
  }

  function validityFields(kind, includeCode) {
    const fixed = fieldInput("用卡截止时间", "card_expires_at", {}, "datetime-local");
    const days = whole("入包后可用天数", "card_valid_days", 30);
    const mode = element("select", {attributes: {name: "expiry_mode"}},
      option("入包后指定天数", "relative"), option("固定截止时间", "fixed"), option("永久可用", "permanent"));
    mode.value = kind === "TOPUP" ? "permanent" : "relative";
    const sync = () => {
      for (const [key, field] of [["relative", days], ["fixed", fixed]]) {
        field.classList.toggle("hidden", mode.value !== key);
        field.querySelector("input").disabled = mode.value !== key;
      }
    };
    sync();
    mode.addEventListener("change", sync);
    return stack(includeCode && fieldInput("兑换码截止时间（留空为永久）", "code_expires_at", {required: null}, "datetime-local"),
      element("label", {}, "卡片有效期", mode), days, fixed);
  }

  function setDelivery(mode) {
    delivery = mode;
    const direct = mode === "direct";
    for (const node of all("#rc-delivery button")) node.setAttribute("aria-pressed", String(node.dataset.mode === mode));
    byId("rc-users").classList.toggle("hidden", !direct);
    byId("rc-qty-label").textContent = direct ? "每人张数" : "生成兑换码数量";
    form().elements.quantity.max = direct ? 100 : 1000;
    byId("rc-validity").replaceChildren(validityFields(form().elements.kind.value, !direct));
    draftChanged();
  }

  function validity(fields, validate) {
    const terms = {};
    const date = name => {
      const value = fields[name]?.value;
      if (!value) return null;
      const instant = new Date(value);
      if (validate && instant.getTime() <= Date.now()) throw new Error("截止时间须晚于当前时间。");
      return instant.toISOString();
    };
    const code = date("code_expires_at");
    if (code) terms.code_expires_at = code;
    if (fields.expiry_mode.value === "relative") terms.card_valid_days = Number(fields.card_valid_days.value);
    if (fields.expiry_mode.value === "fixed") {
      terms.card_expires_at = date("card_expires_at");
      if (validate && fields.code_expires_at && (!code || code > terms.card_expires_at)) {
        throw new Error("固定用卡截止时，请设置不晚于用卡截止时间的兑换码截止时间。");
      }
    }
    return terms;
  }

  function draftBenefit(validate, fields = form().elements, picker = "rc-models") {
    const kind = fields.kind.value;
    const amount = name => validate ? billingBatchAmount(fields[name].value) : fields[name].value.trim();
    if (kind === "GIFT") return {kind, guga_amount: amount("guga_amount")};
    if (kind === "TOPUP") return {kind, cny_amount: amount("cny_amount")};
    if (kind === "SUB") return {
      kind, name: fields.namedItem("name").value.trim(), allowance_usd: amount("allowance_usd"),
      period_days: Number(fields.period_days.value), period_count: Number(fields.period_count.value),
      model_ids: validate ? selectedPickerModels(picker) : byId(picker).modelPicker?.values() || [],
    };
    const rates = {};
    for (const key of Object.keys(cardFamilyNames)) {
      const input = fields["rate_" + key];
      if (input.disabled || !input.value.trim()) continue;
      rates[key] = input.value.trim();
      if (validate && !validBillingMultiplier(rates[key])) throw new Error("倍率必须大于零，最多 18 位整数和 12 位小数。");
    }
    if (validate && !Object.keys(rates).length) throw new Error("请至少填写一个家族的倍率。");
    return {kind, channel_id: fields.channel_id.value, rates, duration_days: Number(fields.duration_days.value)};
  }

  function tally(batch, totals = {}) {
    const code = batch.delivery_mode === "code", b = batch.benefit, count = batch.total;
    const prefix = batch.id ? "初始" : "";
    const total = (amount, key) => totals[key] ?? cardAmountTotal(amount, count);
    return facts([
      ["发放方式", code ? "批量生成兑换码" : "直接发到卡包"],
      ["发放数量", code ? `${count} 个码 · 一码一张` : `${batch.user_ids?.length ?? count / batch.cards_per_user} 人 × ${batch.cards_per_user} 张，共 ${count} 张`],
      b.guga_amount && ["合计面额", formatGuga(total(b.guga_amount, "total_guga"))],
      b.allowance_usd && ["每期合计", formatUSD(total(b.allowance_usd, "total_allowance_usd"))],
      b.cny_amount && ["合计实收", formatMoney(total(b.cny_amount, "total_cny"), "CNY")],
      b.guga_per_cny && ["充值比例", `¥1 = ${formatGuga(b.guga_per_cny)}`],
      batch.receipt_ref && ["收款参考号", batch.receipt_ref],
      code && [prefix + "可兑换至", formatDataTime(batch.code_expires_at, "永久可兑换")],
      [prefix + "卡片可用期", cardExpiryLabel(batch)],
    ]);
  }

  function draftChanged() {
    ++draftVersion;
    if (section !== "redemption-codes") return;
    setLocalMessage(form());
    const fields = form().elements, benefit = draftBenefit(false);
    const qty = Number(fields.quantity.value);
    const batch = {benefit, delivery_mode: delivery, total: qty, ...validity(fields, false)};
    if (delivery === "direct") Object.assign(batch, {user_ids: [...selected], cards_per_user: qty, total: qty * selected.size});
    if (benefit.kind === "TOPUP") {
      const rate = billingCashRate();
      byId("rc-rate").textContent = rate ? rechargeRateText(rate) : "核对清单时获取最新比例";
      if (rate && benefit.cny_amount) {
        try {
          benefit.guga_amount = billingCashQuote({cny_amount: benefit.cny_amount, expected_usd_per_cny: rate}, "0").delta;
        } catch (error) { setLocalMessage(form(), friendlyError(error)); }
      }
    }
    if (benefit.kind === "RATE") benefit.channel_name = channels.find(c => c.id === benefit.channel_id)?.name;
    byId("rc-art").replaceChildren(cardArtwork(benefit));
    byId("rc-totals").replaceChildren(stack(facts(benefitRows(benefit)), tally(batch)));
  }

  function readDraft() {
    const fields = form().elements, quantity = Number(fields.quantity.value);
    const benefit = draftBenefit(true);
    const data = {operation_id: crypto.randomUUID(), delivery_mode: delivery, reason: billingReason(form()),
      benefit, ...validity(fields, true)};
    if (delivery === "direct") {
      if (!selected.size) throw new Error("请选择至少一位成员。");
      if (selected.size * quantity > 1000) throw new Error("单批最多发放 1,000 张，请减少成员或每人张数。");
      data.user_ids = [...selected];
      data.cards_per_user = quantity;
    } else data.quantity = quantity;
    if (benefit.kind === "TOPUP") {
      data.receipt_ref = fields.receipt_ref.value.trim();
      if (!data.receipt_ref) throw new Error("请填写唯一收款参考号。");
    }
    if (benefit.kind === "SUB" && !benefit.name) throw new Error("请填写订阅名称。");
    return data;
  }

  function reviewRecipients(invalid) {
    const visible = new Set(matches().map(u => u.id));
    const hidden = [...selected].filter(id => !visible.has(id)).length;
    const names = new Map(users.map(u => [u.id, billingCashName(u)]));
    const rows = [...selected].map(id => element("div", {
      text: [names.get(id) || id, !visible.has(id) && "已隐藏", invalid.has(id) && "账号或渠道权限无效"].filter(Boolean).join(" · "),
      className: invalid.has(id) ? "rc-soon" : "",
    }));
    return stack(hint(`已选 ${selected.size} 人，含 ${hidden} 位搜索隐藏的成员。`),
      element("div", {className: "rc-scroller", attributes: {tabindex: 0}}, ...rows));
  }

  async function review(event) {
    event.preventDefault();
    const version = ++draftVersion, identity = active();
    const current = () => identity() && version === draftVersion;
    setBusy(form(), true, "正在核对…");
    try {
      const data = readDraft(), direct = data.delivery_mode === "direct";
      const quote = await write(batches + "/preview", data, current);
      if (!current()) return;
      const invalid = new Set(quote.invalid_user_ids || []);
      if (!quote.quote_token || quote.total !== (direct ? data.user_ids.length * data.cards_per_user : data.quantity)) {
        throw new Error("服务器确认的数量与所选清单不符，请重新核对。");
      }
      const nodes = [cardArtwork(quote.benefit), facts(benefitRows(quote.benefit)),
        tally({...data, total: quote.total, benefit: quote.benefit}, quote),
        direct && reviewRecipients(invalid), facts([["发放原因", data.reason], ["创建操作 ID", data.operation_id]])];
      if (invalid.size) return popup("请修正发放名单", [...nodes, note("有成员已停用、已删除或无渠道权限，请核对并移除后重新预览。", true)]);
      nodes.push(note(direct ? "确认后会按名单发卡。每人所选卡片将一起发放，失败项可在批次记录重试。" :
        "兑换码仅在生成成功后展示一次，请立即复制或导出并妥善保存。", true));
      const payload = {...data, quote_token: quote.quote_token};
      popup("核对发放清单", nodes, direct ? "确认发放" : "确认生成", async valid => {
        if (!current()) throw new Error("发放配置已改变，请返回重新核对。");
        const result = await write(batches, payload, valid);
        if (valid()) completeBatch(result);
      }, "返回修改", [button("按操作 ID 查单", () => {
        closeDialog();
        showHistory(data.operation_id);
      }, "text-button")]);
    } catch (error) {
      if (current()) setLocalMessage(form(), friendlyError(error));
    } finally {
      if (identity()) setBusy(form(), false);
    }
  }

  function progress(batch) {
    const n = batch.counts || {}, count = key => n[key] || 0;
    const issued = count("available") + count("used") + count("expired");
    const details = batch.delivery_mode === "direct"
      ? [`成功 ${issued / batch.cards_per_user} 人`, `失败 ${count("failed") / batch.cards_per_user} 人`,
        `待确认 ${count("pending") / batch.cards_per_user} 人`, `已入包 ${issued} 张`]
      : [`已领取 ${issued}`, `未领取 ${count("unclaimed")}`, `已撤销 ${count("revoked")}`, `码过期 ${count("code_expired")}`];
    details.push(`待使用 ${count("available")}`, `已使用 ${count("used")}`, `卡过期 ${count("expired")}`);
    return details.join(" · ");
  }

  function receiptRows(batch) {
    if (!batch.total_cny) return null;
    return facts([["已入账对应实收", formatMoney(batch.credited_cny, "CNY")],
      ["未入账对应实收", formatMoney(batch.outstanding_cny, "CNY")]]);
  }

  function exportCodes(batch, codes) {
    downloadTextFile("cards-" + batch.id + ".csv", cardExportCSV(batch, codes), "text/csv;charset=utf-8");
  }

  function completeBatch({batch, codes = [], replayed}, terms, offset = 0) {
    if (!batch?.id) throw new Error("操作结果尚未核实，请通过批次记录查单。");
    // Never include the returned cleartext codes in the batch history.
    showRecords();
    loadDetails(batch.id, offset);
    if (codes?.length) {
      const text = codes.map(item => item.code).join("\n");
      const csvBatch = terms ? {...batch, code_expires_at: terms.code_expires_at} : batch;
      const copy = button("复制全部", async () => {
        const version = dialogVersion;
        try {
          await copyText(text);
          if (version === dialogVersion) setLocalMessage(confirmForm(), "兑换码已复制，请妥善保管。", "ok");
        } catch (error) {
          if (version === dialogVersion) setLocalMessage(confirmForm(), friendlyError(error));
        }
      });
      popup("已生成 " + codes.length + " 个兑换码", [
        note("完整兑换码仅展示一次，关闭后无法再次查看。请在关闭前复制或导出。", true),
        facts([["批次号", batch.id], ["可兑换至", formatDataTime(csvBatch.code_expires_at, "永久可兑换")]]),
        element("pre", {className: "rc-code-list rc-scroller", text, attributes: {tabindex: 0}}),
      ], "", null, "", [copy, button("导出 CSV", () => exportCodes(csvBatch, codes), "")]);
      hasCodes = true;
    } else {
      popup(replayed ? "已找到原操作" : "批次结果", [facts([["批次号", batch.id]]), note(progress(batch)), receiptRows(batch),
        replayed && batch.delivery_mode === "code" && note("原操作不会再次返回明文。如未保存，请先撤销未领码，再在明细中补发。", true)]);
    }
  }

  function manageBatch(batch, action, offset, item) {
    const newCode = action === "code", replacement = newCode || action === "card";
    const group = action === "card" && cardGroupReissue(batch, item);
    const paths = {
      revoke: `${batches}/${encodeURIComponent(batch.id)}/revoke`,
      retry: `${batches}/${encodeURIComponent(batch.id)}/retry`,
      card: `/admin/billing/redemption-items/${encodeURIComponent(item?.id)}/reissue`,
      code: `/admin/billing/redemption-codes/${encodeURIComponent(item?.code_id)}/reissue`,
    };
    const [title, explanation] = {
      revoke: ["撤销未领码", "未领取的兑换码将失效。已入包的卡片与已生效权益不受影响。"],
      retry: ["重试失败成员", "仅重试原名单中已确认失败的成员，不会重复发放成功项。"],
      code: ["补发新码", "原码将永久失效。请确认新码及新卡有效期，不重复登记实收。"],
      card: group ? ["补发该成员全部未送达充值卡",
        `原直发期限已过。将按原每人张数，一次向 ${item.username} 补发全部 ${batch.cards_per_user} 张未送达充值卡。沿用原收款分配，不重复登记实收。`] :
        ["向原用户补卡", "补发到原持有人的卡包，沿用原充值分配，不重复登记实收。"],
    }[action];
    const nodes = [note(explanation, true), facts([
      ["批次号", batch.id], ["卡种", cardTitles[batch.benefit.kind]], ["权益", cardSummary(batch.benefit)],
      item && ["序号", item.sequence], item?.code_hint && ["原兑换码", item.code_hint],
      item?.username && ["持有人", item.username],
    ]), !item && hint(progress(batch)), replacement && validityFields(batch.benefit.kind, newCode),
    fieldInput("操作原因", "reason", {maxlength: 200})];
    let previous, operation;
    popup(title, nodes, "确认" + title, async current => {
      const terms = replacement ? validity(confirmForm().elements, true) : {};
      const body = {reason: billingReason(confirmForm()), ...terms};
      if (action === "card" && !group) {
        if (!item.card_id) throw new Error("缺少原卡片编号，请刷新批次记录后重新核对。");
        body.expected_card_id = item.card_id;
      }
      const fingerprint = JSON.stringify(body);
      if (previous !== fingerprint) { previous = fingerprint; operation = crypto.randomUUID(); }
      const result = await write(paths[action], {...body, operation_id: operation}, current);
      if (current()) completeBatch(result, terms, offset);
    });
  }

  function itemRow(batch, item, offset) {
    const lines = [element("strong", {text: `#${item.sequence} · ${cardItemLabels[item.status] || item.status}`}),
      hint([item.username, item.code_hint].filter(Boolean).join(" · "))];
    if (item.used_at) lines.push(hint("使用时间 " + formatDataTime(item.used_at)));
    else if (item.status === "unclaimed") {
      lines.push(hint("兑换截止 " + formatDataTime(item.expires_at, "永久可兑换") + " · 卡片可用期 " + cardExpiryLabel(item)));
    } else if (item.status === "available" || item.status === "expired") {
      lines.push(hint("用卡截止 " + formatDataTime(item.expires_at, "永久可用")));
    } else if (item.expires_at) lines.push(hint("兑换截止 " + formatDataTime(item.expires_at)));
    if (item.failure) lines.push(note(item.failure, true));
    if (batch.benefit.kind === "TOPUP") lines.push(hint(`${item.status === "used" ? "已入账" : "未入账"} · 对应实收 ${formatMoney(batch.benefit.cny_amount, "CNY")}`));
    let action;
    if (["revoked", "code_expired"].includes(item.status) && item.code_id) {
      action = button("补发新码", () => manageBatch(batch, "code", offset, item));
    } else if (cardGroupReissue(batch, item)) {
      action = button("补发该成员全部未送达充值卡", () => manageBatch(batch, "card", offset, item));
    } else if (item.status === "expired" && batch.benefit.kind === "TOPUP") {
      action = button("向原用户补卡", () => manageBatch(batch, "card", offset, item));
    }
    return element("div", {className: "rc-line"}, element("div", {}, ...lines), action);
  }

  function loadDetails(id, offset = 0) {
    byId("rc-lookup").classList.add("hidden");
    const path = batches + "/" + encodeURIComponent(id) + "/items";
    return loadList(path, offset, ({batch, items}) => {
      const actions = row(button("返回批次记录", () => loadHistory(recordOffset)),
        button("刷新进度", () => loadDetails(id, offset)));
      if (batch.counts.failed && !(Date.parse(batch.card_expires_at) <= Date.now())) {
        actions.append(button("重试失败成员", () => manageBatch(batch, "retry", offset)));
      }
      if (batch.counts.unclaimed) actions.append(button("撤销未领码", () => manageBatch(batch, "revoke", offset), "danger"));
      return stack(actions, element("div", {className: "panel rc-stack"},
        element("h3", {text: cardTitles[batch.benefit.kind]}),
        facts([["批次号", id], ["创建操作 ID", batch.operation_id], ["创建时间", formatDataTime(batch.created_at)],
          ["发放原因", batch.reason], ...benefitRows(batch.benefit)]),
        tally(batch), receiptRows(batch), note(progress(batch))),
      element("div", {className: "panel"}, element("h3", {text: "逐张明细"}),
        ...(items || []).map(item => itemRow(batch, item, offset))));
    }, next => loadDetails(id, next));
  }

  function loadHistory(offset = 0) {
    recordOffset = offset;
    byId("rc-lookup").classList.remove("hidden");
    const operation = byId("rc-query").value.trim();
    if (operation && !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(operation)) {
      ++listVersion;
      byId("rc-results").replaceChildren(note("请输入完整的创建操作 ID。", true));
      return;
    }
    return loadList(operation ? batches + "?operation_id=" + encodeURIComponent(operation) : batches, offset, result => {
      if (!result.batches?.length) return emptyState(operation ? "尚未找到该操作，请稍后再次核对。" : "暂时没有发卡记录。");
      return element("div", {className: "panel"},
        ...result.batches.map(batch => element("div", {className: "rc-line"},
          element("div", {}, element("strong", {
            text: `${cardTitles[batch.benefit.kind]} · ${batch.delivery_mode === "code" ? "制码" : "直发"} ${batch.total} 张`}),
          hint(`${formatDataTime(batch.created_at)} · ${batch.reason}`), hint(cardSummary(batch.benefit)),
          hint(progress(batch)), hint("创建操作 ID " + batch.operation_id)),
          button("查看明细", () => loadDetails(batch.id)))));
    }, loadHistory);
  }

  const drawAdmin = createCardDrawAdmin({
    button, hint, note, facts, row, stack, fieldInput, whole, option, pager,
    popup, closeDialog, confirmForm, write, draftBenefit,
  });

  function showRecords(records = true) {
    drawAdmin.reset();
    ++draftVersion;
    ++listVersion;
    byId("rc-new").setAttribute("aria-pressed", String(!records));
    byId("rc-history").setAttribute("aria-pressed", String(records));
    byId("rc-editor").classList.toggle("hidden", records);
    byId("rc-records").classList.toggle("hidden", !records);
    byId("rc-results").replaceChildren();
  }

  function showHistory(operation = "") {
    showRecords();
    byId("rc-query").value = operation;
    loadHistory();
  }

  function startDraft() {
    showRecords(false);
    form().reset();
    users = [];
    channels = [];
    selected.clear();
    renderBenefit();
    setDelivery("direct");
    syncSelection();
    loadCatalog();
  }

  function reset() {
    if (!section) return;
    drawAdmin.reset();
    ++listVersion;
    ++catalogVersion;
    ++draftVersion;
    clearTimeout(expiryTimer);
    drawUI.reset();
    if (modal()?.open) closeDialog(true);
    section = "";
    walletStatus = "available";
    walletOffset = recordOffset = 0;
    chosenCards.clear();
    visibleCards = [];
    byId("cards-kind").value = byId("cards-sort").value = "";
    syncCards();
    users = [];
    channels = [];
    selected.clear();
    form().reset();
    setBusy(form(), false);
    setLocalMessage(form());
    byId("rc-query").value = "";
    for (const id of ["cards-list", "rc-results", "rc-art", "rc-totals", "rc-matches", "rc-selected-users", "rc-benefit", "rc-validity"]) {
      byId(id).replaceChildren();
    }
    for (const count of all("#cards-filters span")) count.textContent = "";
  }

  function visit(page) {
    if (page === section) return;
    reset();
    if (page === "cards" && !isManagePage()) {
      section = page;
      loadCards();
    }
    if (page === "card-draw" && !isManagePage()) {
      section = page;
      drawUI.refresh();
    }
    if (page === "redemption-codes" && isManagementOwner()) {
      section = page;
      startDraft();
    }
  }

  function bind() {
    drawUI.bind();
    byId("cards-redeem").addEventListener("click", redeem);
    byId("cards-refresh").addEventListener("click", () => loadCards(walletStatus, walletOffset));
    for (const id of ["cards-kind", "cards-sort"]) byId(id).addEventListener("change", () => loadCards());
    byId("cards-page").addEventListener("change", event => selectCards(visibleCards, event.target.checked));
    byId("cards-clear").addEventListener("click", () => {
      chosenCards.clear();
      syncCards();
    });
    byId("cards-review").addEventListener("click", reviewCards);
    for (const tab of all("#cards-filters [data-status]")) tab.addEventListener("click", () => loadCards(tab.dataset.status));
    byId("rc-close").addEventListener("click", () => closeDialog());
    modal().addEventListener("cancel", event => { event.preventDefault(); closeDialog(); });
    modal().addEventListener("close", () => { if (!modal().open) clearDialog(); });
    confirmForm().addEventListener("submit", runDialog);
    byId("rc-new").addEventListener("click", () => {
      if (byId("rc-editor").classList.contains("hidden") && drawAdmin.canDiscard()) startDraft();
    });
    byId("rc-history").addEventListener("click", () => { if (drawAdmin.canDiscard()) showHistory(); });
    byId("rc-pool").addEventListener("click", () => {
      if (section !== "redemption-codes" || !isManagementOwner() || !byId("rc-pool-editor").classList.contains("hidden")) return;
      showRecords();
      byId("rc-history").setAttribute("aria-pressed", "false");
      byId("rc-records").classList.add("hidden");
      drawAdmin.show();
    });
    byId("rc-lookup").addEventListener("submit", event => { event.preventDefault(); loadHistory(); });
    for (const tab of all("#rc-delivery button")) tab.addEventListener("click", () => {
      if (tab.dataset.mode !== delivery) setDelivery(tab.dataset.mode);
    });
    form().elements.kind.addEventListener("change", renderBenefit);
    form().addEventListener("input", event => {
      const field = event.target;
      if (field === form().elements.kind || field.closest("#rc-users")) return;
      if (field.name === "channel_id") renderRates();
      draftChanged();
    });
    form().addEventListener("submit", review);
    byId("rc-search").addEventListener("input", drawUsers);
    byId("rc-all").addEventListener("change", event => {
      for (const u of matches()) {
        if (event.target.checked) selected.add(u.id); else selected.delete(u.id);
      }
      drawUsers();
    });
    byId("rc-clear-hidden").addEventListener("click", () => { removeHiddenUsers(selected, matches()); drawUsers(); });
    byId("rc-clear").addEventListener("click", () => { selected.clear(); drawUsers(); });
    window.addEventListener("pagehide", () => {
      drawUI.reset();
      if (modal().open) closeDialog(true);
    });
    window.addEventListener("pageshow", event => {
      if (event.persisted && personal()) loadCards(walletStatus, walletOffset);
      if (event.persisted && section === "card-draw") drawUI.refresh();
    });
  }

  return {bind, visit, reset};
}
