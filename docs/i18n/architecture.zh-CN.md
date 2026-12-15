# 运行时架构

本文描述当前已经存在的代码。目标产品决策记录在 [ADR 0001](../adr/0001-product-baseline.md)，实现顺序见[仓库中的中文开发路线图](development-roadmap.zh-CN.md)（贡献者文档）。

面向调用方的模型和阅读路径见[核心概念](../concepts.md)及[文档目录](../README.md)。[README 架构图](../../README.md#target-architecture)包含规划中的组件；[快速开始流程图](../getting-started.md#evaluation-flow)展示已经实现的评估闭环。

核心评估模型不依赖特定场景。调用方提供 Scene、策略和 JSON 评估上下文，评估器提交检查和证据，调用方使用记录下来的决策。生产交付与恢复是首批参考集成场景。

## 扩展入口

要补充 Run 的变更信息或查询绑定候选资源，可配置 [Scene HTTP 插件](../extensions.md#optional-run-context-plugins)。
要接入新的数据库驱动，可在编译时[注册驱动](../../storage/driver/driver.go)。
身份、授权、交付和可观测性适配器仍在[设计阶段](../extensions.md#planned-providers)。

## 运行时

`cmd/open-guardrail` 将执行委托给 `internal/servercmd`，由其解析启动参数并创建感知进程信号的上下文。`internal/config` 加载严格校验的 YAML 和环境配置。`internal/bootstrap` 连接存储，按配置模式应用或验证迁移，然后打开 HTTP 监听端口。`internal/adapters/httpapi` 实现生成的标准库 HTTP 服务端接口，提供诊断、管理和运行时 API、OpenAPI 和内置资源。`cmd/guardrailctl` 委托给 `internal/ctlcmd`，后者只通过 HTTP 通信。

`api/openapi/openapi.yaml` 是公开 HTTP 模型、路由接口和 Go 客户端的来源。生成代码会提交到仓库，并检查是否与契约发生漂移。生成路由不替代授权和完整请求校验：HTTP 适配器仍负责源、CSRF、凭据、请求体大小和未知字段检查。请求体必须是 UTF-8 JSON 对象，每一层嵌套的键均不得重复；包括转义后代表同一个键的写法，都会在应用命令执行前被拒绝。最外层 HTTP 中间件为每个响应生成不透明的跟踪标识；错误响应重复该标识，不返回内部错误细节。

存储初始化截止时间为 30 秒，就绪查询为 2 秒。收到 SIGINT / SIGTERM 后，服务允许 10 秒排空 HTTP 请求，再关闭存储。只有数据库结构准备就绪后，才打开监听端口。

## 存储

应用恰好选择一个后端。`internal/adapters/storage/sqlite` 使用纯 Go 驱动、WAL、外键和有界的繁忙等待超时；`internal/adapters/storage/postgres` 通过 database/sql 使用 pgx，并限制连接池大小。`internal/adapters/storage` 管理生命周期和从 `migrations/sqlite` 或 `migrations/postgres` 嵌入的 Goose 迁移。编译进服务的扩展通过 `storage/driver` 注册连接工厂、迁移文件系统、方言和冲突处理。共享仓储依赖这些操作，不直接依赖某个扩展或其第三方驱动。

驱动注册表负责选择后端和迁移方言。选择失败时不会自动回退到 SQLite。共享仓储实现通用 SQL，驱动包处理各数据库的差异。

设置 `database.migrations: auto` 时，服务启动会应用内置迁移。使用 `external` 时需要预先准备数据库结构。详见[数据库初始化](../configuration.md#schema-migration-mode)。

两种驱动都只支持每个数据库运行一个服务实例。能力接口返回 `multiInstance: false`，不暴露连接信息和数据库拓扑。共享部署计划见[路线图](development-roadmap.zh-CN.md)。

## 明确的实现范围

管理 UI 是内嵌静态页面，不需要前端构建。独立部署和可信操作者模式的区别见[访问指南](access.zh-CN.md)。

Scene 设置保存在 `scene`，Policy 元数据保存在 `policy`。可编辑草稿和已发布内容都保存在 `policy_revision`。`internal/domain/spec` 负责文档校验、规范 JSON 和摘要。草稿可以在校验前保存；发布会校验并冻结修订。激活是独立的比较并交换更新。草稿编辑以最后一次写入生效的语义更新同一修订行。键、约束和初始化见 [ADR 0002](../adr/0002-persistence-model.md)。

`internal/application/spec.Service` 校验和规范化文档，并为 Scene 初始化和修订发布准备请求身份。HTTP 处理器调用这个服务。存储端口接受准备好的命令，保持 Project / Scene / Policy 加锁顺序、已审阅草稿的精确比较、幂等重放检查和原子审计写入。文档校验不再需要持有数据库写锁；发布时间仍通过延迟调用的应用时钟，在取得必要持久化锁后采样。

运行时 API 在创建 Run 时冻结选定的 Spec 和操作上下文 `changeSet`。提交评估时必须使用绑定该 Run 的凭据。详见 [Run 与提交](runs.zh-CN.md)。

该服务未内置内部平台依赖、Provider 凭据、私有端点或遥测。公开 API 由 `api/openapi/openapi.yaml` 描述。

## 构建选择

公开模块路径为 `github.com/alibaba/open-guardrail`，与[规范源码仓库](https://github.com/alibaba/open-guardrail)一致。

当前发布矩阵包括 Linux / macOS 的 amd64 / arm64。两个命令均关闭 CGO 构建。共享后端集成测试基线为 PostgreSQL 17。Docker 是可选打包工具，解压后的二进制可以直接在宿主机运行。

代码使用 Go 1.27.5；`/livez` 检查进程存活，最小化的 `/readyz` 检查依赖就绪。匿名版本 / 能力发现不包含提交哈希和依赖详情。

## 请求执行预算

HTTP 处理器获得 10 秒上下文截止时间，位于服务端 15 秒套接字读写超时之内。仓储调用把上下文传递给 `database/sql`，限制连接池和行锁等待；客户端更早的取消或截止时间会保留。

取消是协作式的：处理器不会在分离的 goroutine 中继续运行，写入仍保持原有原子事务及幂等重试行为。存储取消映射为现有的不可用响应；写入结果不确定时，调用方应使用相同幂等键重试。

## 持续集成

仓库工作流同时针对一次性 PostgreSQL 和 SQLite 运行共享测试，并检查前端、Python 集成、生成的 API 客户端、依赖清单及发布归档。源码目录中的工作流为 `.github/workflows/ci.yaml`。原生归档包含[开发指南](../development.md)和[发布验证](../releases.md)，但不包含仅供源码使用的 CI 配置。

部署环境特定的运行器设置属于集成平台，位于公开源码发行内容之外。
