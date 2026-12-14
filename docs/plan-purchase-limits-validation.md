# 套餐限购

每个套餐可以设置限购数量，`0` 表示不限购，上限 1,000,000。只要 `purchase_limit > 0`，平台套餐和成员套餐的新购都只能买 1 期。每份新订阅计 1 份，一次买 3 份计 3 份。限购套餐续费只能在当前周期已经开始且当前周期后没有已购权益时追加下一期，每次续费计 1 份，新购和续费共享名额。

退款时最多释放 1 个名额。只有原套餐仍可售且计数大于 0 时才减 1；计数已为 0 或套餐已下架、删除、暂停销售等不可售状态时保持不变。一次退款涉及多个权益周期时仍只释放一个名额。商家可以重置已购计数，限购数量保持不变。

## 行为

- 限购套餐每份固定买 1 期，仍可批量购买独立订阅。续费固定 1 期，开始时间为当前周期结束时；当前周期尚未开始时不能续费，已有下一期时也不能再续。成员套餐仍按既有规则每份固定 1 期。
- 多期请求继续返回兼容错误码 `member_plan_single_period`（400），该错误也适用于限购平台套餐。
- 迁移 `0062` 引入 `billing_plan_purchase_limits`。迁移 `0066` 将成员套餐最低期数统一为 1，只提高实际变更的套餐版本。保留所有上架和审核状态、已购权益、成交快照和限购计数。历史续费不补计。
- 限购套餐购买按份数占用名额，续费每次占用 1 个名额。计数在购买或续费事务内原子检查并累加；扣款、分账和权益变更失败时整体回滚。同一 `operation_id` 重放返回原成交结果。
- 退款与退款入账在同一事务中处理，至多将仍可售套餐的正计数减 1。剩余份数不足时返回 `409 plan_sold_out`，整笔购买或续费拒绝。
- 商家可设置 `purchase_limit`。省略时保持原值（新套餐为不限购），只改限购不提高套餐版本，也不改变审核状态。Owner 和卖家分别在自己的套餐管理中查看已购数量和起算时间。买家看到限购值和剩余份数。
- Owner 使用 `POST /admin/billing/plans/{id}/purchases/reset`，卖家使用 `POST /admin/me/plans/{id}/purchases/reset`。仅接受 `{}`，只允许当前商家重置未删除的套餐。重置写审计 `billing.plan_purchases_reset`。
- 控制台对限购套餐的购买与续费确认固定为 1 期，并显示名额占用。续费入口区分已售罄、当前周期尚未开始及已有后续权益。未限购的官方套餐保留多期购买与续费能力；成员套餐仍固定为 1 期。

订阅读取接口 `GET /admin/billing/me` 的套餐绑定包含 `plan.member_plan`。下一期已购、当前周期尚未开始或限购已满时，
`can_renew` 为 `false`，并附上 `renewal_block_reason`，分别可能为 `next_period_already_paid`、`current_period_not_started` 或 `plan_sold_out`。
提交时以事务内的有效周期和最新名额为准。

## 固定期数与金额档位（2026-12-14）

- [购买限购套餐](screenshots/plan-purchase-limits/official-limited-purchase-mobile.png)时，份数仍可编辑，期数以“每份固定 1 期”显示。[续费](screenshots/plan-purchase-limits/member-next-period-renewal-mobile.png)直接显示本次续费 1 期及生效时间。切换回未限购官方套餐可重新选择期数。
- [自选金额示例](screenshots/multi-subscriptions/custom-purchase-mobile.png)中，达到 10 美元给 1.5 倍，达到 20 美元给 2 倍。填写 20 美元、购买 2 份各 3 期时，总价为 120 美元，每份每期额度为 40 美元。
- Go 和 Node 测试覆盖两个门槛的等值及上下相差 0.000000000001 美元的报价。PostgreSQL 测试覆盖多份购买和折扣续费。Playwright 使用模拟数据在桌面和手机尺寸下验证购买、续费及切换套餐。

## 限购计数验证（2026-12-14）

- Go 1.26.11 下 `go test -count=1 ./...` 通过。
- PostgreSQL 16 下完整 Store 和 Server 集成套件 `TEST_DATABASE_URL=… go test -count=1 -tags=integration ./internal/store ./internal/server` 通过。另行定向复跑了新增的限购、退款、无绑定订阅耗尽和账号并发默认值场景。
- `node --test internal/server/testdata/billing_plans.cjs internal/server/testdata/marketplace_ui_test.cjs internal/server/testdata/tenant_providers_ui_test.cjs internal/server/testdata/upstream_account_ui_test.cjs` 通过，覆盖限购单期购买确认、续费提示和供应商默认并发表单。
- `plan_purchase_limits_browser.cjs` 和 `tenant_providers_browser.cjs` 的桌面及手机 Playwright 检查通过，截图已刷新。
- `gofmt -l .` 无输出。未知账号仍按既有逻辑回退为 1，新建 OAuth 登录账号默认并发为 3。

## 原成员套餐实现的历史验证（2026-12-12）

以下历史记录对应原成员套餐限购实现，不验证本次新增的数据库规则。历史实现提交时记录了以下验证结果。

原实现提交时通过全量 Go 单元测试，Store 和 Server 的 PostgreSQL 集成套件，以及成员套餐集成测试的 `-race` 复跑。
测试使用 Go 1.26.12 和隔离的 PostgreSQL 16。两个 Node 界面测试和两套桌面及移动端 Playwright 测试也已通过。

- `go test -count=1 ./...` 验证输入、接口状态码、权限、目录与成交结果的计数可见性。
- 使用一次性 PostgreSQL，运行 `TEST_DATABASE_URL=… go test -count=1 -tags=integration ./internal/store ./internal/server`。覆盖成员新购和续费争抢最后名额、同一订阅并发续费、跨期后再次续费、失败回滚、历史权益和幂等响应，以及官方套餐售罄后续费。
- `node --test internal/server/testdata/billing_plans.cjs internal/server/testdata/marketplace_ui_test.cjs` 验证购买和续费的周期选择、续费不可用提示、剩余名额及商家重置。
- 使用 `PLAYWRIGHT_MODULE=… node internal/server/testdata/plan_purchase_limits_browser.cjs` 和 `PLAYWRIGHT_MODULE=… node internal/server/testdata/marketplace_browser.cjs` 检查桌面与移动端界面。

[Owner 套餐页](screenshots/plan-purchase-limits/owner-plans-desktop.png) · [编辑限购](screenshots/plan-purchase-limits/owner-editor-desktop.png) · [成员套餐页（桌面）](screenshots/plan-purchase-limits/member-plans-desktop.png) · [成员套餐页（手机）](screenshots/plan-purchase-limits/member-plans-mobile.png) · [购买超出剩余（桌面）](screenshots/plan-purchase-limits/member-purchase-desktop.png) · [购买超出剩余（手机）](screenshots/plan-purchase-limits/member-purchase-mobile.png)

成员套餐单期购买（[桌面](screenshots/plan-purchase-limits/member-single-period-purchase-desktop.png) · [手机](screenshots/plan-purchase-limits/member-single-period-purchase-mobile.png)） · 下一期续费（[桌面](screenshots/plan-purchase-limits/member-next-period-renewal-desktop.png) · [手机](screenshots/plan-purchase-limits/member-next-period-renewal-mobile.png)） · [续费可用状态](screenshots/plan-purchase-limits/member-renewal-eligibility-desktop.png)

官方限购套餐购买（[桌面](screenshots/plan-purchase-limits/official-limited-purchase-desktop.png) · [手机](screenshots/plan-purchase-limits/official-limited-purchase-mobile.png)） · [供应商并发默认值（桌面）](screenshots/tenant-providers-member-desktop.png) · [供应商并发默认值（手机）](screenshots/tenant-providers-member-mobile.png)
