# 本地 ScenarioPack

Phase 1 提供 macOS / Linux 上的场景包安装、OCR 独立评估和 Claude Code /
Codex CLI Hook 门禁。命令通过独立插件运行，核心 CLI 保留现有原语。

[完整协议与使用说明](../scenario-packs.md)

## 开始使用

选择包含三个插件的[原生归档](native-install.zh-CN.md)。旧版本（如 v0.1.0-alpha.1）缺少完整插件。
校验后解压到新的私有目录，在解压目录执行以下检查，无需编译器或服务。
源码开发者可在 `make build` 后进入 `bin/` 执行。

```sh
export PATH="$PWD:$PATH"
(
  set -eu
  for name in open-guardrail guardrailctl guardrailctl-hook guardrailctl-pack guardrailctl-mcp; do
    [ -x "./$name" ] && [ "$(command -v "$name")" = "$PWD/$name" ] ||
      { echo "Missing or shadowed: $name" >&2; exit 1; }
  done
  expected=$(guardrailctl --client-version)
  printf 'guardrailctl %s\n' "$expected"
  for plugin in hook pack mcp; do
    actual=$(guardrailctl "$plugin" --client-version) &&
      [ -n "$actual" ] && [ "$actual" = "$expected" ] ||
      { echo "Incompatible: guardrailctl-$plugin" >&2; exit 1; }
    printf '%s %s\n' "$plugin" "$actual"
  done
)
```

失败时按操作系统和处理器架构重新安装整套归档。将该目录的绝对路径放在宿主 PATH 首位并重启宿主。
核对打印的版本与归档一致。`guardrailctl version` 查询服务端版本。
将 `examples/policies/artifact-check.yaml` 按相同相对路径复制到项目，进入项目目录。
只有 OCR 场景需要另行安装并配置 OCR 1.14.8+ 的模型。

### 直接注册命令护栏并准备证据

在项目根目录使用 [示例 Spec](../../examples/policies/artifact-check.yaml)。不要求 Git、场景包或 OCR。
提交证据不会执行命令。请在同一宿主和目录显式重试原命令。Hook 会向服务查询该操作最近签发的 Run，
仅在注册信息和生效 Spec 版本一致、结果为 FINISHED / PASS / ALLOW 且未过期时放行。
变更参数或停用后重新启用规则，均需重新举证。`hook eval` 和 `override` 仍仅适用于原有场景包。

```sh
guardrailctl hook add --command 'artifact promote' --spec ./examples/policies/artifact-check.yaml
guardrailctl hook list
guardrailctl hook check --command 'artifact list'
guardrailctl hook check --command 'artifact promote --env staging'
```

两条 check 只检查，不执行命令。仅注册上述规则时，第一条静默返回 0，第二条返回 2。
注册时同步本地服务的 Scene 和 Spec，并写入项目级宿主配置，默认覆盖两个客户端，
可加 `--agent claude-code` 或 `--agent codex` 限定。Codex 仍需在 `/hooks` 信任。
名称取自 Spec 的 `metadata.name`。在同一目录重复 add 可更新 Spec 或重新启用。
停用和移除不删除共享 Hook、Spec 文件或历史修订。

单条字面命令明确命中一条规则后，在原工作目录内按阻断提示，于十分钟内运行
`guardrailctl hook prepare --request <id> --format json`。检查阶段仅保存命令摘要等请求信息，
不记录原始参数，也不创建 Run。请明确传入不可变的业务标识，命令摘要不能跟踪可变标签或文件内容。

准备阶段核对注册信息、本地 Spec 和生效版本，返回 Run ID、冻结检查要求、私有凭据路径与提交模板。
按真实观测填写各项判定、摘要与适用证据，执行输出中的提交命令，再用同一服务上的
`guardrailctl run get <run-id>` 核对结果。重复准备同一个开放中的 Run 会保留已填内容。
创建结果不明时先查询服务端记录，避免重复创建。不要将私有文件提交到版本库。

移除规则或注册中断后，如果新 Spec 与服务中生效的版本不同，先按报错提示用
`guardrailctl policy revision get` 查看当前版本。确认要替换时，在原 `hook add` 命令后
加上 `--replace-revision <修订 ID>` 重试。若期间另一个不同的 Spec 生效，命令会拒绝覆盖。

规则按操作工作目录及其上级目录匹配，保存在当前用户的私有目录。
使用字面程序名和子命令前缀，逐个参数比较。`artifact promote-preview` 和
`echo 'artifact promote'` 均不命中。明确未命中时不连接服务、不加载 Spec、不写待处理记录。
包含受保护调用的复合命令会阻断。无法确定可执行程序或受保护子命令的动态表达式可能被保守阻断。
仅覆盖宿主传入的 Shell 事件，不保证识别自定义包装程序、别名、脚本内部或外部终端的操作。

### 验证与卸载直接规则

在已信任的项目内重启 Claude Code 并检查 Hook 设置。Codex 需在 `/hooks` 核对并信任处理器。
`hook list` 确认注册，`hook check` 检查匹配，宿主是否实际拦截需按下文执行宿主探针。
先用无副作用的命令做重试验收。完成后运行 `guardrailctl hook remove artifact-check`。
确认没有其他规则或场景包需要共享处理器后，在同一项目运行 `guardrailctl hook uninstall --agent all`，
重启宿主并核对原有 Hook。服务不再使用时执行 `guardrailctl hook daemon stop`，再从 PATH 移除安装目录。

只保护 MCP 工具时用 `guardrailctl mcp --tool promote_artifact --spec ./examples/policies/artifact-check.yaml -- /absolute/path/to/artifact-mcp`
启动。按阻断响应举证，再在同一会话用原参数附加 `_guardrail_run_id` 重试。卸载代理时恢复原启动命令并重启客户端。

### 升级和修复宿主 Hook

升级插件后，在原注册目录按原作用域和客户端重跑 `guardrailctl hook setup --skip-service`
（例如加 `--agent codex`），在 Codex 的 `/hooks` 重新核对并信任变更，再运行宿主探针。
单独更换二进制不会更新旧的宿主配置。通用规则也可以重跑原来的 `hook add`。

注册会按版本内容摘要将一份私有检查器保存到 `~/.open-guardrail/local/hooks/bin/`，
同一版本由多个注册共享。主程序缺失、为空或无执行权限时，备用检查器读取当前规则，
未命中的操作仍可执行。检查返回错误时直接阻断，不重试。两个程序都无法运行时，
已启用该 Hook 的宿主将阻断所有匹配的 Shell 工具调用，包括普通命令。
请在宿主外的终端恢复插件并重新注册。卸载单个注册时保留共享副本。

### 复用命令与 MCP 模板

在目标 Git 项目中预览并安装[制品模板](../../packs/artifact-promotion/pack.yaml)。最后一行用于 MCP 客户端的 stdio 启动配置，工作目录选同一项目。

```sh
guardrailctl pack search --channel mcp
guardrailctl pack install artifact-promotion --dry-run
guardrailctl pack install artifact-promotion
guardrailctl pack mcp artifact-promotion -- /absolute/path/to/artifact-mcp
```

项目内的 `artifact promote` 和 `promote_artifact` 共用 `.guardrail/specs/artifact-promotion.yaml`。
命令按上文准备证据。MCP 返回冻结要求和提交指引，在同一会话携带 `_guardrail_run_id` 重试。
两个通道不能互用票据，未命中的普通操作不读取 Spec 或访问服务。

编辑后执行 `guardrailctl pack enable artifact-promotion` 并重启代理。停用或移除模板后，
命令不再匹配该模板，旧代理票据失效。要恢复直连，需去掉客户端启动配置中的代理。
独立规则和历史 Run 保留。新增同类声明式手动模板只需提供 `pack.yaml` 和 `spec.yaml`，
内置分发时再补充索引条目。

### 安装 OCR 场景包

在要保护的 Git 项目中执行：

```sh
guardrailctl pack install ocr-push-gate --agent all
guardrailctl hook doctor
```

无效的作用域、客户端或显式服务地址会在写入激活状态前被拒绝。
`enable --dry-run` 会校验缓存清单、内容摘要及声明脚本，不连接服务或写入状态。
激活失败后，已经缓存的内容和已创建的用户文件会保留；先检查错误和
`hook doctor`，再使用相同来源与作用域重新执行 `pack install`。
首次安装失败时尚无锁条目，`pack list` 不会显示该包；只有成功安装并留下锁条目后，
才可使用 `pack enable`。

Codex 还需要在 `/hooks` 信任当前 Hook；Claude Code 需要支持
`onFailure: "block"` 的版本。配置写入成功不等于客户端已生效。
配置结构依据 [Codex 官方 Hook 文档](https://learn.chatgpt.com/docs/hooks#config-shape)
及其[配置测试](https://github.com/openai/codex/blob/main/codex-rs/config/src/hooks_tests.rs)核对；
这不代表已在每个客户端版本完成宿主实测，仍需信任后执行下方探针。

未评审的推送被阻断后：

```sh
guardrailctl hook eval
# 也可以显式指定原动作：
guardrailctl hook eval --command 'git push origin feature:refs/heads/main'
```

评估通过后，在原客户端重试推送。新提交、规则文件、包、Spec、评估配置、
远端或基线变化都会使旧票失效。多个命中包全部通过才放行；部分覆盖、超时、
异常或缺证据均阻断。输出只包含 Run ID 和评审报告，不包含提交凭证。
已记录的 Run 完成后，如可选本地报告保存失败，输出警告并保留权威结论，
不会显示 DENY 却在下一次验票放行。

Hook 在 Run、本地记录和评估器输入中只保存推送地址的 SHA-256 摘要（`repoId`）。
内置 OCR 包的 `git-context` 证据用 `pushUrlSha256` 记录同一摘要，
用 `dstRefSha256` 记录目标引用的 SHA-256 摘要。

从保存明文地址（`pushUrl`）的旧版升级后，请重新执行 `guardrailctl hook eval`。
历史 Run 保留原始数据，分享前请检查是否包含私有地址。
请使用 Git 凭据助手或 SSH 密钥。Hook 会拒绝含用户信息的 HTTP(S) 地址，
以及带密码、查询参数或片段的 URL。

V1 仅支持唯一推送 URL 的单分支操作，支持 `git push origin feature`、
`git push -u origin feature` 和配置明确的 `git push`。
`feature:target` 短目标要求源是本地分支、没有自定义 push 映射，并在线查询唯一
推送地址的 refs，确认目标不存在歧义或可推断为新分支。遇到标签、歧义或远端不可达
时拒绝；使用完整 `feature:refs/heads/target` 可避免这次查询。
多 ref、标签、删除、镜像、复合命令和递归子模块推送会被拒绝。
带环境变量赋值或 `timeout`、`nice`、`setsid` 等包装器的推送也会被拒绝，
需拆为独立的直接 Git 命令后重试。
启用 `push.followTags` 时需显式加 `--no-follow-tags`。
Git 别名、未知 Git 子命令及不支持的全局选项也会被拒绝，请改用显式的
直接 `git push`。未知程序的动态参数会被保守识别为潜在推送；显式的
`git log` 等内置命令与字面 `echo` / `printf` 输出保留非推送放行行为。

## 验证客户端与管理

```sh
guardrailctl hook doctor --agent codex --host-probe
```

在目标客户端内执行返回的无害探针命令，再查 doctor。探针不执行 Git 推送或
网络动作；门禁应阻断整次工具调用。只有配置摘要和随机标识匹配、且执行哨兵
未出现时才显示 `host_verified`。
`checker_ok` 仅表示合法但未获授权的动作确实到达验票器并被拒绝；缺少远端、
基线无法解析、服务不可用或状态损坏均显示 `checker_unavailable` 及原因。
自检使用实际配置的命名远端，不覆盖用户待评估的动作。

```sh
guardrailctl pack search
guardrailctl pack install ./my-pack --dry-run
guardrailctl pack list
guardrailctl pack disable ocr-push-gate
guardrailctl pack enable ocr-push-gate
guardrailctl pack remove ocr-push-gate
guardrailctl hook daemon status
guardrailctl hook uninstall --agent all
```

项目级配置优先于同名用户级配置；项目级 disable 可覆盖用户级 enable。
用户级激活只在当前 `--repo` 创建项目规则；其他项目应在各自目录执行
`pack enable` 补齐缺失规则，已有用户级 Hook 注册时可加 `--no-setup` 复用。
安装创建并保留已有 `.guardrail/specs/<包名>.yaml`，拒绝目录逃逸和符号链接；脚本包必须
显式信任并通过哈希复核。卸载只删除本集成的精确 Hook，保留其他配置。
`ocr-push-gate` 和 `builtin:ocr-push-gate` 都引用内置包，来源统一记录为后者；
本地目录来源记录为绝对路径。

`pack remove` 只删除所选作用域的包记录，保留共享缓存、用户规则和客户端
Hook 注册；移除项目记录后可能重新显露用户级配置。项目级例外应使用
`pack disable`。要撤下集成本身，请显式执行匹配作用域和客户端的
`hook uninstall --scope project --agent all`，用户级注册则使用 `--scope user`。

本地服务每次启动最多保留 10 个托管启动日志，并保护本次及上一 runtime
的诊断日志；不清理无关文件或符号链接。

误报可在人工终端执行 `guardrailctl hook override <runId> --reason '具体原因'`，
记录单包、精确指纹、原 DENY Run 和最多五分钟的豁免。原 Run 保留 DENY，
独立审计 Run 留痕。TTY 验证仅防误调用，不构成强防 Agent 自批保证。

本地模式用于分离评审上下文和防误操作，不对抗同用户的恶意 Shell/PTY 进程。
原生终端、IDE 推送及未信任 Hook 不在覆盖范围内；脚本文件内容、helper
可执行程序和持久 shell 函数也不在静态检查覆盖范围内。远程市场、无头 Agent 和企业认证适配留在后续阶段。

## 自定义项目 Spec（单一规则源）

内置包 0.2.0 不再提供独立 rules.md。安装会把模板复制到
`.guardrail/specs/ocr-push-gate.yaml`，用户只编辑其中的 `spec.instructions`、
各 check 的说明、instructions 和 criteria；保留 policy 名称、映射 check ID 和证据 ID。
例如在 `spec.instructions` 中加入：

```yaml
instructions: >-
  独立评审本次精确变更。数据库写入失败必须传播错误；吞掉错误或删除验证该错误的断言，
  都应作为阻断缺陷报告，不能因单测全绿而放行。
```

显式 install/enable/eval 在本机 loopback 服务上检测摘要差异，自动执行
直接发布新 Revision 并激活，保留人工草稿。激活带上此前观察到的 active revision，
并发冲突或结果不确定时停止，不盲目重试。项目路径与包摘要共同隔离 Scene，
同一服务内不同项目的自定义规则不会互相覆盖。

hook check 只读校验本地 Spec、服务端活跃修订与 Run 的 Spec 摘要一致；本地修改
立即使旧票失效，需要重新 eval。无效 YAML、改名、映射不符、文件缺失或符号链接均拒绝。
OCR 的私有临时背景和规则来自本次 Run 冻结的 Spec，包含完整 instructions 与 check
判定标准；保留 OCR 内置语言规则，不再读取独立项目规则正文，也不再使用 rulesDigest。
Web Console 打开历史 Run 的技术详情即可查看对应不可变 Policy Revision YAML，
后续编辑不会改变旧 Run 当时生效的完整规则正文。

旧安装首次准备 Spec 时，会把已有 `.guardrail/rules.md`（或旧包的 backgroundFile）
迁入 instructions，保留原文件；已有项目 Spec 不覆盖、不重复迁入。以后只编辑 Spec，
旧规则文件的修改不再生效。迁移超长或无效时阻断并保留用户数据，需先人工整理。
重新执行 `pack install ocr-push-gate` 可采用 0.2.0 内置包；旧缓存仍可读取以迁移，旧票需重评。

### 选文件配置与用户级延迟激活

`.opencodereview/rule.json` 仅兼容技术性的 `include` / `exclude` 数组：
规范化后计入评估配置指纹，并复制进 preview 与 review 使用的私有 `--rule` 文件。
其中的 `rules` 自然语言不继承，项目规则只来自冻结 Spec；只改被忽略的规则文本或
JSON 排版不使旧票失效，修改选文件配置则需重新评估。配置格式错误时拒绝。

在 Git 项目外执行 `--scope user` 安装只记录用户级包。install 和 dry-run 均返回
`scene: null`、`sceneState: pending_project` 与下一步提示；首次对具体项目执行
`hook eval --repo <项目>` 时准备该项目的 Spec 与 Scene。

### OCR 就绪状态与本机诊断

默认 doctor 逐行显示服务、评估器、检查器和各客户端配置/宿主状态，
`--format json` 保留结构化输出。仅版本通过不再标记 OCR 就绪：未发现配置为
`not_configured`，发现环境变量或 JSON 配置为 `configuration_unverified`。
配置发现只是提示，不证明凭据有效；自定义鉴权也应通过实际探测核验。

先执行 `ocr config provider`、`ocr config model`，再显式执行
`guardrailctl hook doctor --check-model`，调用 OCR 自身的 `ocr llm test` 验证。
该选项会发送少量真实模型请求，可能产生费用；默认 doctor 不调用模型。
探测通过为 `ready`，失败为 `model_check_failed`。

eval 失败时，本机终端显示由限长 stderr 前缀识别出的固定错误分类与处理提示。
不回显原始供应商文本或凭据，也不将这些本机提示写入服务端审计摘要。
需要供应商详细诊断时直接在本机执行 `ocr llm test`。失败仍拒绝推送；
模型可用也不等于客户端已达到 `host_verified`。
