# 客户端配置

在「使用指导 → 查询额度与用量」复制终端命令或 CC Switch 模板。详见[用 API Key 查额度和用量](usage-api.md)。所有 Key 默认可查看所属账号汇总，可在「API Keys」逐把关闭。

管理界面「使用指导」默认打开 OpenCode 的「快速配置」。选择客户端和操作系统后，可切换「手动配置」查看本机路径和可复制的配置示例。两种方式都不在网页中填写 Key。请先备份已有文件，保留无关字段，只在本机设置凭据。

- 快速配置提供 Windows OpenCode 脚本或 Codex、Claude Code、agy 的 Node.js 命令。可展开查看命令和配置位置，再复制执行。OpenCode 在 macOS 和 Linux 没有本站自动脚本，直接按示例接入。
- 手动配置按所选系统展示文件和变量。Codex 的 CLI 安装仍需 npm。Claude Code 与 agy 手动配置无需运行本站配置器。桌面端和 IDE 扩展的补充说明位于对应 CLI 下方。

| 客户端 | CLI | 桌面端 | IDE 扩展 |
| --- | --- | --- | --- |
| OpenCode | OpenCode CLI | OpenCode Desktop | VS Code OpenCode 扩展 |
| OpenAI Codex | Codex CLI | Codex 桌面端（Windows 已验证） | VS Code Codex 扩展 |
| Claude | Claude Code | 第三方工具 CC Switch | VS Code Claude Code 扩展 |
| Google Antigravity | agy CLI | 不提供 | 不提供 |

所有客户端都可切换 Windows、macOS 和 Linux。OpenCode 仅在 Windows 下显示桌面端配置脚本。
Codex、Claude 和 Google Antigravity 各自的快速配置命令在三种系统上相同。
页面按浏览器平台（`navigator.userAgentData.platform`、
`navigator.platform`、`userAgent`）选择初始系统，无法识别时使用 Windows。所选标签只
保存在页面内存中，刷新数据不会重置，也不写入浏览器存储。三组标签都支持方向键、
Home 和 End。

复制的一键配置命令会使用当前站点地址，并在终端提示输入 Gateway API Key；Key 不进入
复制命令、命令历史或网页存储。手动配置时，请将下文的 `ai.xxx.xx` 换成本站域名。

## OpenCode

1. 在「使用指导 → OpenCode → Windows」下载 [OpenCode 最新版 Windows 桌面端](https://opencode.ai/download)，按 Windows 的系统类型选择 x64 或 ARM64。
2. 在「API Keys」创建或查看 Gateway Key。点击「下载配置脚本」，从本站当前支持的模型目录中选择 Plan 规划和 Build 写代码的模型。Plan 优先预选 `gpt-6.2-astra`，Build 优先预选 `gpt-6-astra`。目录缺少首选模型时会预选其他模型，两种模式也可以使用同一个模型。
3. 用 Windows PowerShell 运行下载的 `configure-opencode.ps1`，按提示输入 Gateway Key。下载文件带有站点地址、当时的本站模型目录和两项默认模型。脚本备份并合并用户配置，将 Key 单独保存在本机。本站在实际模型请求时校验 Key、账号权限和额度。
4. 完全退出并重新打开 OpenCode，创建会话，在模型选择器核对本次请求的模型。OpenCode V2 的会话会单独记住选中的模型，使用已有会话时也可在模型选择器手动切换。到「使用统计」可以核对实际请求所用模型。

脚本使用 OpenCode V2 的 `agents.plan.model` 和 `agents.build.model`。GPT 和 Gemini
走 OpenAI Responses，Claude 走 Anthropic Messages，两种供给方的 Base URL 都是
`https://ai.xxx.xx/v1`。目录反映下载时的站点支持范围，各账号和 Key 的实际调用权限
以请求结果为准。要更新客户端中的模型列表，请下载并运行新脚本，它会用新目录替换本站
供应商的模型条目，保留其他供应商和无关设置。

VS Code 的 [OpenCode 扩展](https://marketplace.visualstudio.com/items?itemName=sst-dev.opencode)
在集成终端运行 CLI。Windows 可在 PowerShell 或 CMD 执行 `npm install -g @opencode/cli`。
macOS 和 Linux 用户按所选系统的说明[安装 OpenCode CLI](https://opencode.ai/download)，
在启动环境中设置 `GATEWAY_API_KEY`，再将指南中的[供应商配置](https://opencode.ai/docs/providers/#custom)
合并到 `~/.config/opencode/opencode.jsonc`。把示例中的模型 ID 换成当前 Key 有权使用的 GPT 模型。

## 公共准备

1. 使用 npm 或本站配置命令时，安装 [Node.js LTS](https://nodejs.org/en/download)，其中包含 npm。
2. Windows 按 Win+R，输入 `cmd` 并回车；macOS / Linux 打开终端。安装后重新打开
   终端，运行 `node --version` 和 `npm --version` 确认安装成功。
3. 为当前客户端或用途创建独立 API Key，并确认账号与 Key 的模型权限。需要区分项目时设置
   Key 的默认项目；没有默认项目时记为 `unassigned`。

配置器从同站 `GET /setup/configure-client.cjs` 下载，响应禁止缓存。页面生成的
Node.js 启动命令将脚本保存到独立临时目录，传入客户端名称和站点 origin，保留终端
输入供 Key 提示使用，并在执行结束后清理临时文件。Node.js 处理 UTF-8、中文和空格
路径。旧版配置脚本下载入口已停用，返回 `410 Gone`。

## Codex CLI

按 [Codex 官方安装说明](https://developers.openai.com/codex/cli/) 安装：

```sh
npm install -g @openai/codex
codex --version
```

默认接入使用内置 `openai` 供应商。要查看月消费，可选用下方的[自定义供应商](#在-codex-查看本月实扣)。

复制管理界面 Codex CLI 部分的默认配置命令，在终端执行并按提示输入 Gateway Key。
配置器尊重 `CODEX_HOME`，默认修改 `~/.codex/config.toml`；修改前备份，保留无关设置，
将以下顶层配置设置为当前站点对应值：

```toml
model_provider = "openai"
openai_base_url = "https://ai.xxx.xx/v1"
cli_auth_credentials_store = "file"
```

配置器通过 stdin 调用 `codex login --with-api-key`，由 Codex 保存持久凭据。
已有自定义 provider 的配置块会保留，但当前 provider 切换到内置 `openai`。
认证行为参见 [Codex 官方认证说明](https://developers.openai.com/codex/auth/)。

配置器先在独立临时目录调用已安装 Codex 校验原配置及新配置，再执行登录；全部成功
后才备份并保存到用户目录。无法解析、登录失败或旧默认 `profile` 可能覆盖设置时，
会明确报错并保留原文件。旧 `profile` 需先按当前 Codex 的提示迁移，再运行配置器。

关闭并重新打开终端，运行 `codex`，发送“请回复 OK”，再到“使用统计”确认请求。
不要把 Key 写入 Git、项目 `.env` 或命令行参数。客户端设备丢失后应在另一台已认证设备上
停用或删除对应 Key，并撤销会话；删除不影响既有用量与账务历史。

Codex 支持的数据请求为：

- `POST /v1/responses`
- `POST /v1/responses/compact`
- `POST /v1/alpha/search`
- `GET /v1/models`

发往 Codex sidecar 的 Responses、compact 和模型目录请求支持 `Session-Id` 和 `Session_id` 会话请求头，
头名不区分大小写。Gateway 保留两种拼写及其原值；同时提供时分别透传，由
sidecar 判断优先级和有效性。含回车或换行的值会被过滤。这两种头不会转发给
Antigravity。

同一会话的请求应保持稳定的会话 ID，不同会话应使用不同 ID。会话亲和按已认证
API Key 隔离；即使不同 Key 使用相同会话 ID，也不会共享绑定。实际账号绑定还
受模型、亲和有效期和账号可用性影响，不能保证始终使用同一账号。内部
`X-Codex-Gateway-Affinity` 由 Gateway 生成，客户端无法覆盖；内部账号归因头也
不会从客户端透传。

### 在 Codex 查看本月实扣

Codex 0.180.0 已验证。默认配置保留原有登录方式，不请求用量地址。要启用月消费展示，可在「使用指导」的 Codex 部分选择可选的月消费配置，或下载并核对本站配置器后执行 `node configure-client.cjs codex-usage https://ai.example.com`。把示例域名换成可信本站 HTTPS 地址。在启动 Codex 的环境中安全设置 `GATEWAY_API_KEY`，配置文件只保留变量名。该方式无需执行 `codex login`。

也可手工合并以下配置。将 `model_provider` 放在所有表头之前，同名配置只保留一份。确认 `base_url` 和 `usage_url` 都属于同一个可信站点，后者必须写完整路径。

```toml
model_provider = "watermiao"

[model_providers.watermiao]
name = "WaterMiao"
wire_api = "responses"
base_url = "https://ai.example.com/v1"
env_key = "GATEWAY_API_KEY"
usage_url = "https://ai.example.com/v1/usage/me"
```

重启 Codex，输入 `/status` 查看 Monthly spend。若显示 `$12.35 used · No limit`，表示本月累计实扣 12.35 USD，本站没有独立的自然月消费上限。各份套餐和日请求限额仍独立生效，详见[用量接口](usage-api.md)。旧版客户端可继续使用默认配置。

### Responses WebSocket

`openai_base_url` 仍填上面的 HTTPS 地址。Codex 可以用同一 Bearer Key 对
`wss://ai.xxx.xx/v1/responses` 发起 WebSocket 握手。默认返回
`426 responses_websocket_unsupported`，支持回退的客户端可改用 `POST /v1/responses`。
普通 WebSocket 库可能只报告握手失败，需要调用方自行发起 HTTPS/SSE 请求。
握手不产生模型用量。

部署方[开放原生 WebSocket](responses-websocket.md)后，符合条件的握手返回 `101`。
即使账号开启了 WS，也可以随时用同一个 Key 发送 HTTPS/SSE 请求。
如果连接建立后 CPA 明确拒绝原生 WS 或要求改用 HTTP，网关会发送 `type: "error"`、
`status: 426`、`error.code: "responses_websocket_unsupported"` 的消息，然后以 `1008` 关闭连接。
如果客户端先重连 WS，使用同一 Key 和 `Session-Id` 在 30 秒内重连时，下一次握手会收到
HTTP 426。也可直接改用 `POST /v1/responses`。网关不会代发模型 POST。
切换连接时请携带完整上下文，不要沿用原连接的 `previous_response_id`。

首次请求用 `response.create` 指定已开放的 Codex 文本模型和 `input`。每个连接同时只能生成一轮。
等 `response.completed` 后，可用本连接刚返回的响应 ID 作为 `previous_response_id`
提交增量或工具结果。每轮独立检查权限、配额和费用。切换模型或连接断开后需重新连接，
并在下一次请求提供完整上下文。遇到异常断线先核对“使用统计”，避免重复发起可能已执行的请求。
仅需要普通 JSON 或 SSE 的客户端可以直接使用原有 POST。

自行接入时，握手使用 `Authorization: Bearer <API Key>`，不要把 Key 放在 URL 中。
以下两条 JSON 文本消息演示同一连接中的两轮对话。请先确认部署方已对该 Key 开放示例模型。

```json
{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"请给一个质数。"}],"store":false}
```

第一轮成功后，将 `resp_example` 替换为 `response.completed` 事件的 `response.id` 再发送下一条。

```json
{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_example","input":[{"role":"user","content":"它的下一个质数是多少？"}],"store":false}
```

也可用 `response.append` 续接当前连接的上一轮。需要中断本轮时可发送
`{"type":"response.interrupt"}`。启用 `store:true`、`background:true` 或关闭流式输出的请求会被拒绝。

Gateway 不提供任意 URL 代理。Codex 的文件读取、命令执行和代码修改仍发生在本地设备。

### OpenAI Chat Completions

OpenAI SDK 的 Base URL 填 `https://网关域名/v1`，Key 填网关签发的 API Key。
SDK 会向 `POST /v1/chat/completions` 发送请求。直接向 Base URL 提交 JSON 的客户端也可以用
`POST /v1`，两条路径共用鉴权、额度和计费。使用 `Authorization: Bearer <Key>` 和
`Content-Type: application/json`，不加查询参数。

先从 `GET /v1/models` 中选择有权使用的 GPT/Codex 文本模型。目录合并了多个渠道，
Chat 还要求模型路由的最终目标有可用的 Codex OAuth 账号。Gateway 复用已有的模型权限、
功能路由和价格，CPA 负责转换请求与响应。仅配置 [API Key 供应商](model-suppliers.md)的渠道无法承接 Chat。

下面的 Python 示例需要安装 `openai` 包。将 `GATEWAY_URL` 设为不含 `/v1` 的网关地址，
另设 `GATEWAY_API_KEY` 和 `GATEWAY_MODEL`。运行示例会发出两次计费请求。

```python
import os
from openai import OpenAI

client = OpenAI(
    base_url=os.environ["GATEWAY_URL"].rstrip("/") + "/v1",
    api_key=os.environ["GATEWAY_API_KEY"],
    max_retries=0,
)
args = dict(
    model=os.environ["GATEWAY_MODEL"],
    messages=[{"role": "user", "content": "请只回复 OK"}],
)
reply = client.chat.completions.create(**args)
print(reply.choices[0].message.content, reply.usage)

stream = client.chat.completions.create(
    **args, stream=True, stream_options={"include_usage": True}
)
for chunk in stream:
    if chunk.choices:
        print(chunk.choices[0].delta.content or "", end="", flush=True)
    if chunk.usage:
        print("\n", chunk.usage)
```

普通响应包含 `usage`，上限为 16 MiB。流式响应使用 SSE，单个事件上限为 4 MiB。
只有显式开启 `include_usage` 时才会在
`[DONE]` 前发送一个 `choices: []` 的用量块。两种模式都按实际 Token 结算，
缓存输入和推理输出分别包含在输入与输出总数中。使用统计统一显示 `/v1/chat/completions`。
断流前已收到有效用量的请求仍会结算。缺少有效用量时请求会标记为异常，请先核对记录再决定是否重试。

| 参数 | 当前支持范围 |
| --- | --- |
| `messages` | 非空数组，支持 `system`、`developer`、`user`、`assistant` 和 `tool`。内容可用文本或 `type: text` 数组，多轮请求需带上历史消息 |
| 工具 | `tools` 仅支持 `function`。支持 `tool_choice` 和 `parallel_tool_calls`。每个调用都要用同一 `tool_call_id` 回传结果。含图像标记的 JSON 数组文本请用显式文本块传入 |
| 输出 | `max_completion_tokens` 和 `max_tokens` 二选一，最小值 16。仅支持 `n: 1` 和 `store: false`。可省略这些选项 |
| 格式与推理 | `response_format` 支持 `text` 或带名称和 schema 的 `json_schema`。`reasoning_effort` 支持 `none`、`minimal`、`low`、`medium`、`high`、`xhigh`，具体能力取决于模型 |
| 服务等级 | `service_tier` 支持 `default` 和已配置优先价格的 `priority` |

暂不接受图像、音频、`temperature`、`top_p`、`stop` 等参数。请求包含不支持的字段时返回
HTTP 400。使用 `input` 或 `previous_response_id` 的客户端请继续调用 `/v1/responses`。

本地验收使用 CPA v8.1.39 和模拟 Codex 上游。官方 Python 和 Node SDK 通过
`gpt-6-astra` 验证了普通与流式响应。PostgreSQL 集成测试以 `gpt-5.4-mini` 的价格
核对了与 Responses 等量请求的扣费。实际可用模型以当前授权账号和模型目录为准。

### Images 图片生成与编辑

使用相同的网关地址和 Bearer Key。`GATEWAY_URL` 不含末尾的 `/v1`。
先通过 `GET /v1/models` 核对账号和 Key 可见的图片模型。当前内置目录包括
`gpt-image-1.5`、`gpt-image-2`、`gpt-image-2.5`、`gpt-image-2.6`，以及 2.5 和 2.6 的
`-flare`、`-sunburst` 变体。省略 `model` 时网关填入 `gpt-image-2`。
模型路由生效后，用户权限、Key 白名单和计费范围均按实际目标模型校验。

**文生图**使用 JSON。下面的命令会保存完整响应，并用 jq 和 GNU base64 提取第一张图片。

```sh
curl --fail-with-body "$GATEWAY_URL/v1/images/generations" \
  -H "Authorization: Bearer $GATEWAY_API_KEY" \
  -H "Content-Type: application/json" \
  --data '{"model":"gpt-image-2","prompt":"水彩画，一叶小舟驶过青山","size":"1024x1024","output_format":"png"}' \
  -o generation.json
jq -er '.data[0].b64_json' generation.json | base64 --decode > original.png
```

**图片编辑**可上传原图。上传多张时重复使用 `image[]`，局部编辑可另加 `-F 'mask=@mask.png'`。
由 curl 自动生成 multipart 边界。

```sh
curl --fail-with-body "$GATEWAY_URL/v1/images/edits" \
  -H "Authorization: Bearer $GATEWAY_API_KEY" \
  -F 'model=gpt-image-2' -F 'image=@original.png' \
  -F 'prompt=保留小舟和青山，改成下雪的冬天' -o edit.json
```

编辑接口也接受 JSON，传入 `prompt`、`images` 数组（每项包含 `image_url`，可用图片数据 URL）和可选的
`mask.image_url`。网关不代为下载图片，不支持按 `file_id` 引用其他账号的文件。请求正文整体上限为 64 MiB，
不支持查询参数或 `service_tier`。两条接口均可设置 `stream` 为 `true`，在支持流式的上游读取
`image_generation.completed` 或 `image_edit.completed` 事件。普通 JSON 响应和单个 SSE 事件分别限制为 64 MiB。

两条接口默认每次成功请求 0.05 美元，即使请求中包含多张图片也只计一次。
在「使用明细」查看 `images.generations` 和 `images.edits`。只有预览、流中断、错误或无有效图片的响应不会产生图片费。
若上游超时，先用网关请求 ID 核对状态，再决定是否重新提交，避免上游重复出图。已知 Free 或禁用生图的
Codex OAuth 凭据不能用于独立 Images 接口。供应商需要[明确开启对应功能](model-suppliers.md#images-图片生成与编辑)。

### Codex 独立联网搜索

支持独立搜索的 Codex 客户端可继续使用已配置的 `/v1` 基址和 API Key。直接调用时，
将 `GATEWAY_URL` 设为网关地址（不含 `/v1`），用 `GET /v1/models` 返回的可用 Codex 模型替换示例中的模型。

```sh
curl --fail-with-body "$GATEWAY_URL/v1/alpha/search" \
  -H "Authorization: Bearer $GATEWAY_API_KEY" \
  -H "Content-Type: application/json" \
  --data '{"id":"search-session-1","model":"gpt-6-astra","commands":{"search_query":[{"q":"Go release notes"}]}}'
```

请求体上限为 16 MiB，须包含唯一的顶层 `model`。支持指向 Codex 模型的用户路由。
搜索使用非流式 JSON，请勿设置 `stream: true` 或 `service_tier`。响应包含文本 `output`，
也可能包含 `encrypted_output` 和结构化的 `results`。网关按 Key 隔离会话，同时提供
`Session-Id` 和 `Session_id` 时优先使用带连字符的值。启用 [API Key 供应商](model-suppliers.md#codex-联网搜索)
后，获授权的供应商可接收搜索正文，网关不会向它转发客户端的会话头或 API Key。

一次成功的 HTTP 请求按一次搜索收费，默认免费，仍占用请求配额。单次请求可包含多个查询。
如返回 `503 upstream_search_protocol_unavailable`，请管理员核对网关和 CPA 插件版本。

## Codex 桌面端

Codex 桌面端与 Codex CLI 共用用户配置目录（Windows 为 `%USERPROFILE%\.codex`，
macOS / Linux 为 `~/.codex`，设置 `CODEX_HOME` 时使用该目录）。先安装 Codex CLI 并
执行上节的配置命令，再完全退出并重新打开桌面端。配置器需要调用 Codex CLI 校验配置并
保存凭据，因此只用桌面端也要先安装 CLI。

- Windows：从 Microsoft Store 安装，或在 CMD 运行
  `winget install --id 9PLM9XGG6VKS -s msstore`。管理员已在 Windows 桌面端验证改写
  `config.toml` 的接入方式。若在桌面端设置中把 agent 切换为 WSL，它读取 WSL 内的
  Linux 用户目录，需要在 WSL 中安装 CLI 并执行配置命令。
- macOS：从 [官方页面](https://developers.openai.com/codex/app) 下载。
- Linux：官方桌面端为预览版，支持 Ubuntu / Debian、Fedora 和 Arch，安装方式见
  [官方说明](https://developers.openai.com/codex/linux/linux-app)。

macOS 和 Linux 桌面端读取同一配置文件，但本站尚未在这两个平台验证。

## Codex IDE 扩展

在 VS Code 扩展视图搜索 OpenAI 发布的 “Codex” 扩展并安装，参见
[官方 IDE 说明](https://developers.openai.com/codex/ide)。扩展与 CLI 共用配置目录：
执行 Codex CLI 配置命令后运行 `Developer: Reload Window`。VS Code 通过 WSL 远程连接
时，扩展读取 WSL 内的配置目录，需在 WSL 中执行配置命令。

## Claude Code

安装命令按系统区分：Windows CMD 使用
`curl -fsSL https://claude.ai/install.cmd -o install.cmd && install.cmd && del install.cmd`，
macOS / Linux 使用 `curl -fsSL https://claude.ai/install.sh | bash`。配置器写入的内容、
冲突检查和模型选择见 [Claude Code 接入与账号管理](claude-code.md#用户配置)。

## Claude 桌面端（CC Switch）

页面推荐开源桌面工具 CC Switch，只链接其官网 <https://ccswitch.io>，并提示官方渠道
仅为该网站和 GitHub 仓库 `farion1231/cc-switch`。用户按官网说明自行配置，需要填写：

- 请求地址：当前 Gateway 站点 origin，不加 `/v1`；
- API Key：本站签发的 Gateway Key；
- 模型：中转站目录中已授权的 `claude-*` 精确模型 ID。

CC Switch 不由本站或 Anthropic 提供，Key 由它保存在本机。它和配置命令都会修改 Claude
用户配置，应选择其中一种方式管理，避免互相覆盖。本站没有验证 CC Switch。

## Claude Code IDE 扩展

在 VS Code 安装 Anthropic 发布的 “Claude Code” 扩展（`anthropic.claude-code`），参见
[官方 VS Code 说明](https://code.claude.com/docs/en/vs-code)。扩展与 CLI 共用用户级
`settings.json`，执行 Claude Code 配置命令即可写入 Gateway 地址、Key 和模型；只用
扩展时无需安装 CLI，但仍需 Node.js 运行配置命令。随后在 VS Code 设置中勾选
“Claude Code: Disable Login Prompt”（`claudeCode.disableLoginPrompt`），让扩展跳过
Claude 账号登录。不要把 Gateway Key 写入 VS Code 设置。

## agy CLI

Google Antigravity 标签页只提供 agy CLI。按管理员决定，页面不提供 Antigravity 桌面端
或 IDE 的配置方式。

按 [agy 官方安装说明](https://antigravity.google/docs/cli/install/) 选择系统对应命令。
Windows 使用 CMD：

```bat
curl -fsSL https://antigravity.google/cli/install.cmd -o install.cmd && install.cmd && del install.cmd
```

macOS / Linux：

```sh
curl -fsSL https://antigravity.google/cli/install.sh | bash
```

AGY 1.2.14 实测选择 `gemini-3.8-flash-high` 时，主请求仍发送
`gemini-3.8-flash`，标题请求发送 `gemini-3.1-flash-lite-preview`。Gateway 在原生
Gemini 入口将这两个请求分别解析为 `gemini-3.8-flash-high` 和
`gemini-3.1-flash-lite`，再检查各自的权限、额度并计费。Flash 别名仅接受 High
默认推理参数（预算省略或 `-1`，推理级别省略或 `HIGH`）；Medium 旧模型保持不可用，
其他自定义推理参数必须使用精确原生 ID。标题请求也需要 Lite 模型权限。

其他客户端可使用下表中的模型别名。旧 AGY 的 `gemini-3.1-pro-preview-customtools` 仍不可用。
配置器仅配置 Gateway 地址和 Key，不会伪造工具签名。旧 CLI 会话请新建。

配置器保留用户级 `~/.gemini/antigravity-cli/settings.json` 的其他字段并合并
`{"modelProvider":"gemini"}`，保存 `GOOGLE_GEMINI_BASE_URL=https://ai.xxx.xx`（不加 `/v1`）
和 `GEMINI_API_KEY`。Windows 使用当前用户环境变量；macOS / Linux 使用 0600 凭据文件，
并幂等更新 Bash / Zsh 加载配置。修改前备份；重开整个终端后生效。

## Gemini API

Gateway 可按账号配置将请求交给 Antigravity OAuth 账号或 Gemini API Key 供应商。支持
`POST /v1/responses`、`POST /v1beta/models/{model}:generateContent` 及
`POST /v1beta/models/{model}:streamGenerateContent?alt=sse`。使用 Gateway Key；原生 Gemini
可以用 `X-Goog-Api-Key` 或 Bearer，不能同时提供两种凭据，也不接受 URL 中的 Key。

先查询 `GET /v1/models`，确认当前 Key 有权使用的正式模型 ID。原生 Gemini 和 OpenAI Responses
请求也接受下列别名。Responses 请求优先匹配用户配置的模型路由，未命中时再解析别名。
权限、额度、倍率和计费均按最终的正式 ID 判断。设置 API Key 白名单时请填正式 ID。

| 请求别名 | 正式模型 ID |
| --- | --- |
| `gemini-3-flash-preview` | `gemini-3-flash` |
| `gemini-3.1-flash-lite-preview` | `gemini-3.1-flash-lite` |
| `gemini-3.1-pro`、`gemini-3.1-pro-preview` | `gemini-3.1-pro-low` |
| `gemini-3.6-flash` | `gemini-3.6-flash-high` |
| `gemini-3.8-flash` | `gemini-3.8-flash-high` |
| `gemini-4-hydrogen` | `gemini-4-hydrogen-xhigh` |
| `gemini-4-neon` | `gemini-4-neon-xhigh` |

`gemini-4-carbon` 与 `gemini-4-carbon-high` 是独立模型，`gemini-4-argon` 与 `gemini-4-argon-high`
也分别授权。无后缀的 Carbon 仅由明确支持该型号的 API Key 供应商提供。
原生 `gemini-3.8-flash` 的推理参数限制见 [agy CLI](#agy-cli)。如需 Tiered，请指定
`gemini-3.8-flash-tiered`。Hydrogen 和 Neon 可在原生请求中指定 `thinkingLevel: "XHIGH"`。
Gemini 的 Responses 请求可省略 `service_tier`，也可用 `auto` 或 `default`，均按 [Standard 费率](cpa-native-models.md#antigravity-目录与价格)结算。

原生请求示例：

```http
POST /v1beta/models/gemini-3.8-flash-high:generateContent
Content-Type: application/json
Authorization: Bearer <Gateway Key>

{"contents":[{"role":"user","parts":[{"text":"Reply with OK"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}
```

Responses 示例：

```json
{"model":"gemini-3.8-flash-high","input":"Reply with OK","reasoning":{"effort":"low"},"store":false}
```

支持文本、流式输出和客户端函数工具，请求上限 1 MiB。Argon-high 上游目录中的图片、音频、视频和
web search 能力不会绕过 Gateway 的现有请求校验。原生 Gemini 的 `functionCall`、`functionResponse` 和 `thoughtSignature`
必须完整保留；收到 `antigravity_new_session_required` 时新建会话。不要复用旧 CLI 工具历史，也不要填写
绕过验证的伪签名。Claude 请求使用 Messages API，不通过 Gemini 路径转发。

`gemini-3.7-flash-high` 等退役名称需从可用目录中选择替代模型。

Gemini 仅 Standard，按 Google API 家族价格进行本地等价计费，不代表 Antigravity 订阅账单。
完整价格、长上下文阈值、Sol 服务档位见 [CPA 原生模型与价格](cpa-native-models.md)。
