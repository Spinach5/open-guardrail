<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/logo-wordmark-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="../images/logo-wordmark-light.png">
  <img src="../images/logo-wordmark-light.png" width="260" alt="OpenGuardrail">
</picture>

[English](../../README.md) | 简体中文

### 面向 AI Agent 的循证操作护栏

[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](../../go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](../../LICENSE)

[看看实际效果](#看看实际效果) · [快速开始](#快速开始) · [工作流程](#工作流程) · [参考集成](#参考集成)

</div>

## 概述

**OpenGuardrail** 让执行工具在调用 MCP 工具、写入数据库或推进发布前，核验 Agent 做过哪些检查、拿到了什么证据。团队用版本化策略定义检查项，OpenGuardrail 根据提交结果记录有时效的 `ALLOW` 或 `DENY` 决策。

[![Agent 提交检查结果和证据，OpenGuardrail 记录决策，执行工具在操作前核验。](../images/readme-hero.zh-CN.png)](../images/readme-hero.zh-CN.svg)

## 看看实际效果

**首批发布完成后，下一批还能继续吗？**

在阿里巴巴，我们用 OpenGuardrail 复核首批发布。下面用本地模拟数据重现一次 `checkout` 结算服务的发布。新版本改动了扣款后更新订单状态的逻辑。

| 证据来源 | Agent 查到了什么 |
| --- | --- |
| 监控与告警 | 首批实例的错误率在阈值内，没有活跃告警。 |
| 错误日志 | 同一批实例在发布后出现新的写库异常。 |
| 代码与数据 | 本次改动涉及出错的写入路径。按日志中的订单号只读查询，发现 `order-42` 已扣款，状态却仍为 `pending`。 |

Agent 上报 `BLOCKED`，OpenGuardrail 记录 `DENY`。实际发布时，发布系统据此暂停下一批。这个示例全程在本地运行，不连接发布系统。

[![首批检查回放。错误率在阈值内且没有活跃告警，日志里的失败写入关联到一笔已扣款、状态仍为 pending 的订单，最终决策为 DENY。](../media/first-batch-run.gif)](../media/first-batch-run.mp4)

[播放 30 秒回放（MP4，可暂停）](../media/first-batch-run.mp4)

## 快速开始

准备好 Make、Python 3.9+ 和 [go.mod](../../go.mod) 指定的 Go 版本，下载源码。

```sh
git clone https://github.com/alibaba/open-guardrail.git
cd open-guardrail
```

在 Claude Code、Cursor 或 Codex 等编程助手中打开仓库，发送下面这句话。

> 用 $open-guardrail-demo 跑一遍首批检查，告诉我下一批能不能发。

如果助手没有自动识别 Skill，让它按[示例说明](../../.agents/skills/open-guardrail-demo/SKILL.md)执行。
助手会启动临时服务，并返回本地 JSON 报告链接。服务关闭后仍可查看报告。

| 在同一对话中试跑 | 预期结果 |
| --- | --- |
| 按上面的指令运行默认示例 | `BLOCKED / DENY` |
| 换一组正常数据再跑一次 | `PASS / ALLOW` |
| 如果必查日志读不到呢？ | `UNKNOWN / DENY` |

[查看首批检查 Spec](../../examples/agent-demo/first-batch.yaml) ·
[查看 Run 报告](audit-and-reports.zh-CN.md#run-报告) ·
[不用模型体验文件清理](../../examples/cleanup-demo/README.md)

## 工作流程

1. **定义检查项。** 为同一类操作建立场景（Scene），用 [GuardrailSpec](guardrailspec-reference.zh-CN.md) 定义检查项和证据要求。
2. **创建评估。** 每次评估对应一个 Run，服务端冻结本次选用的策略版本和操作上下文。
3. **提交证据。** Agent 或 CI 任务检查目标，用该 Run 的专属凭据提交完整评估。最终提交的所有检查项都通过，才会得到 `ALLOW`。
4. **执行前复核。** 执行工具读取权威 Run，核对操作目标、决策有效期、所依赖的证据和目标当前状态，再检查自身的业务权限。

OpenGuardrail 校验证据的结构和完整性，观测事实是否可信由调用方核验。
`ALLOW` 不授予业务权限，绕开受控工具的操作也不在保护范围内。

[手动完成一次评估](run-walkthrough.zh-CN.md) · [核心概念](concepts.zh-CN.md)

## 参考集成

| 我想做什么 | 接入指南 |
| --- | --- |
| 按实际参数检查 stdio 工具调用 | [MCP 代理](../../integrations/mcp-proxy/README.md) |
| 在 Claude Code 或 Codex CLI 中评审受支持的单分支推送 | [本地场景包](scenario-packs.zh-CN.md) |
| 在独立的部署任务中复核发布决策 | [GitHub Actions](../../integrations/github-actions/README.md) |
| 用模拟数据体验发布流程 | [Jenkins](../../integrations/jenkins/README.md) 或 [Argo Rollouts](../../integrations/argo/README.md) |
| 接入自己的应用 | [HTTP API](api.zh-CN.md)、[OpenAPI](../../api/openapi/openapi.yaml) 或 [CLI](cli.zh-CN.md) |

各集成的适用范围和准备工作见[集成指南](integrations.zh-CN.md)。

## 当前能力与限制

`v1alpha1` 预览版包含独立服务、CLI 和内嵌控制台。SQLite 和 PostgreSQL 均只支持每个数据库运行一个服务实例。预览期间 API 和存储契约可能调整。

默认部署下，能访问服务的调用方就能直接使用控制台和管理 API。共享部署时，请限制在可信网络内或使用带认证的反向代理。详见[访问方式与 Run 凭据](access.zh-CN.md)。

[下载安装](native-install.zh-CN.md) · [配置与存储](configuration.zh-CN.md) · [Docker 部署](docker.zh-CN.md)

## 目标架构

图中的执行认领、执行回执和可替换的 Provider 仍在规划中。
当前实现见[运行时架构](architecture.zh-CN.md)，后续计划见[开发路线图](development-roadmap.zh-CN.md)。

[![目标架构展示 CLI、控制台、评估服务、存储与发布平台之间的分工。](../images/target-architecture.zh-CN.png)](../images/target-architecture.zh-CN.svg)

## 文档

[文档目录](../README.md) · [Run 与提交](runs.zh-CN.md) ·
[扩展边界](../extensions.md) · [版本说明](../release-notes.md)

## 参与贡献与支持

[贡献指南](../../CONTRIBUTING.md) · [问题反馈](https://github.com/alibaba/open-guardrail/issues) ·
[行为准则](../../CODE_OF_CONDUCT.md)。安全漏洞请按[安全策略](../../SECURITY.md)私下报告。

## 许可证

[Apache License 2.0](../../LICENSE) · [第三方声明](../../third_party/README.md)
