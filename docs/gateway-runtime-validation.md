# 界面设置与网关设置验证

基于 `main` 的 `36f3145`，使用 Go 1.26.12、PostgreSQL 17.6、Node 24 和 Chromium 验证。所有用户、应用、Key ID、上游及交易均为测试数据。部署与撤销步骤见[网关设置运维说明](operations.md#网关设置0083)。

## 页面

| 界面设置 | 网关设置 | 网关设置 · 深色 |
| --- | --- | --- |
| [桌面截图](screenshots/gateway-runtime/interface.png) | [桌面截图](screenshots/gateway-runtime/gateway-desktop.png) | [390 px 手机截图](screenshots/gateway-runtime/gateway-390.png) |

`TestGatewayRuntimeBrowser` 在本地启动 HTTPS 测试网关，加载实际嵌入的网页资源，使用临时 Owner 会话操作 PostgreSQL 中的真实配置。两个浏览器标签页分别修改单用户和单 Key 并发，第二次保存产生版本冲突。选择「保留我的改动」后，服务器端的单用户值和本地的单 Key 值同时保留。再对单 Key「恢复继承」，只撤销这一项。

- 从 `/manage#site-settings` 打开「界面设置」，确认页面没有网关总开关。通过同级菜单进入「网关设置」，确认未展示社群与充值表单。
- 编辑 Connect 草稿，再保存并发设置、关闭网关。草稿保留，维护期间仍可保存并恢复服务。
- Gemini 选择「仅指定模型」后，空名单无法保存。WebSocket 分别通过下拉选择本人的 Key 和手填 UUID 保存名单。刷新后，确认指定 Key、模型和 90 秒空闲超时仍在。切换到全部 Key 时出现扩大范围提示。
- Go 和 Node 回归测试模拟已选 WebSocket 模型退役。只隐藏失效名单，保留原有 Key 范围和连接上限。必须重新选择或明确恢复继承，才可保存这一组。
- 在 1440、850、390 和 320 px 检查页面无横向溢出。导航回归另检查管理中心的 22 个入口和用户中心的 7 个入口，包含 850 与 851 px 布局切换。

## 后端

| 检查 | 验证内容 |
| --- | --- |
| 升级与持久化 | 迁移 `0083` 保留旧网关维护状态。四组独立版本，同组写入冲突返回 409。审计失败时回滚设置，重新创建服务后继续读取网页覆盖和新的部署默认值。 |
| 权限与数据 | 未登录、非 Owner、跨源和未通过所需二次验证的请求无法写入。拒绝重复、未知、缺失及越界字段。已禁用的 WebSocket 部署中若存在无效名单，接口不会回显原文。 |
| 并发准入 | 持有一笔未释放的并发租约，依次下调 Key、用户和全局上限，新请求分别收到 429。每个 Key 的自定义值仍优先于 Key 默认值。 |
| Connect | 预览、确认授权和已授权 Key 的官方标识使用同一份配置。清空应用后拒绝新的官方授权，已签发的 Key 保留。 |
| Gemini | 对照客户端目录、原生请求、Key 权限、供应商功能路由编辑及模拟结果。收紧范围不改写供应商原始能力。已退役模型导致名单失效时，仅暂停 Gemini，等待 Owner 修复。 |
| WebSocket | 通过 TLS 上游测试服务在生成中关闭开关，当前轮次完成且只结算一次，下一轮及新握手被拒绝。另测混合接入、模型和 Key 限制、连接上限、空闲超时及恢复继承。 |

## 复测

请使用一次性 PostgreSQL 数据库，将其连接串设为 `TEST_DATABASE_URL`。浏览器测试还需要 Node 的 Playwright 模块与 Chromium，可通过 `PLAYWRIGHT_MODULE` 和 `PLAYWRIGHT_CHROMIUM_EXECUTABLE` 指定。设置 `SCREENSHOT_DIR` 可将截图输出到指定绝对路径。

```sh
go test -count=1 ./...
go test -race -count=1 ./...
go vet -tags=integration ./...
go test -count=1 -timeout=30m -tags=integration ./internal/store ./internal/server
RUN_GATEWAY_RUNTIME_BROWSER=1 go test -count=1 -tags=integration -run '^TestGatewayRuntimeBrowser$' ./internal/server
node --test internal/server/testdata/site_settings_ui_test.cjs
node internal/server/testdata/site_settings_browser.cjs
node internal/server/testdata/dashboard_layout_browser.cjs
```
