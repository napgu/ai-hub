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
