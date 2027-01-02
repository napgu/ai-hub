<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/watermiao/banner-night.jpg">
  <img alt="水源喵 · 一声喵，百川应。" src="docs/screenshots/watermiao/banner.jpg" width="100%">
</picture>

# 水源喵 WaterMiao

**可自托管的多模型 AI 网关**<br>
接入 Codex、Claude 和 Gemini 账号，在一处管理密钥、额度、计费和用量。

[![CI](https://github.com/napgu/ai-hub/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/napgu/ai-hub/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-246555.svg)](LICENSE)
![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![PostgreSQL 17](https://img.shields.io/badge/PostgreSQL-17-4169E1?logo=postgresql&logoColor=white)

[功能](#功能) · [界面](#界面) · [架构](#架构) · [部署](#部署准备) · [接入客户端](#接入客户端) · [文档](#文档)

</div>

## 功能

| 功能 | 说明 |
| --- | --- |
| 🔌 **多模型接入** | 支持 Codex、Claude Code、OpenCode 和 agy，兼容 Responses、[Chat Completions](docs/client-config.md#openai-chat-completions)、Messages、Gemini 和 Images 接口 |
| ⚖️ **账号调度** | 多账号按权重分流，自动避开额度不足的账号，每个账号可走[独立出口](docs/account-egress.md) |
| 🔑 **身份与密钥** | Passkey、密码或 [SSO](docs/oidc.md) 登录，每个 API Key 可单独设置模型范围、限额和有效期 |
| 💰 **额度与计费** | 余额、[订阅套餐](docs/subscription-center.md)和群组额度混合支付，逐笔入账 |
| 🎁 **[兑换码与卡包](docs/redemption-cards.md)** | Owner 可批量制码或直发，成员可筛选、排序、跨页批量激活卡片和清理过期卡，重叠的倍率优惠取最低值 |
| 🌠 **[余额抽卡](docs/card-draw.md)** | 默认关闭。Owner 配置奖品、概率、期限和十连保底，成员在独立的「抽卡」页用 Guga 抽取并查看记录 |
| 📊 **用量统计** | 按用户、Key、模型查看费用、Token、延迟和错误率，可导出 CSV |
| 🗓️ **[数据维护](docs/operations.md#数据维护)** | Owner 可按类别设置全站保留期限、预览清理范围、暂停或恢复任务。删除用户需单独核对名单 |
| 🏪 **套餐商城** | 默认关闭。开启后，成员可从侧栏或头像菜单进入卖家中心，用自己的额度[发布套餐](docs/marketplace.md)，也可[接入供应商](docs/tenant-providers.md) |

> [!NOTE]
> 正常转发时，网关临时处理请求和回复，不另存对话历史。账号、确认记录、用量、账务和安全记录会保留。上游服务商另有数据处理规则。
> 访客可从首页「用户须知」或 `/notices` 查看全文。开通流程、服务范围和上线核对事项见[用户须知](docs/registration-notices.md)。

## 界面

个人概览显示余额、今日请求、Token 和实际费用。选择近 7、14 或 30 天查看用量趋势，点击模型名称即可查看对应的请求记录。展开「账户与计费明细」可查看精确金额及订阅额度。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/watermiao/workspace-night.jpg">
  <img alt="水源喵个人概览，展示每日用量和模型分布" src="docs/screenshots/watermiao/workspace.jpg" width="100%">
</picture>

[登录页](docs/screenshots/watermiao/login.jpg) · [手机端概览](docs/screenshots/watermiao/mobile.jpg) · [手机导航](docs/screenshots/watermiao/drawer.jpg) · [界面与兼容性](docs/watermiao.md)

## 架构

```mermaid
flowchart LR
    C["客户端<br>Codex · Claude Code<br>OpenCode · agy"] -->|HTTPS + API Key| T["Cloudflare<br>Tunnel"]
    subgraph VPS["你的服务器（不开放 80/443）"]
        T --> P[Caddy] --> G["<b>Gateway</b><br>鉴权 · 配额 · 计费"]
        G <--> D[("PostgreSQL")]
        G --> A["CLIProxyAPI<br>+ Gateway 插件"]
        A --> E["出口代理<br>域名白名单"]
    end
    E --> U["OpenAI<br>Anthropic<br>Google"]
```

- **Gateway** 负责身份、权限、配额、计费和账号分配。
- 上游 OAuth 凭据和模型调用由
  CLIProxyAPI v8.1.39 + Gateway 插件
  处理。
- 鉴权、额度或出口异常时直接拒绝请求，不会改用付费的 Platform API。

## 部署准备

需要一台 Linux 服务器、一个 Cloudflare 托管的域名，以及 Docker Compose v2、`openssl`、`jq`、Python 3 和 `age`。

**1. 配置站点**：在 `.env` 中填写域名、版本号和部署用户组

```sh
git clone https://github.com/napgu/ai-hub.git && cd ai-hub
cp deploy/env.example .env && chmod 0600 .env
```

**2. 生成密钥**：再到 Cloudflare 创建 Tunnel，源站填 `http://caddy:80`，把 Token 存到 `deploy/secrets/cloudflared_tunnel_token`（权限 `0640`）

```sh
./scripts/bootstrap-secrets.sh
```

**3. 构建并启动**

```sh
./scripts/validate-compose.sh
./scripts/compose.sh build gateway codex-compat account-egress
./scripts/compose.sh up -d postgres account-egress egress-allowlist codex-compat gateway caddy cloudflared
```

**4. 创建管理员**：打开终端显示的一次性链接完成注册，再到「上游账号」添加账号

```sh
./scripts/compose.sh exec gateway gateway bootstrap-owner
```

兼容层版本由 [plugin.lock.json](deploy/codex-compat/plugin.lock.json) 锁定（当前为 `v8.1.39` / commit
`3fd0027da3ff6dd85e2f8d9e5d07a7c0e0908789`），详见[升级验证记录](docs/cpa-v8.1.39-validation.md)。不想在服务器上构建，可以[拉取 CI 构建的镜像](docs/ci-image-deployment.md)。

> [!IMPORTANT]
> 正式使用前，请按[部署与运维手册](docs/operations.md)完成上线验收。升级前先备份数据库并导出对账所需的历史记录。迁移不可逆，不能只换回旧镜像。
>
> 从迁移 `0087` 起，**四类全站自动清理默认全部启用**。首次计划时间为迁移后的下一个北京时间 04:00。运行数据保留 30 天，消费明细 60 天，用量与消费汇总、资金与交易各 180 天。需要更长留存期时，请在首次执行前由 Owner 到「数据维护」调整[清理策略](docs/operations.md#数据维护)。本站用户仍须手动删除。
>
> 升级到 [`0096`](docs/operations.md#上游账号与供应商删除0096) 时，请在同一维护窗口更新 Gateway 和 CPA 插件，提前分别备份数据库与凭据卷。已删除的上游账号和 API Key 供应商默认隐藏。勾选「查看已删除」可查留存账务，重新添加会创建新账号。没有关联用量或账务时，系统会永久删除该账号记录。

> 升级至 [`0097`](docs/operations.md#账号额度查询0097) 后，**新旧 API Key 默认可查所属账号的额度和汇总用量**，包括已授权的第三方应用。请提前通知用户，按需在「API Keys」逐把关闭。

> [!CAUTION]
> 不要执行 `./scripts/compose.sh down -v`，它会删除生产数据库。

## 接入客户端

1. 登录后在[「我的渠道」](docs/billing-channels-validation.md)比较公共渠道和获授权的专属渠道，查看自己的实际倍率。再到「API 密钥」创建密钥，选择渠道并设置是否允许使用已购成员套餐。
2. 打开「使用指导」，选择客户端和操作系统，复制配置命令到终端运行。
3. 发送一条消息，在「使用统计」确认调用成功。

用现有 Key 调用 [`GET /v1/usage`](docs/usage-api.md)，可查看钱包、逐份订阅、本人共享额度和今日用量。终端命令、CC Switch 模板和可选的 Codex 月消费配置见「使用指导」。还支持 [New API 和 One API 余额查询](docs/usage-api.md#中转客户端读取余额)。

手动配置见[客户端配置](docs/client-config.md)。应用开发者可用 [水源喵 Connect](docs/connect.md) 让用户一键授权。

## 文档

| 部署与运维 | 模型与账号 | 安全与开发 |
| --- | --- | --- |
| [部署与运维手册](docs/operations.md) | [模型与价格](docs/cpa-native-models.md) | [威胁模型](docs/threat-model.md) |
| [出口模式](docs/egress.md) | [API Key 供应商](docs/model-suppliers.md) | [兼容层升级](docs/compatibility-upgrades.md) |
| [网页版本管理](docs/version-management.md) | [供应商组合与路由](docs/supplier-feature-routing.md) | [数据库迁移](migrations/README.md) |
| [价格覆盖](deploy/pricing/README.md) | [Responses WebSocket](docs/responses-websocket.md) | [开发指南](CLAUDE.md) |

<details>
<summary><b>本地开发</b></summary>

<br>

需要 Go 1.26.12。控制台测试还需要 Node.js，未安装时会被跳过。

```sh
go build ./cmd/gateway
go vet ./...
go test ./...
```

PostgreSQL 集成测试和部署检查见[开发指南](CLAUDE.md)。

</details>

## 使用须知

- 本项目依赖 ChatGPT、Claude 和 Google 账号的 OAuth 登录。这不是官方提供的通用服务端 API，上游变化可能导致失效。
- 默认部署面向同一订阅者自己的账号和设备。向他人提供服务前，请先评估上游条款、计费和隐私要求。

## 许可证

[MIT](LICENSE)。第三方组件见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。
