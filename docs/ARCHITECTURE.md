# go-starter 架构概览

事实来源：`internal/app/modules.go`、`internal/archtest/boundaries_test.go`、`internal/platform/`、`internal/kit/`

第一次了解这个项目时读这篇：它回答"代码是怎么组织的、依赖往哪个方向走、哪些能力已经
实现"。要改某一类代码时，读 [`AGENTS.md`](../AGENTS.md) 链接的 `docs/agents/` 主题文档；
分层、模块和运行时的示意图在 `docs/diagrams/`（浏览器打开），画法约定见
[`docs/agents/diagrams.md`](agents/diagrams.md)。

## 目标

生产级 Go 后端 starter：把鉴权、缓存、可观测性、部署、多实例 worker 协调这类几乎每个
新后端服务第一周都要回答一次的问题提前决定好，并给出最小可用的实现。判断要不要放进来
有两条标准：是不是几乎每个服务都要回答；放进来之后是不是仍然只需要改几行配置或照抄
一个例子。

## 设计原则

| 原则 | 含义 | 落点 |
|---|---|---|
| 边界清晰 | 一个功能的代码集中在一个模块目录；模块之间单向依赖 | `internal/modules/<m>/`、依赖方向 |
| 约定尽可能机器校验 | 依赖、归属、生成一致性等客观规则由工具检查，报错写明正确做法；语义复用、适度抽象等判断由评审和 Agent 自检覆盖 | `internal/archtest`、`internal/app` 的注册测试、`scripts/check-*.sh` |
| 文档按需可取 | 每次只读一份短索引，按任务链接到主题文档；文档描述现状，规划只写在本地提案里、不入库也不被引用 | `AGENTS.md`、`docs/agents/`、`scripts/check-docs.sh` |
| 显式优于隐式 | 依赖关系可以靠"跳转到定义"追到底：不用反射、`init()` 注册、`context.Value` 传业务依赖、按字符串运行时查找 | `internal/app/modules.go`、构造函数注入 |
| 能力和启用分开 | starter 把同一类的可插拔能力做全（登录入口、第三方集成等），每个项目按真实业务只启用用到的；启用由配置决定，没配就不启用 | `internal/config` 的启动校验、`docs/agents/deploy-ci.md` 的"配置" |

局部性的价值是检索精度（一个关键词只落在一个模块里，改动影响范围可预测），不是节省上下文。
检查越多，越要防止"让检查通过"代替"让代码正确"，所以规则本身也受保护（见
[`docs/agents/workflow.md`](agents/workflow.md)）。

### 长期演化与项目防腐

这些约束适用于每次模块、组合根、通用工具和规范的设计。目标不是追求机制代码最少，而是把分散、隐式、
重复的复杂度改成集中、显式、可测试的复杂度。评价设计时既看第一次实现，也看模块和升级次数增加后
变化落在哪里。

- **先修架构，再考虑补丁**：发现问题先找根因属于哪一类——边界划错、名字与职责不符、同一事实有两份、
  能力只做了一半——修正根因，让同类问题不再出现。局部特例、额外检查、解释性注释、兼容分支都是补丁，
  只在修正根因的代价明显不成比例时使用，并登记到 `docs/agents/known-friction.md`（业务项目自己的记进 `project/known-friction.md`）等待收敛；
- **边界先行**：顺序是模块边界 → 文件与数据归属 → 公开契约 → 通用工具 → 检查机制。检查只能证明
  边界未被破坏，不能代替边界设计；发现两方需要频繁修改同一文件时，先调整边界或扩展点；
- **事实唯一，声明优先**：归属、模块能力和依赖只有一份声明，工具和检查从声明与实际代码推导。能推导出来
  的第二份事实直接删除，不加检查去绑定两份事实，也不用会与代码漂移的豁免标志代替事实。新增模块应只
  增加声明和组合根的固定接线；通用工具需要 `if/switch`、专用删除规则或升级例外时，先重新审视边界；
- **名字一致**：一个概念在目录、包名、配置段与环境变量前缀、迁移源、任务 kind、日志前缀里用同一个名字
  （模块名）；HTTP 路径按能力或资源命名，外部系统凭证按外部系统命名。名字与职责不符时改名，不靠注释
  解释对应关系；
- **能力完整，不留半成品**：starter 可以提供暂无模块使用的能力，也可以预留扩展点。预留的空位必须同时
  满足：链路接通（从入口到实现每一段都能传递，只差具体实现）、不可误用（声明支持却没接通时明确报错）、
  形状有依据（来自标准或真实需求）、有替身实现的测试证明能走通。做不到就接通或删除；
- **只表达真实状态**：流程和状态机只覆盖实际存在的阶段，不为假想需求预建插件系统、通用事件总线或
  流程框架；
- **共享最小化，控制合并面**：来源文件明确唯一修改方，双方都修改的才共享，派生文件从来源重新生成。
  starter 与业务项目都会改的文件（组合根、两份 spec 等）决定每次升级的冲突量，要持续收窄：新能力优先做成
  模块内声明或公开扩展点，不往共享文件里加需要业务项目跟着改的行；必须改共享文件时，在升级说明里写清冲突
  怎么解；同一个共享文件在升级中反复冲突，说明它承担了过多事实，按"边界先行"调整边界；
- **兼容成本按真实下游评估**：没有线上数据和下游项目时直接改到目标形态，不做兼容层；有了之后，迁移源名、
  任务与事件 kind、配置项、HTTP 路径这些持久化或对外的标识变更必须带升级路径。

项目防腐包括两层：

1. **文件边界**：上游 starter 与业务项目各有明确的修改范围，starter 升级不能覆盖项目所有的内容；
   项目需要的能力优先经配置和公开扩展点接入，本地修改上游文件只能是登记在案、等待上游吸收的临时措施；
2. **语义边界**：业务 domain 只定义自己的模型和窄端口，跨模块能力由 `internal/app` 适配器连接并翻译
   模型和错误。业务 domain 不依赖对方的 Repository、数据库表、HTTP 生成类型或内部实现；公开事件和
   扩展点是稳定契约，内部重构不应要求业务模块跟着修改。

防腐不等于给所有调用再包一层：模块端口和组合根适配器已经是边界，没有模型、状态或错误语义差异的简单
调用不新增转发层。每次改动同时考虑接入、测试、删除和升级，而不只考虑功能能否运行。

### Go 模块与数据边界

- 非公开实现放在 `internal/`，但 `internal/` 只限制仓库外导入，模块间边界仍由 `archtest` 保证；
- 模块是围绕业务能力组织的垂直切片。组合根是唯一知道完整模块清单并连接模块的地方，platform 不含
  业务模块特例；
- 接口由消费方按需定义，只包含真正使用的方法。跨模块同步调用使用消费方端口和组合根适配器，不在业务
  包内实例化其他模块的具体实现；
- `httpapi`、`adminapi`、`jobs` 调用本模块 `domain.Service`；`postgres` 实现 domain 定义的 Repository
  端口；`module.go` 显式构造并注入具体实现。domain 不 import 具体 postgres 实现；
- 每张业务表只有一个所属模块，其他模块不得直接读写、Join 或建立跨模块外键。多步写操作有明确的
  `UnitOfWork` 边界，事件与业务写入在同一事务入队；
- 数据库存储结构不得绕过 OpenAPI 直接成为 HTTP 契约。请求和响应以 spec 为准，由生成类型和 handler
  完成边界转换；不强制增加 PO/DO 双层模型，只有存储结构与领域语义确实不同才增加转换；
- 使用显式构造函数、`Deps` 和 `Config` 表达依赖，必需依赖不能藏进可选参数。Functional Options 只适合
  少量真正可选的配置，不用于掩盖依赖过多或规避必要的签名变化；
- 优先组合，谨慎使用结构体嵌入，不因嵌入意外扩大模块的公开方法面。

### 后台前端边界

Feature 划分、状态位置和类型契约规则见 [`docs/agents/admin.md`](agents/admin.md) 的"Feature 与状态边界"。

### Agent 编写代码前自检

1. **归属**：代码是否有唯一所属模块？是否把业务特例写进了 platform 或通用工具？
2. **Go 依赖**：是否跨模块直接 import？接口是否由消费方定义？domain 是否接触具体存储实现？
3. **数据边界**：是否直接读写其他模块的表？是否让存储结构绕过 OpenAPI 成为 HTTP 契约？
4. **事务与事件**：多步写入是否有事务边界？事件是否同事务入队并保持契约稳定？
5. **React 边界**：是否深入引用其他 Feature 的私有实现？通用目录是否反向依赖 Feature？
6. **状态位置**：服务端状态是否交给 TanStack Query？局部状态是否被不必要地全局化？
7. **类型安全**：是否使用 `any`、无依据的断言或手工复制 DTO 逃避契约检查？
8. **长期演化**：这是在修根因还是在打补丁？同类模块能否只加声明接入、删除和升级？是否新增模块专用分支、
   第二份事实或与职责不符的名字？
9. **适度抽象**：是否为了假想需求引入 Options、Hook、公共组件或通用框架？预留的空位是否链路接通并有测试？
   是否多包了一层？
10. **验证与文档**：是否运行覆盖本次变化的检查，并同步更新受影响的文档、生成代码和测试？

## 依赖方向

```
cmd ──> app ──> modules/*/module.go ──> modules/*/{httpapi,postgres,jobs}
                                               │           │
                                               ▼           ▼
                                      modules/*/domain   platform/*
                                               │           │
                                               ▼           ▼
                                                  kit/*（仅标准库）
```

由 `internal/archtest` 从包路径推导并强制，新增/删除模块不需要改任何配置。完整规则（domain 的依赖、模块
之间只经组合根粘合、platform 不认识模块、模块只读写自己登记的表、接入包只经 Service 读写……）见
[`docs/agents/modules.md`](agents/modules.md) 的"依赖规则"。

## 目录速查

```
cmd/api, cmd/worker        进程入口：加载配置 → 进程身份与根 logger → app.RunAPI / app.RunWorker
internal/
  app/                     组合根：infra.go、modules.go、migrate.go、module_configs.go、api.go、worker.go（跨模块调用时另有 adapters_*.go，业务能力清单 capabilities_*.go）
  kit/                     只依赖标准库的通用件
    errs/                  带 Kind 的业务错误，Kind 决定 HTTP 状态码
    authn/                 前台鉴权的错误契约（会话识别器和网关识别器共用）
    page/                  后台列表的页码分页
    secrand/               安全随机串和不可逆摘要
    logctx/                ctx 里的 logger 和日志关联字段（user_id、任务 kind、link_trace_id 等）
    uow/                   UnitOfWork 契约（uowtest 是测试替身）
    lifecycle/             进程内组件的统一启停
  platform/                与业务无关的基础设施
    postgres/              连接池、cursor 编解码（pgtest：集成测试用的容器化 Postgres）
    dbtx/                  UnitOfWork 实现：Resolve/ResolveTx、嵌套 SAVEPOINT
    migrate/               按独立来源执行 Postgres 迁移
    queue/                 river client、事务内入队的 Inserter、worker 组件、日志字段中间件
    cache/                 RedisCache[T] / NoopCache[T]
    redis/                 Redis 客户端与探活
    ratelimit/             Echo 限流的计数存储（Redis GCRA / 内存）
    crypto/                Argon2id、网关鉴权的 ES256 身份断言、配置里 RSA 密钥（base64 DER）的解析
    httpclient/            调用外部 HTTP 服务的统一出口：client span 和出站指标只记低基数属性、错误不带 URL、应答体上限、
                           默认不跟随重定向、不传播 traceparent
    llm/                   大模型客户端（OpenAI 兼容的 Chat Completions，出站经 httpclient），不认识业务：时限只认调用方 ctx、
                           只有 stop 才算成功、错误类别固定、token 用量指标；配置了 LLM_BASE_URL 时由组合根构造（Infra.LLM）
    oauth/                 第三方登录：浏览器 OAuth 流程与原生 code 换身份（目前只有微信），小程序 code2session
    wechat/                微信的服务端公共能力，不认识业务（miniapp：小程序 access_token，stable_token、进程内缓存；push：消息推送的
                           GET 校验、安全模式验签解密与应答加密）
    sms/                   短信服务商的协议实现（出站经 httpclient），只发验证码、不认识用户（aliyun：阿里云短信 V3 签名与 SendSms）
    payment/               支付渠道的协议实现（出站经 httpclient），只做协议、不认识订单（wechatpay：微信支付 APIv3 的签名、验签、通知解密、
                           下单、查单、关单、退款；alipay：支付宝开放平台的签名、验签、支付串、查单、关单、退款；
                           appstore：App Store Server API JWT、Status、History 和通知；storejws：x5c 证书链与 ES256 验签；
                           wechatxpay：小程序虚拟支付的 paySig 与用户态签名、查单、通知已发货、推送事件；
                           wechatpaytest、alipaytest、wechatxpaytest 是测试用的假服务器）
    objectstore/           对象存储的公共约定（Client 接口、哨兵错误）与各服务商的协议实现（出站经 httpclient），只做协议、不认识文件和
                           用途（aliyunoss：阿里云 OSS 的 V4 签名；s3：S3 兼容服务的 SigV4；都实现 PostObject 表单、HEAD、带条件的
                           Range GET 与 CopyObject、删除、查询版本控制；aliyunosstest 是假服务器，s3test 在集成测试里起 MinIO）
    httpserver/            Echo 构造（前台、后台、api 内部端口）、请求入口（span、X-Trace-Id、客户端请求头）、中间件链、请求文本检查（存不进 Postgres 的字符）、错误渲染、前台用户的按需识别与网关识别器、spec 声明的门槛检查、HTTP 指标、健康检查、API 文档、排空与关停
    apispec/               解析 api/*.yaml 的接入声明（前台操作的门槛、后台操作的权限码），只依赖 yaml，server、组合根、删除工具共用
    systemd/               socket activation（继承 systemd 绑定的监听 socket）与就绪通知 sd_notify，只用标准库
    logger/                slog 构造：根 Handler 从 ctx 补关联字段和 trace_id、span_id
    tracing/               进程的 TracerProvider（始终有 trace_id，配置了地址才导出）、网关 trace_id 的接收
    process/               进程身份（service_name/service_version/service_instance_id），日志和指标共用
    metrics/               每个端口的 Prometheus Registry（service_info，进程的另带运行时指标）与 /metrics handler
    spectest/              测试用：读 api/*.yaml，核对代码登记的取值（渠道、登录入口等）与 spec 的 enum 一致、字段都引用了它
    buildinfo/             构建版本（process 的 service_version）
    healthcheck/           二进制自带的探活子命令
    cli/                   api 子命令的查找与执行（命令由模块提供）
  modules/                 业务模块，每个目录自带 domain/postgres/httpapi[/adminapi/events/jobs]、
                           migrations + module.go
    user/                  前台用户：登录（微信四个入口、手机号验证码）、会话、重新验证、注销（发布
                           user_deleted 事件），后台的用户管理，提供前台用户识别器和必须登录的中间件
    staff/                 后台员工：账号、会话、角色权限、操作日志，提供后台鉴权
    billing/               计费，只做会员：会员卡与订阅、订单与支付、会员时间线（放置与判断）、授予与免费试用、
                           兑换码、优惠，消费入站的发放事件、发布级别变化，完整的运营后台接口和页面
    file/                  文件：客户端直传对象存储、服务端检查后发布成不可变的正式对象，业务模块按 file_id 引用；
                           用途由业务模块声明，注销用户的文件即时清理加每日清扫
  archtest/                架构测试：依赖方向、表归属、接入包的写入口、出站 HTTP 只经 httpclient
  config/                  配置加载
api/openapi.yaml           前台接口唯一真相源，operation 用 tag 归属到模块，security 声明登录与门槛
api/admin.yaml             后台接口唯一真相源，每个操作带 x-permission
web/admin/                 后台前端（独立的 pnpm 项目），构建产物经 go:embed 打进 api 二进制
scripts/                   检查与升级脚本（check-docs.sh、check-versions.sh、check-module-removal.sh 等）
tools/gen/                 生成器（开发工具，不进运行时）：新资源的各层代码、前端的 meta.gen.ts
deploy/                    Dockerfile、docker-compose.yml；baremetal/ 是裸机部署的模板（systemd 单元、OpenResty、Alloy、发布脚本），
                           由 render.sh 按项目名和端口渲染，同一台机器可部署多个项目
```

## 一个请求和一个事件怎么走

前台请求都经过 `httpserver` 的全局中间件链、按 tag 生成的模块路由和模块 Service；
需要异步处理时，业务写入与 river 入队在同一个事务提交，otelriver 经任务 metadata 把请求的 trace 带到 worker：
任务执行是一条新的 trace，以 span link 指向入队的请求，日志里是 `link_trace_id`。当前项目的模块清单与链路见 `docs/PROJECT.md`。

## 技术选型

Go 1.27、Echo v5、pgx/v5 + Postgres、golang-migrate、riverqueue/river、oapi-codegen
（spec-first，按 tag 分模块生成）、go-playground/validator、go-redis、slog、Prometheus、
testcontainers-go。显式构造函数注入，不用 wire/fx。

几处取舍：

- 数据库直接用 pgx 的原生接口（`pgxpool`、`pgx.Tx`），不用 ORM：反射映射和按约定触发的 hook 在编译期
  看不出来，ORM 自带的事务 API 也接不进"Repository 经 `Resolve` 取连接"的机制
  （见 [`docs/agents/transactions.md`](agents/transactions.md)）；
- 队列用 river，不手写 outbox：事务内入队、指数退避重试、唯一性、定时任务和多实例调度都是现成的，手写
  就要自己保证领取、租约、死信的正确性；
- 接口 spec-first（oapi-codegen）：spec 是唯一真相源，路由和 spec 的一致性由测试检查，不从代码注释生成
  spec；
- 第三方平台（短信、支付、对象存储、大模型）内置协议实现、不引入厂商 SDK：签名和请求都是纯计算，用到的接口很少，手写
  的部分由摘自官方 SDK 或文档的用例固定（如 `internal/platform/objectstore/aliyunoss/signer_test.go`、
  `internal/platform/objectstore/s3/signer_test.go`）；SDK 自带的
  HTTP 客户端、重试和日志接不进 `httpclient` 的 span、指标、应答上限和错误约定，而对象存储最关键的表单直传 policy
  签名新版 OSS SDK 也不提供。需要分片上传、断点续传这类大块协议时再评估 SDK，并先说明怎么接入 `httpclient`；
- 文件上传是客户端直传、服务端事后检查再发布：客户端只能写私有暂存区，确认时服务端按源 ETag 复制到申请时确定的正式
  key 并禁止覆盖，检查过的内容才公开、发布后不可变。禁止覆盖是正确性的前提，有的 S3 兼容服务接受条件头却静默覆盖，
  所以启动时实测而不是按名单信任；不依赖对象存储的上传回调（要公网可达、要验回调签名，S3 没有
  等价物）。上传和业务使用分开，file 不保存引用关系，不按引用自动回收（见 [`file.md`](../internal/modules/file/docs/file.md)）；
- 配置以环境变量为主，`CONFIG_FILE` 可选 YAML 覆盖非敏感默认值，不用 Viper：不需要多格式、远程配置中心；
- 显式构造函数注入，不用 wire/fx：依赖关系靠"跳转到定义"就能追到底；
- 裸机发布用 systemd socket activation：两个 api 实例轮流继承 systemd 持有的同一个监听 socket，切换对网关透明，
  只用 systemd 219 的功能（见 [`docs/agents/deploy-ci.md`](agents/deploy-ci.md) 的"裸机发布"）。不用两个端口加网关
  主动健康检查：摘除要等探测间隔、依赖 Lua 健康检查模块，时序不确定；不用 SO_REUSEPORT：关闭时队列里已握手的连接被
  RST，CentOS 7 的内核不能迁移；
- 前台会话是一个不透明的会话令牌（库里只存摘要），不用 JWT access token + refresh token：每个请求本来就按会话查库
  （吊销、顶号、停用、注销立即生效），JWT 的自包含用不上，两层令牌只剩轮换、串行刷新和签名密钥轮换的成本。代价是没有
  refresh 的重放检测，被盗的令牌要靠踢下线、停用补救。Web 的令牌只放 httpOnly cookie，cookie 凭据的识别、写请求的来源检查和
  失效清除在 platform（`httpserver.RequestCredential`），拆出去的服务同样执行；
- 拆服务时的前台鉴权用网关调 user 服务的校验端点、换 ES256 身份断言（见 [`docs/agents/auth.md`](agents/auth.md) 的
  "网关鉴权"），不在网关里自己校验：网关直接查会话表违反表归属、把会话判断写成第二份；
  断言用 ES256 而不是共享密钥：只有 user 服务能签，拆出去的服务被攻破也伪造不了别人的身份；
- 前台接口的门槛（最近验证、会员）写在 spec 的 `security` 角色里（`recent_auth`、`member`），由前台 server 在注册
  路由时统一装上检查（见 [`docs/agents/auth.md`](agents/auth.md) 的"给操作加鉴权"）；身份（必须登录、登录可选）仍由读身份
  的入口强制。门槛不是 handler 的数据依赖，没有天然的强制点：按操作挂中间件会与 spec 成为两份事实、漏挂没有兜底。用角色名
  而不是 `x-` 扩展：与"要不要登录"在同一个字段，Redoc 原生显示；检查包在 handler 外而不是挂在 `/v1` 分组上：分组中间件
  会跑到按 IP 限流、只接受 JSON 之前，改变防护顺序。会员门槛只区分会员和非会员：按级别区分的需求少，写成
  `member:<n>` 难读难维护，要区分级别时由业务经窄端口判断；
- billing 只做会员（一种会员、最多三级、一种币种），不做通用的"数字商品"计费：功能开关、额度账本、计价、多币种、按商品声明
  权益这些维度彼此相乘，接口、后台、退款收回和时间线都要处理全部组合，而业务只需要会员。功能能不能用由业务按级别判断，
  授予直接给"级别 + 时长"，退款规则固定（见 [`billing.md`](../internal/modules/billing/docs/billing.md)）；积分不预留扩展点，
  第一个真实需求出现时再设计。

## 已实现 / 规划中

| 能力 | 状态 |
|---|---|
| 模块化结构、架构测试、注册完整性测试、删除演练 | 已实现 |
| 前台身份按需识别（必须登录、登录可选、不读身份三类接口）与 spec 声明的门槛（最近验证、会员）：会话识别器（按会话令牌摘要查会话，令牌在 Authorization 或 httpOnly cookie 里）/ 网关鉴权（OpenResty 调校验端点换 ES256 身份断言）、Argon2id（后台员工密码） | 已实现 |
| 前台登录与会话：微信四个入口、手机号验证码（登录、换绑、重新验证）、服务端会话（不透明会话令牌，没有 refresh）、重新验证、绑定/解绑、注销 | 已实现；短信服务商内置阿里云、按配置启用，人机验证由业务项目经 `SetCaptchaVerifier` 接入；第三方登录的通用链路（PKCE、nonce、表单回调、原生 id_token）已就绪，邮箱、密码和 GitHub/Google/Apple 等 provider 未实现 |
| 缓存工具（`RedisCache[T]` / `NoopCache[T]`，事务提交后删缓存） | 已提供，模块按需接入；singleflight 防击穿未实现，有热点时再加 |
| 全局限流（Redis 共享 / 内存） | 已实现 |
| river 队列、事务内入队、幂等消费、永久失败收口 | 已实现 |
| 后台接入面（独立 server、`api/admin.yaml`、`adminapi/` 约定） | 已实现 |
| 后台员工：账号、服务端会话、登录退避、角色与权限码、操作日志、CLI 创建管理员 | 已实现（`staff` 模块） |
| 后台前端：登录、强制改密、员工、角色、操作日志、个人设置、计费运营，嵌入二进制 | 已实现（`web/admin/`，含业务表单用的图片上传字段）；TOTP、任务面板等未实现，按需扩展 |
| 文件上传：客户端直传对象存储、检查后发布不可变对象、用途声明、配额、注销清理与每日清扫，用户头像是第一个使用者；后台员工上传业务内容（`file:upload`） | 已实现（`file` 模块，对象存储内置阿里云 OSS 和 S3 兼容服务（实测可用的是 AWS S3）、按配置启用）；私有文件下载地址、CDN 刷新、按引用自动回收未实现 |
| 定时任务、模块子命令 | 已实现（模块的 `PeriodicJobs()` / `Commands()`），staff 是第一个使用者 |
| 计费（只做会员，1 到 3 个级别、一种币种）：会员卡与订阅商品、上架项、订单（幂等、入账即放置、查单与关单、渠道通知收件箱）、会员时间线与级别变化事件、退款与时长收回、待处理记录、不经支付的授予（含业务模块请求的发放）与免费试用、兑换码、优惠与优惠码、注销前检查、运营后台 | 已实现（`billing` 模块）；积分、加油包、按用量计价不实现，需要的项目自己做；支付渠道已接微信支付、支付宝（含商户退款）、微信小程序虚拟支付和 Apple 自动续费订阅（渠道退款 / 反转，不提供商户主动退款） |
| 大模型客户端（`Infra.LLM`，OpenAI 兼容的 Chat Completions，按配置启用） | 已实现，非流式；流式、工具调用、结构化输出未实现（见 [`docs/agents/llm.md`](agents/llm.md)） |
| 集成测试（Repository 契约、dbtx、入队） | 已实现，需要 Docker |
| 日志、Prometheus 指标、OpenTelemetry tracing（trace_id 贯穿网关、日志、trace，HTTP/SQL/Redis/微信/river 插桩）、健康检查 | 已实现；连接池、队列积压指标未接入 |
| Docker 镜像、compose、CI、提交钩子、dependabot | 已实现；镜像漏洞扫描（trivy）未接入 |
| 发布不丢请求：HTTP 排空期、裸机 socket activation 双实例轮换（`deploy/baremetal/`） | 已实现；容器部署的生产滚动发布未实现 |
| 手写 outbox | 不实现，river 已覆盖（见"技术选型"） |
| 外部消息队列 relay、跨服务 HTTP 调用封装、熔断 | 不预先实现，出现真实需求时再加 |

## 明确不放进来的

厂商 SDK（内置的短信、支付、对象存储、大模型客户端都是手写协议，见"技术选型"）、大模型的多服务商路由与提示词管理、
通用 RBAC 框架（Casbin 这类）、多租户、前台前端。它们是
"需要时自己加"的扩展点，不是每个服务都要回答的问题。后台管理是例外：几乎每个业务服务都
需要一个运营后台，所以提供后台接入面、员工账号与权限码、后台前端。前台登录也内置了微信登录，
但只用 `net/http` 调微信接口，不引入 SDK。
