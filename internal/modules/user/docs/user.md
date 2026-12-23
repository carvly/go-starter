# user 模块：前台用户

事实来源：`internal/modules/user/`、`internal/platform/oauth/`、`internal/platform/sms/`

改 `internal/modules/user/` 或 `internal/platform/oauth/` 之前读这篇；跨模块的鉴权机制（前台鉴权的两种模式、给操作加
鉴权、安全性质）见 `docs/agents/auth.md`。本文随模块一起删除。

## 职责与规则

`internal/modules/user/` 管前台用户：账号的后台管理、登录（微信四个入口、手机号验证码，按需启用）、
会话、重新验证、绑定/解绑、注销，以及供其它模块挂载的前台鉴权中间件。

- **用户的后台管理**：`users` 表和后台的列表、详情、停用 / 启用（`user:read`、
  `user:disable`、`user:enable`）由生成器生成（描述文件存为夹具
  `tools/gen/testdata/fixture_user.yaml`，**已冻结**：登录代码是生成器管理范围之外的
  手写代码，不再对 user 模块重新 `gen apply`，见 `docs/agents/generator.md`）。生成之后
  手写加了用户详情页的登录方式列表（`listUserIdentities`）、会话列表（`listUserSessions`，
  都是 `user:read`）和踢下线（`kickUserSession`，`user:kick`）。账号只能经登录创建，
  后台不能新建或编辑。列表的搜索词 `q` 在 `Service.List` 里解释：去掉首尾空白后是合法 UUID 时按用户 ID 精确查找
  （`UserFilter.ID`，规范成小写），否则按昵称不区分大小写包含（`UserFilter.Keyword`），管理员可以直接贴工单里的用户 ID。
  后台用户详情是带页签的布局（`routes/_authed/users/$id.tsx`）："基本信息"（资料、登录方式、会话）是 user 自己的 index
  子路由，其它模块按 `docs/agents/admin.md` 的"详情页的子页签"挂自己的页签（如 billing 的「会员」），user 不认识它们。
  页签的 `order`：基本信息 10，starter 模块 20–49，业务项目 50 起。停用
  （`Service.Disable`）在同一个事务里先改状态、再用另一条语句吊销该用户全部未吊销的会话
  （`user_sessions`），会话校验每次都查库，停用立即生效。吊销不能和改状态写进同一条语句（数据修改的 CTE），
  原因见 `docs/agents/transactions.md` 的例子。
- **登录方式**：`user_identities` 表，`(provider, subject)` 唯一定位，每种 provider
  每个账号最多一个，绑定新的就替换旧的。现在有微信（`subject` 是 unionid）和手机号（`phone`，`subject` 是 E.164 号码）；
  邮箱/手机号只能由验证码流程创建，第三方声明的邮箱不落库也不成为登录方式。微信各入口的 openid 单独存 `wechat_openids`（支付、模板消息用），
  换绑成另一个 unionid 时先删该账号全部 openid 再写入。
- **登录入口**：网站应用扫码、服务号网页授权走浏览器 OAuth 流程
  （`internal/platform/oauth/` 的 `Provider`：一次性 state + 浏览器绑定 cookie 防
  登录 CSRF，登录多一步兑换）；小程序 `wx.login`、App SDK 走原生接口
  （`Native`）。第三方的 code 换身份在事务之外同步完成；"解析账号"的安全规则
  写在 `domain` 的 `Service.Login`（建号或登录已有账号）和 `Service.ResolveBind` 里，所有入口只能经过它们。
- **通用链路**：流程按 provider 的能力声明工作，新增 provider 不改流程、表结构和 spec。
  - 浏览器：`Provider.Capabilities()` 返回 `BrowserCapabilities{PKCE, Nonce}`。声明了的，发起时由
    `domain` 的 `StartOAuthFlow` 生成 verifier（43 个字符）和 nonce，随 state 行存进 `oauth_states`
    的 payload；授权链接带 `oauth.S256Challenge(verifier)` 和 nonce；回调一次性取出 state 行，把
    verifier、nonce 和回调的全部参数（`ExchangeParams.Callback`）交给 `Exchange`。重新验证时
    `AuthorizeParams.Reauthenticate` 为真，provider 自行加 `prompt` 之类的参数。provider 专有的回调参数
    （如微信快照页的 `is_snapshotuser`）由 provider 自己处理，流程只把哨兵错误映射成结果码。
  - 回调同时接受 GET 和表单 POST（`response_mode=form_post`），两者走同一个 `handleOAuthCallback`。
  - 原生：`Native.Capabilities()` 返回 `NativeCapabilities{Nonce}`。声明了 nonce 的，客户端先调
    `POST /v1/auth/native/{provider}/nonce`（`oauth_states` 的 `kind=nonce`，绑定 provider，5 分钟），
    再随凭证提交；流程一次性核销后交给 provider 比对 id_token，截获的 id_token 因此无法重放。原生请求
    体的 `code`、`id_token`、`nonce`、`name` 都是可选的，缺了 provider 需要的字段返回
    `oauth.ErrMissingCredential`；所有原生入口都经 `httpapi` 的 `verifyNative`。
  - 校验失败对客户端一律是登录失败；`oauth.ErrNoUnionID`（应用没绑定开放平台）按错误级别记录，便于报警。
- **入口按需启用**：四个入口是组合关系，产品用到哪个就配哪个应用的凭据。
  `WECHAT_<WEB|MP|MINI|APP>_APP_ID` 和 `_SECRET` 成对配置才启用
  （`WeChatAppCredentials.Enabled`），都留空就不启用，只配一半启动失败。`providers.go` 的
  `wechatRegistry` 只登记启用的入口；请求未启用的入口（登录、绑定、重新验证）和未知入口
  一样返回 400。注册表的装配在 `providers.go`。
- **会话**：每次登录建一行 `user_sessions`，只发一个凭据——**不透明的会话令牌**：`secrand.URL(32)`（43 位 base64url），
  不带 sid 和任何声明；库里只存摘要 `secrand.Hash(token)`（`user_sessions.token_hash`，唯一约束），明文只出现在登录
  响应里（`domain.IssuedSession`）。没有刷新：会话从登录起最长 `USER_SESSION_MAX_AGE`（默认 30 天，绝对过期，不随使用
  延长），超过 `USER_SESSION_IDLE_TIMEOUT`（默认 7 天）没有使用也失效，期间令牌一直可用。
  - **每个请求按令牌摘要查会话行**（`domain/session.go` 的 `Authenticate`，带 `users.status`）：先检查令牌格式（长度和
    字符集不符的不查库），再 `GetValidByTokenHash`；吊销、过期、空闲超时、账号停用立即生效，不加缓存；查询失败也拒绝，
    但返回 500（见下文"必须保持的安全性质"）。查不到有效会话时再 `GetByTokenHash` 查一次原始行，被登录策略顶掉的返回
    `session_replaced`，其余一律 `invalid_token`；
  - **`last_used_at` 节流更新**（`touch`）：距上次更新超过 `touchInterval`（1 分钟）才写库，大多数请求只有一条查询；空闲
    判断因此有约 1 分钟的误差。更新失败只记 Warn、不拒绝请求；
  - **交付按请求 `Origin`**（`httpapi` 的 `respondWithSession`）：Origin 在 `HTTP_SESSION_COOKIE_ORIGINS` 里 → 令牌只进
    会话 cookie，响应体 `delivery=cookie`、不含 `token`；否则（App、小程序）`delivery=body`，令牌在响应体的 `token`；
  - **Web 的会话 cookie** 由 platform 定义（`httpserver.SessionCookie`，模块经 `user.Deps.SessionCookie` 拿到，和前台 server
    识别的是同一个定义）：`HTTP_PUBLIC_BASE_URL` 是 https 或本机地址时名字是 `__Host-session`，明文 origin 是 `session`；
    httpOnly、SameSite=Strict、Path=/，Max-Age 到会话的绝对过期时间。前台 server 识别凭据时 `Authorization` 优先，没有才取
    会话 cookie（`httpserver.RequestCredential`）；同名非空 cookie 多于一个按 `invalid_token` 处理，不猜取哪个；
  - **CSRF**：凭据来自 cookie 的写请求（GET、HEAD、OPTIONS 之外），Origin 必须在 `HTTP_SESSION_COOKIE_ORIGINS` 里，且
    `Sec-Fetch-Site` 为空、`same-origin` 或 `same-site`，否则 403 `cross_site_request`（`authn.ErrCrossSiteRequest`）。
    SameSite=Strict 代替不了它：同站的其它子域名发出的请求也算 same-site。检查在 `RequestCredential` 里，任何取用 cookie
    凭据的地方都绕不过，不取凭据的操作（支付回调、表单回调）不受影响；
  - **失效清 cookie**：识别结果是 `invalid_token` 或 `session_replaced` 且凭据来自 cookie 时，前台 server 在这次响应里下发
    清除 cookie 的 Set-Cookie（httpOnly cookie 前端删不掉），浏览器的下一个请求就是匿名请求；
  - **登出**（`POST /v1/auth/session/logout`，不带请求体，`security: []`）：经 `RequestCredential` 取令牌（cookie 凭据同样
    做 CSRF 检查，跨站请求不能把用户强制登出），`Service.Logout` 按摘要吊销；幂等，令牌缺失、格式不对、查不到或会话已
    失效都返回 204；凭据不来自 `Authorization` 时响应同时清除会话 cookie（来自 `Authorization` 时吊销的不是 cookie 里的
    会话，cookie 留着，由它自己登出）；
  - **其它结束当前会话的操作同样清 cookie**（`httpapi` 的 `clearEndedCookieSession`）：踢掉当前会话
    （`DELETE /v1/me/sessions/{id}`，id 是本次请求的会话）且凭据来自 cookie 时清；注销（`DELETE /v1/me`）吊销了全部会话，
    无论凭据来自哪里都清。不在响应里清的话，失效的 cookie 要等下一个读身份的请求返回 `invalid_token` 才清掉。
- **两种前台鉴权**（`USER_AUTH_MODE`）：默认按会话令牌查会话；网关鉴权时网关调本模块的校验端点
  （`httpapi/verify.go`，经 `RegisterInternalHTTP` 挂在 api 内部端口上）换身份断言。机制见 `docs/agents/auth.md` 的
  "前台鉴权：按需识别"。
- **会话记录的客户端**：`user_sessions.client` 和 `users.signup_client` 的宿主和形态由**登录入口**决定：浏览器兑换
  固定是 `web`；小程序、小游戏各有自己的 AppID，入口就决定了客户端（现在只有 `wechat-miniprogram`；小游戏没有入口，
  接入时按下文"接入新的登录方式"新增 `wechat-minigame`），不看请求头；微信移动应用在
  Android、iOS、鸿蒙上共用一组 AppID，系统取客户端自报的请求头 `X-Client-Platform`（可以伪造，只用于展示），必须是
  `android`、`ios`、`harmonyos`，
  并且请求体必须带 `device_class`（`phone`、`tablet`），否则返回 400 `client_platform_invalid` /
  `device_class_invalid`（`device_class` 取值不对时 spec 的校验先拦下，返回 `invalid_request`）。这两项在校验凭证（`verifyNative`）之前检查，授权码和 nonce 还没用掉，客户端修正后可以
  直接重试。入口与客户端的对应登记在 `providers.go` 的 `nativeClients`（`TestNativeClients_CoverEveryNativeEntry`
  检查每个原生入口都登记了）。`client_version`、`client_os`（客户端所在的系统，按 `httpserver.ClientInfo` 推出：App 由端决定，小程序入口按
  入口决定的客户端取 `X-Client-OS`，不按请求头里的端推）取自请求头，不合法就不记，
  只用于展示（"我的会话"、后台会话列表）；和 `user_agent`、`ip` 一样只记登录那一刻，之后不更新。安装 ID 不落库：
  一串 UUID 在会话列表里没有展示价值，有按设备管理会话的需求时再加。客户端判断 `device_class`：iOS 用
  `userInterfaceIdiom == .pad`，Android 按屏幕最短边 ≥ 600dp。接入微信小游戏后，只要绑定在同一个开放平台账号下，
  它与小程序、App 是同一个 unionid、同一个账号；抖音是另一套身份体系，接入时是新的 provider，不并进 `wechat`。
- **登录与停用、注销并发**：`ResolveLogin` 以 `Repository.TouchLogin` 的条件 UPDATE（`status = 'active'`）判断
  账号状态，不先读再判断；这条 UPDATE 同时锁住用户行，同一账号的并发登录在登录事务里排队。
- **登录接口的防护**：`/v1/auth/*` 的操作（发起授权、回调、兑换、原生登录、签发原生 nonce、验证码发送与登录、登出）
  和已登录的验证码操作（绑定、重新验证的发码与提交）在全局限流之外再按 IP 限流，每秒 5 次（`module.go` 的常量 `authRatePerSecond`，不可配置），配了
  Redis 时多实例共享计数；带请求体的操作只接受 `application/json`，表单等其它类型返回
  415（`httpapi/json_only.go`，挂在哪些操作上见 `httpapi/routes.go`），跨站页面不触发
  预检的表单请求到不了 handler（登出没有请求体，不挂它，跨站请求由会话 cookie 的 CSRF 检查拦下）。唯一的例外是表单 POST 回调（`oauthCallbackForm`）：第三方本来就用跨站
  表单回调，防护由一次性 state 和绑定 cookie 承担——绑定 cookie 是 `SameSite=None; Secure`，只在发起
  授权的浏览器里有，跨站表单带不来别人的。`HTTP_PUBLIC_BASE_URL` 是明文 HTTP 的测试环境里 cookie 不带 Secure、绑定 cookie
  退到 `SameSite=Lax`、会话 cookie 名是不带 `__Host-` 前缀的 `session`（见 [deploy-ci.md](../../../../docs/agents/deploy-ci.md) 的"配置"）。
- **前台 server 的配置**：`HTTP_PUBLIC_BASE_URL`（浏览器 OAuth 流程 redirect_uri 的 origin，也决定会话 cookie 的名字）和
  `HTTP_SESSION_COOKIE_ORIGINS`（Web 前端的 origin）描述的是前台 server，属于基础设施配置，由 `internal/config` 读取和
  校验（`HTTPConfig.PublicBaseURL`、`HTTPConfig.SessionCookieOrigins`），组合根经 `user.Deps.PublicBaseURL`、
  `user.Deps.SessionCookie` 交给模块。每一项都必须是浏览器会发出的规范 origin（小写 `scheme://host[:port]`，不带默认端口、
  路径和用户信息），不规范时启动失败；`HTTP_PUBLIC_BASE_URL` 是明文 origin 时要登记在 `HTTP_INSECURE_ORIGINS`。前台 server
  有识别器时没配 `HTTP_PUBLIC_BASE_URL` 拒绝启动；来源名单可以为空（没有 Web 端）。`WECHAT_*` 不是
  必需项，见上面的"入口按需启用"（校验在 `internal/modules/user/config.go` 的 `LoadConfig`）。
- **当前账号**：`GET /v1/me` 返回昵称和头像（`Service.Get`），客户端冷启动、登录后取一次。
- **我的会话、我的登录方式**：`GET /v1/me/sessions`（只列有效会话：已吊销、过期、空闲超时的都不列）和
  `GET /v1/me/identities` 按 cursor 分页，按创建时间倒序（`PageByUser`）；登录方式带给本人看的 `display`
  （`Identity.Display`：手机号用 `maskTarget` 脱敏，微信是授权时的昵称），不返回完整号码和 unionid；后台用户详情页
  的两个列表和账号内部逻辑用全量的 `ListByUser`。
- **重新验证**：† 操作要求 `auth_time` 在 `USER_REAUTH_WINDOW`（默认 10 分钟）内。† 操作在 `api/openapi.yaml` 的 `security`
  声明 `recent_auth`，由前台 server 统一检查（见 `docs/agents/auth.md` 的"给操作加鉴权"）。账号有手机号时只能用短信验证码重新验证；
  没有手机号的账号用微信（小程序入口静默完成，客户端在注销/换绑前自己弹确认框）。强度规则在 `Service.Reauthenticate`
  共用的 `checkReauthStrength` 里，浏览器回调、原生、验证码三条路径都经过它；门槛检查只看时间，不另外检查 amr。
- **注销**：`DELETE /v1/me`（†）在一个事务里置 `status=deleted`、清空昵称头像、
  吊销全部会话、删除全部登录方式和 openid，并发布 `user_deleted` 事件
  （worker 在 user 的 `jobs/` 里，清理器在组合根通过 `userM.AddDataCleaner(...)` 登记，
  见 `docs/agents/queue.md`）。注销前先跑其它模块登记的前置检查（`domain.DeletionGuard`，组合根用
  `userM.AddDeletionGuard(...)` 登记，如 billing 的未用完的付费会员时长，可确认事项 `billing_membership_remaining`）：
  `GET /v1/me/deletion-blockers` 列出事项，
  `acknowledgeable` 的由用户确认后放进 `DELETE /v1/me?acknowledged=<code>`，否则要先处理掉；有没确认或不能确认的事项时
  返回 409 `deletion_blocked`，什么也不改。检查在注销事务之外，只是提醒。billing 还会向 Apple 复核本人付费订阅：自动续费中
  返回 `billing_active_subscription`，状态不可确认返回 `billing_subscription_status_unknown`，家庭共享不阻塞；清理时保留
  订阅 tombstone 和财务事实，迟到交易不重建会员。`users.last_login_at` 在每次登录时更新，`users.signup_client`
  记录建号时的客户端；后台列表可以按最近登录时间排序和筛选。
- **过期行清理**：`user_cleanup` 定时任务（user 的 `PeriodicJobs()`，每小时 +
  启动时一次）删除 `oauth_states`、`verification_codes`、`verification_counters` 的过期行，`user_sessions` 过期行和
  吊销超过 7 天的行（`domain.PurgeResult`）。
- **绑定、解绑与停用、注销串行**：`ResolveBind`（所有绑定路径）和 `UnbindIdentity` 在事务里先用
  `Repository.LockActive`（`SELECT ... FOR UPDATE`，只锁 active 账号）锁住用户行，锁顺序和停用、注销一样是 users →
  identities / sessions。绑定先拿到锁时，随后的注销能看到新绑定的登录方式并删除；注销先拿到锁时，绑定等锁后读不到 active
  账号而失败。同一账号并发解绑两种登录方式时，后到的看到只剩一种，返回 `last_identity`。
- **换绑是账号所有权的变更**：同一种 provider 换成新的 subject 时，吊销用旧登录方式建立的其它
  会话，当前会话的 `login_identity_id` 改指向新的登录方式（`ResolveBind`）。以后即使改成原地更新
  `subject`，也必须吊销。同一个 unionid 从别的入口进来只 upsert 本入口的 openid；换成另一个
  unionid 才清空全部 openid。
- **解绑**：不能解绑最后一种登录方式（`ErrLastIdentity`）；解绑时吊销用它登录的其它会话。以后加
  密码时，解绑最后一个邮箱或手机号要同时清空密码（密码只能配合邮箱或手机号使用）。
- **重新验证必须属于当前账号**：返回的 `(provider, subject)` 不属于当前账号就拒绝
  （`ErrReauthWrongAccount`）。第三方的重新验证强度弱（已授权过的会自动同意），只作为没有手机号的账号的兜底：账号有手机号
  时第三方重新验证返回 403 `reauth_method_unavailable`（浏览器回调跳回同名 result）。以后加密码、邮箱时扩展
  `checkReauthStrength` 的强凭据判断。
- **建号时的昵称和头像**：取第三方的昵称，为空时（手机号、小程序入口）用"用户"；昵称按字符截到 64，
  头像超过 1024 不存；原始值照常进 `profile`。
- **跳回的前端（`/auth/complete`）**：回调跳到发起流程的网页的 `<origin>/auth/complete`（`httpapi/flow.go` 的
  `completeURL`），不用相对路径：前端和 API 可以在同站的不同子域名，相对路径会落到 API 域名。origin 在发起时确定并存进
  state（`OAuthState.WebOrigin`）：登录是整页跳转、不带 `Origin` 头，取查询参数 `origin`；绑定和重新验证由前端 fetch 发起，
  取请求的 `Origin` 头。两者都必须在 `HTTP_SESSION_COOKIE_ORIGINS` 里（`Handler.checkWebOrigin`），否则 400
  `web_origin_invalid`、不写 state——名单之外的地址就是开放重定向。网页来源只有这一份名单，不另设"前端地址"配置，
  多个 Web 前端各自跳回自己；
- **`return_to` 和 `redirect_uri`**：`return_to` 是发起登录的前端内的路径，只接受以单个 `/` 开头，整串不能有
  反斜杠和控制字符，解析后不能有 scheme 和 host（`ValidReturnTo`；浏览器会去掉制表符、把 `\` 当 `/`，只看前缀
  挡不住 `/<制表符>/evil.com`）；`redirect_uri` 由 `HTTP_PUBLIC_BASE_URL` 加固定路径拼出，和平台侧登记的值精确
  匹配。
- **为什么是一个不透明令牌**：每个请求本来就按会话查库（吊销、顶号、停用、注销立即生效），自包含的签名令牌用不上；
  令牌里不带 sid，按摘要定位，只知道会话 ID 的人吊销不了、探测不了别人的会话。**代价**：没有刷新令牌轮换那样的重放检测，被盗的
  令牌能一直用到会话结束（绝对过期或空闲超时）或被踢下线，补救是用户在"我的会话"里踢下线、后台踢下线或停用账号。令牌随
  每个请求发送，日志和 trace 不得记录 `Authorization`、`Cookie` 请求头。
- **不做的事**：不按邮箱自动合并账号，第三方声明的邮箱永远不成为 email 登录方式（攻击者可以用
  别人的邮箱抢先建号）；不做新设备登录通知；不保存第三方的 token；不做 App 内的网页授权。

## 客户端接入：注册、登录与授权信息保存

接口字段以 `api/openapi.yaml` 为准；所有端都要携带的 `X-Client-*` 请求头见 `docs/agents/http.md` 的"客户端请求头"，
401、429 和 5xx 的处理见 `api/openapi.yaml` 开头的"登录与令牌"。登录方式有微信和手机号验证码，没有邮箱或用户名密码注册。

### 注册与登录是同一个流程

没有独立的注册接口，客户端也不要先查询账号是否存在。同一个微信身份或手机号第一次登录成功时服务端自动建号，之后登录同一账号；
客户端始终走下面各端的登录流程。服务端只保存自己的会话，不下发也不要求客户端保存微信的 access token、session_key 等凭据。

登录成功都返回 `SessionResponse`：

- `delivery`：令牌的交付方式。`cookie`：令牌只在服务端设置的 HttpOnly 会话 Cookie 中，响应体没有 `token`，页面 JS 不能也
  不应读取它；`body`：令牌在响应体的 `token` 里；
- `token`：会话令牌，只在 `delivery=body` 时出现。持有令牌时所有请求都放在 `Authorization: Bearer <令牌>`（登录可选的接口
  靠它返回个性化内容，规则见 `api/openapi.yaml` 开头的"登录与令牌"），不要拼进 URL；
- `expires_at`：会话的绝对过期时间（超过空闲超时 `USER_SESSION_IDLE_TIMEOUT` 没有使用会更早失效）；
- `return_to`：浏览器登录时带回的前端内路径；
- `account_created`：账号是不是这次登录新建的，见下文"注册来源与新用户"。

令牌在会话有效期间一直可用，没有刷新。各端的保存方式：

| 端 | 会话令牌 |
|---|---|
| Web | 拿不到令牌，只在服务端设置的 HttpOnly + SameSite=Strict 会话 Cookie 里（https 下是 `__Host-` 前缀、带 Secure），浏览器自动管理；不写 `localStorage`、`sessionStorage` 或 JS 可读 Cookie |
| App | iOS 用 Keychain；Android 用 Keystore 保护的应用私有存储；鸿蒙用系统关键资产存储（Asset Store）。排除云备份和换机恢复 |
| 微信小程序 | 放当前小程序隔离的本地缓存，如 `wx.setStorageSync`；不写代码包、页面参数、日志、埋点或 WebView 的 Web 存储 |

App 不要把令牌明文放进 UserDefaults、SharedPreferences、DataStore 或普通文件，也不要把令牌写进崩溃报告、事件埋点和调试日志。

### Web：浏览器 OAuth

按使用场景选入口：普通浏览器扫码用 `wechat-web`，微信内服务号网页授权用 `wechat-mp`。整个流程必须在同一个浏览器中完成：

1. 整页跳转，不用 XHR/fetch 代替跳转：
   `GET /v1/auth/oauth/{provider}/authorize?origin=<location.origin>&return_to=/orders`，`origin` 必填，是当前页面的 origin
   （必须登记在 `HTTP_SESSION_COOKIE_ORIGINS` 里）；`return_to` 可省略，只能是单个 `/` 开头的前端内路径；
2. 微信授权后，API 回调校验一次性 state 和浏览器绑定 Cookie，再 302 到
   `<origin>/auth/complete?intent=login&code=<一次性兑换码>`（前端要提供这个页面）。兑换码 60 秒有效、只能用一次，不要保存或重复使用；
3. 该页面立即发同站请求 `POST /v1/auth/oauth/exchange`，JSON 请求体为 `{"code":"<兑换码>"}`。
   请求必须带浏览器凭据，例如 fetch 使用 `credentials: "include"`；成功后从 URL 移除兑换码，再按 `return_to` 跳转；
4. 预期 `delivery=cookie`。令牌由浏览器管理，前端不需要也拿不到它的值。

Web 部署必须同时把前端的规范 Origin 配进 `CORS_ALLOW_ORIGINS` 和 `HTTP_SESSION_COOKIE_ORIGINS`（只配后者启动失败），生产环境使用 HTTPS。
如果 Web 收到 `delivery=body`，说明 Origin 配置或请求方式不符合预期；修正配置，不能退化成把令牌写进 Web 存储。

之后 Web 不带 `Authorization`，浏览器自动带上会话 Cookie（Path=/，随所有 API 请求发送）；前端和 API 不同源（同站的不同
子域名）时，每个请求都要带浏览器凭据（fetch 用 `credentials: "include"`）。页面加载时调用 `GET /v1/me` 判断是否已登录：
200 是已登录，401 `authentication_required` 是未登录。写请求返回 403 `cross_site_request` 说明前端的 Origin 没登记在
`HTTP_SESSION_COOKIE_ORIGINS` 里，是部署问题，不是登录问题。

### App：微信移动应用 SDK

不要在 App 内改用网页授权。使用微信移动应用 SDK 完成授权并取得 `code`，然后调用
`POST /v1/auth/native/wechat-app/login`：

```json
{
  "code": "<SDK 返回的授权码>",
  "device_class": "phone",
  "device_name": "iPhone 16"
}
```

- `X-Client-Platform` 必填，取 `android`、`ios` 或 `harmonyos`；`device_class` 必填，取 `phone` 或 `tablet`；
  `device_name` 可省略。`X-Client-Version`、`X-Installation-Id` 按 `docs/agents/http.md` 的通用约定发送；
- 预期 `delivery=body`。立即把 `token` 写入上表所列的系统安全存储；
- 冷启动读取本地令牌，有就直接使用。没有本地令牌时，支持未登录使用的产品按未登录使用，只在用户主动登录或进入需要登录的
  功能时登录；不支持的产品才在这时发起登录。

当前微信入口只需要 `code`，不要调用 nonce 接口。以后接入要求 OIDC `id_token` 的 provider 时，先调用
`POST /v1/auth/native/{provider}/nonce`，把取得的一次性 nonce 交给 SDK，并将 SDK 返回的 `id_token` 和这个 nonce
一起提交登录接口。

### 微信小程序

调用 `wx.login` 取得 `code`，然后调用 `POST /v1/auth/native/wechat-miniprogram/login`，请求体只需
`{"code":"<wx.login 返回的 code>"}`。该入口不需要 `device_class`，登录也不要求用户先填昵称头像。

请求头按通用约定发送 `X-Client-Platform: wechat-miniprogram`、`X-Client-OS`、`X-Client-Version` 和
`X-Installation-Id`。预期响应为 `delivery=body`：令牌用 `wx.setStorageSync` 等 API 存入当前小程序的本地缓存，请求时放进
`Authorization` 头；不依赖微信是否自动携带 Cookie。

支持未登录浏览的小程序不在启动时 `wx.login`：冷启动只在本地有令牌时使用它，没有时按未登录使用，用户主动登录或
进入需要登录的功能时才登录。启动时静默登录会给每个打开的用户自动建号，未登录状态就不存在了。

### 手机号验证码

所有端都可以用，调用步骤和错误处理写在 `api/openapi.yaml` 的 user 子标签说明（`user-login` 的"手机号验证码登录"、`user-identities` 的
"绑定和换绑手机号"、`user-reauth` 的"重新验证身份"）。要点：

- 号码由客户端的国家码选择器拼成 E.164（`+8613800000000`）提交，服务端只校验格式，不猜测国家码；
- 每次发码前做一次人机验证，把凭证放进 `captcha_token`；按响应的 `resend_after` 显示倒计时；
- 登录请求带 `X-Client-Platform`（`web`、`android`、`ios`、`harmonyos`、`wechat-miniprogram`），App 另带 `device_class`；
  令牌的交付和保存与微信登录相同（按 Origin 决定 cookie 还是响应体）；
- 账号有手机号后，† 操作前的重新验证只能用短信验证码。

### 登出和失效

- 登出：`POST /v1/auth/session/logout`，不带请求体。App、小程序带 `Authorization: Bearer <令牌>`，Web 带浏览器凭据；
  204 后 App、小程序清除本地令牌（Web 的 Cookie 由这次响应清除；踢掉当前会话、注销同样如此）。登出是幂等的，令牌无效、
  会话已失效时也返回 204；
- 401（`invalid_token`、`session_replaced`）、网络错误和 5xx 的处理只写在 `api/openapi.yaml` 开头的"登录与令牌"，这里
  不保留第二份；为什么被顶掉后不能静默登录见下文"会话策略"。

## 微信平台要点

这些是微信平台的行为，代码里看不出来，接入和上线前逐条核对：

- **unionid 的前提**：启用的应用（网站应用、服务号、小程序、移动应用）都要绑定在**同一个**开放平台
  账号下，上线前完成；开放平台要先做开发者资质认证（付费）。网站应用和移动应用直接建在这个账号下；
  小程序在微信开发者平台"我的业务 - 开放平台 - 绑定关系"里绑定（不是"小程序 - 绑定关系"）；服务号在
  开放平台"管理中心 - 公众号"里绑定。拿不到 unionid 时登录失败（`oauth.ErrNoUnionID`），不退化成用
  openid。
- **服务号网页授权**：只有已认证的服务号能用；scope 必须是 `snsapi_userinfo`（`snsapi_base` 不返回
  unionid）；授权必须由用户点击触发，否则落进网页快照页，快照页的虚拟账号（`is_snapshotuser=1`）一律
  拒绝。官方文档把这个标记列为换 token 接口（`sns/oauth2/access_token`）的返回字段，userinfo 不一定
  带，所以换完 token、userinfo 返回、回调参数三处都检查；`state` 只能是 `[a-zA-Z0-9]`、不超过 128 字节，所以用 hex；授权链接的参数按官方顺序拼
  （现在 `url.Values.Encode` 按字母排序恰好一致，加参数时要核对）。
- **小程序**：`code2session` 返回 40226 是高风险用户被拦截，按登录失败处理；`session_key` 不下发也不
  保存，登录不用它；需要用户态签名的调用（如小程序虚拟支付下单）由客户端另取一个 `wx.login` code，用
  `oauth.WeChatMiniSessions` 现换现用（微信拒绝的 code 返回 `oauth.ErrCodeRejected`），同样不保存；`wx.getUserProfile` 已回收，昵称头像由用户用"头像昵称填写能力"提交 `PATCH /v1/me`（头像拿到的是本地临时
  路径，要先上传，见下文"头像"）。
- **移动应用**：未上架的应用每天只能登录 100 次（10060），各平台要分别设为已上架。服务端同一个入口
  支持 Android、iOS、鸿蒙；iOS 上架前按当时的 App Store 审核指南 4.8 核对登录方式的要求。
- **协议不标准**：出错时 HTTP 200 + `errcode`，所以手写实现，不用聚合多家登录的库。
- 部署相关的约束（IP 白名单、回调域名）见 `docs/agents/deploy-ci.md` 的"前台登录的部署约束"。

## 头像

头像有两种来源：外链（`users.avatar_url`，建号时取第三方的头像，或客户端 `PATCH /v1/me` 传 `avatar_url`）和用户上传的
文件（`users.avatar_file_id`，文件模块的 `file_id`，用途 `user_avatar`，见 [file.md](../../file/docs/file.md)）。

- 写入：`PATCH /v1/me` 的 `avatar_url` 和 `avatar_file_id` 不能同时传。传 `avatar_file_id` 时先经组合根登记的文件能力
  （`domain.AvatarFiles`）校验是本人上传、用途是头像、已发布，不满足返回 `avatar_file_invalid`；传 `avatar_url`（包括
  空串）同时清掉上传的头像。写库带 `status = 'active'` 条件（`UpdateProfile`），与注销串行，注销提交之后不会把
  资料写回已匿名化的行；
- 读取：有 `avatar_file_id` 时，对外的 `avatar_url`（前台、后台、`GetPublicProfiles`）批量解析成公开地址；解析不到（文件已
  删除、没有登记文件能力）时退回外链。不把拼好的地址存进 `users`：换公开域名时存量地址就全错了；
- 小程序的"头像昵称填写能力"给的是本地临时路径（`http://tmp/...`），不能当外链保存，要按上传流程传上来再写
  `avatar_file_id`；组件侧的内容安全检测只在客户端，不是服务端保证；
- 注销时清空 `avatar_file_id`，文件模块经注销清理器删除文件；
- 没有登记文件能力（删除了文件模块）时，带 `avatar_file_id` 返回 `avatar_upload_unavailable`。

## 会话策略（按设备类别互踢）

登录时可以按策略顶掉同一账号的旧会话，如"每类设备只能登录一个"。默认不启用：不启用时登录不多查询；启用后登录多两到三次查询（事务前预查登录方式，事务里列有效会话，需要顶掉时再吊销）。
不论是否启用，鉴权遇到失效的会话时都多查一次原始行，用来区分 `session_replaced` 和 `invalid_token`（只有格式合法的令牌
才会走到这一步）。

- **内置策略** `domain.SlotLimit`：配置 `USER_SESSION_SLOT_LIMIT=N`（正整数）启用，同一设备类别最多保留 N 个
  会话，新登录顶掉 `last_used_at` 最早的（平手按 ID）；0 或留空不启用。设备类别（`domain.DeviceSlot`）：App 按
  `device_class` 分 `phone`、`tablet`（不分系统），其余就是客户端本身（`web`、`wechat-miniprogram`）。改配置后
  滚动重启生效；关闭后已经被顶掉的会话保持吊销，不恢复。
- **自定义策略**：实现 `user.SessionPolicy`（如按会员等级限制设备数），写在组合根适配器 `internal/app/adapters_*.go`
  里（模块之间不能互相导入），在 `modules.go` 用独立一行 `userM.SetSessionPolicy(...)` 登记。只能有一个策略：
  同时配置了 `USER_SESSION_SLOT_LIMIT`，或重复登记，启动时 panic。
- **两段式**：`Prepare` 在登录事务之前调用，可以读其它模块（跨模块读不能放进事务，见 `docs/agents/modules.md`）；
  它返回的 `Decide` 在事务里调用，拿不到 ctx 也就拿不到登录事务，约定只用参数和闭包里准备好的数据、不做 IO（调用时持有
  用户行锁）。`Decide` 返回要吊销的
  会话 ID，或返回错误拒绝这次登录。准备时按登录方式预查账号：查不到是首次登录，没有旧会话，不调用策略。
- **执行归 Service**（`domain/login.go` 的 `admitSession`）：`ResolveLogin` 的 `TouchLogin` 已锁住用户行，事务里
  列出的有效会话（`ListActiveByUser`，和 `GetValid` 共用会话的有效条件，账号状态已由 `TouchLogin` 保证）包含先
  提交的那次登录；`Decide` 返回的 ID 必须都在其中，否则整次登录回滚、返回 500（策略的程序错误）；然后一条 SQL 吊销并标记 `replaced`。准备之后登录方式换了账号（并发的首次登录或换绑）
  时，`Login` 连同策略的准备整体重跑一次（见下文"注册来源与新用户"的并发首次登录），重跑仍然对不上才返回 `login_failed`。
- **被顶掉的设备**：鉴权返回 401 `session_replaced`。会话按令牌摘要定位，只有持有这个令牌的人才能看到
  `session_replaced`，只知道会话 ID 的人探测不出"账号在别处登录了"。被吊销的行
  最多保留 7 天（快到绝对过期的会更早被清理），之后只返回 `invalid_token`。会话被顶掉后账号又被停用，鉴权仍返回
  `session_replaced`，客户端同样是重新登录，登录时才会看到账号已停用。
- **被顶掉时的客户端处理**（令牌处理的完整约定见 `api/openapi.yaml` 开头的"登录与令牌"）：收到 `session_replaced` 清掉令牌，提示"账号已在其它设备登录"，由用户确认后再登录，**不能自动
  重新登录**：小程序常在启动时静默 `wx.login`，同一类别的两台设备会互相顶来顶去。静默登录只适用于不支持未登录使用的
  产品，且只在本地没有令牌、上次失效的原因不是 `session_replaced` 时；支持未登录浏览的产品不静默登录，否则会给每个打开
  的用户自动建号，未登录状态就不存在了。
- **为什么这样设计**：
  - 不建"设备类别"列：`web`、`wechat-miniprogram` 与 `client` 是同一个事实，按什么分组是策略自己的规则（业务策略可能
    用别的维度），由 `DeviceSlot` 现场计算；
  - 只有策略的吊销写 `replaced`：其它吊销路径（登出、自撤、后台踢、停用、注销、换绑）现在没有消费方，不记
    原因；后台要展示吊销原因时，连同"列表展示已吊销会话"一起设计；
  - 锁的顺序是 users → user_sessions，和停用、注销一致，不会死锁；
- **拒绝新登录**：starter 不自带这种策略，自定义策略的 `Decide` 返回错误即可（错误按 errs 的规则返回给客户端）；
  需要运行时切换或按用户配置时，由自定义策略自己读配置表。
- **信任边界**：`device_class` 是客户端自报的，把第二台手机报成 `tablet` 就能多登一台；互踢限制得住普通用户，
  防不住刻意绕过，严格防账号共享要另做设备证明。Web 和小程序的类别由登录入口决定，不能伪造。

## 接入新的登录方式

表结构、通用链路、"解析账号"、会话、解绑规则都不用改：

1. 在 `internal/platform/oauth/` 实现 `Provider`（浏览器跳转）或 `Native`（原生 SDK）：声明
   `Capabilities()`，在 `AuthorizeURL` 里放进 challenge、nonce 和自己专有的参数（如 `response_mode`），
   在 `Exchange` / `VerifyNative` 里校验（OIDC 的 id_token 签名、iss/aud/exp/nonce 由 provider 校验），
   从 `ExchangeParams.Callback` 读自己专有的回调字段；带用 httptest 模拟对方响应的测试；
2. `internal/modules/user/config.go` 加凭据和校验（按"能力和启用分开"：没配就不启用）；
3. 在 user 的 `providers.go` 的注册表里登记；原生入口同时登记 `nativeClients`：有自己 AppID 的小程序、小游戏
   填客户端（`<生态>-<形态>`，如 `douyin-minigame`），多个系统共用 AppID 的 App 填空；新的客户端取值同时加进
   `domain` 的 `Client*` 常量、`api/openapi.yaml` 的 `Session.client` 和 `api/admin.yaml` 的 `UserSessionClient`（带中文
   文案）。数据库列不限定取值，不需要迁移；
4. `api/openapi.yaml` 的 `OAuthProvider`（浏览器跳转）或 `NativeProvider`（原生）加上入口名和说明；要求 nonce 的原生
   入口写进 `issueNativeNonce` 的 provider enum。产生新的登录方式（`Identity.Provider`）时，`domain` 加 `Provider*`
   常量，`api/openapi.yaml` 和 `api/admin.yaml` 的 `IdentityProvider` 加上取值（后台带中文 `x-enum-labels`），并加进
   `spec_test.go` 的 `identity`。`spec_test.go` 核对这些 enum 与注册表一致、每个 `{provider}` 参数都引用了它们；
   `make generate`；
5. 在平台侧配置回调地址（指向 API 域名）。

邮箱、密码登录和 GitHub、Google、Apple 等 provider 还没有实现；手机号验证码不走这套 provider 链路，见下一节。

## 手机号验证码

短信验证码登录（注册就是首次登录）、绑定 / 换绑手机号、重新验证，实现在 `domain/otp.go`、`httpapi/otp.go`、
`postgres/verification.go`。账号模型不变：手机号只是 `user_identities` 的 `phone` provider，三个入口验码通过后分别进入
现有的 `Service.Login`、`Service.BindIdentity`、`Service.Reauthenticate`，会话策略、换绑吊销、解绑保护全部沿用。

- **启用**：`USER_OTP_HMAC_KEY`（至少 32 字节）、`USER_SMS_DAILY_BUDGET`（全站每个 UTC 日的短信条数）和一个短信服务商同时
  配置，并在组合根用一行 `userM.SetCaptchaVerifier(v)` 登记人机验证（`user.CaptchaVerifier`）。任一项只配了一部分、或配了服务商
  却没启用验证码，启动失败；启用了没登记人机验证时 `RegisterHTTP` panic；都不配时六个接口返回 503 `otp_unavailable`。
- **短信服务商**：按"能力和启用分开"内置在 `internal/platform/sms/`，只做协议、不认识用户，由 `user` 的 `configuredSMSSender`
  按配置装配成 `domain.CodeSender`。目前只有阿里云（`internal/platform/sms/aliyun`：V3 签名 `ACS3-HMAC-SHA256`、`SendSms`，
  `ALIYUN_SMS_*`，见 `configs/.env.example`）：号码去掉 `+` 提交（国内带 86、国际带国家码，短信服务都接受），模板变量名固定为
  `code`，登录、绑定、重新验证共用一个验证码模板；业务错误只保留 Code 和 RequestId（Message 可能回显号码），流控、号码不合法
  在出站指标里单独计数。新增服务商时在 `internal/platform/sms/` 加实现，在 `Config` 加凭证（外部系统命名）和"只能配一个"的
  校验，`configuredSMSSender` 按配置选择。人机验证还没有内置实现：业务项目在 `internal/app/adapters_*.go` 里把供应商客户端
  （出站用 `internal/platform/httpclient`）适配成 `user.CaptchaVerifier`，实现不能记录凭证。
- **固定规则**（`domain/otp.go` 的常量，不开放配置）：6 位数字（`secrand.Digits`，crypto/rand），5 分钟有效，同一个 challenge
  60 秒内只能发一次，每个码最多提交 5 次；每个号码每个 UTC 日 10 条、每个 IP 每小时 20 条、全站每日 `USER_SMS_DAILY_BUDGET` 条。
  超限返回 429 `otp_send_limited` 带 `retry_after`；全站预算用完返回 503 `otp_unavailable` 并记错误日志（可能是攻击，也可能
  预算配小了）。
- **challenge**：`(user_id, channel, target, purpose)` 定位一组码，只有最新一行有效，发新码作废旧码。login 的 `user_id` 为空；
  bind、reauth 是签发时的账号，只有它能消费。库里只存 `HMAC-SHA256(USER_OTP_HMAC_KEY, channel|target|purpose|user_id|code)`，
  换号码、换用途、换账号都对不上；轮换密钥会让未使用的码失效。
- **发码**：冷却预检 → 人机验证 → 一个事务里 challenge advisory lock（`pg_advisory_xact_lock`）、锁内复核冷却、依次扣号码 / IP /
  全站配额（`verification_counters` 的原子 upsert，任一超限整个事务回滚）、作废旧码并写新码 → 提交后在请求内调用 `SendCode`。
  预检让冷却中的请求不消耗人机验证凭证和配额。发送失败返回 503 `otp_send_failed`，码和配额都不回滚：超时不能证明短信没发出，
  退配额等于让失败响应绕过预算。不入队、不自动重试供应商。配额只用严格的 Postgres 计数，不用 Redis 限流（Redis 故障放行会
  产生短信费）；号码在计数项里只存摘要。冷却、过期都按数据库时钟判断。
- **验码**：`ConsumeLatest` 一条 UPDATE 完成"选最新一行 → 仍有效 → attempts 加一 → 正确时标记消费"，不回退到旧码。验码独立
  提交，之后才进入登录 / 绑定 / 重新验证的事务：正确的码在后续失败（账号停用、号码被占用、进程崩溃）后也不能再用，答错次数
  不会因回滚撤销；代价是这些情况下用户要重新收一次码。
- **三个入口**：登录码不对一律 401 `login_failed`；绑定、重新验证码不对返回 400 `otp_invalid`。登录不提供"号码是否注册"，
  绑定发码不检查号码占用（验证码通过后才可能返回 409 `identity_bound`）。重新验证不接受客户端传号码：发码和提交时各从
  账号的 phone 登录方式得出一次，没有手机号返回 404 `identity_not_found`，拿到别人会话的人不能把码发到自己的号码上。
- **会话记录**：验证码登录的客户端取 `X-Client-Platform`（自报，只用于展示和会话策略），只接受 `web`、`android`、`ios`、
  `harmonyos`、`wechat-miniprogram`，App 要求 `device_class`；在消费验证码之前检查，客户端修正后可以用同一个码重试。
  会话 amr 记 `otp_sms`（`domain.AMROTPSMS`，`ExternalIdentity.AMR`），provider 仍是 `phone`。
- **日志**：只记 channel、purpose、脱敏号码（`+86138****0001`）和错误，不记完整号码、验证码、HMAC、人机验证凭证和供应商原始响应。
- **没做的**：邮箱验证码、小程序手机号快速验证、一键登录、账号安全通知、号码二次放号的检查。二次放号的风险验证码本身消除
  不了，它只证明当下持有号码；需要账号恢复或更高保证时单独设计，不能放宽重新验证或换绑规则。

## 注册来源与新用户

没有独立的注册接口，"注册"发生在 `Login` 内部（同一身份第一次登录时建号）。对外补两件事：账号记下获客来源，登录响应告诉
客户端这次是否新建了账号。客户端的接入规则写在 `api/openapi.yaml` 的 `user-login` 子标签的"注册来源与新用户"。

- **`users.signup_source`**：和 `signup_client` 并列，是建号时客户端声明、且服务端登记过的获客来源，只在新建账号时写入，
  已有账号登录不改它（请求带了别的值也一样）。迁移把已有账号回填为 `direct`（之前的登录接口都不接收来源）；列默认值
  `'direct'` 只为发布窗口里还没升级的实例保留，新代码建号时一律显式写入（契约测试里 `ValidUser` 的来源不是 `direct`）。
  可以伪造，和 `X-Client-Platform` 一样只用于统计，不参与鉴权和业务判断；
- **来源值的登记**：starter 内置 `domain.SignupSourceDirect`（`direct`）。业务模块的来源经组合根登记，每个声明方独占一行，
  和 file 的 `AddPurposes` 同一套约定：`userM.AddSignupSources("invite", inviteM.SignupSources()...)`。名字格式是
  `domain.SignupSourcePattern`，必须以模块名加下划线开头；重复、格式不合法、缺少前缀、登记 `direct` 时 panic
  （`domain.SignupSources`）。删除模块时这一行随模块删除。登记让库里的值是有限集合：伪造的请求也只能写入登记过的值或
  `direct`；spec 不枚举业务值（运行时登记），只写格式和内置值，业务值写在业务模块自己 tag 的说明里；
- **入口**：原生登录、验证码登录的请求体，以及发起浏览器授权（`authorizeOAuth`）的 query 选填 `signup_source`。浏览器
  登录的来源随 state 存进 `oauth_states.payload`，回调时带到兑换结果，兑换时交给 `Login`；兑换接口本身不接收它；
- **格式不合法**（`domain.CheckSignupSource`）返回 400 `signup_source_invalid`，在用掉任何一次性凭证和写 state 之前：原生
  登录在 `verifyNative` 之前（`nativeLoginClient`），验证码登录在消费验证码之前（`LoginWithCode`），浏览器在写 state 之前
  （`StartOAuthFlow`）；`Login` 自己也检查一次。格式是固定的契约，不随模块增删变化；
- **格式合法但没有登记**：登录照常进行。只有这次建号时有影响：写入 `direct`，提交后打一条带原值的 warn 日志（
  `user: unregistered signup source, recorded as direct`），靠它发现客户端拼错。不拒绝的原因：来源会随模块删除或改名失效，
  小程序旧版本、没升级的 App 会长期带着旧值，拒绝会让这些客户端的所有登录失败，包括根本不会写入来源的老用户；
- **`account_created`**（`domain.IssuedSession` 的 `AccountCreated`）：取自这次登录是否新建了账号，三个登录接口都返回，必填
  （可选字段在生成的客户端里容易把"没有"当成 `false`）。注销后用同一身份再登录会建新账号，同样是 `true`；
- **同一身份并发首次登录**：只建一个账号，两个请求都成功，恰好一个响应是 `true`。`Login` 依赖"身份还不存在"或"策略准备的
  账号"这份快照，它在提交前过期有两种表现：两个事务都去建号，后提交的在 `uk_user_identities_provider_subject` 上失败
  （`IdentityRepository.Create` 把这个冲突换成 `domain.ErrAlreadyBound`）；或开了会话策略时，准备策略时还查不到身份、进事务时
  先到的已经提交，`admitSession` 发现账号对不上。两者都让 `Login` 在原事务之外整体重跑一次（包括策略的准备），第二次走已有
  账号的分支；一次性凭证在 `Login` 之前已经校验过，重跑不需要客户端参与。重跑仍然过期时返回 401 `login_failed`。绑定路径的
  同一种冲突（绑定时别的请求用这个身份首次登录建了号）返回 409 `identity_bound`；
- **后台**：用户列表和详情展示注册来源；`listUsers` 按 `signup_source` 等值筛选，配合 `created_at_from`、`created_at_to` 和列表
  总数回答"某段时间某个渠道带来多少注册"。筛选值只校验格式，不限于登记过的值：模块删除后历史账号上的旧值仍要能查。总数
  最多数到 10000（`total_capped`），超过时缩小时间范围分段查；没有建索引，按来源筛选是在创建时间顺序上过滤，经常需要过万
  时再单独做统计。
- **统计口径**：升级之前注册的账号都是 `direct`；声明了不认得的值的新账号是 `direct`；注销后用同一身份再登录按新声明的来源
  再记一次注册；每次登录只声明一个来源，客户端同时满足多个时由业务在客户端约定优先级，服务端不合并；来源可以伪造，统计
  结果只作运营参考。
- **不做**：不在建号时校验渠道凭证（如邀请令牌），不在服务端保存"引导是否已展示"（客户端的展示状态），不发布"账号已创建"
  事件（目前没有消费方，有了再按 `events` 的约定新增）。

## 业务怎么扩展用户

业务自己的用户资料放在业务模块里，按 `user_id` 关联，不建外键，需要时惰性初始化；
不要修改 user 的表或 Repository。业务接口读当前用户用 `httpserver.UserSessionFrom`（必须登录）或
`OptionalUserSessionFrom`（登录可选），必须登录的中间件由组合根从 `userM.Middleware()` 注入；前台用户识别器
（`Module.Identifier()`）由组合根的 `userIdentity()` 交给前台 server，业务模块不直接用（见 `docs/agents/auth.md` 的
"前台鉴权：按需识别"）。user 提供三个组合根扩展点：

- `Service.GetPublicProfiles(ctx, ids) (map[string]PublicProfile, error)` 批量返回
  `id`、`display_name`、`avatar_url`、`status`，不存在的 ID 不在结果里；业务列表不要逐行查用户；
- `Service.WeChatOpenID(ctx, userID, appid) (string, error)` 查询指定微信应用下的 openid，
  供支付和订阅消息使用；不存在时返回 `domain.ErrNotFound`；
- `Service.SignedUpAt(ctx, userID) (time.Time, error)` 是注册时间，供"注册 N 天内的新用户"这类资格条件使用；不存在时返回
  `domain.ErrNotFound`。

业务模块有自己的获客渠道（如邀请链接）时，提供 `SignupSources() []string`，在组合根用独立一行
`userM.AddSignupSources("<模块>", <模块>M.SignupSources()...)` 登记，并在自己 tag 的 spec 说明里写明有哪些来源值、客户端
什么情况下带上（见上文"注册来源与新用户"）。

持有用户数据的模块还要同时提供两种幂等清理：

1. 实现 `user.DataCleaner`，全部模块构造完成后在 `internal/app/modules.go`
   用独立一行 `userM.AddDataCleaner(memberM.UserDataCleaner())` 登记，`user_deleted`
   worker 会即时调用；登记行不是构造依赖，删除任一模块时一起删除；
2. 提供每天一次的清扫任务，按本模块表里的 `user_id` 分批，经组合根适配器调用
   `GetPublicProfiles`，删除状态为 `deleted` 或结果里不存在的用户数据。它补偿滚动部署期间
   旧 worker 不认识新清理器、以及清理重试耗尽造成的遗漏；这个查询适配器让业务模块真实依赖
   user，所以删除 user 时该业务模块也要删除。

不推送注册、停用、启用事件：停用已由每个请求的会话查询实时生效，注销是终态。

## 必须保持的安全性质（前台）

- 停用前台用户必须同时吊销会话，并且两者原子完成；注销、踢下线同理；
- **吊销立即生效**：前台鉴权每个请求按令牌摘要查 `user_sessions`，不缓存会话查询结果（缓存的"写后删"窗口会让吊销
  不成立）；查询失败必须拒绝（fail closed），返回 500；
- 会话令牌库里只存摘要，令牌里不带 sid：只知道会话 ID 吊销不了、探测不了别人的会话；
- 凭据来自会话 cookie 的写请求必须通过来源检查（Origin 在 `HTTP_SESSION_COOKIE_ORIGINS`、`Sec-Fetch-Site` 同源或同站），
  登出也不例外；日志和 trace 不记录 `Authorization`、`Cookie`；
- 浏览器授权流程的一次性 state + 绑定 cookie 防登录 CSRF：没有绑定 cookie、或 cookie 摘要
  和流程行里登记的不一致，直接拒绝；
- 第三方登录失败（unionid 缺失、快照页、40226 等）对客户端统一返回"登录失败"，细节只进日志；
- 验证码只存 HMAC，只能成功消费一次，最多提交 5 次，只有 challenge 的最新一行有效；login、bind、reauth 的码不能互用，
  bind / reauth 的码只能由签发时的账号消费；
- 发码配额（号码、IP、全站预算）严格计数，和建码在同一个事务里，多实例一致；短信发送和人机验证都在事务之外；
- 账号有手机号后，第三方重新验证不能刷新 `auth_time`；
- 绑定、解绑与停用、注销经同一把用户行锁串行，已注销账号下不会留下登录方式。
