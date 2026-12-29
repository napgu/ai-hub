# 上游归因、实时并发与信息管理

下文描述当前的数据维护接口和回归用例。首次上线的镜像与验收环境见文末历史记录。升级、备份和定时任务配置见[运维手册](operations.md#数据维护)。

## 管理行为

- Owner 的使用统计与 CSV 增加 `upstream_account_id`、`upstream_masked_email`。成功请求使用最终账号，失败请求使用最后尝试账号；历史缺失显示“未归因”，不会根据邮箱或当前账号推测补填。普通用户响应使用独立 DTO，不包含这两个字段。
- 上游账号的并发来自兼容服务的活跃 root 对话计数，包含等待首响应和流式输出。同一 root 在同一账号上的重叠请求、subagent、fork 和 side 对话共享一个名额；切换到其他账号时在新账号独立计数。结束、失败和取消只释放对应 root 的最后一个执行，禁用账号不清零仍在执行的请求。Gateway 自身的请求级 lease 仍按每个请求计数。
- 并发页面进入时立即查询，随后每 5 秒刷新。页面隐藏、离开和退出登录会取消轮询。刷新只改并发数值，保留未提交的账号设置。接口不可用、旧兼容服务不支持、快照失效或缺少某账号时显示“暂不可用”；只有明确采样为零才显示 `0`。
- 迁移 `0087` 将请求明细和已释放预留、已结算消费和历史分摊、日月用量和累计消费、资金与交易分别设为 30、60、180、180 天，默认全部启用。首次自动任务等到升级后的下一个北京时间 04:00。升级前已确认的综合任务继续按原截止时间执行。
- 只清理严格早于 UTC 当日零点减保留天数的记录。自动任务按计划时刻计算，手动任务沿用预览返回的 UTC 截止时间。跨午夜确认不会扩大删除范围。修改类别或天数后必须重新预览。
- 每批删除与进度同事务提交。多个实例共用任务队列，数据库同时只允许一个任务执行。失败等待 1、2、4、8 分钟重试，连续第 5 次失败会暂停并记录告警。任务状态不传递数据库错误原文。
- 修改策略会终止与新策略冲突的自动任务，保留已提交批次和统计。暂停和恢复都不撤销已经提交的删除。
- 删除用户单独手动处理。默认只显示已停用的普通用户，纳入启用中的账号需要额外确认。每批最多 100 人。事务重新核验全部目标，任一不再符合条件则整批回滚并返回原因。空账务账户不阻止删除。
- 用户删除会移除凭证和权限关联，保留安全审计中的原用户、会话及 Key 标识快照；群组已用额度不回退。重复操作 ID 只重放已成功的结果，参数变化会拒绝。

## 接口

所有以下接口限 Owner；写操作要求同源和近期身份验证。预览没有持久化副作用，只要求同源及 Owner 会话。

| 方法与路径 | 输入或响应 |
| --- | --- |
| `GET /admin/upstream-accounts/concurrency` | `{sampled_at, accounts:[{id, active_requests}]}` |
| `GET /admin/information` | 返回策略、存储、最近任务及历史。使用 `estimate=true` 估算可清理条数，使用 `history_only=true` 轮询任务并跳过存储扫描 |
| `PUT /admin/information/settings` | 提交 `revision`、`run_time` 和完整的四项 `policies`。版本过期返回 409 |
| `POST /admin/information/preview` | 提交 `category`、`retention_days`。返回截止时间、影响人数、各表预计删除和保留条数及原因 |
| `POST /admin/information/jobs` | 提交 `operation_id`、`category`、`retention_days`、`cutoff`。成功返回 202 及任务 |
| `GET /admin/information/jobs/{id}` | 查看状态、已提交批次、删除统计、失败次数和下次重试时间 |
| `POST /admin/information/jobs/{id}/pause`、`…/resume` | 提交空对象，暂停或恢复 |
| `GET /admin/information/deletable-users` | 支持 `search`（兼容 `q`）、`limit`、`offset` 和 `disabled_only`，返回候选及匹配的受阻用户 |
| `POST /admin/information/users/delete` | 提交 `operation_id`、`user_ids`、`disabled_only`。资格变化返回 409 和 `blockers` |

类别值为 `runtime`、`consumption`、`summaries`、`finance`。新建清理和预览都要求指定类别。用户列表与删除默认使用 `disabled_only=true`。

`operation_id` 使用规范 UUID。任务创建或删除请求结果不明确时，客户端保持原操作 ID 重试，避免重复提交。使用明细和全员统计的 `cleaned_before` 分别取运行数据和汇总的清理边界。

## 数据保留与并发安全

请求相关记录以请求发生时间为准，即使结算时间较晚或请求明细已经自动过期，也会使用预留时间或账本的 `usage_requested_at`。请求必须结束，资金及额度预留必须已经结算或释放。当前可用资金批次、有效订阅及仍被保留记录引用的历史不会删除，当前余额、订阅余额和群组已用额度不重算。

清理删除符合条件的消费分摊、预留、账本、操作快照、失效资金批次和已结束订阅历史。删除账务操作后保留只有操作 ID 和清理时间的 tombstone，不含金额或用户外键；重用 ID 返回 `billing_operation_cleaned`。

账本、订阅操作快照和 Key 历史仍拒绝普通 UPDATE/DELETE。清理必须在同一事务中授权确切记录，用户删除必须在同一事务中完成目标核验。清理、汇总、自动保留期清理和用户删除共享数据库 advisory lock。预览在独立的可重复读事务中执行，结果可能随结算、退款或其他批次变化。

旧日/月汇总分批删除，跨截止日期的月份按剩余日汇总与完整明细重建可累加指标，无法精确计算的 p95 保留 NULL。迟完成请求和新增维度先持久化到日汇总，避免既有快照遮蔽新增用量，或明细再次过期后丢失增量。后续自动汇总会遵循已确认的清理边界；旧月记录由清理任务统一删除和计数，避免自动汇总少报删除数或重新生成已清理历史。

运行数据只清理已结束、预留已结算或释放且没有活跃并发租约的请求。过期计数器仍有关联预留时继续保留。资金与交易清理按固定顺序锁定本批受影响的账务账户。清理订阅周期前检查预留层、资金来源、分摊和账本引用。默认批量是 500，关联的明细行可能更多。

迁移 `0088` 引入账号和卖家累计消费表。消费明细删除与写入汇总同事务执行。完整 UTC 日内的历史请求和消费参与统计，按群组周期边界拆分相关费用。明细过期后，起止时间只覆盖部分日期的查询无法还原日内分布，只纳入完整覆盖的汇总区间。已清理的汇总不能通过延长策略恢复。存储占用包含索引，共用表按行数估算，删除后数据库可以复用空间，磁盘文件不一定立即缩小。

## 分类清理回归

在一次性 PostgreSQL 测试库上使用下列命令。浏览器测试使用合成数据。

```sh
go test -mod=readonly -count=1 ./...
go vet -mod=readonly ./...
TEST_DATABASE_URL='<disposable PostgreSQL>' go test -count=1 -tags=integration ./internal/store \
  -run 'TestInformation|TestRetention|TestGlobalUsage|TestBillingRefundHistory|TestBillingPlanQuantityReceiptRetention|TestGroupMemberUsageSurvives|TestTenantUserDeletion|TestModelMultiplierMigration'
INFORMATION_ONLY=1 node internal/server/testdata/information_browser.cjs
```

- 升级前已有综合任务、六个实例同时调度、修改策略和暂停恢复、失败回滚与告警。
- 30、60、180 天边界，跨月和迟到结算，5,001 条明细分批清理，额度与余额不变，卖家与群组统计在汇总有效期内保持一致。
- 受限订阅有待结算或跨批次的预留层时保留旧周期。结算并清理分摊后，旧周期可再次清理。
- 已停用用户在提交前重新启用、并发充值或请求入场时重新检查整批。确认名单、显示阻止原因和失败重试覆盖移动端与桌面端。

[桌面](screenshots/information-desktop.png) · [深色](screenshots/information-dark.png) · [移动端](screenshots/information-mobile.png) · [删除前复核](screenshots/information-delete-review.png) · [删除被阻止](screenshots/information-deletion-blocked-desktop.png)

## 首次上线的历史验证记录

2026-09-22 完成以下验证。宿主机没有 Go/C 编译器，使用已校验官方 Go 1.26.8 和项目固定的 Go Docker 镜像；PostgreSQL 17 使用独立 localhost 端口及临时数据目录。信息清理测试使用各自临时 schema，避免影响其他历史统计测试。

```sh
go build ./cmd/gateway
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
TEST_DATABASE_URL='<disposable PostgreSQL>' go test -count=1 -tags=integration ./internal/store
TEST_DATABASE_URL='<fresh disposable PostgreSQL>' go test -race -count=1 -tags=integration ./internal/store
gofmt -l .
git diff --check
```

覆盖：归因成功/流式/失败/取消/切换、JSON/CSV 权限隔离、并发等待/长流/取消/超时/禁用/重复释放；UTC 边界、跨月、超过默认明细保留期、迟结算请求、任务恢复、防重复充值、余额及群组额度不变、清理与结算/汇总并行；空用户删除、清理后删除、Owner 拒绝、整批回滚及新请求/充值竞争。

Node 页面交互测试和三套 Chromium 浏览器回归通过，包括任务创建重试保留操作 ID、近期验证、删除冲突展示、并发刷新保留编辑内容、离页停止以及管理员/普通用户隔离。截图：

- [信息管理桌面](screenshots/information-desktop.png)、[信息管理移动端](screenshots/information-mobile.png)
- [实时并发桌面](screenshots/upstream-concurrency-desktop.png)、[实时并发移动端](screenshots/upstream-concurrency-mobile.png)

兼容服务最终补丁在固定上游提交 `c77b1369` 上通过应用检查、九个相关包测试、并发与分配竞态测试及执行器安全回归。最终镜像构建及 `scripts/test-sidecar-image.sh` 隔离冒烟通过，包括内部并发接口认证、匿名拒绝和采样格式。

- 补丁 SHA256：`cad1f15d9d14a85416cb6599ca85b42d97453d1903898f90979878d39f20f714`
- 兼容服务镜像：`codex-gateway-compat:v7.2.150-c77b1369-cad1f15d9d14a854-codex-only`
- gateway 最终验证镜像：`codex-gateway-gateway:v0.0.0-information-validation`，仅供本次本地验证；两项最终镜像通过隔离副本的 `scripts/compose.sh build gateway codex-compat` 构建。

当前工作目录缺少 Cloudflare Tunnel token，因此未改动现有配置；`scripts/validate-compose.sh` 在隔离副本、示例配置及一次性凭证下通过全部 Compose、镜像锁、网络、安全和代理校验。未启动或更新部署服务，也未对现有数据库执行历史清理。上线时应按既有发布流程为 gateway 生成不可变版本标签，并配套更新上述兼容服务镜像和两项迁移。
