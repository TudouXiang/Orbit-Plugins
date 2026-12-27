# 在 Orbit 中按需使用 Ollama

已有 Ollama 在运行时，可以直接接入本机地址。只有需要 Orbit 托管独立服务时才使用此安装器。脚本将主程序和运行库一起安装到 Orbit 配置目录下的 `tools/bin/ai`，不覆盖已有目录，不修改 PATH、注册表或系统服务，不启动服务器，也不下载任何模型。

## 安装

使用当前用户运行最新补丁版本的 Python 3.11 或更高版本。Linux 需要带 `tarfile.data_filter` 的 Python，并提供 `/usr/bin/zstd` 或 Python 3.14+ 的 `compression.zstd`。请为下载的压缩包和解压的运行库同时预留磁盘空间。

在项目的 `orbit` 目录中执行对应命令。

**Windows x64**

```powershell
python -B .\deploy\ollama\install.py
```

默认配置目录为 `%APPDATA%\Orbit`。使用 [Windows 官方独立包](https://docs.ollama.com/windows) 中的 `ollama.exe` 和同级 `lib/ollama`。不安装 Windows 桌面应用或额外 GPU 扩展包。

**Linux ARM64**

```sh
python3 -B ./deploy/ollama/install.py
```

默认配置目录为 `$XDG_CONFIG_HOME/Orbit` 或 `$HOME/.config/Orbit`。保留 [Linux ARM64 官方包](https://docs.ollama.com/linux) 内的 `bin/ollama` 和 `lib/ollama` 结构。在 RK3576 上使用此版本不保证可用 NPU 加速。

若 Orbit 使用自定义配置路径，可传入 `--orbit-dir` 指定 `services.json` 所在目录。在线安装默认只向 [Ollama 官方仓库](https://github.com/ollama/ollama/releases) 请求发行信息和对应平台的服务包。下载前核对固定下载路径和 [GitHub 资产摘要](https://docs.github.com/en/rest/releases/assets)，下载后校验 SHA-256。可用 `--version` 固定正式发行版。若公共 API 受限，可同时指定版本和独立核验过的 `--sha256`，或使用离线安装。

离线模式必须同时提供 `--archive` 和来自可信发布渠道的 `--sha256`。示例使用当前终端中已设置的文件路径及摘要变量，不会查询网络。

```powershell
python -B .\deploy\ollama\install.py --archive "$archive" --sha256 "$digest"
```

```sh
python3 -B ./deploy/ollama/install.py --archive "$archive" --sha256 "$digest"
```

如果 `tools/bin/ai` 已存在，即使为空，安装器也会退出。升级时请先停止由 Orbit 托管的旧实例，保留旧版本和数据备份，再按 [本机工具维护说明](https://github.com/TudouXiang/Orbit/blob/main/docs/tools-runtime.md) 使用独立目录登记新版。

## 连接到故障诊断

1. 在工作台重新检测「AI 分析接口」，确认可执行文件位置，使用空闲的本机端口登记托管服务，再到「我的服务」启动。默认监听 `127.0.0.1:11434`。已有实例可直接使用，避免同时启动第二份服务。
2. 使用 [Ollama CLI](https://docs.ollama.com/cli) 的 `ollama list` 查看模型。没有准备模型时，按需单独执行 `ollama pull qwen2.5:0.5b`，这一步会下载[示例模型](https://ollama.com/library/qwen2.5:0.5b)。独立安装不会把 Ollama 加进 PATH，Windows 请使用 `%APPDATA%\Orbit\tools\bin\ai\ollama.exe`，Linux 默认路径为 `~/.config/Orbit/tools/bin/ai/bin/ollama`。选择非默认端口时，将当前终端的 `OLLAMA_HOST` 指向相同的回环地址和端口。
3. 在「AI 分析接口」填写基础地址 `http://127.0.0.1:11434/v1`。模型名填写上一步实际列出的名称和标签。本地默认服务通常无需令牌。保存检查只验证 [兼容接口](https://docs.ollama.com/api/openai-compatibility) 的模型列表，在故障详情中预览待分析内容并确认后，才会向该地址提交分析请求。

## 不联网验证

进入 `deploy/ollama` 目录，运行 `python -B -m unittest -v test_install`。测试在临时目录生成仅含文件头的模拟包，检查官方元数据、摘要、架构、依赖目录、路径边界以及已安装目录保护。Linux 测试用未压缩 tar 模拟解压后的流，未验证实际 ARM64 运行库和模型推理。
