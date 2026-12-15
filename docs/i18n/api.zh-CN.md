# API 概览

页面、CLI 和管理 API 均可直接使用，无需账号或登录；提交评估仍需绑定 Run 的提交凭据。详见[访问指南](access.zh-CN.md)。

带版本的 [OpenAPI 文档](../../api/openapi/openapi.yaml)是契约来源。本文汇总当前路由，请求结构和完整路由列表以契约为准。

领域模型见[核心概念](../concepts.md)，可执行的完整流程见[快速开始](../getting-started.md)。

## API 接口与凭据

管理路由使用 `/api/v1alpha1`，机器评估路由使用 `/runtime/v1alpha1`。策略文档的 `guardrail.open/v1alpha1` 是 GuardrailSpec 格式标识，不是 HTTP 路径。

| 操作 | 访问方式 |
| --- | --- |
| Scene、Spec、绑定、Run 管理和审计 | 直接访问默认 workspace/project |
| Run 评估提交 | 使用绑定对应 Run 的提交凭据 |
| 可信操作者 API 模式 | 使用调用方提供的操作者 ID；资源管理员权限从平台、workspace、project、Scene 向 Policy 继承 |

## CLI 传输

`open-guardrail serve` 启动服务，`guardrailctl` 调用已经运行的服务：

```sh
guardrailctl --server http://127.0.0.1:8080 status
guardrailctl --server https://guardrail.example.com version
```

CLI 也接受 `OPEN_GUARDRAIL_URL` 和 `OPEN_GUARDRAIL_TOKEN`。它使用根据已发布 OpenAPI 契约生成的客户端；管理命令在发送凭据或改变状态前，验证服务端的 API / CLI 兼容窗口。稳定的自动化退出码见 [CLI 指南](../../cmd/guardrailctl/README.md)。

诊断命令仅在 HTTPS 上传递可选令牌，且从不跟随重定向；公开诊断端点不要求令牌。

独立部署下，`guardrailctl run get <runId>` 无需提交凭据。`run create` 通过 `--credential-file` 保存新凭据，`run submission create` 通过同一参数读取凭据。提交评估时，只有直接使用回环 IP 地址才允许明文 HTTP。详见[凭据管理](access.zh-CN.md)。

每个 HTTP 响应都包含服务端生成的 `X-Trace-ID`，错误响应以 `traceId` 重复该值，便于运维关联 CLI 失败，不暴露数据库或凭据细节。

## 当前端点摘要

| 端点 | 用途 |
| --- | --- |
| `GET /livez` | 检查进程存活，不依赖数据库可用性 |
| `GET /readyz` | 检查数据库连接，失败返回 503 |
| `GET /api/v1alpha1/meta/version` | 公开产品版本，不包含提交元数据 |
| `GET /api/v1alpha1/meta/capabilities` | API / CLI 兼容性、特性及非敏感存储运行边界 |
| `GET /openapi.yaml` | 公开 OpenAPI 契约 |
| `GET /runtime/v1alpha1/runs` | 列出默认 Project 内的 Run |
| `POST /runtime/v1alpha1/runs/{runId}/submissions` | 使用绑定 Run 的凭据提交完整中间或最终快照 |
| `GET /runtime/v1alpha1/runs/{runId}` | 查询默认 Project 内的 Run |
| `GET /runtime/v1alpha1/runs/{runId}/policy-revision` | 读取 Run 冻结的 Spec 内容 |
| `GET /runtime/v1alpha1/runs/{runId}/submissions/{submissionId}` | 读取 Run 内已持久化 Submission 及其完整快照 |
| `GET /api/v1alpha1/audit-events` | 项目审计查询，支持筛选、游标分页及可选脱敏 |
| `GET /api/v1alpha1/runs/{runId}/report` | Run 诊断报告 |
| `GET /api/v1alpha1/runs` | 为调用方的只读管理视图列出 Run |
| `GET /api/v1alpha1/runs/{runId}` | 在管理视图检查单个 Run |
| `POST /api/v1alpha1/scenes/{key}:initialize` | 原子创建 Scene、默认 Policy 和修订 1 |
| `DELETE /api/v1alpha1/scenes/{key}` | 软删除 Scene；关联 Policy 与 Run 从管理视图隐藏，详情返回 404 |
| `GET /api/v1alpha1/scenes/{key}/bindings` | 使用 limit / after 分页列出精确资源绑定 |
| `PUT /api/v1alpha1/scenes/{key}/bindings/{kind}/{resourceId}` | 幂等创建或替换绑定，可固定到已发布修订 |
| `DELETE /api/v1alpha1/scenes/{key}/bindings/{kind}/{resourceId}` | 删除绑定，不存在时返回 204 |
| `POST /api/v1alpha1/scenes/{key}/policies` | 创建另一个 Policy |
| `PUT /api/v1alpha1/policies/{policyId}/maintainers` | 替换非空的 Policy 直接管理员列表；可信操作者模式要求具有该 Policy 或祖先资源的管理权限 |
| `GET /api/v1alpha1/policies/{policyId}/draft` | 读取当前草稿修订，无草稿返回 404 |
| `PUT /api/v1alpha1/policies/{policyId}/draft` | 保存并返回草稿修订 |
| `POST /api/v1alpha1/policies/{policyId}/draft:publish` | 将已审阅草稿发布为同一个修订 |
| `POST /api/v1alpha1/policies/{policyId}/revisions` | 直接发布修订 |
| `GET /api/v1alpha1/policies/{policyId}/revisions?pageSize=20` | 分页读取修订摘要，跟随 `nextBefore`，按 ID 获取 YAML |
| `PUT /api/v1alpha1/policies/{policyId}/active-revision` | 激活修订 |
| `GET /` | 内置管理界面外壳 |

场景响应包含 `createdBy`、`createdAt`、`updatedBy`、`updatedAt`；API 时间仍为 Unix 秒。删除时在存储中记录 `deletedAt`，保留场景、策略与 Run 历史供审计。已删除场景的 key 继续保留，不能重新初始化。按 Run ID 仍可读取历史策略修订快照；删除后不再接受新提交或轮转凭证。

Run 创建和 Submission 都要求 `Idempotency-Key`，同一个逻辑操作应保持相同键和内容重试。读取 Run 的 `finalSubmissionId`，再通过 Submission 读取接口检查已接受证据。`FINISHED` Run 暴露 Result、Decision 和 `decisionExpiresAt`；调用方还必须核验依赖的证据及评估身份。Execution Claims 和 ActionResults 仍在规划。完整生命周期见 [Run 与 Submission](../runs.md)。

隐私边界和有界历史查询见[审计与报告导出](audit-and-reports.zh-CN.md)。

每个 Policy 创建时会记录创建者为直接管理员。可信操作者模式下，操作者
可通过该资源的直接授权或祖先资源的继承授权管理资源。Policy 的祖先包括
Scene、project、workspace、平台。`maintainers` 字段仅列出 Policy 的直接
管理员，不包含继承获得权限的人员。创建 Policy（包括附带初始资源绑定）
和独立修改绑定均不要求 Scene 或 Policy 管理员权限；调用方须先核验外部
资源的访问权限。修改 Scene 默认 Policy 仍要求 Scene 或祖先资源的管理员
权限。默认直接访问模式无需管理员授权。`trusted_operator_namespace`
只启用模式，不为操作者 ID 添加前缀，也不验证调用方身份。
