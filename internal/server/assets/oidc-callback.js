"use strict";
// Consume URL data before any API request. Never retain authorization codes in
// history, storage, markup, logs, links or error messages.
const oidcParameters = new URLSearchParams(location.search);
history.replaceState(null, "", "/auth/oidc/callback");
let oidcFlowID = "";
let oidcBusy = false;
let oidcPageActive = true;
let oidcFlowKind = "";
let oidcRegistrationExpiresAt = "";
let oidcNotice = null;
let oidcCancellationID = oidcParameters.get("state") || "";
let oidcFinished = false;
let oidcGroupID = "";
let oidcGroupLogin = false;
let oidcGroupExpiry = 0;
const oidcGroup = document.getElementById("oidc-group");
const oidcGroupConfirm = document.getElementById("oidc-group-confirm");
const oidcGroupCancel = document.getElementById("oidc-group-cancel");
const oidcGroupReturn = document.getElementById("oidc-group-return");
const oidcMessage = document.getElementById("oidc-message");
const oidcPreview = document.getElementById("oidc-preview");
const oidcConfirm = document.getElementById("oidc-confirm");
const oidcCancel = document.getElementById("oidc-cancel");
const oidcRegistration = document.getElementById("oidc-registration");
const oidcRegisterForm = document.getElementById("oidc-register-form");
const oidcRegisterMessage = document.getElementById("oidc-register-message");
const oidcRegisterCancel = document.getElementById("oidc-register-cancel");
const oidcRegisterSubmit = document.getElementById("oidc-register-submit");
window.addEventListener("pagehide", () => {
  oidcPageActive = false;
  oidcFlowID = "";
  oidcNotice?.reset();
  if (oidcGroupID) {
    // A completed login stays signed in. Only discard the unused invitation.
    fetch("/auth/oidc/group/cancel", {method: "POST", credentials: "same-origin", cache: "no-store", keepalive: true,
      headers: {"Content-Type": "application/json"}, body: JSON.stringify({flow_id: oidcGroupID})}).catch(() => {});
    clearOIDCGroup();
  }
  if (!oidcFinished && oidcCancellationID) {
    // Cancel this exact lifecycle, including an exchange still completing on the server.
    fetch("/auth/oidc/cancel", {method: "POST", credentials: "same-origin", cache: "no-store", keepalive: true,
      headers: {"Content-Type": "application/json"}, body: JSON.stringify({flow_id: oidcCancellationID})}).catch(() => {});
  }
  if (!oidcFinished) {
    try { sessionStorage.removeItem("cg_oidc_reauth_return"); } catch (_) { /* Navigation metadata is optional. */ }
  }
  oidcCancellationID = "";
});
window.addEventListener("pageshow", (event) => {
  if (event.persisted) {
    oidcPreview.classList.add("hidden");
    oidcRegistration.classList.add("hidden");
    oidcGroupReturn.classList.remove("hidden");
    document.getElementById("oidc-title").textContent = "授权页面已失效";
    oidcMessage.textContent = "授权页面已失效。请返回水源喵重新发起授权。";
  }
});
async function oidcPost(path, body) {
  const response = await fetch(path, {
    method: "POST", credentials: "same-origin", cache: "no-store",
    headers: {"Content-Type": "application/json"}, body: JSON.stringify(body),
  });
  const result = await response.json();
  if (!oidcPageActive) throw new Error("授权页面已关闭，请重新开始。");
  if (!response.ok) throw Object.assign(new Error(result?.error?.message || "授权未完成。请返回水源喵重新发起授权。"), {
    status: response.status, code: result?.error?.code, flowID: result.flow_id, expiresAt: result.expires_at,
  });
  return result;
}
function oidcFail(error) {
  oidcFlowID = "";
  oidcNotice?.reset();
  oidcPreview.classList.add("hidden");
  oidcRegistration.classList.add("hidden");
  try { sessionStorage.removeItem("cg_oidc_reauth_return"); } catch (_) { /* Navigation metadata is optional. */ }
  if (oidcPageActive) {
    document.getElementById("oidc-title").textContent = "授权未完成";
    oidcMessage.textContent = error.message || "授权未完成。请返回水源喵重新发起授权。";
    if (oidcFlowKind !== "registration" || oidcGroupLogin) oidcGroupReturn.classList.remove("hidden");
  }
}

function clearOIDCGroup() {
  oidcGroupID = "";
  clearTimeout(oidcGroupExpiry);
  oidcGroup.classList.add("hidden");
  document.getElementById("oidc-group-name").textContent = "";
  document.getElementById("oidc-group-account").textContent = "";
}

// Only return to the gateway review screen. The application receives nothing
// until the user reviews and explicitly confirms the request again.
let connectReturn = "";
async function takeConnectReturn(flow) {
  try {
    const saved = JSON.parse(sessionStorage.getItem("cg_connect_return") || "null");
    sessionStorage.removeItem("cg_connect_return");
    if (!flow || (!saved?.params && !saved?.page)) return "";
    const digest = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(flow))));
    if (JSON.stringify(digest) === JSON.stringify(saved.digest)) {
      if (saved.params) return "/connect/authorize?" + new URLSearchParams(saved.params);
      return dashboardTarget(saved.page);
    }
  } catch (_) { /* Fall back to the dashboard. */ }
  return "";
}

// Build a local route from fixed paths and a single section name. Neither
// query parameters nor a caller-provided redirect URL survive authentication.
function dashboardTarget(saved, verified = false) {
  if (typeof saved?.section !== "string" || !/^[a-z][a-z-]{0,40}$/.test(saved.section)) return "";
  return (saved.manage === true ? "/manage" : "/") + (verified ? "?verified=water5" : "") + "#" + saved.section;
}

function finishLogin(result) {
  oidcFinished = true;
  oidcCancellationID = "";
  if (!oidcGroupLogin && !Object.hasOwn(result, "group_invitation")) {
    location.replace(connectReturn || "/#signed-in");
    return;
  }
  // Stay in this document. Only the clean join path may enter history.
  history.replaceState(null, "", "/join");
  // Reopening the original invitation in this tab only changes the fragment.
  // Let the normal /join document consume it and clear the address bar.
  window.addEventListener("hashchange", () => {
    if (location.hash && location.hash !== "#oidc-title") location.reload();
  });
  document.title = "确认入群 · 水源喵";
  document.getElementById("oidc-title").textContent = "申请加入群组";
  const done = document.getElementById("oidc-return");
  done.href = "/#overview";
  done.textContent = "进入控制台";
  const group = result.group_invitation;
  const remaining = Date.parse(group?.expires_at) - Date.now();
  if (!group?.group_name || !group.user?.username || !group.flow_id || !(remaining > 0) ||
      !["active", "full", "expired", "revoked"].includes(group.status)) {
    oidcMessage.textContent = "已登录，入群确认已失效。请重新打开原群组邀请链接。";
    return;
  }
  oidcGroupID = group.flow_id;
  const name = group.user.display_name || group.user.username;
  document.getElementById("oidc-group-name").textContent = `目标群组：${group.group_name}`;
  document.getElementById("oidc-group-account").textContent = `当前账号：${name}（${group.user.username}）`;
  const unavailable = {full: "名额已满", expired: "邀请已过期", revoked: "邀请已撤销"}[group.status];
  oidcMessage.textContent = "已登录，请核对群组和当前账号。";
  const guidance = unavailable ? `${unavailable}。确认时会检查已有申请，若邀请恢复可用则会提交入群申请。` :
    group.requires_approval ? "提交后需等待管理员审核。" : "确认后即可加入群组。";
  document.getElementById("oidc-group-help").textContent = `${guidance}请在 ${new Date(group.expires_at).toLocaleTimeString("zh-CN")} 前确认。`;
  oidcGroup.classList.remove("hidden");
  oidcGroupExpiry = setTimeout(() => {
    clearOIDCGroup();
    oidcMessage.textContent = "入群确认已过期，请重新打开原群组邀请链接。";
  }, remaining);
}

async function finishGroup(confirm) {
  if (!oidcPageActive || !oidcGroupID) return;
  const flowID = oidcGroupID;
  clearOIDCGroup();
  oidcMessage.textContent = confirm ? "正在处理入群申请…" : "正在取消…";
  try {
    const result = await oidcPost(confirm ? "/auth/oidc/group/confirm" : "/auth/oidc/group/cancel", {flow_id: flowID});
    if (!confirm) oidcMessage.textContent = "已取消入群，当前账号仍已登录。如需继续，请重新打开原群组邀请链接。";
    else if (result.status === "pending") oidcMessage.textContent = "入群申请已提交，请等待管理员审核。";
    else if (result.status === "approved") oidcMessage.textContent = "入群申请已通过。已处理的申请不会重复加入群组。";
    else throw new Error();
  } catch (error) {
    if (!oidcPageActive) return;
    if (error.status === 401 || error.code === "group_confirmation_invalid") {
      oidcMessage.textContent = "入群确认已失效或账号已切换，请重新打开原群组邀请链接。";
    } else if (error.code === "invitation_invalid") {
      oidcMessage.textContent = "邀请已失效或名额已满，请联系邀请人或重新打开原邀请链接。";
    } else {
      oidcMessage.textContent = "暂时无法确认处理结果，请重新打开原群组邀请链接核对。";
    }
  }
}
async function oidcFinish(action) {
  if (oidcBusy || !oidcFlowID || !oidcPageActive) return;
  oidcBusy = true;
  oidcConfirm.disabled = oidcCancel.disabled = true;
  // Confirmation is single-use even on network errors. Do not retry it.
  const flowID = oidcFlowID;
  oidcFlowID = "";
  try {
    await oidcPost(`/admin/identity-link/${action}`, {flow_id: flowID});
    oidcFinished = true;
    oidcPreview.classList.add("hidden");
    document.getElementById("oidc-title").textContent = action === "confirm" ? "绑定成功" : "绑定已取消";
    oidcMessage.textContent = action === "confirm" ? "绑定成功。你的水源喵账号和业务数据保持不变。" : "已取消绑定。";
  } catch (error) { oidcFail(error); }
}

function syncOIDCRegistrationSubmit() {
  oidcRegisterSubmit.disabled = oidcBusy || !oidcPageActive || !oidcFlowID || !oidcNotice?.ready();
}

async function oidcRegister(action) {
  if (oidcBusy || !oidcFlowID || !oidcPageActive || oidcFlowKind !== "registration") return;
  const notice = action === "create" ? oidcNotice?.value() : null;
  if (action === "create") {
    if (!notice || !oidcRegisterForm.reportValidity()) return;
    if (!(Date.parse(oidcRegistrationExpiresAt) > Date.now())) {
      oidcFail(new Error("开通授权已过期。请返回水源喵，重新通过吾水阁登录。"));
      return;
    }
  }
  oidcBusy = true;
  oidcRegisterCancel.disabled = oidcRegisterSubmit.disabled = true;
  oidcRegisterMessage.classList.add("hidden");
  const flowID = oidcFlowID;
  oidcFlowID = "";
  try {
    const result = action === "create"
      ? await oidcPost("/auth/oidc/register", {flow_id: flowID, username: oidcRegisterForm.elements.username.value,
        display_name: oidcRegisterForm.elements.display_name.value, notice})
      : await oidcPost("/auth/oidc/cancel", {flow_id: oidcCancellationID});
    if (action === "create" && !["login", "logged_in"].includes(result.status || result.result)) throw new Error("开通结果无效，请重新登录。");
    oidcFinished = true;
    oidcNotice?.reset();
    oidcRegistration.classList.add("hidden");
    if (action === "create") {
      finishLogin(result);
      return;
    }
    document.getElementById("oidc-title").textContent = "开通已取消";
    oidcMessage.textContent = "已取消开通，未创建水源喵账号。已有账号请先登录，再到「账号管理」绑定吾水阁账号。";
    if (oidcGroupLogin) oidcGroupReturn.classList.remove("hidden");
    document.getElementById("oidc-return").href = "/";
  } catch (error) {
    if (error.status === 400 && error.code === "registration_notice_required") {
      oidcFail(new Error("用户须知已更新或尚未全部确认。请返回水源喵重新登录，阅读最新版并逐项勾选确认。"));
      return;
    }
    const retryable = action === "create" && ((error.status === 400 && error.code === "invalid_profile") ||
      (error.status === 409 && error.code === "username_taken"));
    if (oidcPageActive && retryable && typeof error.flowID === "string" && error.flowID && error.flowID !== flowID &&
        error.expiresAt === oidcRegistrationExpiresAt && new Date(error.expiresAt).getTime() > Date.now()) {
      oidcFlowID = error.flowID;
      oidcBusy = false;
      oidcRegisterCancel.disabled = false;
      syncOIDCRegistrationSubmit();
      oidcRegisterMessage.textContent = error.message;
      oidcRegisterMessage.classList.remove("hidden");
    } else oidcFail(error);
  }
}
oidcGroupConfirm.addEventListener("click", () => finishGroup(true));
oidcGroupCancel.addEventListener("click", () => finishGroup(false));
oidcConfirm.addEventListener("click", () => oidcFinish("confirm"));
oidcCancel.addEventListener("click", () => oidcFinish("cancel"));
oidcRegisterCancel.addEventListener("click", () => oidcRegister("cancel"));
oidcRegisterForm.addEventListener("submit", (event) => { event.preventDefault(); oidcRegister("create"); });
(async () => {
  if (["state", "code", "error"].some((key) => oidcParameters.getAll(key).length > 1)) throw new Error("授权参数无效，请重新开始。");
  const input = {state: oidcParameters.get("state") || "", code: oidcParameters.get("code") || "", error: oidcParameters.get("error") || ""};
  for (const key of [...oidcParameters.keys()]) oidcParameters.delete(key);
  connectReturn = await takeConnectReturn(input.state);
  if (!oidcPageActive) return;
  const result = await oidcPost("/auth/oidc/complete", input);
  input.code = input.state = input.error = "";
  const status = result.status || result.result;
  if (status === "reauthenticated") {
    oidcFinished = true;
    let target = "/?verified=water5#security";
    try {
      const saved = JSON.parse(sessionStorage.getItem("cg_oidc_reauth_return") || "null");
      sessionStorage.removeItem("cg_oidc_reauth_return");
      // Only fixed same-site destinations: a dashboard section.
      target = dashboardTarget(saved, true) || target;
    } catch (_) { /* Return to account security if storage is unavailable. */ }
    location.replace(connectReturn || target);
    return;
  }
  try { sessionStorage.removeItem("cg_oidc_reauth_return"); } catch (_) { /* No authorization data is stored. */ }
  if (["login", "logged_in"].includes(status)) { finishLogin(result); return; }
  if (status === "registration_required" && result.flow_id) {
    oidcFlowID = result.flow_id;
    oidcRegistrationExpiresAt = result.expires_at;
    oidcFlowKind = "registration";
    oidcGroupLogin = result.group_login === true;
    document.getElementById("oidc-title").textContent = "设置水源喵账号资料";
    oidcMessage.textContent = oidcGroupLogin
      ? "首次使用吾水阁账号登录，请确认是否开通水源喵账号。开通后返回入群确认。"
      : "首次使用吾水阁账号登录，请确认是否开通水源喵账号。";
    document.getElementById("oidc-registration-account").textContent = `已验证吾水阁账号 ${result.masked_email || "（邮箱未提供）"}。`;
    oidcRegisterForm.elements.username.value = result.suggested_username || "";
    oidcRegisterForm.elements.display_name.value = result.suggested_display_name || "";
    const noticeHost = document.getElementById("registration-notice");
    oidcNotice = window.RegistrationNotice?.mount(noticeHost);
    if (oidcNotice) noticeHost.addEventListener("noticechange", syncOIDCRegistrationSubmit);
    else noticeHost.textContent = "用户须知加载失败。请返回水源喵重新登录。";
    syncOIDCRegistrationSubmit();
    document.getElementById("oidc-return").href = "/";
    document.getElementById("oidc-registration-expiry").textContent = `请在 ${new Date(result.expires_at).toLocaleTimeString("zh-CN")} 前完成设置，重试不会延长有效期。`;
    oidcRegistration.classList.remove("hidden");
    oidcRegisterForm.elements.username.focus();
    return;
  }
  if (result.result !== "confirm" || !result.flow_id || !result.user?.username) throw new Error("授权结果无效，请重新开始。");
  oidcFlowID = result.flow_id;
  document.getElementById("oidc-title").textContent = "确认账号绑定";
  oidcMessage.textContent = "请核对即将绑定的两个账号。绑定后，你可以使用这个吾水阁账号登录已有的水源喵账号。";
  document.getElementById("oidc-gateway-username").textContent = result.user.username;
  document.getElementById("oidc-verified-email").textContent = result.masked_email || "（邮箱未提供）";
  document.getElementById("oidc-expiry").textContent = `请在 ${new Date(result.expires_at).toLocaleTimeString("zh-CN")} 前确认，过期后需重新验证身份。如有误，请取消并重新开始。`;
  oidcPreview.classList.remove("hidden");
})().catch(oidcFail);
