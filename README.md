# 百川阁

> 众源成流，聚流成渊。

基于 Codex Gateway 的 AI 模型聚合网关。开启商城后，成员可以接入自己的上游账号与供应商并发布套餐，其他用户在一处购买和使用。
卖家页（我的供应商、我的出口、我的套餐）的副标语是“你出水源，我来汇流”，买家页（选购套餐）的副标语是
“一处接入，百家模型”。品牌升级的范围与验证见[品牌升级验证](docs/brand-upgrade-validation.md)。

用户中心提供[选购套餐、我的订阅和账户余额](docs/subscription-center.md)等个人功能。Owner 登录后默认进入管理中心 `/manage`，可以从页头切换回用户中心。成员也可以在管理中心维护自己的供应商、出口和套餐。

网页采用百川阁水墨主题。登录页与控制台概览共享山水插画，其他页面以水纹、纸色和墨绿延续同一风格。
支持浅色、深色及跟随系统，并记住显示偏好。桌面和手机预览见[水墨界面与验证](docs/ink-ui-validation.md)。
[早期主题验证](docs/shuiyuan-ui-validation.md)和[控制台界面优化记录](docs/ui-polish-validation.md)保留了此前的版本。

浏览器身份支持邀请制 Passkey 或“用户名 + 密码”注册与登录。每个用户可持有
多枚 Passkey 和一个 Argon2id 密码凭据，可在“账号管理”添加另一种登录方式。
密码使用 64 MiB、3 轮、并行度 2 的 Argon2id；在线尝试受 IP、路径和用户名
摘要限流保护。

账号恢复可选择新增 Passkey 或设置新密码。恢复会撤销旧会话、轮换恢复码，但保留未被选择替换的现有登录方式；API Key 不会自动停用或删除。

面向单台公网 VPS、单个订阅者自有客户端的 Codex Responses 网关。它在本地
Codex CLI 与内部 Codex 兼容层之间增加 API Key、项目归属、持久化限额、
纯元数据统计、Passkey 身份管理和安全审计。

> [!WARNING]
> 当前项目已完成代码与可丢弃环境中的自动化部署验收，但真实域名、Passkey 和
> ChatGPT Pro 设备码登录仍需在目标 VPS 上人工验收。在完成这些步骤前尚不应
> 直接用于生产，见[当前状态](#当前状态2026-08-20)。

Codex 的文件读取、命令执行和代码修改仍发生在客户端本地。Gateway 不保存
提示词、源代码或模型回复，也不会在 Pro 凭证失效时自动回退到 Platform API。

## 架构

```text
本地 Codex CLI
      │ HTTPS + API Key
      ▼
Cloudflare Edge
      │ Cloudflare Tunnel；服务器无 80/443 入站
      ▼
 cloudflared
      │ 内部 HTTP
      ▼
    Caddy
      │
      ▼
  Go Gateway ───────────── PostgreSQL 17
      │                     身份、配额、审计和 usage 元数据
      │ 内部固定凭证
      ▼
  CLIProxyAPI v8.1.35 + Gateway 插件
      │ 每个凭证显式出口；无直接互联网路由
      ▼
  Squid 域名白名单出口
      │
      └─────────────────── OpenAI / Google 精确域名:443
```

Compose 中的服务职责如下：

| 服务 | 职责 | 宿主机端口 |
| --- | --- | --- |
| `cloudflared` | 唯一公网入口的出站 Tunnel connector | 无 |
| `caddy` | 内部反向代理、安全头、64 MiB 请求上限和 SSE 刷新 | 无 |
| `gateway` | 身份、Key、配额、统计、管理界面及固定 Responses / Gemini 代理 | 无 |
| `postgres` | 持久化身份、配额、usage、审计和告警元数据 | 无 |
| `codex-compat` | 未修改的 CLIProxyAPI 加 Gateway 插件，在同一进程中维护 Codex/Claude/Antigravity OAuth、刷新和模型执行 | 无 |
| `egress-allowlist` | 只允许目标域名的 443 CONNECT 出口 | 无 |
| `account-egress` | 按账号应用 Mihomo 出站节点 | 无 |

所有服务均不发布宿主机端口。`cloudflared` 只通过出站连接接入 Cloudflare，
Caddy、Gateway、PostgreSQL 和 sidecar 位于 Docker `internal` 网络；只有
`cloudflared` 和出口代理分别连接其所需的外部网络。OAuth volume 只挂载给
sidecar，不进入数据库或备份。

## 核心能力

### 控制台操作

- 侧栏可按组收起。搜索功能名或关键词，按 Enter 打开首个匹配项，按 Esc 清空搜索。
  搜索和快捷入口只显示当前身份可用的功能。长页面可直接打开菜单或返回顶部。
- 手机上点左上角打开分组菜单。搜索框固定在顶部，工作区切换入口在概览旁边，
  账号管理和退出在菜单底部。重新打开时会滚到当前页面对应的入口。
  可查看[手机布局对比和验证记录](docs/mobile-ui-validation.md)。
- 群组成员、批量账务、模型权限和账号权限页面会列出当前可见和被筛选隐藏的选择。
  筛选不会自动取消勾选。提交前请展开完整名单，按需取消隐藏选择或清空后重选。
- 界面设置、网关设置、套餐编辑和权限管理的未保存改动仅保留在本页。刷新或离开前浏览器可提示确认。
  套餐版本冲突时可对照本次提交和最新内容，权限冲突时须重新读取并复核。
  单独修改限购数也会核对原值，未改动的限购数会沿用服务器值。
- 概览中近似金额以 ≈ 标记，极小金额以范围表示。点击金额可查看并复制完整数值。
  显示精度不影响扣款、计费或导出。

### 身份与凭证

- 支持 Passkey 和密码的邀请制身份系统；Owner 初始化链接只能从 SSH 终端生成。
- Owner 可创建自定义有效期、人数上限和审核流程的注册或群组邀请码，见[邀请管理](docs/invitations.md)。
- 可发现 Passkey 登录、多 Passkey、WebAuthn RP/Origin 校验及 challenge 防重放。
- Owner 和成员可在“账号管理”开启[敏感操作二次验证](docs/profile.md#敏感操作二次验证)。
  **新账号和升级后的已有账号均默认关闭，包括 Owner。** 建议 Owner 升级后立即开启。
  开启后，创建、查看或修改 API Key 有效期、管理邀请、修改用户名等敏感操作及关闭开关
  都要求当前会话在 5 分钟内验证过身份。
- 每批生成 10 个一次性恢复码；Owner 可签发恢复邀请。
- Owner 与普通会员可在“账号管理”修改[个人资料](docs/profile.md)。改名后旧名立即释放。SSO 新账号开通时用户名默认建议由吾水阁邮箱前缀和随机后缀生成，可修改或留空由服务端生成；显示名称预填吾水阁昵称，昵称为空时使用邮箱前缀。
- 服务端随机会话，12 小时空闲和 7 天绝对过期；Cookie 使用 `Secure`、
  `HttpOnly`、`SameSite=Strict`。
- API Key 格式为 `cgk_v1_<public-id>_<256-bit-secret>`；数据库保存用于认证的
  peppered HMAC-SHA256，新创建 Key 还以独立密钥进行版本化 AES-256-GCM 加密，
  因而可再次查看。迁移前 Key 没有密文，仍可使用但无法查看原值。
- 每个 Key 绑定用户，可设置模型白名单和独立限额，也可选择默认项目；项目可以
  未分配。Key 默认无限期有效（`expires_days: 0`），之后可修改有效期；有限期限最长 365 天。

### 代理接口

“出口服务器”支持 Mihomo v1.19.32 的 24 种远端协议，包括 HTTP CONNECT（明文或 TLS）、Shadowsocks、SOCKS5、VLESS、Trojan、Hysteria2 和 WireGuard。可为 Codex、Antigravity、Anthropic 账号分别绑定节点，并在页面测试连通性。未绑定账号继承全局出口，已绑定账号经指定节点连接。
配置、生效状态和升级步骤见[上游账号独立出口](docs/account-egress.md)。

Codex、AGY 可使用以下数据接口。

- `GET /v1/responses`（Codex 原生 WebSocket 升级，默认关闭）
- `POST /v1/responses`
- `POST /v1/responses/compact`
- `POST /v1/alpha/search`（Codex 独立联网搜索，非流式 JSON）
- `POST /v1/images/generations`（文生图，JSON 请求）
- `POST /v1/images/edits`（图片编辑，JSON 或 multipart 文件上传）
- `GET /v1/models`
- `POST /v1beta/models/{model}:generateContent`
- `POST /v1beta/models/{model}:streamGenerateContent?alt=sse`

`POST /v1/responses` 支持普通 JSON 和 SSE。Gateway 会丢弃客户端的 `Authorization`、
Cookie、转发头及 hop-by-hop headers，使用内部固定 Bearer Token 调用 sidecar。
不开放 Chat Completions 或任意 URL 反向代理。默认不启用 CORS。

本文档用 `ai.xxx.xx` 表示本站（管理台和 API 网关），用 `ai-browser.xxx.xx` 表示
[网页工作台](docs/browser-cors.md)。部署时请将两个占位域名分别换成实际域名。
启用一键接入后，由 Gateway 为工作台来源处理连接码兑换、模型列表和 Responses
接口的 CORS，Caddy 无需添加响应头。

默认情况下，Codex 探测 WebSocket 时，通过认证的 `GET /v1/responses` 返回
`426 responses_websocket_unsupported`。支持回退的客户端可另发 HTTPS/SSE 请求。
Owner 可在「网关设置」按模型和 API Key [启用原生 WebSocket](docs/responses-websocket.md)。
若选择继承部署配置，`GATEWAY_RESPONSES_WEBSOCKET_MODELS` 留空允许全部符合条件的已定价 Codex 文本模型，填写时只允许列出的目标模型。
OAuth 账号由 CPA 经账号出口建立 WSS。外部 Codex API Key 供应商由 Gateway 经供应商出口建立 WSS。
握手不计费，每轮生成单独鉴权、准入、归因和结算。Gateway 不会把已升级连接中的请求转发为模型 POST。
部署启用供应商时默认返回 426。要开放混合 WS，需在「网关设置」开启「混合供应商接入」，
并对已验证兼容的外部 API Key 供应商逐一开启「Responses WebSocket」。原有 HTTPS/SSE 不受影响。

Owner 在“模型权限”页开启“模型协议转换”后，`claude-*` 模型除原生 `/v1/messages`
外，也可以通过 `POST /v1/responses` 调用。该开关默认禁用；禁用时这类请求在转发和
计费前返回 `400 protocol_conversion_disabled`，开关状态读取失败时返回
`503 protocol_conversion_unavailable`。开关只管 Claude，Gemini 经 Responses 调用
不受影响；每次切换写入审计日志，并校验页面读取时的设置版本。开启后，
CPA 把 OpenAI Responses 请求转换为 Claude Messages，并只从 Claude 账号池选号；
权限、配额、账号归因和 Anthropic 计费与原生接口一致。`/v1/responses/compact`
和 `service_tier: "priority"`（Claude Fast）对 Claude 模型在转发和计费前拒绝。
CPA 转换后的用量不含缓存写入数量，结算时按所有未命中缓存的输入均为缓存写入、
使用较高的写入单价保守计费；需要准确缓存计费时请使用 `/v1/messages`。

每个用户可以在“API Keys”页的“模型路由”卡片维护自己的路由表（最多 32 条），
例如把 `gpt-6-sol` 路由到 `claude-sonnet-5-5`。规则对该用户的全部 API Key 生效，
保存时写入审计日志。命中规则后，Gateway 只把请求体顶层 `model`
替换为目标模型，客户端协议原样交给 CPA，由 CPA 完成协议转换；模型权限、
API Key 模型限制、价格、计费方式、扣费来源和上游账号池都按目标模型判断，
使用记录同时保留客户端请求的模型和实际模型，控制台显示为“请求模型 → 实际模型”。
响应不改写，客户端看到的是目标模型。路由只跳转一次，目标不能再是另一条规则的原模型。
`/v1/messages` 只能路由到 Claude 模型（CPA 对原生 Messages 固定使用 Claude
执行器）。两个 Images 接口只接受 GPT Image 模型。图片模型不能作为 Responses、Compact 或独立搜索的目标。
`/v1/responses/compact` 和 `/v1/alpha/search` 只能路由到 Codex 模型。经 `/v1/responses` 路由到 Claude
模型还需要 Owner 开启模型协议转换。不兼容时在转发和扣费前返回
`400 model_route_incompatible`；Gemini 原生接口的模型在 URL 路径中，不参与路由；
`/v1/models` 不列出路由别名。路由查询失败时返回 `503 model_route_unavailable`，
不会按原模型继续转发。验证记录见[模型路由验证](docs/model-routes-validation.md)。

Gemini 原生接口转发到同一 CPA 的 Antigravity provider，接受 `x-goog-api-key` 或 Bearer 中的
Gateway key，重复或多来源凭据拒绝。它们共用现有权限、配额和结算，使用 Gemini
格式错误；请求限制为 1 MiB，支持文本、客户端函数工具和原生 SSE。累计 usage 只结算一次，
缺失或无效 usage 不能按成功零费用结算；响应开始后不切换账号。

每个响应都带 `X-Gateway-Request-ID`。Responses 错误采用 OpenAI 风格 JSON，并返回稳定的
`type`、`code`、安全消息和 `request_id`。常见映射包括：

| 状态 | 场景 |
| --- | --- |
| `400 invalid_project` | 显式项目不存在或不属于当前用户 |
| `401` | API Key 无效或已过期 |
| `403` | 用户或 Key 已禁用，或模型被 Key 白名单/管理员用户权限拒绝 |
| `413 request_too_large` | 请求超过 64 MiB |
| `426 responses_websocket_unsupported` | 当前连接未开放 WebSocket 或没有可用的原生通道，可另发 HTTPS/SSE 请求 |
| `429 ws_connection_limit` | WebSocket 连接已达全局或单 Key 上限，或网关正在排空连接 |
| `429` | RPM、并发、每日请求或可用计费额度不足 |
| `503 request_spool_busy` | 网关同时持有的请求体已达上限，按 `Retry-After` 稍后重试 |
| `503 upstream_reauthentication_required` | 对应 Plus/Pro OAuth 账号需要重新登录 |
| `502/504` | 清洗后的上游网络、协议或超时错误 |

### 配额与统计

配额在 PostgreSQL 中原子预留和结算，进程重启不会清零。长 SSE 流会续租并发
lease，客户端断开会取消上游请求并释放租约，异常退出的遗留租约由后台清理。

默认限额：

| 作用域 | RPM | 并发 | 请求/日 |
| --- | ---: | ---: | ---: |
| 每个 Key | 30 | 16 | 10,000 |
| 每个用户聚合 | 60 | 16 | 20,000 |
| 所有 Plus/Pro 上游共享的网关全局 | — | 32 | — |

生成请求的请求体先写入 Gateway 私有的 `/tmp` tmpfs，用于扫描顶层 `model` 和重试。
同时持有的请求体数由 `GATEWAY_REQUEST_SPOOL_LIMIT` 限制（默认 4，范围 1–64），已满时
直接返回 `503 request_spool_busy`，不排队。名额从开始接收请求体时占用，请求体发给上游
后释放；混合路由（直连供应商与官方账号）可能换号重试，在请求体已发出且开始向客户端返回
响应后释放。因此流式响应期间不再占用名额。Gemini 原生接口（`/v1beta/models/*`）的请求体
留在内存中，名额保持到请求结束。每个请求体最多 64 MiB，调高上限时须同时把
`GATEWAY_TMPFS_SIZE_MB` 调到至少 `(GATEWAY_REQUEST_SPOOL_LIMIT + 1) × 64`（默认 320），
`validate-compose.sh` 会检查。

Token 总量按 input + output 结算；cached input、cache write 和 reasoning 是细分
指标，不重复计入总量。管理界面可按时间、用户、Key、项目、模型和状态
过滤，展示请求数、Token、原价、实际扣款、缓存率、缓存写入量、错误率、p95 TTFT/耗时，
并导出 CSV；实际扣款来自筛选区间内已结算的 `usage_charge` ledger。“使用统计”页
默认显示最近 24 小时各模型的原价、实际扣款、请求数与 Token（按扣款占比的彩色线形图
加明细表，`GET /admin/usage/models`）。点模型名或“请求明细”才加载逐条记录。两个视图和 CSV
共用已应用的筛选条件和准确起止时间。从概览进入时沿用近 7 个自然日。手机点“筛选”打开抽屉，
已应用的条件始终可见，可单独移除。未应用的编辑或失败的新查询不改变原有结果与导出范围。

在“使用统计 → 请求明细 → 列设置”中勾选要显示的列。请求时间和状态固定显示。
用户中心和管理中心分开保存在本机的列选择，只记录列名。浏览器禁止存储时，选择在当前页面内生效。
切换列保留已展开的可见明细，无需重新查询，也不改变 CSV。刷新使用上次成功查询的条件，重置筛选恢复最近 24 小时，
保留正在查看的用户。手机上展开“详情”可查看其余已选列。

- “耗时与速度”展示网关观测的首 Token 耗时、总耗时和输出 TPS。首 Token 可能是推理事件，
  非流式请求用首字节时间近似。输出 TPS 按输出 Token 除以总秒数计算，含等待时间。
  例如输出 255 个 Token、耗时 9.51 秒，平均为 26.8 tok/s。仅成功且有正数输出和耗时的生成请求计算速度。
  有流式请求标记且时间有效时，“速度明细”还会给出扣除首 Token 等待时间后的估算值。
- 展开 Token 用量可查看未命中输入、缓存命中率、缓存写入、推理和总量。输入含缓存命中，
  未上报的缓存写入显示“未观测”。推理强度只取已有请求特征，缺失时显示“—”。
- 用户中心使用 `scope=self`，即使登录的是 Owner，明细与 CSV 也只含本人请求且不含上游账号。
  仅管理中心的 Owner 可查看上游账号或查询其他用户。调用 `/admin/usage`、`/admin/usage.csv`
  或 `/admin/usage/models` 的管理客户端需显式传入唯一的 `scope=manage`。缺省、重复或无效时按个人范围处理。

请求明细和 CSV 最多各返回 500 条，均提供单笔原价和实际扣款。尚未结算的请求两项均留空。编辑筛选条件后，请点击“应用筛选”。
CSV 使用最近一次成功查询的条件，在下载时重新读取，期间新增或更新的记录可能影响结果。
失败行可展开查看处理建议、复制网关请求编号。鉴权或准入时被拒绝的请求可能没有明细，
请同时核对客户端返回的状态码和错误信息。

Owner 在请求监控中可暂停或恢复轮询，暂停期间仍可手动刷新。点击用户名会按该用户、请求发生的本地日期和模型打开使用统计，可复制网关请求编号进行核对。有关控制台交互、截图与验证结果，见[前端升级验收记录](docs/frontend-upgrade-validation.md)。

### 额度与订阅计费

用人民币充值后，可用**咕嘎币（Guga）**购买套餐或直接支付 API 费用。余额按 **Guga 1.00 抵扣 US$1.00**，这个比例固定，与充值比例和报表汇率相互独立。

| 场景 | 记账示例 |
| --- | --- |
| 人民币充值 | 管理员核实实收 ¥100.00，按示例比例每 ¥1.00 充 Guga 1.00，到账 Guga 100.00 |
| 购买套餐 | 钱包支付 Guga 24.00，获得每 28 天 US$100.00 的 API 额度 |
| 混合支付 | 请求计费 US$5.00，适用订阅剩余 US$2.00，允许余额补扣时仅再扣 Guga 3.00 |

示例倍率均为 1×。套餐和群组额度以美元计，受模型、渠道和周期等条件限制，不能转入钱包或购买套餐。咕嘎币仅供站内使用，不支持提现。原余额、欠款、套餐和历史流水数值保持不变。

网页用水滴形 G 标记咕嘎币，纯文本写作 Guga 8.00，收支符号放在币种前。点击概览中的金额可查看完整精度，复制按钮只复制数值。

一般 Responses、compact 和 Gemini 原生生成请求都需要可用的计费来源。`GET /v1/models` 不计费。

**图片生成和编辑共用一个单价，默认每次 0.05 美元。** Owner 可在「模型定价 → Images 图片生成与编辑」调整单价，填 0 可免费使用。每次成功请求只计一次，多张图片、遮罩和流式预览不额外计费。失败、取消或未返回有效图片时不收取图片费用。单价按请求准入时的快照结算，调价不影响在途请求。模型倍率不参与计算，资金来源、账号权限、自用和官方订阅渠道倍率沿用现有规则。上游报告的 Token 计入用量和配额，不用于计算图片价格。Responses 的 `image_generation` 工具延续原有计费方式。

升级时 Gateway 自动执行迁移 `0078`，启动时将 GPT Image 模型同步到「模型权限」。新增模型按现有规则默认启用，受 API Key 白名单、用户权限、GPT 全系或具体模型的资金范围限制。使用有图片权限的 Codex OAuth 账号，或在 Codex 供应商「功能路由 → 仅接受」勾选所需的图片接口。详见[图片调用示例](docs/client-config.md#images-图片生成与编辑)和[供应商接入](docs/model-suppliers.md#images-图片生成与编辑)。

**Codex 联网搜索按成功的 HTTP 请求计价，默认 0 USD/次。** Owner 可在“模型定价 → Alpha Search 联网搜索”
填写单价和操作原因。单价允许为 0，最多 12 位小数，保存后只对新请求生效。一次请求含多个搜索操作
也只计一次，失败和取消不收取搜索费。搜索不按 Token 计价，不乘模型倍率。付费时沿用目标模型的
资金来源、账号池、自用规则和订阅渠道倍率。免费时无需正余额，仍校验 API Key、模型和账号权限，
并计入 RPM、每日请求数和并发。使用明细单独标记为 `alpha.search`。

启用 `SUPPLIERS_ENABLED=true` 后，已配置相应模型的 [Codex API Key 供应商](docs/model-suppliers.md)
默认与 OAuth 账号共同参与搜索调度。可在「功能路由」中按 [接口、音视频输入和工具](docs/supplier-feature-routing.md) 对供应商分流。供应商需要支持原生 `POST /v1/alpha/search`，并能看到发给它的搜索正文。
Compact 也可由 Codex API Key 供应商承接，但必须在该供应商的「仅接受」规则中显式选择 `responses_compact`。供应商返回 404、405 或 501 时，网关会按功能路由策略尝试下一可用账号，超时等结果不确定时不会重试。详情见[Compact 供应商验证](docs/supplier-compact-validation.md)。
网关单价为 0 时，供应商仍可能按自己的价格向 Key 持有人收费。
首次升级到支持搜索的版本时需同时重建 `codex-compat` 与 `gateway`，见[调用示例](docs/client-config.md#codex-独立联网搜索)
和[升级与验证说明](docs/alpha-search-validation.md)。

`codex-auto-review` 是显式的内部零价治理流量，可以在没有资金来源时创建零价
reservation，照常记录 Token 和零金额 ledger；它不扣群组、个人日、周、月或现金额度，但
仍计入普通请求和 Token 配额。每人可持有任意数量独立订阅，包括多个同周期或同套餐
订阅。周期支持日（1 天）、周（7 天）、月（31 天）和自定义整数 1–3650 天。
管理员可开通 0–99 期，0 表示无限期。未限购官方套餐购买及单次续费为 1–99 期，限购套餐每份只购买 1 期，成员套餐也固定为 1 期；限购续费只购买当前已开始周期之后的下一期。
跨过无人使用的周期时直接定位当前权益段，不补发或结转额度。无套餐绑定的有限期订阅在最后一期额度耗尽后自动结束，尚未开始的预付周期保留并照常生效；无限期订阅继续滚动，不因额度耗尽自动结束。

非零价请求先由群组支付，再按个人来源优先级升序扣费；同优先级下，订阅先于余额，
订阅按周期天数降序、当前剩余额度降序、ID 稳定排序。新订阅优先级为 1，余额为 100。
只有允许扣费且包含请求模型的有效订阅参与，模型调用权限单独检查。准入时保存来源顺序、
周期 ID、现金批次边界及现金扣费资格。余额大于零时才可单独使用现金准入，余额为零
或为负时仍可使用符合条件的订阅、群组额度或自用账号。

群组在共同剩余额度及统一的单个成员周期上限内优先支付，仅余下费用扣个人来源。
成员上限留空表示不限，0 表示不使用群组额度；群组可用时无需个人余额，群组
耗尽、成员超限、周期未开始或已到期时回退个人。群组总周期数支持 `0–99`，
新建默认 `1` 期，`0` 表示无限期；仅修改总数保留当前周期和用量，有限总数不得
小于当前期号，延长已到期群组沿原时间轴计算。到期后保留群组及成员关系。
成员计数仅累计新规则下实际群组支付，
与群组共用周期，退群再加入和清理历史不重置。规则、接口与迁移说明见
[群组额度](docs/access-groups-validation.md)。

群组列表默认隐藏已归档群组，勾选“显示已归档群组”后再显示；可按名称、全拼或
首字母搜索。改名使用群组详情的“编辑群组”，只改名称时保留当前周期和用量；
已归档群组保持只读。说明见[群组管理](docs/group-management-validation.md)。

扣费来源同时决定可用的上游账号：准入时按优先级把每个可用群组的账号池（只保留该
用户有权使用的账号）和个人来源排成有序的“扣费层”，账号池为空的群组直接跳过。
CPA 依次在各层选号，跳过并发已满或冷却的账号，上游报错后先换同层其他账号、再换
下一层，每个请求最多尝试 4 个账号。结算按实际服务的账号，由第一个包含该账号且仍有
额度的群组支付，否则由个人来源支付；会话绑定的账号仍优先使用。说明见
[扣费层回退](docs/funding-layers-validation.md)。

Owner 可在群组详情的“群组账号池”区块勾选“允许成员查看用量”（默认不勾选）。
开启后，成员在“账户余额”页对应群组卡片中看到该群组“指定账号”池内 Codex、
Claude 账号的 5 小时与每周用量。“全部账号”池、Antigravity（没有 5 小时/周窗口）、
已归档或已到期的群组都不展示。成员只看到账号别名（未设置时为“Claude 账号 1”
这样的编号），不含账号 ID、邮箱、套餐或成本。Codex 用量按账号缓存 1 分钟；
Claude 用量是 CPA 最近一次观测的快照。说明见
[群组账号用量](docs/group-account-usage-validation.md)。

群组详情顶部的“用量可视化”卡片（Owner，`GET /admin/groups/{id}/usage-breakdown`）
用分色线形图展示：群组额度中各成员（含已移出成员）的支付占比与剩余额度；设置了成员
上限时每位成员的上限使用进度；以及“指定账号”池内账号和本周期由群组支付过的账号上，
各群组成员与非群组用户（灰色斜纹）的已结算成本占比。悬停或点击色块显示具体金额，
可切换最近 24 个周期。卡片底部的“指定账号额度”对“指定账号”的 Codex、Claude 账号池
逐个显示 5 小时与每周已用比例的线形图、重置时间和查询/观测时间（Owner 始终可见，与
成员查看共用缓存，`GET /admin/groups/{id}/account-usage`）。说明见
[额度可视化](docs/quota-visualization-validation.md)。

价格配置 v2 按客户端提交的精确模型，在准入时保存该模型完整的服务层、上下文
档位、缓存读取和缓存写入规则。结算会记录上游实际模型和实际服务层，并按总输入
Token 和模型阈值选择短档或长档：GPT 为 `272000`，Haiku 5.5 为 `100000`，
超过阈值使用长档，缓存读取和写入均计入总输入；上游返回不同模型不会把
准入时的计价模型悄然换成另一个目录项。未配置模型返回
`400 model_pricing_not_found`，显式请求未配置的服务层在转发前返回
`400 service_tier_not_supported`，非零价请求没有正额度来源时返回
`429 insufficient_quota`。单次或并发请求超过准入时绑定额度时，账务流水会分别
记录实际成本、已扣金额和未覆盖金额。现金支付以及平台套餐超额后的现金补扣支持
负余额，均要求准入时已启用现金扣费且现金范围包含请求模型。使用供应商套餐时，
只消耗对应订阅额度，差额记为未覆盖。

“账户余额”的账务流水默认勾选“折叠具体请求”。充值、退款等操作逐笔显示，
连续请求合并为一行，列出总扣费、订阅扣费、余额扣费和未覆盖金额。总扣费包含
群组支付的部分，有群组支付时会单独列出。取消勾选即可查看逐笔扣费。

Owner 可在管理台“模型倍率”页面逐模型设置折扣或加价，默认 `1.0`，仅影响新请求。
倍率使用大于零的十进制字符串，最多 18 位整数和 12 位小数。请求在准入事务中
保存倍率快照。结算先用未舍入的基础费用乘模型倍率，再按资金来源分摊，
各来源扣款保留 12 位小数。上游账号的费用统计和分配只使用原价。
保存成功后进入准入的新请求使用新值，已保存快照的请求在完成、重试或重启恢复时
继续使用原值。账务流水展示请求倍率，基础价格快照保留以供复核。Gemini 已归一化
别名共用计价模型的倍率；`codex-auto-review` 固定为 `1.0`，不可修改。
模型移出配置后不能修改，其设置保留，重新加入时恢复使用。
上线顺序见[模型倍率迁移与升级](docs/operations.md#模型倍率迁移与升级)。

Owner 可在「渠道管理」为官方套餐设置 GPT、Gemini、Claude 的开放状态和渠道倍率。
每个官方套餐选择一个渠道，升级时已有官方套餐自动绑定到「默认渠道」。
默认渠道始终开放三家模型，初始倍率均为 `1.0×`，Owner 可调整倍率。
渠道配置和套餐改绑从下一次请求生效，已受理请求按原快照结算。
同一请求由多个来源承担时，每个来源只对自己覆盖的用量应用渠道倍率，
并与模型倍率相乘。成员套餐、余额和群组额度的渠道倍率为 `1.0×`。
验证范围见[渠道管理验证记录](docs/billing-channels-validation.md)。

Owner 可在管理中心的「普通套餐」或「官方订阅」页面开启「官方折扣」并设置折扣比（大于 0、不超过 1，最多 6 位小数）。
开启且折扣比小于 1 时，用户购买和续费官方套餐按折后价扣款：折后单价 = 套餐单价 × 折扣比，
四舍五入至 12 位小数，总价 = 折后单价 × 期数 × 份数；折后单价为 0 时拒绝交易。
自定义金额套餐的单价是用户填写的每份每期金额，额度仍按所填金额和档位倍率计算。
购买和续费请求提交用户确认时看到的折扣比，与当前折扣不一致时返回
`409 official_discount_changed`，用户需刷新后重新确认价格。套餐卡片划掉原价并显示新价，
控制台顶部横幅向所有登录用户展示官方折扣和默认渠道降价（已开放模型家族倍率低于 `1.0×`），
可临时关闭，内容变化后重新出现。成员套餐始终按原价，卖家收入不变。
折扣从下一笔交易起生效，已完成的交易和历史流水不改写。
验证范围见[官方折扣验证记录](docs/official-discount-validation.md)。

Owner 可在管理台“模型权限”区域为每个定价目录模型设置新用户默认值，并对单个、
选中或全部现有用户批量启用/禁用。注册时会在同一事务内复制当时的默认值；此后
修改默认值不会追溯已有用户，批量操作也不会改变未来注册默认值。模型禁用在下一次
请求立即生效，并在额度预留、用量/账务记录和上游转发前返回
`403 permission_error / model_not_allowed`。`GET /v1/models` 只返回“当前价格目录、
用户权限、API Key 模型白名单”的交集。内部 `codex-auto-review` 不进入 Owner 权限
目录并保持原有内部零价行为。

选择默认值不同的多个模型时，需明确选择统一启用或禁用。保存前可核对将改变与
保持原值的模型数。切换模型后，旧权限会立即清空，等所选模型的权限加载成功后
才能提交。若加载失败，在原处重试即可。

Owner 可在“账号权限”页面同时勾选多个用户和多个账号，批量启用、禁用或恢复
Codex、Antigravity、Claude 的上游账号范围，整批在一个事务内生效并逐项审计。
默认“全部账号”自动涵盖新增账号；“仅指定账号”只允许名单内账号，空名单禁用该类型。
对“全部账号”用户禁用某账号会改为“仅指定账号”，今后新增账号不再自动加入。
账号范围与专属授权、模型权限、状态、额度和并发限制取交集，Owner 的普通模型请求
同样受限。保存影响后续请求及已有会话的下一次请求，正在执行的请求继续完成。
接口、迁移与验证说明见[用户上游账号权限](docs/user-upstream-access.md)。

用户中心将“我的订阅”和“账户余额”分开。管理中心的“账务管理”集中显示有效订阅、余额、群组额度和流水。用户可调整
本人每个订阅及余额的优先级（1–100）和扣费开关。Owner 查看他人时偏好只读。
管理中心初始化时，“账务管理”和“群组额度”共用一次[用户列表查询](docs/quota-visualization-validation.md#owner-用户列表)。
选中用户后再读取其账务详情，充值或调整余额后自动刷新名单与当前账务。
所有额度数据（概览余额与订阅、账户余额与我的订阅页的余额、订阅、群组卡片与账号用量、
群组额度页的列表与详情、上游账号列表）旁都标注“数据时间”（精确到秒，即本次读取
到达浏览器的时间；上游账号额度标注查询或观测时间），并提供只刷新该数据的按钮，
避免把旧页面误读为当前额度。说明见[额度可视化](docs/quota-visualization-validation.md)。
关闭扣费的有效订阅仍显示，期限照常运行；到期及管理员停用记录隐藏。
所有来源不可用时返回 `429 insufficient_quota`，重试时间考虑模型范围及后续权益。

“选购套餐”页将官方订阅与普通套餐分开。Owner 在管理中心单独配置官方订阅和卡面，详见[官方订阅上架指南](docs/subscription-center.md)。用户可同时购买多份独立订阅。未限购的官方套餐可选择每份期数。限购套餐和成员套餐在购买、续费时固定为 1 期，确认页直接显示期数。
普通套餐目录支持按周期类型与天数、每期价格、额度和模型厂商筛选。价格区间按当前显示的每期价格计算，含官方折扣；自选金额套餐仍会出现在价格和额度区间筛选结果中。Owner 可在管理中心调整普通套餐的展示顺序，新套餐排在末尾。官方订阅按卡面等级从低到高排列，同等级内可以调整顺序。
自定义金额套餐按每份每期的折前咕嘎币金额选择已达到的最高档位。未达到任何门槛时，每 Guga 1.00 提供 US$1.00 额度。官方折扣只降低实付。
限购套餐续费只追加当前周期之后的 1 期，并且要等当前周期已经开始、之后尚无已购权益；续费保留当前余额、消费偏好和既有权益。
成员套餐每份只开通 1 期，已有下一期权益时，进入最后一个已购周期才能再续。编辑套餐保持绑定，
卖家主动下架只停止新购，符合条件的已绑定订阅可以续费。删除会取消续费资格。
管理员新增或重开的订阅不绑定套餐，无法续费。
重开按指定订阅 ID 立即替换当前及待生效权益，保留历史和在途请求引用。

用户可在“我的订阅”预览并确认退款，款项即时退回站内余额。已购订阅的当期剩余
额度等于初始额度时，周期前 10% 内全退，之后按剩余时间比例向下取整到 0.1 退款。
尚未开始的周期全退，已用或已结束的周期保留原账。退款按各周期实付价格计算，
商家按退款周期扣回原成交净收入。见[负余额与订阅退款](docs/balance-refunds-validation.md)。

每个套餐可设置限购数量（0 表示不限购，最多 1,000,000）。限购套餐购买每份订阅计 1 份，一次购买多份按份数占用名额；每次续费也计 1 份，购买和续费共用名额。剩余名额不足时返回 `409 plan_sold_out`。
退款时，若原套餐仍可售且已购计数大于 0，最多返还 1 个名额；套餐不可售或计数为 0 时不变。商家可以在套餐卡片上
“重置已购”，把计数重设为 0，限购数量保持原值。买家只看到限购数量和剩余份数。只改限购不改变套餐版本，
也不会让成员套餐重新审核。
说明与验证见[套餐限购](docs/plan-purchase-limits-validation.md)。

Owner 可充值、调整余额、批量新增订阅以及按 ID 重开／停用。余额调整可产生负余额，
后续充值和其他余额入账先抵消欠款。账务写入使用操作 ID
支持幂等重试，金额均为十进制字符串。模型权限、API Key、套餐和订阅表单使用统一模型
选择器，API Key 的不限范围为显式选项。升级与接口见[运维手册](docs/operations.md#升级到多订阅0034)。

选定用户后，可直接跳到充值、调账、订阅和流水。批量操作和全局设置另列。
单人充值或调账前请核对用户名、入账方式和预计余额。切换用户会清空未提交的表单。
若响应中断，请在原页面使用“重试原操作”，沿用相同操作 ID 和金额。待确认请求
仅保存在当前页面内存中，刷新或退出后请先核对账务流水。本人从“我的订阅”续费后，
可在原订阅卡片查看扣款与到期时间，若订阅已移除，提示会出现在列表上方。

购买或续费确认页按本次应付金额计算预计余额或缺口，可在确认前更新余额。
续费响应中断后，原订阅旁可以恢复同一笔操作。“我的套餐”也会保留待确认操作，
方便卖家核对最新状态。重试前请核对操作对象，刷新页面或退出会清除这些内存记录。

模型选择器有搜索词时，批量勾选和清空只作用于匹配项。搜索范围外的已有选择
会保留并显示数量。需要操作整个目录时，请先清除搜索词。

订阅、套餐、批量订阅、咕嘎币余额和群组的适用模型除了逐个勾选，还可以选“GPT 全系”
“Gemini 全系”“Claude 全系”（保存为 `family:gpt` 等）。全系按 Gateway 的路由归类：
`claude-*` 为 Claude，`gemini-*` 为 Gemini，其余（除内部 `codex-auto-review`）为 GPT。
价格目录以后新增的同系模型自动适用，无需逐个编辑；逐个勾选的模型仍只覆盖当时选中的
那些。升级时迁移 `0049` 一次性把“已包含某系当时全部模型”的范围加上该系标记。
说明与验证见[模型全系范围](docs/model-family-scopes-validation.md)。

### 供应商组合与功能路由

在「上游账号」或「我的供应商」选择「创建供应商组合」，将同一归属、同一协议下的两个或更多 API Key 供应商组成一个可命名的账号。组合统一授权、设置权重和并发，使用量记在实际执行的成员上。成员的功能路由必须两两互斥，允许留出没有成员支持的请求。

例如，A 接普通对话并排除视频，B 仅接视频。两者使用相同的工具匹配方式时，含视频的请求只会发给 B。也可以通过模型范围区分功能相同的供应商。API Key 和 OAuth 账号都能按映射后的目标模型、接口、输入和工具分流。配置示例、入组前的权限检查和解散步骤见[供应商组合与功能路由](docs/supplier-feature-routing.md)。

### 聚合网关：成员供应商与套餐商城

聚合网关让成员带来自己的上游账号，并把它们做成套餐卖给其他用户。整个功能由商城开关
`marketplace_settings.enabled` 控制，默认关闭；关闭时只有 Owner 的平台账号服务请求，行为与升级前一致。
Owner 在“管理 › 商城管理”打开商城，并设置抽成比例、每人账号／出口服务器／套餐上限和是否允许成员添加
API Key 供应商。打开前需要已配置账号出口和支持 `credential_ownership_v1`、`layer_select_v1` 的 CPA 插件。

- **我的供应商**：成员可以授权登录或导入自己的 Codex、Claude、Antigravity 账号，添加 API Key 供应商
  （需 Owner 允许），并运行自己的出口服务器（只接受公网 IPv4，或 Owner 白名单中的域名）。账号归成员所有，平台资金（群组、平台
  套餐、现金）永远不使用成员账号。登录到已归他人或平台的账号会被拒绝，原账号不受影响；删除凭据释放
  归属；只有 Owner 能转移归属，也可以停用成员账号。API Key 供应商可用“获取可用模型”重新发现模型，只有成功获取非空可用列表时才替换现有模型范围。见[我的供应商](docs/tenant-providers.md)。
- **自用与扣费规则 5**：成员自己的账号最先为成员服务，不扣费（可在“账户余额”页关闭）。之后依次是
  群组、受限订阅（卖家套餐，或 Owner 设为“指定账号”的平台套餐）和个人订阅与余额。插件按层询问账号资格，
  Gateway 逐层实时判断，套餐范围的修改从下一次请求起生效。卖家套餐额度不足的部分由卖家承担，绝不扣
  买家现金。
- **套餐商城**：成员在“我的套餐”发布用自己供应商服务的套餐，经 Owner 审核（驳回须写原因）后上架；Owner 可在商城管理中信任成员，受信任成员的新套餐提交与实质修改自动通过；任何
  用户都能在“套餐”页用咕嘎币余额购买（不能买自己的）。含成员 API Key 供应商的套餐须确认对方能看到请求
  内容；这项确认记在订阅上，可以随时撤回，卖家售出后才加入的 API Key 供应商只为确认过的订阅服务。成交款按成交时的抽成比例（向下取整到 12 位小数）扣除后立即记入卖家的咕嘎币余额，不支持提现；
  卖家默认只看到买家编号，Owner 可在商城设置中允许卖家看到买家名称。卖家在“已售订阅”中看到每个订阅的剩余额度、
  累计消耗，以及按模型、按账号的用量，额度用完、到期或停用的订阅自动归档。见[套餐商城](docs/marketplace.md)。
- **加固**：买家已付费但卖家没有可用账号时产生 `subscription_layer_empty` 告警，缺少账号归因时
  `billing_attribution_missing` 告警说明实际结算方式；信息清理同时清理旧的成交记录；永久删除成员时，
  仍有供应商、出口、套餐或成交的成员给出明确原因（候选搜索也列出不能删除的用户及处理方法），Owner 可以
  删除已停用成员的出口服务器，已释放的账号清空主人且不变成平台账号。

多租户的信任边界、第三方供应商与注入内容等风险见[威胁模型](docs/threat-model.md#多租户聚合网关)，升级顺序
（备份 → 插件镜像 → 网关迁移 `0051`–`0056` → 打开开关）见
[运维手册](docs/operations.md#聚合网关的完整升级顺序00510056)。设计与分阶段记录见
[改造计划](docs/aggregation-gateway-plan.md)、[开发进度](docs/aggregation-gateway-progress.md)和
阶段 [1](docs/aggregation-gateway-stage1-validation.md)、[2](docs/aggregation-gateway-stage2-validation.md)、
[3](docs/aggregation-gateway-stage3-validation.md)、[4](docs/aggregation-gateway-stage4-validation.md)、
[5](docs/aggregation-gateway-stage5-validation.md) 的验证记录。

成员套餐信任审核、模型全系选择器、精确金额输入和供应商模型刷新见
[功能实现与验证](docs/member-marketplace-improvements-validation.md)。

### 网关设置

Owner 可在「管理中心 → 系统运维 → 网关设置」调整以下四组参数。每组独立保存，
可在提交前核对变更。页首的[全局 API 请求总开关](#全局-api-请求总开关)独立操作，不会提交其他草稿。

| 分组 | 操作与生效时间 |
| --- | --- |
| 请求并发 | 设置单 Key、单用户和全局并发上限，下一次请求生效。单独为 Key 设置的上限优先于默认值，仍受用户和全局上限约束。 |
| [Connect 官方应用](docs/connect.md#授权管理与部署) | 按行维护应用 ID 与显示名称。移除官方标识不会吊销已签发的 Key。 |
| Gemini 可用模型 | 选择全部已审核模型或指定子集，下一次请求生效。实际可用范围仍取决于价格、上游账号及用户和 Key 权限。 |
| [Responses WebSocket](docs/responses-websocket.md) | 开关、模型和 Key 范围在握手及每轮开始时复查。连接上限和空闲超时适用于新连接。 |

网页覆盖值优先于网关启动时加载的部署值。未覆盖的字段继续沿用原配置。
点击「恢复继承」并保存该组，即可撤销单项覆盖。网页修改无需重启，重建容器后仍然保留。
详见[部署与回退](docs/operations.md#网关设置0083)及[界面与验证记录](docs/gateway-runtime-validation.md)。

### 全局 API 请求总开关

Owner 可在「管理中心 → 系统运维 → 网关设置」顶部点击「关闭网关服务」，确认后立即停止接收新请求。
开关默认为开启，迁移 `0073` 将设置保存在 PostgreSQL 中。重启和升级后会保留当前状态。
登录页和控制台顶部会显示「网关维护中，停止服务」。操作所在页面立即更新，其他打开的页面
在可见时每 10 秒检查一次，切回标签页时也会刷新。

- 关闭期间，所有用户（包括 Owner）的模型列表、Responses、Compact、Messages、Token 计数、
  Gemini、Images 和 Alpha Search 请求均返回 HTTP 503，无需重试授权。网关不转发这些请求，也不占用配额或扣费。
  依赖上游模型列表的供应商验证与刷新、模型鉴别的新探测也暂停。已经开始的请求可继续完成和结算。
- 登录、控制台管理、健康检查和内部结算回调保持可用。在同一处点击「恢复网关服务」即可重新接收请求。
  如已启用敏感操作二次验证，切换前需通过验证。每次切换写入 `gateway.requests_enabled_changed` 审计事件。
- `GET /public/gateway-status` 仅返回开关状态。API 准入直接读取数据库。若无法读取开关，
  新请求返回 HTTP 503，错误码为 `gateway_settings_unavailable`。请检查数据库连接及迁移状态。

### 交流群与充值说明

Owner 在「管理中心 → 系统运维 → 界面设置」（原「站点设置」）编辑两张卡片，均默认关闭。交流群卡片显示在登录页和概览页，
包括标题、QQ 群号、`https://` 加群链接、说明和群二维码。充值卡片在“账户余额”
页本人视图显示，“选购套餐”页同时提示前往充值。卡片固定提示三点：付款备注填写用户名
（附复制按钮）、管理员确认后到账、建议先在交流群联系客服确认。卡片另显示客服
联系方式、补充说明和微信／支付宝收款码。网关不接入支付、不核验付款：Owner 核对
备注与金额后，在管理中心的“账务管理”为该用户充值。

充值卡片显示当前每 ¥1.00 可充的咕嘎币数量。比例不可用时，请联系管理员确认。单人和批量充值均支持两种方式，切换时须重新输入金额。

- 默认**按实际收款折算**。假设当前 ¥1.00 可充 Guga 2.00，实收 ¥20.00 即入账 Guga 40.00。提交前核对预计到账。比例变化时需重新确认，历史流水保留当时的实收和比例。
- **管理员发放咕嘎币**用于没有人民币实收的发放。填写 20 即入账 Guga 20.00，保留原因和审计记录。

充值比例和成本报表汇率各自独立。详见[充值接口、重试与上线检查](docs/guga-billing-validation.md)。

文字草稿仅保留在当前页面。未保存时点击“刷新设置”，或保存时遇到其他页面的修改，
可逐项对照本地与服务器内容。选择“保留我的改动”会采用服务器上其他字段的新值，
需再次保存才会发布。选择“放弃草稿，使用服务器版本”会丢弃本地改动。
图片上传与移除独立即时生效，不随文字草稿撤销。

图片仅收 PNG/JPEG，上限 5 MiB、4096×4096 像素。网关解码后重新编码，去除 EXIF
（含定位）和附加数据，再存入数据库。群二维码对未登录访客公开，收款码只对登录
用户显示，Owner 可预览尚未开启的内容。修改会写入审计，本实例
立即生效，多实例部署时其他实例最多 30 秒后同步。验证记录见
[交流群与充值说明验证](docs/site-settings-validation.md)。

### 原价与实际扣款

“概览”和“使用统计”以美元显示原价与实际扣费，并在分摊明确时单列余额实扣的咕嘎币。个人概览统计最近 7 个自然日，管理概况统计本月全员用量。

- **原价**（`original_cost_usd`）按请求受理时的基础价格、结算时选定的服务层、上下文档位和缓存规则计算，
  不乘模型倍率或渠道倍率。上游账号、我的供应商、群组账号池用量构成和近 24 小时分配均使用原价。
- **实际扣费**（`charged_usd`）等于群组消耗、订阅消耗和钱包抵扣的美元合计，含适用的模型倍率和官方套餐渠道倍率。
  例如，原价 US$2.50，模型倍率 2×，待分摊 US$5.00。渠道倍率 2× 的官方套餐
  剩余 US$4.00，可覆盖其中 US$2.00。余下 US$3.00 由余额支付，扣 Guga 3.00。
  合计实际扣费 US$7.00。自用和未覆盖金额单列，不计入实际扣费。

全员成本报表与原有导出保留原单位。全员汇总按实际扣款降序，用户占比仍按 Token 计算。人民币金额按报表固定汇率分别换算。
按次结算的 Images 和 Alpha Search 计入请求次数和费用，服务层与上下文档位仅统计具有相应字段的流水。
兼容字段 `estimated_usd` 与 `actual_cost_usd` 相同，等于实扣、未覆盖和自用计费成本之和。

这些数值不代表供应商实际账单：上游使用 ChatGPT Plus/Pro OAuth 或 Antigravity
订阅，内部零价、图片单价、独立搜索单价和保守兜底属于本地策略。报表不包含订阅费、其他工具、区域、Batch、
Ultrafast、税费或基础设施成本。Gemini 使用对应 API 家族的 Standard 等价价格，
账单模式为 `gemini_api_token_equivalent`。修改价格目录不会改变历史 ledger 金额。

只保存以下调用元数据：身份与项目引用、Key 前缀、请求/实际模型、请求/实际及
最终计价服务层、上下文档位、计价规则版本和兜底原因、端点、状态/错误码、
请求/首 Token/完成时间、TTFT、耗时、各类 Token、字节数和上游请求 ID。请求
明细保留 90 天，安全审计保留 365 天，日/月聚合和不含请求/响应内容的账务流水
长期保留；因此明细过期后仍可用不可变 ledger 对账。

## 当前状态（2026-08-20）

### 已实现

- Go Gateway、PostgreSQL schema 与嵌入式校验迁移。
- 中文管理界面、Passkey 邀请/登录/恢复、项目/API Key 与 Owner 模型权限管理。
- Responses、compact、models 固定代理，普通响应和 SSE usage/TTFT 解析。
- PostgreSQL 原子 RPM、并发、每日请求配额及长流 lease 续期。
- usage 日/月聚合、精确筛选、CSV、审计、配额及上游告警。
- OpenAI API Token 等价成本 v2：多模型、Standard/Flex/Fast、短/长上下文、
  GPT-6/GPT-5.6 独立 cache-write、保守兜底及不可变 ledger 报表。
- Cloudflare Tunnel、Caddy、CLIProxyAPI、Squid 网络隔离、加密备份/恢复脚本
  和供应链锁定。

### 已验证

以下为既有部署的历史验证。CPA v8.1.35 的验证范围见 [升级验证记录](docs/cpa-v8.1.35-validation.md)。

- `go test ./...`、`go test -race ./...`、`go vet ./...` 和格式检查通过。
- PostgreSQL 17 真实集成测试已覆盖迁移、配额、usage、日/月聚合、审计和告警，
  并已加入使用锁定 PostgreSQL digest 的 CI service。
- Gateway 镜像与固定提交的 CLIProxyAPI 镜像构建成功。
- Sidecar 可在无直接网络、只读根文件系统和非 root 条件下健康启动。
- Compose 暴露面检查确认所有服务均未发布宿主机端口。
- PostgreSQL 空 volume 首次初始化成功；四个后端服务均为 `healthy`，
  `/healthz` 与 `/readyz` 均返回 200，`schema_migrations`、`usage_monthly` 等
  应用表已创建。
- 所有 Shell 脚本语法、Compose 双 env 文件解析及部署安全不变量检查通过。

### 已解决的部署阻塞

原配置曾使用：

```yaml
POSTGRES_INITDB_ARGS: --auth-host=scram-sha-256 --auth-local=peer
```

官方 PostgreSQL entrypoint 初始化时以操作系统用户 `postgres` 连接数据库用户
`gateway`，`peer` 认证失败，导致目标数据库未创建。现在本地和 host 初始化均
固定为 `scram-sha-256`，部署校验会阻止该配置回退。验证时仅删除了已确认没有
目标数据库和业务表的失败测试 volume，随后完成了首次初始化、迁移和健康检查。

同时修复了两个同链路问题：`bootstrap-secrets.sh` 每次都会从当前 PostgreSQL
口令原子重建 DSN，避免残留旧连接串；`scripts/compose.sh` 会清除继承的同名
环境变量，再依次读取 `.env` 和 `deploy/images.lock.env`，既避免遗漏
`GATEWAY_DOMAIN`，也防止宿主环境绕过镜像 digest 锁。

### 仍需目标环境人工验收

- 使用真实域名和 Dashboard 托管的 Cloudflare Tunnel，验证外部 TLS、零宿主
  端口暴露和外部健康检查；
- 执行真实 ChatGPT Pro 设备码登录，验证模型列表和最小流式 Responses；
- 初始化 Owner，完成 Passkey 注册、恢复码离线保存和一台真实 Codex 设备接入；
- 按运维手册完成加密备份、恢复演练和生产监控检查。

## 部署准备

吾水阁 SSO 首次开通、账号绑定与统一登录默认关闭；启用后未绑定用户可直接开通
零余额普通账号，密码和 Passkey 可选。已有百川阁账号需先登录，再到账号管理绑定
吾水阁账号。可选部署、客户端登记、
Strict Cookie 回调及真实测试项目验收见[OIDC 接入与回退](docs/oidc.md)。
未启用时无需新增客户端 secret，原登录与会话继续有效。

### 前置条件

- 一台可通过 SSH 管理的 Linux VPS；
- Cloudflare 托管的域名和可创建 Dashboard Tunnel 的权限；
- 公网入站只允许固定管理 IP 访问 SSH，80、443 和所有容器端口均关闭；
- Docker Engine 与 Docker Compose v2；
- `openssl`、`jq`、Python 3、`age`、`age-keygen` 和 util-linux 的 `flock`；镜像升级时另需
  `skopeo`、`crane` 或 Docker Buildx；
- 支持 WebAuthn 的浏览器与安全密钥或平台认证器；
- 可用于设备码登录的个人 ChatGPT Pro 账号。

不固定 CPU、内存或磁盘规格，应按实际负载容量规划。磁盘必须容纳 PostgreSQL、
最近 14 组加密备份、当前和上一 revision 的镜像，并在上述内容全部存在时仍
保留至少 20% 可用空间。

> 自动化部署阻塞已经解决；下列流程仍必须在目标 VPS 使用真实域名、Passkey 和
> Pro 账号完成后，才能视为生产验收通过。

### 1. 固定 revision 并配置站点

生产构建必须在目标服务器的仓库 checkout 中完成。先检出已经审阅的 tag 或
完整 Git commit，再把 `.env` 中的 `GATEWAY_IMAGE_TAG` 设为 release version 或
完整 40 位 revision，`GATEWAY_VERSION` 设为显示版本，`GATEWAY_REVISION` 设为
完整 commit。生产不得使用 `local`、`dev`、`latest` 或 `unknown`，并保留上一
revision 的本地镜像以供无数据库迁移时快速回退。

```sh
cp deploy/env.example .env
chmod 0600 .env
# 编辑 .env：将 GATEWAY_DOMAIN 设为本站域名，设置当前 revision（价格已内置，无需配置）
# 把 GATEWAY_SECRET_GID 设置为专用部署用户的主组：id -g
```

价格目录维护在 [internal/config/data/pricing.json](internal/config/data/pricing.json)，
构建时编译进 Gateway 镜像，部署即用，`.env` 中不需要任何价格配置。目录覆盖以下模型：
- GPT-6.3 Astra、GPT-6.2 Astra/Sol、GPT-6.1 Sol/Terra、GPT-6 Astra/Sol/Luna、GPT-5.6 Sol/Terra/Luna、GPT-5.4、GPT-5.4-mini；
- Gemini；
- Claude Fable 5.1／Fable 5.2／Opus 5.5／Opus 5.6／Sonnet 5.5／Sonnet 5.6／Haiku 4.5／Haiku 5.5；
- 内部零价 `codex-auto-review`。

2026-12-22 新增 Claude Opus 5.6 和 Sonnet 5.6 的标准 API 价格，旧模型价格不变。
Haiku 5.5 按总输入 100,000 Token 分档，Claude 标准五价见
[Claude 定价说明](docs/claude-code.md#标准-api-定价与目录升级)。新模型还需核对 CPA 目录、账号支持情况和访问权限。

服务器需要偏离默认价格或固定 USD/CNY 汇率时，才在 `deploy/pricing/override.json` 写本地覆盖。
覆盖只能改价格，不能增删模型或改结构；用 `./scripts/pricing.sh check` 检查，见
[deploy/pricing](deploy/pricing/README.md)。完整口径见[部署与运维手册](docs/operations.md#用量价格目录)。

旧的 `.env` 变量 `GATEWAY_USAGE_PRICING_JSON` 已停用，仍设置时 Compose 和 Gateway 拒绝运行。已有部署按
[迁移到内置价格目录](docs/operations.md#迁移到内置价格目录)执行一次。官方价同步后，仍需核对数据库覆盖价及倍率；
历史账单不受影响。

如 Compose 子网与主机已有网段冲突，必须在首次启动前同步调整内部子网、静态
地址、Caddy 信任的 cloudflared `/32`、`GATEWAY_TRUSTED_PROXY_CIDRS` 及部署
校验中的对应不变量。Gateway 只应信任 Caddy 的固定 `/32` 地址。

### 2. 生成服务 secret 并配置 Tunnel

```sh
./scripts/bootstrap-secrets.sh
```

脚本以 `0640` 创建 PostgreSQL 口令、完整 DSN、API Key/token HMAC pepper、
独立的 32 字节 API Key 加密密钥、Gateway 到两个上游及账号出口运行时的独立内部 Key 和 Keyring 口令，不输出内容。
加密密钥以无填充 URL-safe Base64 保存在
`deploy/secrets/gateway_api_key_encryption_key`，不得复制到 `.env`，也不得在没有
密钥轮换方案时重新生成。在 Cloudflare Dashboard 创建
Tunnel，把 Public Hostname 的 origin service 固定为 `http://caddy:80`，再将
connector token 以精确 `0640` 保存为
`deploy/secrets/cloudflared_tunnel_token`。Token 只能通过挂载的 secret 文件
传给 `cloudflared`，不得写入 `.env`、命令参数或日志。不要提交 `.env`、
`deploy/secrets/*`、OAuth 文件或备份。

### 3. 校验、构建和启动

服务器资源较少或电脑上传镜像缓慢时，可以使用
[GitHub Actions 构建并从 GHCR 免登录拉取](docs/ci-image-deployment.md)。
合并到 `main` 后，CI 优先复用本仓库 PR 中通过全部检查且代码树一致的三个应用镜像，
无法验证时自动完整重建并检查。服务器按 `main` 的部署清单和 digest 拉取。
已有单机部署可安装[网页版本管理服务](docs/version-management.md)，由 Owner 在控制台选择提交，
拉取镜像、加密备份、演练恢复并升级应用。网关会在备份、演练和切换期间停服。
支持的新版本管理服务还提供在线备份升级，备份与校验期间旧服务继续运行，随后切换应用容器时可能短暂中断请求，并跳过恢复演练。
版本管理支持逐组删除历史备份，始终保留最新一组完整备份。已有部署需同步更新宿主机版本管理服务。

基础镜像由 [deploy/images.lock.env](deploy/images.lock.env) 中的 manifest digest
锁定；CLIProxyAPI 的版本、commit、残余补丁和模型目录的 SHA-256 记录在
[deploy/codex-compat/plugin.lock.json](deploy/codex-compat/plugin.lock.json)（当前为 `v8.1.35` / commit
`fb3ba1e15de80ffc2465c635ce82f8e4fe70fe0d`）。镜像构建必须通过残余补丁的无 fuzz 应用、插件单测
与针对所产出二进制的端到端测试，部署使用 CI 产出的不可变镜像 digest。
兼容层使用独立的 `CLIPROXY_RUNTIME_IMAGE` 锁定 Debian slim；Gateway 使用 `RUNTIME_IMAGE` 锁定 Alpine。
此次版本升级的验证状态见 [v8.1.35 验证记录](docs/cpa-v8.1.35-validation.md)。生产切换及真实 OAuth 账号验收
按[运维手册](docs/operations.md#cpa-插件镜像的升级与回退)执行。
`cpa-upgrade` workflow 每天检查上游新版本，自动改写全部版本锁定点、在提案分支上运行完整 CI 并打开 PR，
但从不自动合并，见[每日自动提案](docs/compatibility-upgrades.md#每日自动提案)与
[验证记录](docs/cpa-upgrade-automation-validation.md)。

部署运行**插件模式**：未修改的 CLIProxyAPI，Gateway 需要的账号分配、身份隔离、
账号控制和账号独立出口由 `deploy/codex-compat/plugin/` 中的插件实现，源码改动只剩一个
137 行的残余补丁（插件未选号时拒绝请求），CPA 升级不再需要重基大补丁。上游请求全部由
CPA 生成，插件不自行构造供应商请求：额度取自 CPA 对真实请求响应的被动观测，“上游账号”
页面的凭证操作经 CPA 原生管理接口完成，模型鉴定的探针也是由 CPA 生成的普通请求，
账号出口失败时不会改走全局出口或直连。凭证只在“上游账号”页面维护。源码补丁镜像、
旧 Antigravity 桥接和命令行登录脚本已删除（[路线图第 8 步](docs/cpa-plugin-roadmap.md#8-改为默认并清理)），
升级与回退见[运维手册](docs/operations.md#cpa-插件镜像的升级与回退)。说明见
[兼容层升级规程](docs/compatibility-upgrades.md)，
调用方之间的隔离见 [CPA Provider 缓存键核对](docs/cpa-provider-cache-audit.md)，
后续步骤见 [CPA 插件模式路线图](docs/cpa-plugin-roadmap.md)。

```sh
./scripts/validate-compose.sh
./scripts/compose.sh build gateway codex-compat account-egress
./scripts/compose.sh up -d postgres account-egress egress-allowlist codex-compat gateway caddy cloudflared
./scripts/compose.sh ps
```

在账号页面查看和下载 CPA 报错，需要安装宿主机只读日志服务。安装和升级步骤见
[在网页查看 CPA 账号报错](docs/operations.md#在网页查看-cpa-账号报错)。

当「网关设置」中的 Gemini 可用模型继承部署配置时，`ANTIGRAVITY_MODEL_ROUTES_JSON` 留空或设为 `{}` 会启用全部已审 Antigravity 模型。
显式配置时仅启用列出的模型，上游账号在服务启动后添加。

Codex 与 Gemini 共用 `.env` 中的 `EGRESS_MODE`：`direct`、`relay` 或 `shadowsocks`。
修改后执行 `./scripts/apply-egress.sh`；SS 组件和认证出口会按配置自动选择。
节点和密码文件准备、切换与回滚见[出口模式说明](docs/egress.md)。
旧 `.env` 未设置模式时仍按 `CODEX_RELAY_IP` 是否非空决定旧中转或直连。
WireGuard 和 B Squid 的准备见[双服务器中转首次部署](docs/openai-relay.md)。
两种中转模式在 B 故障时均失败，不回退 A。旧版仅 Codex 经 B 的站点按
[现有部署升级指南](docs/relay-upgrade.md) 先更新 B，再重建 A 出口代理。

A 的网关 Compose 服务均不发布宿主机端口。Cloudflare 负责公网 TLS 和
HTTP→HTTPS 跳转；A 的安全组/防火墙只保留固定管理 IP 的 SSH 入站。
B 的 WireGuard UDP 与私网 Squid 防火墙按中转教程配置。
`GET /healthz` 是进程存活探针，
`GET /readyz` 当前只检查 PostgreSQL 连接；它不验证 sidecar 或真实上游。

### 4. 添加或刷新上游账号

Owner 可在控制台“上游账号”页禁用或重新启用账号。
Codex 与 Claude 账号卡片直接以线形图显示网关最近读到的 5 小时与周额度（已用比例、
剩余与重置时间，已用 90% 起改用警示色），旁边标注读取时间和“查询额度/刷新状态”
按钮；查询结果会立即更新线形图，账号详情中的即时额度窗口也附带同样的线形图。
同页可设置非负整数分配系数（默认 1）；新会话按当前可用候选的系数与近 24
小时已结算请求的原价补齐欠配，系数 0 停止接收新对话而保留有效会话绑定。
页面费用窗口独立于历史筛选，实际目标随模型及候选可用性重新计算。
手动禁用和明确额度耗尽会持续移出分流，直到手动重新启用；普通 429 仍按冷却
时间恢复。重新启用直接清除账号和模型冷却，已有请求及 SSE 不受禁用影响。
账号并发上限按对话计：一个对话（含子代理）占一个名额，每次成功请求结束后继续
占用 5 分钟，保证对话两轮之间不被其他对话挤走而换号；账号停用时立即释放空闲占用。
新 OAuth 登录账号默认上限为 3，API Key 供应商默认上限为 10000。
控制状态随现有 OAuth 卷持久保存；具体排查及单 sidecar 切换要求见
[运维文档](docs/operations.md) 和 [验证记录](docs/upstream-account-control-validation.md)。
每个账号还可在“账号详情与设置”中填写最多 40 字的别名（不能含 `@`，留空即清除）。
别名由 Gateway 保存，账号同步不会覆盖；卡片标题、搜索以及账号权限、群组账号池、
模型鉴定等选择列表显示为“别名（原名称或脱敏邮箱）”。使用统计、请求监控里每条请求的
账号列，也依次优先显示别名、CPA 名称，再显示脱敏邮箱，见
[别名验证记录](docs/upstream-account-alias-validation.md)。
Codex 与 Claude 账号另有 Gateway 自有的“剩余用量保险额度”：全局比例默认 5%，
可设 0–50。5 小时或周额度剩余不超过该比例时，卡片最前面的状态变为“达到限额”，
并显示额度刷新时间。此后账号退出分流（已绑定的对话也会换号），额度刷新 5 分钟后
自动恢复为“有剩余额度”。CPA 插件从每个上游响应的限额头读出额度，变化时立即通知
Gateway，状态随之更新（见[额度推送验证](docs/upstream-quota-push-validation.md)）。定时
查询作为兜底，只在账号正在接收请求时进行：同一账号至少间隔 10 分钟，余量越多间隔越长，
最长 60 分钟。两者读的都是 CPA 的被动观测快照，不额外请求上游。Owner 可用卡片按钮手动
切换，下一次定时查询仍按实际额度判断。
该状态独立于 CPA 的额度锁定，见[验证记录](docs/upstream-quota-guard-validation.md)。

上游账号（Codex、Claude、Antigravity）的凭据都由 Owner 在 Dashboard 的“上游账号”页面维护。
页面顶部的“添加账号”区提供授权登录、导入凭据（粘贴 JSON 或选择文件）和添加 API Key 供应商；
每张账号卡片可刷新凭据、删除凭据（需二次确认）或更换供应商 API Key，也可查询额度。Owner 先选
出口，也可保留已有绑定，CPA 经该出口完成授权并把出口写进凭证。权重、共享/专属权限、会话并发、
计费仍由 Gateway 管理。凭据写操作遵循本人的二次验证设置。页面不暴露 CPA 管理密钥、配置编辑或任意
上游请求。原独立的 `/admin/cpa/` 面板已删除，旧地址跳转到该页面，见[凭据维护说明](docs/cpa-management.md)
和[验证记录](docs/upstream-credentials-validation.md)。CPA 不接受命令行登录；任何时刻都不得让
两个 sidecar 共享同一组 refresh token。

公开模型按 CPA v8.1.35 的离线目录和账号发现结果审核，由 Gateway 定价和控制权限。
构建镜像时从上游目录快照补入 `claude-opus-5-6` 和 `claude-sonnet-5-6`。部署仍使用 `-local-model`，重启时不会同步在线目录。
Antigravity 默认使用 `gemini-3.8-flash-high`。十个已审 ID 为 `gemini-3-flash`、`gemini-3.1-flash-lite`、`gemini-3.5-flash-lite`、
`gemini-3.8-flash-high`、`gemini-4-argon-high`、`gemini-3.1-pro-low`、`gemini-3.6-flash-high`、
`gemini-3.7-flash`、`gemini-4-argon` 和 `gemini-pro-agent`。
后五个 ID 由 CPA 根据 Antigravity OAuth 账号的模型发现结果注册。调用前可用 `GET /v1/models` 查询
已定价、已授权且有可用账号的模型。显式设置模型路由的部署仍以所配置的模型为限。
Codex Team、Plus 和 Pro 目录中的 `gpt-6.3-astra` 继续支持 Standard 和 Fast。
当前的模型价格、排除规则和历史目录变更见 [CPA 原生模型与价格](docs/cpa-native-models.md) 和
[兼容层升级规程](docs/compatibility-upgrades.md#antigravity-模型限制)。

升级须在维护窗口完成数据库迁移及账号验收，不能仅替换镜像标签；价格随镜像内置目录更新。已有 CPA v8 凭据继续复用。
参见[切换与回滚](docs/cpa-v8-cutover.md)、[模型与价格](docs/cpa-native-models.md)、[上游账号凭据维护](docs/cpa-management.md)和
[v8.1.35 验证记录](docs/cpa-v8.1.35-validation.md)（[v8.1.27](docs/cpa-v8.1.27-validation.md)、[v8.1.22](docs/cpa-v8.1.22-validation.md)、[v8.1.17](docs/cpa-v8.1.17-validation.md)、[v8.1.1](docs/cpa-v8.1.1-validation.md)、[v8.0.77](docs/cpa-v8.0.77-validation.md)、[v8.0.76](docs/cpa-v8.0.76-validation.md)、[v8.0.69](docs/cpa-v8.0.69-validation.md)、[v8.0.59](docs/cpa-v8.0.59-validation.md)、[v8.0.58](docs/cpa-v8.0.58-validation.md)、[v8.0.30](docs/cpa-v8.0.30-validation.md) 保留为历史）。首次 v8 切换的
[历史验证记录](docs/cpa-v8-validation.md)仍保留。

### 5. 初始化 Owner

```sh
./scripts/compose.sh exec gateway gateway bootstrap-owner
```

命令只在 SSH 终端显示一次 24 小时有效的初始化链接；令牌位于 URL fragment，
不会作为 query string 进入代理日志。Owner 注册 Passkey 并离线保存恢复码后，
即可在管理界面创建项目和 API Key。

完整上线、设备登录、备份、恢复与升级流程见
[部署与运维手册](docs/operations.md)。

升级到 `0004_subscription_period_limits.sql`、`0005_official_token_pricing.sql`、
`0006_api_key_lifecycle.sql`、`0007_upstream_accounts.sql` 或
`0009_upstream_allocation.sql` 前必须完成加密备份和恢复演练。迁移是
forward-only：应用后旧二进制会触发未知迁移保护，不能只切回旧镜像。本次 CPA v8
回滚使用能识别同一迁移集的 Gateway 构建，保留切换后的账单和余额，不恢复旧全库。`0005`
的停写、核账、迁移和模型冒烟 7 步见
[升级到 OpenAI API Token 等价成本 v2](docs/operations.md#升级到-0005_official_token_pricingsql)。
`0006` 上线前还必须先生成并安全保存独立 API Key 加密 secret；数据库备份不包含
该文件，恢复或迁机必须携带同一份密钥。`0007` 上线前还必须确认固定版本
CLIProxyAPI 多账号补丁、两账号尝试上限和账号归因追踪契约均通过验证；迁移前历史
统一保留为“未归因”。
`0009` 需要 Gateway 与兼容层配套升级。兼容层先启动并通过健康检查，再启动
Gateway；登录后的生成冒烟会等待 Gateway 就绪。回调或数据库失败返回 503。

## 客户端配置

支持 [百川阁 Connect](docs/connect.md) 的应用可一键申请专属 API Key。请从应用开发者的官方渠道发起，在百川阁核对应用名称、ID 与返回地址后再确认。首版仅按 ID 标注官方名单，无法验证发起方身份。同一账号再次授权同一应用 ID 会交付原 Key。可在「API Keys」筛选「应用授权」、修改有效期或撤销授权。

第三方应用使用 `thirdparty_` 前缀即可接入。开发者可直接运行[无依赖 Node.js 示例](examples/connect/demo.mjs)，或复用 [JavaScript SDK](examples/connect/connect.mjs)。

登录后可从概览创建 API Key。复制密钥后点“去配置客户端”，或点“稍后配置”并从概览继续。
配置好客户端并发送一条消息后，在指南里选择实际使用的 Key，点“检查调用结果”。
检查只读本次打开指南后本人所选 Key 的用量记录，不会替用户发起模型调用。
若多台设备共用同一密钥，结果取最新一条符合条件的调用。尚无记录时请先确认客户端和密钥，
再稍后重试。已完成接入后，概览优先显示余额、订阅剩余和近 7 天扣费。
近期失败可直接定位到近 7 天内对应的请求。浏览器后退或前进会恢复原阅读位置。

接入完成要求有未过期且已启用的 Key，并能在该 Key 的请求明细或
日汇总中查到成功调用。仅计入无错误的 HTTP 2xx 已完成请求（含降级成功），
列出模型、统计令牌和独立搜索不计入。停用 Key、Key 过期或清除全部相关记录后，可能再次
显示接入引导。

“API Keys”直接展示 Key 的状态和到期时间，展开详情可查看默认项目、模型范围和
最后使用时间。管理界面“使用指导”默认展示 OpenCode 快速配置，可切换
手动配置，并按浏览器平台选择 Windows、macOS 或 Linux。
切换客户端和刷新数据时会保留本页的系统选择。Windows 下提供桌面端官方下载与配置脚本。
选择 Plan 规划和 Build 写代码的模型后下载脚本，在 Windows PowerShell 运行并输入
Gateway Key。脚本会写入下载时的本站模型目录和两个默认模型，实际调用权限由 Gateway 检查。
三个系统都有 CLI 和 VS Code 扩展指南，macOS 和 Linux 共用用户级配置示例。

OpenAI Codex、Claude 和 Google Antigravity 各有标签页，展示公共准备及 Windows、
macOS、Linux 的安装、配置和启动步骤。Codex 有 CLI、桌面端和 IDE 扩展，Claude 有 Claude Code、桌面端（推荐第三方
工具 CC Switch）和 IDE 扩展，Antigravity 只有 agy CLI。先安装
[Node.js LTS](https://nodejs.org/en/download)；Windows 按
Win+R，输入 `cmd` 打开命令提示符。Codex 使用 `npm install -g @openai/codex`，Claude
Code 和 agy 使用页面列出的官方 Windows CMD 或 macOS / Linux 安装命令。

为每个客户端或用途创建独立 API Key，需要区分项目时设置 Key 的默认项目。复制所选客户端的
一键配置命令，在终端提示后输入 Key。命令使用当前部署地址，通过 Node.js 处理中文
路径与 UTF-8，修改配置前备份并保留无关设置。Key 不进入复制命令、命令历史或网页存储。

Codex 尊重 `CODEX_HOME`，设置内置 `openai` provider、本站 API 地址（如 `https://ai.xxx.xx/v1`），并通过
`codex login --with-api-key` 保存持久凭据。agy 合并用户级 `settings.json` 的
`modelProvider: "gemini"`，保存站点 origin 和 Key；Windows 使用用户环境变量，
macOS / Linux 使用权限为 `0600` 的独立凭据文件，并配置 Bash / Zsh 自动加载。

配置完成后重新打开终端，用 `codex` 或支持原生 Gemini ID 的客户端发送简单请求，
在“使用统计”核对实际模型和费用。旧 AGY 的 Pro preview/customtools 名称不兼容默认 CPA 链路；
使用 `GET /v1/models` 返回的精确 ID，并在请求参数中设置推理档位。原生入口兼容
AGY 1.2.14 的 Flash-high 和标题请求名称，权限与计费使用解析后的原生 ID。详见
[客户端配置](docs/client-config.md)。

## 开发与验证

项目工具链固定为 Go 1.26.12；`go.mod`、CI、Gateway 和 CPA 插件构建镜像使用同一版本。普通测试不需要外部数据库：

```sh
gofmt -l .
go test ./...
go test -race ./...
go vet ./...
```

PostgreSQL 集成测试带 `integration` build tag，必须指向可丢弃的独立数据库：

```sh
TEST_DATABASE_URL='postgres://gateway:password@127.0.0.1:5432/gateway_test?sslmode=disable' \
  go test -count=1 -tags=integration ./internal/store
```

部署静态检查：

```sh
./scripts/validate-compose.sh
./scripts/compose.sh config --quiet
for script in scripts/*.sh deploy/codex-compat/*.sh; do
  case "$(sed -n '1p' "$script")" in
    '#!/bin/sh') sh -n "$script" ;;
    '#!/usr/bin/env bash') bash -n "$script" ;;
  esac
done
```

CI 还配置了 `govulncheck`、`gosec`、Trivy 容器扫描、CycloneDX SBOM、许可证
检查以及使用锁定 PostgreSQL 17 镜像的独立集成测试 service。本地集成测试仍
需显式设置 `TEST_DATABASE_URL`，避免误用开发或生产数据库。

## 仓库结构

```text
cmd/gateway/             进程入口和 bootstrap-owner/maintenance 命令
internal/config/         配置与 secret 文件加载
internal/identity/       WebAuthn、会话、邀请与恢复流程
internal/server/         HTTP 路由、管理界面、API 认证与统计
internal/proxy/          Responses/compact/models 转发与 SSE usage 解析
internal/limit/          限额领域逻辑
internal/store/          PostgreSQL store、迁移、配额和 usage 聚合
internal/maintenance/    聚合、保留期和陈旧 lease 清理
deploy/                  Caddy、Squid、CPA 插件与镜像构建及镜像锁
scripts/                 secret、验证、出口切换、备份和恢复脚本
docs/                    运维、客户端、安全与兼容层升级文档
```

## 安全边界与限制

- ChatGPT Pro 登录不是官方通用服务端 API。兼容层依赖当前 Codex 协议，可能随
  上游变化失效；Antigravity 路径同样依赖 CPA 固定版本的 Google OAuth 与 Cloud Code 契约。
- 项目不会配置 Platform API 自动计费回退。OAuth 失效时应 fail closed、返回
  明确错误并在后台告警。
- 该部署只适用于同一订阅者本人控制的账号与设备。如果向其他真实用户提供
  服务，必须改成每人独立上游凭证或官方 Platform API，并重新评估条款、计费、
  隐私和数据控制。
- 单 VPS 是可用性单点；容器隔离不能抵御宿主机 root、Docker daemon 或内核被
  攻破。
- 当前 age 密文、解密 identity 和恢复所需 secret 只保存在本机；它们能处理
  数据库逻辑损坏和计划迁机，但不能在服务器或云盘整体丢失后恢复数据。
- 请求正文虽然不落库，但在 TLS 终止和转发过程中会短暂存在于相关进程内存。

详细的资产、信任边界、缓解措施和残余风险见
[威胁模型](docs/threat-model.md)。兼容层升级前必须遵循
[CLIProxyAPI 升级规程](docs/compatibility-upgrades.md)。

## 运维命令

Gateway 二进制支持：

```text
gateway serve             启动 HTTP 服务并自动迁移
gateway migrate           只执行嵌入式数据库迁移
gateway bootstrap-owner   生成首次 Owner 初始化链接
gateway maintenance       立即运行一次聚合与清理
gateway pricing           价格目录工具：show、check、migrate-env（不连接数据库）
gateway version           显示版本与 revision
```

价格工具在无网络、无密钥的独立容器中运行：

```sh
./scripts/pricing.sh check                       # 校验 deploy/pricing/override.json
./scripts/pricing.sh show -builtin -model gpt-6-sol
./scripts/pricing.sh export-legacy               # 仅迁移旧 GATEWAY_USAGE_PRICING_JSON 时使用
```

备份和恢复：

```sh
./scripts/init-backup-key.sh
./scripts/backup-postgres.sh
./scripts/restore-drill.sh backups/gateway-YYYYmmddTHHMMSSZ.dump.age
```

OAuth volume 永不进入数据库备份；灾备后在“上游账号”页面重新授权各账号。
生产数据库由固定 Compose 命名卷持久化；禁止执行
`./scripts/compose.sh down -v`。每日 03:00 UTC 的本地 age 备份、14 组保留、
每月/升级前恢复演练及计划迁机步骤见[部署与运维手册](docs/operations.md)。

## 许可证

Gateway 源码采用 [MIT License](LICENSE)。CLIProxyAPI 的固定版本、提交和 MIT
版权声明见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。
