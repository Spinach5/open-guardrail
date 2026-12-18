# 创建、提交与查询 Run

页面、CLI 和管理 API 均可直接使用，无需账号或登录；提交评估仍需绑定 Run 的提交凭据。详见[访问指南](access.zh-CN.md)。

Run 冻结其 Scene、策略修订 ID、Spec 摘要、Run TTL，以及调用方通过 `changeSet` 提供的 JSON 上下文。完整示例见[核心概念](../concepts.md)和[命令行教程](run-walkthrough.zh-CN.md)。

## 创建与查询 Run

```sh
guardrail_credentials_dir=/absolute/path/to/private/guardrail-credentials
```

新 Run 凭据保存在这个目录。`change-set.json` 和 `submission.json` 示例见命令行教程。

创建时通过资源绑定选择 Policy / Revision；资源全部未绑定时使用 Scene 默认激活修订，操作与规则见[资源绑定](../../examples/resource-bindings/README.zh-CN.md)。HTTP 调用方可以通过 `policySelection.revisionId` 显式选择已发布修订或有效草稿。显式选择需要 Run scope 的修订选择权限；HTTP 管理接口将此权限授予配置的可信操作人，直接访问模式则授予本地操作人。当前 CLI 没有显式修订参数。

测试草稿时，先通过 `GET /api/v1alpha1/policies/{policyId}/draft` 获取草稿 `id`，再创建 Run：

```http
POST /runtime/v1alpha1/runs
Idempotency-Key: test-draft-1
Content-Type: application/json

{"sceneKey":"recovery","changeSet":{},"policySelection":{"revisionId":"<draft-id>"}}
```

也可调用 `PUT /api/v1alpha1/scenes/{key}/bindings/{kind}/{resourceId}`，提交 `{"policyId":"<policy-id>","policyRevisionId":"<draft-id>","allowDraft":true}`，然后创建带匹配 `policySelection.resources`、不带 `policySelection.revisionId` 的 Run。`allowDraft` 只用于允许创建指向草稿的固定绑定；可信操作人模式下的绑定写不要求 Scene 或 Policy 管理员权限，但调用方须核验外部资源的访问权限。省略 `allowDraft` 时，绑定草稿会被拒绝。未绑定资源和跟随激活修订的绑定仍选择已发布修订。创建 Run 时草稿必须有效；Run 冻结当时的 YAML、规范化 Spec 和摘要，草稿本身仍可继续编辑，后续编辑或发布不会改变已有 Run 的评估输入。

创建请求还可独立传入顶层 `references`，每项仅含 `kind`、`id`。最多 100 个不同的 `(kind, id)`；它们只用于冻结关联和反查，不参与策略选择、所有权或授权判断。v1alpha1 已删除旧的顶层 `resources` 和 `policyRevisionRef`；升级前调用方需迁移到 `policySelection`，旧字段会返回 400。

例如，用绑定候选和独立的外部对象引用创建 Run：

```json
{"sceneKey":"recovery","changeSet":{},"policySelection":{"resources":[{"kind":"application","id":"app-1"}]},"references":[{"kind":"release","id":"release-1"}]}
```

```sh
guardrailctl run create \
  --scene recovery --change-set ./change-set.json \
  --operation-id create-123 \
  --credential-file "$guardrail_credentials_dir/run-credential.json"
guardrailctl run get run_EXAMPLE
guardrailctl run wait run_EXAMPLE
guardrailctl run list \
  --scene recovery --status FINISHED --limit 20 \
  --reference-kind release --reference-id release-1
```

创建时使用 `guardrailctl run create --resources ./binding-candidates.json` 指定绑定候选，用 `--references ./references.json` 指定外部对象数组。列表可同时传入 `--reference-kind` 与 `--reference-id` 按对象反查；HTTP 列表接口对应 `referenceKind` 与 `referenceId` 查询参数。
控制台的应用筛选使用 `referenceKind=app` 和 `referenceId`。两个 Run 列表接口都支持 `result=PASS|BLOCKED|UNKNOWN` 精确筛选最终结论。未逾期的 OPEN Run 尚无最终结论；逾期的 OPEN Run 有效状态为 EXPIRED，会匹配 `UNKNOWN`。

Run 列表返回有界摘要，包含 `changeSetDigest`，不包含可能很大的 `changeSet`。使用 `run get` 或 `GET /runtime/v1alpha1/runs/{runId}` 读取单个 Run 的完整不可变 ChangeSet。

`run wait` 轮询 `GET /runtime/v1alpha1/runs/{runId}`，直到 Run 进入终态，然后输出最终文档。只有 `FINISHED` 返回退出码 0；`EXPIRED` 因截止前没有最终提交而返回非零，等待超时也返回非零。

临时传输错误、`5xx` 和 `429` 会在截止时间内重试，认证及其他客户端错误立即失败。在获知 Run 截止时间前，连接重试最多持续 30 秒。如果 `429` 的 `Retry-After` 大于 `--interval`，会在剩余等待时间内遵从它。等待不替代调用系统对 Decision、有效期和证据的核验。

## Run 重试与凭据恢复

`POST /runtime/v1alpha1/runs` 仅在首次创建时返回 Run 和明文提交凭据。CLI 将凭据写入新的私有文件。幂等重放返回 Run，不重新签发凭据。

创建或提交结果不确定时，重试保持相同操作 ID 和输入。重试前检查返回的 Run 及已保存凭据。凭据未保存时，可以在 Run 为 `OPEN` 时轮换。轮换使旧凭据失效，不延长截止时间：

```sh
guardrailctl run credential rotate \
  --output "$guardrail_credentials_dir/replacement-run-credential.json" run_EXAMPLE
```

API 路径为 `POST /runtime/v1alpha1/runs/{runId}/submission-credential:rotate`。只有匹配的 Run 凭据可以提交；CLI 从不覆盖已有凭据输出文件。

轮换和 Submission 共用 Run 锁，提交在锁下再次检查凭据。最终提交会阻止轮换。轮换成功后，旧凭据不能创建或重放 Submission；Run 进入终态后，仍可以用当前凭据精确重试。

服务在取得 Run 锁后检查时间，因此连接或锁等待不会延长截止时间。截止后，新提交或轮换会使 Run 过期并返回 `RUN_EXPIRED`；对已经接受的 Submission 做精确重试，仍返回原有记录。

## 完整快照提交

每次 Submission 都包含所有 Check 结论及适用结构化证据，即使中间提交也必须是完整快照。`baseSubmissionNo` 必须匹配 Run 的最新编号。服务验证汇总结论：`BLOCKED` 优先于 `UNKNOWN`，`UNKNOWN` 优先于 `PASS`。

顶层 `summary` 必填，可以为 `""`。非空的顶层和 Check 摘要必须包含非空白文本，且分别不超过 8192 个 UTF-16 码元。Evidence 的查询 / 结果摘要分别不超过 4096 个 UTF-16 码元，并仍受每条 Evidence 序列化后 16 KiB 的整体限制；可选的 Evidence `reference` 保持最多 2048 个 Unicode 码点。

以下 JSON 仅展示结构。实际使用时应填写真实观测时间和调查结论，并包含 Run 冻结 Spec 要求的每个 Check。

```json
{
  "baseSubmissionNo": 0,
  "finishRun": true,
  "verdict": "PASS",
  "summary": "Recovery checks passed",
  "checks": [{
    "checkId": "readiness",
    "verdict": "PASS",
    "summary": "Service is healthy",
    "evidence": [{
      "requirementId": "health",
      "observedAt": "2026-10-26T00:00:00Z",
      "querySummary": "Read current health metrics",
      "resultSummary": "All replicas ready"
    }]
  }]
}
```

保存为 `submission.json`，然后运行：

```sh
guardrailctl run submission create --credential-file "$guardrail_credentials_dir/run-credential.json" \
  --file ./submission.json --operation-id submit-123 run_EXAMPLE
```

`finishRun: false` 保存中间快照、递增 `latestSubmissionNo`，Run 保持 `OPEN`。`finishRun: true` 保存最终快照，原子地产生一个 Result 和 Decision，使 Run 进入 `FINISHED`。相同幂等键的精确重试返回原有 Submission，请求变化则冲突。

## Run 状态与决策有效期

| 约束 | 冻结来源 | 行为 |
| --- | --- | --- |
| `deadlineAt` | 创建 Run 时 Scene 的 `runTtlSeconds` | 限制接受新 Submission 的时间，中间快照和轮换不延长截止时间 |
| `decisionExpiresAt` | 所选 Spec 的 `spec.validForSeconds` | 限制终态 Decision 的有效期；经过有效期不会改写历史 Result 或 Run 状态 |

未完成 Run 在截止时间被观察到时，会成为 `EXPIRED`，结果为 `UNKNOWN / DENY`。`FINISHED` Run 保持 `FINISHED`。过期和最终提交使用同一 Run 锁，因此只有一个终态结果能生效。即使惰性过期稍后才持久化，过期 Run 的 Decision 也从逻辑截止时间开始计时。

`PASS` 产生 `ALLOW`，`BLOCKED` 和 `UNKNOWN` 产生 `DENY`。调用系统行动前必须检查权威 Run、决策有效期、评估身份和被接受的证据。Execution Claims 和 ActionResults 仍在规划；服务不会执行部署，也不独立鉴证提交的观测。

## 读取不可变输入与已接受证据

Project 编排器无需策略管理权限，即可读取 Run 的 Revision 和 Submission：

```sh
guardrailctl run revision get "$RUN_ID"
guardrailctl run submission get "$RUN_ID" "$SUBMISSION_ID"
```

它们分别对应 `GET /runtime/v1alpha1/runs/{runId}/policy-revision` 和 `GET /runtime/v1alpha1/runs/{runId}/submissions/{submissionId}`。后者返回 Submission 元数据及已持久化的 `snapshot`。两个读取接口都检查权限范围和 Run 归属，Run 提交凭据不能使用。对于已完成 Run，使用其 `finalSubmissionId` 作为 `SUBMISSION_ID`。Run 元数据不包含完整证据快照。

## 证据限制

每条 Evidence 最多 16 KiB，每个 Submission 最多 100 条 Evidence，每个请求最多 1 MiB。摘要长度按 UTF-16 码元计算，标识符与 `reference` 长度按 Unicode 码点计算。具有凭据特征的内容会被拒绝，包括 JSON 摘要、嵌套对象、数组及 JSON 编码字符串中的已知凭据字段；重复 JSON 键和过度复杂的 JSON 结构也会被拒绝。

筛查会保留已接受文本及其重试身份。调用方仍必须在提交前清除秘密，因为自由文本筛查不是通用的数据防泄漏系统。管理 UI 可以列出和检查 Run，不暴露凭据，也不接受 Submission。字段及错误码见 [OpenAPI 契约](../../api/openapi/openapi.yaml)。

通过 `guardrailctl run create|list --business-id ID` 或控制台 Runs 筛选同一业务的多次评估。重试创建时复用幂等键，核对决策时使用具体 Run ID。[发布单关联示例](../../examples/business-id/README.zh-CN.md)说明重放、凭据处理和终态查询约束。
