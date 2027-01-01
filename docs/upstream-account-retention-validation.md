# 上游账号和供应商删除验证

本次验证使用隔离的 PostgreSQL 17 数据库、合成账务和模拟的 CPA 接口。插件测试使用临时凭据目录。浏览器测试用模拟数据覆盖桌面和移动端，未连接真实供应商。

[查看“已删除”只读卡片截图](screenshots/upstream-deleted-history.png) · [升级与回退](operations.md#上游账号与供应商删除0096)

## 验收场景

| 场景 | 核对结果 |
| --- | --- |
| 删除没有账务的 OAuth 账号或 API Key 供应商 | 凭据和账号记录在删除完成时消失。即使勾选“查看已删除”也不再显示 |
| 删除仍有历史的账号 | 默认列表、可用名额、授权候选和调度池均排除旧 ID。原管理范围内可勾选查看，旧 ID 不能启用、转移、改名或重新绑定出口 |
| 仅剩归档消费 | 平台和成员测试分别保留 1 次计费请求、10 个 Token 和 12.50 美元原价。卖家汇总只取原卖家的套餐合计，避免重复计入订阅明细。另一成员看不到旧账号。新供应商即使沿用同一地址和 Key，用量和原价也从零开始 |
| 删除后再次登录或导入 | 新 ID 独立于旧 ID。插件重启后保持新 ID。未删除账号继续使用现有归属和冲突检查 |
| 在途请求、过期快照和重复回调 | 删除等待结算。旧 ID 无法通过同步、模型鉴定、并发快照或注册回调重新生效 |
| 手动或自动清理 | 账务明细转成汇总后保留旧账号。最后一条关联记录实际清理后连同旧账号回收，预览与执行报告分别统计保留及删除数量 |
| 从 0095 升级 | 旧凭据授权失效。没有关联记录的已删除账号分批移除，即使所有自动清理策略都已关闭。停用的账号、解散的组合不参与本次回收 |

迁移无法拆分升级前已经共用同一 ID 的账务。数据库在永久删除账号后仅用 `upstream_retired_ids` 记录禁用的旧 ID，原有审计事件仍遵循各自的保留策略。

## 复测命令

在仓库根目录执行。将 `TEST_DATABASE_URL` 指向空的临时 PostgreSQL 数据库，设置 `PLAYWRIGHT_MODULE` 指向已安装的 Playwright 模块。浏览器脚本会重新生成截图。

```sh
go test -count=1 ./internal/store ./internal/server
go test -tags=integration -count=1 -timeout=30m ./internal/store ./internal/server \
  -run 'Test(UpstreamRetention|OwnerCredentialRetirement|RetiredIDs|TenantProviders|TenantUserDeletion|RetentionCategories|RetentionSellerUsage|RetentionGroupAndGlobalUsage)'
(cd deploy/codex-compat/plugin && go test -race -count=1 ./...)
node --test --test-concurrency=2 internal/server/testdata/*_ui_test.cjs
node internal/server/testdata/upstream_credentials_browser.cjs
node internal/server/testdata/tenant_providers_browser.cjs
```
