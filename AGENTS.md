# go-starter — Agent 须知

这是一份索引：命令、最容易违反的硬规则、改哪类代码前读哪篇文档。第一次接触项目先读
[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)（结构和依赖方向，几分钟读完）。

## 改哪类代码前读哪篇

| 要做的事 | 先读 |
|---|---|
| 新增一个资源（新表，后台或前台） | [`docs/agents/generator.md`](docs/agents/generator.md) |
| 新增/删除业务模块、跨模块协作、改 `internal/app/` | [`docs/agents/modules.md`](docs/agents/modules.md) |
| 设计表结构、写 migration、写 Repository、加缓存、集成测试 | [`docs/agents/database.md`](docs/agents/database.md) |
| 需要多步写操作原子提交 | [`docs/agents/transactions.md`](docs/agents/transactions.md) |
| 发布/消费事件、定时任务 | [`docs/agents/queue.md`](docs/agents/queue.md) |
| 改接口（`api/openapi.yaml`、`api/admin.yaml`）、handler、错误码、中间件 | [`docs/agents/http.md`](docs/agents/http.md) |
| 鉴权、给接口加登录保护、密码与令牌、前后台两套身份体系 | [`docs/agents/auth.md`](docs/agents/auth.md) |
| 写给客户端（App、小程序、Web）的接入说明：请求头、令牌保存、登录步骤、401/429/5xx 处理 | [`docs/agents/http.md`](docs/agents/http.md) 的"客户端请求头""客户端约定"、[`internal/modules/user/docs/user.md`](internal/modules/user/docs/user.md) 的"客户端接入" |
| 前台用户与登录（微信等第三方登录、会话、注销、业务怎么扩展用户） | [`internal/modules/user/docs/user.md`](internal/modules/user/docs/user.md) |
| 后台员工、角色权限、操作日志、应急恢复 | [`internal/modules/staff/docs/staff.md`](internal/modules/staff/docs/staff.md) |
| 文件上传（直传对象存储、上传用途、头像、后台员工上传）、清理、接对象存储服务商 | [`internal/modules/file/docs/file.md`](internal/modules/file/docs/file.md) |
| 会员（级别、会员卡与订阅、授予与免费试用）、订单与支付，业务模块查会员级别、请求发放会员、监听级别变化 | [`internal/modules/billing/docs/billing.md`](internal/modules/billing/docs/billing.md) |
| 开通支付渠道：微信支付、支付宝、小程序虚拟支付、Apple 各自在外部平台、环境变量、后台和客户端要配什么，怎么验收 | [`internal/modules/billing/docs/channels-setup.md`](internal/modules/billing/docs/channels-setup.md) |
| 后台前端（`web/admin/`）、改 `api/admin.yaml` 后生成客户端、后台页面的文案与交互规范 | [`docs/agents/admin.md`](docs/agents/admin.md) |
| 改架构图（`docs/diagrams/`），或改了图里画的模块、依赖、进程拓扑 | [`docs/agents/diagrams.md`](docs/agents/diagrams.md) |
| 日志、指标、tracing、健康检查 | [`docs/agents/observability.md`](docs/agents/observability.md) |
| 调用大模型（`Infra.LLM`）：生成文案、摘要、分类 | [`docs/agents/llm.md`](docs/agents/llm.md) |
| 配置、Dockerfile/compose、裸机部署与发布（`render.sh`、`release.sh`、`install.sh`、`rollout.sh`）、CI、依赖版本 | [`docs/agents/deploy-ci.md`](docs/agents/deploy-ci.md) |
| 创建业务项目、开发业务模块、需要改 starter | [`docs/agents/project.md`](docs/agents/project.md) |
| starter 发版与业务项目升级 | [`docs/agents/upgrade.md`](docs/agents/upgrade.md) |
| 检查失败怎么办、改完跑什么、任务结束时的摩擦回顾、文档和提交规范 | [`docs/agents/workflow.md`](docs/agents/workflow.md) |
| 写提案、审核提案或代码（只报阻塞项，复审只核对上一轮） | [`docs/agents/workflow.md`](docs/agents/workflow.md) 的"提案的写法与审核" |
| 遇到环境、工具或检查的问题（按需读） | [`docs/agents/known-friction.md`](docs/agents/known-friction.md) |

选型及理由见 [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) 的"技术选型"；规划写在本地的 `docs/proposals/`
（不入库，见 workflow.md 的"文档"）。

## 命令

```bash
go build ./... && go test ./<改动的包>/...   # 每改一次就跑，秒级
make run-local                              # 本地完整服务；首次输出临时密码，保留数据库和已有密码
go test ./internal/archtest/                 # 依赖方向，秒级
go test ./...                                # 全部单元测试 + 架构测试 + 注册完整性测试
make ci                                      # 本地复现 CI 主流程（要求改动已提交）
make test-integration                        # 真实 Postgres 上的测试，需要 Docker、Podman 或 socktainer
make check-modules                           # 对每个模块演练删除，约 1 分钟
make remove-modules M="user"                 # 真实删除模块并记录 starter-removed.yaml
make starter-upgrade VERSION=<tag>           # 升级 starter；手动事项完成后加 CONTINUE=1
make release VERSION=<tag>                   # starter 发版：从 changelog 推出 tag 说明并打 tag，不推送
make generate                                # 改了 api/openapi.yaml 之后
make doc-impact                              # 列出可能受改动影响的文档，逐篇核对
make outdated                                # 列出能升级的版本（只读）
make upgrade                                 # 兼容范围内升级依赖，之后按 deploy-ci.md 看 changelog
make setup                                   # 安装提交钩子
go run ./tools/gen check|plan|apply <描述文件> # 新增一个资源（新模块），见 generator.md
```

## 硬规则

1. **检查失败时修代码，不修检查。** 不改测试期望值来让它通过，不往
   `internal/archtest/exceptions.go` 加例外，不加 `//nolint`，不改受保护文件（清单见
   [`docs/agents/workflow.md`](docs/agents/workflow.md) 的"规则变更的标记"）来放宽检查，
   不用 `--no-verify`。认为检查本身错了，就停下来向用户说明理由，由用户决定。
2. **依赖方向由 `go test ./internal/archtest/` 强制**：domain 只依赖标准库、`kit` 和本模块 `events`，模块之间
   不互相 import，`platform` 不认识模块，模块只读写自己登记的表。完整规则见
   [`docs/agents/modules.md`](docs/agents/modules.md) 的"依赖规则"，报错里写明改法。
3. **新增/删除模块时组合根只改 `internal/app/modules.go`、`migrate.go`、
   `module_configs.go`**（外加只属于这个模块的 `adapters_*.go`、`capabilities_*.go`，文件名里要有模块名这一段；spec、
   migration、模块目录和后台页面随模块增删），不改 `cmd/*/main.go`。
   每个模块在 `modules.go` 里只占固定的几行，变量名是 `<m>M`。完整步骤见
   [`docs/agents/modules.md`](docs/agents/modules.md)。
4. **spec-first**：接口先改 `api/openapi.yaml`（后台改 `api/admin.yaml`，每个操作还要写
   `x-permission`；operation 必须带模块的 tag（根 tag 或它的子 tag），请求字段约束必须同时写
   `x-oapi-codegen-extra-tags`），再 `go generate ./...`，最后改 handler。
   不手写业务路由，不手改 `api.gen.go`。
5. **业务错误用 `errs.New(kind, code, message)`**，Code/Message 会原样返回给客户端，
   不能带内部细节；只在模块内部使用的错误用 `KindInternal`。
6. **Repository 一律经 `handle.Resolve(ctx)` 取连接**，多步写操作用
   `UnitOfWork.Run` 包起来，入队必须在同一个事务里。竞态敏感的判断写进同一条 SQL。
7. **事件的 `Kind()` 和 JSON 字段名发布后不能改**，消费方必须幂等。
8. **每个 bug fix 带一个改动前失败、改动后通过的测试。** 改了哪块代码，同一个改动里
   更新对应的 `docs/agents/` 文档：照最终代码写，跑 `make doc-impact` 把列出的文档逐篇
   核对；文档里引用的路径和标识符必须存在（`scripts/check-docs.sh`）。
9. **只在用户明确要求时才创建 commit。**
10. **修根因，不打补丁。** 新增或修改模块、组合根、通用工具前读
    [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) 的"长期演化与项目防腐"。问题来自边界划错、名字与
    职责不符、重复事实或半成品能力时，修正架构本身，不加局部特例、绑定检查或解释性注释；优先增加声明或
    使用公开扩展点，不给特定模块增加通用工具的专用分支或豁免；跨边界的模型和错误由 `internal/app`
    适配器翻译。
    **修复审核意见或缺陷时，优先从整体找根因，而非补丁**：先问这个问题属于哪一类、同类还有哪些，是否
    来自同一个设计捷径（用本地快照代替权威事实、先读后改没有原子性、预留了没有调用方的能力、外部契约
    没写全）；能删掉捷径就删，不在出错的那一个分支、那一种交错上加条件。用按问题原样构造的测试证明修复
    （恢复旧代码时失败），一次修掉同类问题，而不是等下一轮审核换个时序再报。
11. **委派只跑相关检查，全量在交付前跑一次；审核只报阻塞项；开放式审查只在用户要求时做，结论不进当前范围。**
    见 [`docs/agents/workflow.md`](docs/agents/workflow.md) 的"改完先跑什么""提案的写法与审核"。

其它约定，各在一处写全：

- 项目特有的规则、模块清单与链路写在 `AGENTS.project.md`、`docs/PROJECT.md`，不写进 starter 的通用文件；
  业务项目只改 `starter-shared.txt` 列出的共享文件，不改其余 starter 文件，临时补丁登记 `project/starter-patches.md`——见
  [`docs/agents/project.md`](docs/agents/project.md)；
- 发现的债务当次处理不了，先记下来：starter 的记进 [`docs/agents/known-friction.md`](docs/agents/known-friction.md)，
  业务项目自己的记进 [`project/known-friction.md`](project/known-friction.md)（`docs/agents/` 归 starter，升级时会被覆盖）；
- 涉及外部版本、merge、状态恢复、删除或权限的高风险改动，先列关键不变量并写持久测试——见
  [`docs/agents/workflow.md`](docs/agents/workflow.md) 的"高风险改动的任务拆分与验收"；
- 提案和既有设计是输入不是定论，实施前按当前原则重新判断——见 [`docs/agents/workflow.md`](docs/agents/workflow.md)
  的"文档"。

## 语言与风格

文档、代码注释、commit 信息用中文；代码标识符、文件路径、命令保持英文。默认不写注释，
只在"为什么"不明显时写一行，不写"改了什么、修的是哪个问题"。
