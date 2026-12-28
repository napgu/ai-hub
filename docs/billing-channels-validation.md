# API Key 渠道与上游范围

## 在控制台配置

1. Owner 打开「渠道管理」，新建或选择普通渠道。配置 GPT、Gemini、Claude 的开关和倍率、可用模型，以及可用上游供应商。将一个普通渠道设为默认。
2. 用户创建 API Key 时，选择一个普通渠道。页面预选管理员指定的默认渠道。「允许使用成员渠道」默认勾选，取消后该 Key 的请求不会转发给已购成员套餐的卖家，也不会消耗成员套餐。
3. 需要换渠道时，用户可以在 Key 列表修改自己的 Key，无需替换客户端中的密钥。管理员切换默认渠道不会改绑已有 Key。应用首次授权创建的 Key 也有独立设置，再次授权复用原 Key 时保留设置。

普通渠道按路由后的目标模型判断。模型须在渠道的模型列表中，所属家族也须开启。新模型首次同步时加入当时的默认渠道。管理员可给模型选择多个渠道，重复同步和模型重新上线时保留已有选择。删除渠道前，先切换默认项并解除使用该渠道的 Key 和在用模型的绑定。已下架的模型保留原设置，直至对应渠道被删除。

[移动端创建 Key](screenshots/key-channels-mobile.png) · [管理渠道](screenshots/billing-channels-desktop.png) · [移动端渠道列表](screenshots/billing-channels-mobile.png) · [指定上游供应商](screenshots/billing-channel-edit-desktop.png) · [为模型选择渠道](screenshots/model-channels-mobile.png)

## 接口变更

- `GET /admin/api-keys/channels` 返回用户可选的普通渠道、默认标记、模型和家族倍率。响应不包含上游账号清单。
- 创建 Key 时传入 `channel_id` 和布尔值 `allow_member_channel`。旧客户端省略这两项时，分别使用创建时的默认渠道和 `true`。不接受已删除或无效的渠道 ID。用 `PUT /admin/api-keys/{id}/channel` 同时修改本人 Key 的这两项设置。
- Owner 通过 `/admin/billing/channels` 读取或创建渠道，用 `PUT /admin/billing/channels/{channel_id}` 编辑。设置 `is_default=true` 转移默认项。`provider_mode=all` 不额外限制上游，`selected` 只允许 `account_ids` 中的上游。空的指定列表禁止使用所有平台上游。
- 渠道的 `model_ids` 与 `PUT /admin/billing/channels/models` 写入同一组绑定。后者提交 `model`、`channel_ids`、各渠道的 `revisions` 和 `operation_id`。并发编辑冲突时刷新再提交。

## 供应商范围与扣费

每次请求按原有优先级选择来源。用户模型权限、Key 白名单、各额度来源自身的适用模型和供应商授权继续生效。

| 实际使用的来源 | 如何选上游 | 渠道倍率 |
| --- | --- | --- |
| 群组、官方套餐、手工订阅、余额及允许的透支 | 当前请求有 Key 时用它绑定的渠道。卖家使用自己额度发起的无 Key 内部请求用管理员当前的默认渠道。 | 对应普通渠道的模型家族倍率 |
| 已购成员套餐 | 使用卖家为该套餐提供的上游，包括符合条件的「使用自己的额度」。买家普通渠道的供应商和模型范围不参与这条路径。 | 所有模型固定 ×1.0 |
| 本人供应商自用 | 沿用自用开关和本人的可用账号 | 免费 |

普通渠道可不额外限制供应商，也可指定 OAuth 账号、API Key 供应商及供应商组合。指定时只使用名单中同时符合当前用户授权、群组或套餐范围和功能路由规则的账号。模型目录、Token 计数、会话复用、重试和官方账号兜底也遵守范围。即使名单中的所有账号均不可用，普通渠道也不能借用其他渠道的账号。

成员套餐先尝试卖家的自有上游。若启用了「使用自己的额度」且满足[商城授权和接口条件](marketplace.md)，网关以卖家身份发起独立请求。卖家若用到自己购买的其他成员套餐，就按那份套餐继续判断。若用到任何百川阁官方额度，就按管理员当前默认渠道的模型、供应商和倍率处理。各层独立结算，保留供应商防循环检查。买家仅按其购买的成员套餐支付，卖家侧的成本不会叠加到买家账单。

**混合支付示例**　一笔请求在应用模型倍率后为 2 美元。若使用 ×1.5 的普通渠道，合计消耗 3 美元。群组支付 1 美元、订阅支付 1 美元、余额补足 1 美元，渠道倍率只应用一次。若同样的请求由成员套餐提供服务，买家消耗该套餐 2 美元。卖家若使用自己的群组额度且默认渠道为 ×1.5，卖家群组另扣 3 美元。

## 升级与核查

迁移 `0084` 随网关启动执行。按[运维手册](operations.md)先备份数据库、排空请求并停止旧版本实例。迁移按原默认渠道 ID 回填全部现存 Key，含停用、过期及应用授权的 Key，成员开关统一开启。保留原渠道名称和倍率，初始默认项仍为此前的默认渠道。存量渠道初始不额外限制供应商，按原家族开关初始化模型范围。套餐全部解绑，已买额度、权益段和历史流水不变。旧请求按原订阅周期快照结算，新请求记录本次普通渠道和成员渠道的适用倍率，按实际服务账号结算。

**升级前请核对价格**　原来只有官方套餐使用渠道倍率。升级后原非默认渠道的套餐可能改变扣费，余额、群组及手工订阅也会应用渠道倍率。请检查所有可选渠道的倍率、模型和供应商范围。套餐创建和修改接口不再接受 `channel_id`。回退需要恢复匹配的数据库备份和程序版本。

升级前可执行以下只读查询，记录旧默认渠道、Key 总数，以及使用其他渠道的套餐和关联订阅数量。升级后第二条查询所需的套餐渠道字段已删除。

```sql
SELECT id, name, (SELECT count(*) FROM api_keys) AS existing_keys
FROM billing_channels WHERE is_default;

SELECT p.id, p.name, c.name AS former_channel, count(s.id) AS subscriptions
FROM billing_plans p
JOIN billing_channels c ON c.id = p.channel_id
LEFT JOIN billing_subscriptions s ON s.source_plan_id = p.id
WHERE NOT c.is_default
GROUP BY p.id, p.name, c.name
ORDER BY p.name, p.id;
```

迁移后、恢复流量和编辑渠道前，用以下查询核对结果。应只有一行，渠道 ID 和数量与升级前一致，成员开关为真。原来没有 Key 时结果为空。

```sql
SELECT channel_id, allow_member_channel, count(*) AS migrated_keys
FROM api_keys GROUP BY channel_id, allow_member_channel;
```

## 验证

- 运行 `go test -count=1 ./...`，覆盖接口权限、字段校验、结算和控制台交互。
- 使用一次性 PostgreSQL 数据库设置 `TEST_DATABASE_URL`，运行 `go test -count=1 -tags=integration ./internal/store ./internal/server`，覆盖迁移、默认渠道切换、模型与账号范围、多来源扣款、成员套餐互购及旧快照恢复。
- 运行 `node internal/server/testdata/billing_channels_browser.cjs` 检查渠道管理与窄屏布局。
