# API Key 模型供应商

在 A 的 `.env` 里设置 `SUPPLIERS_ENABLED=true`，按现有流程更新 Gateway 和 `account-egress`。全局出口是 Shadowsocks 时也要更新 `ss-egress`。数据库迁移自动新增供应商表，不迁移官方账号或 OAuth 凭据。

Owner 在“上游账号”页面选择协议标签页，点击“添加 API Key 供应商”。输入公网 HTTPS Base URL 和 API Key，可选出口节点；不选则继承全局出口。Gateway 会用该出口查询模型列表，只接纳当前网关配置的已定价模型。模型列表接口不支持或没有匹配项时，可手动选择已定价的模型；网络、鉴权、重定向错误不能以手动选择绕过。未提供列表的供应商需发起一次小额调用，确认所选模型和 Key 可用。

| 账号池 | 供应商接口 |
|---|---|
| Codex | `/v1/models`、`/v1/responses`、`/v1/responses/compact`、`/v1/alpha/search`、`/v1/images/generations`、`/v1/images/edits` |
| Claude | `/v1/models`、`/v1/messages`、`/v1/messages/count_tokens` |
| Gemini 原生 | `/v1beta/models`、`/v1beta/models/{model}:generateContent` 或 `:streamGenerateContent` |
| Gemini OpenAI 兼容格式 | `/v1/models`、`/v1/responses` |

客户端调用 [Chat Completions](client-config.md#openai-chat-completions) 时，只有授权的 Codex OAuth 账号能通过 CPA 执行请求。功能路由沿用「Responses 对话」和相应的流式、工具等规则。严格分流仍然生效。API Key 供应商和卖家自有额度回环不接收 Chat 请求。

Base URL 可包含供应商的路径前缀，例如 `https://api.example.com/compatible/v1`。网关按请求格式直接调用 API Key 供应商。Codex API Key 供应商可承接 `/v1/responses/compact`，但每家供应商的实现支持范围不同，管理员须在功能路由的「仅接受」中显式选择「Responses 上下文压缩」。选择「Responses 对话」会让供应商接收普通 Responses 请求；如果规则还选择其他普通 Responses 功能，则符合那些功能的请求也按现有规则参与。未显式选择 compact 的供应商继续不参与该接口，严格分流仍按原规则执行。供应商明确以 404、405 或 501 表示不支持接口时，网关会在响应开始前尝试下一可用账号；严格分流不允许官方账号兜底。超时等结果不确定时不会重试。压缩请求会把完整上下文发给被选中的供应商。`/v1/models` 可从 Codex 供应商追加普通 Responses 或已明确开启的 Images 模型，只有 compact 能力的供应商不会单独增补模型；列表仍按用户和 API Key 权限过滤。

供应商与官方账号共用账单、权限、分组、权重、并发限制和出口绑定。Key 加密保存，换 Key 保留账号索引；删除先停用、等待进行中的请求，然后删除凭据和出口绑定，保留历史账单和权限记录。API Key 供应商没有官方订阅额度查询。并发、短期会话与冷却状态由单个 Gateway 实例维护；不要以多副本部署此功能。

Gateway 核验并转发供应商请求，不向 CPA 传送供应商 URL 或凭据。官方账号仍使用原有 CPA 路径。混合池使用 CPA 现有账号列表和权限接口，官方账号的实时模型可用性仍由 CPA 在每次派发时确认；CPA 管理接口不可用时不会阻断已配置的供应商。已开始输出的请求不会切换账号。一次请求最多向上游发出 4 次尝试；CPA 因并发已满当场拒绝的官方账号，以及没有抢到名额的供应商，不计入次数，请求会继续选择其余候选，因此已满的官方账号不会挡住仍有空位的供应商。

## Gemini 请求格式与上游模型名

1. 在 Gemini 标签页添加 API Key 供应商，填写 HTTPS 地址和 Key。建议地址只填主机和固定前缀，例如 `https://api.example.com/proxy`。末尾已有 `/v1` 或 `/v1beta` 也可识别。
2. 在「功能路由」选择该供应商支持的格式。默认只开启「Gemini 原生」。如果供应商只支持 OpenAI Responses，添加时先勾选「OpenAI 兼容格式（Responses）」并关闭原生。两种格式都支持时可同时勾选。
3. 保存时网关按已启用的格式获取模型列表。原生接口使用 `X-Goog-Api-Key`，Responses 使用 `Authorization: Bearer`。同一供应商的两种格式共用一把 Key。上游不提供模型列表时，按界面提示手动选择。
4. 在已有供应商上新增格式后，点击「获取可用模型」或「手动设置可用模型」，核对该格式支持的模型。每种格式可分别指定实际名称，选择「不支持」会从对应格式中移除该模型。修改功能路由本身不会改写模型列表。

发现模型时优先使用与网关正式 ID 完全一致的名称，再依次检查[已支持的别名](client-config.md#gemini-api)。例如同一供应商原生接口识别 `gemini-4-neon-xhigh`，Responses 接口只识别 `gemini-4-neon` 时，网关分别使用这两个名称。用户权限、Key 白名单、模型规则、用量和价格均按 `gemini-4-neon-xhigh` 判断。网关不改写推理参数。**`gemini-4-carbon` 与 `gemini-4-carbon-high` 分别配置**，其中一个可用不会自动启用另一个。Argon 同理。

OpenAI 兼容格式支持普通和流式 HTTP Responses。供应商必须返回对应的 JSON 或 SSE、有效的完成状态和用量。仅提供 Chat Completions 的供应商不能通过这个开关接入。Gemini 原生请求也不会自动改发到 Responses 接口。

## 更新可用模型

在「上游账号」或「我的供应商」找到 API Key 供应商。若供应商已加入组合，展开对应成员即可操作。

- **获取可用模型** 使用已保存的 Key 和出口请求上游，成功获取非空列表后替换当前设置。
- **手动设置可用模型** 会预选当前模型。勾选至少一个该协议已定价且已开放的模型，点击「保存」即可替换列表。保存不会请求上游，也无需重新输入 Key。请先确认供应商实际支持所选模型。

两种方式共用同一份列表。下次成功获取模型会覆盖手动选择。更新失败时原列表保留，若其他人已修改配置，请重新打开并核对最新列表。修改不会改变功能路由、凭据或出口。

## 原生 Responses WebSocket

外部 Codex API Key 供应商支持按账号开启[原生 WS](responses-websocket.md#混合供应商模式)，包括平台账号、成员账号和组合中的实际成员。先向供应商确认支持 WSS，验证指定出口和模型，再在账号卡片打开「Responses WebSocket」。该设置独立于功能路由。模型列表、流式 SSE 或选择 `stream` 都不会自动打开 WS。

组合仍按原有规则匹配一个成员。普通 HTTP 会话可按功能更换成员，WS 连接固定实际执行成员。若下一轮需要其他成员，须新建连接并发送完整上下文。本站入口及卖家「使用自己的额度」仅保留原有 HTTP 功能。

## 按功能和模型分流

在「上游账号」或「我的供应商」打开「功能路由」，用「仅接受」和「排除」设置接口、输入和工具条件。模型范围可选「不限制」「仅允许所选模型」「禁止所选模型」。网关按用户映射后的目标模型判断。已选模型仍须在供应商实际支持的范围内。OAuth 账号也可设置功能和模型条件。

同一协议、同一归属下的多个 API Key 供应商可组成一个有名称的上游账号。保存前请用「检查路由冲突」确认任何完整请求最多命中一个成员。例如，A 仅接音频、B 仅接视频时，同时带音频和视频的请求会产生冲突。可让 A 额外排除视频，指定由 B 处理这类请求。组合允许部分请求无人支持。

入组会清除成员先前的独立授权和指定账号范围。请在组合上配置使用权限、群组账号池及套餐范围。移出或解散后，成员处于停用状态，原授权不会自动恢复。详见[配置组合及检查路由](supplier-feature-routing.md)。

## Images 图片生成与编辑

1. 在 Codex 标签页添加或刷新供应商，确认模型列表包含目标 GPT Image 模型，必要时手动选择。
2. 打开「功能路由」，在「仅接受」中分别勾选文生图 `images_generations` 和图片编辑 `images_edits`。两项独立生效。空规则、普通图片输入、Responses 工具 `image_generation` 均不会启用这两条路由。若同一供应商还要接普通对话，请同时勾选 `responses`。
3. 在模拟器选择对应图片模型和接口，验证「共同调度」「严格分流」或「允许官方账号兜底」的结果。实际调用时仍检查授权、资金层、并发和账号状态。

被选中的供应商能看到提示词、参考图和遮罩。请仅向可信服务开放图片编辑。网关使用该供应商的 Key，支持手动配置的本站 Key，不使用免填 Key 的“使用自己的额度”回环。网关按成功请求计一次，默认 0.05 美元，上游费用以供应商的约定为准。
未发送请求或上游明确拒绝时才允许按策略换号。超时、断连、无效图片结果、结果不明的 5xx 和已开始输出的请求不会重新发送。

## Codex 联网搜索

开启供应商功能后，支持目标模型的 Codex API Key 供应商默认参与搜索调度，无需新建 Key。对不支持该接口的供应商，可排除 `alpha_search`。
例如，Base URL 为 `https://api.example.com/compatible/v1` 时，网关将搜索转发到
`POST https://api.example.com/compatible/v1/alpha/search`。请向供应商确认该接口可用，
模型列表无法证明供应商支持联网搜索。

网关使用供应商保存的 Bearer Key，按非流式 JSON 转发搜索正文。供应商可看到查询、上下文及正文中的
`id`，不会收到用户的网关 Key、Cookie、会话头或 CPA 内部凭据。成员套餐仍需买家同意第三方服务。
独立搜索允许手动配置的本站 Key，不使用免填 Key 的“使用自己的额度”回环。

网关沿用[全站搜索单价](alpha-search-validation.md#单价和结算)，默认免费。上游供应商如何向 Key
持有人计费由双方约定。若请求尚未发出，或供应商返回 401、403、404、405、429、501，网关可尝试其他合格账号。
请求发出后遇到超时、断连、无效的成功响应或结果不明的服务器错误时，网关停止换号，避免重复调用。

## 本站入口

当供应商的 HTTPS Base URL 与部署配置 `GATEWAY_PUBLIC_URL` 下该协议的 API 地址相符时，Gateway 在进程内验证模型列表并转发请求。匹配包括域名、端口和路径前缀，兼容显式的 443 端口和末尾斜杠。其他域名和同域名下的其他前缀使用原有出口。

每一跳使用该供应商保存的 Key 重新鉴权，有独立的请求 ID、模型权限、并发与额度检查、用量和结算。路由会跳过当前调用链已经经过的本站供应商，继续选择这把 Key 有权使用的其他账号。没有可用上游时按现有错误流程结束。下一笔独立请求可以再次选择这些供应商。本站入口节省了外部网络往返，每一跳仍会占用网关并发名额。

## 出口

- `direct`：Gateway 通过隔离的 `account-egress` 直连公网。仅允许 HTTPS 443，解析结果必须全部是公网地址，建立连接时使用已核验的 IP，TLS 仍以原域名核验，不跟随重定向。
- `shadowsocks` 或绑定账号节点：请求仍按现有出口走代理。Gateway 的出口服务先核验域名及解析结果，再将固定的目标 IP 交给代理；代理不可用时不回退到直连。
- `relay`：已有 B Squid 继续服务官方账号，API Key 供应商另走 `10.77.0.2:3130` 的认证 CONNECT 服务。这只支持部署文档中的 WireGuard 地址 `10.77.0.1`（A）和 `10.77.0.2`（B）。B 必须先加载 `deploy/relay/supplier.override.yml`，配合原 `deploy/relay/docker-compose.yml` 启动；使用同版本已构建的 `account-egress` 镜像（通过 `SUPPLIER_RELAY_IMAGE` 指定），仅允许来自 A 的 WireGuard 流量访问 TCP 3130。A、B 均以 `SUPPLIER_RELAY_KEY_FILE` 指向同一份独立的随机密钥（建议 `openssl rand -hex 32`，至少 32 字节，不含空白），文件权限 `0640`，组为各自的服务组；B 的组可用 `SUPPLIER_RELAY_SECRET_GID` 指定。A 的 `scripts/compose.sh` 会自动加载供应商中转配置。

设 `SUPPLIERS_ENABLED=false` 并重启 Gateway 可停用 API Key 供应商及其组合，保留已有凭据和历史。OAuth 功能路由独立生效。要恢复 OAuth 账号的默认调度，请在该账号的「功能路由」中恢复默认并保存。
