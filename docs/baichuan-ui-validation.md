# 百川阁控制台验证记录

> 本文保留当时的界面和技术记录。当前版本请参阅[水源喵界面与升级说明](watermiao.md)。

## 页面与数据

- 用户中心使用可折叠侧栏，手机端保留菜单抽屉。管理中心和卖家中心按原有身份、商城开关和权限展示。首次接入、接入检查、最近失败请求、客户端配置与一键连接沿用原流程。
- 密钥搜索只匹配当前账号已有密钥的名称和前缀。到期提醒汇总七天内到期的可用密钥与有效订阅，切换身份后清空。
- 每日趋势读取 `GET /admin/usage/trend?scope=self`。浏览器重复传入 `boundary` 参数，用 RFC 3339 表示本地日期的起点和最后一天的次日零点，最多 31 个边界。相邻边界允许 22 到 26 小时，以适应夏令时。数据库按请求发生时间分组，包含起点、排除终点，无记录的日期补零。
- 该接口只查会话本人，Owner 也一样。返回的 `daily` 数组按边界顺序给出请求数、输入及输出 Token、总 Token 和实际费用。费用按请求关联本人账本中的 `usage_charge`，以十进制字符串返回。统计覆盖选定时段的全部请求，不受明细分页影响。
- 模型分布沿用 `/admin/usage/models`，与趋势使用同一日期范围。点击今日卡片或模型名称可跳转到对应的使用统计。余额和订阅来自 `/admin/billing/me`。图表请求失败会提示重试，其余卡片仍可独立使用。
- 插画和字体直接嵌入网关，静态资源路由只允许指定的三个文件。CSP 允许加载同源字体。无需前端打包器、外部 CDN、数据库迁移或新增环境变量。

## 检查方法

在仓库根目录执行。Go 的前端测试需要 Node.js。数据库集成测试必须使用独立的临时 PostgreSQL 数据库。

```sh
gofmt -l .
go vet ./...
go test -count=1 ./...
go build -o /tmp/baichuan-gateway ./cmd/gateway
TEST_DATABASE_URL="${TEST_DATABASE_URL:?请指定临时数据库}" \
  go test -count=1 -tags=integration ./internal/store ./internal/server
```

浏览器回归使用 Playwright 和 Chromium。设置 `PLAYWRIGHT_MODULE` 指向 Playwright 包，并按需设置 `PLAYWRIGHT_CHROMIUM_EXECUTABLE` 指向本地浏览器。测试脚本拦截 HTTP 请求，便于复现空数据、异常、极小金额和响应乱序。

```sh
for suite in overview dashboard_layout shuiyuan_theme browser_handoff usage_details subscription_gallery; do
  SCREENSHOT_DIR="/tmp/baichuan-${suite}" node "internal/server/testdata/${suite}_browser.cjs" || exit 1
done
```

## 网关联调

使用本地 HTTPS 网关与独立 PostgreSQL 17 实例，注册 Owner 和成员，创建邀请和密钥。为 Owner 写入 1,233 条测试请求和对应账本记录。在同一 30 天范围内，趋势与模型汇总均为 1,233 次请求、27,873,510 个 Token、102.8454 美元。切换至没有请求的成员后，两项统计均为零，成员读取管理员邀请列表返回 403。

在两个浏览器会话中登录同一普通成员。在账号管理中修改密码后，当前会话仍返回 200，另一会话返回 401。使用新密码可重新登录。

使用 Chromium 检查 320 至 1,920 像素宽度的布局。套餐回归覆盖套餐对比、折扣、购买确认、跳转到我的订阅、从账号菜单查看余额和浏览器后退。用量回归检查筛选草稿与已应用条件、CSV 链接、精确金额和失败请求详情。

下列截图来自本地网关和测试账号。测试未使用生产账号，也未向模型供应商发起付费请求。

[登录页](screenshots/baichuan/login.webp) · [浅色概览](screenshots/baichuan/workspace.webp) · [深色概览](screenshots/baichuan/workspace-dark.webp) · [手机端](screenshots/baichuan/mobile.webp)
