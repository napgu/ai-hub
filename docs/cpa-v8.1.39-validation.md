# CPA v8.1.39 升级验证记录

2026-12-28 将 CLIProxyAPI 从 v8.1.35 升级到 [v8.1.39](https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.39)，
锁定提交 `3fd0027da3ff6dd85e2f8d9e5d07a7c0e0908789`。
[上游差异](https://github.com/router-for-me/CLIProxyAPI/compare/v8.1.35...v8.1.39) 涉及 312 个文件。
旧标签仍指向原提交，`LICENSE`、`go.mod`、`go.sum`、`sdk/pluginapi` 和 `sdk/pluginabi` 未变。
插件沿用 schema 16 和原来的 `plugin-only` 选择器补丁。镜像标签为
`codex-gateway-compat:v8.1.39-3fd0027d-6e77debae0e8ca44-plugin`。

## 模型目录

[内置目录](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/internal/registry/models/models.json)
的 SHA-256 为 `7600bd8c3c3d9051621460a3f5f0b7e981e4eaeb51a3a1a585930f89c93ed8a2`。
Claude 从 20 条增至 22 条。`claude-opus-5-6` 和 `claude-sonnet-5-6` 的所有字段均与
[此前补入的定义](https://github.com/napgu/ai-hub/blob/fa30ebde957448bfc12f646fac06060342f1896a/deploy/codex-compat/plugin/cmd/catalog/claude-5-6.json)一致。
按 ID 排序后，整个 Claude 目录与上一版镜像相同。Copilot 增加三项，本部署未接入该服务。
Codex 和 Antigravity 目录均未变化。

移除补录工具、镜像中的额外目录文件和 `models.catalog` 覆盖。运行时与端到端测试均通过
[`-local-model`](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/cmd/server/main.go#L1049)
读取同一份内置目录。Gateway 的定价、权限和 Antigravity 排除规则不变，无需数据库或凭证迁移。

## 授权与会话

新版 CPA 在[发起 Claude 和 Antigravity 授权](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/internal/api/handlers/management/auth_files_v8.go#L407-L412)后，
会在[状态查询](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/internal/api/handlers/management/auth_files_provider_oauth.go#L1660-L1715)
中区分凭证已保存和已加载。重新授权复用文件名时，`auth_id` 可能暂时仍指向旧凭证。
回归测试复现了旧插件在 `saved=true`、`adopted=false` 时提前报告成功并登记出口的问题。
现在插件返回 `wait`，待 CPA 加载新凭证后再完成登记。缺少 `adopted` 字段的响应仍按原流程处理。

Antigravity 支持 Unified OAuth，[旧凭证仍按原客户端刷新](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/internal/auth/antigravity/constants.go#L32-L60)。
[缓存键核对](cpa-provider-cache-audit.md#升级记录)未发现新增的跨调用方共享对话状态。

## 验证范围

- 使用锁定的 Go 1.26.12。核对新旧标签、目录摘要和补丁摘要，在 v8.1.39 上执行
  `git apply --check`、`git apply` 和 `git diff --check`，补丁仍只涉及原来的四个文件。
- 选择器的三个测试以及上游插件宿主、插件 API、ABI 和账号管理测试均通过。
  另运行[五组上游 OAuth 测试](https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.39/internal/api/handlers/management/auth_files_v8_untargeted_oauth_status_test.go)，
  覆盖并发授权、复用原凭证文件和延迟加载，全部通过。20 组会话与重放定向测试也全部通过，
  覆盖 Antigravity 的调用方隔离、Gemini 工具签名和 Claude 的会话日期与工具别名。
- Gateway 和独立插件的单元测试、竞态检测与 `go vet` 均通过。插件还通过了
  `go vet -tags e2e`、`go mod verify` 和 `go mod tidy -diff`。
  重新授权回归测试验证第一次轮询不登记出口，第二次轮询只登记一次。
- 192 项 Python 测试通过，包含升级、部署和定价校验。可选的 Caddy 日志测试受云环境代理影响，
  在临时副本中让禁网容器内的 `wget` 直连 `127.0.0.1` 后通过。
- 使用非生产配置运行 `scripts/validate-compose.sh`。直连、中继和 Shadowsocks 三种出口模式
  分别启用和停用 OIDC，六种组合均通过。三种模式的 `scripts/compose.sh config --quiet` 均通过。
- 22 组插件端到端测试全部通过，无跳过。使用模拟账号验证两款 Claude 5.6 在账号和 `/v1/models`
  中可见，转发保留原始 ID，且未分配给 Antigravity 账号。会话隔离和 Responses WebSocket 测试通过。
- 云环境的构建容器无法验证 GitHub 的代理证书。在宿主机按锁定提交和补丁编译 CPA 和插件，
  `go version -m` 核对了 CPA 提交号和实际依赖版本，`compress v1.20.2`、`dtls/v3 v3.1.14`、
  `x/crypto v0.60.0` 和 `x/net v0.64.0` 均满足安全版本下限。
- 使用临时 Dockerfile 将产物装入项目原有的运行镜像。禁网容器中的
  `scripts/test-cpa-plugin-image.sh` 两种模式均通过。允许执行时插件正常服务，禁止执行时
  健康检查失败且生成请求返回 503。完整的多阶段构建由 PR 的 `containers` 任务验证。

本次未发布镜像或切换生产服务。部署后须按[维护窗口清单](cpa-plugin-roadmap.md#3-维护窗口内的真实账号验收)
验证真实 OAuth 账号，重点核对 Claude 和 Antigravity 重新授权、存量凭证刷新与账号模型发现。
