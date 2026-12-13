# 成员套餐、模型选择器与供应商管理验证

本次改动调整共用模型选择器和成员套餐模型范围，增加 Owner 对成员套餐卖家的信任设置与自动审核，并改进套餐金额编辑和 API Key 供应商模型刷新。

## 行为

- 支持模型家族范围的选择器在折叠模型组上方显示“全系”；展开后显示该组的“全选”。工具栏保留目录级“全选”，选择状态与成员模型同步。
- 成员套餐可以保存 `family:gpt`、`family:gemini` 或 `family:claude`。家族范围按当前定价目录动态展开，目录后续加入同家族模型时也会纳入套餐。
- Owner 可在商城管理按卖家成员开启或取消信任。信任接口仅 Owner 可用，要求近期身份验证，状态变化写入审计。信任前已在队列中的套餐保持待审；受信任成员的新提交和实质修改自动通过。取消信任后，之后的新提交和实质修改恢复人工审核。
- 官方套餐和成员套餐编辑器按十进制字符串移除小数末尾的无意义零和小数点。`10.000000000000` 显示为 `10`，`1.230000000000` 显示为 `1.23`，提交的数值不变。
- 成员“我的供应商”和 Owner 供应商管理均可用已保存的 Key 和供应商出口重新发现模型。仅在发现成功且列表含有可用模型时整体替换；上游不支持模型列表、返回空列表、网络失败或上游错误时保留原范围。发现期间供应商配置版本变化时，存储层拒绝过期结果。

## 验证记录

使用仓库当前锁定的 Go 1.26.12。Go 格式检查、静态检查、构建和完整单元测试通过。Go 单测前清除了宿主继承的 `ANTHROPIC_BASE_URL` 与 `ANTHROPIC_AUTH_TOKEN`，避免其改变 Claude 配置回归测试的运行条件。

```sh
test -z "$(gofmt -l .)"
go vet ./...
go build -o /tmp/codex-gateway-build ./cmd/gateway
env -u ANTHROPIC_BASE_URL -u ANTHROPIC_AUTH_TOKEN go test -count=1 ./...
```

前端与部署脚本验证结果如下。

| 验证 | 结果 |
|---|---|
| `model_picker.cjs` | 15 项通过，覆盖全系位置、展开后的组内全选、目录全选、状态同步和 `family:*` 提交 |
| `marketplace_ui_test.cjs` | 14 项通过，覆盖成员套餐选择器、信任开关与自动审核反馈 |
| `tenant_providers_ui_test.cjs` | 16 项通过，覆盖成员模型刷新按钮、成功和错误反馈 |
| `billing_plans.cjs` | 41 项通过，覆盖金额裁剪与原值提交 |
| Python 部署脚本测试 | 179 项通过，1 项跳过 |
| 浏览器界面脚本 | 成员供应商、Owner 供应商刷新与信任设置均通过，覆盖桌面和移动布局及错误提示 |

浏览器截图由合成账号和拦截请求生成。

- [成员套餐编辑与全系选择器](screenshots/marketplace-seller-editor-desktop.png)
- [商城管理中的信任开关](screenshots/marketplace-owner-trust-desktop.png)
- [成员供应商模型刷新](screenshots/tenant-providers-member-desktop.png)
- [Owner 供应商模型刷新](screenshots/upstream-supplier-refresh-desktop.png)

PostgreSQL 集成测试使用临时 PostgreSQL 16 数据库，server 与 store 的完整 integration 套件均通过。server 套件用时 263.925 秒，覆盖信任权限和审核状态以及成员 / Owner 供应商刷新；store 套件用时 329.441 秒，覆盖审计、待审队列保持、动态家族范围、目录版本冲突和迁移回放。两套分别使用干净数据库运行。
