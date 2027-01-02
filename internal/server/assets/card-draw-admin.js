"use strict";

// Only editable fields may cross the write boundary. In particular, the
// server (not the previous version or the browser) prices a funded TOPUP.
function drawPoolDraft(pool) {
  const {name, price, daily_limit, guarantee} = pool;
  return {name: name.trim(), price: cardNumber(price), daily_limit, guarantee, tiers: pool.tiers.map(tier => ({
    name: tier.name.trim(), weight: tier.weight, equal: tier.equal,
    prizes: tier.prizes.map(prize => {
      const {kind, guga_amount, cny_amount, allowance_usd, period_count, channel_name, guga_per_cny, ...other} = prize.benefit;
      const benefit = {kind, ...other};
      if (kind === "GIFT") benefit.guga_amount = cardNumber(guga_amount);
      if (kind === "TOPUP") benefit.cny_amount = cardNumber(cny_amount);
      if (kind === "SUB") Object.assign(benefit, {allowance_usd: cardNumber(allowance_usd), period_count: period_count ?? 0});
      const card = {benefit, stock: prize.stock, expiry: prize.expiry, weight: tier.equal ? 0 : prize.weight};
      if (kind === "TOPUP") card.receipt_ref = prize.receipt_ref;
      if (card.expiry === "days") card.card_valid_days = prize.card_valid_days;
      if (card.expiry === "fixed") card.card_expires_at = prize.card_expires_at;
      return card;
    }),
  }))};
}

// Percent inputs allow exactly two fractional digits. Never round a weight
// when saving, and use the fraction 1/n (not the displayed percentage) for ties.
function drawBasisPoints(text) {
  if (!/^\d{1,3}(\.\d{1,2})?$/.test(text)) return 0;
  const [units, decimals = ""] = text.split(".");
  const points = Number(units) * 100 + Number(decimals.padEnd(2, "0"));
  return points <= 10000 ? points : 0;
}

function drawPrizePercent(tier, prize, total = 100) {
  const value = tier.equal ? total / tier.prizes.length : total * prize.weight / 10000;
  return Number(value.toFixed(6)) + "%";
}

function drawWeightSum(items) {
  return items.reduce((sum, item) => sum + item.weight, 0);
}

function drawPoolIssue(pool) {
  if (!pool.name.trim()) return "请填写奖池名称。";
  if (!validBillingMultiplier(pool.price) || decimalUnits(pool.price) > decimalUnits("1000000000")) {
    return "单抽价格必须大于 0 且不超过 10 亿 Guga，最多 12 位小数。";
  }
  if (!pool.tiers[pool.guarantee]) return "请选择十连保底门槛。";
  if (drawWeightSum(pool.tiers) !== 10000 || pool.tiers.some(t => !t.weight)) return "各档概率须大于 0，合计 100%。";
  const names = new Set(), receipts = new Set();
  for (const tier of pool.tiers) {
    const name = tier.name.trim();
    if (!name || names.has(name)) return "请填写各档名称，名称不可重复。";
    names.add(name);
    if (!tier.prizes.length) return "请为「" + name + "」至少添加一张奖品卡。";
    if (!tier.equal && (drawWeightSum(tier.prizes) !== 10000 || tier.prizes.some(p => !p.weight))) {
      return "「" + name + "」的档内概率须大于 0，合计 100%。";
    }
    for (const p of tier.prizes) {
      if (p.expiry === "fixed" && !(Date.parse(p.card_expires_at) > Date.now())) return "「" + name + "」有卡片已过期，请修改用卡期限。";
      if (!p.receipt_ref) continue;
      if (receipts.has(p.receipt_ref)) return "同一收款参考号只能配置一项奖品。";
      receipts.add(p.receipt_ref);
    }
  }
  return "";
}

function createCardDrawAdmin({
  button, hint, note, facts, row, stack, fieldInput, whole, option, pager,
  popup, closeDialog, confirmForm, write, draftBenefit,
}) {
  const path = "/admin/billing/card-draw";
  const host = () => byId("rc-pool-editor");
  const strong = text => element("strong", {text});
  const group = (...children) => element("div", {className: "da-actions"}, ...children);
  const columns = (...children) => element("div", {className: "rc-columns"}, ...children);
  const picker = (name, items, value) => {
    const select = element("select", {attributes: {name, required: ""}}, ...items.map(([v, text]) => option(text, v)));
    select.value = String(value);
    return select;
  };
  const label = (text, control) => element("label", {}, text, control);
  const field = (name, value, attrs = {}, type = "text") => element("input", {
    type, attributes: {name, value, required: "", autocomplete: "off", ...attrs},
  });
  let generation = 0, server, pool, dirty, reason;
  function currentOwner() {
    const owner = billingOwnerCurrent(), token = generation;
    return () => owner() && token === generation;
  }

  function canDiscard() {
    return !dirty || window.confirm("奖池有未保存的修改。确认丢弃？");
  }

  function reset() {
    ++generation;
    pool = server = null;
    dirty = false;
    reason = "";
    byId("rc-pool").setAttribute("aria-pressed", "false");
    host().classList.add("hidden");
    host().replaceChildren();
  }

  async function show() {
    if (!isManagementOwner() || !canDiscard()) return;
    reset();
    host().classList.remove("hidden");
    byId("rc-pool").setAttribute("aria-pressed", "true");
    host().replaceChildren(hint("正在加载奖池…"));
    const current = currentOwner();
    try {
      const result = await api(path, {}, current);
      if (current()) adopt(result);
    } catch (error) {
      if (current()) host().replaceChildren(emptyState(friendlyError(error), "重新加载", show));
    }
  }

  function adopt(result, keepDraft = false) {
    server = result;
    if (!keepDraft) {
      const base = result.draft || result.live;
      pool = base ? drawPoolDraft(base) : {
        name: "喵湖映月", price: "10", daily_limit: 30, guarantee: 0,
        tiers: [{name: "涟漪", weight: 10000, equal: true, prizes: []}],
      };
      reason = "";
      dirty = false;
    }
    render();
  }

  function tiers() {
    return pool.tiers.map((tier, i) => [i, tier.name.trim() || "第 " + (i + 1) + " 档"]);
  }

  // The confirmation dialog owns a single immutable operation across retries.
  async function commit(action, payload, current) {
    const result = await write(path + "/" + action, payload, current);
    if (!current()) return;
    closeDialog(true);
    adopt(result, action === "pause" || action === "resume");
    notice({publish: "奖池已发布", pause: "奖池已暂停", resume: "奖池已恢复"}[action], "success");
  }

  function changeStatus() {
    const action = server.paused ? "resume" : "pause";
    const title = server.paused ? "恢复抽卡" : "暂停抽卡";
    const input = field("reason", "", {maxlength: 200});
    const payload = {operation_id: crypto.randomUUID(), revision: server.revision};
    popup(title, [
      strong(server.live.name), hint("当前版本 " + server.live.version),
      note(server.paused ? "恢复当前版本，沿用剩余库存。草稿不会发布。" : "暂停后停止新抽取，已入包卡片仍可使用。"),
      label("操作原因", input),
    ], "确认" + title, current => {
      payload.reason = billingReason(confirmForm());
      input.readOnly = true;
      return commit(action, payload, current);
    });
  }

  function prizeSummary(prize) {
    const b = prize.benefit;
    if (b.kind === "TOPUP" && !b.guga_amount) return "每张实收 " + formatMoney(b.cny_amount, "CNY");
    if (b.kind === "RATE" && !b.channel_name) return cardRateLines(b.rates) + " · " + b.duration_days + " 天";
    return cardSummary(b);
  }

  function poolDetails(data, preview) {
    const entries = [];
    const odds = drawOdds(data);
    for (const [i, tier] of data.tiers.entries()) {
      entries.push(strong(tier.name + " · " + tier.weight / 100 + "%"));
      for (const [j, p] of tier.prizes.entries()) {
        const b = p.benefit, {within, single} = odds.tiers[i].prizes[j];
        const qty = p.remaining ?? 0;
        const budget = b.guga_amount || b.allowance_usd;
        const stock = qty + " / " + p.stock + " 张";
        entries.push(element("div", {className: "da-review"},
          strong(cardTitles[b.kind] + " · " + prizeSummary(p)),
          hint("档内 " + drawPercent(within) + " · 单抽 " + drawPercent(single) +
            (i >= data.guarantee ? " · 保底触发时 " + drawPercent(odds.tiers[i].forced * within) : "")),
          hint(cardExpiryLabel(p) + " · 可用库存 " + stock),
          p.expiry === "fixed" && Date.parse(p.card_expires_at) <= Date.now() && note("用卡期限已过，奖池无法抽取。", true),
          qty < (i < data.guarantee ? 9 : 10) && note(qty ? "库存不足，无法十连。" : "库存已用尽，无法抽卡。", true),
          b.kind === "SUB" && hint("适用模型 " + billingModelText(b.model_ids)),
          budget && hint(b.guga_amount ? "库存总面额 " + formatGuga(cardAmountTotal(budget, qty)) :
            "库存每期总额度 " + formatUSD(cardAmountTotal(budget, qty))),
          b.kind === "TOPUP" && hint("收款参考号 " + p.receipt_ref + " · 每张实收 " + formatMoney(b.cny_amount, "CNY") +
            " · 整批实收 " + formatMoney(cardAmountTotal(b.cny_amount, p.stock), "CNY") + " · 每元 " + formatGuga(b.guga_per_cny)),
        ));
      }
    }
    return stack(strong(data.name), !preview && hint("当前版本 " + data.version),
      facts([["单抽 / 十连", formatGuga(data.price) + " / " + formatGuga(data.ten_price)],
        ["每日限额", data.daily_limit + " 抽 / 人"], ["十连保底", data.tiers[data.guarantee].name + "及以上"],
        ["保底触发概率", drawPercent(odds.trigger, 2)]]),
      hint("十连允许重复。前九张都未达标时，第十张按达标各档原概率的比例抽取。"), ...entries);
  }

  async function inventory() {
    const list = stack(hint("正在核对库存…"));
    popup("当前奖池与库存", [list]);
    const owner = currentOwner();
    const current = () => owner() && list.isConnected;
    try {
      const result = await api(path, {}, current);
      if (!current()) return;
      list.replaceChildren(poolDetails(result.live, false));
      if (server.revision !== result.revision) list.prepend(note("奖池配置已变更，请刷新后再编辑。", true));
    } catch (error) {
      if (current()) list.replaceChildren(emptyState(friendlyError(error), "重新加载", inventory));
    }
  }

  async function review(event) {
    event.preventDefault();
    const form = event.currentTarget, current = currentOwner();
    const save = event.submitter?.value === "save";
    try {
      const issue = drawPoolIssue(pool);
      if (issue) throw new Error(issue);
      const payload = {operation_id: crypto.randomUUID(), revision: server.revision, reason: billingReason(form), pool: drawPoolDraft(pool)};
      setLocalMessage(form);
      form.parentElement.inert = true;
      form.setAttribute("aria-busy", "true");
      if (save) {
        const result = await write(path + "/save", payload, current);
        if (current()) {
          adopt(result);
          notice("已保存草稿，当前奖池不受影响。", "success");
        }
        return;
      }
      const quote = await write(path + "/preview", payload, current);
      if (!current()) return;
      if (!quote.quote_token || !quote.pool) throw new Error("奖池预览不完整，请重新核对。");
      payload.quote_token = quote.quote_token;
      popup("核对发布内容", [
        poolDetails(quote.pool, true),
        note("确认后立即开放新版本。赠送卡、订阅卡和倍率卡按初始库存重新备货。充值卡按原收款参考号沿用余量，新收款须先核实。", true),
        hint("操作原因 " + payload.reason), hint("操作 ID " + payload.operation_id),
      ], "确认发布", valid => commit("publish", payload, valid), "返回修改");
    } catch (error) {
      if (current()) setLocalMessage(form, friendlyError(error) + (save && (error.network || error.status >= 500) ? " 请刷新核对草稿。" : ""));
    } finally {
      if (form.parentElement) form.parentElement.inert = false;
      form.setAttribute("aria-busy", "false");
    }
  }

  function history() {
    const input = field("operation_id", "", {required: null, maxlength: 36, placeholder: "操作 ID，留空查看全部"});
    input.setAttribute("aria-label", "按操作 ID 查询抽卡记录");
    const version = field("version", "", {required: null, maxlength: 36, placeholder: "奖池版本，留空查看全部"});
    version.setAttribute("aria-label", "按奖池版本查询抽卡记录");
    const list = stack(), current = currentOwner();
    let sequence = 0, query = "", selectedVersion = "";
    const load = async (offset = 0) => {
      const token = ++sequence;
      const valid = () => current() && token === sequence && list.isConnected;
      const params = new URLSearchParams({limit: "12", offset: String(offset)});
      if (query) params.set("operation_id", query);
      if (selectedVersion) params.set("version", selectedVersion);
      list.replaceChildren(hint("正在加载记录…"));
      try {
        const result = await api(path + "/orders?" + params, {}, valid);
        if (!valid()) return;
        list.replaceChildren();
        if (result.total) list.append(strong(`共 ${result.total} 笔 · ${result.draws} 张卡 · 扣款 ${formatGuga(result.spent)} · 触发保底 ${result.guarantees} 次`));
        for (const item of result.orders || []) {
          list.append(element("details", {className: "da-order"},
            element("summary", {}, strong((item.username || item.user_id) + " · " + item.count + " 抽 · " + formatGuga(item.total)),
              hint(formatDataTime(item.created_at) + " · " + (item.guaranteed ? "触发保底" : "常规抽取"))),
            hint("奖池 " + item.name + " · 版本 " + item.version), hint("订单 " + item.id), hint("操作 ID " + item.operation_id),
            ...item.results.map(r => hint((r.position === item.highlight ? "★ " : "") + r.position + " · " + r.tier_name + " · " +
              cardTitles[r.card.benefit.kind] + " · " + prizeSummary(r.card) + (item.guaranteed && r.position === 10 ? " · 保底" : "")))));
        }
        if (!list.childElementCount) list.append(hint("暂无抽卡记录。"));
        const pages = pager(offset, result.total, load);
        if (pages) list.append(pages);
      } catch (error) {
        if (valid()) list.replaceChildren(emptyState(friendlyError(error), "重试", () => load(offset)));
      }
    };
    const search = () => {
      query = input.value.trim();
      selectedVersion = version.value.trim();
      const uuid = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;
      if (query && !uuid.test(query) || selectedVersion && !uuid.test(selectedVersion)) {
        ++sequence;
        list.replaceChildren(note("请填写完整的操作 ID 或奖池版本。", true));
        return;
      }
      load();
    };
    for (const field of [input, version]) {
      field.addEventListener("keydown", event => { if (event.key === "Enter") { event.preventDefault(); search(); } });
    }
    popup("抽卡记录", [
      element("div", {className: "da-search"}, version, server.live && button("当前版本", () => {
        version.value = server.live.version;
        search();
      }, "secondary")),
      element("div", {className: "da-search"}, input, button("查询", search)),
      hint("★ 标记本次展示的最高档卡片。"), list]);
    load();
  }

  async function editRates(container, b) {
    const current = currentOwner();
    const valid = () => current() && container.isConnected;
    container.replaceChildren(hint("正在读取渠道…"));
    try {
      const {channels} = await fetchBillingChannels(valid);
      if (!valid()) return;
      const select = picker("channel_id", [["", "请选择渠道"], ...channels.map(c =>
        [c.id, ordinaryChannelName(c) + (c.visibility === "selected" ? " · 专属" : " · 公共")])], b.channel_id || "");
      const rates = columns();
      const refresh = () => {
        const channel = channels.find(c => c.id === select.value);
        rates.replaceChildren(...Object.entries(cardFamilyNames).map(([key, name]) => {
          const enabled = channel?.families?.[key]?.enabled && channel.model_ids?.some(id => modelFamilyGroup(id) === name);
          return fieldInput(name + " 倍率", "rate_" + key, {
            value: enabled && b.channel_id === select.value && b.rates?.[key] ? cardNumber(b.rates[key]) : "",
            required: null, disabled: enabled ? null : "", inputmode: "decimal", maxlength: 31,
            placeholder: enabled ? "例如 0.8" : "未开放",
          });
        }));
      };
      select.addEventListener("change", refresh);
      refresh();
      container.replaceChildren(label("适用渠道", select), rates,
        whole("用卡后优惠天数", "duration_days", b.duration_days || 7, 36500),
        note("至少填写一项。未获该渠道权限的成员将无法在本奖池抽卡。同渠道同模型家族的倍率卡可以同时激活，按常规倍率和有效卡中的最低倍率计费。"));
    } catch (error) {
      if (valid()) container.replaceChildren(emptyState(friendlyError(error), "重试", () => editRates(container, b)));
    }
  }

  function editPrize(tier, existing) {
    const initial = existing?.benefit || {kind: "GIFT"};
    const kind = picker("kind", Object.entries(cardTitles), initial.kind);
    const target = picker("tier", tiers(), pool.tiers.indexOf(tier));
    const benefits = stack();
    const chooseKind = () => {
      const b = initial.kind === kind.value ? initial : {};
      const amount = (title, name) => fieldInput(title, name, {
        value: b[name] ? cardNumber(b[name]) : "", inputmode: "decimal", maxlength: 25, placeholder: "0.00",
      });
      if (kind.value === "SUB") {
        benefits.replaceChildren(fieldInput("订阅名称", "name", {value: b.name || "", maxlength: 100}),
          columns(whole("每期天数", "period_days", b.period_days || 7), whole("期数（0 为无限期）", "period_count", b.period_count ?? 1, 99, 0)),
          amount("每期额度（USD）", "allowance_usd"),
          element("fieldset", {attributes: {id: "da-models", "aria-label": "适用模型"}}));
        loadFormModelPicker("da-models", "manageable", b.model_ids || [], {families: true});
      } else if (kind.value === "RATE") {
        const container = stack();
        benefits.replaceChildren(container);
        editRates(container, b);
      } else if (kind.value === "TOPUP") {
        benefits.replaceChildren(amount("每张实收（人民币）", "cny_amount"),
          fieldInput("收款参考号", "receipt_ref", {value: existing?.receipt_ref || "", maxlength: 128}),
          note("请先核实整批收款。沿用原收款参考号时，每张实收和初始库存必须与原批次一致，剩余张数和充值比例保持不变。", true));
      } else {
        benefits.replaceChildren(amount("每张赠送（Guga）", "guga_amount"));
      }
    };
    const expiry = picker("expiry", [["days", "中奖起 N 天"], ["fixed", "固定截止时间"], ["forever", "永久有效"]], existing?.expiry || "days");
    const days = whole("中奖后可用天数", "card_valid_days", existing?.card_valid_days || 30);
    const date = field("card_expires_at", "", {step: 1}, "datetime-local");
    if (existing?.card_expires_at) {
      const at = new Date(existing.card_expires_at);
      date.value = new Date(+at - at.getTimezoneOffset() * 60000).toISOString().slice(0, 19);
    }
    const until = label("截止时间（" + Intl.DateTimeFormat().resolvedOptions().timeZone + "）", date);
    const syncExpiry = () => {
      for (const [mode, control] of [["fixed", until], ["days", days]]) {
        control.classList.toggle("hidden", expiry.value !== mode);
        control.querySelector("input").disabled = expiry.value !== mode;
      }
    };
    syncExpiry();
    expiry.addEventListener("change", syncExpiry);
    kind.addEventListener("change", chooseKind);
    popup(existing ? "编辑奖品卡" : "添加奖品卡", [
      columns(label("所属档次", target), label("卡片权益", kind)), benefits,
      columns(whole("初始库存（张）", "stock", existing?.stock ?? 100, 1000), label("卡片有效期", expiry)), days, until,
      hint("卡片有效期决定最晚用卡时间。订阅和倍率优惠从确认用卡时开始计算。"),
    ], existing ? "完成修改" : "添加到草稿", () => {
      const fields = confirmForm().elements;
      if (kind.value === "RATE" && !fields.channel_id) throw new Error("请先加载渠道并选择。");
      const benefit = draftBenefit(true, fields, "da-models");
      if (benefit.kind === "SUB" && !benefit.name) throw new Error("请填写订阅名称。");
      const to = pool.tiers[Number(target.value)];
      const weight = existing && to === tier ? existing.weight : Math.max(0, 10000 - drawWeightSum(to.prizes));
      const card = {benefit, expiry: expiry.value, stock: Number(fields.stock.value), weight: to.equal ? 0 : weight};
      if (benefit.kind === "TOPUP") {
        card.receipt_ref = fields.receipt_ref.value.trim();
        if (!card.receipt_ref) throw new Error("请填写唯一收款参考号。");
      }
      if (card.expiry === "days") card.card_valid_days = Number(fields.card_valid_days.value);
      if (card.expiry === "fixed") {
        if (!(Date.parse(date.value) > Date.now())) throw new Error("截止时间须晚于当前时间。");
        card.card_expires_at = new Date(date.value).toISOString();
      }
      const i = tier.prizes.indexOf(existing);
      if (i >= 0) tier.prizes.splice(i, 1);
      to.prizes.splice(i >= 0 && to === tier ? i : to.prizes.length, 0, card);
      closeDialog(true);
      changed();
    });
    chooseKind();
  }

  function changed() {
    dirty = true;
    render();
  }

  function shiftTier(i, by) {
    const threshold = pool.tiers[pool.guarantee];
    const [moved] = pool.tiers.splice(i, 1);
    if (by) pool.tiers.splice(i + by, 0, moved);
    pool.guarantee = pool.tiers.indexOf(threshold);
    changed();
  }

  function render() {
    const {live, paused} = server;
    const heading = row(stack(strong(live ? live.name + (paused ? " · 已暂停" : " · 已发布") : "暂无已发布奖池"),
      hint(live ? "当前版本 " + live.version : "发布后，成员可在「抽卡」页参与。")),
      group(button("刷新", show, "text-button"), button("抽卡记录", history),
        live && button("核对库存", inventory),
        live && button(paused ? "恢复抽卡" : "暂停抽卡", changeStatus, paused ? "secondary" : "danger")));
    const panel = element("form", {className: "panel rc-stack da-editor", attributes: {autocomplete: "off"}});
    const title = field("name", pool.name, {maxlength: 60});
    const price = field("price", pool.price, {inputmode: "decimal", maxlength: 23});
    const daily = field("daily_limit", pool.daily_limit, {min: 10, max: 10000, step: 1}, "number");
    const ten = strong("");
    const threshold = picker("guarantee", [], pool.guarantee);
    const updateThreshold = () => {
      threshold.replaceChildren(option("请选择门槛", ""), ...tiers().map(([i, name]) => option(name + "及以上", i)));
      threshold.value = pool.guarantee < 0 ? "" : String(pool.guarantee);
    };
    updateThreshold();
    const total = strong("");
    const sync = [];
    const probability = (item, name, prompt) => {
      const control = field(name, item.weight ? item.weight / 100 : "", {
        inputmode: "decimal", maxlength: 6, "aria-label": prompt, placeholder: "0.00",
      });
      control.addEventListener("input", () => { item.weight = drawBasisPoints(control.value.trim()); });
      return element("span", {className: "da-percent"}, control);
    };
    const count = pool.tiers.reduce((n, t) => n + t.prizes.length, 0);
    const tierRows = pool.tiers.map((tier, i) => {
      const name = field("tier_name", tier.name, {maxlength: 16, "aria-label": "第 " + (i + 1) + " 档名称", placeholder: "档次名称"});
      name.addEventListener("input", () => { tier.name = name.value; updateThreshold(); });
      const mode = picker("weight_mode", [["equal", "默认均分"], ["manual", "自定义"]], tier.equal ? "equal" : "manual");
      mode.addEventListener("change", () => {
        tier.equal = mode.value === "equal";
        // Only seed custom weights on the first transition from equal mode.
        const size = tier.prizes.length;
        if (!tier.equal && !tier.prizes.some(p => p.weight)) {
          tier.prizes.forEach((p, j) => { p.weight = Math.floor(10000 / size) + Number(j < 10000 % size); });
        }
        changed();
      });
      const down = button("降级", () => shiftTier(i, -1), "text-button");
      const up = button("升级", () => shiftTier(i, 1), "text-button");
      const remove = button("移除档次", () => {
        if (!tier.prizes.length || window.confirm("确定从草稿移除此档及档内所有奖品？")) shiftTier(i, 0);
      }, "text-button da-remove");
      down.disabled = !i;
      up.disabled = i === pool.tiers.length - 1;
      remove.disabled = pool.tiers.length < 2;
      const add = button("＋ 添加奖品卡", () => editPrize(tier), "text-button");
      add.disabled = count >= 50;
      const within = hint("");
      sync.push(() => {
        const rate = tier.equal && tier.prizes.length ? 10000 : drawWeightSum(tier.prizes);
        within.textContent = "档内合计 " + rate / 100 + "%";
        within.classList.toggle("rc-soon", rate !== 10000);
      });
      const items = tier.prizes.map((p, j) => {
        const odds = strong("");
        sync.push(() => { odds.textContent = drawPrizePercent(tier, p, tier.weight / 100); });
        const qty = hint("");
        sync.push(() => {
          const low = p.stock < (i < pool.guarantee ? 9 : 10);
          qty.textContent = "初始 " + p.stock + " 张" + (low ? " · 不足十连" : "");
          qty.classList.toggle("rc-soon", low);
        });
        return element("div", {className: "da-card"},
          element("div", {}, strong(cardTitles[p.benefit.kind] + " · " + prizeSummary(p)), hint(cardExpiryLabel(p))),
          qty, label("档内", tier.equal ? strong(drawPrizePercent(tier, p)) : probability(p, "prize_weight", "第 " + (j + 1) + " 张档内概率")),
          label("单抽", odds), group(button("编辑", () => editPrize(tier, p), "text-button"),
            button("移除", () => {
              if (!window.confirm("确定从草稿移除这项奖品？")) return;
              tier.prizes.splice(j, 1);
              changed();
            }, "text-button da-remove")));
      });
      return element("div", {className: "da-tier"},
        element("div", {className: "da-rank"},
          element("span", {className: "da-rank-no", text: i + 1}),
          name, label("档次概率", probability(tier, "tier_weight", "第 " + (i + 1) + " 档概率")),
          label("档内分配", mode), group(down, up, remove)),
        ...items, row(add, within));
    });
    const addTier = button("＋ 新增档次", () => {
      pool.tiers.push({name: "", equal: true, weight: Math.max(0, 10000 - drawWeightSum(pool.tiers)), prizes: []});
      changed();
      host().querySelector(".da-tier:last-child [name=tier_name]")?.focus();
    });
    addTier.disabled = pool.tiers.length >= 8;
    const reasonField = field("reason", reason, {maxlength: 200, placeholder: "请输入本次保存或发布的原因"});
    const update = () => {
      pool.name = title.value;
      pool.price = price.value.trim();
      pool.daily_limit = Number(daily.value);
      pool.guarantee = threshold.value === "" ? -1 : Number(threshold.value);
      reason = reasonField.value;
      ten.textContent = validBillingMultiplier(pool.price) ? formatGuga(cardAmountTotal(pool.price, 10)) : "—";
      const sum = drawWeightSum(pool.tiers);
      total.textContent = "档次合计 " + sum / 100 + "%";
      total.className = sum === 10000 ? "da-ok" : "rc-soon";
      sync.forEach(fn => fn());
    };
    panel.append(row(element("h3", {text: "奖池草稿"}), total),
      element("div", {className: "da-settings"}, label("奖池名称", title), label("单抽价格（Guga）", price),
        label("十连总价", ten), label("每日抽数 / 人", daily), label("十连保底门槛", threshold)),
      hint("档次从低到高排列。十连至少一张达到或超过门槛。每日限额按北京时间重置，十连使用 10 次额度。"),
      stack(...tierRows), row(addTier, hint("最多 8 档、50 项奖品。自定义概率精确到 0.01%。")),
      label("操作原因", reasonField), element("p", {className: "form-message hidden", attributes: {role: "alert"}}),
      row(hint("保存草稿不会修改当前奖池。"), group(
        element("button", {text: "保存草稿", type: "submit", className: "secondary", attributes: {value: "save"}}),
        element("button", {text: "预览并发布", type: "submit", attributes: {value: "preview"}}))));
    update();
    panel.addEventListener("input", () => { dirty = true; setLocalMessage(panel); update(); });
    panel.addEventListener("submit", review);
    host().replaceChildren(stack(heading, panel));
  }

  return {reset, show, canDiscard};
}
