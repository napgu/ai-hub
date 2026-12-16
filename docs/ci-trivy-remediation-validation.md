# PR #63 镜像扫描修复验证

2026-12-16，PR #63 的 `ci / containers` 在 Trivy 扫描 CPA 镜像时失败。
发现 Debian `login`/`passwd` 版本低于 bookworm 修复版本，以及 CPA 和
account-egress 所带 Mihomo 均使用存在 HIGH 漏洞的 `golang.org/x/net v0.62.0`。

## 修复内容

- CPA runtime 镜像安装 `login` 和 `passwd`，并在构建时要求两者不低于
  `1:4.13.1+dfsg1-0+deb12u1`。
- CPA 的 x/net 安全下限和 `plugin.lock.json` 同步升至 `v0.64.0`。
- Mihomo 的锁定依赖补丁升至 `golang.org/x/net v0.64.0`。Go 1.26.12 同步更新该版本要求的
  x/crypto、x/sync、x/sys、x/text 等模块校验和，重新计算补丁摘要，并递增构建版本标记。
- 更新第三方依赖清单，并新增静态测试，校验 Mihomo 补丁摘要和 x/net 版本。

## 验证结果

- `python3 -m unittest scripts.tests.test_cpa_plugin_deploy scripts.tests.test_mihomo_dependencies` 通过，共 12 项。
- `./scripts/compose.sh --progress plain build codex-compat account-egress` 通过。
  CPA 插件构建中的竞态测试和端到端测试全部通过。Mihomo 补丁成功应用，模块校验通过，account-egress 单元测试通过。
- `./scripts/test-cpa-plugin-image.sh codex-gateway-compat:v8.1.27-466d4c96-8f3381084e4e1055-plugin` 通过。
- `./scripts/test-account-egress-image.sh codex-gateway-account-egress:1.19.32-v3` 通过，覆盖原生 SS、SS2022、SOCKS5、热更新和失败时不回退。
- 对 CPA 和 account-egress 镜像运行与 CI 相同的 Trivy 配置，即 `--exit-code 1 --ignore-unfixed --severity HIGH,CRITICAL`，两者均通过，未报告 HIGH 或 CRITICAL 漏洞。
- `git diff --check` 通过。

Docker 构建、镜像测试和 Trivy 扫描在 `/tmp` 的临时源码副本中使用 CI 风格的合成配置和密钥完成。主工作区没有生成或改写 `.env` 和部署密钥。Gateway 镜像未在本地重建和扫描，PR 的 CI 工作流会继续验证该镜像。
