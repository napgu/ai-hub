# 水源喵 Connect 一键接入

应用打开水源喵授权页，用户在官网确认，应用后端用一次性领取码取回专属 API Key。之后沿用原有的 Bearer 调用方式。第三方无需注册应用，也无需接触水源喵登录凭据。

**请从应用开发者的官方渠道打开应用，核对授权页上的 ID、名称和返回地址。** 首版只按 ID 区分官方和第三方，不验证请求来源。其他人可以沿用同一 ID 和名称发起请求，如果你确认，对方就能拿到同一把 Key。授权会产生账户消费风险。若误授权，请立即在水源喵「API Keys」的应用授权列表中撤销。

**应用 Key 默认可查看账号额度和汇总用量**，包括钱包、每份订阅和本人共享额度。新授权时可以关闭。复用原 Key 时保留之前的选择，用户可在「API Keys」修改。详见[查询接口与权限](usage-api.md)。

若确认时实际权限超出页面所示，授权会失败，请刷新后重新确认。将已有 Key 从仅看自身改为可查账号时，该 Key 未领取的 Connect 码同时失效。修改权限会影响已经拿到这把 Key 的所有应用实例。

## 试跑示例

在仓库根目录运行以下命令，将示例地址换成实际的水源喵公网地址（不含 `/v1`）。使用 Node.js 22 或以上版本，无需安装依赖。

```sh
node examples/connect/demo.mjs https://ai.xxx.xx
```

打开 <http://127.0.0.1:4176/>，点击「一键连接水源喵」并在官网确认。示例用 `thirdparty_connect_demo` 接入，只通过后端请求一次 `GET /v1/models` 并显示数量。它不发起推理请求，也不把 Key 保存到磁盘或发给浏览器。重复连接时，水源喵会提示复用已有 Key。测试结束后可撤销授权并按 Ctrl+C 关闭本地服务。

## 接入现有应用

复制 [connect.mjs](../examples/connect/connect.mjs) 到应用后端，配置固定的网关地址、应用信息和回调地址。下例中 `session` 是当前用户在你应用中的服务端会话。

```js
import {createClient} from "./connect.mjs";

const client = createClient({
  gateway: "https://ai.xxx.xx",
  id: "thirdparty_writer",
  name: "我的写作助手",
  redirectURI: "https://writer.example.com/return",
});

// 在用户点击连接后调用，将浏览器引导到返回的地址。
async function start(session) {
  const {url, pending} = await client.authorize();
  session.connect = pending;
  return url;
}

// 回调页将 location.hash 经同源 POST 传入此处。
async function finish(session, fragment) {
  const pending = session.connect;
  delete session.connect;
  const config = await client.exchange(pending, fragment);
  if (!config) return; // 用户取消，保留原配置。
  // 在此使用 config.base_url 和 config.api_key 初始化服务端客户端。
}
```

回调页应立即用 `history.replaceState` 清掉片段，再提交给后端，参考 [页面脚本](../examples/connect/page.js) 和 [单用户本机示例](../examples/connect/demo.mjs)。生产应用需隔离不同用户的待授权请求，校验回调提交的来源，按用户加密保存 Key，禁止在日志、地址栏或错误提示中输出 Key、领取码或验证值。Connect 不扩展[已有浏览器 CORS 策略](browser-cors.md)。

## 其他语言与手动接入

1. 在系统浏览器打开 `GET /connect/authorize`，以 URL 编码传入 `id` 和 `name`。ID 须匹配 `^[a-z][a-z0-9_]{0,63}$`。第三方 ID 须带 `thirdparty_` 前缀及非空后缀。名称为 1 至 80 个可打印字符，不能全为空白。
2. 自动回调另传 `redirect_uri`、`state`、`code_challenge`。使用 HTTPS 或本机回环 HTTP 地址，不含凭据和片段。为 `state` 和 `code_verifier` 各生成 32 个随机字节并分别做无填充 Base64URL 编码。对验证值字符串按 PKCE S256 计算 `code_challenge = BASE64URL(SHA256(code_verifier))`，同样不加填充。
3. 成功回调带 `#code=…&state=…`，取消带 `#error=access_denied&state=…`。先核对唯一的 `state`，失败或取消不兑换。无自动回调能力的客户端可只传 ID 和名称，由用户把领取码复制回可信应用。
4. 在后端向固定网关的 `POST /api/connect/exchange` 发送 JSON `{"code":"…","code_verifier":"…"}`。未提供挑战值的手动模式只传 `code`。无需登录 Cookie。成功返回 `api_key`、`base_url`（含 `/v1`）、`app_id`、`app_name` 和 `expires_at`。领取码签发后 **1 小时**内有效，只能成功领取一次。过期、失败或网络中断后请重新授权，不自动重试旧码。

## 授权管理与部署

- 每个用户的同一应用 ID 共用一把 Key。确认后可更新显示名称，不影响官方白名单。重复授权默认保留原期限，重置时填 0 表示永久，填 1 到 365 表示从本次确认起算的天数。已过期的 Key 需重置期限，已停用的 Key 需先由用户启用。
- 新 Key 默认永久有效，继承账户模型权限，不额外限制模型，也没有应用级消费限额。撤销后所有设备上的旧 Key 和未使用的关联码都失效，再次授权生成新 Key。
- Owner 可在「网关设置 → Connect 官方应用」按行维护 ID 和显示名称。官方 ID 不能使用第三方前缀。保存后，授权页、确认请求及 Key 列表使用新名单。移除某个 ID 会阻止该 ID 发起新授权，已签发的 Key 仍需单独撤销。
- `GATEWAY_CONNECT_APPS='{"baichuan_writer":"水源喵写作助手"}'` 是部署默认值的示例。变量留空表示没有官方 ID。网页「清空名单」并保存会明确移除全部官方 ID，点击「恢复继承」并保存则重新使用部署名单。
- 网关启动时应用迁移 `0077_app_authorizations.sql`。普通 Key 的应用 ID 为空，原有鉴权及用量历史不变。升级前按[运维手册](operations.md)备份，旧版程序无法直接读取升级后的数据库。

## 验证

[第三方应用首次授权（桌面）](screenshots/connect/third-party-desktop.png) · [复用原 Key（手机）](screenshots/connect/reuse-mobile.png)

- `node --test examples/connect/connect.test.mjs` 检查 SDK 的校验、取消和兑换行为。
- `go test -count=1 -run TestConnectUI ./internal/server` 同时检查授权页与 SDK。
- 设置指向临时 PostgreSQL 17 的 `TEST_DATABASE_URL` 后，运行 `go test -tags=integration -count=1 -run 'Test(AppAuthorization|OneTimeCode|ConnectHTTP)' ./internal/store ./internal/server`，覆盖并发、到期、原 Key 复用、撤销及重新授权。
- 安装 Playwright 后可运行 `node internal/server/testdata/connect_ui_browser.cjs` 复查界面并用模拟数据更新截图。
