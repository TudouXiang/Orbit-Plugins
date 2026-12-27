# Orbit 插件源码包

Orbit 的插件、Mihomo 控制台适配层和自托管部署脚本。本仓库保存可审阅的插件源码，Go 编译由 [Orbit 主程序](https://github.com/TudouXiang/Orbit) 完成。它不是单独运行的服务器，也不包含安装包。智能分流的完整内核、网关和两端客户端由 [SmartClash](https://github.com/TudouXiang/SmartClash) 仓库维护。

## 仓库内容

| 路径 | 用途 |
| --- | --- |
| **overlay/plugin_*.go、mihomo*.go、tools_runtime*.go** | 插件注册、检查与动作适配器、本机托管程序和 Mihomo 运行时。Go 文件沿用宿主 package main，通过 Server、appPlugin、appType 等接口编译进 Orbit。 |
| **overlay/web/mihomo.*、tool-skin.*** | 原生 Mihomo 面板，以及已接入的本地工具界面使用的统一主题适配。 |
| **overlay/examples/ollama.json** | 可导入的 Ollama 检查清单样例。 |
| **overlay/deploy/healthchecks/**、**overlay/deploy/ollama/** | 随插件发布的部署参考和安装脚本，运行前按各自 README 核对环境。 |
| **overlay/tests/** | Orbit 宿主运行时的浏览器和集成测试。Go 测试直接引用宿主；安装脚本另有 Python 离线测试。 |

当前收录 File Browser、ntfy、Gatus、OliveTin、Syncthing、Beszel、Backrest、UpSnap、Healthchecks、SmokePing、Dozzle、AI 分析接口、Mihomo 和 SmartClash 接入等模块。启停、凭据、权限、定时任务和故障监测由 Orbit 统一管理；插件停用后可保留原连接，但不会自动结束第三方服务。详细的权限、账号和安全约束以 Orbit 的 [插件说明](https://github.com/TudouXiang/Orbit/blob/main/PLUGINS.md) 为准。

## 与 Orbit 一起构建

主程序通过固定版本的源码锁定文件同步到编译目录，不把外部仓库作为 Go 模块导入。通过 Orbit 提供的同步命令组合源码：

```powershell
git clone https://github.com/TudouXiang/Orbit.git
cd Orbit
python -B scripts/sync_sources.py --plugins D:/path/to/Orbit-Plugins --smartclash D:/path/to/SmartClash
go test -count=1 ./...
go build .
```

scripts/sync_sources.py 由 Orbit 仓库维护。默认读取远程锁定版本；本地指定路径时会复制插件和智能分流的对应源码与静态资源。不要在 overlay 内直接执行 go build .：它需要宿主控制器和核心模型，当前文件组合不构成完整 Go 模块。各部署脚本可以在其目录中按说明运行独立测试。

## 更新与校验

根目录的 sources.lock.json 标记首次拆分时的主机提交及文件摘要。这里的文件源自 Orbit 提交 6940fcd 的跟踪内容，不含运行配置、订阅、密钥、本机工具目录或二进制。

修改插件时先在独立分支核对接口依赖，再到 Orbit 的集成环境验证插件列表、服务权限、Mihomo 和 SmartClash 的共享状态。新增 Go 源文件放在 overlay 的对应相对路径；Orbit 更新共享内核后，可能需要同步更新宿主接口。涉及真实账号、权限变更、测速、Docker 安装和外部模型请求的测试须使用隔离环境或显式授权，不能把真实配置纳入提交。

MIT 许可沿用 Orbit 的仓库许可；本拆分新增的说明和锁定文件随同发布。上游部署资产的原有许可见对应文件与上游项目。
