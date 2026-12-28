# 原生 Responses WebSocket 运维

`GET /v1/responses` 的 WebSocket 升级默认关闭。保持关闭时，原有 Codex 客户端仍可在收到
`426 responses_websocket_unsupported` 后改用 HTTPS/SSE。WS 仅支持已定价的 Codex 文本模型。
`POST /v1/responses`、`/compact`、独立搜索、Images、Claude 和 Gemini 保留原有传输方式。

## CPA 与 HTTPS 回退

账号开启 `websockets` 后仍可随时接受客户端的 HTTPS/SSE 请求。网关不会代发模型 POST。

| CPA 状态 | 客户端行为 |
| --- | --- |
| 凭证未启用 WS，且没有其他符合策略的原生 WS 线路 | 握手收到与关闭 WS 相同的 HTTP 426 和 `responses_websocket_unsupported`。连接建立后失去能力时按下一行处理 |
| 连接中 CPA 明确拒绝 WS，或以 `1012` 和 `upstream requires HTTP replay` 要求切换 | 收到 `status: 426` 的 WS 错误帧，随后连接以 `1008` 关闭。客户端可携带完整上下文改用 HTTPS/SSE |
| CPA 仍通过 WS 正常返回事件，包括其内部使用 HTTPS 获取的结果 | 继续使用当前 WS，沿用逐轮鉴权、账号归因和结算 |

部分 Codex 客户端收到错误帧会先重连 WS。网关将同一 Key、同一会话在 30 秒内的下一次握手
也按关闭 WS 处理，返回一次 HTTP 426。客户端若直接发起 `POST /v1/responses`，该提示随即清除。
网关只在本进程保存最多 4096 个会话摘要，优先使用 `Session-Id`，缺失时使用 `Thread-Id`，
也接受下划线拼写。缺少可用标识时，只向当前连接提示，不影响整个 Key。
普通断线或单独的 `1012` 不触发该提示。遇到执行状态不明的中断，先核对用量和工具执行结果再决定是否重试。

## 在网关设置中调整

Owner 可在「管理中心 → 系统运维 → 网关设置 → Responses WebSocket」调整开关、模型与 Key 范围、
连接上限和空闲超时。网页修改保存后无需重启。下文列出的 `GATEWAY_RESPONSES_*` 变量提供部署默认值，
每项优先使用网页保存的覆盖值。要重新使用启动时的值，请点击「恢复继承」并保存该组。

- 每次握手、每轮生成和预热都检查当前开关与名单。收紧范围后，在途轮次正常完成和结算。
  旧连接若不再符合条件，下一轮会收到 WS 错误并断开。关闭 WS 后，新握手通过身份验证仍会收到 HTTP 426。
- 总连接上限和单 Key 连接上限按网关实例统计。调低后保留现有连接，
  连接数降至上限以下才接收相应的新连接。空闲超时按建连时的设置执行，网页填写秒数。

## 混合供应商模式

| 当前生效的配置 | 行为 |
| --- | --- |
| WebSocket 总开关关闭 | 不接受 WS 升级 |
| WS 开启，`SUPPLIERS_ENABLED=false` | 仅使用 CPA 的 Codex OAuth 账号，握手前核验并连接 CPA |
| WS 开启，`SUPPLIERS_ENABLED=true`，未开混合 WS | 保留旧行为，返回 426 |
| WS 开启，`SUPPLIERS_ENABLED=true`，开启「混合供应商接入」 | 首帧通过准入后选择 OAuth 或已单独开启 WS 的外部 API Key 供应商 |

1. 升级前备份数据库，更新 Gateway 并确认迁移 `0082`（单个供应商开关）和 [`0083`（网关设置）](operations.md#网关设置0083) 成功。供应商开关默认关闭。沿用单实例及现有 `account-egress` 配置。外部供应商单独使用时无须启用 CPA OAuth 的 WS 能力。
2. 在「上游账号」或「我的供应商」找到外部 Codex 账号，组合请展开成员。只对已确认支持 [Responses WebSocket](https://developers.openai.com/api/docs/guides/websocket-mode/) 的供应商开启「Responses WebSocket」。例如 `https://api.example.com/compat/v1` 对应 `wss://api.example.com/compat/v1/responses`。模型列表或 SSE 成功无法验证 WSS。本站 Key 回环和卖家「使用自己的额度」不参与 WS。
3. 用[路由模拟器](supplier-feature-routing.md#模拟-websocket)检查目标模型和工具。原有严格分流在供应商不支持 WS 时仍生效。组合按功能唯一匹配后再核对成员开关。成员套餐必须有买家第三方授权。
4. 先按[供应商部署说明](model-suppliers.md)启用 `SUPPLIERS_ENABLED=true`。按下文「按 Key 开放」设置模型和专用测试 Key，并开启「混合供应商接入」（部署默认值由 `GATEWAY_RESPONSES_WEBSOCKET_SUPPLIERS` 控制）。实测一轮预热和两轮生成，检查同一出口和凭据只有一次 WSS 握手、无模型 POST、每轮归因和账单正确，再扩大范围。
5. 关闭某账号的开关可单独停用其 WS。换 Key、刷新模型、修改规则或改变出口后需重连。混合模式整体回滚可在「网关设置」关闭「混合供应商接入」并保存，保持 `SUPPLIERS_ENABLED=true`，确认 WS 新握手恢复 426、普通 HTTP/SSE 正常。保留迁移，回退旧二进制前须按运维手册恢复匹配备份。

混合模式下，`101` 只代表客户端与网关连接成功。首轮尚未写入业务帧时，网关可按策略更换握手失败的候选。
开始写入后不重放，续轮不换账号。升级后没有合格账号时，客户端会收到 WS 错误并断开，无法再收到 HTTP 426。
供应商路径发送 `response.create` 和 `store=false`，将已验证的 `response.append` 转成带上轮 ID 的创建事件。
供应商中断会关掉上游连接，客户端需要重连。上游可能已产生费用，请核账后再决定是否重试。

## 逐轮路由

仅使用 OAuth 且当前账号没有适用规则时，继续由 CPA 按原流程选号。

- `response.create`、`response.append` 和 `generate:false` 预热每轮都要重新准入。匹配使用别名映射后的
  目标模型及本轮实际功能。WS 属于流式 Responses，客户端省略 `stream` 时也会命中流式条件。
- 有适用的 OAuth 规则时，Gateway 在本轮可用的扣费范围内按现有严格分流、官方兜底和分配权重选号，
  只给 CPA 授权该账号。CPA 最终上报账号时，Gateway 再核对权限和规则版本。
- 同一连接后续轮次固定使用首次成功的账号和实际执行成员。更改规则或撤销授权会影响下一轮。
  原账号不再符合条件时，即使另一个账号能处理，也不会切换账号或重放本轮。请新建连接并发送完整上下文。

## 验证 OAuth 账号与出口

1. 在测试环境部署同一版本的 Gateway 和 `codex-compat`，确认「WebSocket 总开关」的生效值为关闭。
   先升级 CPA 插件再升级 Gateway。继续使用单实例，插件的内部领取、分配和归因回调需要返回持有连接的 Gateway。
2. 确认 Cloudflare 允许站点的 WebSocket，Tunnel 仍指向 `http://caddy:80`。
   Caddy 的 `reverse_proxy` 已支持 Upgrade，保留 SSE 的 `flush_interval -1`。
   无需公开 Gateway、CPA 或管理端口。Gateway 通过内网 WS 连接 CPA，
   CPA 通过账号指定的出口优先使用 WSS。OAuth、管理及调度回调仍可使用 HTTP。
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
  CPA 可能本地合成预热，所以网关停用整个 OAuth 池的 WS 能力。混合模式下合格的外部供应商仍可用。不要批量标记未经验证的账号。

## 按 Key 开放

在网页的「API Key 范围」选择「仅指定 Key」。可从本人有效的 API Key 中直接选择，也可手填专用测试 Key 的小写 UUID，每行一个。
下拉框只列出尚未添加的本人 Key。切勿填写 API Key 明文。
选择「仅指定模型」并勾选测试模型，再开启 WebSocket 总开关。核对变更后一次保存该组。
选择「全部符合条件的 Key」或「全部符合条件的模型」会扩大可用范围，选择「仅指定」则至少要填一项。

若希望在 `.env` 设置部署默认值，可参考下例。替换示例 UUID，并确认对应字段正在继承部署配置。

```dotenv
GATEWAY_RESPONSES_WEBSOCKETS=true
GATEWAY_RESPONSES_WEBSOCKET_MODELS=
GATEWAY_RESPONSES_WEBSOCKET_KEY_IDS=81f14db1-b748-4399-8b4f-f8a673fab031
GATEWAY_RESPONSES_WEBSOCKET_MAX_CONNECTIONS=64
GATEWAY_RESPONSES_WEBSOCKET_MAX_PER_KEY=4
GATEWAY_RESPONSES_WEBSOCKET_IDLE_TIMEOUT=5m
```

**环境变量中的模型列表留空或省略时，允许全部符合条件的 Codex 文本模型使用 WS**，包括以后加入价格目录的模型。
网关仍逐轮检查路由后的目标模型、用户权限、调用方 Key、计费和上游能力。图片、内部治理、Claude、Gemini 和未定价模型不在范围内。
如需限制范围，填写精确的目标模型 ID，例如 `GATEWAY_RESPONSES_WEBSOCKET_MODELS=gpt-5.4,gpt-5.4-mini`。
不支持 `*`、`family:gpt` 或带空项的列表。

**环境变量中的 Key 列表留空即对全部符合其他条件的 Key 开放**。多个 Key ID 用逗号分隔。连接数和空闲超时示例为默认值，
与每轮的请求频率、并发及计费限制分开。空闲超时按 Go 时长填写，如 `90s` 或 `5m`。

仅在修改 `.env` 时，执行配置检查并重建 Gateway 以读取新的环境变量。

```sh
./scripts/compose.sh --auto-oidc config --quiet
./scripts/compose.sh --auto-oidc up -d --no-deps gateway
```

## 验收与排障

本地测试范围、复查命令和管理界面截图见[供应商 WebSocket 验证记录](supplier-websocket-validation.md)。

- 用测试 Key 和允许的模型发起两轮请求。第一轮 `response.create` 成功后，第二轮以
  `previous_response_id` 引用刚结束的同连接响应。确认两轮都收到 `response.completed`。
  客户端收到 `101` 只能确认入口升级。确认网关没有将 WS 请求重放为模型 POST。
  在两轮之间用同一 Key 发送独立的 HTTPS/SSE 请求，确认原 WS 连接仍能续接。
- 用 Gateway 日志中的 `connection_request_id` 关联 `responses websocket turn`，逐个按
  `request_id` 核对用量、账号归因和账务。检查 `generate:false` 预热、工具调用、
  撤销 Key、断线与重连。预热也要经过准入和账号分配。若 `settlement_failed=true`、
  缺失用量或账号归因，先核账再决定是否重试。禁止记录原始帧或凭证。
- WS 每轮给用量写入和结算共留 15 秒，排空期间开始收尾的轮次为 8 秒。终态用量已写入、
  配额或账单仍为预留状态时，维护任务会调用 `RetryUnsettledRequests` 重试结算。
  该任务不会补全缺失的终态用量。若日志出现 `complete usage metadata` 错误，
  请单独按该轮 `request_id` 核实。
- 每连接只允许一轮在途，可发送 `response.interrupt` 中断。客户端只发送 JSON 文本消息，
  单条上限取 `GATEWAY_BODY_LIMIT_BYTES` 与 8 MiB 中的较小值。上游下行单条最多 16 MiB。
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
| 升级后报 `responses_websocket_unsupported` | 检查网关设置、Key 范围、凭证的 `websockets` 开关和 CPA 连接状态，按需由客户端改用 HTTPS/SSE |
| 升级后报 `supplier_egress_unavailable` | 核对供应商出口、TLS 证书和 WSS 支持，失败不会绕过指定出口 |
| 升级后报 `supplier_rate_limited` | 实际执行成员进入冷却，组合其他成员不受该次限流影响 |
| 升级后报 `ws_model_unsupported` | 检查路由后的目标是否为已定价的 Codex 文本模型。若配置了模型列表，还需核对精确 ID |
| 升级后报 `upstream_feature_unavailable` | 检查账号的 WS 能力及对目标模型、流式 Responses 及本轮工具等功能的允许和排除条件 |
| 升级后报 `upstream_resource_conflict` | 检查固定账号权限和规则是否变化，或文件等资源是否绑定到其他账号 |
| 升级后报 `previous_response_not_found` | 是否跨连接、跨模型或使用了旧响应 ID |
| 升级后报 `response_in_progress` | 等待当前轮次终态后再发下一轮 |

## 暂停与回滚

发现网关重复发送模型请求、异常预热、归因或结算偏差时，先在「网关设置」关闭「WebSocket 总开关」
并保存。只改 `.env` 无法撤销网页覆盖。不要先停 CPA，以便在途请求完成回调。

如需重建容器，Gateway 收到 SIGTERM 后拒绝新升级和新轮次，关闭空闲连接，等待在途请求 20 秒，
随后取消剩余请求并最多再等 10 秒。原有 HTTP 关停另有 30 秒，Compose 为 Gateway 预留 65 秒。
单实例重建期间可能短暂无法连接，已升级的连接不能再返回 HTTP 426。

确认新握手恢复 426，普通 HTTPS/SSE 请求正常。变更凭证、出口或更新插件前也应按此顺序排空，
操作后重新核验账号池和测试请求，再恢复灰度。
