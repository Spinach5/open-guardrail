# 命令行教程

在同一份主干源码的根目录打开两个终端。准备好 Make 和 `go.mod` 指定的 Go 版本。第一个终端运行服务，第二个执行 CLI 命令。请使用空数据目录，避免与已有的 `recovery` 场景冲突。

## 1. 启动服务

在源码目录执行：

```sh
make build
./bin/open-guardrail serve
```

保持终端开启。默认监听 `127.0.0.1:8080`，SQLite 数据保存在相对于启动目录的 `./data/guardrail.db`。

远程或容器部署见 [Docker 部署](docker.zh-CN.md)和[访问指南](access.zh-CN.md)。

## 2. 连接 CLI

独立部署下，页面和 CLI 无需登录。只有提交评估时才需要 Run 凭据。在第二个终端的同一源码根目录执行以下命令。

```sh
guardrail_cli=./bin/guardrailctl
export OPEN_GUARDRAIL_URL=http://127.0.0.1:8080
umask 077
guardrail_demo_dir=$(mktemp -d)
"$guardrail_cli" status
```

私有临时目录只用于保存 Run 提交凭据。

## 3. 发布示例策略

```sh
"$guardrail_cli" scene create --key recovery --name Recovery \
  --spec ./examples/policies/recovery.yaml
```

策略编辑和发布见[场景与策略](scenes-and-specs.zh-CN.md)。

## 4. 创建 Run

创建模拟变更描述，然后创建一次评估：

```sh
cat > "$guardrail_demo_dir/change-set.json" <<'JSON'
{
  "application": "example-service",
  "environment": "local",
  "operation": "recovery"
}
JSON
guardrail_demo_operation="quickstart-$(date +%s)-$$"
"$guardrail_cli" --format json run create \
  \
  --scene recovery \
  --change-set "$guardrail_demo_dir/change-set.json" \
  --operation-id "$guardrail_demo_operation-create" \
  --credential-file "$guardrail_demo_dir/run-credential.json"
```

命令输出 `status: "OPEN"` 的 Run 对象。将其顶层 `id` 复制到以下变量，替换示例值：

```sh
guardrail_demo_run_id=run_REPLACE_WITH_RETURNED_ID
```

Run 冻结策略修订、调用方定义的 `changeSet` 和截止时间。提交凭据私密保存，CLI 不打印令牌。

在 Run 截止前完成下一步。创建结果不确定时，保留相同操作 ID，先检查状态再重试。初始凭据只返回一次，见[凭据恢复](runs.zh-CN.md)。

## 5. 提交模拟的通过评估

提交一份使用模拟观测数据、结论为通过的评估，时间戳在执行时生成：

```sh
cat > "$guardrail_demo_dir/submission.json" <<JSON
{
  "baseSubmissionNo": 0,
  "finishRun": true,
  "verdict": "PASS",
  "summary": "Synthetic local recovery assessment",
  "checks": [
    {
      "checkId": "readiness",
      "verdict": "PASS",
      "summary": "Synthetic health observation is healthy",
      "evidence": [
        {
          "requirementId": "health",
          "observedAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
          "querySummary": "Read a synthetic local health observation",
          "resultSummary": "Example service is healthy; no real service was queried"
        }
      ]
    }
  ]
}
JSON
"$guardrail_cli" run submission create \
  --credential-file "$guardrail_demo_dir/run-credential.json" \
  --file "$guardrail_demo_dir/submission.json" \
  --operation-id "$guardrail_demo_operation-submit" \
  "$guardrail_demo_run_id"
"$guardrail_cli" run get \
  \
  "$guardrail_demo_run_id"
```

返回的 Run 应具有 `status: "FINISHED"`、`result: "PASS"`、`decision: "ALLOW"`，以及最终 Submission ID 和决策过期时间。

## 6. 检查记录

在浏览器打开 **Runs**，选择返回的 Run ID，检查冻结的策略引用、评估上下文、提交证据及决策。

真实集成必须核验权威 Run、决策有效期及其依赖的观测。见 [Run 与 Submission](runs.zh-CN.md)及[集成方案](integrations.zh-CN.md)。

## 清理或继续探索

Ctrl-C 停止服务。从同一数据目录重启可保留 Scene、Spec 和 Run。
妥善保存 Run 提交凭据，使用完毕后删除临时凭据文件。重试与轮换规则见 [Run 指南](runs.zh-CN.md)。
