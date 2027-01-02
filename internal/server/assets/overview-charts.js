"use strict";

// These panels always show personal usage, even for an Owner. Keep applied
// usage filters independent so a dashboard refresh cannot change an export.
globalThis.overviewCharts = (() => {
  const colors = ["var(--accent)", "var(--accent-text)", "#ba81cb", "#db9638", "#e4648b"];
  const measures = {tokens: "Token 总量", requests: "总请求数", charged_usd: "总费用"};
  const daysInWindow = 30;
  let session = null;
  let modelSequence = 0;
  let series = "tokens";
  let bound = false;

  function windowDates() {
    const today = new Date();
    return Array.from({length: daysInWindow}, (_, i) =>
      inputDate(new Date(today.getFullYear(), today.getMonth(), today.getDate() - daysInWindow + i + 1)));
  }

  function range() {
    const dates = session.dates;
    return {from: dates.at(-Number(byId("lake-days").value)), until: dates.at(-1)};
  }

  function svg(tag, attributes, ...children) {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, String(value));
    node.append(...children);
    return node;
  }

  function short(value) {
    for (const [unit, suffix] of [[1e12, "T"], [1e9, "B"], [1e6, "M"], [1e3, "K"]]) {
      if (value >= unit) return Number((value / unit).toFixed(2)) + suffix;
    }
    return Number(value.toPrecision(3)).toString();
  }

  function amount(metric, raw) {
    if (raw == null) return "—";
    if (metric === "charged_usd") return moneyPreview(raw, "USD").replace("US$", "$");
    return raw < 100000 ? formatInteger(raw) : short(raw);
  }

  function exact(metric, raw) {
    return metric === "charged_usd" ? formatUSD(raw) : formatInteger(raw);
  }

  function validUsage(row) {
    return row && [row.requests, row.tokens].every(value => Number.isSafeInteger(value) && value >= 0) &&
      typeof row.charged_usd === "string" && /^\d+(?:\.\d{1,12})?$/.test(row.charged_usd);
  }

  function openRecords(control, period, model) {
    if (!session?.current()) return;
    return runButton(control, () => openUsageRecords(null, period, model), "加载中…");
  }

  function card(index, icon, label, href) {
    return element("a", {className: "lake-card lake-stat stat-" + index, attributes: {href}},
      element("div", {className: "lake-label"}, element("i", {}, lakeIcon(icon)), label));
  }

  function balance(detail) {
    const link = card(0, "wallet", "账户余额", "/balance");
    const raw = String(detail?.cash_balance_usd ?? detail?.account?.cash_balance_usd ?? "");
    const preview = moneyPreview(raw, "Guga");
    const wave = element("div", {className: "lake-wave", attributes: {"aria-hidden": true}});
    for (let i = 0; i < 7; i++) {
      const line = svg("svg", {viewBox: "0 0 110 55"}, svg("path", {
        d: "M0 39 Q24 " + i * 4 + " 51 22 T110 " + i * 3, fill: "none", stroke: "currentColor",
      }));
      line.style.bottom = i * 3 + "px";
      wave.append(line);
    }
    link.append(
      element("strong", {text: preview?.replace(currencyPrefix("Guga"), "") ?? "—",
        attributes: {title: formatGuga(raw)}}, element("small", {text: "Guga"})),
      element("div", {className: "lake-charge", text: "余额明细"}, lakeIcon("arrow-right")), wave,
    );
    const host = byId("lake-stats");
    if (host.firstElementChild) host.firstElementChild.replaceWith(link);
    else host.append(link);
  }

  // The same monotone-between-samples curve is used for sparklines and the
  // main plot. Control points never introduce a peak outside the actual data.
  function line(points, name, color, bottom) {
    let d = "M" + points[0].join(" ");
    for (let i = 1; i < points.length; i++) {
      const [x, y] = points[i], [a, b] = points[i - 1], step = (x - a) * .38;
      d += " C" + [a + step, b, x - step, y, x, y].join(" ");
    }
    return svg("g", {},
      svg("defs", {}, svg("linearGradient", {id: name, x1: 0, y1: 0, x2: 0, y2: 1},
        svg("stop", {"stop-color": color, "stop-opacity": .23}),
        svg("stop", {offset: 1, "stop-color": color, "stop-opacity": 0}))),
      svg("path", {d: d + " V" + bottom + " H0 Z", fill: "url(#" + name + ")"}),
      svg("path", {d, fill: "none", stroke: color, "stroke-linecap": "round",
        "stroke-width": color === "currentColor" ? 2 : 2.6, "vector-effect": "non-scaling-stroke"}));
  }

  function metricCard(index, icon, label, metric) {
    const link = card(index, icon, label, "/usage");
    const rows = session?.rows;
    if (!rows) {
      link.append(element("strong", {text: "—"}), element("div", {className: "lake-change", text: session?.message}));
      return link;
    }
    const raw = rows.at(-1)[metric];
    const previous = Number(rows.at(-2)[metric]);
    const delta = element("div", {className: "lake-change", text: "较昨日"});
    if (!previous || Number(raw) === previous) {
      delta.append(Number(raw) === previous ? "持平" : "新增");
    } else {
      const change = Number(raw) / previous - 1;
      const percent = Math.abs(change) > 99.99 ? ">9999%" : formatPercent(Math.abs(change));
      delta.append(element("b", {className: change > 0 ? "rise" : "fall",
        attributes: {"aria-label": (change > 0 ? "增长" : "下降") + percent}},
        lakeIcon(change > 0 ? "arrow-up" : "arrow-down"), percent));
    }
    const values = rows.slice(-14).map(row => Number(row[metric]));
    const min = Math.min(...values), span = Math.max(...values) - min;
    const points = values.map((v, i) => [i * 8, span ? 35 - (v - min) / span * 31 : 25]);
    link.append(element("strong", {text: amount(metric, raw), attributes: {title: exact(metric, raw)}}), delta,
      svg("svg", {class: "micro", viewBox: "0 0 106 50", preserveAspectRatio: "none", "aria-hidden": true},
        line(points, "micro-" + metric, "currentColor", 50)));
    const today = session.dates.at(-1);
    link.addEventListener("click", event => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
      event.preventDefault();
      openRecords(link, {from: today, until: today});
    });
    return link;
  }

  function stats() {
    const host = byId("lake-stats");
    host.replaceChildren(host.firstElementChild,
      metricCard(1, "activity", "今日请求", "requests"),
      metricCard(2, "layers", "今日 Token", "tokens"),
      metricCard(3, "coins", "今日费用", "charged_usd"));
  }

  function dot(color) {
    const node = element("i");
    node.style.backgroundColor = color;
    return node;
  }

  // Text, including model ids, is always appended as text nodes. The server
  // limits its model response, but the supplied total spans all models.
  function slices(result, metric) {
    const total = result.total[metric];
    const ranked = result.models.filter(row => Number(row[metric]) > 0)
      .sort((a, b) => Number(b[metric]) - Number(a[metric]));
    if (!result.truncated && ranked.length <= colors.length) return ranked;
    const shown = ranked.slice(0, colors.length - 1);
    const rest = decimalUnits(total) - decimalUnits(sumDecimals(shown.map(row => row[metric])));
    if (rest > 0n) shown.push({model: null, [metric]: metric === "charged_usd" ? decimalString(rest) : Number(decimalString(rest))});
    return shown;
  }

  function modelMessage(text) {
    const wheel = byId("lake-wheel"), list = byId("lake-slices");
    wheel.replaceChildren();
    list.replaceChildren();
    wheel.classList.toggle("hidden", Boolean(text));
    list.classList.toggle("hidden", Boolean(text));
    const host = wheel.parentElement;
    host.querySelector("p")?.remove();
    if (text) host.append(element("p", {className: "muted", text, attributes: {role: "status"}}));
  }

  function drawModels() {
    const result = session?.models;
    if (!result) return;
    const metric = byId("lake-measure").value;
    const raw = result.total[metric], total = Number(raw);
    const days = byId("lake-days").value;
    byId("lake-period").textContent = "近 " + days + " 天 · " + (result.truncated ? "超过 " : "") + result.models.length + " 个模型";
    if (!total) {
      modelMessage(!result.total.requests ? "这段时间还没有请求。" : metric === "tokens" ? "暂无 Token 用量。" : "暂无已结算扣款。");
      return;
    }
    modelMessage("");
    const ring = svg("svg", {viewBox: "0 0 180 180", "aria-hidden": true});
    const value = element("strong"), caption = element("span");
    function focus(row, selected) {
      const number = row ? row[metric] : raw;
      value.textContent = amount(metric, number);
      value.title = exact(metric, number);
      caption.textContent = row ? "占比 " + formatSharePercent(number, total) : measures[metric];
      Array.from(ring.children).forEach((circle, i) => { circle.style.opacity = !row || i === selected ? 1 : .22; });
    }
    const shown = slices(result, metric);
    let offset = 0;
    shown.forEach((row, i) => {
      const fraction = sharePercent(row[metric], total);
      const arc = fraction - (shown.length === 1 ? 0 : Math.min(.62, fraction / 4));
      ring.append(svg("circle", {cx: 90, cy: 90, r: 75, pathLength: 100, stroke: colors[i], fill: "none",
        "stroke-width": 23, "stroke-dasharray": arc + " " + (100 - arc), "stroke-dashoffset": -offset}));
      offset += fraction;
      const label = row.model === null ? "其他模型" : row.model || "未知模型";
      const button = element("button", {type: "button", className: "lake-slice",
        attributes: {title: label + " · " + exact(metric, row[metric])}},
        dot(colors[i]), element("span", {text: label}), element("b", {text: formatSharePercent(row[metric], total)}));
      for (const name of ["mouseenter", "focus"]) button.addEventListener(name, () => focus(row, i));
      for (const name of ["mouseleave", "blur"]) button.addEventListener(name, () => focus());
      if (row.model) button.addEventListener("click", () => openRecords(button, range(), row.model));
      else button.setAttribute("aria-disabled", "true");
      byId("lake-slices").append(button);
    });
    focus();
    byId("lake-wheel").replaceChildren(ring, element("div", {}, value, caption));
  }

  async function loadModels() {
    if (!session?.current()) return;
    const seq = ++modelSequence;
    const current = () => seq === modelSequence && session?.current();
    const {from, until} = range();
    const query = new URLSearchParams({scope: "self", from: localDateBoundary(from), until: localDateBoundary(until, true)});
    session.models = null;
    modelMessage("正在加载模型用量…");
    byId("lake-period").textContent = "近 " + byId("lake-days").value + " 天";
    try {
      const result = await api("/admin/usage/models?" + query, undefined, current);
      if (!current()) return;
      if (!validUsage(result.total) || !Array.isArray(result.models) ||
          !result.models.every(row => validUsage(row) && typeof row.model === "string")) {
        throw new Error("模型用量数据不可用。");
      }
      session.models = result;
      drawModels();
    } catch (error) {
      if (current()) modelMessage("模型用量加载失败，请刷新重试。");
    }
  }

  function drawTrend() {
    const graph = byId("lake-graph"), legend = byId("lake-legend");
    graph.onpointermove = graph.onpointerdown = graph.onpointerleave = graph.onblur = graph.onkeydown = null;
    legend.replaceChildren();
    if (!session?.rows) {
      graph.replaceChildren(element("p", {className: "muted", text: session?.message, attributes: {role: "status"}}));
      return;
    }
    const days = Number(byId("lake-days").value);
    const rows = session.rows.slice(-days);
    const fields = series === "tokens" ? [["input_tokens", "输入 Token"], ["output_tokens", "输出 Token"]] :
      [[series, series === "requests" ? "请求次数" : "实际费用（美元）"]];
    const max = Math.max(...rows.flatMap(row => fields.map(([key]) => Number(row[key]))));
    // Entirely idle accounts should still have a finite scale and a baseline.
    const step = max ? Math.max(series === "charged_usd" ? 1e-12 : 1, 10 ** Math.floor(Math.log10(max / 4))) : 1;
    const top = Math.max(1, Math.ceil(max / (4 * step))) * 4 * step;
    const width = Math.max(150, graph.clientWidth - 46), height = 165;
    const x = index => width * index / (days - 1);
    const y = value => height * (1 - value / top);
    const canvas = svg("svg", {viewBox: "0 0 " + width + " " + height, preserveAspectRatio: "none", "aria-hidden": true});
    const axis = element("div", {className: "lake-y"});
    const dates = element("div", {className: "lake-x"});
    for (let i = 0; i <= 4; i++) {
      const label = element("span", {text: short(top * (1 - i / 4))});
      label.style.top = i * 25 + "%";
      axis.append(label);
      canvas.append(svg("path", {d: "M0 " + height * i / 4 + " H" + width, stroke: "var(--line)", "stroke-dasharray": "4 4"}));
    }
    const stepDays = Math.ceil(days / (width < 250 ? 4 : 7));
    rows.forEach((row, i) => {
      if (i !== days - 1 && (i % stepDays || days - 1 - i < stepDays / 2)) return;
      const label = element("span", {text: row.date.slice(5).replace("-", "/")});
      label.style.left = i * 100 / (days - 1) + "%";
      dates.append(label);
    });
    fields.forEach(([key, name], i) => {
      const marker = element("i");
      marker.style.setProperty("--c", colors[i]);
      legend.append(element("span", {}, marker, name));
      const points = rows.map((row, index) => [x(index), y(Number(row[key]))]);
      canvas.append(line(points, "lake-fill-" + i, colors[i], height));
      if (days <= 14) {
        for (const [cx, cy] of points) canvas.append(svg("circle", {cx, cy, r: 3.4, stroke: colors[i], "stroke-width": 2, fill: "var(--surface)"}));
      }
    });
    const pin = element("div", {className: "lake-pin"});
    const tip = element("div", {className: "lake-tip", attributes: {role: "status"}});
    const plot = element("div", {className: "lake-plot"}, canvas, dates, pin, tip);
    tip.hidden = pin.hidden = true;
    graph.replaceChildren(axis, plot);
    let index = days - 1;
    function inspect(i) {
      index = Math.max(0, Math.min(days - 1, i));
      const row = rows[index], position = index / (days - 1);
      pin.hidden = tip.hidden = false;
      tip.replaceChildren(row.date, ...fields.map(([key, name], j) =>
        element("div", {}, dot(colors[j]), name, element("b", {text: exact(key, row[key])}))));
      pin.style.left = position * 100 + "%";
      tip.style.left = Math.max(0, Math.min(plot.clientWidth - tip.offsetWidth, plot.clientWidth * position - tip.offsetWidth / 2)) + "px";
    }
    graph.onpointerdown = graph.onpointermove = event => {
      if (plot.clientWidth) inspect(Math.round((event.clientX - plot.getBoundingClientRect().left) / plot.clientWidth * (days - 1)));
    };
    graph.onblur = graph.onpointerleave = () => { tip.hidden = pin.hidden = true; };
    graph.onkeydown = event => {
      if (event.key === "Escape") graph.onblur();
      if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
        event.preventDefault();
        inspect(index + (event.key === "ArrowRight" ? 1 : -1));
      }
    };
  }

  function selectSeries(metric) {
    series = metric;
    for (const button of all("[data-series]")) button.setAttribute("aria-pressed", String(button.dataset.series === metric));
    drawTrend();
  }

  function bind() {
    if (bound) return;
    bound = true;
    for (const button of all("[data-series]")) button.addEventListener("click", () => selectSeries(button.dataset.series));
    byId("lake-days").addEventListener("change", () => {
      drawTrend();
      loadModels();
    });
    byId("lake-measure").addEventListener("change", drawModels);
    if (typeof ResizeObserver !== "undefined") {
      new ResizeObserver(() => {
        if (session?.rows && byId("lake-graph").clientWidth) drawTrend();
      }).observe(byId("lake-graph"));
    }
  }

  async function loadTrend() {
    const {dates, current} = session;
    const query = new URLSearchParams({scope: "self"});
    for (const date of dates) query.append("boundary", localDateBoundary(date));
    query.append("boundary", localDateBoundary(dates.at(-1), true));
    try {
      const {daily} = await api("/admin/usage/trend?" + query, undefined, current);
      if (!current()) return;
      if (!Array.isArray(daily) || daily.length !== dates.length ||
          !daily.every(row => validUsage(row) && [row.input_tokens, row.output_tokens].every(n => Number.isSafeInteger(n) && n >= 0))) {
        throw new Error("逐日用量数据不可用。");
      }
      session.rows = daily.map((row, i) => ({...row, date: dates[i]}));
    } catch (error) {
      if (!current()) return;
      session.message = "用量加载失败";
    }
    stats();
    drawTrend();
  }

  function load(current) {
    if (isManagePage() || !current()) return;
    bind();
    const next = {dates: windowDates(), message: "正在加载…", current: () => next === session && current()};
    session = next;
    balance(null);
    stats();
    drawTrend();
    return Promise.all([loadTrend(), loadModels()]);
  }

  function reset() {
    session = null;
    modelSequence++;
    byId("lake-stats").replaceChildren();
    byId("lake-days").value = "7";
    byId("lake-measure").value = "requests";
    byId("lake-period").textContent = "";
    modelMessage("");
    selectSeries("tokens");
  }

  return {load, reset, balance};
})();
