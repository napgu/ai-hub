# 网页版本管理

适用于已经用 [CI 镜像](ci-image-deployment.md) 部署的单台 `linux/amd64` 服务器。
Owner 打开控制台的「管理 → 版本管理」，点击「拉取 Git 提交」，选中目标后点击「一键升级」。
**网关会在数据库备份、隔离恢复演练和容器切换期间停服。** 请预留维护窗口，先在测试机测量备份和恢复耗时。
支持不停机备份的宿主机版本管理服务还提供「不停机升级」。旧版本在加密数据库备份和校验期间继续运行，
随后排空 Gateway 并切换应用容器。容器切换可能短暂中断请求，此模式跳过隔离恢复演练。
安装前控制台会提示运维服务不可用，现有手动部署流程仍可使用。

## 首次接入

1. 按[运维手册](operations.md)准备 Git、Docker Compose v2、jq、OpenSSL、age 和 flock。
   使用系统 Python 3.10+ 和支持 `LoadCredential`、`%d` 的 systemd。示例使用部署用户
   `deploy`、项目目录 `/srv/codex-gateway`、仓库 `wsw12321/ai-hub`，Docker 通过本机
   `/var/run/docker.sock` 提供服务。部署用户需要拥有检出目录，可写 `.git`、`.env`
   和备份目录，并能读取部署密钥。项目目录只允许可信运维人员写入。
2. 先按原流程部署含面板的已审核版本，重建 Gateway 以挂载新增的独立套接字目录。
   三个应用容器应处于健康状态。Git 工作区须干净，`.env` 中 `GATEWAY_IMAGE_TAG`、
   `GATEWAY_VERSION`、`GATEWAY_REVISION` 三个字段均使用当前 HEAD 的完整小写 SHA，
   每行一个 `KEY=value`，不要引号、空格或行尾注释。主机需预先具备当前基础设施镜像、所需密钥和
   可用的加密备份与恢复演练环境。请先按[备份规程](operations.md#8-加密备份和恢复演练)完成一次测试。
3. Git 的 `origin` 使用 GitHub HTTPS 或 SSH 默认地址。私库为部署用户单独配置只读 Git 凭据，
   SSH 需预先核验主机密钥，服务不使用交互式终端或转发的 SSH agent。私有 GHCR 包还需为该用户配置
   拉取权限。将 GitHub 细粒度令牌限定在目标仓库，仅授予 Actions 只读权限，用于下载发布清单。
   把令牌单独保存到下方的 root 专用文件，不要写入命令行、仓库或 Gateway 环境。

在项目根目录执行以下安装步骤。已有令牌文件时直接用 `sudoedit` 检查，避免覆盖。

```sh
sudo install -d -m 0700 /etc/codex-gateway-versions
sudo touch /etc/codex-gateway-versions/github-token
sudo chmod 0600 /etc/codex-gateway-versions/github-token
sudoedit /etc/codex-gateway-versions/github-token

sudo install -d -m 0755 /usr/local/libexec/codex-gateway-versions
sudo install -m 0644 deploy/version-manager/*.py /usr/local/libexec/codex-gateway-versions/
sudo install -m 0644 deploy/version-manager/codex-gateway-versions.socket \
    deploy/version-manager/codex-gateway-versions.service /etc/systemd/system/
```

若部署用户、路径或仓库不同，在启动前调整已安装 service 的 `User`、`WorkingDirectory`、
`ReadWritePaths` 和 `VERSION_REPOSITORY`。令牌通过 systemd 凭据传给宿主机进程。

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now codex-gateway-versions.socket
sudo systemctl status codex-gateway-versions.socket
```

Owner 刷新面板，核对当前版本和容器，再依次测试拉取提交、拉取镜像、立即备份和恢复演练。
服务由首次访问自动启动。**网页升级不会更新宿主机的版本管理服务。** 已接入的服务器要启用旧备份删除和分页，
以及「不停机升级」，请在没有运维任务运行的维护窗口，从已审核的新版本项目根目录执行以下命令。

```sh
sudo install -m 0644 deploy/version-manager/*.py /usr/local/libexec/codex-gateway-versions/
sudo systemctl daemon-reload
sudo systemctl restart codex-gateway-versions.service
sudo systemctl status codex-gateway-versions.service
```

更新 Gateway 和宿主机服务后刷新页面，确认最近一次完整备份已受保护，且「不停机升级」按钮可用。
仅更新 Gateway 时，旧宿主机服务仍支持查看任务、备份和恢复演练，列表最多显示最近 30 组，
无法从网页删除备份，且不支持在线升级。面板会在宿主机服务报告支持能力后才开放该按钮。

## 操作范围

| 操作 | 行为 |
| --- | --- |
| 拉取 Git 提交 | 更新 origin/main，显示最近 50 条主线提交。不会自动合并到部署分支。 |
| 切换提交 | 在私有状态目录的独立 Git 工作区检出所选提交。线上目录和容器保持原状。 |
| 拉取镜像 | 自动查找该提交 main 分支的成功 CI 发布，校验清单压缩包、仓库、提交、平台、镜像摘要以及新版清单中的源码树。按 digest 下载三个镜像，逐个显示进度，不改线上标签。 |
| 一键升级 | 自动拉取和检出、验证发布与迁移、保留原镜像、切换部署目录至目标提交的 detached HEAD、原子更新三个版本字段，检查 Compose、密钥和价格配置。排空网关后加密备份并做恢复演练。依次启动账号出口、CPA、Gateway，检查容器健康、实际镜像 ID 与数据库迁移记录。 |
| 不停机升级 | 使用所选完整版本，执行相同的发布、配置和迁移预检。旧容器在加密备份与校验期间保持运行，成功后排空 Gateway，跳过恢复演练，依次更新账号出口、CPA、Gateway 并检查容器健康、实际镜像 ID 与数据库迁移记录。备份失败时旧服务继续运行，容器切换期间可能短暂中断请求。 |
| 单独升级 | 仅当另外两个应用的镜像 ID 和运行配置均与目标一致时可用。仍需停网关、备份、演练和重新启动网关。其他情况下使用整组升级。 |
| 重启 | 仅允许重启 gateway、codex-compat 或 account-egress，等待健康检查，可能中断请求。 |
| 立即备份、恢复演练 | 列出默认 `backups` 目录的完整加密备份，每页 30 组。演练在断网临时 PostgreSQL 容器和临时卷内完成。 |
| 删除旧备份 | Owner 确认文件名后，永久删除所选的 `.dump.age` 文件和对应的 `.sha256` 文件。始终保留最新一组完整备份。 |
| 回退到上一版 | 用之前成功部署时保留的 Git 提交、本地镜像 ID 和版本配置执行同样的升级检查。无需重新下载清单。数据库不兼容时禁止回退。 |

发布来源仅接受指定仓库的 main 分支 `ci.yml` 运行，必须来自 push 或手动运行。
经校验的清单缓存在宿主机。未缓存的旧清单过期后，需要重新发布或按手册处理。
不支持从网页部署引入面板前的版本。基础设施服务、Caddyfile 及出口挂载配置发生变更时按手册升级。
更新会自动沿用 `.env` 中启用的 OIDC、出口和供应商配置。需要新增密钥、人工数据转换或其他特殊准备的版本，
先看该版本的升级说明。成功后还应检查真实 OAuth 和业务请求。

## 安全与故障恢复

- 备份按文件名中的 UTC 时间从新到旧排列。目录中的加密文件和校验文件必须成对且格式有效。
  每次删除时，宿主机与备份脚本共用 `backups/.backup.lock`，重新查找最新完整备份并计算其 SHA-256。
  若最新备份校验失败，删除任务将停止，请先检查备份或重新备份。删除期间不要手动移动、修改文件或运行其他清理脚本。
  删除只影响本机备份目录，不修改运行中的数据库或异地副本。删除后请核对任务记录。
- 控制台仅 Owner 可读写，提交任务需同源请求。建议 Owner 开启[敏感操作二次验证](profile.md#敏感操作二次验证)，
  开启后，提交任务要求当前会话在五分钟内验证过身份。网关仅挂载专用套接字目录，
  宿主机按 UID 10001 限制访问。不要把该 UID 分给不可信本机用户。运维服务可以调用 Docker，
  拥有等同主机管理员的权限。受信任的 Gateway、部署用户、main 分支和 CI 发布流程均属于部署信任边界。
  保护 main，并严格审核部署脚本和 Compose 变更。
- 同时只执行一个任务。不要在任务中手工切换 Git、修改配置、清理镜像或重启运维服务。网页断开后
  任务会继续，恢复连接后核对任务记录，避免重复提交。最近 20 条任务及每条最多 40 行进度保存在
  `/var/lib/codex-gateway-versions/jobs.json`，记录用户 ID、时间、目标、阶段和结果。
- 加密备份不包含 OAuth 卷和主机密钥。继续执行原有的备份保留、密钥保护和异地保存计划。
  预留足够空间容纳镜像、加密备份及临时恢复卷。定期检查过期镜像和本地缓存，保留当前和上一个可恢复版本。
- 失败时先看任务记录。若尚未触发新的单向迁移，服务会尝试恢复原提交、版本字段和本地镜像，重新核对数据库后启动应用。
  如果 Gateway 可能已经执行新迁移，或自动恢复失败，需在宿主机处理。面板不会自动还原生产库。
- 网关离线时，检查 `sudo systemctl status codex-gateway-versions.service`、上述任务文件、
  `./scripts/compose.sh --auto-oidc ps -a` 和 `git rev-parse HEAD`。中断时保留的
  `/var/lib/codex-gateway-versions/pending.json` 记录目标和原版本的镜像 ID、标签及提交。
  该文件存在期间禁止再次部署和重启。按[升级和回滚规程](operations.md#10-升级和回滚)
  核对实际数据库迁移和备份，优先修复与当前数据库兼容的版本。涉及恢复生产库时先停写、保护新增账务，
  单独审核数据恢复方案。确认工作区、版本字段、镜像、健康检查和真实请求均正常后，由主机管理员将
  `pending.json` 移到受保护的事故记录目录，再恢复网页操作。
