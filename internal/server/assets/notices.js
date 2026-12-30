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
    heading.append(node("strong", "开通前请阅读"), progress);
    const region = node("p", "百川阁不向位于中国大陆、香港特别行政区、澳门特别行政区及台湾地区的用户提供服务。");
    const summary = node("p", "请求由本网关转发给第三方上游。正常转发不另存对话历史，本站保留必要的账号、用量、账务和安全记录。调用可能产生费用，请勿提交密钥或无权分享的资料。");
    const list = node("div", "", "notice-documents");
    const status = node("p", "", "notice-guidance");
    status.setAttribute("role", "status");
    const checks = node("div", "", "notice-checks");
    const read = new Set();
    const buttons = new Map();
    const boxes = new Map();
    let source = null;
    let active = "";
    let version = "";

    for (const [id, title] of Object.entries(titles)) {
      const button = node("button", "", "secondary");
      button.type = "button";
      button.dataset.noticeDoc = id;
      button.setAttribute("aria-haspopup", "dialog");
      button.append(node("span", title), node("span", "阅读 ›"));
      button.addEventListener("click", () => open(id));
      buttons.set(id, button);
      list.append(button);
    }
    for (const [key, text] of Object.entries(confirmations)) {
      const label = node("label");
      const box = node("input");
      box.type = "checkbox";
      box.autocomplete = "off";
      box.addEventListener("change", update);
      boxes.set(key, box);
      label.append(box, node("span", text));
      checks.append(label);
    }
    container.replaceChildren(heading, region, summary, list, status, checks);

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
    const confirm = node("button", "我已阅读");
    confirm.type = "button";
    confirm.dataset.noticeRead = "";
    const bar = node("div", "", "notice-reader-bar");
    bar.append(close, confirm);
    reader.append(title, announcement, body, bar);
    document.body.append(reader);

    function syncScroll() {
      if (!active || !reader.open || !body.querySelector("article")) return;
      const atEnd = body.scrollHeight - body.clientHeight - body.scrollTop <= 2;
      confirm.disabled = !atEnd;
      confirm.textContent = atEnd ? "我已阅读" : "请滚动至文末";
    }
    body.addEventListener("scroll", syncScroll);
    const resize = typeof ResizeObserver === "function" ? new ResizeObserver(syncScroll) : null;
    confirm.addEventListener("click", () => {
      syncScroll();
      if (!active || !reader.open || !body.querySelector("article") || confirm.disabled) return;
      read.add(active);
      reader.close();
      update();
    });

    async function open(id) {
      if (reader.open) return;
      active = id;
      resize?.disconnect();
      announcement.textContent = "";
      title.textContent = titles[id];
      body.textContent = "正在加载…";
      confirm.disabled = true;
      confirm.textContent = "我已阅读";
      reader.showModal();
      body.focus();
      source ??= loadNotices();
      const pending = source;
      try {
        const root = await pending;
        if (source !== pending || !reader.open || active !== id) return;
        const article = root.querySelector("article#" + id).cloneNode(true);
        article.removeAttribute("id");
        article.querySelector("h2").remove();
        for (const anchor of article.querySelectorAll("a")) {
          anchor.href = "/notices" + anchor.hash;
          anchor.target = "_blank";
          anchor.rel = "noopener noreferrer";
        }
        version = root.dataset.noticeVersion;
        title.textContent = titles[id] + " · v" + version;
        body.replaceChildren(article);
        body.scrollTop = 0;
        resize?.observe(body);
        resize?.observe(article);
        syncScroll();
        announcement.textContent = title.textContent + " 加载完成。" + (confirm.disabled ? "请滚动至文末。" : "");
      } catch {
        if (source !== pending || active !== id) return;
        source = null;
        if (!reader.open) return;
        body.textContent = "暂时无法加载文件，请关闭后重新打开。";
        announcement.textContent = body.textContent;
      }
    }

    function ready() {
      return read.size === buttons.size && Array.from(boxes.values()).every(box => box.checked);
    }
    function update() {
      progress.textContent = "已读 " + read.size + " / " + buttons.size;
      for (const [id, button] of buttons) {
        button.lastElementChild.textContent = read.has(id) ? "已读 ✓" : "阅读 ›";
      }
      for (const box of boxes.values()) box.disabled = read.size !== buttons.size;
      status.textContent = read.size < buttons.size ? "请逐份打开并阅读至文末，再逐项确认。" :
        ready() ? "已完成阅读和确认。" : "四份文件均已阅读，请逐项确认。";
      container.dispatchEvent(new Event("noticechange"));
    }
    function reset() {
      active = "";
      version = "";
      source = null;
      if (reader.open) reader.close();
      read.clear();
      for (const box of boxes.values()) box.checked = false;
      update();
    }
    function value() {
      if (!ready()) return null;
      return {version, documents: Object.keys(titles),
        ...Object.fromEntries(Array.from(boxes, ([key, box]) => [key, box.checked]))};
    }
    reset();
    return {ready, reset, value};
  }
  if (typeof window !== "undefined") window.RegistrationNotice = {mount};
})();
