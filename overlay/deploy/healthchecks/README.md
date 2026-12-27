# 在 RK3576 上运行 Healthchecks

这套可选配置适合监测另一台电脑上的 Orbit 是否仍在按时执行任务。把 Healthchecks 放在常开主机上，主力电脑断网或关机后才有独立的观察点。开发板本身断电时，这个实例也无法发出告警。

## 运行条件

- 使用运行 64 位 Linux 的 RK3576 或其他常开主机，安装 Docker Engine 28 或更新版本和 Docker Compose。请使用默认桥接网络。Docker 官方说明[旧版本的本机端口发布限制](https://docs.docker.com/engine/network/port-publishing/)。
- 只将容器的 HTTP 端口发布到宿主机 `127.0.0.1:18083`。确认该端口空闲，避免开启 Docker 直接路由或另行配置公网入口。
- [官方 v5.1 镜像清单](https://hub.docker.com/v2/repositories/healthchecks/healthchecks/tags/v5.1) 含 `linux/arm64`、`linux/amd64` 和 `linux/arm/v7`。Compose 固定版本与多架构清单摘要，由 Docker 选择与主机匹配的架构。已核对清单并完成离线测试，尚未在目标开发板运行镜像。

## 首次启动

将完整的 `healthchecks` 目录放在开发板上，确保两个挂载的 Python 源文件可读，在该目录运行以下命令。首次启动需要访问 Docker Hub。

```sh
docker compose config --quiet
docker compose up -d --wait
docker compose ps
curl --fail --silent --show-error http://127.0.0.1:18083/health
```

`/health` 应返回 `OK`。官方镜像会自动执行数据库迁移及启动告警进程。首次启动在持久卷内生成签名密钥，不将密钥写入命令行或 Compose 环境变量。详细行为见[官方 Docker 配置](https://github.com/healthchecks/healthchecks/tree/v5.1/docker)。

在**私密的交互终端**中创建初始管理员。邮件地址会在终端回显，建议使用专用别名。密码由程序交互式读取。不要把密码或邮箱写入命令参数、配置文件、聊天记录和截图。

```sh
docker compose exec web /opt/healthchecks/manage.py createsuperuser
```

默认关闭公开注册、调试、Shell 集成和 Gunicorn 访问日志，不保留心跳请求正文。未配置 SMTP，请使用刚创建的账号密码登录。故障和恢复提醒需要另行配置并测试，不能依赖默认的邮件通道。

仅在本机使用时，直接打开 `http://127.0.0.1:18083`。开发板没有桌面时，可从电脑建立 SSH 隧道，再打开同一地址。

```sh
ssh -N -L 127.0.0.1:18083:127.0.0.1:18083 用户名@开发板地址
```

## 使用 Orbit 的 Tailscale 仅本人入口

1. 在**开发板**运行 Orbit，启用并登录 Tailscale，确认此节点属于你的个人账号。先用 `tailscale serve status` 检查远程端口是否空闲。不要覆盖已有规则。
2. 在开发板的 Orbit「我的服务」中添加 Healthchecks，协议选 HTTP，本机端口填 `18083`，远程端口可用 `18083` 或其他空闲端口。打开共享，并勾选「仅本机所属的 Tailscale 账号可访问」。使用长期共享时，保持开发板上的 Orbit 运行。不要启用 Funnel。
3. 将共享返回的实际 HTTPS 地址写入本目录的 `.env`，保留非默认端口，去掉末尾斜杠、路径和参数。下面是虚构示例。不要将心跳地址、API 密钥或账号密码填入该文件。

   ```dotenv
   HC_SITE_ROOT=https://board.example.ts.net:18083
   ```

4. 在此目录重新运行 `docker compose up -d --wait`。用同一账号连接 Tailscale 后打开 HTTPS 地址，重新登录，新增一个测试检查。浏览器管理需使用 HTTPS。仅本人模式中，Orbit 核对来源和登录身份后会把请求来源改写为本机地址，`local_settings.py` 只额外信任这一条准确的本机来源，并保持 Django 的 CSRF 检查。不要用普通 TCP 转发替代该入口。
5. 如需退回本机模式，先在 Orbit 关闭该共享，移除 `.env` 中的 `HC_SITE_ROOT`，重新执行 `docker compose up -d --wait`。已分发给其他主机的心跳地址也要同步更新。

## 从主力电脑接入

- 在 Healthchecks 的项目设置生成**只读 API 密钥**。在主力电脑的 Orbit 中启用 Healthchecks 插件，接入工具地址填写上面的 HTTPS 根地址。不要追加 `/api/v3/checks/`。填入只读密钥并检查，应该能看到该项目中的检查数量。[官方 API 权限说明](https://healthchecks.io/docs/api/)
- 从 Healthchecks 的单项检查详情复制形如 `https://board.example.ts.net:18083/ping/<UUID>` 的完整地址。在主力电脑的 Orbit「自动化」中添加 Healthchecks 心跳任务，粘贴该地址。使用 UUID 地址，避免填成项目密钥或检查页面的链接。将它视作密钥，不要放在任务名、截图或命令行中。
- 例如在 Orbit 中每 5 分钟上报一次，在 Healthchecks 中也设为 5 分钟周期并给出 5 分钟宽限期。先手动执行一次，到 Healthchecks 确认收到心跳，再开启定时执行。为通知测试另建一项检查，暂停测试心跳并等到超时，验证告警和恢复。主力电脑计划休眠时请相应暂停检查，避免意外提醒。
- Orbit 的心跳证明该任务按时执行，其他备份或脚本是否成功仍应分别核实。更多任务说明见 [Orbit 自动化](https://github.com/TudouXiang/Orbit/blob/main/docs/jobs.md)。

## 维护

`docker compose stop` 停止服务，`docker compose start` 重新启动。命名卷 `data` 中的 `hc.sqlite` 和 `secret-key` 必须一起备份和恢复。备份时先停机或使用一致性快照，并妥善保护备份。不要删除数据卷。发现已有数据库但缺少签名密钥时，引导程序会拒绝启动，请恢复原始密钥。升级镜像前备份卷并核对官方迁移说明。

在拥有 Docker Compose 与 Python 3 的电脑上可离线检查此目录，无需启动容器。测试使用临时目录，验证密钥可重复使用、异常配置被拒绝，以及本机与 HTTPS 模式的端口和配置。

```sh
docker compose config --quiet
python3 -B -m unittest -v test_deployment.py
```
