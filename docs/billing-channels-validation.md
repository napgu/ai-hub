# API Key 渠道与上游范围

## 用户中心

「我的渠道」（`/channels`）显示全部公共渠道和当前用户获授权的专属渠道。紫色「专属」标签表示按名单开放。「新 Key 默认」表示创建密钥时预选的渠道。展开卡片可以查看开放的模型。

「API Keys」创建和修改密钥时，卡片也会列出 GPT、Gemini 和 Claude 倍率。比如标准渠道的 GPT 显示 ~~1.5×~~ **0.8×**，代表当前公共倍率为 1.5×，你的实际倍率为 0.8×。公共倍率随后变为 1.2× 时，你仍使用 0.8×。清除个人设置后才会跟随公共倍率。相同数值只显示一次。

[我的渠道](screenshots/my-channels-desktop.png) · [手机查看渠道](screenshots/my-channels-mobile.png) · [创建 Key](screenshots/key-channels-desktop.png) · [手机创建 Key](screenshots/key-channels-mobile.png)

「允许使用成员渠道」控制已购成员套餐，默认开启。关闭后该 Key 的请求不会转发给卖家，也不会消耗此类套餐。用户可在 Key 列表换绑可用渠道，无需替换客户端中的密钥。应用首次授权创建的 Key 也有独立设置，再次授权复用原 Key 时保留设置。

## 管理中心

1. Owner 打开「渠道管理」，新建或编辑普通渠道，设置模型家族开关、倍率、模型与上游范围。选择「专属」后搜索并勾选一名或多名成员，空名单时无人可用。全站默认渠道必须保持公共。
2. 在公共渠道展开「个人倍率与默认项」，选择成员，按模型家族批量保留、设置或恢复公共倍率。个人值直接替换该家族的渠道倍率，其他家族独立。可以按成员预览可选渠道和生效倍率。
3. 为成员勾选「新 Key 默认」会替换之前的个人默认项。未设置时继承全站默认。切换默认项不会改绑已有 Key。新模型同步和卖家无 Key 的内部请求仍用全站默认。
4. 保存前检查成员变更及受影响的 Key。公共渠道转为专属时会清除该渠道全部个人倍率。失去访问权的成员同时失去该渠道的个人默认项。已绑定的 Key 不自动转到其他渠道，后续请求会被拒绝，持有人可直接重选。撤权前已经受理的请求继续按原快照结算。

[批量调价](screenshots/billing-channel-members-rates.png) · [按成员预览](screenshots/billing-channel-members-lookup.png) · [手机授权](screenshots/billing-channel-members-grant-mobile.png) · [撤权确认](screenshots/billing-channel-members-revoke-mobile.png)

普通渠道按路由后的目标模型判断。模型须在渠道的模型列表中，所属家族也须开启。新模型首次同步时加入当时的默认渠道。管理员可给模型选择多个渠道，重复同步和模型重新上线时保留已有选择。删除渠道前，先切换默认项并解除使用该渠道的 Key 和在用模型的绑定。已下架的模型保留原设置，直至对应渠道被删除。

[管理渠道](screenshots/billing-channels-desktop.png) · [移动端渠道列表](screenshots/billing-channels-mobile.png) · [指定上游供应商](screenshots/billing-channel-edit-desktop.png) · [为模型选择渠道](screenshots/model-channels-mobile.png)

## 接口变更

- `GET /admin/api-keys/channels` 按登录者返回可选渠道。每项含 `visibility`、对本人生效的 `is_default`、模型和家族倍率。每个家族的 `multiplier` 为生效值，有个人设置时另含 `public_multiplier`。响应不含其他人的设置、授权名单或上游账号。
- 只有 Owner 可读写渠道管理接口。管理列表返回用户目录 `users` 和每个渠道按用户统计的 `key_counts`，用于预览撤权影响。创建和编辑时须一起提交以下四个字段，旧表单全部省略则保留现有策略，新建时默认公共。用 `operation_id` 重试相同操作，编辑须携带 `revision`。授权、个人默认、倍率与审计在同一事务提交。

| 字段 | 约定 |
| --- | --- |
| `visibility` | `public` 全员可选，`selected` 限授权成员。与供应商范围 `provider_mode` 分开配置。 |
| `member_ids` | 专属渠道的用户 ID 数组，公共渠道传空数组。 |
| `default_user_ids` | 将此渠道作为新 Key 默认项的用户 ID 数组。专属渠道只能选已授权的用户。 |
| `member_multipliers` | 公共渠道的个人倍率数组，例如 `[{"user_id":"…","gpt":"0.8","claude":"1.2"}]`。正十进制字符串，最多 18 位整数和 12 位小数。省略家族即继承，移除整条记录即全部恢复。专属渠道传空数组。 |

- 用户界面更新专属渠道时，另传 `expected_revocations`，按用户 ID 记录本次将停用的 Key 数量，只列出数量大于零的成员。保存时如数量已变化，接口返回 `409 channel_revocations_changed`，须刷新后重新确认。
- 已失去渠道权限的 Key 在 `/admin/state` 标记 `channel_revoked=true`，隐藏渠道名称。新请求、模型目录、Token 计数及 WebSocket 后续请求均重新检查渠道授权。
- 创建 Key 时传入 `channel_id` 和布尔值 `allow_member_channel`。旧客户端省略这两项时，分别使用创建时的默认渠道和 `true`。不接受已删除或无效的渠道 ID。用 `PUT /admin/api-keys/{id}/channel` 同时修改本人 Key 的这两项设置。
- Owner 通过 `/admin/billing/channels` 读取或创建渠道，用 `PUT /admin/billing/channels/{channel_id}` 编辑。设置 `is_default=true` 转移默认项。`provider_mode=all` 不额外限制上游，`selected` 只允许 `account_ids` 中的上游。空的指定列表禁止使用所有平台上游。
- 渠道的 `model_ids` 与 `PUT /admin/billing/channels/models` 写入同一组绑定。后者提交 `model`、`channel_ids`、各渠道的 `revisions` 和 `operation_id`。并发编辑冲突时刷新再提交。

## 供应商范围与扣费

每次请求按原有优先级选择来源。用户模型权限、Key 白名单、各额度来源自身的适用模型和供应商授权继续生效。

| 实际使用的来源 | 如何选上游 | 渠道倍率 |
| --- | --- | --- |
| 群组、官方套餐、手工订阅、余额及允许的透支 | 当前请求有 Key 时用它绑定的渠道。卖家使用自己额度发起的无 Key 内部请求用管理员当前的默认渠道。 | 当前用量所属用户的生效渠道倍率 |
| 已购成员套餐 | 使用卖家为该套餐提供的上游，包括符合条件的「使用自己的额度」。买家普通渠道的供应商和模型范围不参与这条路径。 | 所有模型固定 ×1.0 |
| 本人供应商自用 | 沿用自用开关和本人的可用账号 | 免费 |

普通渠道可不额外限制供应商，也可指定 OAuth 账号、API Key 供应商及供应商组合。指定时只使用名单中同时符合当前用户授权、群组或套餐范围和功能路由规则的账号。模型目录、Token 计数、会话复用、重试和官方账号兜底也遵守范围。即使名单中的所有账号均不可用，普通渠道也不能借用其他渠道的账号。

成员套餐先尝试卖家的自有上游。若启用了「使用自己的额度」且满足[商城授权和接口条件](marketplace.md)，网关以卖家身份发起独立请求。卖家若用到自己购买的其他成员套餐，就按那份套餐继续判断。若用到任何水源喵官方额度，就按管理员当前默认渠道的模型、供应商和倍率处理。各层独立结算，保留供应商防循环检查。买家仅按其购买的成员套餐支付，卖家侧的成本不会叠加到买家账单。

**混合支付示例**　一笔请求在应用模型倍率后为 2 美元。若使用 ×1.5 的普通渠道，合计消耗 3 美元。群组支付 1 美元、订阅支付 1 美元、余额补足 1 美元，渠道倍率只应用一次。若同样的请求由成员套餐提供服务，买家消耗该套餐 2 美元。卖家若使用自己的群组额度且默认渠道为 ×1.5，卖家群组另扣 3 美元。

## 升级与核查

**迁移 0085**　所有现有渠道保持公共，不回写 Key、预留或历史流水。按[运维手册](operations.md)备份并排空请求，停止旧实例，升级全部网关后再启用授权和个人价。升级后用两个用户分别核对「我的渠道」、新 Key 默认项、授权和实际扣费。回退需恢复升级前的数据库和程序。

**迁移 0084**　随网关启动执行。按[运维手册](operations.md)先备份数据库、排空请求并停止旧版本实例。迁移按原默认渠道 ID 回填全部现存 Key，含停用、过期及应用授权的 Key，成员开关统一开启。保留原渠道名称和倍率，初始默认项仍为此前的默认渠道。存量渠道初始不额外限制供应商，按原家族开关初始化模型范围。套餐全部解绑，已买额度、权益段和历史流水不变。旧请求按原订阅周期快照结算，新请求记录本次普通渠道和成员渠道的适用倍率，按实际服务账号结算。

**升级前请核对价格**　原来只有官方套餐使用渠道倍率。升级后原非默认渠道的套餐可能改变扣费，余额、群组及手工订阅也会应用渠道倍率。请检查所有可选渠道的倍率、模型和供应商范围。套餐创建和修改接口不再接受 `channel_id`。回退需要恢复匹配的数据库备份和程序版本。

从 0084 之前的版本升级时，可在迁移前执行以下只读查询，记录旧默认渠道、Key 总数，以及使用其他渠道的套餐和关联订阅数量。升级后第二条查询所需的套餐渠道字段已删除。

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

从 0084 之前的版本迁移后、恢复流量和编辑渠道前，用以下查询核对结果。应只有一行，渠道 ID 和数量与升级前一致，成员开关为真。原来没有 Key 时结果为空。

```sql
SELECT channel_id, allow_member_channel, count(*) AS migrated_keys
FROM api_keys GROUP BY channel_id, allow_member_channel;
```

## 验证

- 运行 `go test -count=1 ./...`，覆盖接口权限、字段校验、结算和控制台交互。
- 使用一次性 PostgreSQL 数据库设置 `TEST_DATABASE_URL`，运行 `go test -count=1 -tags=integration ./internal/store ./internal/server`，覆盖迁移、默认渠道切换、模型与账号范围、多来源扣款、成员套餐互购及旧快照恢复。
- 运行 `node internal/server/testdata/billing_channels_browser.cjs` 及 `node internal/server/testdata/billing_channel_members_browser.cjs`，用合成数据检查个人渠道、Key 选择器、授权预览、批量调价与窄屏布局。
