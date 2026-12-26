# API Key 供应商原生 WebSocket 验证

## 端到端验证范围

本地运行 Gateway 和 PostgreSQL 17。测试用 TLS 供应商、认证 CONNECT 代理和 CPA 模拟服务代替外部系统。代理检查目标主机和签名票据，供应商检查升级路径、方法和凭据。测试证书只在独立子进程中受信任。

| 场景 | 验证结果 |
| --- | --- |
| 默认设置 | 混合模式默认关闭，配置未开放的请求仍返回 426。迁移 `0082` 不会把现有供应商加入 WS 池。 |
| 模型范围 | 模型列表留空时，纯 OAuth 和仅供应商可用的场景均可通过别名调用已定价的 Codex 文本模型。调用方 Key 仍可限制模型，显式 WS 列表仍拒绝未列出的目标。 |
| 准入和组合 | CPA 不可用时，预热、生成、工具续接共用一次上游升级，三次归因、两笔扣费，模型 POST 为零。组合和实际执行成员都能从账务记录追溯。 |
| 连接隔离 | 跨连接、跨 Key 的上轮 ID 和要求切换成员的续轮均被拒绝。供应商收不到调用方凭据、会话头、CPA 内部头和客户端请求元数据。 |
| 分流和故障 | 未开启 WS 的严格规则仍保护对应功能。允许官方兜底时，升级被拒可改选 OAuth。业务帧写入后断流、缺用量、限流或取消均不会触发重放。 |
| 变更和撤权 | 验证管理权限、版本冲突、审计、停用、换 Key、换出口及买家撤销第三方同意。失效连接无法继续调用原凭据。 |
| 断开和结算 | 客户端在上游握手中断开时不会发出生成帧。取消响应携带的有效用量仍入账。注入结算失败后，维护任务连续运行两次，分别恢复一笔和零笔，无重复扣费或遗留租约。 |

## 复查方法

使用仓库锁定的 Go 版本。数据库测试需将 `TEST_DATABASE_URL` 指向专用的临时 PostgreSQL 实例。应用测试需要 Node.js，界面验收还需 Playwright 和 Chromium。

```sh
go vet ./...
go vet -tags=integration ./internal/store ./internal/server
go test -count=1 ./...
go test -race -count=1 ./...
go test -timeout=30m -count=1 -tags=integration ./internal/store ./internal/server
go test -race -count=1 -tags=integration -run 'WebSocket|WSEvents|SupplierSocket' ./internal/server ./internal/store
(cd deploy/codex-compat/plugin && go vet ./... && go vet -tags e2e ./... && go test -count=1 ./... && go test -race -count=1 ./...)
python3 -m unittest discover -s scripts/tests -p 'test_*.py' -v
node --test --test-concurrency=2 internal/server/testdata/*_test.cjs
node internal/server/testdata/supplier_rules_browser.cjs
node internal/server/testdata/supplier_combinations_browser.cjs
```

两项可选测试需额外开启。已安装 Codex CLI 时，在 Node 命令前设置 `GATEWAY_TEST_REAL_CODEX=1`，用隔离目录和合成 Key 验证客户端配置。缓存锁定的 Caddy 镜像后，运行 `RUN_DOCKER_INTEGRATION=1 python3 -m unittest scripts/tests/test_caddy_oidc_logs.py` 检查回调日志脱敏。

桌面和移动端使用合成数据，分别验收平台和成员账号的开关、组合成员独立配置、路由模拟器与互斥接口。

[平台账号开关](screenshots/supplier-websocket-owner.png) · [路由模拟](screenshots/supplier-websocket-preview-owner.png) · [移动端组合成员](screenshots/supplier-websocket-combination-member.png)

本地测试未调用真实供应商，也未部署到生产环境。上线前按[灰度和回滚步骤](responses-websocket.md#混合供应商模式)用一把测试 Key 验证目标供应商的原生 WSS 支持、出口和实际账单。
