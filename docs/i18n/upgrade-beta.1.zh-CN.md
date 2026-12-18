# 升级到 v0.1.0-beta.1

[English](../upgrade-beta.1.md) · [版本说明](../releases/v0.1.0-beta.1.md)

beta.1 取代了[开发变更记录](../release-notes.md)中未公开的 alpha.2 候选包。下载和安装命令以 [beta.1 版本说明](../releases/v0.1.0-beta.1.md)为准。
已下载 alpha.1 的用户请查看 [alpha.1 安装指南](https://github.com/alibaba/open-guardrail/blob/v0.1.0-alpha.1/docs/releases/v0.1.0-alpha.1.md#first-experience)。服务、CLI、插件和文档应使用同一版本。

## 切换前

1. 暂停写入，备份数据库、配置、凭据和旧版安装包，在隔离环境验证恢复。候选版使用**全新的 SQLite 或 PostgreSQL 数据库**。历史开发版数据库不支持原地转换。
2. 默认只开放本机回环地址。新版控制台和管理 API 可直接访问，共享部署须先配置访问控制。提交评估结果仍需对应 Run 的凭据，请保存在仓库外。
3. 对兼容的数据库，`auto` 在启动时执行随包迁移。`external` 需要管理员在切换前完成变更。迁移 00018 将业务编号唯一索引替换为历史查询索引。服务就绪不能证明外部表结构正确，详见[存储配置](../configuration.md#schema-migration-mode)。
4. 回滚时先停止新版写入，恢复旧版程序、配置和配套数据库备份，单独核对切换后新增的评估。若已有多条 Run 共用编号，直接重建唯一索引可能失败。

## 更新接入脚本

| 原用法 | 候选版用法 |
| --- | --- |
| `scene apply` | 新建用 `scene create`。更新依次用 `policy draft save`、`policy draft publish`、`policy revision activate`。 |
| `binding put`、`run submit`、`run report` | `binding set`、`run submission create`、`run report export` |
| `--submission-credential-file`、`--submission` | `--credential-file`、`--file` |
| 默认读取 JSON | 显式指定 `--format json` |

### 创建超时或输出丢失后恢复 Run

创建前显式指定并保存 `--operation-id`。省略时每次调用都会生成新键。只有发起新评估才换操作编号。

1. 已知 Run ID 时，用 `guardrailctl run get <runId> -f json` 回读。如果只丢了终端输出，在本地核对原凭据文件里的 `server` 和 `runId`，不要打印令牌。保留原文件。复用已存在的 `--credential-file` 路径会在发送创建请求前以 **2** 退出。
2. 没有 Run ID 时，在同一服务和项目下复用原操作编号、原请求内容，指定**从未使用过的凭据路径**重试。原请求未生效时会创建 Run 并保存凭据。服务端幂等重放时，CLI 以 **5** 退出并提示原 Run ID，不重新签发凭据。同键不同内容也可能返回 **5**，错误为 `IDEMPOTENCY_CONFLICT`。发生冲突或原操作编号丢失时，停止重试并核对原请求。
3. 按确切 Run ID 核对输入和状态，保留匹配的原凭据。只有 Run 仍为 OPEN 且凭据确已丢失时，才用 `guardrailctl run credential rotate <runId> --output <新私有文件路径>` 轮换。轮换会使原凭据失效。

业务编号可省略，也可对应多次评估，仅用于查询历史。按发布单号查询历史记录：

```sh
guardrailctl run list --scene release-check --business-id release-42 --format json
```

执行前用创建时保存的 Run ID 核对目标、变更内容、最终判断、ALLOW 和有效期。禁止按业务编号取首条记录放行，等待完成也不代表获准执行。详见 [CLI 指南](../../cmd/guardrailctl/README.md)。

## 验证原生包

按[来源验证指南](../releases.md#verify-release-provenance)使用 `0.1.0-beta.1` 和标签对应的完整提交号核验下载文件。在新建的解压目录中执行以下命令。如已使用安装脚本安装本版本，请先进入 `~/.local/share/open-guardrail/current`。

```sh
export PATH="$PWD:$PATH"
guardrailctl --client-version
for plugin in hook pack mcp; do guardrailctl "$plugin" --client-version; done
guardrailctl pack search --channel mcp
python3 -B examples/agent-demo/smoke.py
python3 -B examples/business-id/smoke.py --binaries .
```

四次版本输出应一致。可选的演示自检需要 Python 3.9+。第二个脚本使用临时服务验证重放、冲突及历史查询。在临时 Git 仓库内执行 `guardrailctl pack install artifact-promotion --dry-run`，先检查安装计划。

如需使用 CLI Skill，将整个 `skills/open-guardrail` 目录连同 `references/` 复制到宿主支持的技能目录。确保宿主能从 PATH 找到已验证的 CLI，重新加载后试问“用 open-guardrail 展示如何查询 release-check 场景中发布单 release-42 的评估记录，不做改动”。对照上面的查询命令检查结果。

## 发行验收清单

- [ ] 确认拟打标的主干提交已通过 CI，包含同版本发行说明。
- [ ] Linux 和 macOS 的 amd64、arm64 四个平台分别完成原生构建、哈希与来源验证、安装验收。用另一台 Mac 重复冷启动。
- [ ] 重新下载草稿附件，在无源码、无 Go 环境验证插件发现、拦截、修正后重试和移除。
- [ ] 运行[首批发布示例](../../examples/agent-demo/README.md)，健康、订单不一致、日志不可用分别应为 PASS/ALLOW、BLOCKED/DENY、UNKNOWN/DENY。停服后逐一复查离线报告。
- [ ] 公开发布后验证实际下载链接，再切换官网与 README 入口。
