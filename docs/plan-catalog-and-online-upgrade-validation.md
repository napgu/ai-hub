# 套餐目录与不停机升级验证

套餐目录支持周期类型与周期天数、折后每期价格、每期额度和模型厂商筛选。自选金额套餐保留在价格与额度区间筛选结果中。Owner 可在所有当前可购买的官方与成员套餐之间前移或后移，新套餐会排在目录末尾。

版本管理界面根据宿主机服务上报的能力显示「不停机升级」。该操作先核验完整目标版本和配置，在旧服务继续运行时生成并校验加密数据库备份。备份通过后排空 Gateway，跳过恢复演练，按依赖顺序部署并检查容器健康状态与数据库迁移。容器切换期间请求可能短暂中断。

## 验证记录

- `go test -count=1 ./...` 通过，使用仓库锁定的 Go 1.26.11 容器镜像运行。
- `node --test internal/server/testdata/billing_plans.cjs` 通过。
- `node --test internal/server/testdata/version_ui_test.cjs` 通过。
- `node --check internal/server/assets/app.js` 通过。
- `python3 -m unittest scripts.tests.test_version_manager -v` 通过，共 7 项。
- `python3 -m unittest scripts.tests.test_version_operations -v` 通过，共 15 项。
- `billing_plans_browser.cjs` 的桌面和移动端浏览器检查通过，包含厂商筛选、自选金额套餐保留、排序控件与窄屏溢出检查。
- PostgreSQL 集成测试需要 `TEST_DATABASE_URL`，本次未连接数据库执行集成场景。

## 套餐目录截图

桌面布局

![套餐目录桌面布局](screenshots/plan-catalog/desktop.png)

移动端布局

![套餐目录移动端布局](screenshots/plan-catalog/mobile.png)
