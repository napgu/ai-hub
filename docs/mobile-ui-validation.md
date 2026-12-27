# 手机控制台布局验证

对照远端 `main` 的 `d6d31e0`，按[开发计划](mobile-ui-plan.md)验收。浏览器使用合成账号和拦截的接口响应，截图不含线上数据。所有尺寸均为 CSS 像素。

## 菜单首屏

从概览打开菜单，展开所有分组，清空搜索，不显示维护提示。链接的四边必须同时落在滚动容器和视口内。仅统计分区入口，排除快捷操作、工作区切换、分组标题和账号操作。

| 视口 | 管理中心改动前 | 管理中心目标 | 管理中心实测（共 21 项） | 用户中心改动前 | 用户中心实测（共 7 项） |
| --- | ---: | ---: | ---: | ---: | ---: |
| 320 × 568 | 5 | ≥ 7 | 9 | 5 | 7 |
| 360 × 640 | 1 | ≥ 9 | 11 | 1 | 7 |
| 390 × 844 | 4 | ≥ 13 | 17 | 4 | 7 |

旧版在高度不超过 580 px 时允许整栏滚动，导致 320 × 568 反而比 360 × 640 显示更多入口。新版统一使用一个滚动区，保留顶部搜索框与关闭按钮。850 px 及以下采用抽屉布局，宽度达到 600 px 时从两列变为四列。可操作的导航控件均达到 44 × 44 px。

| 390 × 844 改动前 | 390 × 844 改动后 |
| --- | --- |
| ![原管理菜单只有四个完整入口](screenshots/mobile-ui/management-before.png) | ![双列管理菜单显示十七个完整入口](screenshots/mobile-ui/management.png) |

## 页面首屏

在相同的已接入账号下，390 × 844 用户页头从约 110 px 缩到 59 px。余额和剩余额度都保留刷新与详情操作，请求数、错误率进入首屏。管理概览的三个上游服务状态也能完整显示。超长金额仍可查看完整值。

| 390 × 844 改动前 | 390 × 844 改动后 |
| --- | --- |
| ![原个人概览](screenshots/mobile-ui/overview-before.png) | ![新版个人概览显示请求数和错误率](screenshots/mobile-ui/overview.png) |

更多截图见 [320 px 用户菜单](screenshots/mobile-ui/user-small.png)、[深色管理菜单](screenshots/mobile-ui/management-dark.png)、[多份订阅](screenshots/mobile-ui/subscriptions-dark.png)和[上游账号筛选](screenshots/mobile-ui/accounts.png)。

## 交互与回归

- 分别验证管理员、成员和卖家可见入口，检查搜索、收起、快捷入口和工作区切换。重新打开能定位到请求监控或账号管理。
- 用键盘检查焦点循环、Esc 分步关闭、中文输入法组合键和焦点恢复。在 850 / 851 px 之间切换时，后台恢复可操作，焦点留在可见区域。
- 维护提示下检查 360 × 580、360 × 581 和 844 × 390 的退出与关闭操作。横屏商城待审数字保持单行。640 × 285 同时显示维护和同步失败时，账号菜单仍可滚到退出按钮。
- 在 390 × 568 滚动到页头工具切换点，连续五帧验证页面位置保持稳定。在 320 × 568 检查密钥弹窗边界和表单字号。检查长套餐名、金额精度、登录、授权、上游凭证、账务、用量详情及桌面布局。
- 浅色和深色布局结果一致。另用 Chromium 的触屏模拟检查菜单、横屏、长余额和密钥表单。尚未在实体 iOS 或 Android 设备验收。

## 复测方法

验证环境为 Go 1.26.12、Node.js 24.22.3、Playwright 1.62.1 和 Chromium 156。网关构建、`go vet`、Go 单元测试、640 项 Node 测试和 15 组浏览器脚本均通过。另以深色模式复跑了布局脚本。

以下命令在仓库根目录用 Bash 执行。Node 命令中的可选 Codex CLI 测试使用隔离目录和合成密钥。浏览器脚本将截图写入临时目录。

```bash
set -e
out=$(mktemp -d)
go build -o "$out/gateway" ./cmd/gateway
go vet ./...
go test -count=1 ./...
GATEWAY_TEST_REAL_CODEX=1 node --test internal/server/testdata/{*test,billing_batch,billing_plans,billing_source_preferences,billing_user_selection,model_picker}.cjs

export PLAYWRIGHT_CHROMIUM_EXECUTABLE=/usr/bin/chromium
for name in dashboard_layout overview shuiyuan_theme usage_details billing_cash billing_plans \
  subscription_gallery marketplace profile upstream_allocation upstream_quota_guard \
  upstream_credentials model_routes site_settings browser_handoff
do
  mkdir -p "$out/$name"
  SCREENSHOT_DIR="$out/$name" node "internal/server/testdata/${name}_browser.cjs"
done
BROWSER_COLOR_SCHEME=dark SCREENSHOT_DIR="$out/dark" node internal/server/testdata/dashboard_layout_browser.cjs
```

本次仅修改前端静态资源、测试及文档。网关在编译时嵌入前端资源，上线或回退界面均需重新构建网关，无需迁移数据。
