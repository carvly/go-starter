# 业务模块：新增、删除、跨模块协作

事实来源：`internal/app/`、`internal/archtest/boundaries_test.go`、`tools/starter/`、`internal/modules/*/module.go`

改 `internal/modules/` 或 `internal/app/` 之前读这篇。

## 模块的形状

每个业务模块是 `internal/modules/<m>/` 下的一个目录，内部按职责拆子包：

```
internal/modules/<m>/
  module.yaml        web_paths：前端页面、路由和 E2E 的唯一归属声明
  migrations/        本模块独立编号的数据库迁移
  migrations.go      迁移源：`var Migrations = migrate.Source{Name: "<m>", FS: ...}`，组合根和集成测试都用它
  module.go          对组合根暴露的唯一入口：Deps、Module、New，以及按需实现的扩展点方法（见"组合根"的两张表）
  domain/            实体、错误（errs.New）、端口接口（ports.go）、Service、单元测试
    domaintest/      内存 fake + Repository 契约测试（RunRepositoryContract），只能在测试里导入
  postgres/          Repository 的 Postgres 实现 + 跑契约测试的集成测试
    tables.go        本模块拥有的表（见 database.md 的“表归属”）
  httpapi/           前台 handler、routes.go（操作级中间件清单）、oapi/（从 api/openapi.yaml 按 tag 生成）
  adminapi/          后台 handler，oapi/ 从 api/admin.yaml 生成（见 http.md 的“后台接入面”）
                     httpapi/ 和 adminapi/ 至少有一个（staff 和生成的纯后台模块只有 adminapi/）
  events/            （可选）对外公开的事件契约，只有纯数据类型
  jobs/              （可选）river worker 薄适配
  docs/              （可选）只属于本模块的说明（如 user/docs/user.md），随模块一起删除
```

参考实现：

- `internal/modules/user/`：前台用户（后台的用户管理由生成器生成），提供前台鉴权中间件（用法见
  [auth.md](auth.md) 的"给操作加鉴权"）；发布 `user_deleted` 事件并在自己的 `jobs/` 里编排
  各模块的清理（`AddDataCleaner` 扩展点，见下面"跨模块协作"），还有定时清理过期行的
  `PeriodicJobs()`；
- `internal/modules/staff/`：后台接入面（`adminapi/`）、提供后台鉴权（`AdminGuard`）、
  子命令（`Commands()`）和定时任务（`PeriodicJobs()`）；
- `internal/modules/billing/`：前台与后台共用一个 domain Service，Repository fake / Postgres 跑同一套后台只读契约，
  前端 feature、路由和 E2E 都由 `module.yaml` 的 `web_paths` 归属。

### 命名

模块名 `<m>` 是唯一的命名来源（`docs/ARCHITECTURE.md`"名字一致"），新模块照这张表取名：

| 标识 | 规则 | user | staff |
|---|---|---|---|
| 目录 / 包 | `internal/modules/<m>` | `user` | `staff` |
| 组合根变量 / 字段 | `<m>M` / `Modules.<M>` / `moduleConfigs.<M>` | `userM` | `staffM` |
| 配置段 / 环境变量前缀 | `<m>:` / `<M>_*` | `user:` / `USER_*` | `staff:` / `STAFF_*` |
| 迁移源 | `migrate.Source{Name: "<m>"}`（版本表 `schema_migrations_<m>`） | `user` | `staff` |
| 定时任务 kind | `<m>_<动作>` | `user_cleanup` | `staff_audit_cleanup` |
| 日志前缀 | `<m>: ...` | `user:` | `staff:` |
| spec tag | 资源名，经模块 `oapi/config.yaml` 的 `include-tags` 归属模块；操作多时可加子 tag 分组（`include-tags` 同时列出，见 http.md 的"子 tag"） | 前台 `user`、后台 `users` | 后台 `staff` |

例外：HTTP 路径按能力或资源命名（前台登录在 `/v1/auth/*`，员工登录在 `/admin/v1/auth/login`）；
外部系统的凭证按外部系统命名（`WECHAT_*`、`ALIYUN_SMS_*` 由 `user.LoadConfig` 认领）；事件 kind 按事件命名
（`user_deleted`）。

为什么拆子包而不是一个模块一个包：Go 的包边界由编译器免费强制（domain 无法访问
postgres 的未导出内容、不能循环 import），`internal/archtest` 只需要补编译器管不到
的规则。

## 依赖规则（由 `internal/archtest` 强制，违反时 `go test ./...` 失败）

1. `modules/<m>/domain` 只能依赖标准库（ID 用标准库的 `uuid`）、`internal/kit/*`、
   本模块的 `events`。需要数据库、缓存、队列等能力时，在 domain 里定义窄接口，
   由本模块的 `postgres/` 或 `internal/platform` 实现，在 `module.go` 里注入。
2. 模块之间不能互相 import。唯一例外是其它模块的 `events` 包（公开契约）。
3. 只有 `internal/app` 可以导入模块；`internal/app` 只能被 `cmd/*` 导入。
4. `internal/platform/*` 不认识任何模块；`internal/kit/*` 只依赖标准库。
5. `events` 包只依赖标准库。
6. `domaintest`、`uowtest` 这类测试替身包只能在 `_test.go` 里导入。
7. 模块只读写自己在 `postgres/tables.go` 登记的表，模块的表之间没有外键
   （`internal/archtest/tables_test.go`，详见 [database.md](database.md) 的“表归属”）。
8. 接入包（`httpapi`、`adminapi`、`jobs`）只能经本模块的 Service 读写数据：不能 import
   本模块的 `postgres`，源码里也不能引用 `domain` 里名字以 `Repository` 结尾的接口
   （`internal/archtest/entry_test.go`）。handler / job 的构造函数只接收 `*Service`。
9. 出站 HTTP 一律经 `internal/platform/httpclient`：运行时代码（`internal`、`cmd`，不含测试）不能引用 `http.Client`、
   `http.DefaultClient`、`http.DefaultTransport`、`http.Get`/`Head`/`Post`/`PostForm` 和 `otelhttp.NewTransport`
   （`internal/archtest/outbound_test.go`，原因见 [observability.md](observability.md) 的"tracing"）。

例外只能登记在 `internal/archtest/exceptions.go`，必须写理由和到期日；新增例外属于
规则变更（见 [workflow.md](workflow.md)）。

## 跨模块协作

**同步查询**（业务模块要读 user 的公开用户资料）：

1. 消费方在自己的 domain 里定义窄接口，只声明需要的 ID 和返回值；
2. 在 `internal/app/adapters_<消费方>_<提供方>.go` 里用提供方的 Service 实现它，并把
   提供方的错误翻译成消费方自己的错误；
3. 在 `internal/app/modules.go` 里把适配器传进消费方的 `Deps`。

窄接口按"将来可以原样换成远程调用"来设计。下面几条在单体里同样有收益，拆分时只需换适配器，
消费方的 domain、测试都不动：

- **形状**：第一个参数是 ctx；参数和返回值只用消费方 domain 里定义的纯数据（基本类型、字符串 ID、
  `time.Time`，以及由它们组成的 struct、slice、map），不传函数、channel、接口值，也不返回指向提供方
  内部状态的指针——这样的签名可以直接序列化；
- **批量**：消费方要处理一组对象时，接口接收 ID 列表、一次返回（如 `GetPublicProfiles`），不在循环里逐个
  调用。本地调用时这是 N 次查询，远程时是 N 次网络往返；
- **查不到**：批量接口里缺失的 ID 不出现在结果中，由消费方决定怎么处理；单个查询返回消费方自己定义的错误。
  提供方的错误只在适配器里翻译，不穿透到消费方；
- **只读，且不在事务里调用**：跨模块同步调用只用于读。不在 `UnitOfWork.Run` 的闭包里调用跨模块接口：
  提供方的 Repository 经 `handle.Resolve(ctx)` 取连接，会悄悄加入消费方的事务，单体里看起来"读到了一致的
  数据"，拆分后这个保证就不存在了。需要的数据在开事务之前查好；要跨模块写，走下面的事件；
- **契约测试**：每个窄接口在消费方的 `domain/domaintest/` 里定义一套契约用例，写法与
  [database.md](database.md) 的"Repository 契约测试"相同；内存 fake 和 `internal/app` 里的适配器各跑一遍
  （适配器那一遍用真实的提供方 Service，归入集成测试）。拆分时远程客户端跑同一套用例。

不为"以后可能拆"在单体里加序列化、网络调用或通用 RPC 层，见下面"拆成独立部署的服务"的"明确不做"。

**一个事件牵动多个模块的写操作**：

1. 发布方在 `events/` 里定义事件，在同一个事务里入队（见 [queue.md](queue.md)）；
2. 编排放进一个独立模块，它定义自己需要的窄端口，
   由组合根用各模块的 Service 适配；业务规则写在它的 domain 里，
   `jobs/` 只做 river 适配；
3. 不要把编排塞进发布方或任一被写的模块的 domain：那会让它依赖另一方。

**发布方编排、各模块提供清理能力**（注销账号后各模块删掉自己存的这个用户的数据）：

1. 发布方（user）在 `events/` 里定义 `user_deleted`，在业务事务里入队；
2. worker 放在发布方的 `jobs/`、经它的 `RegisterJobs` 注册（模块删掉时 worker 随之消失）；
3. 被调用的模块实现 `user.DataCleaner`，全部模块构造完成后在 `modules.go`
   用独立一行 `userM.AddDataCleaner(memberM.UserDataCleaner())` 登记。登记本身不是
   构造依赖，删除任一模块时登记行随之删除；
4. 持有用户数据的模块每天分批清扫：经组合根适配器调用 `GetPublicProfiles`，删除已注销
   或已不存在用户的数据。清扫与即时清理共用同一个幂等实现。worker 怎么写见 [queue.md](queue.md) 的"消费"。

**注销前要提醒用户的事**（如未用完的付费会员时长）：user 定义 `domain.DeletionGuard`（只读，返回可确认或不可确认的事项），
组合根在 `internal/app/adapters_user_<模块>.go` 里用该模块的 Service 实现它，并在 `modules.go` 用独立一行
`userM.AddDeletionGuard(userBilling{billingM.Service})` 登记。删除该模块时登记行和适配器随之删除。

**业务模块的注册来源**（如邀请链接带来的注册）：模块提供 `SignupSources() []string`，组合根在 `modules.go` 用独立一行
`userM.AddSignupSources("<模块>", <模块>M.SignupSources()...)` 登记，不需要适配器；删除任一方时登记行随之删除。规则见
`internal/modules/user/docs/user.md` 的"注册来源与新用户"。

**入站事件**（多个发布方、唯一的消费方，如业务模块请求发放会员奖励，billing 发放）：

1. 消费方在自己的 `events/` 里定义事件契约（`internal/modules/billing/events/events.go` 的 `GrantRequested`），
   并在自己的 `jobs/` 里注册 worker；
2. 发布方只在自己的 domain 里定义端口（如 `RewardGranter`），在业务事务里调用它；**不 import 消费方**，连它的
   `events` 包也不 import；
3. 组合根在 `internal/app/adapters_<消费方>_<发布方>.go` 里实现这个端口：把参数翻译成消费方的事件，用
   `queue.Inserter.InsertTx` 在发布方的事务里入队。适配器只入队、不调用消费方的 Service，所以不是"事务里的跨模块同步调用"。

这样删除消费方时只删适配器，发布方换一个端口实现（如不发放的空实现）照样编译。契约由消费方定义，因为同一个事件有
多个发布方，契约放在任何一个发布方都不对。

**一个事件有多个模块关心**（如 billing 的 `billing_membership_changed`）：river 一个任务类型只有一个 worker，所以不让
各模块各自注册 worker，而是发布方在自己的 `jobs/` 里注册 worker，逐个调用组合根登记的监听方，与 `user.DataCleaner`
同一种做法。监听方实现发布方定义的接口（参数用发布方 `events` 包里的类型），在全部模块构造完成后用独立一行登记：
`billingM.AddMembershipListener(chatM.MembershipListener())`。任一监听方失败整体重试，每个实现都必须幂等。

判断用哪条：

- 只需要读另一个模块的信息 → 同步查询；
- 一个业务事件要按业务规则协调多个模块的写操作（扣库存失败要把订单收口）→ 事件 + 独立的
  编排模块；
- 发布方天然就是编排者，其它模块只提供互不相关的幂等能力（各删各的数据，没有跨模块的
  业务规则）→ 发布方编排 + 注入窄接口；
- 多个模块请求同一个模块做同一件事（发放奖励），由它定义契约 → 入站事件。

**新增持有前台用户数据的模块**时，要登记 `user.DataCleaner` 并提供每日清扫，
否则滚动部署或重试耗尽时可能留下已注销用户的数据。

## 新增一个模块

新模块以一张新表为中心时，用生成器（[generator.md](generator.md)），下面几步它都会做好。
手写时：

1. 建 `internal/modules/<name>/`（`module.yaml`、迁移目录 migrations 和 `migrations.go`、`domain/`、`postgres/`、`httpapi/` 或
   `adminapi/`（`oapi/config.yaml` 的 `include-tags` 写本模块的 tag）、`module.go`），形状见上面的"模块的形状"，结构参照
   生成器的产物或 `internal/modules/file`。`module.yaml` 没有前端页面时也要有（`web_paths: []`），删除和升级工具都读它；
2. 往 `api/openapi.yaml`（后台是 `api/admin.yaml`）加带 `tags: [<tag>]` 的操作和 schema，跑 `go generate ./...`。
   后台操作还要写 `x-permission`（见 [http.md](http.md) 的"后台接入面"），再
   `cd web/admin && pnpm gen:api` 更新前端客户端；
3. 在 `internal/app/modules.go` 里加：import 一行、`Modules` 字段一行、`buildModules`
   里构造一行（变量名固定为 `<m>M`）、返回值一行、注册切片里各一行；在
   `internal/app/migrate.go` 加 import 一行和迁移来源一行；模块有配置时在自己的包里定义 `Config` /
   `LoadConfig`，并在 `internal/app/module_configs.go` 加加载一行；
4. 写建表 migration（见 [database.md](database.md)），表名登记在 `postgres/tables.go`；
5. 按 [auth.md](auth.md) 的"给操作加鉴权"决定每个前台操作的身份（必须登录、登录可选、不读身份）和 spec 声明的门槛
   （`recent_auth`、`member`），后台操作写 `x-permission`；
6. `go test ./...`：`internal/app` 的测试会指出漏注册的模块、漏写 tag 的操作、没有
   worker 消费的事件、没登记的子命令和定时任务。

组合根只改 `internal/app/modules.go`、`migrate.go`、`module_configs.go`，以及按需新建的只属于这个模块的文件（跨模块
适配器 `adapters_*.go`、业务能力清单 `capabilities_*.go`），不改 `cmd/api/main.go`、`cmd/worker/main.go`。新建的文件名里要有
模块名这一段（`<前缀>_<m>[_<后缀>].go`，如 `adapters_billing_user.go`）：删除工具按这个规则找到它们（`tools/starter/plan.go` 的
`appModuleFileRe`），名字里没有模块名的文件删模块时会留下、build 失败。

## 删除一个模块

用 `make remove-modules M="<模块>"` 真实删除。`tools/starter` 统一计算依赖闭包、模块目录、
组合根适配器和 import 它的测试、spec tags 以及 `module.yaml` 的 `web_paths`；执行器删除这些路径、
组合根里的行、spec 操作和不再被引用的 schemas，再重新生成（含后台前端的 API 类型和路由树，没装依赖时先安装）并运行检查。`--dry-run` 只预览。
模块的场景指南写在它的 tag（根 tag 和子 tag）描述里，随这些 tag 定义一起删除；同一份 spec 里其他描述指向它的链接
（`[文字](#/<tag>)`、`[文字](#/<tag>/...)`）退化为纯文字，见 [http.md](http.md) 的"场景指南"。
依赖它的模块会一起删除：构造参数里引用了 `<m>M` 的模块依赖它；后台路由挂在它的路由下的模块依赖它（见下面的"前端文件的
归属"）；tag 下有声明 `member` 的前台操作的模块依赖提供会员的模块（`tools/modinfo` 的 `MembershipProvider`，见
[auth.md](auth.md) 的"给操作加鉴权"）；都推导不出的依赖（如 A 发布的事件只有 B 消费）在
`internal/app/modules.go` 里用可选的 `moduleRequires` 声明，没有这类依赖时不写这个变量（写法见 modules.go 顶部注释）。工具默认把模块名写入 `starter-removed.yaml`，
数据库里已有的表不会自动删除；所有实例部署后还要执行 `api queue cancel-orphans`。

### 前端文件的归属

`web_paths` 的每一项按路径段匹配（`modinfo.Owns`：`users` 覆盖 `users/…`，不覆盖同级的 `users-import.tsx`；以 `/` 结尾的
目录前缀照常匹配），各模块登记的路径不能相同，也不能一个是另一个的上级（`modinfo.WebOwners`）；每一项至少覆盖一个文件
（`modinfo.CheckWebPathsExist`），写错或文件改名后归属不会静默丢失。一个目录里有别的模块的
文件时（例如详情页的子页签，见 [admin.md](admin.md) 的"详情页的子页签"），只登记自己的具体文件，不登记整个目录。

后台路由的父子关系以生成的路由树 `web/admin/src/routeTree.gen.ts` 为准（`modinfo.RouteParents`；目录、扁平、混用的文件路由
写法都由生成器解析，工具不按文件名推算）。删除计划据此要求：

- 路由树与 `src/routes` 一致：新增或删除了路由文件却没有重新生成时报错，在 `web/admin` 里运行 `pnpm gen:routes`；
  不支持只有 `.lazy.tsx`、没有主文件的路由（项目开着 `autoCodeSplitting`，不需要手写）；
- 挂在某个模块路由下的路由文件必须登记在某个模块的 `web_paths` 里，否则报错——删除宿主时它删不到，生成器会把它改挂到
  上一层、类型检查照样通过，留下孤儿页面；
- 路由文件向上最近的有主祖先属于另一个模块时，前者依赖后者，删除宿主时一起删除（`modinfo.RouteDependencies`）。

`tools/starter` 的 `TestRepositoryWebOwnership` 对真实仓库跑这些校验，`go test ./...` 就能发现，生成器换了输出格式也会在这里失败。

删掉提供后台鉴权的模块（`modules.go` 的 `adminAuth()` 里引用的模块，即 staff；`tools/modinfo` 从代码解析）时，后台接入面整体
去掉：其它模块在 `adminRegistrars` 里的行和 `api/admin.yaml` 里的操作一并删除，它们的
`adminapi/` 代码保留但不再注册。没有鉴权的后台路由不能注册（`httpserver.NewAdmin` 会拒绝启动）。

`make check-modules` 对每个模块演练一次删除：删完必须 build/vet/test 全绿，后台前端的 typecheck
也要通过（后台接入面整体去掉时不检查类型，但仍重新生成路由树；`web/admin` 没装依赖时先按锁文件安装）；只删目录、
保留注册时 build 必须失败（防止退化成 `init()` 隐式注册）。

## 组合根

`internal/app` 是唯一知道"有哪些模块"的地方：

- `infra.go`：连接池、Redis、只入队的 river client 等连接类资源和可选的大模型客户端（`Infra.LLM`，见 [llm.md](llm.md)），按配置决定是否创建；
- `modules.go`：模块清单，显式构造，不用运行时注册表、反射或 `init()`；
- `adapters_*.go`：跨模块适配器，有跨模块同步调用或入站事件时新建（如 `internal/app/adapters_billing_user.go`：billing 的
  每日清扫经它查 user 的用户状态，微信 JSAPI 支付经它查用户的 openid）；
- `api.go` / `worker.go`：组装两个进程的组件列表，交给 `internal/kit/lifecycle` 统一启停；
- `listeners.go`：api 的监听 socket（socket activation 时继承 systemd 的 socket 并校验）和发 READY 前的依赖检查，见
  [deploy-ci.md](deploy-ci.md) 的"裸机发布"；
- `command.go`：`api <模块> <动作>` 子命令的入口，构建和 api 相同的 Infra 与模块，不启动 HTTP。

模块对组合根的扩展点，每种在 `modules.go` 里有一个注册切片，每个用到它的模块占一行：

| 模块方法 | 注册切片 | 用途 | 漏登记时谁发现 |
|---|---|---|---|
| `RegisterHTTP(*echo.Group)` | `httpRegistrars` | 挂载 spec 里本模块 tag 的操作 | `TestRoutes_MatchOpenAPISpec` |
| `RegisterAdminHTTP(*echo.Group)` | `adminRegistrars` | 挂载 `api/admin.yaml` 里本模块 tag 的后台操作 | `TestAdminRoutes_MatchAdminSpec` |
| `AdminContentSources() httpserver.ContentSources` | `adminContentSources` | 后台页面要直接访问的外部来源，加进后台 CSP（file 的直传地址和公开域名） | `TestAdminContentSources_EveryProviderRegistered` |
| `RegisterInternalHTTP(*echo.Group)` | `internalRegistrars` | 挂载 api 内部端口上的接口（`/internal/` 下，不进 spec，见 [http.md](http.md) 的"spec-first 流程"） | `TestInternalRegistrars_EveryProviderRegistered` |
| `RegisterJobs(*queue.Workers)` | `jobRegistrars` | 用 `queue.AddWorker` 注册 worker（同时记下 kind） | `TestWorkers_EveryEventKindHasWorker` |
| `Commands() []cli.Command` | `commandRegistrars` | api 二进制的子命令，名字是 `<模块> <动作>` | `TestExtensions_EveryExtensionIsRegistered` |
| `PeriodicJobs() []queue.Periodic` | `periodicJobRegistrars` | 定时任务（见 [queue.md](queue.md)） | 同上，并检查每个定时任务都有 worker |

另有三个由某一个模块提供的能力，`modules.go` 里各有一个返回切片的方法，按数量约束检查：

| 模块方法 | `modules.go` 里的方法 | 用途 | 数量约束 |
|---|---|---|---|
| `AdminGuard()` | `adminAuth()` | 后台的会话与权限检查（staff） | 有后台路由时不能为空，否则后台 server 拒绝启动 |
| `Identifier()` | `userIdentity()` | 前台用户的身份识别（user） | 最多一个；为空时前台请求都是匿名 |
| `Membership()` | `membership()` | 回答是不是会员（billing），供 spec 的 `member` 门槛用 | 有声明 `member` 的操作时恰好一个，否则可以为空 |

子命令的参数由命令自己用 `flag.NewFlagSet` 解析；结果写 `Run` 收到的 `out`（stdout），
日志写 stderr。命令不经过 HTTP 中间件，需要审计时自己记录。

模块对外只暴露 `Service` 或显式的窄能力（如 `user.Module.Middleware()`、`user.Module.Identifier()`），
Repository 不是任何公开字段。

模块给组合根的登记方法（如 user 的 `AddDataCleaner`、`SetSessionPolicy`、`SetCaptchaVerifier`）在全部模块构造完成后，用独立一行调用，
不带条件分支：`make remove-modules` 按行删除模块在 `modules.go` 里的引用（`tools/starter/modules_go.go`），多行的
`if` 删不干净。要按配置开关的能力由模块按自己的配置装配（如 `USER_SESSION_SLOT_LIMIT` 在 `user.New` 里启用内置
会话策略），组合根不读模块的配置。

## 拆成独立部署的服务：前置条件

现在是模块化单体，默认不拆。前台（`httpapi/`）和后台（`adminapi/`）共用同一个模块的 Service，只分
接入包：不另起一个后台服务直连同一个库，那样会绕过拥有缓存的 Service，库存、金额、幂等这些规则要写
两份。将来拆服务按业务模块拆，不按前台、后台拆，前台和后台各自变成调用业务服务的薄接入层。

只有出现以下信号之一才考虑拆分：某个模块需要单独扩缩容、
不同团队的发布节奏互相阻塞、某个模块的故障必须和其它模块隔离。“代码多了”不是理由。

已经由检查保证、拆分时不用再处理的：模块之间不互相 import（`internal/archtest`）、
不读写对方的表也没有跨模块外键（表归属检查）、跨模块同步调用都经消费方定义的窄接口
（换成远程实现时 domain 不用改）、事件契约只依赖标准库（`events/`）。

迁移已按模块独立编号并使用独立版本表；拆库时把模块的表和对应版本表一起迁移，platform
迁移在每个库各执行一份。

拆分前必须先改的（现在不预先实现，出现信号再做）：

| 现状 | 拆分前要改成 | 位置 |
|---|---|---|
| 同步调用由组合根用对方的 Service 适配 | 远程客户端（oapi-codegen 按 tag 生成 client）：超时、只重试幂等请求、传播 trace（traceparent）、把远端错误翻译成消费方的错误；跑消费方已有的窄接口契约用例（见上面"跨模块协作"） | `internal/app/adapters_*.go` |
| river 只在同一个库里投递 | river 继续做本服务的 outbox，新增 relay worker 转发到外部 MQ | [queue.md](queue.md) 的“外部消息队列” |
| 会话令牌只有 user 服务能校验（按摘要查会话表） | 拆出去的服务不查会话：用网关鉴权（`USER_AUTH_MODE=gateway`），只验 ES256 的身份断言；凭据识别、cookie 的 CSRF 检查和失效清除在 platform，拆出去的服务同样执行 | [auth.md](auth.md) 的"网关鉴权" |
| 一个组合根装配全部模块 | 每个服务一个显式的组合根（`modules.go`），不在运行时自动判断对方在本进程还是远程 | `internal/app/modules.go` |
| 前台会话校验每个请求查 `user_sessions` | 已实现网关鉴权：网关子请求 user 服务内部端口的校验端点，换成断言转给各服务，结果不缓存，user 服务不可用时带令牌的请求 503。拆分时把网关 `/_auth` 的 upstream 指向 user 服务的内部地址；拆出去的服务在自己的组合根里把 `httpserver.NewGatewayIdentifier` 交给 `httpserver.Deps.UserIdentifiers`，把 `apispec.ParseAPIOperations` 的结果交给 `httpserver.Deps.Operations`，必须登录的操作挂 `httpserver.NewRequireUser`（† 操作和会员操作的门槛由前台 server 按声明检查，注册了会员操作的服务另需远程的 `httpserver.Membership`），生成器和 archtest"恰好一个模块提供前台登录"的规则随之重新设计 | [auth.md](auth.md) 的"网关鉴权"、[deploy-ci.md](deploy-ci.md) 的"网关鉴权" |

明确不做：运行时服务注册表 / 自动识别本地或远程调用、能在 river 和外部 MQ 之间切换的
通用事件总线、为了“以后可能拆”让单体也走远程语义。本地调用和远程调用的事务、失败模式、
延迟都不同，把差异藏起来只会让问题更晚暴露。
