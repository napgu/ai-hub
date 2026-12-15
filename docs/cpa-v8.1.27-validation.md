# CPA v8.1.27 升级验证记录

2026-12-15 将 CLIProxyAPI 从 `v8.1.22` 升级到 GitHub 最新稳定版
[`v8.1.27`](https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.27)，
锁定提交 `466d4c96b57575601b078317a09e5ee12a142f54`。
[上游差异](https://github.com/router-for-me/CLIProxyAPI/compare/v8.1.22...v8.1.27)
涉及 339 个文件。`LICENSE`、`go.mod`、`go.sum`、`sdk/pluginapi` 和 `sdk/pluginabi` 均未变，
插件协议仍为 schema 13。镜像标签为 `codex-gateway-compat:v8.1.27-466d4c96-8f3381084e4e1055-plugin`。

## 模型目录与账号发现

[内置目录](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.27/internal/registry/models/models.json)
的 SHA-256 为 `2ff611b57775f1d6798da54593da4c8ef249ef1bd31fdae5f0aef88c8ccd0b63`。
模型 ID 没有增删。Codex Team、Plus 和 Pro 各有九个现有型号在 `thinking.modes` 增加了
`ultra`，其中 `gpt-6.3-astra` 还增加了 `persistent`。Gateway 的价格、权限和数据库结构均未改动。

新版 CPA 会根据 [Antigravity 账号的模型发现结果](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.27/sdk/cliproxy/antigravity_models.go#L3253)
生成不带推理档位的 ID。仅比较内置目录看不到这项变化。部署配置和端到端测试按完整名称排除
下表右列的三个未定价 ID，保留左列的已审型号。

| 账号提供的型号 | CPA 额外生成的 ID |
| --- | --- |
| `gemini-3.1-pro-low` | `gemini-3.1-pro` |
| `gemini-3.6-flash-high` | `gemini-3.6-flash` |
| `gemini-3.8-flash-high` | `gemini-3.8-flash` |

`gemini-4-argon` 和 `gemini-4-argon-high` 均已定价，继续保留。AGY 原生请求中的
`gemini-3.8-flash` 兼容名称仍由 Gateway 在转发前解析，支持的高档请求发往 `gemini-3.8-flash-high`。
[缓存键核对](cpa-provider-cache-audit.md#升级记录)未发现新增的跨调用方共享对话状态。

## 本地验证

- `scripts/cpa-upgrade.py --dry-run` 核对了旧标签、目标提交、许可证和模型目录。
  原有 `plugin-only` 选择器补丁可直接应用，补丁和安全依赖版本下限均未修改。
- 使用仓库锁定的 Go 1.26.12，Gateway 和独立插件模块的单元测试、竞态检测和 `go vet` 均通过。
  插件额外通过 `go vet -tags e2e ./...` 和 `go mod tidy -diff`。
- 使用锁定的 PostgreSQL 17 镜像和临时 Unix 套接字运行 `internal/server` 与 `internal/store`
  的 23 项针对性测试，覆盖 CPA 原生请求、模型迁移、Antigravity 账号管理、Gemini 计费和 Alpha Search，全部通过。
- 包括部署与升级检查在内的 178 项 Python 测试通过。另有一项可选的 Caddy 日志测试受云端代理影响，
  在临时副本中让容器内的 `wget` 直连 `127.0.0.1` 后通过。
- 在非生产配置下，`scripts/validate-compose.sh` 对直连、中继、Shadowsocks 三种出口模式分别
  验证了启用和停用 OIDC 的配置，六种组合均通过。三种出口模式的 `scripts/compose.sh config --quiet` 均通过。
- 镜像构建使用临时 Dockerfile，通过 BuildKit 只读挂载云端 CA 证书包，并为 Go 启用缓存挂载。
  Go 模块代理不可用时可从源码仓库下载并校验依赖。上游提交、模型目录和补丁摘要校验通过，
  选择器、插件宿主、插件 API、ABI 和账号管理测试通过。另外运行了 36 项上游测试，
  覆盖 Gemini 模型注册和路由、Antigravity 签名与推理重放隔离、Codex 缓存键和 Claude 工具别名，全部通过。
- 使用同一版 CPA 和模拟账号对照测试。沿用旧配置时，`TestAntigravityModelCatalog` 检测到 13 个
  注册 ID，恰好多出上表右列的三个。加入精确排除规则后，账号只注册十个已审 ID，
  `/v1/models` 也未列出额外型号。包括 Alpha Search 和调用方会话隔离在内的 21 组插件端到端测试全部通过，无跳过。
- `scripts/test-cpa-plugin-image.sh` 的两种挂载模式均通过。正常启动时，管理接口返回的排除规则
  与入口脚本一致。插件临时目录禁止执行时，健康检查失败，生成请求返回 503。

本次未发布镜像或切换生产服务。部署后仍需执行[真实账号验收](cpa-plugin-roadmap.md#3-维护窗口内的真实账号验收)。
