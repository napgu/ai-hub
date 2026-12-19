// No dependencies. Keep pending in the initiating user's session, never in the redirect URL.
function base64url(bytes) {
  return btoa(String.fromCharCode(...bytes)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

function token() {
  return base64url(crypto.getRandomValues(new Uint8Array(32)));
}

function endpoint(address) {
  const url = new URL(address);
  const loopback = url.protocol === "http:" && ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
  if ((!loopback && url.protocol !== "https:") || url.username || url.password || url.href.includes("#")) {
    throw new Error("请使用 HTTPS 或本机回环地址，地址中不能包含凭据或片段。");
  }
  return url;
}

/** @param {{gateway: string, id: string, name: string, redirectURI: string}} options */
export function createClient({gateway, id, name, redirectURI}) {
  const origin = endpoint(gateway).origin;
  const redirect = endpoint(redirectURI).href;

  return {
    async authorize() {
      const state = token();
      const verifier = token();
      const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
      const url = new URL("/connect/authorize", origin);
      url.search = new URLSearchParams({
        id, name, redirect_uri: redirect, state, code_challenge: base64url(new Uint8Array(digest)),
      });
      return {url: url.href, pending: {state, verifier}};
    },

    /**
     * @param {{state: string, verifier: string}} pending
     * @param {string} fragment
     * @returns {Promise<{api_key:string,base_url:string,app_id:string,app_name:string,expires_at:string|null}|null>}
     */
    async exchange(pending, fragment) {
      const params = new URLSearchParams(fragment.slice(1));
      if (!fragment.startsWith("#") || !pending?.state || !pending.verifier ||
          params.getAll("state").length !== 1 || params.get("state") !== pending.state) {
        throw new Error("授权请求不匹配，请重新连接。");
      }
      if (params.get("error") === "access_denied" && params.getAll("error").length === 1 && !params.has("code")) {
        return null;
      }
      const code = params.get("code");
      if (!code || params.getAll("code").length !== 1 || params.has("error")) {
        throw new Error("授权结果无效，请重新连接。");
      }
      const response = await fetch(new URL("/api/connect/exchange", origin), {
        method: "POST", credentials: "omit", cache: "no-store", redirect: "error",
        headers: {"Content-Type": "application/json"}, signal: AbortSignal.timeout(15000),
        body: JSON.stringify({code, code_verifier: pending.verifier}),
      });
      if (!response.ok) throw new Error("领取失败，请重新连接。");
      const config = await response.json();
      if (config?.app_id !== id || !config.api_key || config.base_url !== origin + "/v1") {
        throw new Error("应用或网关配置不匹配。");
      }
      return config;
    },
  };
}
