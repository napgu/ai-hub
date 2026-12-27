# CPA v8.1.35 升级验证记录

2026-12-22 将 CLIProxyAPI 从 v8.1.27 升级到 [v8.1.35](https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.35)，
锁定提交 `fb3ba1e15de80ffc2465c635ce82f8e4fe70fe0d`。
[上游差异](https://github.com/router-for-me/CLIProxyAPI/compare/v8.1.27...v8.1.35) 涉及 768 个文件。
旧标签仍指向原提交，许可证未变。镜像标签为 `codex-gateway-compat:v8.1.35-fb3ba1e1-6e77debae0e8ca44-plugin`。

## 账号选择与插件兼容性

升级脚本检测到旧补丁不能直接应用。上游把[策略解析和选择器构造](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/sdk/cliproxy/service_config.go#L81-L148)
分别改为调用 `config.NormalizeRoutingStrategy` 和 `newRoutingSelectorWithExisting`。
新补丁在内置策略均未匹配时识别 `plugin-only`，在包装会话亲和选择器之前直接返回
`PluginOnlySelector`。启动和热重载都经过这条路径。插件无法选号时，选择器以 503 终止请求。
补丁从 139 行缩为 137 行，保留原有三个测试，没有改动上游请求的构造逻辑。

上游的独立 [`-check-config` 检查](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/internal/cmd/check_config.go#L502-L507)
只接受内置路由策略，会把 `plugin-only` 报为无效。项目的启动脚本和 CI 都不调用该命令。
部署时用 `scripts/validate-compose.sh` 和 `scripts/test-cpa-plugin-image.sh` 验证配置与实际行为。

插件沿用 v1 入口，注册时使用的 [schema](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/sdk/pluginabi/types.go#L51-L62)
从 13 升为 16。新增的会话绑定建议、结果回调和重启恢复均需显式启用。Gateway 继续使用原有调度器，
未声明这三项能力。插件的间接依赖 `moego` 随上游从 `v0.1.0-alpha.5` 升至 `v0.1.0-alpha.6`。
[缓存键核对](cpa-provider-cache-audit.md#升级记录)未发现新增的跨调用方共享对话状态。

## 模型和计费

[内置目录](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.35/internal/registry/models/models.json)
的 SHA-256 为 `6592221db1813633987c580d3935f3b7d3665a55acfab090e240358b2568cc4d`。
与 v8.1.27 相比，上游内置模型 ID 没有增删。Codex Team、Plus 和 Pro 为 `gpt-6.3-astra` 标注了原生网络搜索和配置更新能力，
并修正了 `gpt-6.2-sol` 的描述。

CPA 的[在线目录](https://github.com/router-for-me/models/blob/ebd556c97c03db3d6090f6b75b9124db3e0b6165/models.json#L1177)
已收录 `claude-opus-5-6` 和 `claude-sonnet-5-6`。镜像构建时校验原始目录摘要，
再由[构建工具](https://github.com/napgu/ai-hub/tree/fa30ebde957448bfc12f646fac06060342f1896a/deploy/codex-compat/plugin/cmd/catalog)从该快照补入这两条 Claude 定义。
若上游版本已包含同名 ID，保留上游定义。比对生成结果，Claude 从 20 条增至 22 条，其余内容不变。
[入口脚本](https://github.com/napgu/ai-hub/blob/fa30ebde957448bfc12f646fac06060342f1896a/deploy/codex-compat/plugin-entrypoint.sh)通过 `models.catalog` 指定只读文件，仍使用 `-local-model`。
无需运行时联网更新目录，也无需数据库或凭证迁移。实际可用性取决于账号能力、用户权限和 Key 白名单。

Gateway 新增两条[标准 API 价格](claude-code.md#标准-api-定价与目录升级)。2026-12-22 核对时无法直连
[Anthropic 定价页](https://platform.claude.com/docs/en/about-claude/pricing#model-pricing)，使用其
[文档存档](https://github.com/thevibeworks/claude-code-docs/blob/37928734a8a5b0909b72e37c016881f770bc3d4f/content/en/about-claude/pricing.md#L15-L45)
核对输入、输出、缓存读取及两种缓存写入单价。两款模型在 100 万 tokens 内均使用单档价格。
移除新增条目并还原目录日期后，价格文件与升级前逐字节一致，原有 30 条规则、汇率和兜底策略均未改动。

## 验证范围

- 在全新的 v8.1.35 工作树上运行 `git apply --check` 和 `git apply`。补丁只涉及原来的四个文件，
  应用后 `git diff --check` 通过。重新计算新旧版本的目录摘要，结果分别与对应的版本锁一致。
- 使用 Go 1.26.12，Gateway 与独立插件模块均通过单元测试、竞态检测和 `go vet`。
  插件额外通过 `go vet -tags e2e`、`go mod verify` 和 `go mod tidy -diff`。
- 从锁定提交构建 CPA，校验版本、提交和模块摘要。编译产物使用 `compress v1.20.2`、
  `dtls/v3 v3.1.14`、`x/crypto v0.60.0` 和 `x/net v0.64.0`，满足原有安全版本下限。
  用临时配置复现了上文的 `-check-config` 限制。
- 使用锁定的 PostgreSQL 17.6 镜像和临时 Unix 套接字，运行 `internal/store` 与 `internal/server`
  的定向测试。104 项通过，覆盖 CPA 原生调用、模型迁移、计费、账号分配、额度守卫和 Alpha Search。
  环境未提供 `AGY_CLI_TEST_BINARY`，跳过一项真实客户端测试。
- 33 项 CPA 升级、部署和定价目录测试通过。计费测试覆盖上下文边界、混合缓存写入和缺失 TTL。
- 使用合并后的离线目录，21 组端到端测试全部通过。模拟上游验证两款新模型均出现在 Claude 账号和
  `/v1/models`，转发到 Anthropic 时保留原始 ID，且不会分配给 Antigravity 账号。
- 在本地编译的 v8.1.35 插件镜像中加入上述目录和新版入口脚本，使用模拟凭证和禁网容器运行探针。
  启用执行权限时能读取两款新模型，禁止执行时插件无法加载且请求被拒绝。

合并前须确认 CI 的 `containers` 任务通过。该任务会用同一提交构建 CPA 和插件，核对全部 21 组
端到端测试，并在插件目录可执行和禁止执行两种挂载模式下运行镜像探针。

未发布镜像或切换生产服务。部署后仍需按[维护窗口清单](cpa-plugin-roadmap.md#3-维护窗口内的真实账号验收)
验证真实 OAuth 账号。
