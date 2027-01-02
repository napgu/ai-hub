# 百川阁水墨界面与验证

> 本文保留当时的界面和技术记录。当前版本请参阅[水源喵界面与升级说明](watermiao.md)。

登录、邀请和恢复页面使用同一幅山水图。插画中的河道由留白形成，山脊、倒影和水波随主题换色。授权回调页沿用登录区的纸色、字体和表单样式。控制台概览重用山水图，其他页面通过页眉水纹和统一的配色、卡片、导航、表格及弹窗延续同一风格。

保留百川阁名称、标语和原有站标。浅色、深色和跟随系统仍使用现有的浏览器偏好。插画由页面内的 SVG 绘制，样式由本站提供。图案只起装饰作用，辅助技术会跳过它们，鼠标及触摸事件也会穿过。高对比度模式下会隐藏插画，并使用系统颜色绘制键盘焦点。

账务、用量和账号页保留原有操作与信息结构。上游账号页把保险额度的详细规则归入原有的说明折叠区，保存操作旁仍显示简要说明。此次更新不涉及认证、数据处理、计费规则或访问权限。

## 截图

截图由 Chromium 使用合成账户和用量数据生成，并转为 WebP。浅色桌面登录与深色概览如下。

![桌面登录页的浅色山水主题](screenshots/ink-ui/login-light-desktop.webp)

![桌面控制台概览的深色山水主题](screenshots/ink-ui/dashboard-dark-desktop.webp)

| 页面 | 桌面 | 手机 |
| --- | --- | --- |
| 登录 | [浅色](screenshots/ink-ui/login-light-desktop.webp) · [深色](screenshots/ink-ui/login-dark-desktop.webp) | [浅色](screenshots/ink-ui/login-light-mobile.webp) · [深色](screenshots/ink-ui/login-dark-mobile.webp) |
| 概览 | [浅色](screenshots/ink-ui/dashboard-light-desktop.webp) · [深色](screenshots/ink-ui/dashboard-dark-desktop.webp) | [浅色](screenshots/ink-ui/dashboard-light-mobile.webp) · [深色](screenshots/ink-ui/dashboard-dark-mobile.webp) |
| 额度与订阅 | [余额和订阅](screenshots/ink-ui/billing-desktop.webp) | [余额和订阅](screenshots/ink-ui/billing-mobile.webp) |
| 套餐 | [套餐目录](screenshots/ink-ui/plans-desktop.webp) | [供应商范围弹窗](screenshots/ink-ui/plan-dialog-mobile.webp) |
| 其他 | [客户端接入](screenshots/ink-ui/guide-desktop.webp) · [授权回调](screenshots/ink-ui/callback-dark-desktop.webp) | [账号恢复](screenshots/ink-ui/recovery-dark-mobile.webp) · [用量](screenshots/ink-ui/usage-mobile.webp) · [上游账号](screenshots/ink-ui/accounts-mobile.webp) · [导航抽屉](screenshots/ink-ui/navigation-mobile.webp) |

## 回归检查

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
node --test internal/server/testdata/theme_ui_test.cjs

export PLAYWRIGHT_MODULE=/path/to/node_modules/playwright
export PLAYWRIGHT_CHROMIUM_EXECUTABLE=/path/to/chromium
SCREENSHOT_DIR=/tmp/baichuan-login node internal/server/testdata/shuiyuan_theme_browser.cjs
SCREENSHOT_DIR=/tmp/baichuan-dashboard node internal/server/testdata/dashboard_layout_browser.cjs
SCREENSHOT_DIR=/tmp/baichuan-upstream node internal/server/testdata/upstream_allocation_browser.cjs
SCREENSHOT_DIR=/tmp/baichuan-plans node internal/server/testdata/plan_scopes_browser.cjs
```

- Chromium 158 共运行 35 个浏览器脚本，34 个通过。主题与布局脚本覆盖 320 至 1440 像素、850/851 像素导航切换、触控尺寸、键盘焦点、表单和概览文字对比度、强制颜色模式、主题偏好和同源资源策略。
- `oidc_browser.cjs` 第 286 行的入口 URL 标记断言在改版前后的 Chromium 中均失败。`shuiyuan_theme_browser.cjs` 的同源授权回调页面、主题保留和窄屏检查通过。
- Firefox 160.0.1 通过同源合成登录、SVG 渲染、深色概览及 500/850 像素窗口检查。
