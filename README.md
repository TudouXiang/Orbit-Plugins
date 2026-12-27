# Orbit Plugins

在 [Orbit](https://github.com/TudouXiang/Orbit) 工作台里查看服务状态、运行常用动作，管理本机工具的启停。

[开始使用](#开始使用) · [插件目录](#插件目录) · [添加自己的工具](#添加自己的工具) · [开发与测试](#开发与测试) · [更新版本](#更新版本)

![Orbit 工作台的插件管理页面，使用演示数据](docs/images/plugins.png)

*松林主题下的插件管理页。图中实例和运行状态为演示数据。*

## 开始使用

安装 Orbit 后打开 **工作台 → 插件管理**。内置插件随 Orbit 编译发布，无需单独下载本仓库。第三方服务和可执行程序需另行准备。

- **已有服务** · 点插件名称，选择「接入已有服务」，填写地址和所需凭据，点「保存并检查」。Tailscale、Mihomo 和 SmartClash 从「打开控制台」进入。
- **本机托管** · 安装工具后点「检测」，选择「添加到本机」，核对端口并登记。新实例初始为停止状态。启动后可查看日志、接入接口或设置「随 Orbit 启动」。Tailscale 共享需单独开启。
- **账号与外观** · 在「设置 → 插件设置」管理连接和凭据。停止托管实例后，可修改 File Browser 和 ntfy 的[账号与权限](https://github.com/TudouXiang/Orbit/blob/main/docs/plugin-accounts.md)。从 Orbit 打开的本机 HTTP 工具可按插件选择是否跟随 Orbit 外观。

**停用插件会保留连接，暂停相关检查和动作。** 要结束正在运行的外部程序，请到「我的服务」找到对应端口。只有已关联启停方式的实例才能在这里停止。

## Tailscale 控制台

在「工作台 → Tailscale」或「Tailscale → 管理网络」查看本机连接、复制地址、切换出口节点和管理局域网访问。选择「不使用出口节点」可恢复原来的上网路径。通过 Tailscale 远程管理时，面板会阻止断开本机连接或开启入站屏蔽。[配置和权限](https://github.com/TudouXiang/Orbit/blob/main/docs/tailscale.md)

<details>
<summary>查看出口节点、网络设置与同网设备（演示数据）</summary>

![Tailscale 控制台，展示当前出口、离线节点、局域网访问、直连和中继状态](docs/images/tailnet.png)

</details>

## 插件目录

| 用途 | 在 Orbit 里能做什么 |
| --- | --- |
| 设备互联 | Tailscale 查看同网设备、管理连接和出口、设置 DNS 和子网路由。原有端口共享可独立使用。 |
| 代理与分流 | [Mihomo](https://github.com/TudouXiang/Orbit/blob/main/docs/mihomo.md) 连接已运行的内核，切换节点、查看流量、调整运行参数。[SmartClash](https://github.com/TudouXiang/Orbit/blob/main/docs/smartclash.md) 跨订阅分组，按优先级和延迟回退，可与同机同一数据目录的独立客户端共享状态。 |
| 主机与服务 | Gatus 汇总服务检查结果，Beszel 查看主机在线情况，Healthchecks 读取任务心跳，VictoriaLogs 统计最近 15 分钟的错误日志。 |
| 网络质量 | AdGuard Home 查看 DNS 防护状态，Speedtest Tracker 读取最近一次测速，SmokePing 打开历史图表，LibreSpeed 打开手动测速页。 |
| 消息与变更 | ntfy 向指定主题推送消息，Diun 通过 ntfy 统计近 24 小时的主题消息，changedetection.io 汇总页面监控状态。 |
| 动作与自动化 | OliveTin 执行预设的无参数动作，Node-RED 触发已有 HTTP 流程，UpSnap 唤醒已登记设备，Backrest 运行已有备份计划。 |
| 文件与收藏 | File Browser 打开文件库，Syncthing 查看运行时间与内存，Readeck 收藏网址，Vaultwarden 仅检查存活状态，不读取密码库。 |
| 开发与设备 | Forgejo 查看版本并进入代码仓库，Dozzle 检查日志服务并打开控制台。Dockge、IT-Tools、PairDrop、Sunshine 和自定义网页提供入口检查与跳转。 |
| AI 分析接口 | 接入兼容 Chat Completions 的服务，供 Orbit 故障诊断使用。本地可选 Ollama，模型需自行准备。 |

[本机托管模板](https://github.com/TudouXiang/Orbit/blob/main/docs/tools-runtime.md) 覆盖 ntfy、Gatus、OliveTin、Backrest、Syncthing、Beszel Hub、File Browser 和 Ollama。其他工具的接口、凭据和操作范围见[工具集成说明](https://github.com/TudouXiang/Orbit/blob/main/docs/integrations.md)。

## 添加自己的工具

只需要跳转和 HTTP 检查时，直接新建网页插件。要从 JSON 响应读取状态，可在「插件管理 → 导入」选择[清单文件](overlay/examples/ollama.json)，或点「填入 Ollama 示例」。预览并安装后，在「自定义」中接入 `http://127.0.0.1:11434`。此示例读取 `/api/tags` 并统计已安装模型，不会启动推理。

清单只能声明只读检查，不能携带账号、脚本或启动命令。升级时保留标识并提高版本号，可回退到上一版。删除自定义插件前先移除关联连接。内置插件可在界面停用。

## 开发与测试

[`overlay/`](overlay/) 的路径对应 Orbit 根目录。[插件源码](overlay/internal/orbit/) 与宿主共用 `package orbit`，需在 Orbit 中构建。分流内核、网关及独立 Web 和桌面客户端由 [SmartClash](https://github.com/TudouXiang/SmartClash) 维护。

- **新增** · 在 `overlay/internal/orbit/plugin_<id>.go` 中用 `init()` 调用 `registerPlugin`，分配稳定且唯一的 ID。只读检查参考 [Gatus](overlay/internal/orbit/plugin_gatus.go)，发送动作参考 [ntfy](overlay/internal/orbit/plugin_ntfy.go)。需要托管时再声明 [`toolSpec`](overlay/internal/orbit/tools_runtime.go)。
- **修改** · Mihomo 的控制器和界面位于 `overlay/internal/orbit/mihomo*.go` 与 `overlay/web/mihomo.*`，本机网页主题适配位于 `overlay/web/tool-skin.*`。宿主接口见 [Orbit 插件说明](https://github.com/TudouXiang/Orbit/blob/main/docs/plugins.md)。
- **移除** · 先检查宿主调用、关联任务和测试，再移除注册与专用文件。保留原 ID 的用途，避免旧连接指向其他工具。

准备 Git、Python 3.9 或更高版本和 [Orbit 指定的 Go 版本](https://github.com/TudouXiang/Orbit/blob/main/go.mod)。在 Orbit 根目录验证当前锁定版本。

```sh
python -B scripts/sync_sources.py
go test -count=1 ./...
go vet ./...
go build .
```

已安装 Python Playwright 和 Chrome 时，可在 Windows 运行 `python -B tests/plugins.py --exe ./Orbit.exe` 检查插件列表、窄屏布局、开关与清单操作。更多用例见 [集成测试](overlay/tests/)、[Healthchecks 部署](overlay/deploy/healthchecks/) 和 [Ollama 安装](overlay/deploy/ollama/)。涉及账号、真实推送、外部模型或服务启停时使用隔离环境，不提交运行配置、订阅、密钥或二进制文件。

## 更新版本

先在本仓库的开发分支提交改动。假设三个仓库位于同一父目录，在 Orbit 根目录执行以下命令。**`--update-lock` 会同时锁定两个源仓库的本地 HEAD**，请先确认 SmartClash 也在目标提交上。未提交的修改不会参与同步。

```sh
python -B scripts/sync_sources.py --update-lock --plugins ../Orbit-Plugins --smartclash ../SmartClash
git diff -- scripts/sources.lock.json .gitignore
python -B scripts/sync_sources.py --check --plugins ../Orbit-Plugins --smartclash ../SmartClash
go test -count=1 ./...
go vet ./...
```

首次升级目录结构时，脚本可自动迁移旧版根目录中未改动、同名且仅包名变化的插件 Go 文件。遇到其他冲突时，先保存改动、核对路径，移走冲突副本后重试。测试通过后先推送源仓库提交，再向 Orbit 提交锁文件、忽略规则和必要的宿主改动。同步生成的文件无需加入 Orbit。

本仓库的 [`sources.lock.json`](sources.lock.json) 仅记录首次从 Orbit `6940fcd` 拆分时的文件摘要。实际构建版本由 [Orbit 的锁文件](https://github.com/TudouXiang/Orbit/blob/main/scripts/sources.lock.json) 决定，详见[源码同步说明](https://github.com/TudouXiang/Orbit/blob/main/docs/sources.md)。
