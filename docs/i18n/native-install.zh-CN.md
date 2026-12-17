# 安装原生预览版

使用 alpha.2 候选包时，请查看[升级与验收指南](upgrade-alpha.2.zh-CN.md)。

本页介绍已发布的 **v0.1.0-alpha.1**。服务与 CLI 可直接在 Linux 或 macOS 运行，无需 Go、Node.js 或 Python。可选 Demo 需要 Python 3.9+。

## 选择平台下载

打开[发行下载页](https://github.com/alibaba/open-guardrail/releases/tag/v0.1.0-alpha.1)，选择对应 macOS / Linux 和 amd64 / arm64 的原生归档，以及同一版本的 `SHA256SUMS`。按[归档校验说明](../releases.md#check-and-try-a-downloaded-archive)核对后，解压到空目录。

请按 [alpha.1 CLI 指南](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/cmd/guardrailctl/README.md)操作。此版本使用 `scene apply` 和 `run submit`。
[主干教程](run-walkthrough.zh-CN.md)中的 `scene create` 和 `run submission create` 需要配套的新版二进制。

v0.1.0-alpha.1 缺少完整插件。使用命令或 MCP 护栏时，请在 [GitHub Releases](https://github.com/alibaba/open-guardrail/releases)
选择明确包含 Hook、Pack 和 MCP 的版本，校验对应归档，解压后[检查三个插件](scenario-packs.zh-CN.md)。
在此类版本发布前，开发者可在包含插件的源码根目录运行 `make build`，将 `bin/` 的绝对路径放在 PATH 首位。

在 pi 或 DeepSeek Harness 中使用时，再下载同版本的完整插件安装包，按 [alpha.1 插件指南](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/plugin-trial.zh-CN.md)操作。

## 体验文件清理 Demo

在解压目录中运行：

```sh
python3 examples/cleanup-demo/demo.py
```

按终端提示为临时控制台账号 `demo` 设置密码并确认，输入时不回显。打开输出的 **Demo** 地址即可体验，无需登录。查看单独的 **Console** 页面时使用刚设置的账号和密码。示例不调用模型，会实际操作临时文件。按 Ctrl-C 停止服务并清理临时数据。

## 启动持久服务

在解压目录中运行：

```sh
./open-guardrail serve
```

首次使用空数据目录启动时，在本机打开 <http://127.0.0.1:8080> 并[创建管理员](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/local-administrator.md)。持久服务使用独立账号，临时 Demo 的密码仅用于那次演示。[免登录访问说明](access.zh-CN.md)适用于开发版。

## 体验首批发布检查

alpha.1 不含此示例。可按[源码教程](getting-started.zh-CN.md)体验，或使用包含 `examples/agent-demo/first_batch.py` 的新版归档。使用新版归档时，准备好 Python 3.9+，在编程助手中打开解压目录即可，无需 Go 或 Make。

> 用 $open-guardrail-demo 跑一遍首批检查，告诉我下一批能不能发。

默认模拟订单已扣款但仍处于待处理状态，预期结果为 `BLOCKED / DENY`。服务停止后仍可在 `data/first-batch-reports/` 查看报告。
