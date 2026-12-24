# HTTP：spec-first、路由、错误、中间件

事实来源：`api/`、`internal/platform/httpserver/`、`internal/kit/clientenv/`、`internal/kit/errs/`、`internal/modules/*/httpapi/`、`internal/modules/*/adminapi/`

改 `api/openapi.yaml`、`api/admin.yaml`、任何模块的 `httpapi/`、`adminapi/` 或
`internal/platform/httpserver/` 之前读这篇。
鉴权相关见 [auth.md](auth.md)。

## spec-first 流程

`api/openapi.yaml`（前台）和 `api/admin.yaml`（后台，见下文“后台接入面”）是接口的唯一
真相源。固定流程：

1. 先改 spec；
2. `go generate ./...`：每个模块按自己的 tag 生成
   `internal/modules/<m>/httpapi/oapi/api.gen.go`（配置在同目录 `config.yaml`，
   `include-tags` 只生成本模块的操作和它引用的 schema），禁止手改生成文件；
3. 编译器报出需要跟进的 handler，再改 handler。

不允许先写 handler 再补 spec，也不允许绕过生成代码手写业务路由：
`internal/app/registry_test.go` 会把实际注册的路由和 spec 双向比对，多一条少一条都失败。

规则：

- 每个 operation 恰好带一个 tag：模块的根 tag，或它的子 tag（见下一条），且这个 tag 在顶层 `tags` 里声明过
  （`apispec` 解析时检查，违反时 server 启动失败）；没有 tag 的操作没有模块会注册它；
- **子 tag**：一个模块的操作多到在文档里找不到时，用 OpenAPI 3.2 的嵌套 tag 分组。在顶层 `tags` 里声明带 `parent`
  的 tag（如 `name: user-login`、`summary: 登录与登出`、`parent: user`，可以有自己的场景 `description`），把操作的 tag 改成它，
  并把它加进模块 `config.yaml` 的 `include-tags`。约束：`parent` 是本模块的根 tag，只有一层，`name` 以
  `<parent>-` 开头（`apispec` 解析时检查，违反时 server 启动失败）；`include-tags` 恰好是根 tag 加全部子 tag
  （`internal/app/spec_tags_test.go` 检查，`include-tags` 里 spec 没声明的 tag 不对应任何操作，不参与比较）。子 tag 只是文档分组：注册归属、后台权限页分组、会员依赖推导和删除模块都按
  根 tag（`apispec` 给出的操作的 `Tag` 就是根 tag）。不写 `kind`，不用 `x-tagGroups`（见"场景指南"）。
  按调用方要完成的事分组（starter 的前台 user 分为登录与登出、账号与注销、登录方式绑定、重新验证身份、登录设备；billing
  分为会员与试用、购买与订单、订阅、支付平台通知），场景写进它所在组的子 tag 描述，根 tag 只留模块总述；只有几个操作的
  模块不拆。业务项目不给 starter 模块加子 tag（starter 的 tag 定义和 `config.yaml` 归 starter）。测试按模块选操作、取场景
  用 `Spec.InModule`、`Spec.ModuleDescription`（`internal/platform/spectest`），不按单个 tag 选，否则子 tag 下的内容会被
  悄悄漏掉；
  把已有操作挪进子 tag 会改变它的文档地址（见"场景指南"的锚点），spec 之外引用旧地址的地方要自己通知；
- 路径不带 `/v1`（spec 的 `servers.url` 是 `/v1`，`httpserver.APIPrefix` 统一加）；
- 路径的第一段是模块的命名空间，归一个模块所有：`/auth`、`/me` 归 user，billing 用 `/billing`，file 用 `/files`。
  业务模块的前台接口都放在自己的命名空间下，“当前用户的 X”写成 `/<模块>/x`，由登录身份确定是谁（如
  `/billing/membership`），不放进 `/me/` 下：`/me` 归 user，业务路径放进去会和 starter 以后新增的操作冲突，
  接口文档里也会和 user 的操作混在一起；
- 全局 `security` 默认要求 bearer token（必须登录），不读身份的接口显式写 `security: []`，登录可选的接口（只用于 GET）写
  `[{}, {bearerAuth: []}]`，三类的写法见 [auth.md](auth.md) 的"给操作加鉴权"；
- **请求体**字段的约束（必填、长度、格式）**必须同时**写进 `x-oapi-codegen-extra-tags:
  {validate: "..."}`，生成到结构体的 `validate` 标签上，由 handler 里的
  `c.Validate()` 校验。请求体字段只写 `minLength`/`format` 不加 extra-tags 不会报错，
  只是不生效。路径参数和查询参数不同：`type`（如 `integer`）和 `format: uuid` 由生成
  的绑定代码强制检查，不合法直接 400；`minimum`/`maximum` 等其它约束不检查。不用
  `oapi-codegen/echo-middleware`：它只支持 Echo v4；
- id 字段（路径参数、请求体、响应体）的写法见 [database.md](database.md) 的“主键”一节：
  `format: uuid`，请求体和响应体加 `x-go-type: string`，请求体里的 id 在 handler 用
  `strings.ToLower` 规范化；
- 前台列表接口从 v1 起就带 cursor 分页（`cursor`/`limit` 参数，响应带 `next_cursor`），
  `limit` 默认 20；不在 1–100 内时回落到默认值 20（不是截到 100）。后台表格要页码和总数的
  列表用页码分页，见下文"后台接入面"；
- `/healthz`、`/readyz` 是运维探针，不写进 spec；api 内部端口上的接口（`/internal/` 下，如网关的会话校验端点）同样不写：
  它们是网关等基础设施和服务之间的接口，不是客户端契约（写进去会生成公开文档和前端类型，误导客户端；也用不上参数绑定和
  校验）。模块用 `RegisterInternalHTTP` 注册，组合根在 `modules.go` 的 `internalRegistrars()` 列出，挂在
  `httpserver.NewInternalAPI` 上：不走 CORS；按 IP 限流，与前台分开计数（网关在业务请求到达前台限流之前就调会话
  校验，不限的话一个有效令牌就能让每个请求先查一次库）；照常记日志、指标（`server="internal"`）和 trace；前台端口上没有这些路由。契约写在对应的文档里（会话校验端点见 auth.md 的
  "网关鉴权"），由测试逐条覆盖；
- schema 字段用 `examples: [...]` 写示例值（3.1 起 `example` 已废弃），Redoc 的请求、
  响应示例和"Copy for LLM"都用它，oapi-codegen 只把它生成成注释；tag 用 `summary`
  写侧边栏显示的中文名，`name` 是模块 include-tags 里的键，不能改；
- 取值是封闭集合的字段（渠道、状态、场景等）写 `enum` 并逐个说明取值，`examples` 和描述里的"如 a、b"只是示例，
  不能代替取值清单：调用方只看接口文档，缺了就得另外沟通。取值由代码登记、会随接入增减的（如支付渠道
  `BillingChannel` 对应 `channel.Defs`，登录入口 `OAuthProvider`、`NativeProvider` 对应 `providers.go` 的注册表），
  在 schema 里定义一次、各字段引用，并由所属模块的测试用 `internal/platform/spectest` 核对 spec 与登记一致、字段都
  引用了它（`internal/modules/billing/channel/spec_test.go`、`internal/modules/user/spec_test.go`）。enum 只写代码真的
  会产生或接受的取值，不预留没实现的。直接引用 schema 的字段（属性的 `$ref`、参数的 `schema.$ref`）不写自己的
  `description`：Redoc 只显示字段的描述，schema 里的取值说明就看不到了；字段特有的说明写进 schema 的描述或操作描述，
  由 `api/refdesc_test.go` 检查。数组字段的 `items` 引用不受影响。描述里也不写“取值见 <schema 名>”：Redoc 没有 schema
  目录可以跳过去；
- CI 用 redocly 校验 spec 本身是合法的 OpenAPI 3.2，按推荐规则集检查，警告也要修掉：
  接口实际会返回的状态码都写进 `responses`（挂了限流的写 429，`#/components/responses/TooManyRequests`），
  示例要满足字段约束。规则确实不适用的（如只会 302 的 OAuth 跳转接口没有 2xx），逐条豁免在
  `.redocly.lint-ignore.yaml` 里并写明原因，它在受保护清单里。
  注意 3.2 独有的 `additionalOperations`/`in: querystring` 等语法目前不能用：
  oapi-codegen 只为固定 HTTP 动词生成代码，这些操作会被静默忽略（路由/spec
  双向比对也只检查标准动词，抓不住这种遗漏）。

## handler

`internal/modules/<m>/httpapi/handler.go`：Bind → Validate → 调 Service → 序列化，
不含业务规则。`routes.go` 的 `Register` 按 operationId 声明操作级中间件（如鉴权），
模块的 `RegisterHTTP` 调它。需要当前用户时用 `httpserver.UserSessionFrom(c)`（必须登录）或
`httpserver.OptionalUserSessionFrom(c)`（登录可选，错误原样返回）取出，把需要的字段作为显式参数传给 Service，不把
Echo 类型带进 domain；两者的选择见 [auth.md](auth.md) 的"前台鉴权：按需识别"。

## 错误

- 业务错误在各模块 `domain/errors.go` 里用 `errs.New(kind, code, message)` 定义
  （`internal/kit/errs`），Kind 决定状态码：Invalid 400、Unauthorized 401、
  Forbidden 403、NotFound 404、Conflict 409、TooManyRequests 429、Unavailable 503（服务端暂时无法完成，客户端稍后
  重试，如网关鉴权下的 `auth_unavailable`）。`errors.Is` 仍按指针相等判断。
- 检查 HTTP 请求本身（某个请求头、请求体字段缺失或取值不对）、需要稳定错误码让客户端分支处理的错误，定义在接入包
  （`httpapi/`、`adminapi/`）里，同样用 `errs.New`，文案写明要改的请求头或字段名，放在接入包的 `errors.go`，如
  `internal/modules/user/httpapi/errors.go`。domain 不知道请求头和字段名，它的错误文案也不提它们；字段约束能写进 spec 的仍用
  `x-oapi-codegen-extra-tags`（见上文"spec-first 流程"），统一返回 `invalid_request`。
- 需要等一段时间再试的错误（Kind 为 TooManyRequests）用 `ErrX.WithRetryAfter(d)` 带上剩余
  时间：返回的副本 `errors.Is(副本, ErrX)` 仍成立；错误处理器把剩余秒数（向上取整）写进
  `Retry-After` 响应头和响应体的 `retry_after`，spec 里引用 `TooManyRequests` 响应。
- 返回错误时用 `fmt.Errorf("...: %w", err)` 包装；错误处理器取出链上的业务错误，
  **响应只用它的 Code 和 Message**，不会带出包装链里的调用路径。
- Code 和 Message 必须可以安全地返回给客户端。只供模块内部使用、绝不能透给客户端
  的错误用 `KindInternal`（比如登录时的"账号不存在"，对外必须和密码错误统一成同一个错误），
  漏出去也只是一个固定文案的 500。
- 请求字段校验失败（`c.Validate()`）是 400，code 为 `invalid_request`，message 只列出
  JSON 字段路径和没通过的规则（`invalid request: product_id: uuid; quantity: gt=0`），
  不带 Go 结构体名和字段名（`internal/platform/httpserver/validator.go`）。
- 请求里存不进 Postgres 的文本（含 NUL、非法 UTF-8，数据库会报 22021 变成 500）在入口统一按 400 `invalid_request` 拒绝：
  `c.Bind` 绑定后逐层检查结果里的每个字符串（`storableBinder`），路径和查询参数由全局链里的 URL 文本检查拦下
  （`internal/platform/httpserver/text.go`）。handler 照常 `c.Bind`，不要自己解码请求体绕过它；其它控制字符要不要拒绝是
  模块自己的业务规则。
- `*echo.HTTPError` 和带 `StatusCode()` 的 Echo 内置错误按自身状态码返回，code 为
  `http_error`，**message 原样返回给客户端**：`c.Bind` 失败（handler 原样返回它的错误：JSON
  解码失败 400、请求体超过上限 413、Content-Type 不对 415，不要再包成 400，否则 413 会变成 400）、
  生成代码绑定路径参数失败（`Invalid format for parameter id: ...`）、BodyLimit 413。所以自己构造
  `echo.NewHTTPError` 时 message 也必须可以安全地返回给客户端；业务错误一律用 `errs.New`。
- 其它任何错误都是固定文案的 500，详细信息只进带 trace_id 的日志（响应头 `X-Trace-Id` 是同一个值）。
- 新增模块、新增错误都不需要改 `internal/platform/httpserver`。

## 后台接入面

后台接口是**独立的 Echo 实例**（`httpserver.NewAdmin`，`internal/platform/httpserver/admin.go`），
监听 `HTTP_ADMIN_ADDR`，为空时不启动；前台端口上没有 `/admin/v1`。和前台共用二进制、进程和
模块的 Service，只是接入面分开：

- spec 是 `api/admin.yaml`（`servers.url` 为 `/admin/v1`），模块的后台 handler 在
  `internal/modules/<m>/adminapi/`，生成代码在 `adminapi/oapi/`（`config.yaml` 的
  `include-tags` 只取本模块的 tag，生成源换成 `admin.yaml`），由模块的 `RegisterAdminHTTP`
  挂载，经 `internal/app/modules.go` 的 `adminRegistrars` 汇总；
- 每个操作必须写 `x-permission`：`<资源>:<动作>` 格式的权限码，或保留值 `public`（不要求登录，只允许员工
  登录接口使用）、`authenticated`、`superadmin`。`x-permission` 只出现在 `admin.yaml` 里；
- `internal/app/registry_test.go` 检查后台路由与 `admin.yaml` 双向一致、每个操作的
  `x-permission` 合法；
- `admin.yaml` 也是后台前端文案和校验的来源（`make generate` 生成 `web/admin/src/api/meta.gen.ts`，
  见 [admin.md](admin.md) 的"字段文案与校验（meta.gen.ts）"），所以 `components.schemas` 里：
  每个属性写 `title`（中文名，表单标签、表头、详情页的字段名；`$ref` 的属性也写在 `$ref` 旁边）；
  每个枚举写 `x-enum-labels`，为每个取值写中文文案；金额字段名以 `_cents` 结尾并写
  `x-field: money`（整数，单位：分），用多行输入框的长文本写 `x-field: text`；密码写
  `format: password`（表单不去掉首尾空格）；请求体里的字符串放进 `required` 表示不能为空。缺了
  `go test ./tools/gen/...` 失败并写明位置和改法；
- 中间件链与前台相同，但不开 CORS（同源部署），带 CSP（页面要直接访问的外部来源，如浏览器直传对象存储，由模块的
  `AdminContentSources` 经 `modules.go` 的 `adminContentSources` 加进 connect-src、img-src，只接受 `scheme://host[:port]`），指标的 `server` 标签是
  `admin`（后台端口有自己的 Registry，不输出运行时指标，见 [observability.md](observability.md) 的"指标"）；`/admin/v1` 分组上先校验写请求的 `Origin` / `Sec-Fetch-Site`
  （会话用 cookie，防跨站请求伪造，必须等于 `HTTP_ADMIN_ORIGIN`），再执行 `AdminDeps.Auth`
  （会话与权限检查，由组合根的 `adminAuth()` 提供，可以有多个、按顺序执行），最后是 `AdminDeps.Middlewares`（如操作
  日志）。**有后台路由而 `Auth` 为空时 `NewAdmin` 报错**，不会把后台接口裸露出来；只挂了别的
  中间件不算鉴权。Origin 校验只是一层：不带 `Origin` 和 `Sec-Fetch-Site` 的写请求会放行，
  会话 cookie 还必须设 `SameSite`；
- 后台表格的列表用页码分页：`page` / `size` 参数（`components/parameters` 的 `Page`、
  `Size`），响应是 `PageTotal`（`total`、`total_capped`）加 `items`；handler 用
  `httpserver.PageRequest` 转成 `page.Request`（`internal/kit/page`）。总数最多数到 10000，超过时
  `total_capped` 为 true；只能翻到前 10000 条，更后面返回 400 `page_out_of_range`（大表上
  `count(*)` 和大 OFFSET 都要扫过前面的全部行）。数据量大、只需要往后翻的列表（如操作日志）
  仍可以用 cursor 分页；枚举多选的筛选参数是数组，写 `style: form`、`explode: false`（逗号分隔，
  如按状态筛选的 `status`），后台前端按同样的格式序列化；
- 编辑整份表单的接口带乐观锁（生成器的 `update<资源>`）：资源返回 `version`，修改请求必须带上读到的
  `version`，已经不是最新时返回 409 `<资源>_conflict`，并提供直接读库、不经过缓存的详情接口
  （`get<资源>`），冲突后前端用它取最新内容；表结构见 [database.md](database.md) 的"写
  Repository"；一次性明文、秘密查询等敏感响应声明并设置 `Cache-Control: no-store`，不能依赖前端不缓存；
- 可选数值指针的校验标签带 `omitempty`；只在创建时交付的秘密不入库，幂等重放返回原资源和“明文不可再取”的标记，
  不把响应体存进统一的幂等缓存；
- 员工身份用 `httpserver.StaffSessionFrom(c)` 读，和前台的 `UserSession` 是两套键和类型；
  会话、权限检查、操作日志的实现见 [staff.md](../../internal/modules/staff/docs/staff.md)；
- 可选托管后台前端的构建产物（`AdminDeps.Static`，组合根在 `internal/app/admin_ui.go` 接入，
  见 [admin.md](admin.md) 的“构建与部署”）：存在的文件原样返回，`assets/` 下缺失的文件 404，
  其余路径（前端路由）回退到 `index.html`；`assets/` 长期缓存，其余 `no-cache`；`/admin/v1`
  下不存在的路径仍是 JSON 404。这些静态文件不计入全局限流（`common.SkipRateLimit`），限流只管
  接口。

## 中间件顺序

全局链固定为：请求入口 → 指标 → Recover → BodyLimit → CORS → Secure → 全局限流 →
URL 文本检查 → Timeout（`internal/platform/httpserver/server.go` 的 `newServer`，前台、
后台和 api 的内部端口共用；后台、内部端口没有 CORS，三者的限流各自计数）。必须登录是操作级中间件，由模块挂载；user 还给自己的操作挂了按 IP
的限流和只接受 JSON 请求体的中间件，见 [user.md](../../internal/modules/user/docs/user.md) "职责与规则"里的"登录接口的防护"一条。spec 声明的门槛
（最近验证、会员）不是中间件：前台 server 在注册路由时把检查包在 handler 外面，在全部操作级中间件之后、请求体绑定之前
执行，见 [auth.md](auth.md) 的"给操作加鉴权"。

- 请求入口（`trace.go` 的 `newRequestMiddleware`）在最外层：建 server span、写响应头 `X-Trace-Id`、在 ctx 里绑定 logger 和
  `method`、`route` 字段，之后的一切（指标的 exemplar、错误日志）都用得到；span 的状态取指标中间件渲染后的实际状态码。
  trace_id 的来源和信任规则见 [observability.md](observability.md) 的"tracing"。客户端请求头（见下文"客户端请求头"）也在
  这里解析，只进日志字段，不进 span 属性；
- 指标紧接在请求入口之内，再里面是 Recover：指标要看到 Recover 把 panic 转成的错误，才能按 500 计入。**错误在指标中间件里
  渲染**：它把 handler 链返回的错误交给 `HTTPErrorHandler`，然后返回 nil，耗时才包含写出错误响应的时间，状态码取实际写出的。
  所以在它外面的中间件（只有请求入口）看不到错误，只看状态码；需要看错误的中间件挂在它里面；`method` 由它的 `methodName` 归一化，日志字段
  与指标标签同值。除此之外 Recover 必须在所有中间件外面：Echo v5 自己不恢复 panic，没有 Recover 时靠 net/http 在连接级
  兜底——连接直接断开、客户端拿不到响应，panic 只进 `http.Server.ErrorLog`（Echo 把它接到了
  应用日志，但不带 trace_id，也不经过错误处理器）。Recover 让 panic 渲染成固定文案的
  500，panic 内容带着 trace_id 进结构化日志，堆栈是单独的 `stack` 字段（只取 panic 所在的 goroutine：Echo 默认取全部
  goroutine 并截断到 4KB，出问题的那段常被挤掉）。Timeout 用的是 `ContextTimeout`，不另起
  goroutine，handler 里的 panic 仍在 Recover 的调用栈上；
- CORS 必须在限流前面，否则预检请求会被拦。前台 CORS 开了 `AllowCredentials: true`
  （Web 的会话令牌在 cookie 里，同站跨源部署时每个请求都带它，见 [user.md](../../internal/modules/user/docs/user.md) "职责与规则"里的"会话"一条），所以 `AllowOrigins`
  必须显式列出，不能用 `*`；`AllowHeaders` 只放行 `Authorization`、`Content-Type`、客户端请求头和 `Idempotency-Key`（不能重复执行的写接口要求它，如下单，在 spec 里声明为操作参数 `#/components/parameters/IdempotencyKey`），
  新增自定义请求头要同时加进这个白名单（`server.go` 的 `New`）；`ExposeHeaders` 放行 `X-Trace-Id`，跨域的前端才能读到它。
  客户端每个请求都带自定义头，跨域时连公开的 GET 也要预检，所以预检结果缓存 `corsPreflightMaxAge`（600 秒）：改了白名单后，
  已打开的页面最多 10 分钟才生效。
  `Retry-After` 没有放行，跨域的前端读响应体的 `retry_after`；
- `IPExtractor` 必须按部署拓扑配置（`HTTP_TRUSTED_PROXY`），否则按 IP 的限流可以被
  伪造 header 绕过；
- 限流一律用 `internal/platform/ratelimit`：`ratelimit.New` 是一条规则的计数（配置了 Redis 时所有实例共享额度（GCRA），
  没配时退回进程内存，实际额度是"配置值 × 实例数"；Redis 故障时放行（fail open）），`ratelimit.Middleware` 按 IP 或
  `Config.Identifier` 计数。全局、各模块的限流都用它，被限流时统一返回 429 `rate_limited`，带 `retry_after` 和
  `Retry-After` 头；不要直接用 Echo 的 RateLimiter 中间件，它的拒绝响应不带等待时间；
- BodyLimit 默认 2MB，Timeout 默认 10 秒。Timeout 只让客户端提前拿到响应，释放服务端
  资源要靠 ctx 一路透传到数据库调用；
- `/healthz`、`/readyz`、`/metrics` 跳过 CORS、限流和 Timeout。

## 客户端请求头

客户端（Android、iOS、鸿蒙 App，Web，小程序、小游戏）随每个请求自报的信息，`internal/platform/httpserver/client.go`
（`ClientInfo`）解析，取值的统一词表在 `internal/kit/clientenv`：

| 请求头 | 谁发 | 取值 |
|---|---|---|
| `X-Client-Platform` | 所有端 | `android`、`ios`、`harmonyos`、`web`，或 `<生态>-<形态>`：生态按签发 AppID 的开放平台命名（`wechat`、`douyin`、`alipay`……，不按宿主 App），形态是 `miniprogram`、`minigame` |
| `X-Client-OS` | Web、小程序、小游戏（App 不发，由端决定） | 所在的系统：`ios`、`android`、`harmonyos`、`windows`、`macos`、`linux`，小程序开发者工具是 `devtools`（`clientenv.OSes`） |
| `X-Client-Version` | 所有端 | App、小程序用 semver（可带 `+构建号`），Web 用构建的 commit 短 hash |
| `X-Installation-Id` | App、小程序 | 安装级随机 UUID：卸载即重置，不随备份恢复，生成与存储见下文。Web 不发 |

各端的取值来源：

| 端 | `X-Client-Version` | `X-Client-OS` | 其它 |
|---|---|---|---|
| Android | `versionName+versionCode` | 不发（与 platform 重复） | 自定义 UA `<App>/<ver> (Android <os>; <型号>)`，带 `Accept-Language` |
| iOS | `CFBundleShortVersionString+CFBundleVersion` | 不发 | 自定义 UA `<App>/<ver> (iOS <os>; <机型>)`，带 `Accept-Language` |
| Web | 构建时注入的 commit 短 hash | 浏览器所在的系统（iPad 报 `ios`） | 跨域请求带 `credentials: 'include'`；不发安装 ID：`localStorage` 里的长期 ID 本质是跨会话跟踪标识，Web 排查靠 `X-Trace-Id` 和 `user_id` 足够 |
| 微信小程序、小游戏 | `wx.getAccountInfoSync().miniProgram.version`，开发版、体验版为空时发 `0.0.0-develop`、`0.0.0-trial` | `wx.getDeviceInfo().platform` 原样上报（`ohos`、`mac` 由服务端转成 `harmonyos`、`macos`） | UA、Referer 由微信设定 |

- **为什么 Web、小程序要报系统**：billing 靠它和端一起推出支付环境、选支付方式（见
  [billing.md](../../internal/modules/billing/docs/billing.md) 的"支付渠道"），Web 和小程序的商品列表、下单没带时返回 400
  `client_os_required`；iOS 和 Android 的平台规则不同，排查时也要分开看。App 的系统由端决定（`clientenv.ResolveOS`），
  发了也以端为准，同一个事实只有一个来源。宿主的原始取值（微信的 `ohos`、`mac`）在 `ResolveOS` 里一处转成统一词表，客户端
  原样上报：让客户端转换，漏转时只有鸿蒙、Mac 设备报不上系统，测试很难发现；
- **网页所在的容器从 User-Agent 识别**（`clientenv.Container`，只对 `web`）：微信内置浏览器带 `MicroMessenger`
  （微信支付官方按它分流 JSAPI 和 H5），小程序 web-view 另带 `miniProgram`。不新增请求头、不新增端名：微信内网页和普通
  网页是同一份代码，按 `web` 处理，只有选支付方式时看容器。`ClientInfo.Container` 只在内存里用，不记会话、不进日志；
- **不解析 Referer**：微信小程序、小游戏的 Referer 是 `https://servicewechat.com/{appid}/{version}/page-frame.html`，但微信
  官方文档（小程序安全网关"接入网关后的请求差异"）说明经网关时 UA 和 Referer 可能不符合预期，不能用来判断来源；
- **新生态**（抖音、支付宝、小红书……）按命名规则取值，取值来源按该平台的开放文档核对，在业务项目的客户端约定里登记
  一行：只进日志不需要改服务端代码；要在这个生态里登录，见 [user.md](../../internal/modules/user/docs/user.md) 的
  "接入新的登录方式"；
- **安装 ID 只标识"这一次安装"**：排查只需要把同一次安装的请求串起来，寿命和范围不超过这个用途（最小化原则；和
  `user_id` 一起进日志后，它同样是可关联到个人的信息）。由此：
  - 首次启动生成随机 UUID，存在随应用卸载而清除的位置：Android、鸿蒙用应用私有存储，小程序用本地缓存
    （`wx.setStorageSync` 等），iOS 用 Application Support 下的文件，不用 Keychain（卸载后仍保留）；
  - 排除在系统备份之外：否则换机恢复后新旧两台设备共用一个 ID，日志里分不开。Android 在 `dataExtractionRules`
    （Android 12 以下是 `fullBackupContent`）里排除保存它的文件；iOS 给文件设 `isExcludedFromBackup`，所以不用
    UserDefaults（它随备份恢复，不能单独排除）；
  - 不用寿命或范围更大的现成标识：硬件标识（序列号、IMEI、MAC）、广告标识、Android 的 Settings.Secure.ANDROID_ID（卸载后不变）、
    iOS 的 `identifierForVendor`（同一开发商的 App 共用，全部卸载才重置）；
- **只用于可观测性、展示和选择支付方式**：这些值是客户端自报的，任何人都能伪造，只进日志字段（见
  [observability.md](observability.md) 的"日志"）、会话展示、商品的端过滤和支付方式的选择，**不能用于鉴权、限流豁免、
  风控放行**，会话令牌的交付方式继续只看 `Origin`；
- **规整而不拒绝**（`ClientInfo.Sanitized`）：platform 只检查格式 `[a-z0-9-]{1,32}`，合法的端有哪些由使用方决定，新的生态
  不需要改 platform 代码；os 按统一词表取值（`clientenv.ResolveOS`，App 由端决定，不在词表里的置空）；容器只对 `web`
  保留；version 是 1–32 个 `[0-9A-Za-z._+-]`，安装 ID 是带连字符的 36 位 UUID（大小写都收，统一转成小写）。不合法的字段
  置空，不会因此拒绝请求；需要某个值的接口自己返回错误（如 billing 的 `client_os_required`）。同名头出现多次时，在 spec
  里把它们声明成参数的操作，生成的绑定代码返回 400；
- **业务数据不从 ctx 取，客户端信息只在 `ClientInfo` 一处推出**：需要的接口在 spec 里把请求头声明成操作的参数
  （`api/openapi.yaml` 的 `components/parameters`，文档和重复头的检查靠它），handler 用 `httpserver.ParseClientInfo`（要
  User-Agent 识别的容器时，如 billing）或从生成的参数构造 `ClientInfo` 再 `Sanitized`（如会话记录），不经 `context.Value`，
  也不各自解析请求头或系统名；
- 原生登录的 App 入口用 `X-Client-Platform` 区分系统，缺失或不是 `android`、`ios`、`harmonyos` 时返回 400，见
  [user.md](../../internal/modules/user/docs/user.md) 的"会话记录的客户端"。这个值落库后仍然是自报的，只用于展示；
- 客户端不发 `traceparent`、`X-Trace-Id`、`X-Auth-Assertion`、`X-Auth-Status`、`X-Forwarded-For`（网关清掉或覆盖）；
- 安装 ID 和 `user_id` 一起进日志（不进 trace，见 [observability.md](observability.md) 的"tracing"），是可关联到个人的
  信息：业务项目的隐私政策要披露"为排查问题记录应用安装标识"和日志的保留期；用户注销后数据库里的数据会清理，日志里的
  记录保留到过期。

## 客户端约定

客户端怎么带令牌、怎么处理 401 和 5xx，写在接口文档 `api/openapi.yaml` 开头 `info.description` 的"登录与令牌"，调用方
看的是它（`/docs`），这里不保留第二份；改规则就改那里。各端注册/登录步骤和授权信息存储见
[user.md](../../internal/modules/user/docs/user.md) 的"客户端接入：注册、登录与授权信息保存"。与令牌无关的：

- 每个响应读 `X-Trace-Id`，出错时写进客户端日志，反馈问题时提供；429 读响应体的 `retry_after`（跨域读不到
  `Retry-After` 头）。

## 超时与耗时长的操作

**同步接口必须在 `HTTP_REQUEST_TIMEOUT`（默认 10 秒）内完成。** 可能超过的操作（导出、报表、批量导入、
依赖慢的第三方）一律做成异步任务，不调大全局超时，也不在网关为个别接口放宽读超时：

1. 发起接口在本模块自己的表里建一条任务记录（状态、参数、结果位置），在同一个事务里入队
   （见 [queue.md](queue.md)），返回 `202` 和任务 ID；
2. river worker 做实际工作并更新任务状态。单个任务受 river 任务超时约束（见 queue.md 开头），
   更长的拆成多个任务或实现 `Timeout()`；
3. 客户端用查询接口轮询状态，完成后取结果；文件类结果给有时效的下载地址。

长请求会占住连接和数据库连接，撞上网关和客户端的超时，发布时还会被优雅关闭截断；异步任务持久化在库里，
进程重启不丢，失败可重试。

**所有出站调用都必须有超时，并且受 ctx 约束：**

- 数据库、Redis：ctx 一路透传，请求超时或任务超时取消 ctx 时调用随之取消；请求路径上不用
  `context.Background()` 另起调用；
- 第三方 HTTP：一律经 `internal/platform/httpclient`（ctx 透传、默认 10 秒的 `Timeout`、span、指标和错误不带 URL、
  应答体上限、默认不跟随重定向，见 [observability.md](observability.md) 的"tracing"和"出站 HTTP 指标"），不自己建
  `http.Client`、不用不带超时的默认客户端（`internal/archtest/outbound_test.go` 强制）；它不重试，要不要重试由调用方按
  幂等性决定（见下一条）。
  `Timeout` 是脱离请求 ctx 时（如 worker 里）的兜底上限，请求路径上真正起作用的是 ctx 的截止时间；第三方的正常耗时
  接近请求预算的，按上一条改成异步；
- 只重试幂等调用，且重试的总耗时仍在调用方的预算内。

## API 文档

前台 server 的 `GET /openapi.yaml` 返回嵌入的 spec 原文（`api/embed.go`），`/docs` 是 Redoc
渲染的文档页；后台 server 换成 `GET /admin.yaml` 和它自己的 `/docs`，两边只暴露各自的 spec。
`HTTP_API_DOCS_ENABLED` 默认 `false`，两边都不注册；本地开发和测试环境打开，生产环境关闭（测试环境的网关转发和
这一项怎么配，见 [deploy-ci.md](deploy-ci.md) 的"文档按环境开关"）。测试环境的文档
公开访问，不加认证：spec 不是安全边界，前台接口从客户端流量就能看到，后台前端（公开的构建产物）已含
`admin.yaml` 生成的路径和字段，接口的保护靠鉴权（见 [deploy-ci.md](deploy-ci.md) 的"网关只转发业务路径"）。

- 文档 UI 只有 Redoc 一个。曾经并存过 Swagger UI（echo-swagger），但 swaggo/files
  上游最新版停在 v2.0.2（2024-12，捆绑 swagger-ui 5.18.2），而 swagger-ui 到
  v5.32.0（2026-02）才官方支持 OpenAPI 3.2，已移除；
- Redoc 用的是 v3，JS bundle 从 CDN 加载，版本锁定在
  `internal/platform/httpserver/api_docs.go` 的 `redocBundleURL`，升级要显式改那里，
  不跟浮动 tag；页面必须带 `disable-telemetry="true"`（v3 默认向 Redocly 上报匿名
  使用数据；必须显式写 `="true"`，裸写属性的空字符串值不会被当作 true）；
- 场景指南里的 Mermaid 时序图由 `internal/platform/httpserver/assets/api-docs.js` 渲染（见下一节）。它内联进 `/docs` 里
  一个隐藏 iframe 的 `srcdoc`（HTML 转义，解析后还原为原文），不挂成静态文件：新增根路径要同步网关的精确匹配规则和
  `TestAdmin_RoutesOutsideAPIPrefix`，后台文档关闭时还会落到前端的 `GET /*`。Mermaid 的版本只写在脚本的 import URL 里，
  锁定精确版本，升级改那里；Mermaid 12 起默认外观是 `neo`，脚本显式用 `look: 'classic'`；
- `/docs` 的 CSP 只放这一条路由：script-src 是 Redoc 和 Mermaid 锁定版本的目录（从 `redocBundleURL` 和脚本的 import
  URL 推导，以 `/` 结尾按路径前缀匹配，两者的分块都在目录下）加内联脚本的 sha256（`srcdoc` 文档继承页面的 CSP，同一个哈希放行），不放行整个 CDN 域名（jsDelivr 托管任意
  npm 包），不加 `'unsafe-inline'`、`'unsafe-eval'`；style-src 仍要 `'unsafe-inline'`（Redoc 运行时注入样式）；
  connect-src 'self' 只够它 fetch 同源的 spec。Redoc 自带的 logo 图片被 `img-src` 拦截，是已知现象；
- 页面标题（浏览器标签页上的名字）由 server 传给 `registerAPIDocs`：前台 `API 文档`，后台 `Admin API 文档`，两边同时打开时
  能区分。Redoc 不改写页面标题；页面里显示的 API 名称和版本取自 spec 的 `info.title`、`info.version`；
- 页面模板自带一小段内联样式：去掉 `body` 的默认外边距，暗色时给 `html` 涂和 Redoc 相同的底色。Redoc 只给根节点
  `div.redoc` 涂背景（颜色变量也定义在它上面），否则暗色下四周和滚动回弹区域会露出白色；
- Redoc 走 CDN 意味着 CDN 不可用时 `/docs` 白屏，但 `/openapi.yaml` 原文仍可取；Mermaid 加载失败时时序图显示为代码块，
  文字步骤照常可读。

## 场景指南

`/docs` 按模块展示场景指南：完成一项业务按什么顺序调用接口、客户端保存什么状态、失败后走哪个分支。单个操作的参数和响应
仍由操作本身描述。

- **位置**：写在两份 spec 的 `tags[].description`（`description: |`）里，一个 tag 一份；开头一句话说明模块（或子 tag 这一组）的
  范围，之后是各场景。不新增 tag 表达场景（tag 决定 oapi-codegen 的生成范围和模块归属）；不声明 `x-tagGroups`：Redoc v3 会隐藏没有列进
  分组的 tag，生成器和删除模块都不维护分组；
- **入口**：进入 tag 后，`##` 场景标题出现在左侧导航，与操作并列；tag 描述在标签页里排在操作列表之后。`info.description`
  末尾的"接入场景"一节只写一句固定说明，不维护场景索引（删除模块时还要清理，也会增加项目与 starter 的合并冲突）；
- **首页**：`info.description` 只写面向调用方的全局约定（前台：通用请求头、登录与令牌、错误与排查、列表分页；后台：会话、
  权限、错误与排查），用 `##` 分节（首页的左侧导航会列出这些标题），条目多的用列表或表格，不写成连续的段落；开发说明
  （spec-first、生成代码、校验方式）写在本文，不写进 spec；
- **标题**：每个场景用 `##` 开头，场景内不用 `###`（会进导航，且每个场景都有的小节会生成同名锚点），小节用加粗段落
  （`**调用步骤**`）。场景标题的锚点是 `#/<tag>/<标题原文>`，操作页是 `#/<tag>/<operationId 小写>`，所以 `##` 标题在同一
  tag 内唯一，只含中文、字母、数字和连字符，不能等于同一 tag 内任何 operationId 的小写形式，也不能等于它的子 tag 名。
  子 tag 的路由带父 tag 前缀：子 tag 页是 `#/<根 tag>/<子 tag>`，其下的场景和操作是 `#/<根 tag>/<子 tag>/<标题或操作>`，
  写成 `#/<子 tag>/...` 会打开"No page at this address"；
- **内容**按顺序、只写涉及的部分：目标与适用范围、`**前置条件**`、`**调用时序**`（Mermaid `sequenceDiagram`）、
  `**调用步骤**`（编号列表，每步链接到操作页；图和步骤表达同一件事，Mermaid 加载失败时步骤仍可独立使用）、
  `**客户端状态**`、`**异常与恢复**`、`**并发与幂等**`。不复制请求、响应 schema，不写表、Go 包和内部任务；行为事实以
  spec 和模块文档为准，场景只提炼调用方视角；
- **写法**：链接写成 `[文字](#/...)`，不带 title；不写 `{%`（Markdoc 的标签语法），不写原始 HTML（Mermaid 图源里的
  `<br/>` 除外）。Mermaid 消息里不写 `;` 和 `#`（Mermaid 的语句分隔符和实体前缀）；路径不带 `/v1`、`/admin/v1`
  前缀（与 Redoc 操作页的写法一致），消息尽量短：Redoc v3 的正文栏只有 450px 左右，消息会自动折行，图只缩到原始宽度的
  75%，再窄就横向滚动；
- **跨模块**：时序图只画本模块的接口，依赖其他模块的步骤写进前置条件并链接到对方的场景（billing 的购买链接到 user 的登录
  场景）。删除模块时 `tools/starter` 把同一份 spec 里指向它的链接改写为纯文字（`unlinkTags`，代码块里的内容不动），所以链接文字写场景名，
  不写"点这里"，退化后句子仍要通顺。operation 的 `description` 只写局部语义、前置条件和特殊错误，需要时用一行链接回所属
  场景，不复制时序图；
- **所有权**：starter tag 的描述归 starter，业务场景写在业务模块自己的 tag 里，见 [project.md](project.md) 的"所有权"；
  生成器建的 tag 只有一行描述，场景按真实调用方的需要补写，不为凑页面虚构流程。

检查：`api/scenarios_test.go` 的 `TestScenarios` 解析两份 spec 的 `info.description`、tag 描述和操作描述：`#/` 链接
（URL 解码后）必须按 Redoc 的路由（子 tag 带父前缀）指向本 spec 的 tag、属于该 tag 的操作（大小写不敏感）或该 tag 的
`##` 标题，且不带 title；`##` 标题按不区分
大小写唯一、字符合法、不与操作锚点相同（同样不区分大小写，Redoc 解析操作锚点时不区分）；代码块（```` ``` ```` 或 `~~~`）里的
内容不算链接和标题，规则与 `unlinkTags` 相同；tag 描述里没有 `###`；每个 mermaid 代码块之后、下一个 `##` 之前有编号列表。Mermaid 语法不在
Go 里检查：改了图要在浏览器里打开 `/docs` 看一遍，渲染失败的图只显示源码、在控制台记错误，不影响页面其余部分。

渲染：Redoc v3 把 mermaid 代码块输出为 `<code data-language="mermaid">`，外面包着带复制按钮的代码块
（`[data-component-name="CodeBlock/CodeBlock"]`），只做高亮；正文是虚拟化的，切换 tag 或滚动时节点会卸载、重新挂载，甚至
复用同一节点换内容。`api-docs.js` 运行在页面里一个移到屏幕外的同源 iframe 中，通过 `window.parent.document` 读写文档页：
Mermaid 画图时要反复量文字尺寸，量尺寸的临时元素挂在它所在的 document 下；挂在文档页时，Redoc 样式里大量的 `:has()` 让每次
插入都重算正文上千个元素的样式，一张图卡一两秒（展开菜单明显掉帧），挂在 iframe 的小文档里就没有这个代价。iframe 要参与
排版，所以不能 `display:none`；Mermaid 只能在它自己的 document 里查找元素，传 shadow root 当容器会渲染失败。
脚本注册 `MutationObserver` 后立即扫描一次（脚本加载完时 Redoc 往往已渲染完），变化防抖合并、渲染串行；不替换 Redoc 管理的
代码块，在代码块上记图源的哈希并隐藏，图插在它后面；每次扫描先清掉前一个兄弟不是对应代码块的旧图；每次挂载都重新渲染、
不缓存 SVG。图跟随 Redoc 的明暗：v3 在根节点 `div.redoc` 上用 `light` / `dark` 类表示（初始跟随系统，切换按钮只改这个类），
脚本监听它的 class，代码块上的标记同时记录图源和主题，切换后按 Mermaid 的 `default` / `dark` 主题重新渲染。依赖的 v3 行为
（`code[data-language]` 和外层代码块的输出结构、hash 路由、标题锚点规则和根节点的明暗类）在升级 Redoc 时要重新在浏览器里
验收：打开 `#/<tag>` 首屏是图、来回切换 tag 和滚动不重复插图、展开菜单不掉帧、场景标题和操作链接能跳转和刷新定位、切换明暗
后图跟着换主题、控制台没有新的 CSP 报错。

## 测试

- 通用行为（错误渲染、校验错误格式、panic 恢复、健康检查、API 文档）：
  `internal/platform/httpserver/server_test.go`，文档页和 CSP 的共用断言在 `internal/platform/httpserver/api_docs_test.go`；
  场景指南的链接与结构：`api/scenarios_test.go`；后台 server（Origin 校验、分组中间件、
  文档页、前端托管）：`internal/platform/httpserver/admin_test.go`；
- 通用请求校验、业务错误渲染、请求体过大：`internal/app/http_test.go`，用真实中间件链，
  只把 Repository 换成 `domaintest` 的 fake；
- 客户端请求头的解析、日志字段和 CORS：`internal/platform/httpserver/client_test.go`；
- 识别器和中间件的单测放在定义它的包里：会话识别器 `internal/modules/user/httpapi/middleware_test.go`，网关识别器和
  内部端口 `internal/platform/httpserver/gateway_identity_test.go`，门槛声明的解析与检查（最近验证、会员、启动检查）
  `internal/platform/httpserver/access_test.go`，按需识别、缓存头和识别器只在
  前台 `internal/platform/httpserver/identity_test.go`，两种模式结果一致 `internal/modules/user/httpapi/identifier_parity_test.go`；
- user 的登录链路和网关模式的端到端：`internal/modules/user/httpapi/` 下的 `chain_test.go`、`flow_test.go`、
  `login_client_test.go`、`gateway_test.go`；真实 OpenResty 里的网关鉴权：`deploy/baremetal/gatewaytest`（集成测试）。
