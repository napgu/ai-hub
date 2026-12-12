# 套餐限购

每个套餐可以设置限购数量，`0` 表示不限购，上限 1,000,000。购买每份订阅计 1 份。成员套餐每成功续费一期也计 1 份，新购和续费共享名额。官方套餐续费仍不计入。商家可以重置已购计数，限购数量保持不变。

## 行为

- 成员套餐每份固定买 1 期，仍可批量购买独立订阅。续费固定 1 期，开始时间为当前周期结束时。若当前周期后已有权益，等到最后一个已购周期开始才可再续。
- 迁移 `0062` 引入 `billing_plan_purchase_limits`。迁移 `0066` 将成员套餐最低期数统一为 1，只提高实际变更的套餐版本。保留所有上架和审核状态、已购权益、成交快照和限购计数。历史续费不补计。
- 购买和成员续费使用同一计数行，原子检查并累加。扣款、分账和权益变更在同一事务内，余额不足和其他交易失败会回滚计数。同一 `operation_id` 重放返回原成交结果。退款不归还名额。
- 成员套餐新购或续费提交多期返回 `400 member_plan_single_period`。下一期已购时续费返回 `409 next_period_already_paid`。剩余份数不足返回 `409 plan_sold_out`，整笔拒绝。
- 商家可设置 `purchase_limit`。省略时保持原值（新套餐为不限购），只改限购不提高套餐版本，也不改变审核状态。Owner 和卖家分别在自己的套餐管理中查看已购数量和起算时间。买家看到限购值和剩余份数。
- Owner 使用 `POST /admin/billing/plans/{id}/purchases/reset`，卖家使用 `POST /admin/me/plans/{id}/purchases/reset`。仅接受 `{}`，只允许当前商家重置未删除的套餐。重置写审计 `billing.plan_purchases_reset`。
- 控制台的成员购买与续费确认固定为 1 期。续费入口区分已售罄与已有后续权益，卖家表单可设置限购，最低期数固定。官方套餐保持多期选择，售罄后的续费不受限购影响。

订阅读取接口 `GET /admin/billing/me` 的成员套餐绑定包含 `plan.member_plan: true`。下一期已购或限购已满时，
`can_renew` 为 `false`，并附上 `renewal_block_reason`。这两个原因分别为 `next_period_already_paid` 和 `plan_sold_out`。
提交时以事务内的有效周期和最新名额为准。

## 验证方式

本次通过全量 Go 单元测试，Store 和 Server 的 PostgreSQL 集成套件，以及成员套餐集成测试的 `-race` 复跑。
测试使用 Go 1.26.12 和隔离的 PostgreSQL 16。两个 Node 界面测试和两套桌面及移动端 Playwright 测试也已通过。

- `go test -count=1 ./...` 验证输入、接口状态码、权限、目录与成交结果的计数可见性。
- 使用一次性 PostgreSQL，运行 `TEST_DATABASE_URL=… go test -count=1 -tags=integration ./internal/store ./internal/server`。覆盖成员新购和续费争抢最后名额、同一订阅并发续费、跨期后再次续费、失败回滚、历史权益和幂等响应，以及官方套餐售罄后续费。
- `node --test internal/server/testdata/billing_plans.cjs internal/server/testdata/marketplace_ui_test.cjs` 验证购买和续费的周期选择、续费不可用提示、剩余名额及商家重置。
- 使用 `PLAYWRIGHT_MODULE=… node internal/server/testdata/plan_purchase_limits_browser.cjs` 和 `PLAYWRIGHT_MODULE=… node internal/server/testdata/marketplace_browser.cjs` 检查桌面与移动端界面。

[Owner 套餐页](screenshots/plan-purchase-limits/owner-plans-desktop.png) · [编辑限购](screenshots/plan-purchase-limits/owner-editor-desktop.png) · [成员套餐页（桌面）](screenshots/plan-purchase-limits/member-plans-desktop.png) · [成员套餐页（手机）](screenshots/plan-purchase-limits/member-plans-mobile.png) · [购买超出剩余（桌面）](screenshots/plan-purchase-limits/member-purchase-desktop.png) · [购买超出剩余（手机）](screenshots/plan-purchase-limits/member-purchase-mobile.png)

成员套餐单期购买（[桌面](screenshots/plan-purchase-limits/member-single-period-purchase-desktop.png) · [手机](screenshots/plan-purchase-limits/member-single-period-purchase-mobile.png)） · 下一期续费（[桌面](screenshots/plan-purchase-limits/member-next-period-renewal-desktop.png) · [手机](screenshots/plan-purchase-limits/member-next-period-renewal-mobile.png)） · [续费可用状态](screenshots/plan-purchase-limits/member-renewal-eligibility-desktop.png)
