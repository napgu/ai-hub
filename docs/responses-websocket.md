# 原生 Responses WebSocket 运维

`GET /v1/responses` 的 WebSocket 升级默认关闭。保持关闭时，原有 Codex 客户端仍可在收到
`426 responses_websocket_unsupported` 后改用 HTTPS/SSE。升级仅适用于 Codex OAuth 账号和
明确开放的 Codex 文本模型。`POST /v1/responses`、`/compact`、搜索、图片、Claude 和
Gemini 保留原有传输方式。启用 `SUPPLIERS_ENABLED` 时，Gateway 拒绝 WS 升级，以免绕过供应商分流策略。

## OAuth 功能路由

关闭 `SUPPLIERS_ENABLED` 后，Codex OAuth 账号上的功能和模型条件仍然生效。WS 不使用 API Key
供应商、供应商组合或卖家自有额度。当前请求可用的账号都没有 OAuth 规则时，继续由 CPA 按原流程选号。

- `response.create`、`response.append` 和 `generate:false` 预热每轮都要重新准入。匹配使用别名映射后的
  目标模型及本轮实际功能。WS 属于流式 Responses，客户端省略 `stream` 时也会命中流式条件。
- 有适用的 OAuth 规则时，Gateway 在本轮可用的扣费范围内按现有严格分流、官方兜底和分配权重选号，
  只给 CPA 授权该账号。CPA 最终上报账号时，Gateway 再核对权限和规则版本。
- 同一连接后续轮次固定使用首次成功的账号。更改规则或撤销授权会影响下一轮。
  原账号不再符合条件时，即使另一个账号能处理，也不会切换账号或重放本轮。请新建连接并发送完整上下文。

## 先验证账号与出口

1. 在测试环境部署同一版本的 Gateway 和 `codex-compat`，保持 `GATEWAY_RESPONSES_WEBSOCKETS=false`。
   先升级 CPA 插件再升级 Gateway。继续使用单实例，插件的内部领取、分配和归因回调需要返回持有连接的 Gateway。
2. 确认 Cloudflare 允许站点的 WebSocket，Tunnel 仍指向 `http://caddy:80`。
   Caddy 的 `reverse_proxy` 已支持 Upgrade，保留 SSE 的 `flush_interval -1`。
   无需公开 Gateway、CPA 或管理端口。Gateway 通过内网 WS 连接 CPA，
   CPA 通过账号指定的出口使用 WSS。OAuth、管理及调度回调仍可使用 HTTP。
3. 逐个核对待启用账号是否支持上游 WebSocket，并验证真实账号出口。账号池内仍有未验证的账号时，
   先在隔离的测试环境验证。保留 CPA 的 `ws-auth: true`、`response-steering: false`
   和 `plugin-only`。不要打开 `http_to_websockets`，否则可能改变普通 POST 的上游传输。

## 检查与修改 CPA 能力

在部署目录的终端定义以下函数。它通过容器回环地址调用 CPA 管理端点，
用容器内的 `printf` 和管道传递管理密钥。参数中只传账号 ID 和布尔值。
不要启用 shell 跟踪或记录请求头。

```sh
responses_ws_account() {
    ./scripts/compose.sh --auto-oidc exec -T codex-compat sh -eu -s -- "$@" <<'CPA_WS'
port=${CLIPROXY_PORT:-8317}
path=/v0/management/gateway/upstream-accounts/websocket
case "$#" in
    0) method=GET; body='' ;;
    2)
        case "$1" in *[!0-9a-f]*) exit 2 ;; esac
        test "${#1}" -eq 16 || exit 2
        case "$2" in true|false) ;; *) exit 2 ;; esac
        method=PUT
        path="$path?id=$1"
        body=$(printf '{"enabled":%s}' "$2")
        ;;
    *) exit 2 ;;
esac
key=$(tr -d '\r\n' < "$CPA_MANAGEMENT_KEY_FILE")
test -n "$key"
reply=$(
    printf '%s %s HTTP/1.1\r\nHost: 127.0.0.1:%s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s' \
        "$method" "$path" "$port" "$key" "${#body}" "$body" |
        nc -w 65 127.0.0.1 "$port"
)
unset key
printf '%s\n' "$reply"
case "$reply" in "HTTP/1.1 200 "*) ;; *) exit 1 ;; esac
CPA_WS
}

responses_ws_account
```

- 不带参数时执行 GET。检查响应中 `protocol` 等于 `responses_websocket_v1`，且 `ready` 为 `true`。
  `ready` 只表示账号池配置通过检查。真实上游是否接受 WSS，仍须发起一次测试生成确认。
- 从 Owner 的 `GET /admin/upstream-accounts` 响应中按 `accounts[].id` 核对待操作的 16 位小写十六进制账号 ID。
  排空在途请求后，设定 `ACCOUNT_ID`，执行 `responses_ws_account "$ACCOUNT_ID" true`。
  它发送 `PUT /v0/management/gateway/upstream-accounts/websocket?id=<账号ID>` 和
  `{"enabled":true}`。插件调用 CPA 本机的凭证更新接口，设置 `websockets` 并关闭
  `http_to_websockets`。确认收到 `200` 和 `{"status":"ok"}`。禁用时把参数改为 `false`。
  若收到 `409 upstream_account_draining`，请等待在途请求和会话保留的并发槽位都释放。
  会话槽位默认可在请求结束后继续保留 5 分钟。非 OAuth 或自定义 `base_url` 的账号
  会返回 `409 unsupported_credential`，无法通过此接口启用。
- 逐个配置后再次执行无参数查询。CPA 可见且未在 CPA 中禁用的 Codex 凭证至少要有一个，
  并且必须全部是已启用 WS、无自定义 `base_url` 的文件型 OAuth 凭证。仅在 Gateway
  停用某个账号或从用户组移除该账号，CPA 仍可能看见它。混有不符合条件的凭证时，
  CPA 可能本地合成预热，所以 Gateway 拒绝整个池的 WS 升级。不要批量标记未经验证的账号。

## 按 Key 开放

在 `.env` 设置下列变量。将示例 UUID 换成专用测试 Key 对应的 `api_keys.id`，
可在本人已登录的 `GET /admin/state` 响应中按 `api_keys[].id` 核对。切勿填写 API Key 明文。

```dotenv
GATEWAY_RESPONSES_WEBSOCKETS=true
GATEWAY_RESPONSES_WEBSOCKET_MODELS=gpt-5.4
GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS=81f14db1-b748-4399-8b4f-f8a673fab031
GATEWAY_RESPONSES_WEBSOCKET_MAX_CONNECTIONS=64
GATEWAY_RESPONSES_WEBSOCKET_MAX_PER_KEY=4
GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT=5m
```

模型和 Key 列表都用逗号分隔。模型必填，按路由后的精确模型 ID 判断，且必须有文本价格。
**Key 列表留空即对全部符合其他条件的 Key 开放**。连接数和空闲超时示例为默认值，
与每轮的请求频率、并发及计费限制分开。空闲超时按 Go 时长填写，如 `90s` 或 `5m`。

执行配置检查并重建 Gateway 以读取新的环境变量。

```sh
./scripts/compose.sh --auto-oidc config --quiet
./scripts/compose.sh --auto-oidc up -d --no-deps gateway
```

## 验收与排障

- 用测试 Key 和允许的模型发起两轮请求。第一轮 `response.create` 成功后，第二轮以
  `previous_response_id` 引用刚结束的同连接响应。确认两轮都收到 `response.completed`。
  客户端收到 `101` 只能确认入口升级。还要从测试上游确认同一账号经预期出口建立 WSS，
  WS 生成没有产生模型 POST。另用原有客户端验证普通 JSON 和 SSE。
- 用 Gateway 日志中的 `connection_request_id` 关联 `responses websocket turn`，逐个按
  `request_id` 核对用量、账号归因和账务。检查 `generate:false` 预热、工具调用、
  撤销 Key、断线与重连。预热也要经过准入和账号分配。若 `settlement_failed=true`、
  缺失用量或账号归因，先核账再决定是否重试。禁止记录原始帧或凭证。
- WS 每轮给用量写入和结算共留 15 秒，排空期间开始收尾的轮次为 8 秒。终态用量已写入、
  配额或账单仍为预留状态时，维护任务会调用 `RetryUnsettledRequests` 重试结算。
  该任务不会补全缺失的终态用量。若日志出现 `complete usage metadata` 错误，
  请单独按该轮 `request_id` 核实。
- 每连接只允许一轮在途，可发送 `response.interrupt` 中断。客户端只发送 JSON 文本消息，
  单条上限取 `GATEWAY_BODY_LIMIT_BYTES` 与 8 MiB 中的较小值。CPA 下行单条最多 16 MiB。
  写入超时 10 秒，心跳间隔 25 秒，每轮最长 30 分钟。每条连接最多 2048 轮。
  更换模型或达到连接限制时，新建连接并重新发送完整上下文。
- 如果客户端持续重连，核对路径精确为 `/v1/responses`，不带末尾斜杠或查询参数。
  未授权的 `Origin` 可能在访问日志中间件之前被拒绝。保持来源校验，浏览器工作台仍用 POST。

| 现象 | 建议核对 |
| --- | --- |
| 握手返回 401 或 403 | Bearer、Key 状态、用户状态及 Origin |
| 握手返回 426 | 开关、Key 范围、供应商设置、Upgrade 请求头、插件版本及 `ready` |
| 握手返回 `429 ws_connection_limit` | 全局或单 Key 连接数、是否正在停机 |
| 握手返回 `502 ws_upstream_unavailable` | Gateway 到 CPA 的网络、内部认证和升级能力 |
| 升级后报 `ws_model_unsupported` | 路由后的模型是否在允许列表中 |
| 升级后报 `upstream_feature_unavailable` | 检查 OAuth 账号对目标模型、流式 Responses 及本轮工具等功能的允许和排除条件 |
| 升级后报 `upstream_resource_conflict` | 检查固定账号权限和规则是否变化，或文件等资源是否绑定到其他账号 |
| 升级后报 `previous_response_not_found` | 是否跨连接、跨模型或使用了旧响应 ID |
| 升级后报 `response_in_progress` | 等待当前轮次终态后再发下一轮 |

## 暂停与回滚

发现 WS 生成意外转成 POST、异常预热、归因或结算偏差时，先将 `GATEWAY_RESPONSES_WEBSOCKETS`
改为 `false`，按上面的命令重建 Gateway。不要先停 CPA，以便在途请求完成回调。
Gateway 收到 SIGTERM 后拒绝新升级和新轮次，关闭空闲连接，等待在途请求 20 秒，
随后取消剩余请求并最多再等 10 秒。原有 HTTP 关停另有 30 秒，Compose 为 Gateway 预留 65 秒。
单实例重建期间可能短暂无法连接，已升级的连接不能再返回 HTTP 426。

确认新握手恢复 426，普通 HTTPS/SSE 请求正常。变更凭证、出口或更新插件前也应按此顺序排空，
操作后重新核验账号池和测试请求，再恢复灰度。
