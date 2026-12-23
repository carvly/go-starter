# 鉴权

事实来源：`internal/platform/httpserver/identity.go`、`internal/platform/httpserver/credential.go`、`internal/platform/httpserver/access.go`、`internal/platform/apispec/`、`internal/platform/httpserver/gateway_identity.go`、`internal/archtest/user_identity_test.go`、`internal/platform/crypto/`、`internal/platform/oauth/`、`internal/kit/authn/`、`internal/modules/user/module.go`、`internal/modules/user/httpapi/`、`internal/modules/staff/adminapi/guard.go`、`deploy/baremetal/openresty/`

给接口加鉴权、改身份类型或密码与令牌的实现之前读这篇。各模块自己的规则跟模块放在一起，随模块一起删除：

- 前台用户（登录入口、会话、第三方登录链路、微信平台要点、业务怎么扩展用户）：
  [`internal/modules/user/docs/user.md`](../../internal/modules/user/docs/user.md)；
- 后台员工（账号、会话、登录退避、权限码、操作日志、应急恢复）：
  [`internal/modules/staff/docs/staff.md`](../../internal/modules/staff/docs/staff.md)。

## 两套身份体系

前台用户（user 模块：第三方登录、手机号验证码，面向 web、App、小程序）和后台员工（staff 模块：用户名 + 密码，只有同源的
后台 web）是两套独立的体系。两者的会话形式相同：都是服务端会话，凭据是不透明的随机令牌，库里只存摘要，每个请求查库，
吊销立即生效；不用自包含的签名令牌，也没有刷新。

| | 前台（user） | 后台（staff） |
|---|---|---|
| 登录方式 | 微信各入口、手机号验证码 | 用户名 + 密码 |
| 凭据的携带 | App、小程序：`Authorization: Bearer <令牌>`；Web：会话 cookie `__Host-session`（明文测试环境 `session`） | 会话 cookie `__Host-admin_session`（明文测试环境 `admin_session`） |
| cookie 的来源检查 | cookie 凭据的写请求，Origin 必须在 `HTTP_SESSION_COOKIE_ORIGINS` 里 | 写请求带了 Origin 时必须等于 `HTTP_ADMIN_ORIGIN`，`Sec-Fetch-Site` 是 `same-origin` 或 `none`（不带 Origin 的放行） |
| 规则在哪 | [user.md](../../internal/modules/user/docs/user.md) "职责与规则"里的"会话"一条 | [staff.md](../../internal/modules/staff/docs/staff.md) |

为什么后台不复用前台的登录体系：后台可能只有一两个人使用，不能依赖邮件、短信、企业 IdP 或第三方登录
（邮箱被盗就等于后台被盗）；后台只有一个同源的 web 客户端，不需要前台为 App、小程序准备的 Bearer 凭据和按 Origin 交付。

两套体系的会话 cookie 都按下发它的 origin 的协议决定带不带 `Secure`：https 和本机地址带（名字带 `__Host-` 前缀），登记在
`HTTP_INSECURE_ORIGINS` 的明文测试环境不带（名字不带前缀），见 [deploy-ci.md](deploy-ci.md) 的"配置"。

请求上下文里的身份按主体分类型（`internal/platform/httpserver/identity.go`：前台用户 `UserSession`，后台员工
`StaffSession`），一个 handler 读错了类型只会得到 401，不会把另一类主体的 ID 当成用户 ID。

## 前台鉴权：按需识别

> **只有"请求根本没带令牌"才是匿名。** 带了令牌，handler 要用身份时，要么鉴权成功，要么返回错误（401、403 或 5xx），
> 绝不降级成匿名。

"本请求带了什么凭据"只有一个定义：`internal/platform/httpserver/credential.go` 的 `httpserver.RequestCredential`，两种识别器
和登出都经它，同一个请求只算一次，与网关 `gateway_auth.lua` 的判断一致：

1. 有 `Authorization`（`httpserver.Authorization`：头存在且有非空值）：凭据来自它，两者都有时以它为准。有多个
   `Authorization` 头时按格式不对的令牌处理（不能只看第一个值：第一个为空、第二个有令牌的请求会被当成匿名）；认证方案按
   RFC 9110 不区分大小写（`Bearer`、`bearer` 都接受）；方案不是 Bearer、`Bearer` 后面为空、格式不对都是"带了无效令牌"；
2. 否则有值非空的会话 cookie（名字由 `httpserver.SessionCookie` 定义，见 user.md "职责与规则"里的"会话"一条）：凭据来自 cookie。同名非空
   cookie 多于一个按 `invalid_token` 处理，不猜取哪个；
3. 两者都没有："没带令牌"，匿名。

**cookie 凭据由 platform 处理**，拆出去的服务同样执行：

- **CSRF**：来源是 cookie 的写请求（GET、HEAD、OPTIONS 之外），Origin 必须在 `HTTP_SESSION_COOKIE_ORIGINS` 里，且
  `Sec-Fetch-Site` 为空、`same-origin` 或 `same-site`，否则 403 `cross_site_request`（`authn.ErrCrossSiteRequest`）。比后台
  严（后台允许不带 Origin）：浏览器的写请求都带 Origin，不带的是非浏览器客户端，它们应该用 `Authorization`；
- **清除**：识别结果是 `invalid_token` 或 `session_replaced` 且凭据来自 cookie 时，响应里下发清除会话 cookie 的
  Set-Cookie（httpOnly cookie 前端 JS 删不掉，不清会让之后每个读身份的请求都 401）；凭据来自 `Authorization` 时不下发；
- **启动检查**：前台 server 有识别器却没配 `HTTP_PUBLIC_BASE_URL`（它决定 cookie 的名字）时 `httpserver.New` 拒绝启动；
  `HTTP_SESSION_COOKIE_ORIGINS` 可以为空（没有 Web 端），不为空时每一项都要在 `CORS_ALLOW_ORIGINS` 里，否则 `config.Load` 失败。

**身份按需识别**：前台 server（`httpserver.New`）只把识别器（`httpserver.UserIdentifier`）登记进请求上下文，不读令牌、
不查会话；令牌在第一次读身份时才校验，结果缓存在本次请求里。读身份只有两个入口（`internal/platform/httpserver/identity.go`）：

| 入口 | 用于 | 没带令牌 | 带了令牌但识别失败 |
|---|---|---|---|
| `UserSessionFrom(c)` | 必须登录的操作 | 401 `authentication_required` | 原样返回错误 |
| `OptionalUserSessionFrom(c)` | 登录可选的操作 | `ok=false`（匿名） | 原样返回错误，handler 必须原样返回 |

于是：不读身份的操作（登录、回调、通用内容）不受令牌好坏影响（网关模式下有例外，见"网关鉴权"）；读身份的操作一定
拿到"有身份 / 匿名 / 错误"三者之一，没有"忘了挂中间件"这种失败方式——必须登录的操作即使漏挂 `Middleware()`，handler
里的 `UserSessionFrom` 照样拒绝匿名和无效令牌。识别器只登记在前台 server 上：后台和内部端口调用 `UserSessionFrom` 一律
`authentication_required`，不会按 `Authorization` 或 cookie 识别出一个前台用户。没有提供前台登录的模块时所有请求都是匿名。

识别成功时 `SetUserSession` 记下身份并把 `user_id` 写进日志关联字段（它换掉请求的 ctx）：登录可选的 handler **先读身份，
再取 `c.Request().Context()`**。识别器执行过的响应（不论结果）带 `Vary: Authorization`、`Vary: Cookie` 和 `Cache-Control: private`
（多行 `Cache-Control` 先合并；handler 设的 `no-store` 保留，`public` 换成 `private`；`private="Set-Cookie"` 这种只限制个别
字段的不算，照样追加 `private`）：同一个地址的响应因人而异，很多 CDN 不处理 `Vary`，真正的
防线是 `private`。

**两种识别器，由 `USER_AUTH_MODE` 二选一**，选择逻辑在 `internal/modules/user/module.go` 的 `Identifier()`，组合根
`internal/app/modules.go` 的 `userIdentity()` 把它交给前台 server（多于一个时前台 server 拒绝启动）。两种都给出完整身份
（`UserID`、`SessionID`、`AuthTime`、`AMR`、`ReauthUntil`），handler 不需要知道当前是哪一种：

- **`session`（默认）：会话识别器**（`internal/modules/user/httpapi/middleware.go` 的 `NewSessionIdentifier`）：
  经 `RequestCredential` 取令牌 → 检查格式 → 按令牌摘要查会话（`domain.Service.Authenticate`，见 user.md "职责与规则"里的"会话"一条）。
  吊销立即生效。令牌格式不对、会话失效返回 401 `invalid_token`，会话被
  登录策略顶掉（内置策略按设备类别）返回 401 `session_replaced`（见 user.md 的"会话策略"）；查会话的数据库查询失败也拒绝，但返回
  500：客户端只在 401 时清令牌（处理顺序见 `api/openapi.yaml` 开头的"登录与令牌"），服务端故障不会把用户登出；
- **`gateway`：网关识别器**（见下一节）：OpenResty 调 user 服务的校验端点实时查会话，换成签名的身份断言转给后端；后端用
  `internal/platform/httpserver/gateway_identity.go` 的 `NewGatewayIdentifier` 验证断言。按业务模块拆出独立部署
  的服务、或网关后面有其它语言的后端时才需要；单体部署用 `session`。

前台鉴权的错误（`authentication_required`、`invalid_token`、`session_replaced`、`recent_auth_required`、`auth_unavailable`）
定义在 `internal/kit/authn`：两种识别器返回同一个值，user 的 `domain/errors.go` 引用它们；cookie 凭据的来源检查失败是
403 `cross_site_request`（`authn.ErrCrossSiteRequest`，部署问题，客户端不清令牌）。两种 401 分开：没带令牌是
`authentication_required`（客户端去登录），带了令牌但无效、过期、会话失效是 `invalid_token`（客户端清令牌，GET 不带令牌
重试一次，非 GET 引导登录）。

## 网关鉴权

```
客户端 ──Authorization 或会话 cookie──> OpenResty（location /v1/，access_by_lua：<项目>_auth.lua，由 openresty/lua/gateway_auth.lua 渲染）
  清掉客户端带来的 X-Auth-*；没有 Authorization、Cookie 里也没有 "session" 子串 → 匿名放行（不发子请求）
  读完请求体 → 子请求 /_auth ──> api 内部端口 GET /internal/auth/verify
    （只转发 Authorization、Cookie、Host、X-Trace-Id、X-Forwarded-For，凭据原样转发）
    200 + X-Auth-Assertion → 转给后端
    200 + X-Auth-Status    → 转给后端（不读身份的操作照常处理；读身份的操作——必须登录和登录可选——返回对应的 401；
                             anonymous 后端不看）
    429（校验端点限流）    → 原样回给客户端
    其它（5xx、连不上）    → 网关直接 503 auth_unavailable
后端：读身份时 NewGatewayIdentifier 验证断言（有没有带令牌以后端收到的 Authorization 和 cookie 为准）
```

**网关不判断凭据**：取 `Authorization` 还是会话 cookie、cookie 叫什么、怎么解析，只由 `httpserver.ParseCredential` 判断，
校验端点和后端（`RequestCredential`）调同一个函数，两边看到同样的 `Authorization` 和 `Cookie`，判断不会不一致。Lua 只做
弱检测决定要不要校验：没有 `Authorization`、`Cookie` 里也没有 `session` 子串时放行（会话 cookie 的两个名字都含它，后端同样
判为匿名），所以只带别的 cookie（如 WAF 写的 `acw_tc`）的匿名请求不依赖 user 服务；误判只多一次校验，得到 `anonymous`。
弱检测只能放宽不能收紧：漏判会让后端把带会话 cookie 的请求当成网关没处理（503）。改会话 cookie 的名字时名字里要保留
`session`。多个 `Cookie` 头由
nginx 合成一个转给校验端点，多个 `Authorization` 头 nginx 直接 400。**主请求的请求头不改**：后端要靠"凭据来源是 cookie"做
CSRF 检查、在失效时清除 cookie，这两件事只在后端做。

**会话是否有效只由 `domain.Service.Authenticate` 判断**：会话识别器和校验端点共用 `httpapi/middleware.go` 的同一段代码，
网关不持有任何密钥（为什么不在网关里自己校验，见 [ARCHITECTURE.md](../ARCHITECTURE.md) 的"技术选型"）。

**为什么用 Lua 而不是 nginx 的 `auth_request`**：网关不可用时要返回和应用一致的 JSON 错误体（`auth_unavailable`），
`auth_request` 的子请求失败只能得到 nginx 的错误页；断言的有效期要从请求体读完之后算起（Lua 先 `ngx.req.read_body()`，
否则弱网慢上传会让断言在途过期），`auth_request` 在读请求体之前就发子请求；把结果转给上游要在 location 里写
`proxy_set_header`，会让 server 级的转发设置（`proxy_set_header`）全部失效，Lua 用 `ngx.req.set_header` 直接改请求头。

**身份断言**（`internal/platform/crypto/assertion.go`）：ES256（P-256）JWT，header 带 `kid`，`aud` 为
`gateway-assertion`，30 秒有效，每个请求重新签发（不是缓存）。claims
带 `sub`、`sid`、`auth_time`、`amr` 和 `reauth_until`（`auth_time + USER_REAUTH_WINDOW`，由签发方算好，验证方不需要
知道窗口长度）。用 ES256：只有 user 服务持有私钥，验证方拿到的公钥不能签名，拆出去的服务被攻破也伪造不了断言。

- 要签名而不是信任明文头：明文头的安全性完全依赖"客户端连不到后端""每个 location 都清头"，任何一个配错就是任意冒充；
- 不绑定具体请求（不签 method、path）：断言只在网关到后端的内网里出现，绑定要网关参与签名，收益不抵复杂度。代价是在内网
  截获的断言 30 秒内可以重放，只能冒充同一个人，靠内网隔离；
- 验证允许签发方与验证方 5 秒的时钟偏差，超过时按服务端问题返回 503；
- 开销：每个带令牌的请求多一次网关到 user 服务的内网 HTTP（keepalive 复用连接）和一次 ES256 签名、一次查库（会话模式
  只有读身份的请求才查库）。单体部署不开这个模式，没有额外开销。

**校验端点的契约**（`internal/modules/user/httpapi/verify.go`，挂在 api 的内部端口上，不进 spec：它是网关和 user 服务
之间的基础设施接口，不是客户端契约，和健康检查同类；Go 端单元测试逐行覆盖下表，Lua 与 Go 之间的约定由
`deploy/baremetal/gatewaytest` 在真实 OpenResty 里验证）：

| 情况 | 响应 |
|---|---|
| 会话有效 | 200，`X-Auth-Assertion: <断言>`，`Cache-Control: no-store` |
| 没带凭据（`ParseCredential` 取不到） | 200，`X-Auth-Status: anonymous` |
| 令牌无效、会话失效、同名会话 cookie 不止一个 | 200，`X-Auth-Status: invalid_token` |
| 会话被登录策略顶掉 | 200，`X-Auth-Status: session_replaced` |
| 同一个客户端 IP 超过限流额度 | 429（网关原样回给客户端）。内部端口按客户端 IP 限流，额度同 `HTTP_GLOBAL_RATE_LIMIT_PER_SECOND`、与前台分开计数；IP 取自网关转来的 `X-Forwarded-For`，前提是 `HTTP_TRUSTED_PROXY=true`，否则所有客户端共用网关这一个 IP 的额度 |
| 查会话失败、没有配置签名私钥 | 500（网关返回 503） |

**后端识别器的结果**：有没有带令牌以后端自己收到的请求经 `RequestCredential` 判断（`Authorization` 或会话 cookie），**不以
"有没有断言"判断**。网关把 `Authorization` 和 `Cookie` 原样转给后端（`deploy/baremetal/openresty/project.conf` 没有清它们）；
某个 location 漏挂 Lua 时，带有效令牌的请求到达后端同样没有断言，以"没有断言"判匿名会把已登录用户悄悄当成匿名。cookie
凭据的 CSRF 检查和失效时清 cookie 也在这一步，与会话识别器相同。

| 凭据（`RequestCredential`） | 断言 / 状态头 | 结果 |
|---|---|---|
| 没有 | （不看） | 匿名 |
| 来自 cookie 的写请求，来源检查不通过 | （不看） | 403 `cross_site_request` |
| 有 | 断言有效 | 有身份 |
| 有 | 断言验不过（`kid` 不认识、签名不对、过期、格式不符） | 503 `auth_unavailable` |
| 有 | 没有断言，`X-Auth-Status: session_replaced` | 401 `session_replaced` |
| 有 | 没有断言，`X-Auth-Status` 为其它值 | 401 `invalid_token` |
| 有 | 既没有断言也没有 `X-Auth-Status` | 503 `auth_unavailable`：网关没处理这个请求（漏挂 Lua 或绕过网关直连），是部署配置错误，错误日志写明"gateway did not authenticate this request" |

由此网关模式有一条契约：**网关必须把 `Authorization` 和 `Cookie` 原样转给后端**（`deploy/baremetal/gatewaytest` 断言）。
换用会在验证后剥掉凭据的网关时，所有已登录用户都会被当成匿名。

网关模式下"不读身份的操作不受令牌好坏影响"只对令牌本身成立：Lua 对 `/v1/` 下所有带令牌的请求都先调 `/_auth`，校验端点
被限流（429）或不可用（503）时，带令牌的请求都受影响，包括登录和登出；令牌无效则不受影响（网关只转发 `X-Auth-Status`，
不读身份的操作忽略它）。客户端持有令牌时所有请求都带它，接受这个代价，不在客户端区分路径。

网关先清掉客户端带来的断言，经网关到达的断言一定是 user 服务签的，验不过只能是服务端的问题（密钥轮换漏配、公钥贴错、
时钟偏差）：返回 401 会让客户端清令牌，把用户登出。错误日志里区分两类原因（`crypto.ErrAssertionInvalid`
多半是公钥贴错或伪造，`ErrAssertionUnavailable` 多半是轮换漏配或时钟偏差）。`X-Auth-Status` 不签名：伪造它只能让
自己被拒绝。客户端直连后端时自带的断言验不过签名，所以"客户端连不到后端""每个 location 都清头"只是纵深防御，配错
不会变成任意冒充；但能直连的人可以制造 503 和错误日志，后端端口（前台、内部端口）都只能让网关连到。

**配置**：

| 配置 | 归属 | 说明 |
|---|---|---|
| `USER_AUTH_MODE` | user 模块 | `session` 或 `gateway`；`gateway` 时必须配 `GATEWAY_ASSERTION_PUBLIC_KEYS` |
| `USER_ASSERTION_SIGNING_KEY`、`USER_ASSERTION_SIGNING_KID` | user 模块（只在 user 服务上） | 签名私钥（PKCS#8 DER 的 base64）和 `kid`，成对配置；P-256，且公钥清单里必须有它对应的公钥，否则启动失败 |
| `GATEWAY_ASSERTION_PUBLIC_KEYS` | 基础设施（`internal/config`，只读环境变量） | `kid:公钥` 列表（SPKI DER 的 base64），所有验证方用同一份；拆出去、没有 user 模块的服务也能加载 |
| `HTTP_API_INTERNAL_ADDR` | 基础设施 | api 内部端口的地址，为空时不启动 |
| `HTTP_PUBLIC_BASE_URL` | 基础设施（`internal/config`） | 前台 API 的公开 origin，决定会话 cookie 的名字；前台 server 有识别器（两种模式都算）时必填，漏配启动失败 |
| `HTTP_SESSION_COOKIE_ORIGINS` | 基础设施（`internal/config`） | Web 前端的 origin：登录经 cookie 交付令牌、cookie 凭据的写请求只接受这些 Origin、浏览器授权只跳回这些 origin；没有 Web 端时留空 |

签发方不把"由私钥推出的公钥"自动加进自己的验证集合：那样签发方自己验得过，清单里漏了这把公钥的其它服务却全部失败。
所以 user 模块加载配置时读同一个 `GATEWAY_ASSERTION_PUBLIC_KEYS`，检查清单里有自己正在用的公钥。部署、切换顺序和
密钥轮换见 [deploy-ci.md](deploy-ci.md) 的"网关鉴权"。

**排查**：校验结果、已加载的公钥和网关访问日志的 `auth` 字段见 [observability.md](observability.md) 的"指标"。

**拆出去的服务**：没有 user 模块的代码，在自己的组合根里把 `httpserver.NewGatewayIdentifier(Infra 的验证器)` 交给
`httpserver.Deps.UserIdentifiers`（有了识别器就必须配 `HTTP_PUBLIC_BASE_URL`，漏配启动失败；Web 经 cookie 访问它时还要配
同一份 `HTTP_SESSION_COOKIE_ORIGINS`，否则 cookie 凭据的写请求都是 403 `cross_site_request`），把 `apispec.ParseAPIOperations(api.OpenAPISpec)` 交给 `httpserver.Deps.Operations`，
必须登录的操作挂 `httpserver.NewRequireUser()`。† 操作和会员操作的门槛由前台 server 按声明检查，不需要另外接线（断言带
`reauth_until`，网关模式下照样能判断最近验证）；注册了会员操作的服务还要一个 `httpserver.Membership`，没有 billing 的
服务需要远程实现。生成器和 archtest"恰好一个模块提供前台登录"的规则在拆分时随各服务的组合根
一起重新设计（见 [modules.md](modules.md) 的"拆成独立部署的服务：前置条件"）。

## 给操作加鉴权

前台操作的访问前提分两类，强制的位置不同：

- **身份**（必须登录、登录可选）：handler 要知道是谁才能干活，强制点天然在读身份的那一行（`UserSessionFrom`、
  `OptionalUserSessionFrom`）；spec 的 `security` 是给客户端的文档，`mw.Auth` 只负责提前拒绝。写错 spec 或漏挂 `mw.Auth`
  不会造成越权，只是文档不准或 401 晚一步；
- **门槛**（最近验证、会员）：handler 不需要也能运行，没有天然的强制点。所以只写在 spec 里，由前台 server 统一检查，
  模块代码里没有门槛——不存在"漏挂"。

spec 的 `security` 这样写（客户端的处理写在 `api/openapi.yaml` 开头的"登录与令牌"，以它为准）：

| 类别 | spec `security` | 服务端 | 例子 |
|---|---|---|---|
| 必须登录 | 默认（`bearerAuth`） | 挂 `mw.Auth`，handler 用 `UserSessionFrom` | `getMe` |
| 登录可选（只用于 GET） | `[{}, {bearerAuth: []}]`，并声明 401（`$ref: "#/components/responses/Unauthorized"`）；描述写明匿名和登录时各返回什么 | 什么都不挂，handler 用 `OptionalUserSessionFrom` | 首页推荐 |
| 不读身份 | `[]` | 什么都不挂，不读身份 | 登录流程、支付回调 |
| 必须登录 + 最近验证（† 操作） | `[{bearerAuth: [recent_auth]}]`，声明 401、403（`Forbidden`） | 同必须登录；门槛由 server 检查，不满足 403 `recent_auth_required` | 注销、换绑 |
| 必须登录 + 会员 | `[{bearerAuth: [member]}]`，声明 401、403（`Forbidden`） | 同必须登录；门槛由 server 检查，不是会员 403 `membership_required` | 只给会员的功能 |

门槛写在 security requirement 的角色名里（OpenAPI 3.1 起非 oauth2 方案也可以写角色），Redoc 显示为
"Required scopes"，oapi-codegen 不读它（生成代码不变）。规则由 `apispec.ParseAPIOperations` 检查，写错时服务启动失败
（`internal/platform/apispec` 只依赖 yaml，组合根、前台 server、删除工具共用这一套规则）：

- 角色只有 `recent_auth` 和 `member`（现在是会员，任一级别都算；会员门槛不分级别）；可以组合，同一项里是"且"：
  `[{bearerAuth: [member, recent_auth]}]`；
- 带角色的 `security` 只能有这一项：不能和 `{}`（登录可选）并存，也不能有第二种方式（多项是"或"）；
- 根级 `security` 不能带角色：门槛写在需要它的操作上，不让没写 `security` 的操作悄悄继承；
- 带门槛的操作声明 401 和 403（`internal/app/spec_security_test.go`）。

**门槛怎么执行**（`internal/platform/httpserver/access.go`）：组合根把 `apispec.ParseAPIOperations(api.OpenAPISpec)`
交给 `httpserver.Deps.Operations`（`internal/app/api_spec.go`）。前台 server 换掉 Echo 的 router，注册路由时按"请求方法 +
路由模板"查声明，给有门槛的操作把 handler 包一层检查。所以检查在操作级中间件（按 IP 限流、只接受 JSON、`mw.Auth`）之后、
handler（含请求体绑定）之前，现有顺序不变。检查依次：读身份（`mw.Auth` 识别过时命中本次请求的缓存，漏挂时在这里拒绝匿名）→
会员 → 最近验证（比较 `UserSession.ReauthUntil`，窗口是 `USER_REAUTH_WINDOW`）。先会员后最近验证：两者都不满足时
用户先看到"开通会员"，不会白验证一次。查会员失败返回 500，不放行；每次现查、不缓存，到期和退款收回立即生效。

`New` 在全部路由注册完之后检查，只看本 server 注册了的路由（模块测试、拆出去的服务只注册一部分操作；"spec 的每个操作
都已注册"由 `TestRoutes_MatchOpenAPISpec` 检查单体）：

- 注册了 `Operations` 里没有的业务路由，拒绝启动（漏传 `Operations` 时所有路由都查不到，同样启动不了）。查不到时不从
  router 的 `Add` 返回错误：生成的注册代码走 `echo.Group.Add`，它遇到错误直接 panic，启动会崩溃而不是返回说明；
- 注册了带 `member` 的操作时，`Deps.Membership` 必须恰好一个（组合根的 `membership()`，由 billing 的 `Membership()` 提供：
  当前级别大于 0 就是会员）；多于一个提供方总是拒绝。

平台认识"会员"，但只认识契约 `httpserver.Membership`（`IsMember`）——不知道会员从哪来、怎么买、分几级，与它认识"前台用户
身份"而不认识 user 模块是同一种关系。

**会员门槛和按级别给不同内容**：整个接口只给会员，写 `member`，模块代码什么都不加。门槛只区分会员和非会员，不分级别；"专业版多给 10 张图"这类
按级别给不同内容的逻辑是业务规则，仍由 handler 经窄端口查级别（见 `internal/modules/billing/docs/billing.md` 的"业务模块怎么
接入"），要区分级别的接口也这样做。删除 billing 时，tag 下有 `member` 操作的模块一起删除（`tools/starter` 从 spec 推导这种依赖，见
[modules.md](modules.md) 的"删除一个模块"）：把门槛降成"只要登录"等于把付费功能变成免费，删除工具不替业务改产品规则。

**必须登录**：模块的 `Deps` 收一个 `Auth echo.MiddlewareFunc`，由组合根传入 `userM.Middleware()`（实现是
`httpserver.NewRequireUser()`，与 user 无关；从 `userM` 拿是为了让模块在 `modules.go` 里依赖 user，删除演练会连带处理）；在
`httpapi/routes.go` 的 `OperationMiddlewares` 里按 operationId 挂上，在 handler 之前（早于请求体绑定）拒绝匿名和无效令牌，
spec 里对应操作去掉 `security: []`。这个中间件只能由前台登录的提供方给出：业务模块经 `Deps` 拿，组合根从 `userM` 拿；其它
代码（包括组合根）直接用 `httpserver.NewRequireUser` 由 `internal/archtest` 拦下。

```go
// internal/modules/<m>/httpapi/routes.go
func Register(g *echo.Group, h *Handler, mw Middlewares) {
	oapi.RegisterHandlersWithOptions(g, h, oapi.RegisterHandlersOptions{
		OperationMiddlewares: map[string][]echo.MiddlewareFunc{
			"createThing":    {mw.Auth},
			"dangerousThing": {mw.Auth}, // spec 声明 recent_auth：门槛由 server 在这些中间件之后检查
		},
	})
}
```

**登录可选**：只用于 GET，并声明 401（`internal/app/spec_security_test.go` 强制，操作没写 `security` 时按继承的根级判断）。写操作（提交、生成、收藏等）是用户以自己的身份做的事，要么
必须登录，要么不读身份：令牌失效时客户端不能把它改成匿名重做。handler 先读身份，错误原样返回：

```go
func (h *Handler) ListFeed(c *echo.Context, params oapi.ListFeedParams) error {
	s, ok, err := httpserver.OptionalUserSessionFrom(c)
	if err != nil {
		return err // 带了令牌但识别失败：不降级成匿名
	}
	ctx := c.Request().Context() // 读完身份再取 ctx，日志才有 user_id
	if !ok {
		return h.generic(c, ctx, params)
	}
	return h.personalized(c, ctx, s.UserID, params)
}
```

丢弃错误（`s, ok, _ := httpserver.OptionalUserSessionFrom(c)`、丢弃整个结果，或不直接调用而取函数值）由 `internal/archtest`
拦下；包一层函数再丢弃错误、拿到错误后自己判断吞掉，规则查不出，评审时注意。按用户限流
（如 billing 的 `perUser`）用 `UserSessionFrom` 取键，只适用于必须登录的操作；登录可选的操作需要限流时，键是"有身份按
用户、匿名按 IP"（经 `OptionalUserSessionFrom`）。

生成器的 `web.auth` 生成必须登录（`{mw.Auth}`），`web.optional_auth` 生成登录可选（spec 和 handler 里的
`OptionalUserSessionFrom`），`web.member` 生成会员门槛（spec 的 `member` 和 403）；† 操作生成后在 spec 里加 `recent_auth`。
`REPO-AUTH-MISSING` 检查 `web.auth` 恰好有一个模块提供前台登录（`Middleware()` 和 `Identifier()`），`REPO-MEMBER-MISSING`
检查 `web.member` 恰好有一个模块提供会员（`Membership()`），见 [generator-rules.md](generator-rules.md)。

管理类操作（新建、修改、调整业务数据）放在后台接入面，由员工的会话和权限码保护（见
`internal/modules/staff/docs/staff.md`），不是"登录用户即管理员"。后台操作不需要上面这些，写 `x-permission` 即可。

## 必须保持的安全性质

- 密码哈希是 Argon2id（`alexedwards/argon2id`，`internal/platform/crypto`），参数从基础设施配置
  （`ARGON2_*`）显式传入，不依赖库默认值，按部署环境内存和登录 QPS 压测调整。现在只有后台
  员工的密码用它，前台加密码登录时复用同一组参数；
- 会话和权限每个请求都查库、不缓存，查询失败必须拒绝（fail closed）：吊销、停用、收回权限立即生效。前台的查询失败
  返回 500 而不是 401，拒绝不变，只是不让客户端误以为登录失效；
- 登录失败对客户端不暴露原因（账号是否存在、第三方的具体错误），细节只进日志；
- 前台和后台各自模块的具体规则见上面两篇模块文档。

## 注销前的外部订阅复核

本地会话和账号状态不能证明外部订阅已经停止。模块实现的 `user.DeletionGuard` 在注销事务外运行，可以复核外部状态，但不能把
网络调用放进注销事务。billing 在 `internal/app/adapters_user_billing.go` 登记这项检查：本人付费且仍在自动续费的 Apple
订阅返回 `billing_active_subscription`，Apple 状态不可确认返回 `billing_subscription_status_unknown`，都阻止注销；本地已取消
也要向 Apple 复核，家庭共享不阻塞。用户先取消续费并等已付期结束，或处理完阻塞项后再注销。

实际删除由 `DataCleaner` 与订阅入账共用用户锁串行：保留订阅 tombstone 和财务事实，删除会员数据；迟到通知只补财务记录，不能
重建会员。通用注销流程见 `internal/modules/user/docs/user.md`，订阅状态与保留窗口见
`internal/modules/billing/docs/billing.md`。
