# 咕嘎币充值与订阅验证

## 入账规则

咕嘎币（Guga）沿用原账本精度。原余额 20、欠款 5 和每期价格 8 分别显示为 Guga 20.00、-Guga 5.00 和 Guga 8.00。网页将 Guga 前缀显示为水滴形 G。辅助阅读、原生文本提示和复制整段文字时保留 Guga。金额详情中的复制按钮只复制原始十进制数值。

在“管理中心 → 账务管理”选中用户，填写操作原因并核对预计余额。下图使用测试账户，两种方式各输入 20，示例比例为每 ¥1.00 发放 Guga 2.00。

| 直接发放咕嘎币 | 按实际收款折算 |
| --- | --- |
| ![直接到账 20](screenshots/guga/direct.webp) | ![实收 20 元折算到账 40](screenshots/guga/converted.webp) |
| 直接入账 Guga 20.00，流水没有人民币实收和比例。 | 实收 ¥20.00，入账 Guga 40.00，流水保留成交时的比例。 |

两种方式均先抵扣欠款。若原余额为 -Guga 5.00，直接发放 Guga 20.00 后余额为 Guga 15.00。用户查看[手机端充值说明](screenshots/guga/balance.webp)后按提示备注用户名，仍需管理员核实到账。充值与余额调账分开处理。

## 接口与重试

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

1. 原有 `*_usd`、`usd_per_cny` 和历史快照保持兼容。此次变更无需新增迁移或批量更新余额。模型基础定价、上游原价、全员成本报表和原有导出仍使用原单位。
2. 先确认旧表单的未决请求，再部署支持两种入账方式的服务端。多实例环境待所有实例更新后刷新管理页。核对一个已有账户的余额、已购订阅、历史实收和预计到账。
3. 检查站点补充说明、收款码图片、官方及成员套餐名称和说明。下面的只读查询列出可能沿用旧单位的文字，逐条确认哪些是实际收款，哪些是站内定价。图片需另行查看。编辑成员套餐前留意审核规则。
4. 回退时先停止使用新表单，按操作 ID 和流水核对未决请求，切回旧版本并刷新。保留已入账记录和余额。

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
             subscription_gallery billing_plans plan_editors official_discount marketplace
do
    node "internal/server/testdata/${suite}_browser.cjs" || exit 1
done
```

- 验证负余额、极小额、超过安全整数范围的完整精度、复制、流水收支方向和自用零扣款。
- 验证直充与实收互斥、旧请求兼容、比例变化、重复提交及响应丢失。三人各实收 ¥20.00，第一人按比例 2 入账后响应丢失，其余两人按新比例 3 入账，核对后总计 Guga 160.00。
- 对照[订阅卡面与说明](subscription-center.md)，核对折扣前后价格、自选金额档位、多份多期、余额缺口、续费、退款和卖家净收入。检查桌面及窄屏下的金额前缀、删除线和长金额换行。
