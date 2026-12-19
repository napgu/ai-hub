"use strict";
const button = document.querySelector("button");
const statusText = document.querySelector('[role="status"]');

async function connect(fragment) {
  button.disabled = true;
  statusText.textContent = fragment ? "正在验证连接…" : "正在前往百川阁…";
  try {
    const response = await fetch(fragment ? "/finish" : "/start", {
      method: "POST", body: fragment, cache: "no-store", redirect: "error",
    });
    if (!response.ok) throw new Error();
    const result = await response.text();
    if (fragment) statusText.textContent = result;
    else location.assign(result);
  } catch {
    statusText.textContent = "连接未完成，请检查网关地址后重新连接。";
  } finally {
    button.disabled = false;
  }
}

button.addEventListener("click", () => connect(""));
if (location.hash) {
  const fragment = location.hash;
  history.replaceState(null, "", "/");
  connect(fragment);
} else {
  button.disabled = false;
}
