# 人民币充值、咕嘎币支付与 API 美元额度验证

人民币只用于登记实收。用户可用到账的咕嘎币购买套餐，也可直接支付 API 费用。**钱包每扣 Guga 1.00 抵扣 US$1.00**，不使用充值比例、套餐档位或成本报表的人民币汇率。

## 入账规则

咕嘎币（Guga）沿用原账本精度。原余额 20、欠款 5 和每期价格 8 分别显示为 Guga 20.00、-Guga 5.00 和 Guga 8.00。网页将 Guga 前缀显示为水滴形 G。辅助阅读、原生文本提示和复制整段文字时保留 Guga。金额详情中的复制按钮只复制原始十进制数值。

在“管理中心 → 账务管理”选中用户，填写操作原因并核对预计余额。单人和批量充值都默认登记人民币实收。下图使用测试账户，两种方式各输入 20，示例比例为每 ¥1.00 发放 Guga 2.00。

| 按实际收款折算 | 管理员发放咕嘎币 |
| --- | --- |
| ![实收 20 元折算到账 40](screenshots/guga/converted.webp) | ![直接到账 20](screenshots/guga/direct.webp) |
| 实收 ¥20.00，入账 Guga 40.00，流水保留成交时的比例。 | 直接入账 Guga 20.00，流水没有人民币实收和比例。 |

两种方式均先抵扣欠款。若原余额为 -Guga 5.00，直接发放 Guga 20.00 后余额为 Guga 15.00。用户查看[手机端充值说明](screenshots/guga/balance.webp)后按提示备注用户名，仍需管理员核实到账。充值与余额调账分开处理。

## 套餐与按量支付

固定套餐的每期售价与每期额度独立设置。以[示例套餐](subscription-center.md)为例，钱包余额 Guga 100.00，花 Guga 24.00 购买一期后剩 Guga 76.00，并获得本期 US$100.00 额度。续费只追加后续权益。退款按原成交实付和可退周期退还咕嘎币。订阅和群组额度不能转入钱包。

以下三笔为独立示例，假设站内计费 US$5.00，模型和渠道倍率均为 1×，无群组支付，且允许余额补扣。

| 符合条件的订阅 | 订阅消耗 | 余额扣款 | 实际扣费 |
| --- | --- | --- | --- |
| 无 | US$0.00 | Guga 5.00 | US$5.00 |
| 额度充足，订阅优先 | US$5.00 | Guga 0.00 | US$5.00 |
| 仅剩 US$2.00，订阅优先 | US$2.00 | Guga 3.00 | US$5.00 |

有群组时，先在共享额度和成员上限内支付。个人部分按受理时的来源顺序、模型范围和扣费开关分配。保留原来的透支、自用和卖家专属请求规则。API 原价按请求的基础价格和用量计算，官方额度按[本次请求的渠道倍率](billing-channels-validation.md)结算。

下图展示另外两笔相同的混合支付。合并后群组支付 US$1.00，订阅消耗 US$1.50，钱包扣 Guga 2.50 抵扣 US$2.50，合计实际扣费 US$5.00。另有 US$0.50 未覆盖，不计入实扣。

![两笔请求的原价、实际扣费与分摊](screenshots/guga/mixed.webp)

[查看手机端折叠流水](screenshots/guga/folded.webp)

## 流水与使用统计

请求明细、筛选条件下跨页汇总、账务流水和折叠汇总可返回 `funding`。金额均为十进制字符串，以正数表示各来源的用量。无结算记录或无法可靠拆分时省略该对象，页面仅显示有记录的金额。

| 字段 | 核对方式 |
| --- | --- |
| `original_cost_usd` | 请求原价，未乘模型或渠道倍率。旧流水缺少原价时，与使用统计一样按当时的结算记录还原，无法还原时省略 |
| `charged_usd` | 实际扣费等于 `funding.group_usd`、`funding.subscription_usd` 和 `funding.wallet_usd` 三者之和 |
| `funding.wallet_guga` | 钱包实扣，数值等于 `funding.wallet_usd`。不要把两项相加 |
| `funding.uncovered_usd`、`funding.self_use_usd` | 未覆盖费用、自用免扣费用，均不计入实扣 |
| `cash_delta_guga` | 逐笔账务流水中带正负号的钱包变动，沿用 `cash_delta_usd` 的数值。消费已购额度不会再次扣除购买价 |
| `price_usd`、`allowance_usd` | 套餐历史字段分别表示咕嘎币售价与每期美元额度 |

## 充值接口与重试

`POST /admin/billing/users/{user_id}/recharges` 仍要求同源、Owner 权限和近期身份验证。每笔请求提供独立的 `operation_id` 和 `reason`。金额为正的十进制字符串，最多 18 位整数、6 位小数，账本最多保留 12 位小数。

| 请求中的金额字段 | 处理方式 |
| --- | --- |
| `"guga_amount": "20"` | 按原值入账。不能同时传入实收或比例。 |
| `"cny_amount": "20", "expected_usd_per_cny": "2"` | 按实收折算，服务端在入账事务内检查预览比例。 |
| `"cny_amount": "20"` | 兼容原客户端，按入账时的比例折算。 |

- 预览比例失效时返回 `409 recharge_rate_changed`，该笔未入账。刷新后先确认新金额，再提交。
- 响应丢失时用**原操作 ID 和原请求**核对。服务端优先返回已提交的流水，即使比例已变也不会重算。更换入账方式须另建操作。
- 批量充值每人独立记账。重试会跳过成功项，待核对项保留原请求并从新比例的预计合计中排除。刷新或退出前先核对未决交易，避免另开一笔重复发放。
- `GET /admin/site` 仅在登录且充值卡片启用时提供 `recharge.guga_per_cny`。读取比例失败时保留收款说明并提示联系管理员。公开页面和管理设置权限不变。

## 上线核对

1. 此次变更无需新增迁移或批量更新余额。原有 `*_usd`、`usd_per_cny` 和历史快照保持兼容。模型基础定价、全员成本报表和原有导出保留原单位。
2. 上线前核对充值比例、模型价格覆盖、模型与渠道倍率、在售套餐和采购成本。确认旧表单的未决请求，先部署兼容接口，多实例更新完毕再刷新页面。核对同一账户的余额、欠款、已购周期、在途结算、历史实收和预计到账。
3. 检查站点补充说明、收款码图片、官方及成员套餐名称和说明。下面的只读查询列出可能沿用旧单位的文字，逐条确认哪些是实际收款，哪些是站内定价。图片需另行查看。编辑成员套餐前留意审核规则。
4. 回退时先停止使用新表单，按操作 ID 和流水核对未决请求，切回旧版本并刷新。保留已入账记录、已购周期和在途请求，无需反向换算金额。

```sql
WITH copy_to_check(source, content) AS (
    SELECT 'site_settings.recharge_note', recharge_note FROM site_settings
    UNION ALL
    SELECT 'billing_plans/' || id::text, name || ' ' || description
    FROM billing_plans WHERE deleted_at IS NULL
)
SELECT source, content FROM copy_to_check
WHERE content ~* '(USD|CNY|RMB|美元|美金|人民币|[$¥￥]|[0-9][[:space:]]*元)';
```

## 回归检查

在仓库根目录执行。集成测试的 `TEST_DATABASE_URL` 指向一次性 PostgreSQL 数据库。浏览器用例使用模拟接口，截图不含线上交易。

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
go test -count=1 -timeout=25m -tags=integration ./internal/store ./internal/server
node --test internal/server/testdata/{*_ui_test,billing_batch,billing_user_selection,billing_plans,billing_source_preferences,model_picker}.cjs
export PLAYWRIGHT_CHROMIUM_EXECUTABLE=/usr/bin/chromium
for suite in overview quota_visualization usage_details groups_access billing_cash site_settings \
             subscription_gallery billing_plans plan_editors official_discount marketplace plan_scopes
do
    node "internal/server/testdata/${suite}_browser.cjs" || exit 1
done
```

- 验证负余额、极小额、超过安全整数范围的完整精度、复制、流水收支方向和自用零扣款。
- 验证管理员发放与实收互斥、旧请求兼容、比例变化、重复提交及响应丢失。三人各实收 ¥20.00，第一人按比例 2 入账后响应丢失，其余两人按新比例 3 入账，核对后总计 Guga 160.00。
- 对照每笔请求和折叠汇总，检查纯余额、纯订阅、混合渠道、群组、关闭余额、自用、未覆盖与透支。按模型和个人汇总都只能关联同一用户的请求和扣费流水。
- 对照[订阅卡面与说明](subscription-center.md)，核对折扣前后价格、自选金额档位、多份多期、余额缺口、续费、退款和卖家净收入。检查桌面及窄屏下的金额前缀、删除线和长金额换行。
