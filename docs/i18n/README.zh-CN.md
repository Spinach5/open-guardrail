<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/logo-wordmark-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="../images/logo-wordmark-light.png">
  <img src="../images/logo-wordmark-light.png" width="260" alt="OpenGuardrail">
</picture>

[English](../../README.md) | 简体中文

### AI Agent 动手前，先查证、再放行

**场景无关的通用门禁核心，配合可复用通道插件与声明式场景包（Scenario Packs）——覆盖静态规则管不住的高危 AI 操作。**

[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](../../go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](../../LICENSE)

[为什么需要](#为什么需要-openguardrail) · [架构与场景包](#架构与场景包) · [快速上手](#快速上手) · [通道与集成](#通道与集成) · [文档](../README.md)

</div>

---

## 为什么需要 OpenGuardrail？

别再只靠系统提示词祈祷 AI Agent 不出事故——**拿不出合规证据，就拒绝放行**。当 AI Agent 操作真实系统——推送代码、调用 MCP 工具、晋级产物或推进生产发布——大量关键风险**无法靠静态规则枚举**。判断一次操作是否违背业务不变量、遗漏关键上下文或引入隐性副作用，需要结合多源证据对照自然语言标准做综合判断。

| 方案 | 擅长什么 | 核心盲区 |
| --- | --- | --- |
| **系统提示词 / 权限弹窗** | 临时提醒 | 容易被绕过或习惯性放行，无结构化证据与审计留痕 |
| **静态规则（正则、Linter、`pre-push`、黑名单）** | 固定语法/模式检查 | 无法理解业务语义、跨源上下文与隐性逻辑风险 |
| **OpenGuardrail** | **自然语言 Spec + 独立只读评估器综合审查** | 冻结精确操作上下文、校验证据完整性，签发有时效的 `ALLOW` / `DENY` 决策 |

*主 Agent 提议；独立评估器查证；门禁做最终裁决。*
*当前状态：`v1alpha1` 预览版，详见[边界与当前状态](#边界与当前状态)。*

[![Agent 提交检查结果和证据，OpenGuardrail 记录决策，执行工具在操作前核验。](../images/readme-hero.zh-CN.png)](../images/readme-hero.zh-CN.svg)

---

## 架构与场景包

OpenGuardrail 将**场景无关的门禁核心**、**可复用通道插件**与**声明式场景包（Scenario Packs）**解耦：作者无需修改 Go 代码即可声明式定义新场景，使用者按需安装、启停并组合多个场景。

[![OpenGuardrail 三层架构：声明式场景包、可复用通道插件与场景无关的门禁核心。](../images/scenario-packs-architecture.zh-CN.png)](../images/scenario-packs-architecture.zh-CN.svg)

- **拦与审分工清晰**：通道规则（Hook / MCP Proxy）只决定**拦什么**，命中后交由对应的 `GuardrailSpec` 定义**必须提交哪些证据才放行**。
- **声明式优先**：场景包仅包含 `pack.yaml` 与 `spec.yaml`，项目内自然语言规则写在 `.guardrail/specs/<pack>.yaml`，零可执行代码。
- **进程外评估器**：Go 核心保持轻量且不绑定任何模型，由各场景使用独立只读评估器（如 `ocr`、独立 Agent CLI 或自定义验证器）。
- **多包组合与直接规则**：同一通道启用多个场景包时采用严格 `AND`（一票否决）语义；也支持不依赖 Git、场景包或 `ocr`，直接用 `guardrailctl hook add` 注册通用项目命令护栏，或用 `guardrailctl mcp --tool ... --spec ...` 保护单个 MCP 工具。

详见[本地 ScenarioPack 指南](scenario-packs.zh-CN.md)。

---

## 快速上手

### 1. 安装或构建

从 [GitHub Releases](https://github.com/alibaba/open-guardrail/releases) 下载包含 `open-guardrail`、`guardrailctl`、`guardrailctl-hook`、`guardrailctl-pack`、`guardrailctl-mcp` 以及内置 `registry` 的原生归档，解压后可通过 `guardrailctl --client-version` 离线核对插件版本一致性（详见[下载安装](native-install.zh-CN.md)；旧版本如 `v0.1.0-alpha.1` 不包含完整插件）。

也可以直接用 Go（版本见 [go.mod](../../go.mod)）从源码构建全套二进制：

```sh
git clone https://github.com/alibaba/open-guardrail.git
cd open-guardrail && make build
export PATH="$PWD/bin:$PATH"
```

### 2. 在项目中启用第一条护栏

**方式 A — 安装内置场景包（`ocr-push-gate`，需安装 [open-code-review（`ocr`）](https://github.com/alibaba/open-code-review) 1.14.8+）：**

```sh
cd /path/to/your-repo
guardrailctl pack install ocr-push-gate --agent all --scope project
guardrailctl hook doctor --agent all --scope project
```

命令会自动拉起本地 SQLite 服务、无损写入 **Claude Code**（`.claude/settings.json`）与 **Codex CLI**（`.codex/hooks.json`）的 `PreToolUse` Hook，并生成 `.guardrail/specs/ocr-push-gate.yaml`。
*（Codex CLI 首次生效前，请在 Codex 中执行一次 `/hooks` 确认信任该 Hook。）*

**方式 B — 直接注册通用命令护栏（不要求 Git、场景包或 `ocr`）：**

```sh
guardrailctl hook add --command 'artifact promote' --spec ./examples/policies/artifact-check.yaml
guardrailctl hook check --command 'artifact promote --env staging'
```

### 3. 用自然语言定制规则

以 `ocr-push-gate` 为例，直接编辑 `.guardrail/specs/ocr-push-gate.yaml` 中的 `spec.instructions`（保留其余字段与 checks）：

```yaml
spec:
  instructions: |-
    禁止为了跑通检查而删除、注释或放松已有测试断言。
    禁止在写库、支付或鉴权路径上静默吞掉错误。
    禁止夹带与本次任务无关的重构或调试代码。
```

修改后执行 `guardrailctl hook eval` 同步并冻结项目 Spec；规则变更会使旧票失效，历史 Run 保留当时生效的完整规则正文。普通命令零 HTTP 开销直通，随时可通过 `guardrailctl hook uninstall --agent all` 无损卸载。

---

## 看看实际效果

OpenGuardrail 可用于生产首批发布复核。以下演示使用模拟订单数据，展示即使监控与告警正常，如何通过业务一致性检查发现潜在风险。

https://github.com/user-attachments/assets/917ff03c-3c23-43cd-b443-223a0642900b

[本地试跑首批发布示例](../../examples/agent-demo/README.md) · [离线动图预览](../media/first-batch-run.gif) · [无需模型体验文件清理](../../examples/cleanup-demo/README.md)

---

## 通道与集成

同一套场景无关的策略、证据与裁决契约，可同时支撑本地 Coding Agent、MCP 工具与生产交付流水线：

| 我想做什么 | 接入指南 |
| --- | --- |
| **Coding Agent Hook（`guardrailctl hook`）** — 面向 Claude Code / Codex CLI 的 `PreToolUse` 门禁，支持场景包与直接项目命令护栏 | [本地场景包](scenario-packs.zh-CN.md) |
| 按实际参数检查 stdio 工具调用 | [MCP 代理](../../integrations/mcp-proxy/README.md) |
| 查看内置场景包 | [场景包清单](../../packs/registry.json)与[场景包指南](../../packs/README.md) |
| 在独立的部署任务中复核发布决策 | [GitHub Actions](../../integrations/github-actions/README.md) |
| **生产首批发布复核** — 结合监控指标、错误日志、代码 Diff 与模拟订单状态，判断是否继续下一批发布（[30 秒动图](../media/first-batch-run.gif) · [MP4](../media/first-batch-run.mp4)） | [Agent 示例](../../examples/agent-demo/README.md) |
| **Jenkins / Argo Rollouts** — 用模拟数据体验交付流水线门禁 | [Jenkins](../../integrations/jenkins/README.md) · [Argo Rollouts](../../integrations/argo/README.md) |
| **接入自有应用** — 通过标准接口或 CLI 集成 | [HTTP API](api.zh-CN.md) · [OpenAPI](../../api/openapi/openapi.yaml) · [CLI](cli.zh-CN.md) |

**MCP 代理（`guardrailctl mcp`）** — 包裹 stdio MCP Server（Cursor / Claude Code / Cline）；只读直通，受控调用需参数绑定 `ALLOW`，支持单工具懒解析本地 Spec。

各集成的适用范围和准备工作见[集成指南](integrations.zh-CN.md)。

---

## 工作原理

1. **定义检查项**：为同一类操作建立场景（Scene），用 [GuardrailSpec](guardrailspec-reference.zh-CN.md) 定义检查项与证据要求。
2. **冻结 Run**：服务端固化本次选用的不可变策略版本与精确操作上下文（`changeSet`）。
3. **进程外独立评估**：由外部只读评估器或 CI 任务查证目标，并用该 Run 专属凭据提交结构化证据；所有检查项均通过才会得到 `ALLOW`。
4. **执行前复核与审计**：执行工具读取权威 Run（`PASS → ALLOW`；`BLOCKED` / `UNKNOWN → DENY`），核对操作目标与有效期，完整记录留存于内嵌控制台（`open-guardrail serve` → `http://127.0.0.1:8080`）。

[手动完成一次评估](run-walkthrough.zh-CN.md) · [核心概念](concepts.zh-CN.md)

---

## 边界与当前状态

- **本地个人模式边界**：用于拦截 LLM 认知偏差、偷懒自证清白与非恶意误操作，**不作为**对抗同 OS 用户下恶意 Shell/PTY 进程的操作系统级沙箱。
- **覆盖范围**：每个通道仅作用于经过该通道的调用（例如 Hook 不拦截外部终端命令或 IDE 按钮，`guardrailctl hook doctor` 会如实汇报覆盖范围）。`ALLOW` 不授予业务权限。
- **预览状态与访问边界**：`v1alpha1` 支持 SQLite 与 PostgreSQL 单实例部署，预览期间 API 与存储契约可能调整。默认部署下能访问服务的调用方即可使用控制台和管理 API，共享部署请限制在可信网络内或配合带认证的反向代理，详见[访问方式与 Run 凭据](access.zh-CN.md)。

[下载安装](native-install.zh-CN.md) · [配置与存储](configuration.zh-CN.md) · [Docker 部署](docker.zh-CN.md)

## 文档与社区

- [文档目录](../README.md) · [Run 与提交](runs.zh-CN.md) · [运行时架构](architecture.zh-CN.md) · [扩展边界](../extensions.md) · [开发路线图](development-roadmap.zh-CN.md) · [版本说明](../release-notes.md)
- [贡献指南](../../CONTRIBUTING.md) · [问题反馈](https://github.com/alibaba/open-guardrail/issues) · [行为准则](../../CODE_OF_CONDUCT.md) · [安全策略](../../SECURITY.md)
- [Apache License 2.0](../../LICENSE) · [第三方声明](../../third_party/README.md)
