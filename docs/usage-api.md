# 用 API Key 查额度和用量

在本机设置 `AI_HUB_ORIGIN` 为可信的本站 HTTPS 地址（不含 `/v1` 或尾斜杠），`GATEWAY_API_KEY` 为本站 Key。只把凭据放在 Authorization 请求头。

```sh
curl -fsS "$AI_HUB_ORIGIN/v1/usage" -H "Authorization: Bearer $GATEWAY_API_KEY"
```

**所有新旧 Key 默认都能查看所属账号的额度与汇总用量**，包括绑定了模型或渠道的 Key、Connect 应用和网页工作台。交给第三方前，可在「API Keys」中关闭这把 Key 的「查看账号额度与汇总用量」。关闭后它仍可消费，能看到自己的统计和限制。要停止调用，请停用或撤销 Key。

## GET /v1/usage

无需参数。免费，余额或日请求次数耗尽时仍可查。每次只读本站数据，不向上游查询，不触发扣费或推进周期。下面是账号响应的节选。明细金额使用十进制字符串，时间采用 RFC 3339。

```json
{
  "object": "watermiao.usage",
  "scope": "account",
  "as_of": "2027-01-02T08:00:00Z",
  "isValid": true,
  "planName": "账号参考额度（含共享）",
  "remaining": 21.5,
  "unit": "USD",
  "account": {
    "personal_remaining_usd": "18.500000000000",
    "shared_reference_usd": "3.000000000000",
    "reference_remaining_usd": "21.500000000000",
    "effective_daily_requests_remaining": 100
  },
  "key": {
    "expires_at": null,
    "allow_member_channel": true,
    "today": {"requests": 120, "input_tokens": 40000, "output_tokens": 8000, "charged_usd": "1.250000000000"},
    "daily_requests": {"limit": 1000, "used": 120, "remaining": 880, "unlimited": false, "resets_at": "2027-01-03T00:00:00Z"}
  }
}
```

`scope="key"` 表示只看自身，省略 `account`、顶层 `remaining` 和 `unit`。`isValid` 表示成功查询，余额为零也返回 true。账号和 Key 各自提供以下统计。

- `today` 按请求开始时刻归入 UTC 当日。`requests` 包含进行中和失败的记录，输入、输出 Token 已包含缓存与推理子项。`charged_usd` 只加总已结算的实扣。
- `daily_requests` 反映准入计数。`used` 包含在途占用，释放后扣除。无限制时 `unlimited=true`，`limit` 和 `remaining` 均为 null。账号 `effective_daily_requests_remaining` 取账号与本 Key 有限剩余中的较小值，两侧不限时为 null。每日 UTC 零点重置。
- `key.expires_at` 为空表示长期有效。`key.allow_member_channel` 仅说明此 Key 的成员渠道设置。请求上限、Token 与金额互相独立。

### 参考额度的组成

`remaining` 是便于客户端读取的 JSON 数字，等于 `account.reference_remaining_usd`，由以下各项计算。精确计算请使用明细字符串。

| 账号字段 | 展示与计算规则 |
| --- | --- |
| `wallet` | `balance_guga` 保留负号，`charge_enabled` 开启才把正余额按 1 Guga = 1 USD 计入 `available_usd`。负余额不扣减订阅。 |
| `subscriptions[]` | 同名独立购买各有自己的 `id`。续费沿用原行，只显示当前权益段。提供 `name`、`source`（`platform`、`manual`、`member`）、`model_ids`、`period_days`、`allowance_usd`、`used_usd` 和 `remaining_usd`。已关闭扣费或 `unavailable_reason="marketplace_disabled"` 的订阅可见，但不计入。已终止、过期或退掉的权益排除。 |
| `groups[]` | 每个 `id` 只算一次。`member_limit_usd` 为空表示无个人上限，为零则不可用。`member_used_usd` 与 `member_remaining_usd` 仅指本人。`member_available_usd` 取池剩余和本人上限剩余中的较小值，未设限只看池剩余。未来群组只标编号、共享、优先级和开始时间。 |
| `personal_remaining_usd` | 可抵扣钱包加可用订阅本期剩余。 |
| `shared_reference_usd` | 各个有效群组本人可用之和。 |
| `reference_remaining_usd` | 个人加共享。例如钱包 8.50、同款周套餐分别剩 6 和 4、暂停扣费的月套餐剩 20、群组池剩 7 且本人最多再用 3，合计 21.50 USD。 |

各来源列出 `priority`。有效订阅与群组给出 `period_number`、`period_starts_at`、`period_ends_at`、`resets_at` 和 `expires_at`。仅有下一期时才给重置时间，长期有效的到期时间为 null。订阅按优先级升序、周期天数降序、剩余降序、编号排序，群组按本人优先级和编号排序。

**请勿用参考额度自动停用渠道或判断请求能否通过。** 群组可能被其他成员消耗，模型范围、通道和倍率也会影响实际扣费。一次请求未必能使用所有来源。免费自用和允许的透支不增加数值。

## CC Switch

在「使用指导 → 查询额度与用量」复制模板。Sub2API 显示参考总额，水源喵自定义模板按钱包、每份订阅、每个群组和日请求限额分行。只看自身的 Key 建议选自定义模板。保留 `{{baseUrl}}` 和 `{{apiKey}}` 占位符，由客户端本地填入。确认供应商地址属于本站，再测试和保存。

## 权限、限流与错误

- 创建普通或 Connect Key 时可传 `"allow_account_usage": false`。复用已授权应用不会重置权限。本人可从控制台切换，管理请求为 `PUT /admin/api-keys/{id}/usage-access`，正文 `{"allow_account_usage":false}`，需要同源会话并遵循近期验证策略。变更计入审计。
- 查询不接受用户 ID、URL 密钥、登录 Cookie 作为凭证或内部代付身份。只显示本人汇总，不提供其他 Key、其他成员、卖家或上游明细。响应使用 `Cache-Control: no-store`。
- 建议轮询至少间隔 60 秒。按 Key 每分钟 12 次、按账号每分钟 60 次，超限返回 429 和 `Retry-After` 秒数。
- 参数不符返回 400，无效或过期 Key 返回 401，账号或 Key 禁用、渠道撤权返回 403，维护、[停用查询](operations.md#账号额度查询0097) 或暂时无法读数返回 503。出错时保留上一次成功时间，勿把失败当作零余额。

## GET /v1/usage/me

[Codex 自定义供应商](client-config.md#在-codex-查看本月实扣)可以在 `/status` 中显示本站本月实扣。按请求开始时间归入 UTC 自然月，起止均为 Unix 秒，含月初、不含下月月初。示例为 2027 年 1 月。

```sh
curl -fsS "$AI_HUB_ORIGIN/v1/usage/me" -H "Authorization: Bearer $GATEWAY_API_KEY"
```

```json
{
  "reached": false,
  "usage_periods": [{
    "period": "month",
    "period_start": 1798761600,
    "period_end": 1801440000,
    "current_usage_amount": {"amount": "12.35", "unit": "usd"},
    "effective_usage_limit": null
  }]
}
```

- 汇总本账号所有 Key 和模型已经结算的 `usage_charge.charged_usd`，包括已归档的完整 UTC 日。混合支付的群组、订阅与钱包只算一次，不加充值、套餐买卖、退款、自用免扣或未覆盖费用。月末请求次月结算仍归上月。先对账本精度求和，再四舍五入到最多 9 位小数，最少显示 2 位。
- 本站没有独立的全账号自然月美元上限，因此 `effective_usage_limit=null` 且 `reached=false`。Codex 的 `No limit` 仅指这一项。滚动 31 天的套餐、钱包和共享池仍各有约束，剩余额度与到期日查 `GET /v1/usage`。
- 不接受查询参数。已关闭账号查询返回 403 `account_usage_disabled`。若清理影响本月汇总，返回 503 `usage_history_incomplete`，不返回部分合计。此时仍可查询当前参考额度。

## 中转客户端读取余额

如需单次获取余额与订阅明细，优先选择 `/v1/usage`。以下地址只兼容余额查询。除公开换算比例外，都需要本站 Bearer Key、可用渠道和账号查询权限，共享查询限流。关闭账号查询时返回 403 `account_usage_disabled`。

### New API

客户端以本站根地址为起点。带上 Bearer 查询令牌，匿名读取单位比例。

```sh
curl -fsS "$AI_HUB_ORIGIN/api/usage/token/" -H "Authorization: Bearer $GATEWAY_API_KEY"
curl -fsS "$AI_HUB_ORIGIN/api/status"
```

`GET /api/usage/token` 和 `GET /api/usage/token/` 均直接返回相同结构。`unlimited_quota=true` 仅表示 Key 没有独立的美元上限，日请求限制照常生效。`expires_at` 是 Key 到期的 Unix 秒，0 表示永久。

```json
{
  "code": true,
  "message": "ok",
  "data": {
    "object": "token_usage",
    "unlimited_quota": true,
    "expires_at": 0,
    "user_quota": {"total_available": 10750000}
  }
}
```

`GET /api/status` 只给本站静态换算比例。此地址也受全站用量查询开关控制，不能用作模型服务健康检查。

```json
{"success": true, "data": {"quota_per_unit": 500000}}
```

将账号参考额度乘 500000，向下取整为 `user_quota.total_available`。示例中 10750000 ÷ 500000 = 21.50 USD，换算误差小于一个配额单位。此比例只供客户端显示。旧版只读取令牌自身美元额度的客户端请改用完整查询或 CC Switch 模板。本站未提供 `/api/user/self`。

### One API 与 New API 的 OpenAI / Custom 渠道

以下两个地址都可加 `/v1` 前缀。旧客户端按 `hard_limit_usd − total_usage / 100` 得到余额。

```sh
curl -fsS "$AI_HUB_ORIGIN/dashboard/billing/subscription" -H "Authorization: Bearer $GATEWAY_API_KEY"
curl -fsS "$AI_HUB_ORIGIN/dashboard/billing/usage" -H "Authorization: Bearer $GATEWAY_API_KEY"
```

| 接口 | 字段 | UTC 本月已实扣 12.35 USD、参考额度 21.50 USD |
| --- | --- | --- |
| `GET /dashboard/billing/subscription` | `object="billing_subscription"`，`hard_limit_usd` | 本月实扣加当前参考额度，返回 33.85 美元 |
| `GET /dashboard/billing/usage` | `object="list"`，`total_usage` | 本月实扣乘 100，返回 1235 美分，允许小数 |

示例客户端算得 33.85 − 1235 ÷ 100 = 21.50 USD。`hard_limit_usd` 是配合该减法的动态基数，不能视为授信、总充值或套餐总额。保留原有扣费、推理准入和 Codex 月限语义。

- 两个响应都带 `as_of`、`period_start`、`period_end`、`balance_basis="account_reference"` 和 `date_filter_applied=false`。周期起止为 UTC 月初 Unix 秒。两次读数之间发生跨月、充值、消费、续期或共享池变化时可能有偏差。周期不一致请重新读取。
- `usage` 可以不传参数，也可传一对 `start_date` 和 `end_date`。仅校验 YYYY-MM-DD 格式与先后顺序，两端同日有效。两条接口始终使用同一个自然月口径。需要任意区间的报表请使用控制台。
- 月度汇总缺失时，两条旧接口均返回 503 `usage_history_incomplete`。此时 New API 令牌查询仍可用。配额整数或旧接口折算美分超出安全整数范围时返回 503 `usage_unavailable`。请勿把错误或零值用于自动停用渠道。
