# 用量查询验证记录

基线为 `86d7a5b`，使用隔离的 PostgreSQL 17 数据库与合成数据。未使用线上 Key。

## 账号快照与控制台

- `TestUsageFundingSnapshot*` 在只读事务内计算跨期与续费，与实际换期结果对账。钱包 8.50，同款两份订阅剩 6 和 4，暂停扣费的 20 保留展示，群组本人可用 3。个人 18.50，合计 21.50。另覆盖欠款、关闭成员商城、退款、群组上限和未开始的群组。
- `TestKeyUsageHTTP` 用同一账号的两把 Key 核对今日实扣、Token 和请求限额。用完日限额仍能读取，逐把关闭后下一次请求立即收窄。第 13 次查询返回 429 并给出等待时间。请求、账本条数和配额计数保持不变。
- `TestAPIKeyUsageAccess*` 和 `TestConnectUsageAccessHTTP` 检查默认值、显式关闭、复用、轮换、归属、同源、近期验证和审计回滚。旧版迁移回放覆盖存量 Key。
- Node 在独立 JS 环境运行 CC Switch 模板。Chromium 使用合成会话，检查密钥权限、Connect 和工作台授权、终端命令及模板复制。测试覆盖 320、390 和 1440 像素宽度。

```sh
# TEST_DATABASE_URL 只指向一次性测试库
go test -count=1 -tags=integration -run 'TestKeyUsage|TestUsageFundingSnapshot|TestAPIKeyUsage|TestConnectUsageAccess' ./internal/store ./internal/server
node --test internal/server/testdata/{guide_ui,connect_ui,browser_handoff_ui}_test.cjs
# 需要 Playwright 和 Chromium
node internal/server/testdata/key_usage_browser.cjs
```

| 页面 | 桌面 | 手机 |
| --- | --- | --- |
| 密钥列表 | [桌面](screenshots/key-usage/keys-desktop.png) | [手机](screenshots/key-usage/keys-mobile.png) |
| 变更权限 | [桌面](screenshots/key-usage/access-desktop.png) | [手机](screenshots/key-usage/access-mobile.png) |
| 使用指导 | [桌面](screenshots/key-usage/guide-desktop.png) | [手机](screenshots/key-usage/guide-mobile.png) |

## Codex 月度消费

在 PostgreSQL 17 上运行 `go test -count=1 -tags=integration -run 'TestUsageMonth|TestCodexUsage' ./internal/store ./internal/server`。验证月初边界、上月请求跨月结算、跨 Key 合计、尚未结算、充值、历史归档与清理、关闭账号查询和小数进位。已归档的请求和清理前总额一致，汇总已删除时返回明确错误。

使用 npm 的 `@openai/codex@0.180.0`，隔离 HOME 和 CODEX_HOME。将测试库中 12.35 USD 对应的网关 HTTP 响应原样放到本机回环测试服务，用测试 Key 验证下列行为。

- `codex app-server` 的 `account/rateLimits/read` 识别到 `watermiao`，金额 12.35，月限额为 `unlimited`，重置时间为下个 UTC 月初。
- 在终端执行 `/status`，看到 `Monthly spend: $12.35 used · No limit`。两种客户端都通过 `GET /v1/usage/me` 携带预期 Bearer。终端启动和打开状态页可能分别请求一次。
- 另用固定金额检查显示精度。0.009 显示为小于 0.01 USD，12.345678901 在终端显示 12.35，app-server 保留九位小数。

配置器用隔离目录对真实 Codex 0.180.0 重复运行两次，确认只写入供应商设置和环境变量名，保留登录数据。见[可选配置截图](screenshots/codex-usage-guide.png)。

## 中转余额兼容

```sh
go test -count=1 -tags=integration -run 'TestRelayUsage|TestUsageBalanceComposition' ./internal/store ./internal/server
```

使用相同的 PostgreSQL 账号，按客户端读取的字段解码真实网关响应，并复现两种计算。测试无需部署外部中转站。

| 读取方式 | 测试数据 | 预期余额 |
| --- | --- | --- |
| 完整查询 | `remaining` | 21.50 USD |
| New API | `user_quota.total_available` 为 10750000，`quota_per_unit` 为 500000 | 21.50 USD |
| 旧 billing | 动态基数为 33.85 美元，当月实扣为 1235 美分 | 21.50 USD |

另测零值、负钱包、纯钱包、同款两份独立订阅、混合与纯共享、单位向下取整、极小金额、溢出、日期参数、两次读取跨月、路径与鉴权。模拟本月汇总已部分清理时，月消费与旧 billing 返回 `usage_history_incomplete`，完整参考额度和令牌接口仍可用。
