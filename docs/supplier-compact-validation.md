# API Key 供应商 Compact 验证

本次变更将 Codex `/v1/responses/compact` 纳入 API Key 供应商路由。供应商必须在「仅接受」中显式选择 `responses_compact`。只有明确表示接口不支持的 404、405、501 会在响应开始前尝试下一个可用账号；strict 规则不会回退到官方账号，超时等结果不确定的失败不会重试。

验证覆盖了路由资格、Compact 响应的根级与 CPA 嵌套用量格式、缺少或无效用量时拒绝转发、接口不支持状态分类、正常计费、404 fallback，以及 strict 路由不 fallback。管理界面加入了独立 Compact 功能选项，Compact 专属供应商不会因此出现在普通 Responses 模型列表中。

已通过以下验证：

- `go test -count=1 ./...`
- `go test -count=1 -tags=integration ./internal/server -run '^TestSupplierFeatureRoutingPostgresIntegration$'`
- `node --check internal/server/assets/app.js`
- `node --test internal/server/testdata/tenant_providers_ui_test.cjs`
- `git diff --check`

管理界面浏览器脚本也通过，并重新生成供应商规则页面截图：

- `internal/server/testdata/supplier_rules_browser.cjs`
- `docs/screenshots/supplier-rules-member.png`
- `docs/screenshots/supplier-rules-owner.png`
