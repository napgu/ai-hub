# Codex 独立联网搜索

## 升级

先备份数据库。使用同一份代码构建两个服务，先更新插件，再更新网关。

```sh
./scripts/compose.sh build codex-compat gateway
./scripts/compose.sh up -d --no-deps --force-recreate codex-compat
./scripts/compose.sh up -d --no-deps --force-recreate gateway
```

网关启动时应用 `0070_alpha_search.sql`，更新用量明细、日汇总和月汇总的端点约束，
新增搜索单价设置和按次结算规则。已有价格和历史账务不变。旧版网关无法识别新增的迁移，
如需回滚请按[运维手册](operations.md)恢复与目标版本匹配的数据库备份。

CPA 仍锁定为 v8.1.22。插件代码随镜像构建，只有 CPA 版本号相同不能说明插件已更新。
网关在发送搜索正文前检查插件的 `alpha_search_v1` 能力，缺失时返回
`503 upstream_search_protocol_unavailable`，该检查只影响搜索。

## 单价和结算

Owner 在“模型定价 → Alpha Search 联网搜索”设置全站单价并填写原因。默认值为
`0`，可随时设回 `0`。例如设置 `0.01`，一次请求中有三个查询，基础费用为
`0.01 USD`。分别发送三个成功请求，基础费用为 `0.03 USD`。

- 单价使用精确十进制美元金额，最多 18 位整数和 12 位小数。通过
  `GET /admin/billing/alpha-search-price` 读取当前值和版本。保存使用同路径的
  `PUT`，提交字符串 `usd_per_request`、当前 `revision`、唯一 `operation_id` 和 `reason`。
  写操作沿用 Owner 权限、同源和近期验证设置。并发修改返回 409，重复提交同一操作可安全重放。
- 准入时在同一数据库事务中读取单价并记录到 `pricing_snapshot.alpha_search_usd_per_request`。
  单价缺失或无法读取时拒绝请求。结算和故障恢复都使用该快照，流水的
  `transaction_snapshot.alpha_search_usd_per_request` 保留原价。调价审计事件为
  `billing.alpha_search_price_updated`。
- 单价为零时无需资金，仍检查用户与 Key 的模型权限、账号使用范围、请求限额和并发。
  正价请求使用现有资金来源顺序、账号池及自用规则，官方订阅仍按其渠道倍率扣减。
  模型的 Token 单价和模型倍率不参与搜索结算。没有合格资金或自用账号时返回 429。
- 只有归因成功、返回有效搜索 JSON 并完成写入才计费。失败和取消不扣费，已准入的搜索计入流量配额。
  账务重试不会重复扣费。客户端重新发起的独立请求单独计次，正文中的 `id` 用于会话关联。
- [桌面定价页](screenshots/model-pricing-desktop.png)和[手机定价页](screenshots/model-pricing-mobile.png)
  使用示例数据。客户端示例见[独立联网搜索](client-config.md#codex-独立联网搜索)。

## 转发和隔离

仅开放 `POST /v1/alpha/search`。网关拒绝超过 16 MiB 的请求，校验顶层模型和会话字段。
用户路由命中后只替换顶层模型，按目标 Codex 模型验证权限。请求由 CPA 的独立搜索接口执行，
使用授权的 Codex OAuth 账号、该账号的出口和会话并发限制。没有合格账号时不会切换到 API Key 供应商。

CPA 的独立搜索路径没有常规生成请求的完整调度元数据和完成回调。插件依据网关认证后的
API Key 作用域隔离会话，在选号后报告账号归因。网关在请求结束时用管理凭据和一次性请求标识
通知插件释放并发，重复通知安全。连接中断时只重试释放操作。网关对搜索转发设置两分钟超时，
插件在后续调度时清理超过五分钟的遗留记录。搜索正文和结果不进入网关日志、账务或使用明细。

## 验证记录

- 使用 Go 1.26.12 和临时 PostgreSQL 17.6 验证了迁移、真实网关路由、模型路由改写、
  请求限额、单价读写与审计、零余额免费使用、正价扣费、调价后恢复结算及日月汇总。
  无归因、无效响应、失败和取消均未产生扣费。网关集成测试使用模拟 CPA。
- 使用锁定版本的 CPA 进程加载编译后的插件，21 项端到端测试全部通过。搜索测试使用模拟网关
  和本地 HTTPS 上游，验证了指定账号出口、账号归因、不同 Key 的会话隔离与并发释放。
  未使用真实供应商账号。
- 通过 Chromium 检查了桌面和手机定价页、保存单价、恢复免费以及搜索用量标识。

可在配置了独立测试库的环境中复测网关。请将 `TEST_DATABASE_URL` 指向可丢弃的测试库。

```sh
go test -count=1 -tags=integration -run 'AlphaSearch|TestEmbeddedMigrationsCoverRequiredSchema' \
  ./internal/store ./internal/server ./internal/proxy
```

构建 `codex-compat` 时会运行插件的 `TestAlphaSearch`。升级后可按[客户端示例](client-config.md#codex-独立联网搜索)
发送一次搜索，检查返回的 `output` 和用量明细中的搜索记录。核对账务时以该次请求保存的单价为准。
