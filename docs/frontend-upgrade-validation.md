# 百川阁前端升级验收记录

> 本文保留当时的界面和技术记录。当前版本请参阅[水源喵界面与升级说明](watermiao.md)。

本次从 `main` 的 `b19bc93` 开始，沿用现有 Go 接口、权限与计费规则。所有截图、请求、密钥和账单均来自本地合成数据。没有连接生产环境、提交真实订单或调用付费模型。

后续[渠道改造](billing-channels-validation.md)取消了套餐与渠道的绑定。现在套餐筛选按套餐自身的模型范围判断，调用时再校验 Key 对应的渠道。下表保留当时的验收记录。

## 验收结果

| 场景 | 核对结果 | 改动前 | 改动后 |
| --- | --- | --- | --- |
| 套餐按模型筛选 | 关闭 Claude 渠道后，只能使用 GPT 的套餐不再出现在 Claude 筛选中。重新开启后可恢复。指定模型、全系列、成员套餐和自选金额均有覆盖。 | [旧筛选](screenshots/frontend-upgrade/catalog-before.webp) | [按可用模型筛选](screenshots/frontend-upgrade/catalog.webp) |
| 卖家说明与收入 | 自用、已售套餐和受信任卖家的审核说明与实际规则一致。小屏先显示时间、套餐和实收，展开核对抽成、退款与买家编号。 | [旧销售表](screenshots/frontend-upgrade/sales-before.webp) | [销售表](screenshots/frontend-upgrade/sales.webp) · [展开详情](screenshots/frontend-upgrade/sales-expanded.webp) |
| 请求监控 | 同一请求在列时，连续刷新两轮仍保留展开状态与键盘焦点。跳到主要内容不改变地址。支持暂停、手动刷新、恢复和复制有效的网关请求编号。 | [刷新后收起](screenshots/frontend-upgrade/monitor-before.webp) | [保持展开](screenshots/frontend-upgrade/monitor.webp) |
| 使用统计 | 默认只查询最近 24 小时的汇总。切换到请求明细或点模型后才读取记录。抽屉里尚未应用的选择不会影响现有表格和 CSV。 | [旧版长页](screenshots/frontend-upgrade/usage-before.webp) | [首屏](screenshots/frontend-upgrade/usage.webp) · [筛选](screenshots/frontend-upgrade/filters.webp) · [失败定位](screenshots/frontend-upgrade/failure.webp) |
| 首次接入 | 复制成功后可选择客户端或稍后配置。指南仅检查本次打开后本人所选 Key 上最新的模型调用。列模型、数令牌和独立搜索均不计为接入成功。 | [原概览](screenshots/frontend-upgrade/overview-before.webp) | [复制后](screenshots/frontend-upgrade/copied.webp) · [失败](screenshots/frontend-upgrade/guide-failure.webp) · [成功](screenshots/frontend-upgrade/success.webp) · [已接入概览](screenshots/frontend-upgrade/overview.webp) |
| 官方订阅 | 默认保留画廊。两款及以上可选时开放对比，桌面最多三款、手机两款。普通套餐筛选在切换时保留。 | [画廊](screenshots/frontend-upgrade/gallery-before.webp) | [桌面对比](screenshots/frontend-upgrade/comparison.webp) · [手机对比](screenshots/frontend-upgrade/comparison-mobile.webp) |
| 账务管理 | 选定用户后，可直接跳到充值、调账、订阅和流水。批量及全局设置单独分区。切换用户、预览金额和失败重试均有覆盖。 | [旧账务页](screenshots/frontend-upgrade/billing-before.webp) | [账务页](screenshots/frontend-upgrade/billing.webp) · [手机快捷入口](screenshots/frontend-upgrade/billing-mobile.webp) |

### 使用统计的口径

- 390 × 844 的 Chromium 窗口中，旧版展开明细后首条请求距页面顶部 2,352 px。新版切换到明细后为 **613 px**，加上模型和失败状态后为 **663 px**。两种情况首屏均能看到第一条记录。这是固定样例的布局测量。
- 概览进入时沿用近 7 个自然日。监控进入时使用请求所属用户、发生当天和模型，按网关请求编号定位。超出当前返回范围时提示缩小筛选条件。切换身份清空旧详情。
- 视图切换、模型定位和单独移除条件共用已应用的准确起止时间。未编辑时，手动刷新会推进最近 24 小时的时间窗。编辑中刷新仍按上次成功的条件读取。新查询失败保留上次有效结果，权限失效时清空。
- 汇总覆盖完整区间，模型表最多列前 200 个。明细和 CSV 各限最近 500 条。CSV 下载时重新读取，同一时间段内后续结算的金额可能更新。改列不重新查询，保留可见列的展开状态。
- 成员和 Owner 的用户中心均按 `scope=self` 查询。只有管理中心的 Owner 可使用 `scope=manage` 查询其他用户和上游归属。列偏好分开存储，旧偏好不能提升权限。

### 登录、权限与金额

- 默认登录界面、吾水阁授权、原有本地登录和恢复流程保持原样。接入引导在登录后开始，不新增邀请码流程。登录页桌面、移动端的深浅主题及本地登录共六张图片已与基线逐一比较。五张完全一致。桌面浅色图的山水区域有 40 个像素的微小色差，最大通道差值为 2/255。基线自身重复截图也有 53 个像素的差异。复核 155 个登录区元素，文案、位置、尺寸和计算样式一致。
- 指南只读用量元数据。明文密钥不写入网址、指南或本地存储。同一密钥用于多个客户端时，检查结果不能区分设备。请求在受理前被拒绝时，可能没有用量记录。
- 管理概览将 `alerts: null` 与空数组显示为无开放告警。字段缺失或请求失败仍可重试。达到 200 条时标注“至少”。
- 节省比例分别按参考价 7:1、余额直付 1:1 比较，假定渠道倍率 1× 且用满额度。自选金额及售罄套餐不展示虚构节省比例。购买复用现有金额精度、价格版本、库存、限购与第三方内容可见性确认。

## 登录后启动测量

Chromium 156.0.8078.79，390 × 844，使用已登录的合成成员会话。停止并行编译和其他回归后，两版各用 5 个全新浏览器上下文启动。下表取各项中位数，单位为毫秒。

| 版本 | 页面加载完成 | 脚本执行 | 概览主按钮可操作 | 全部界面事件绑定 |
| --- | ---: | ---: | ---: | ---: |
| 基线 `b19bc93` | 1,249 | 164 | 1,515 | 32.5 |
| 升级后 | 991 | 156 | 1,197 | 53.9 |

页面加载取 Navigation Timing 的 `loadEventEnd`。脚本执行取两块概览数据返回时 Chromium 报告的累计 `ScriptDuration`。主按钮达到可见且可用时记录时间，接着实际点击进入指南。测试只在拦截的脚本内给 `bindUI()` 加计时标记，不改变发布资源。

**本次保留现有管理模块初始化时机。** 新版全部界面绑定的中位数约占主按钮可操作时间中位数的 4.5%，其中只有一部分属于管理模块。新版主按钮可操作时间在 988 至 2,003 毫秒之间。五次本地样本波动较大，不足以推断线上提速，也没有显示需要拆分权限相关初始化。可在低性能设备上复测后再评估。

复测基线时，将本版的 `dashboard_startup.cjs` 和 `shuiyuan_theme_browser.cjs` 放入基线临时检出目录的 `internal/server/testdata/`，其余资源保留基线版本。在两个目录分别执行下方最后一条命令。

## 复测

- Node 回归共 628 项，全部通过。包括使用隔离目录和模拟密钥的本机 Codex 配置测试。
- Go 1.26.12 全量单元测试和静态检查通过。全量竞态检测也通过，覆盖 17 个有测试的包。
- 14 组 Chromium 浏览器回归全部通过，脚本名称见下方命令。 视口覆盖 320、390、850、851、1440 px，包含深浅主题、键盘焦点、中文输入法组合事件和减少动态效果设置。
- 单独核对所有 HTML ID 唯一，新增脚本引用均可在页面找到。未执行生产环境连通性、真实扣款或付费模型验证。

```bash
# 在仓库根目录执行。临时文件需允许测试创建 0640 的凭据样本。
umask 0027
go test -count=1 ./...
go vet ./...
go test -race -count=1 ./...

# 可选的本机 Codex 校验使用隔离目录和模拟凭据。
GATEWAY_TEST_REAL_CODEX=1 node --test internal/server/testdata/{*test,billing_batch,billing_plans,billing_source_preferences,billing_user_selection,model_picker}.cjs

# 需要 Playwright 和 Chromium，可通过 PLAYWRIGHT_CHROMIUM_EXECUTABLE 指定本机浏览器路径。
out=$(mktemp -d)
for name in usage_details overview quota_visualization dashboard_layout billing_plans subscription_gallery marketplace connect_ui model_prices shuiyuan_theme billing_cash information browser_handoff tenant_providers; do
  mkdir -p "$out/$name"
  SCREENSHOT_DIR="$out/$name" node "internal/server/testdata/${name}_browser.cjs" || exit 1
done
node internal/server/testdata/dashboard_startup.cjs
```

## 回退

商城筛选、告警与监控、用量、接入、订阅对比、账务与销售记录分批提交。回退时先撤销依赖同一交互的后续测试或增强提交，再撤销该功能，在相同环境复跑相关浏览器脚本。前端资源由 Go 嵌入，发布时需重新构建网关。无需数据库迁移、回填或更改已有账户。
