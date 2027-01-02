"use strict";

// Shared by the invitation and OIDC pages. Acknowledgements live only for the
// current form. The document and its version always come from the same response.
(() => {
  const titles = {
    terms: "用户服务协议",
    privacy: "隐私与数据处理说明",
    providers: "上游服务与风险提示",
    billing: "计费与退款说明",
  };
  const confirmations = {
    region_confirmed: "我确认本人目前不在上述限制地区，并承诺不在限制地区使用本服务，也不帮助他人规避限制。",
    terms_accepted: "我已阅读并同意《用户服务协议》及《计费与退款说明》。",
    privacy_acknowledged: "我已阅读《隐私与数据处理说明》和《上游服务与风险提示》，了解请求内容将发送给第三方上游服务商。",
  };

  function node(tag, text, className) {
    const el = document.createElement(tag);
    if (text) el.textContent = text;
    if (className) el.className = className;
    return el;
  }

  async function loadNotices() {
    const response = await fetch("/notices", {credentials: "omit", redirect: "error", referrerPolicy: "no-referrer"});
    if (!response.ok) throw new Error();
    const page = new DOMParser().parseFromString(await response.text(), "text/html");
    const root = page.querySelector("main[data-notice-version]");
    if (!root?.dataset.noticeVersion) throw new Error();
    for (const [id, title] of Object.entries(titles)) {
      const article = root.querySelector("article#" + id);
      if (article?.querySelector("h2")?.textContent.trim() !== title || !article.querySelector("p")?.textContent.trim()) {
        throw new Error();
      }
    }
    return root;
  }

  function mount(container) {
    const progress = node("span");
    progress.setAttribute("role", "status");
    const heading = node("div", "", "notice-heading");
    const label = node("strong", "用户须知");
    const version = node("small", "", "notice-version");
    label.append(version);
    heading.append(label, progress);
    const ticks = node("div", "", "notice-progress");
    ticks.setAttribute("aria-hidden", "true");
    const region = node("p", "水源喵不向位于中国大陆、香港特别行政区、澳门特别行政区及台湾地区的用户提供服务。", "flow-caution");
    const summary = node("p", "请求由本网关转发给第三方上游。正常转发不另存对话历史，本站保留必要的账号、用量、账务和安全记录。调用可能产生费用，请勿提交密钥或无权分享的资料。");
    const list = node("div", "", "notice-documents");
    const status = node("p", "", "notice-guidance");
    status.setAttribute("role", "status");
    const retry = node("button", "重新加载须知", "secondary");
    retry.type = "button";
    retry.addEventListener("click", ensureNotices);
    const checks = node("div", "", "notice-checks");
    const boxes = new Map();
    let source = null;
    let pending = null;
    let failed = false;
    let active = "";

    for (const [id, title] of Object.entries(titles)) {
      const button = node("button", "", "secondary");
      button.type = "button";
      button.dataset.noticeDoc = id;
      button.setAttribute("aria-haspopup", "dialog");
      const arrow = node("span", "›");
      arrow.setAttribute("aria-hidden", "true");
      button.append(node("span", title), arrow);
      button.addEventListener("click", () => open(id));
      list.append(button);
    }
    for (const [key, text] of Object.entries(confirmations)) {
      const label = node("label");
      const box = node("input");
      box.type = "checkbox";
      box.autocomplete = "off";
      box.addEventListener("change", () => {
        if (box.checked && !source && !pending) ensureNotices();
        else update();
      });
      boxes.set(key, box);
      ticks.append(node("span"));
      label.append(box, node("span", text));
      checks.append(label);
    }
    container.replaceChildren(heading, ticks, region, summary, list, status, retry, checks);

    const reader = node("dialog");
    reader.id = "notice-reader";
    reader.setAttribute("aria-labelledby", "notice-reader-title");
    const title = node("h2");
    title.id = "notice-reader-title";
    const announcement = node("span", "", "sr-only");
    announcement.setAttribute("role", "status");
    const body = node("div");
    body.id = "notice-reader-body";
    body.tabIndex = 0;
    body.setAttribute("role", "region");
    body.setAttribute("aria-labelledby", title.id);
    const close = node("button", "关闭", "secondary");
    close.type = "button";
    close.dataset.noticeClose = "";
    close.addEventListener("click", () => reader.close());
    const bar = node("div", "", "notice-reader-bar");
    bar.append(close);
    reader.append(title, announcement, body, bar);
    document.body.append(reader);

    // Checking a box and viewing a document share the same versioned snapshot.
    // A reset invalidates pending reads as well as the previous confirmations.
    async function ensureNotices() {
      if (source || pending) return;
      failed = false;
      const request = loadNotices();
      pending = request;
      update();
      try {
        const root = await request;
        if (pending !== request) return;
        source = root;
      } catch {
        if (pending !== request) return;
        failed = true;
      }
      pending = null;
      update();
      if (reader.open) renderDocument();
    }

    function open(id) {
      if (reader.open) return;
      active = id;
      announcement.textContent = "";
      title.textContent = titles[id];
      body.textContent = "正在加载…";
      reader.showModal();
      body.focus();
      if (source) renderDocument();
      else ensureNotices();
    }

    function renderDocument() {
      if (!source) {
        body.textContent = "暂时无法加载文件，请关闭后重试。";
        announcement.textContent = body.textContent;
        return;
      }
      const article = source.querySelector("article#" + active).cloneNode(true);
      article.removeAttribute("id");
      article.querySelector("h2").remove();
      for (const anchor of article.querySelectorAll("a")) {
        anchor.href = "/notices" + anchor.hash;
        anchor.target = "_blank";
        anchor.rel = "noopener noreferrer";
      }
      title.textContent = titles[active] + " · v" + source.dataset.noticeVersion;
      body.replaceChildren(article);
      body.scrollTop = 0;
      announcement.textContent = title.textContent + " 加载完成。";
    }

    function ready() {
      return Boolean(source) && Array.from(boxes.values()).every(box => box.checked);
    }
    function update() {
      const confirmed = Array.from(boxes.values()).filter(box => box.checked).length;
      progress.textContent = "已确认 " + confirmed + " / " + boxes.size;
      version.textContent = source ? "v" + source.dataset.noticeVersion : "";
      Array.from(ticks.children).forEach((tick, index) => tick.classList.toggle("filled", index < confirmed));
      retry.classList.toggle("hidden", !failed);
      status.textContent = failed ? "用户须知加载失败，请重试。" :
        pending ? "正在加载用户须知…" :
        ready() ? "已完成确认。" : "请阅读用户须知并逐项勾选确认。";
      container.dispatchEvent(new Event("noticechange"));
    }
    function reset() {
      active = "";
      pending = null;
      source = null;
      failed = false;
      if (reader.open) reader.close();
      for (const box of boxes.values()) box.checked = false;
      update();
    }
    function value() {
      if (!ready()) return null;
      return {version: source.dataset.noticeVersion, documents: Object.keys(titles),
        ...Object.fromEntries(Array.from(boxes, ([key, box]) => [key, box.checked]))};
    }
    reset();
    return {ready, reset, value};
  }
  if (typeof window !== "undefined") window.RegistrationNotice = {mount};
})();
