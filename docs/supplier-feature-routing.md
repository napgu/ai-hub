# 按请求功能选择 API Key 供应商

同一模型接了多家供应商时，可以让基础请求走低价账号，把需要特定接口、输入或工具的请求留给支持它们的账号。网关按照规则筛选可选账号，不查询上游报价，也不根据模型名猜测能力。

## 用 A 和 B 分流

假设 A 和 B 是同一账号池中仅有的两个账号，都已接入同一个 Codex 模型。A 便宜，但不能处理视频、音频和独立搜索。B 能处理这三项。

1. Owner 打开「上游账号」，成员打开「我的供应商」。在 Codex 标签页找到 A 的「功能路由」。
2. 给 A 勾选「排除」中的 `video_read`、`input_audio`、`alpha_search`，然后保存。
3. 打开 B 的「功能路由」，展开「复制同协议供应商的规则」，选 A 并「反向复制」。确认三项都在「仅接受」，选择「严格分流」。
4. 两边的工具匹配方式保持一致。若 A 收到声明本身就会报错，选「含工具声明」。若客户端每次都附带视频工具，且 A 能接受声明，选「忽略仅声明的工具」可让普通对话继续走 A。
5. 保存 B 前，在「路由模拟器」选择目标模型，分别验证下表，再保存。两家配置分别生效，建议在低流量时调整，或在新增供应商时就设好规则。

| 请求 | 含工具声明 | 忽略仅声明的工具 |
| --- | --- | --- |
| 普通文本，包括正文中提到 `video_read` | A | A |
| 仅在 `tools` 中声明内置 `video_read` | B | A |
| 视频引用、视频读取调用历史、实际 `input_audio` 输入 | B | B |
| `POST /v1/alpha/search` | B | B |
| 仅声明 Responses 的 `web_search` 或名为 `web.run` 的函数 | A | A |

「仅接受」默认命中任一项就可参与，「排除」命中任一项即跳过。两栏都空时，供应商可接普通请求，Compact 和 Images 仍需单独勾选。如果希望只在 B 处理音视频和独立搜索，B 的规则内容可写成下面这样。

```json
{
  "only": ["video_read", "input_audio", "alpha_search"],
  "match": "declared",
  "policy": "strict"
}
```

[Owner 桌面截图](screenshots/supplier-rules-owner.png) · [成员移动端截图](screenshots/supplier-rules-member.png)

## 调度策略

规则针对单个协议、已解析的目标模型和该次请求有权使用的账号。网关先按原有权限、套餐范围和第三方授权确定候选，再在**每个资金层内**筛选。一个卖家的规则不能改变其他卖家或平台的账号范围。跨层顺序、并发限制、权重、计费和结算沿用现有机制。

| 命中「仅接受」时 | 同一层内的效果 |
| --- | --- |
| 与其他账号共同调度 `mixed` | 默认策略。符合规则的供应商和官方账号参与原有调度。 |
| 严格分流 `strict` | 只允许在「仅接受」中明确覆盖本次全部受保护功能的供应商，官方账号不兜底。 |
| 允许官方账号兜底 `fallback` | 先选明确覆盖全部受保护功能的供应商，它们不可用且允许重试时再选官方账号。 |

- 受保护功能来自命中的 `strict` 或 `fallback` 规则。若请求同时触发两种策略，严格分流优先。例如视频和音频分别受到保护，单个供应商必须同时列出这两项才能接收复合请求。
- 在该层仍有权限且模型范围不变时，停用、冷却或并发占满不解除保护。要撤销保护，请修改或清空相应规则。移除账号或变更其授权、模型范围也会改变保护范围。
- 若同一层还有官方账号，普通请求仍可分给官方账号。希望普通对话只走 A 时，请同时检查账号池和套餐范围。转到另一资金层时该层独立判断。
- 会话偏好只在符合本次规则的候选中生效。已开始响应或无法确认独立搜索、图片生成或编辑是否已计费时停止重试。详见[供应商请求与搜索](model-suppliers.md)。
- 模拟器仅比较当前管理范围内的规则、启用状态和模型，能预览尚未保存的草稿。它不发送真实请求、不计费，也不模拟用户权限、临时并发、会话归属或 CPA 运行状态。

## 功能范围

| 原生接口 | 典型识别项 |
| --- | --- |
| Codex `POST /v1/responses` | 音频、图片、文件、视频、工具与历史调用、结构化输出、流式、推理强度、服务等级、缓存和会话引用 |
| Codex `POST /v1/responses/compact` | 上下文压缩。只有「仅接受」中明确选择 `responses_compact` 的供应商才会接收 |
| Codex `POST /v1/alpha/search` | 独立搜索接口及网页、文献、图片、打开、点击、页内查找、截图、金融、天气、体育、时间 11 类命令 |
| Codex `POST /v1/images/generations` | 文生图 `images_generations`，流式请求还匹配 `stream` |
| Codex `POST /v1/images/edits` | 图片编辑 `images_edits`，JSON 和上传文件都匹配 `input_image`，流式请求还匹配 `stream` |
| Claude `POST /v1/messages`、`/v1/messages/count_tokens` | 文本、图片、文档、工具、思考、缓存和结构化输出 |
| Gemini `POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent` | 文本、函数、工具选择、思考、流式与结构化输出 |

完整清单见[功能目录](../internal/feature/catalog.go)。识别以客户端请求为准，不能预知模型输出时会调用什么工具。「忽略仅声明的工具」仍匹配指定工具选择、历史调用和相关输入。网页搜索工具和 Alpha Search 是不同功能。选择 `responses` 会让供应商接收普通 Responses 请求。选择其他普通 Responses 功能时，包含这些功能的请求也按现有「仅接受」命中规则参与。Compact 必须单独选择 `responses_compact`。仅接独立搜索或上下文压缩的供应商不会给 `/v1/models` 增补模型。

### 配置 Images 供应商

1. 在 Codex 供应商的模型列表中确认有目标图片模型，例如 `gpt-image-2`。旧账号可以先刷新模型。
2. 在「功能路由」的「仅接受」中勾选「Images 文生图」或「Images 图片编辑」。两项独立生效。只勾选 `image_generation` 工具、`input_image` 或 `stream` 均不会开放这两个接口。若还要接收普通对话，请同时选择 `responses` 或相应的对话功能。
3. 在模拟器中选择图片模型和一个 Images 接口。编辑请求会自动包含图片输入，可额外选择流式响应。确认供应商和调度策略后保存。

例如只接图片生成和编辑、允许官方账号兜底的规则为 `{"only":["images_generations","images_edits"],"policy":"fallback"}`。该供应商只会给 `/v1/models` 增补有权使用的图片模型。供应商会收到提示词和上传的原图、遮罩或图片地址，配置前应确认可以向其提供这些内容。

Images 成功请求按次计费，一次返回多张图也只计一次。Responses 的 `image_generation` 工具仍按原对话规则结算。供应商明确拒绝接口（如 404、405、501）时，网关可在响应开始前尝试下一个符合规则的账号。严格分流不允许官方账号兜底。上游超时、返回 500 或成功响应中缺少有效图片时，网关不会重复发送请求。

可按协议添加精确标识，如 `tool:my_tool`、`function:web.run`、`mcp:docs`、`item:my_call`、`content:my_content`。类型后缀用小写，函数名和 MCP 标签区分大小写。后缀最多 128 个 ASCII 字符，允许字母、数字、点、下划线、短横线，至少包含一个字母或数字。不支持通配符、正则或正文匹配。每条规则最多 128 项，禁止重复或同时列入两栏。

## 资源归属与排障

启用规则后，网关按协议和调用方 API Key 在单实例内维护最长 5 分钟的资源绑定，只保留带作用域的哈希与账号标识。带 `previous_response_id` 的续轮须能找到原响应账号。文件、向量库、容器等外部引用首次出现时需要唯一可确定的目标，发出前即保留绑定，失败也不会立即改投其他账号。撤销规则后，已有绑定在有效期内仍受检查。

| 错误 | 处理方法 |
| --- | --- |
| `400 invalid_feature_request` | 检查请求结构、重复字段和标识长度。功能识别失败时不按普通请求转发。 |
| `409 upstream_resource_conflict` | 检查原账号是否仍可用。绑定过期、重启或引用冲突时，改发完整上下文，或为外部文件指定唯一可用账号。 |
| `503 upstream_feature_unavailable` | 检查所有可用层是否都有规则冲突、停用或缺少支持组合功能的账号。 |
| `429 upstream_concurrency_exceeded` | 符合规则的账号暂时没有空位，稍后重试。 |

路由只能约束账号选择。项目锁定的 CPA v8.1.35 在 Codex [HTTP](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/internal/runtime/executor/codex_executor_execute.go#L226) 和 [SSE](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/internal/runtime/executor/codex_executor_stream.go#L103) 路径会移除 `previous_response_id`。依赖该字段时请提供完整历史，或使用确认支持续接的直连供应商。

用量明细和 CSV 的 `route_features`、`route_reason` 显示识别到的固定标签和调度原因。自定义名称、MCP 标签、资源 ID、提示词及媒体不会写进这些字段。规则配置本身会保留管理员填写的精确标识。保存审计只记录版本、策略、匹配方式和项数等信息。

## 升级与管理接口

升级前备份数据库，按现有流程更新 Gateway，沿用 `SUPPLIERS_ENABLED=true` 并使用项目锁定的 CPA 镜像。迁移 `0071` 为旧供应商添加空规则，`0072` 为用量新增两个默认空字段，`0078` 增加 Images 计费和用量支持。旧记录不回填。换 Key 和刷新模型会保留规则。要恢复原调度，可逐个「恢复默认」并保存。关闭供应商开关会同时停用所有 API Key 供应商。若要回滚到不认识新迁移的网关版本，请按[运维手册](operations.md)恢复匹配的数据库备份。

Owner 使用前缀 `/admin/cpa/api/{provider}/suppliers`，成员使用 `/admin/me/providers/{provider}/suppliers`。沿用管理会话和原有写入防护。

| 相对路径 | 作用 |
| --- | --- |
| `GET /rules` | 获取该协议的目录和当前管理范围的供应商、模型、规则与版本 |
| `PUT /{id}/rule` | 提交 `{"revision":1,"rule":{}}` 可清空版本 1 的规则。版本冲突返回 `409 supplier_changed`，需刷新后确认 |
| `POST /simulate` | 提交 `model`、`features` 和 `declared`。可附带 `id` 和 `rule` 预览编辑，单独附带 `rule` 预览新增 |
