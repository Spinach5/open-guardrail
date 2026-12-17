# 认识 OpenGuardrail

Agent 请求修改数据、调用工具或推进发布时，OpenGuardrail 记录它做了哪些检查、提交了什么证据。执行工具可以在操作前读取记录，判断能否继续。

## 为什么选择 OpenGuardrail？

首批发布后，即使错误率达标，也可能有订单更新失败。团队可以在策略里要求 Agent 检查错误日志并核对受影响的订单。每次评估的 Run 都记录了操作上下文、策略版本和检查结果，方便事后复盘。[试跑首批检查](getting-started.zh-CN.md#跑一遍首批检查)。

## 工作机制

1. 团队发布 [GuardrailSpec](guardrailspec-reference.zh-CN.md)，定义检查项和证据要求。
2. 评估器调查实际情况，使用 Run 专属凭据提交完整评估。
3. 服务端校验证据结构并记录决策。执行工具在操作前确认决策为有效的 `ALLOW`，再核对操作目标、观测事实、当前状态和自身的业务权限。

## 按你的场景快速上手

- 用 [MCP 代理](../../integrations/mcp-proxy/README.md) 检查 stdio 工具调用
- 在 [GitHub Actions](../../integrations/github-actions/README.md) 中接入发布门禁
- 在本地[安装服务](native-install.zh-CN.md)或体验 [Agent 插件](../plugin-trial.zh-CN.md)
- 其他工作流见[集成指南](integrations.zh-CN.md)
