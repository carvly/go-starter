# starter 更新日志

starter 自身的发版说明，升级工具从目标版本读取这份文件的"升级说明"（格式见 `docs/agents/upgrade.md`）。
根目录的 `CHANGELOG.md` 留给业务项目记录自己的变更，starter 不提供、不覆盖。

## v0.18.6 — 2026-12-30

没改过昵称的人互相分得开：建号时登录方式没给昵称（手机号、小程序入口），默认昵称从固定的"用户"改成"用户·3F2A"这样带
4 位随机串的昵称；业务可以换前缀或生成方式。`PATCH /v1/me` 不再允许把昵称改成空白。另外审核从整体看需求（提案写清用户数据
归属、审核问每项能力由哪一端承载），升级工具正确处理中文和带空格的路径。

### 变更

- `internal/modules/user`：新增 `SetDefaultDisplayName(func() string)` 和 `SuffixedDisplayName(prefix)`，组合根登记一行即可
  换默认昵称，如 `userM.SetDefaultDisplayName(user.SuffixedDisplayName("某某用户"))`；不登记时用 `SuffixedDisplayName("用户")`。
  随机串不保证唯一，昵称允许重名。见 `internal/modules/user/docs/user.md` 的"建号时的昵称和头像"。
- `PATCH /v1/me`：昵称去掉首尾空白后为空时返回 400 `display_name_empty`，原来是改成"用户"。
- `docs/agents/workflow.md`"提案的写法与审核"：阻塞项典型情况加"需求里的能力没有落到任何一端"；新增"审核看完整的用户路径，
  不只看本端接口""改变已确认需求的意见，实施前必须有结论"；作者自查加"面向用户的功能，写清每份用户数据的归属"（换设备、
  重装、清缓存、切换账号、退出登录、注销）。

### 修复

- `tools/starter`：读 git 列出的路径（`ls-tree`、`ls-files`、`diff --name-only`）一律带 `-z` 按 NUL 切分（`gitPaths`）。
  原来 `ls-tree` 和 `ls-files` 按空白切分、输出受 `core.quotePath` 转义，漂移检查对不上 `diff -z` 的原样路径而漏报，
  `copyWorktree` 跳过这些文件；`main` 上 CI 的 `TestStarterFileDriftReportsRenamedAndNonASCIIPaths` 因此失败（本机配了
  `core.quotePath=false` 时复现不了，测试现在在仓库里固定 `true`）。
- `internal/platform/objectstore/s3/s3test`：MinIO 容器改为重试 `mc alias set` 直到成功再开始测试。原来只等
  `/minio/health/live`，健康接口通过时 IAM 可能还没初始化完，集成测试偶尔报 `Server not initialized yet`。

### 升级说明

#### 合并后迁移前

- 客户端如果靠"传空白昵称恢复默认"，改为不传或提示用户填写。已经叫"用户"的存量账号不会自动改名，需要的项目自己写一次性
  SQL 补后缀。

## v0.18.5 — 2026-12-24

请求里的 NUL 不再变成 500：Postgres 的 text 存不了 NUL、也不接受非法 UTF-8，请求体、路径和查询参数里带这样的字符串时在入口
按 400 拒绝，不再走到数据库报 22021。

### 修复

- `internal/platform/httpserver/text.go`：`c.Bind` 换成绑定后逐层检查字符串的 `storableBinder`，全局链加 URL 文本检查
  （限流之后、Timeout 之前），都返回 400 `invalid_request`。原来 `PATCH /v1/me` 的昵称带 `\u0000` 返回 500，其它模块的文本
  字段和查询参数同理。

## v0.18.4 — 2026-12-24

上传和优惠在大额度下不再出错：文件上传计数、优惠预占的条件更新里 `$n = 0` 让 Postgres 把限额参数推成 int4，全站字节预算
（默认 20 GiB）超出范围，开了预算时每次申请上传都返回 500；优惠总次数超过 int32 时预占失败。升级的 spec 漂移检查不再误报
已经和目标版本相同的 starter 操作、schema 和 tag 定义。

### 修复

- `internal/modules/file/postgres/repository.go`：上传计数的限额参数显式转成 `bigint`，计数契约补上限额超出 int32 的用例。
- `internal/modules/billing/postgres/promotion.go`：`ReservePromotion` 的总次数参数显式转成 `bigint`，优惠契约补上对应用例。
- `tools/starter`：共享 spec 的漂移只报"相对基线改过、且和目标版本也不一样"的 starter 操作、schema 和 tag 定义，和文件漂移
  一致；提前移植了上游改动的项目不再停在漂移阶段。

### 变更

- `starter-shared.txt` 加上 `deploy/baremetal/app.env.example`：裸机部署的配置骨架和 `configs/.env.example` 一样，项目要加
  自己的配置项，升级时三方合并。

## v0.18.3 — 2026-12-24

后台在明文 HTTP 上能正常使用：只在 HTTPS 和 localhost 下才有的浏览器接口（`crypto.randomUUID`、`navigator.clipboard`）改经
`src/lib/` 的封装，并用 lint 禁止直接使用。已经用完的会员时长不再被收回：退款、收回授予、作废兑换码都不再留下没有效果的变动记录，
后台授予记录标出是否用完。升级时 starter 文件的归属改为"默认都归 starter，只有 `starter-shared.txt` 列出的共享"，原来漏登记
的 starter 文件（file 模块、几个组合根适配器、`deploy/baremetal/`、后台前端的入口和配置等）这次起按目标版本覆盖。

### 修复

- `web/admin/src/lib/idempotency.ts`：新增 `newIdempotencyKey()`，用 `crypto.getRandomValues` 生成 UUID v4；发放会员、生成兑换码
  批次、退款三个对话框改用它（原来用 `crypto.randomUUID`，明文 HTTP 的后台点按钮就报错）。
- `web/admin/src/lib/clipboard.ts`：新增 `copyText()`，没有 `navigator.clipboard` 时退回 `execCommand("copy")`；临时密码、
  "复制给开发的说明"改用它（原来明文 HTTP 下点复制没有任何反应）。
- `web/admin/.oxlintrc.json` 用 `no-restricted-properties` 禁用 `crypto.randomUUID` 和 `navigator.clipboard`。
- 会员时长：`revokeTerm` 跳过已经用完的时长，不记收回、不留变动、不重排。卡到期后全额退款只退钱；作废兑换码时，已兑换的授予
  仍记为收回（批次进度照常），时长用完的不再留下变动。
- 授予：`BillingAward` 加 `used_up`（没收回、时长已经用完）；后台收回已经用完的授予返回 409 `award_used_up`。
- 后台用户的「会员」页签：授予记录的"收回"列改为"状态"（未用完 / 已用完 / 已收回），只给未用完的显示"收回授予"。
- user 的身份、会话和 staff 的员工列表在 `limit` 为 0 或负数时下标越界 panic：cursor 分页改用 `platformpg.CursorLimit` 兜底、
  `platformpg.CursorPage` 切页，六处 Repository（含 staff 操作日志）不再各写一遍；测试替身同样兜底。

### 变更

- 升级时 starter 文件的归属反过来算：`starter-owned.txt` 删除，改为 `starter-shared.txt` 只列允许项目修改的共享文件，
  其余 starter 文件都归 starter。原来漏登记的文件（`internal/modules/file/`、`internal/app/adapters_user_file.go`、
  `adapters_file_user.go`、`adapters_user_billing.go` 和几个组合层测试、`api/*_test.go`、`deploy/baremetal/`、
  `web/admin` 的 `embed.go`、`src/routes/__root.tsx`、`_authed.tsx`、lint 和构建配置等）以前三方合并，这次起按目标版本覆盖。
- 漂移检查多报一种情况：目标版本新增的 starter 文件和项目已有的同路径文件内容不同。共享清单一律取目标版本的。改名的
  starter 文件按原路径报出；整份差异一次算出，不再逐个文件调 git。项目改过
  原来漏登记的那些文件时，升级会停在漂移阶段列出它们，按 `docs/agents/project.md` 的"需要改 starter 时"处理。

## v0.18.2 — 2026-12-17

计费测试不再依赖预置的会员级别：组合层的计费集成测试和后台 e2e 只用第 1 级，业务项目把会员改成一级（或改级别名称）后这些
测试照常通过。多级之间的排位仍由 billing 的 domain 测试覆盖。只改测试，项目文件不用改。

### 变更

- `internal/app/billing_integration_test.go`：跨模块链路只买一张 1 级会员卡，断言监听方收到一次级别变化。
- `internal/app/admin_billing_integration_test.go`：授予、兑换码批次、免费试用都用 1 级。
- `web/admin/e2e/billing.spec.ts`：选级别改为选第一个选项（`chooseLevel`），按选中项的名称断言，不再写死"基础版""专业版"。

## v0.18.1 — 2026-12-17

检查与审核的预算：委派的任务只跑改动涉及的检查，全量在交付前由主执行者跑一次；开放式审查只在用户要求时做，结论交给用户、
不进当前范围；有后台页面或权限的提案由作者按"角色 × 任务"自查操作路径。只改文档，项目文件不用改。

### 变更

- `AGENTS.md` 硬规则加第 11 条：委派只跑相关检查，全量在交付前跑一次；审核只报阻塞项；开放式审查只在用户要求时做，
  结论不进当前范围。
- `docs/agents/workflow.md`"改完先跑什么"加"委派和交付"：委派的验收只写改动涉及的包和相关前端单测；改了后台的权限、
  路由或页面跳转时交付前本地跑一次 e2e。
- `docs/agents/workflow.md`"提案的写法与审核"加三条："角色 × 任务"操作路径自查、开放式审查不是审核、不在实施中新增需求；
  写明审核轮数不另设上限。

## v0.18.0 — 2026-12-17

大模型客户端：新增 `internal/platform/llm`，OpenAI 兼容的 Chat Completions（火山方舟、DeepSeek、百炼兼容模式等都能用），配置
`LLM_BASE_URL`、`LLM_API_KEY` 后由组合根构造 `Infra.LLM`，经适配器注入用到它的模块。时限只认调用方 ctx、只有 `finish_reason=stop`
才算成功、错误类别固定、token 用量进 `llm_tokens_total`。出站耗时的分桶延长到 300s，`httpclient` 返回的错误带上与指标同值的类别。
用法见 `docs/agents/llm.md`。

### 新增

- `internal/platform/llm`：`Client.Chat`、`Retryable`、`ErrNoDeadline`、`ErrInvalidRequest`、`ErrorType*` 常量、`NewMetrics`。
- 配置 `LLM_BASE_URL`（也可写在配置文件的 `llm.base_url`）、`LLM_API_KEY`（只从环境变量读）；两项只配一个、地址不是 http(s)
  时拒绝启动。没有超时配置。
- `Infra.LLM`：没配置时为 nil。指标 `llm_tokens_total{model, type}` 始终注册。
- `httpclient.ErrorType(err)` 和 `httpclient.ErrorType*` 常量：`Do` 返回的错误（请求不完整的 `ErrInvalidRequest` 除外）带这次
  调用的 `error_type`，调用方按它判断能否重试。

### 变更

- `http_client_request_duration_seconds` 的分桶在 `prometheus.DefBuckets` 之上加 20、30、60、120、300s：每个序列多 5 个 `le`，
  `histogram_quantile` 对超过 10s 的调用开始给出真实值；按已有 `le` 写的告警和面板不受影响。
- `httpclient.Client.Do` 返回的错误多包一层，文字不变，`errors.Is` 和按具体类型的 `errors.As` 结果不变。按接口
  `interface{ ErrorType() string }` 做 `errors.As` 的，现在先取到外层的类别（与指标同值，如原来取到空串的 502 现在是 `"502"`），
  改用 `httpclient.ErrorType(err)`。starter 里没有这种写法。

### 升级说明

#### 合并后迁移前

- 自己实现了大模型客户端的项目（如登记在 `project/starter-patches.md` 的 `internal/platform/llm/` 临时补丁）：升级会把它恢复成
  starter 的版本，改为使用 `Infra.LLM`。环境变量名对齐 `LLM_BASE_URL`、`LLM_API_KEY`，模块不再读 `LLM_*`；删除原来的超时
  配置，改在任务里给调用设 ctx 时限；占位实现的开关改成模块自己的前缀；按 `docs/agents/llm.md` 的错误类别重写告警规则。
  `internal/app/modules.go` 里把 `Infra.LLM` 经 `adapters_<m>_llm.go` 传给用到的模块，这一行由项目自己加。没有这类实现的项目
  不用做任何事。

## v0.17.1 — 2026-12-16

接口文档展开菜单不再卡顿：场景指南的时序图改在 `/docs` 里一个隐藏的同源 iframe 中渲染。原来 Mermaid 在文档页里量文字尺寸，
Redoc 样式里大量的 `:has()` 让每次测量都重算正文上千个元素的样式，展开一个带时序图的分组要卡 0.7 到 2 秒；现在每帧都在
33ms 以内。同时升级 Redoc 到 v3.4.1、Mermaid 到 12.4.1（显式沿用 classic 外观）。规则见 `docs/agents/http.md` 的"场景指南"。

### 修复

- `/docs` 展开带时序图的分组时整页卡顿。
- 适配 Redoc v3.4.1 的代码块结构（`data-language` 从 `<pre>` 移到 `<code>`，外层多了带复制按钮的代码块），否则升级后时序图
  全部显示为源码。

## v0.17.0 — 2026-12-16

前台接口文档按功能分组：`/docs` 里"用户"和"计费"下的接口和场景指南按调用方要完成的事拆成子 tag（用户：登录与登出、账号与
注销、登录方式绑定、重新验证身份、登录设备；计费：会员与试用、购买与订单、订阅、支付平台通知），不再堆在一个列表里。接口本身
（路径、operationId、请求和响应）不变。规则见 `docs/agents/http.md` 的"子 tag"。

### 破坏性变更

- user、billing 的操作和场景的文档地址加了子 tag 一段：`#/user/getme` 变成 `#/user/user-account/getme`，
  `#/billing/购买商品` 变成 `#/billing/billing-purchase/购买商品`。spec 之外（客户端注释、对接文档、书签）引用旧地址的要更新。
- `spectest.HasTag` 删除，改用 `Spec.InModule`（按模块选操作，包括子 tag 下的）；取模块的场景说明用 `Spec.ModuleDescription`。

### 升级说明

#### 合并后迁移前

- 跑 `go test ./api/`：业务模块 tag 描述、操作描述里指向 user、billing 的旧地址会报"指向不存在的 tag、操作或场景"，报错
  末尾给出新地址，照着改。
- 业务测试里用 `spectest.HasTag("<模块>")` 的改成 `spec.InModule("<模块>")`。

## v0.16.0 — 2026-12-16

接口文档的子分组：一个模块的操作多到在 `/docs` 里找不到时，可以用 OpenAPI 3.2 的嵌套 tag（带 `parent` 的子 tag）在模块下
再分组，每组可以有自己的场景指南。子 tag 只是文档分组，注册归属、后台权限页分组、会员依赖推导和删除模块都仍按模块的根 tag。
规则见 `docs/agents/http.md` 的"子 tag"。

### 破坏性变更

- 两份 spec 的每个操作必须恰好有一个 tag，且这个 tag 在顶层 `tags` 里声明过，否则 server 启动失败（`apispec` 解析时检查）。
  之前没声明的 tag 会被当成独立的模块分组（后台权限页多出一组、文档不嵌套）。处理时机见下面的升级说明。

### 新增

- spec 的顶层 `tags` 可以声明 `parent` 指向本模块根 tag 的子 tag（只有一层，`name` 以 `<根 tag>-` 开头），操作挂在子 tag
  下；模块 `oapi/config.yaml` 的 `include-tags` 要同时列出根 tag 和全部子 tag，`internal/app/spec_tags_test.go` 检查两者一致。
  业务模块拆分步骤：加子 tag 定义 → 改操作的 tag → 改 `include-tags` → `go generate ./...` → 把 spec 里指向这些操作和场景
  的链接改成 `#/<根 tag>/<子 tag>/...`（`api/scenarios_test.go` 会报出漏改的）。挪进子 tag 的操作文档地址会变，spec 之外
  （客户端注释、对接文档）引用旧地址的地方要自己通知。starter 模块不拆子 tag，业务项目也不给 starter 模块加。

### 修复

- `tools/starter`：模块的 `include-tags` 列出多个 tag 时，删除模块、所有权检查不再把整串当成一个 tag（之前删除这样的模块
  一个操作都删不掉，所有权检查也认不出这些 tag 下的 starter 操作）。

### 升级说明

#### 合并前

- 在业务项目的 `api/openapi.yaml`、`api/admin.yaml` 里核对：每个操作的 `tags:` 恰好一项，且这一项在顶层 `tags` 里有定义
  （带 `summary`）。不满足的先补 tag 定义、去掉多余的 tag 并提交，旧版 starter 上这样写同样合法。必须在合并前做：有
  `starter-removed.yaml` 的项目在重放已删除模块时就会用新规则解析 `api/openapi.yaml`，不满足会在那一步报错。

#### 合并后迁移前

- 跑 `go test ./internal/app/ ./internal/platform/apispec/`：报"要恰好有一个 tag""没有在顶层 tags 里声明"的操作按上一条改；
  报 `include-tags` 与 tag 树不一致的模块，让 `oapi/config.yaml` 的 `include-tags` 恰好列出模块的根 tag 和它的全部子 tag。

## v0.15.1 — 2026-12-15

后台列表的等值筛选不再借用搜索框：按单个字段精确筛选的文本（订单号、用户 ID、渠道交易号、注册来源）改用新的 `TextFilter`
（带标签、没有按钮，回车或离开输入框生效），`SearchInput` 只用于 `q` 关键字。修复用户列表加了注册来源筛选后页面上出现两个
"搜索"按钮、后台端到端测试失败的问题。规则见 `docs/agents/admin.md` 的筛选控件约定。

### 修复

- 后台用户、订单、退款、订阅、支付通知列表：等值筛选从 `SearchInput` 换成 `TextFilter`，一页不再有多个"搜索"按钮。业务项目
  自己的列表页如果用 `SearchInput` 做等值筛选，按同样方式改成 `TextFilter`。

## v0.15.0 — 2026-12-15

浏览器授权跳回发起的网页：浏览器微信授权（登录、绑定、重新验证）完成后跳回发起页面的 `<origin>/auth/complete`，不再用
相对路径落到 API 域名，前端和 API 在同站的不同子域名时也能走通；跳回的 origin 必须登记在 `HTTP_SESSION_COOKIE_ORIGINS`
里，多个 Web 前端各自跳回自己。Web 踢掉当前会话、注销账号时，会话 cookie 在那次响应里清除。规则见
`internal/modules/user/docs/user.md` 的"跳回的前端"。

### 破坏性变更

- 前台接口：`GET /v1/auth/oauth/{provider}/authorize` 加必填的查询参数 `origin`（发起页面的 `location.origin`）；
  `origin` 没登记、绑定和重新验证（`POST /v1/me/identities/oauth/{provider}`、`POST /v1/me/reauthenticate/oauth/{provider}`）
  请求的 `Origin` 头没登记时返回 400 `web_origin_invalid`，不发起授权。
- 回调跳转地址从 `/auth/complete?...` 改为 `<origin>/auth/complete?...`（绝对地址），`/auth/complete` 由 Web 前端提供。
- user 代码：`Service.StartOAuthFlow` 改为接收 `domain.OAuthFlowRequest`（多了 `WebOrigin`，必填）；`domain.OAuthState` 加
  `WebOrigin`。

### 修复

- Web 用 cookie 踢掉当前会话（`DELETE /v1/me/sessions/{id}`）、注销账号（`DELETE /v1/me`）后，失效的会话 cookie 要等下一个
  读身份的请求返回 `invalid_token` 才清除；现在在那次 204 响应里清除。

### 升级说明

#### 合并前

- Web 前端准备好与服务端同时发布：发起浏览器登录时带 `origin=<location.origin>`，提供 `/auth/complete` 页面；前端和 API
  反代成同源的部署，网关要把 `/auth/complete` 转给前端。旧前端在部署后发起浏览器登录会返回 400。

#### 合并后迁移前

- 项目代码里调用 `StartOAuthFlow` 的改为传 `domain.OAuthFlowRequest`，填上 `WebOrigin`。

## v0.14.0 — 2026-12-15

客户端环境决定支付方式：下单不再传 `payment_scene`，服务端按客户端自报的端（`X-Client-Platform`）、系统（`X-Client-OS`）和
浏览器的 User-Agent 推出支付环境（电脑浏览器、手机浏览器、微信内网页、App、小程序），每个渠道按环境选自己的支付场景。
商品列表和下单用同一个判断：在当前环境付不了的渠道不列出，列表上能买的下单不会因场景失败。系统有了统一词表
（`internal/kit/clientenv`），网页和小程序必须上报。规则见 `internal/modules/billing/docs/billing.md` 的"支付渠道"、
`docs/agents/http.md` 的"客户端请求头"。

前台会话去掉 refresh token：登录只发一个不透明的会话令牌（库里只存摘要），有效期就是会话的有效期（默认绝对 30 天、空闲
7 天），没有 access token、刷新、轮换和客户端的串行刷新。App、小程序带 `Authorization: Bearer <令牌>`；Web 的令牌只在
httpOnly cookie 里，前端不接触。规则见 `docs/agents/auth.md`、`internal/modules/user/docs/user.md` 的"会话"。

注册来源与新用户：账号记下建号时客户端声明的获客来源（`users.signup_source`，业务模块经 `userM.AddSignupSources` 登记，
没有声明或不认得的记 `direct`），登录响应加必填的 `account_created`，客户端据此只给新用户展示一次引导；后台用户列表按来源
筛选。同一身份并发首次登录不再返回 500 或 `login_failed`：只建一个账号，两次都成功，恰好一次 `account_created=true`。规则见
`internal/modules/user/docs/user.md` 的"注册来源与新用户"。

### 破坏性变更

- 前台接口：下单请求和订单响应删掉 `payment_scene`，`BillingPaymentScene` 从 `api/openapi.yaml` 移除；客户端按
  `client_payload` 调起支付（微信支付、支付宝的 payload 带 `scene`，小程序虚拟支付带 `mode`）。
- 网页、小程序的商品列表和下单必须带 `X-Client-OS`，没带或不合法时返回 400 `client_os_required`（以前网页不传时默认按电脑
  处理，手机浏览器、微信内网页会拿到调不起的参数）。
- `X-Client-OS` 只收统一词表：`ios`、`android`、`harmonyos`、`windows`、`macos`、`linux`、`devtools`，其它值按没报处理。
  小程序原样上报微信的 `wx.getDeviceInfo().platform`，其中的 `ohos`、`mac` 由服务端转成 `harmonyos`、`macos`
  （`clientenv.ResolveOS`）；网页按浏览器所在的系统报。
  App 不发，系统由端决定（`httpserver.ClientInfo.OS`），会话和日志的 `client_os` 对 App 也有值了。
- 系统条件（上架项可见范围、优惠的条件）的含义变宽：原来只对小程序生效，现在对网页、App、小程序都生效；后台"小程序所在
  系统"改名"系统"，取值是上面的词表（`ohos` 改成 `harmonyos`）。
- billing：`domain.Checkout.ResolveScene` 改成 `ResolveScene(env PaymentEnv)`，`CreateOrderInput.PaymentScene` 删除，
  `channel.Def.Scenes` 删除；`ClientContext` 加 `Container`。iOS App 不能用我方发起支付的兜底改由 `PaymentEnv` 判断。
- 鸿蒙 App：微信支付映射到 `app` 场景（以前鸿蒙没有默认场景，不可用）；支付宝在鸿蒙 App 上未核实，仍不可用。

- 前台登录（`feat(user)!`）：删除 `POST /v1/auth/session/refresh` 和 `RefreshRequest`；`TokenResponse` 改名
  `SessionResponse`，字段是 `token`（只在 body 交付时出现）、`delivery`（`cookie` | `body`）、`expires_at`、`return_to`；
  `logout` 不再有请求体，按本次请求的凭据（`Authorization` 或会话 cookie）吊销。客户端去掉刷新逻辑：401 `invalid_token`
  时 App、小程序清令牌，Web 不用清（服务端在这次响应里清掉 cookie），GET 不带令牌重试一次，其余引导登录。
- Web：令牌在会话 cookie 里（https 为 `__Host-session`，明文测试环境为 `session`，`Path=/`），前端和 API 不同源（同站）时
  **每个** `/v1` 请求都要带浏览器凭据（`credentials: "include"`）。凭据来自 cookie 的写请求要求 `Origin` 在
  `HTTP_SESSION_COOKIE_ORIGINS` 里，否则 403 `cross_site_request`。
- 配置：`USER_PUBLIC_BASE_URL`、`USER_COOKIE_DELIVERY_ORIGINS` 改名为 `HTTP_PUBLIC_BASE_URL`、`HTTP_SESSION_COOKIE_ORIGINS`
  （由 `internal/config` 读取，拆出去的服务也要配）；删除 `JWT_SIGNING_KEY`、`JWT_KEY_ID`、`JWT_ADDITIONAL_KEYS`、
  `USER_ACCESS_TOKEN_TTL`、`USER_REFRESH_GRACE_PERIOD`。前台 server 有识别器却没配 `HTTP_PUBLIC_BASE_URL` 时启动失败；
  `HTTP_SESSION_COOKIE_ORIGINS` 的每一项不在 `CORS_ALLOW_ORIGINS` 里时启动失败。
- 代码：删除 `internal/platform/crypto/jwt.go`（`crypto.Issuer` 移到 `crypto/assertion.go`）；user 的 `domain.IssuedTokens` →
  `domain.IssuedSession`，`Service.Refresh` 删除，`Authenticate`、`Logout` 改为接收会话令牌；`SessionRepository` 删
  `GetByFamily`、`TryRotateRefresh`，加 `GetValidByTokenHash`、`GetByTokenHash`、`Touch`；`httpapi.SessionAuthConfig` 只剩
  `Sessions`、`ReauthWindow`；`user.Deps` 加 `PublicBaseURL`、`SessionCookie`。
- user 代码：`domain.Service.ResolveLogin` 删除（登录只经 `Service.Login`）；`Service.StartOAuthFlow` 在 `returnTo` 之后加
  `signupSource` 参数；postgres 的 `IdentityRepository.Create` 遇到 `(provider, subject)` 冲突返回 `domain.ErrAlreadyBound`
  （与内存 fake 一致）。
- 前台接口：`SessionResponse` 加必填的 `account_created`，用严格解码的客户端要更新类型。
- 数据库：`user_sessions` 删 `refresh_family`、`refresh_token_hash`、`previous_refresh_token_hash`、`rotated_at`，加 `token_hash`；
  migration 先删除全部会话，部署后所有用户重新登录。

### 新增

- `internal/kit/clientenv`：端、系统、网页容器的统一词表；`httpserver.ClientInfo.Container`（从 User-Agent 识别微信内置浏览器、
  小程序 web-view，只对网页有值）。
- billing 的 `PaymentEnv`、`PaymentEnvOf`，错误码 `client_os_required`；各渠道的环境映射表。PC 版微信里的网页按电脑处理（微信
  支付走 `native`），小程序 web-view 里我方发起支付的渠道都不可用。
- `BILLING_DEFAULT_CHANNELS` 不再需要用来排除付不了的渠道（如 `wechat-miniprogram:wechatxpay`、`ios:apple`），只用于限定
  展示。
- `httpserver.RequestCredential`、`httpserver.SessionCookie`、`httpserver.SessionCookieFrom`：本请求凭据的唯一定义，两种识别器和
  登出共用；cookie 凭据失效时前台 server 清除 cookie，读了身份的响应加 `Vary: Cookie`。错误码 `cross_site_request`
  （`authn.ErrCrossSiteRequest`）。
- 网关鉴权：`gateway_auth.lua` 认会话 cookie，取出令牌经子请求变量转给校验端点（主请求不加 `Authorization`）；`render.sh`
  按 TLS 渲染 cookie 名。
- 会话的 `last_used_at` 在鉴权时更新（每分钟最多一次），空闲超时按实际使用计算。
- 注册来源：`users.signup_source`（迁移把已有账号回填为 `direct`）；原生登录、验证码登录的请求体和发起浏览器授权的 query 选填
  `signup_source`，格式不合法返回 400 `signup_source_invalid`（在用掉授权码、nonce、验证码之前）；`user.Module.AddSignupSources`；
  后台 `listUsers` 的 `signup_source` 筛选，用户列表和详情展示注册客户端和注册来源。

### 修复

- 文档里的 `BILLING_DEFAULT_CHANNELS=ios=apple` 改为 `ios:apple`（原写法启动失败）。
- 同一身份并发首次登录：后到的请求不再因唯一约束返回 500、或因会话策略准备的账号对不上返回 401 `login_failed`，改为整体重跑
  一次后按已有账号登录。绑定时别的请求用同一身份首次登录建了号，返回 409 `identity_bound`，不再是 500。
- `tools/` 的测试在较新的 git 上间歇失败（`failed to copy file`、`unable to read tree`）：commit 后的后台自动维护和测试的
  clone、清理竞争。建 git 仓库的测试包在 `TestMain` 里关掉自动维护（`tools/internal/gittest`）。

### 升级说明

#### 合并前

- 所有客户端（Web、小程序、App）准备好与服务端同时发布：去掉刷新逻辑、改读 `SessionResponse`、登出不带请求体；Web 改为
  不接触令牌，前端与 API 不同源时每个请求带 `credentials: "include"`。旧客户端在部署后无法登录。
- 确认网页、小程序客户端已经（或将与服务端同时）在每个请求带 `X-Client-OS`，并去掉下单的 `payment_scene`；没带系统的
  旧客户端在部署后商品列表和下单都会返回 400 `client_os_required`。

#### 合并后迁移前

- 环境变量 `USER_PUBLIC_BASE_URL`、`USER_COOKIE_DELIVERY_ORIGINS` 改名为 `HTTP_PUBLIC_BASE_URL`、`HTTP_SESSION_COOKIE_ORIGINS`
  （所有环境的 env、`deploy/docker-compose.yml` 的覆盖、拆出去的服务）；删掉 `JWT_*`、`USER_ACCESS_TOKEN_TTL`、
  `USER_REFRESH_GRACE_PERIOD`（环境变量残留不报错）。用 `CONFIG_FILE` 的项目：`user` 段里的 `public_base_url`、
  `cookie_delivery_origins`、`jwt_key_id`、`access_token_ttl`、`refresh_grace_period` 必须删掉（严格解析，残留会启动失败），
  前两项改写到 `http` 段的 `public_base_url`、`session_cookie_origins`。
- 开了网关鉴权的部署：用新的 `render.sh` 重新生成 `<项目>.conf` 和 `<项目>_auth.lua` 并替换。
- 项目代码里用到 `domain.IssuedTokens`、`Service.Refresh`、`crypto.NewTokenIssuer`、`httpapi.SessionAuthConfig` 的 JWT 字段的，
  按"破坏性变更"改；项目测试里构造 `httpserver.Deps` 带识别器的，`HTTP` 配置补上 `PublicBaseURL`。
- 项目代码里构造 `CreateOrderInput` 时删掉 `PaymentScene`；实现了 `domain.Checkout` 的项目渠道把 `ResolveScene` 改成按
  `PaymentEnv` 映射（见 `internal/modules/billing/channel/wechatpay.go` 的 `weChatPayEnvScene`），删掉 `Scenes()`。
- 项目测试里网页、小程序的 `ClientContext` 补上 `OS`（如 `{Platform: "web", OS: "macos"}`）。
- 项目代码里调用 `Service.ResolveLogin` 的改用 `Service.Login`；调用 `StartOAuthFlow` 的补上 `signupSource` 参数（不声明时传空串）。
  有获客渠道的业务模块按 `internal/modules/user/docs/user.md` 的"注册来源与新用户"登记来源，并在自己 tag 的说明里写明。

#### 部署后

- 所有用户需要重新登录（migration 删除了全部会话）；确认 Web 登录后刷新页面仍是已登录（会话 cookie 生效）。
- 已存的条件里把 `ohos` 换成 `harmonyos`（上线前不新增 migration，手工执行一次；重复执行无副作用）：

  ```sql
  UPDATE product_listings SET audience = jsonb_set(audience, '{os}',
      (SELECT jsonb_agg(CASE WHEN v = 'ohos' THEN 'harmonyos' ELSE v END) FROM jsonb_array_elements_text(audience->'os') AS v))
  WHERE audience->'os' ? 'ohos';
  UPDATE promotions SET conditions = jsonb_set(conditions, '{os}',
      (SELECT jsonb_agg(CASE WHEN v = 'ohos' THEN 'harmonyos' ELSE v END) FROM jsonb_array_elements_text(conditions->'os') AS v))
  WHERE conditions->'os' ? 'ohos';
  ```

- 在后台核对上架项、优惠的"系统"条件：只选了 iOS、安卓、鸿蒙的，电脑浏览器的用户现在看不到，在微信开发者工具里调试小程序
  （系统是"小程序开发者工具"）也看不到；全选的等于不限，清空即可；只想限定小程序的，同时在"端"里只选微信小程序。

## v0.13.0 — 2026-12-14

接口访问声明：最近验证（† 操作）和会员改为在 `api/openapi.yaml` 的 `security` 里声明，由前台 server 统一检查，模块代码里
不再挂这类中间件。`[{bearerAuth: [recent_auth]}]` 要求最近验证过身份，`[{bearerAuth: [member]}]` 要求现在是会员（不分级别）；
检查放在操作级中间件之后、请求体绑定之前，不会漏挂。规则见 `docs/agents/auth.md` 的"给操作加鉴权"，客户端约定见
`api/openapi.yaml` 开头的"登录与令牌"。

### 破坏性变更

- `httpserver.NewRequireRecentAuth` 删除，user 的 `Module.RequireRecentAuth()` 和 `httpapi.Middlewares.RequireRecentAuth`
  删除；† 操作改为在 spec 里写 `security: [{bearerAuth: [recent_auth]}]`。
- 前台 server 要求每条注册的业务路由都在 `httpserver.Deps.Operations`（`apispec.ParseAPIOperations(api.OpenAPISpec)`）
  里，否则 `httpserver.New` 返回错误、服务拒绝启动；组合根由 `internal/app/api_spec.go` 的 `apiOperations()` 提供。
- spec 的 `security` 写法有了约束，写错时服务拒绝启动：角色只能是 `recent_auth`、`member`；带角色时只能有这一项（不能和
  `{}` 并存）；根级 `security` 不能带角色。带门槛的操作要声明 401 和 403（`internal/app/spec_security_test.go`）。
- archtest 的"必须登录中间件只能由提供方给出"规则只剩 `httpserver.NewRequireUser`。
- spec 解析挪到只依赖 yaml 的 `internal/platform/apispec`（前台 server、组合根、删除工具共用）：
  `httpserver.ParseAdminOperations`、`httpserver.AdminOperation` 改为 `apispec.ParseAdminOperations`、`apispec.AdminOperation`；
  `httpserver.APIPrefix`、`httpserver.AdminAPIPrefix` 不变。

### 新增

- 会员门槛：`httpserver.Membership`（`IsMember`）、`httpserver.Deps.Membership`；billing 的 `Module.Membership()`（当前级别
  大于 0 就是会员）。不是会员返回 403 `membership_required`（`authn.ErrMembershipRequired`）。本 server 注册了带 `member` 的
  操作而没有提供方时拒绝启动。
- 生成器 `web.member`（只给会员的操作），规则 `WEB-MEMBER`、`REPO-MEMBER-MISSING`；`tools/modinfo` 的 `MembershipProvider`。
- 删除演练从 spec 推导会员依赖：tag 下有 `member` 操作的模块，删除提供会员的模块（billing）时一起删除。

### 升级说明

#### 合并时

- `api/openapi.yaml`（双方都改）：starter 给 6 个 † 操作加了 `security: [{bearerAuth: [recent_auth]}]`、删掉了描述开头的
  "要求最近重新验证过身份（†）。"，"登录与令牌"增加门槛说明，`components.responses.Forbidden` 的说明加上
  `membership_required`。冲突时保留双方的操作，† 操作以 starter 的写法为准。

#### 合并后迁移前

- 在 `internal/app/modules.go`（项目所有）的 `userIdentity()` 后面加 `membership()`（删掉 billing 的项目返回空切片）：

  ```go
  func (m *Modules) membership() []httpserver.Membership {
  	return []httpserver.Membership{
  		m.Billing.Membership(),
  	}
  }
  ```

- 项目自己的 † 操作：删掉 `routes.go` 里的 `mw.RequireRecentAuth`（和 `Deps`、`Middlewares` 里对应的字段），在 spec 里写
  `security: [{bearerAuth: [recent_auth]}]`，声明 401、403。
- 项目 handler 里"整个接口只给会员"的判断（`if level == 0` 后返回错误）可以改成 spec 声明 `member` 加 403 `Forbidden`，删掉
  handler 里的判断；按级别区分的逻辑不动。
- 自建前台 server 的测试（`httpserver.New`）传 `Operations`：模块测试用 `apispec.ParseAPIOperations(api.OpenAPISpec)`，
  注册了 spec 里没有的假路由的测试传自己的小 spec。

#### 部署后

- 客户端处理 403 `membership_required`：打开购买页，购买成功后重试原请求，不刷新、不清令牌。

## v0.12.1 — 2026-12-14

starter 发版改用 make release 打 tag：tag 说明从 changelog 该版本的导语推出，格式统一为"vX.Y.Z：<主题>（见
starter-changelog.md）"，不再出现只有版本号的 tag。

### 新增

- `make release VERSION=vX.Y.Z`（`tools/starter` 的 `release`）：检查在 `main` 上、工作区干净、tag 不存在、最新版本段是这个
  版本且写了发版日期，然后打附注 tag，不推送。版本段在标题和第一个 `###` 之间要有导语，第一句以"<主题>："开头，
  `go test ./tools/starter/` 检查最新的已定日期的版本段。步骤见 `docs/agents/upgrade.md` 的"starter 发版"。

## v0.12.0 — 2026-12-13

前台登录可选：用户可以不登录先使用，同一个接口没登录给通用内容、登录了给个性化内容。前台身份改为按需识别：前台 server 只
登记识别器，令牌在第一次读身份时才校验。只有"请求根本没带令牌"才是匿名，带了令牌但识别失败一律返回错误，不降级成匿名。
规则见 `docs/agents/auth.md` 的"前台鉴权：按需识别"，客户端约定见 `api/openapi.yaml` 开头的"登录与令牌"。

### 破坏性变更

- 必须登录的操作没带令牌时返回 401 `authentication_required`（原来是 `invalid_token`）；`invalid_token` 只表示带了令牌但
  无效、过期或会话失效。`httpserver.UserSessionFrom` 缺身份时返回 `authn.ErrAuthenticationRequired`（原来是
  `echo.HTTPError` 401 `missing authentication`）。
- `httpapi.NewSessionMiddleware`（user）、`httpserver.NewGatewayIdentityMiddleware` 删除，换成识别器
  `httpapi.NewSessionIdentifier`、`httpserver.NewGatewayIdentifier`；user 新增 `Module.Identifier()`，`Module.Middleware()`
  改为返回 `httpserver.NewRequireUser()`。组合根新增 `userIdentity()`，交给 `httpserver.Deps.UserIdentifiers`（多于一个时
  前台 server 拒绝启动）。
- 网关鉴权模式下，请求带了 `Authorization` 却既没有断言也没有 `X-Auth-Status`（网关漏挂 Lua）时返回 503 `auth_unavailable`
  （原来是 401 `invalid_token`，会让客户端清令牌、把用户登出）；有没有带令牌以后端收到的 `Authorization` 为准。网关必须把
  `Authorization` 原样转给后端（现有配置已经如此）。
- `tools/internal/modinfo` 挪到 `tools/modinfo`；`UserAuthProvider` 要求同一个模块同时提供 `Middleware()` 和
  `Identifier()`。
- archtest 新规则：除前台登录的提供方外，业务模块和组合根都不能直接用 `httpserver.NewRequireUser`、
  `httpserver.NewRequireRecentAuth`（业务模块经 `Deps` 由组合根注入，组合根从 `userM` 拿）；`httpserver.OptionalUserSessionFrom`
  的错误不能丢弃，也不能取函数值。
- 多个 `Authorization` 头按格式不对的令牌处理（401 `invalid_token`），不再只看第一个值。

### 新增

- 登录可选的操作：spec 的 `security` 写 `[{}, {bearerAuth: []}]`（只用于 GET 并声明 401，`internal/app` 的 spec 测试强制），handler 用
  `httpserver.OptionalUserSessionFrom`；读了身份的响应带 `Vary: Authorization` 和 `Cache-Control: private`。生成器的描述
  文件新增 `web.optional_auth`（规则 `WEB-OPTIONAL-AUTH`），`web.auth` 的列表、详情操作在 spec 里补上 401。
- 认证方案按 RFC 9110 不区分大小写（`bearer` 也接受）。
- 识别器只登记在前台 server：后台和内部端口上调用 `UserSessionFrom` 一律 `authentication_required`。

### 升级说明

#### 合并后迁移前

- 在 `internal/app/modules.go`（项目所有）的 `adminAuth()` 后面加 `userIdentity()`，每个提供前台登录的模块一行（删掉 user
  模块的项目返回空切片，所有前台请求按匿名处理）：

  ```go
  func (m *Modules) userIdentity() []httpserver.UserIdentifier {
  	return []httpserver.UserIdentifier{
  		m.User.Identifier(),
  	}
  }
  ```

- 业务模块直接调用了 `httpserver.NewRequireRecentAuth()` 的，改为在 `Deps` 里收 `RequireRecentAuth echo.MiddlewareFunc`，由
  组合根传入 `userM.RequireRecentAuth()`；测试里用 `NewSessionMiddleware`、`NewGatewayIdentityMiddleware` 的，改用识别器
  （`httpserver.New` 的 `UserIdentifiers`）或 `httpserver.SetUserSession`。
- 业务代码按 `invalid_token` 判断"没登录"的，改为 `authentication_required`。

#### 部署后

- 客户端按 `api/openapi.yaml` 的"登录与令牌"处理：持有令牌时所有请求都带它；401 `authentication_required` 引导登录；刷新
  失败或 `session_replaced` 后只有 GET 不带令牌重试，写操作不重试。支持未登录浏览的小程序不在启动时静默 `wx.login`。

## v0.11.1 — 2026-12-12

### 修复

- 后台用户详情的「会员」页签：首次切到页签和每次翻页时整块内容不再先变空。授予记录、全部时段、变动记录三个列表改为
  各自加载（翻页保留上一页，加载时显示骨架行）。全部时段、变动记录的页码现在会留在地址里，之前会被丢掉、翻不了页。

## v0.11.0 — 2026-12-12

billing 只做会员：一个项目一种会员、1 到 3 个级别、一种币种，用户任一时刻至多一个级别。会员从会员卡（一次性付费的
"级别 + 时长"）和 Apple 订阅买到，或经授予（免费试用、兑换码、运营发放、补偿、业务发放）得到，放在时间线的哪里由同一套放置
规则决定，用户发起的事能不能做由同一个判断决定。积分、加油包、按用量计价、功能开关、多币种不再提供，需要积分的项目自己实现
（见 `internal/modules/billing/docs/billing.md` 的"业务模块怎么接入"）。没有线上数据，初始迁移原地改写，不提供兼容层。

### 破坏性变更

- billing 的 `0001_create_billing`、`0002_create_subscriptions` **原地改写**：删除 `quota_*` 五张表、`meter_rates`、
  `listing_prices`、`reclaim_logs`；`entitlement_segments`、`entitlement_states` 改为 `membership_segments`、`membership_states`；
  新增 `membership_terms`、`membership_changes`；`products` 去掉 `grants`、`purchase_requires`，加 `level`、`duration`；
  `product_listings` 加 `amount_cents`；`awards`、`redeem_batches` 改为级别 + 时长；`trials` 改为全项目一行；`promotions` 的减价
  金额改为一个数。已执行过旧迁移的数据库不会随升级变更，要删库重建。
- 商品类型只剩 `membership_card`（原 `non_renewing`）和 `subscription`；消耗型、买断、商品的权益声明（`grants`）、退款策略
  （`on_refund`）和购买资格（`purchase_requires`）删除。授予、兑换码批次、免费试用直接给"级别 + 时长"，不再引用商品。
- 业务能力清单只登记级别和资格规则：`AddTierGroup` 改为 `SetLevels`，`TierLevel` 改为 `Level`；`AddFeature`、`AddQuota`、
  `AddMeter`、`Available`、`Quote`、`Entitlements` 删除；条件的 `min_tier` 改为 `min_level`。
- 事件：`billing_entitlement_changed`（`EntitlementChanged`）改为 `billing_membership_changed`（`events.MembershipChanged`），
  监听方改为实现 `billing.MembershipListener`、用 `AddMembershipListener` 登记；入站事件 `billing_usage_recorded` 删除；
  `GrantRequested` 的 `product_code`、`quantity` 改为 `level`、`duration`。
- 前台接口：`GET /v1/billing/entitlements`、`/quota`、`/quota/usages` 删除，改用 `GET /v1/billing/membership`；
  `GET`、`POST /v1/billing/trials` 改为不带参数的 `/v1/billing/trial`；商品列表改为按级别排列的会员卡和订阅，每项带能不能买和
  原因，上架项只有一个价格；下单去掉 `currency`。新错误码 `subscription_active`、`subscription_on_hold`、
  `subscription_family_shared`：订阅期间不能买卡、兑换、领试用。
- 后台：「用量计费」菜单和计量项、费率、用户额度、回收桶接口删除；用户详情的「权益与额度」页签改为「会员」，接口
  `/admin/v1/billing/users/{id}/membership`（只返回现在的会员），全部时段、变动记录另有分页接口 `/membership-segments`、
  `/membership-changes`；优惠的适用商品只能是会员卡（选订阅返回 `promotion_product_not_card`）；免费试用改为一份设置（`/admin/v1/billing/trial`，后台页面
  `/billing/trials` 改为 `/billing/trial`）。权限码 `billing_meter:*`、`billing_quota:write` 删除，`billing_quota:read` 改名 `billing_membership:read`。
- 注销前可确认的事项 `billing_topup_balance` 改为 `billing_membership_remaining`（还有未用完的付费会员卡时长）。

### 新增

- `BILLING_CURRENCY`（默认 `CNY`）：项目唯一的币种。启动时校验每个启用的我方定价渠道能收它；订单记下自己的币种，改配置只
  影响之后的新订单，改时要同时改全部上架价格和优惠金额。
- 放置规则：卡按"级别从高到低、同级按发放先后"排队，订阅出现或续费时卡排到订阅后面，订阅不再覆盖现在时排队的卡接上；
  定时任务 `billing_entitlement_sweep` 改名 `billing_membership_sweep`，改为对到期快照调同一个重排。变动记录 `membership_changes` 记下每份时长的加入、截断、收回。

### 修复

- Go 升到 1.27.5，并升级有安全漏洞的依赖。
- CI 的 `setup-go` 改为 `go-version-file: go.mod`：原来只写 major.minor，会用到 runner 缓存的旧补丁版本，`go.mod`
  要求更高的补丁版本时 CI 无法构建。`scripts/check-versions.sh` 要求 workflow 不自己写 Go 版本。

### 升级说明

#### 合并前

- billing 的初始迁移是原地改写的：开发库、测试环境删卷重建（`docker compose down -v` 后重新迁移）；有要保留的 billing 数据时
  先停下，按两版迁移文件的差异手工写一次性 SQL，不要对已执行的版本号做 down。
- 改写业务能力清单 `internal/app/capabilities_billing.go`（项目所有）：用 `SetLevels` 登记 1 到 3 个级别，删掉功能、额度、
  计量项的登记；资格规则不变（`EligibilityQuery.TrialID` 改为 `Trial`）。
- 业务代码改用 `Level(ctx, userID)` 按级别判断功能；用了额度、用量上报、`EntitlementListener` 的模块改为自己实现积分或改用
  `MembershipListener`；业务发放的适配器改为传级别和时长。
- 项目改过 `api/openapi.yaml`、`api/admin.yaml` 时保留自己的操作，合入 billing 改写过的 paths 和 schemas，再运行
  `go generate ./...` 与 `cd web/admin && pnpm gen:api && pnpm gen:routes`，不要覆盖整份 spec。项目代码里指向
  `/billing/meters`、`/billing/trials` 的后台链接改掉（`/billing/meters` 页面已删除，后台路由 `/billing/trials` 改成了
  `/billing/trial`），调用后台接口 `/billing/trials` 的代码改为 `/billing/trial`（接口早已改名，`openapi-fetch` 的路径类型
  会让 `tsc` 报错），否则 `tsc` 失败。

#### 部署后

- 给原来有 `billing_quota:read` 的角色勾上 `billing_membership:read`；删除的权限码在角色页标为"已失效"，可以去掉。
- 保留了旧数据库时，队列里旧 kind（`billing_entitlement_changed`、`billing_usage_recorded`、`billing_quota_allowance`）的任务
  没有 worker 了，执行 `api queue cancel-orphans`。
- 客户端改用 `GET /v1/billing/membership` 和 `/v1/billing/trial`，按新错误码提示。

## v0.10.1 — 2026-12-11

### 修复

- 升级的漂移检查按项目已经包含的最新 starter 提交比较（`git merge-base HEAD <目标>`），不再按最新 tag：项目快进合并过 tag 之后
  还没发版的 starter 提交时，starter 自己的改动不再被报成"项目改过 starter 文件"。升级说明仍按已合并的最新 tag 选取。
- 升级停在合并之前（"合并前"或漂移）时可以换目标重新执行，之前只能等原目标做完。

## v0.10.0 — 2026-12-11

后台详情页支持子页签：别的模块能在用户详情上挂自己的内容，billing 的用户权益改成用户详情的「权益与额度」页签；用户列表能按
用户 ID 搜索。`web_paths` 的归属改为按路径段匹配、互不包含，删除模块时从后台路由树推导依赖，不再留下孤儿页面。

### 新增

- 详情页的子页签：子路由写 `page({ permission, tab: { title, order } })`，宿主布局放 `RouteTabs`，宿主不认识挂靠的模块；
  写法见 `docs/agents/admin.md` 的"详情页的子页签"。
- `GuardedLink`（`web/admin/src/components/guarded-link.tsx`）：参数与 `Link` 相同，员工进不去目标页时只显示文字；能否进入按目标
  路由和各层父路由声明的权限判断，调用方不写权限码。billing 页面之间的链接全部改用它，之前点了会进无权限页。
- 用户详情（`/users/$id`）改为带页签的布局，"基本信息"是 index 子路由，地址不变。
- `GET /admin/v1/users` 的 `q` 去掉首尾空白后是合法 UUID 时按用户 ID 精确查找，否则仍按昵称包含。
- `make remove-modules` 在改动工作区之前确认有 pnpm；删除和升级都会重新生成后台前端的 API 类型和路由树，没装依赖时先按锁文件安装。
- 删除计划校验后台路由树与 `src/routes` 一致、挂在模块路由下的路由都已登记，并从路由树推导模块依赖；`go test ./...`
  对仓库跑同样的校验（`tools/starter` 的 `TestRepositoryWebOwnership`）。

### 变更

- billing 的「用户权益与授予」菜单和按用户 ID 查看的页面（`/billing/users`、`/billing/users/$id`）移除，改为 `/users/$id/billing`
  页签；进入要同时有 `user:read` 和 `billing_quota:read`。订单、订阅、退款、待处理里的用户 ID 链到这个页签。
- `web_paths` 按路径段匹配（`users` 不再覆盖同级的 `users-import.tsx`），各模块登记的路径不能相同或互为上下级；user 的
  `web_paths` 改为列出具体文件。

### 升级说明

#### 合并前

- 项目代码里指向 `/billing/users`、`/billing/users/$id` 的链接（typed `Link`、`navigate`）改为 `/users/$id/billing`，否则 `tsc` 失败。
- 项目自己的 `module.yaml`：登记的路径与别的模块重叠（相同、互为上下级）的，改为登记具体文件；挂在别的模块路由下的路由文件
  都要登记到提供它的模块。不符合时 `go test ./...`、`make remove-modules`、`make check-modules` 报错，按报错改。
- 项目在用户详情的布局（`routes/_authed/users/$id.tsx`）或 `features/users/detail.tsx` 里加过内容的，改成自己模块的页签
  （`routes/_authed/users/$id/<m>.tsx`，`order` 50 起）。

#### 部署后

- 只有 `billing_quota:read`、没有 `user:read` 的角色看不到用户权益了：给需要的角色补 `user:read`（它还能看到用户的登录方式，
  含完整手机号，和登录会话）。

## v0.9.0 — 2026-12-09

前台用户支持手机号验证码登录、绑定与重新验证，内置阿里云短信；新增文件模块：客户端直传对象存储、服务端检查后发布不可变
对象，内置阿里云 OSS 与 S3 兼容服务，用户头像接入，后台员工可上传业务内容。billing 新增业务能力登记与总览，移除月卡升级补差价；裸机部署新增
`release.sh`、`install.sh`，网关配置按项目自成一体；明文 HTTP 的测试环境可以登录。

### 新增

- 手机号验证码：发码与登录、绑定 / 换绑、重新验证六个接口；验证码只存 HMAC，号码、IP、全站三项配额与建码同一事务严格计数；
  短信服务商在 `internal/platform/sms/`，阿里云为第一个实现。账号有手机号后只能用短信验证码重新验证，第三方重新验证返回
  403 `reauth_method_unavailable`。绑定、解绑先锁 active 的用户行，修复并发解绑可能让账号没有登录方式的问题。
- 文件模块 `file`：`POST /v1/files/uploads` 申请、表单直传到私有 Bucket 的暂存区、`POST /v1/files/{id}/complete` 确认；
  确认时核对大小和真实类型，锁定源 ETag、禁止覆盖地复制到固定的正式 key。用途由业务模块声明，有每人每日和全站配额；
  注销即时清理、每日清扫兜底。对象存储的协议在 `internal/platform/objectstore/`（`aliyunoss`、`s3`），启动和每日实测
  "复制时禁止覆盖"，不满足的服务商启动失败（MinIO 社区版实测不满足）；支持哪几家见 `internal/modules/file/docs/file.md`。
- 后台员工上传：`api/admin.yaml` 的 `POST /admin/v1/files/uploads`、`/files/{id}/complete`（权限码 `file:upload`），业务模块
  声明 `Uploader: file.OwnerStaff` 的用途；员工上传的文件不随账号删除。后台前端提供 `ImageField`
  （`web/admin/src/features/file/`），后台 CSP 按对象存储配置放行直传地址和公开域名（`httpserver.AdminDeps.ContentSources`）。
  starter 没有登记员工上传用途，业务模块声明后即可使用；私有 Bucket 的 CORS 要加上 `HTTP_ADMIN_ORIGIN`。
- 用户头像：`users.avatar_file_id`，`PATCH /v1/me` 接受 `avatar_file_id`（与 `avatar_url` 互斥），读取时解析为公开地址。
  修复注销与改资料并发时已匿名化的行被写回昵称和头像。
- billing：组合根登记业务使用的档位组、功能、额度、计量项和资格规则，商品、优惠、计量项只能引用登记过的名字，后台新增
  业务能力总览；上架项可见范围、购买资格、试用和优惠共用 `Conditions`；支持业务模块请求的授予发放；后台计费页面向运营
  重写说明，新增渠道能力、商品选项等只读接口。
- 接口文档按模块展示接入场景与 Mermaid 时序图（写在两份 spec 的 tag 描述里）。
- 裸机部署：`deploy/baremetal/release.sh` 本机构建上传，`--install` 调目标机器上可重复执行的 `install.sh`；网关每个项目只有
  `<项目>.conf` 和 `<项目>_auth.lua`，新增整机一份的 `00-default.conf` 拒绝不认识的 Host；`render.sh --no-tls` 只开 HTTP。
- 会话 cookie 是否带 Secure 跟下发它的 origin 走：明文 `http://` origin 必须登记在 `HTTP_INSECURE_ORIGINS`，否则启动失败。

### 移除

- billing 的月卡升级补差价：`order_upgrades` 表、订单类型 `upgrade`、问题类型 `upgrade_invalid` 及相关接口和后台页面。

### 升级说明

#### 合并前

- billing 的 `0001_create_billing`、`0002_create_subscriptions` 是**原地改写**的（删除升级补差价的表、调整约束和列），
  不是新增迁移。已经执行过 v0.8.0 迁移的数据库不会随升级变更：开发库删卷重建（`docker compose down -v` 后重新迁移）；
  有要保留的 billing 数据时先停下，按两版迁移文件的差异手工写一次性 SQL，不要对已执行的版本号做 down。
- 项目改过 `api/openapi.yaml`、`api/admin.yaml` 时保留自己的操作，合入新增的 paths、schemas 和改写过的 tag 描述（场景
  指南），再运行 `go generate ./...` 与 `cd web/admin && pnpm gen:api && pnpm gen:routes`，不要覆盖整份 spec。
- 用了月卡升级补差价的项目先改业务代码，不再依赖它。
- 不需要文件上传的项目在升级前把 `file` 写进 `starter-removed.yaml`，合并后不会建 `files` 表。

#### 合并后迁移前

- 正常执行新增迁移：user 的 `0004_create_verification_tables`、`0005_add_users_avatar_file_id`，file 的 `0001_create_files`；
  都是新建表或加可空列，不需要停机。
- 新增环境变量见 `configs/.env.example`，都可选、成组配置，只配一部分时启动失败：手机号验证码（`USER_OTP_HMAC_KEY`、
  `USER_SMS_DAILY_BUDGET`、`ALIYUN_SMS_*`；启用后必须经 `SetCaptchaVerifier` 登记人机验证，否则 api 启动失败），文件上传
  （`ALIYUN_OSS_*` 或 `S3_*` 二选一，`FILE_*`；Bucket 的建法和最小权限见 `file.md` 的"部署"，建好后先跑 `osslive` /
  `s3live`）。
- 用明文 `http://` 的 `USER_PUBLIC_BASE_URL`、`HTTP_ADMIN_ORIGIN` 的测试环境，把这两个 origin 写进 `HTTP_INSECURE_ORIGINS`，
  生产环境不设。

#### 部署后

- 已用 v0.8.0 的裸机布局部署过的机器：用新的 `render.sh` 重新渲染，`release.sh --install` 装上项目自己的网关文件（共用、
  由别人维护的网关加 `--skip-gateway`，手工同步）；同机所有项目都换到新布局后，再删掉旧的全机共用 `http.conf`、
  `snippets/proxy.conf`，先 `openresty -t` 再 reload。

## v0.8.0 — 2026-12-02

billing 接入 Apple 自动续费订阅：App Store Server API、签名交易与通知验签、Status / History 对齐、续费与换档、宽限期、
退款 / 撤销及反转、订阅补漏和注销复核。后台新增订阅列表与详情，订单、退款和通知补充商店事实。

### 新增

- Apple 作为 billing 的第三个渠道，不新建模块；一个 `originalTransactionId` 对应一条订阅，归属不可转移，未知归属通知等待认领。
- 前台购买提交、订阅查询和商品目录订阅摘要；订单支持续费、周期、归属、Sandbox 与金额未知，渠道未提供的金额不再显示为免费。
- 权益和额度由当前订阅状态投影：年付按周期发放，换档或断档开启新计划，旧交易退款不影响新周期，退款反转只恢复可恢复的剩余量；
  家庭共享撤销独立存入 `subscription_revocations`，不冒充成功退款。
- 新增 `billing_subscription_sync` / `billing_subscription_sweep`、同步失败指标、注销 tombstone 和 Apple 状态复核；
  `CONSUMPTION_REQUEST` 只留痕，不自动发送消耗信息，Apple 不提供商户主动退款。
- 后台订阅运营页面与 `billing_subscription:read` 权限；同步操作沿用 `billing_order:operate`。

### 升级说明

#### 合并前

- 项目改过 `api/openapi.yaml`、`api/admin.yaml` 时保留自己的操作，合入 billing 新增 paths 和 schemas，再运行
  `go generate ./...` 与 `cd web/admin && pnpm gen:api && pnpm gen:routes`，不要覆盖整份 spec。
- 不需要 billing 的项目继续从 `starter-removed.yaml` 删除整个模块；不需要 Apple 的项目保持 `APPLE_IAP_*` 全部未配置即可，
  渠道只登记不启用，不影响微信支付和支付宝。

#### 合并后迁移前

- 正常执行新增 expand migration：创建 `subscriptions`，扩展订单、退款、通知和额度桶，并把发放计划唯一约束扩展到周期锚点；
  不需要删卷重建。回滚旧代码前不要执行 down migration。
- 首次启用 Apple 按“迁移 → 全量部署但保持未启用 → 旧 worker 退出 → 配置凭据和通知”的顺序，变量见
  `configs/.env.example`；上线前用真实 App Store Connect / TestFlight 验收，不能用自签 JWS 测试替代。

## v0.7.0 — 2026-12-01

billing 补齐运营后台接口和页面：商品、上架项、计量项与费率、订单、退款、待处理、渠道通知、用户权益、授予、优惠和兑换码。
新增逐动作收回记录、授予与批次幂等、按哈希作废单码，以及批次作废后的异步逐个收回。后台表单工具支持嵌套对象和对象数组。
没有线上数据，初始迁移直接到目标形态，不提供兼容层。

### 破坏性变更

- billing 初始建表迁移新增 `reclaim_logs`，并调整计量项版本、额度桶回收人、授予和兑换批次的幂等键、作废信息与查询索引。
  已执行过旧版初始迁移的数据库不会自动得到这些结构，需要按下面的升级说明重建本地库。

### 新增

- `api/admin.yaml` 的 `billing` tag 与 `internal/modules/billing/adminapi/`：按资源拆分权限码，所有后台列表和详情只读不加锁；
  订单详情聚合发放、退款、升级依赖、通知、待处理和收回记录。
- 后台页面覆盖商品发布、退款、待处理重开、通知重试、用户权益与回收桶、授予与收回、优惠、兑换码和批次进度；
  商品、上架项和优惠使用嵌套表单与乐观锁编辑。
- 退款区分用户可见 `reason` 和内部 `note`；订单与退款同步只入队，关单后已付也能同步入账；失败和卡住的通知可重试。
- `reclaim_logs` 记录每次时段截断 / 删除 / 前移、计划结束 / 删除、桶扣减 / 作废；部分退款再全额退款各有独立记录。
- 授予按 `(员工, Idempotency-Key)` 去重。兑换批次重放不再返回明文，响应标记 `codes_unavailable`；CSV 只在浏览器生成一次。
- 批次作废通过 `billing_award_revoke` 每个任务收回一个授予；查码只返回哈希，单码按哈希作废。
- `tools/gen/meta` 与后台 `ArrayField` 支持嵌套对象、对象数组、行数约束、UUID 和币种输入。
- `make run-local` 一键构建并启动本地完整服务，复用 Postgres 数据卷；首次创建管理员时输出临时密码，重复启动不修改已有密码。
- 后台侧边栏支持按路由 `nav.section` 收拢二级目录，生成器用 `admin.nav.section` 声明；业务菜单按用户管理、计费管理分组。

### 升级说明

#### 合并前

- 不需要 billing 的项目继续在 `starter-removed.yaml` 的 `removed_modules` 里保留 `billing`；`module.yaml` 会把后台 feature、
  路由和 E2E 一并删除。新增 `reclaim_logs` 与项目已有表同名时，先改名或删除 billing，不要直接执行迁移。
- 项目改过 `api/admin.yaml` 时，合并保留自己的操作，并把 billing 的 paths、schemas 和 tag 一起合入；不要把整个文件替换成目标版本。

#### 合并后迁移前

- 已执行过旧版 billing 初始迁移的本地开发库，先备份需要保留的数据，再删卷重建（`docker compose down -v`），
  让初始迁移从空库执行；只删数据卷会清空其中的全部本地数据。不要直接对已有重要数据的环境执行这一步。
- 有自定义后台页面或表单时，运行 `go generate ./...` 和 `cd web/admin && pnpm gen:api && pnpm gen:routes`，再运行
  `go test ./...`、`make check-modules` 和 `cd web/admin && pnpm typecheck && pnpm test && pnpm build`。

## v0.6.0 — 2026-11-30

billing 增加月卡升级补差价、退款与权益收回、授予与免费试用、兑换码、优惠与优惠码，微信支付和支付宝都支持退款；
user 增加注销前置检查，未用完的充值余额要用户确认放弃后才能注销。没有线上数据，所有改动直接到目标形态，不提供兼容层。

### 破坏性变更

- `BillingQuotaBalance` 去掉 `period`、`addon`、`topup` 三个字段，改为 `by_kind` 对象：键是额度种类，值是余额，
  新增 `bonus`、`award` 两种；`total`、`debt` 不变。商品列表内嵌的余额和 `GET /v1/billing/quota` 都使用新结构。
- 月卡上的功能开关改为按 key 独立首尾相接，不再简单跟随不同档位的并行时段。退款前移也按档位链、功能链分别
  重排；只收回档位而保留功能时，功能时长不丢失，周期额度仍跟随档位时段。
- billing 的初始建表迁移增加了升级、退款、授予、兑换和优惠所需的表与列。已执行过 v0.5.0 初始迁移的数据库
  不会自动得到这些结构，需要按下面的升级说明重建本地库。

### 新增

- 月卡升级补差价：按剩余时长报价，升级时段和差额额度依附原卡；原卡退款时联动收回并退回剩余差价。
- 退款与待处理记录：员工或系统发起，预留可退金额，渠道结果异步对齐；按商品的 `on_refund` 收回权益，
  支持部分退款、联动收回和未开始卡前移。微信支付、支付宝都支持发起和查询退款、退款通知。
- 不经支付的授予：运营发放、故障补偿、免费试用、兑换码共用发放与收回；资格规则由业务在组合根登记。
- 兑换码批次：明文只返回一次，库里存哈希；支持有效期、每人限一个、作废及收回，前台按 IP 和用户限流。
  新增配置 `BILLING_REDEEM_PLATFORMS`，默认只允许 `web`。
- 我方算价的优惠：百分比、固定减价、固定售价，支持优惠码、资格、名额、每人一次和赠送额度；下单时保存
  金额与赠送快照，下单后修改优惠不影响已建订单。
- 注销前置检查：`GET /v1/me/deletion-blockers` 返回事项，`DELETE /v1/me` 可用 `acknowledged` 确认；
  billing 经组合根登记未用完充值余额的检查。
- 新任务 `billing_refund`、`billing_refund_sweep`，订单和额度响应补充升级、优惠、退款及按种类余额的信息。

### 升级说明

#### 合并前

- 使用商品列表或 `GET /v1/billing/quota` 的客户端，把 `period`、`addon`、`topup` 三个字段的读取改为读取
  `by_kind`；不认识的种类按“其它”展示，不要把未知种类当成错误。需要按原样适配服务端扣款或权益逻辑的项目，
  同时核对功能开关独立接链的新语义。
- 不需要 billing 的项目继续在 `starter-removed.yaml` 的 `removed_modules` 里保留 `billing`；新增表名与项目
  已有表冲突时，先改名或删除 billing，不要直接执行迁移。

#### 合并后迁移前

- 已执行过 v0.5.0 billing 初始迁移的本地开发库，先备份需要保留的数据，再删卷重建（`docker compose down -v`），
  让初始迁移从空库执行；只删数据卷会清空其中的全部本地数据。不要直接对已有重要数据的环境执行这一步。
- 客户端和项目代码改完后，运行 `go build ./...`、`go test ./...` 再继续升级。

## v0.5.0 — 2026-11-29

计费模块 billing（商品、订单、档位与功能开关、额度账本，与渠道无关的部分和渠道通知收件箱），微信支付、支付宝两个渠道，
以及出站 HTTP 的统一出口 `internal/platform/httpclient`。退款、月卡升级补差价和后台页面还没有实施，见
`internal/modules/billing/docs/billing.md` 的"现状"。没有线上数据，所有改动直接到目标形态，不提供兼容层。

### 破坏性变更

- 出站 HTTP 一律经 `internal/platform/httpclient`：新增架构测试 `TestOutboundHTTP_OnlyThroughHTTPClient`，运行时代码
  （`internal`、`cmd`，测试文件除外）不能用 `http.Client`、`http.DefaultClient`、`http.DefaultTransport`、
  `http.Get`/`Head`/`Post`/`PostForm` 和 `otelhttp.NewTransport`，别名导入也算。
- `oauth.WeChatWeb`、`WeChatMP`、`WeChatMiniprogram`、`WeChatAppNative` 的第二个参数从 API 地址字符串改为
  `oauth.WeChatOptions{APIBase, Metrics}`。
- `internal/app` 的 `listeners.go`、`queue.go` 及其测试登记为 starter 文件（之前漏登记）：项目改过它们时，升级会在
  漂移检查处停下。

### 新增

- billing 模块（依赖 user：前台登录、用户状态、微信 openid）：
  - 商品目录与上架项（多币种价格、按端和地区的可见范围）、订单（`Idempotency-Key` 幂等，入账即发放）；
  - 档位与功能开关（时段加快照，变化时发布 `billing_entitlement_changed`）；当前档位更高时不能买低档位的卡
    （409 `plan_change_unsupported`）；
  - 额度账本：周期发放计划、按用量发生时刻选桶扣减、欠额与抵扣；计量项与费率；业务模块经入站事件
    `billing_usage_recorded` 上报用量（做法见 `docs/agents/modules.md` 的"入站事件"）；
  - 前台接口 `/v1/billing/catalog`、`/orders`、`/entitlements`、`/quota`、`/quota/usages`，渠道通知入口
    `POST /v1/billing/notify/{channel}` 和收件箱 `channel_notifications`；
  - 任务 `billing_channel_notification`、`billing_order_sync`、`billing_order_sweep`（过期订单先查单再关单）、
    `billing_quota_allowance`、`billing_entitlement_sweep`、`billing_cleanup`；注销时经 user 的清理器删除权益和额度数据，
    订单和用量记录保留。
- 支付渠道，配了凭证才启用，配了一部分拒绝启动：微信支付 APIv3 直连商户（Native、H5、JSAPI、App，微信支付公钥模式，
  `WECHATPAY_*`），支付宝开放平台（电脑网站、手机网站、App，公钥模式 RSA2，`ALIPAY_*`）。iOS 端不能用我方发起的支付。
- 配置 `BILLING_TIMEZONE`、`BILLING_ORDER_TTL`、`BILLING_DEFAULT_CHANNELS`（都有默认值），见 `configs/.env.example`。
- `internal/platform/httpclient`：每次调用一个只记低基数属性的 client span，错误不带 URL，应答体有上限，默认不跟随
  重定向，不传播 `traceparent`；指标 `http_client_request_duration_seconds{peer, operation, status, error_type}`
  （`Infra.HTTPClientMetrics`，经模块依赖传给客户端）。`crypto.ParseRSAPrivateKey` 等解析配置里的 base64 DER 密钥。
- CORS 放行 `Idempotency-Key`（`httpserver.HeaderIdempotencyKey`），`internal/app` 的测试保证 spec 里声明的请求头都被
  放行。

### 升级说明

#### 合并前

- billing 带来这些表：`products`、`product_listings`、`listing_prices`、`meters`、`meter_rates`、`orders`、
  `channel_notifications`、`entitlement_segments`、`entitlement_states`、`quota_allowances`、`quota_buckets`、
  `quota_usages`、`quota_allocations`、`quota_debts`。项目里已有同名的表时，迁移会失败，架构测试也会报"同一张表
  登记在两个模块"。
- 不需要计费，或有同名表又暂不改名：在 `starter-removed.yaml` 的 `removed_modules` 里加上 `billing`（文件不存在时新建，
  内容为 `removed_modules: [billing]`）。升级在合并后的重放阶段删掉它，不会建表。删除过 user 的项目不用处理：billing
  依赖 user，重放时一并删除。
- 删过模块或加了自己模块的项目，合并时 `internal/app/modules.go`、`module_configs.go` 和 `api/openapi.yaml` 会冲突
  （billing 的字段让 gofmt 重新对齐了结构体，user 的构造行也改了）：
  - 只删过 starter 模块、没加自己模块的：冲突文件取目标版本（`git checkout --theirs <文件>` 后 `git add`），重放会按
    `starter-removed.yaml` 重新删掉；
  - 加了自己模块的：以目标版本为准，再把自己模块的行和接口加回去，不能整个取目标版本。
- 改过 `internal/app/listeners.go`、`queue.go` 的项目，先把改动向 starter 提出，或记入 `project/starter-patches.md`。

#### 合并后迁移前

- 业务代码改到能通过 `go test ./internal/archtest/`：自己建 `http.Client` 或用 `http.Get` 等的出站调用，改用
  `httpclient.New` 加 `Client.Do`（`Service` 是外部服务名，`Op` 或 `Template` 是低基数的操作名、路径模板），指标传
  `Infra.HTTPClientMetrics`。规则和理由见 `docs/agents/observability.md` 的出站调用一行。
- 直接调用 `oauth.WeChat*` 构造函数的地方，第二个参数改成 `oauth.WeChatOptions{}`。
- 改完跑 `go build ./...`、`go test ./...`、`make lint` 再续跑。

## v0.4.0 — 2026-11-27

前台登录：客户端请求头约定、可插拔的登录会话策略，以及网关鉴权（OpenResty 调会话校验端点换 ES256 身份断言），
取代只做了一半的网关信任 header 模式。没有线上数据，所有改动直接到目标形态，不提供兼容层。

### 破坏性变更

- 前台鉴权失败统一返回 401 `invalid_token`，被登录策略顶掉的会话返回 401 `session_replaced`；鉴权、绑定、重新验证
  查库失败返回 500，不让客户端登出。错误定义移到 `kit/authn`，user 的 `domain` 保留别名。
- 删除网关信任 header 模式：去掉 `USER_TRUSTED_IDENTITY_HEADER` 和错误码 `session_unavailable`，† 操作在两种
  鉴权方式下都可用（`httpserver.NewRequireRecentAuth` 按会话的 `ReauthUntil` 判断）。
- 原生登录：`NativeLoginRequest` 去掉 `client` 字段；App 入口必须带 `X-Client-Platform`（`android`、`ios`、
  `harmonyos`），请求体必须带 `device_class`，缺失时返回 400 `client_platform_invalid`、`device_class_invalid`。
  `Session.client` 的取值随之改变。
- user 模块的建表迁移有改动：`user_sessions` 新增客户端版本、宿主系统、设备形态、是否被顶掉等列，`client` 和
  `users.signup_client` 的取值改变。
- `JWT_SIGNING_KEY` 和 `JWT_ADDITIONAL_KEYS` 里的每把密钥至少 32 字节，没有 kid 的 access token 一律拒绝；
  `docker-compose.yml` 的开发默认密钥随之加长。
- sloglint 的 forbidden-keys 新增 `client_platform`、`client_os`、`client_version`、`installation_id`：这些字段由
  `httpserver` 写入日志上下文，不能手写。

### 新增

- 客户端请求头 `X-Client-Platform`、`X-Client-OS`、`X-Client-Version`、`X-Installation-Id`：`httpserver` 只检查
  格式，值进日志字段；CORS 放行这四个头。约定见 `docs/agents/http.md` 的"客户端请求头"和"客户端约定"。
- 登录会话策略 `domain.SessionPolicy`（`Prepare` 在事务外读数据，`Decide` 在事务内持用户行锁）；自带 `SlotLimit`，
  由 `USER_SESSION_SLOT_LIMIT` 控制每类设备最多保留的会话数，0 为不启用。前台会话列表和后台用户详情展示客户端信息。
- 网关鉴权 `USER_AUTH_MODE=gateway`：OpenResty 的 `gateway_auth.lua` 子请求 api 内部端口的 `/internal/auth/verify`，
  换成 user 服务签发的 ES256 断言（30 秒）；后端用 `httpserver.NewGatewayIdentityMiddleware` 验证。带了断言但验不过、
  校验不可用返回 503 `auth_unavailable`（`errs.KindUnavailable`）。机制见 `docs/agents/auth.md` 的"网关鉴权"。
- api 内部端口 `HTTP_API_INTERNAL_ADDR`：模块经 `RegisterInternalHTTP` 注册，不进 spec，独立限流和 HTTP 指标。
- 配置 `USER_ASSERTION_SIGNING_KEY`、`USER_ASSERTION_SIGNING_KID`（user 服务）、`GATEWAY_ASSERTION_PUBLIC_KEYS`
  （所有验证方）；指标 `gateway_assertion_key_info`、`user_gateway_auth_results_total`。
- `deploy/baremetal/render.sh --internal-port` 渲染内部端口、`/_auth` 子请求和带鉴权字段的访问日志格式；
  `deploy/baremetal/gatewaytest` 在真实 OpenResty 容器里验证渲染结果和 Lua。

### 升级说明

#### 合并前

- 用过 `USER_TRUSTED_IDENTITY_HEADER` 的环境改为 `USER_AUTH_MODE=gateway`：按 `docs/agents/deploy-ci.md` 生成断言
  密钥，配置 `USER_ASSERTION_SIGNING_KEY`、`USER_ASSERTION_SIGNING_KID`、`GATEWAY_ASSERTION_PUBLIC_KEYS`、
  `HTTP_API_INTERNAL_ADDR`，用 `render.sh --internal-port` 重新生成网关配置。没用过网关模式的不用处理。
- 长度不足 32 字节的 `JWT_SIGNING_KEY`、`JWT_ADDITIONAL_KEYS` 换成 `openssl rand -base64 32` 生成的新密钥
  （已登录的用户需要重新登录）。
- 客户端：App 登录带上 `X-Client-Platform` 和 `device_class`，按 401 的 `invalid_token`、`session_replaced` 和
  503 `auth_unavailable` 处理（`docs/agents/http.md` 的"客户端约定"）。

#### 合并后迁移前

- user 模块的建表迁移有改动，已执行过的本地库删卷重建（`docker compose down -v`）。
- 业务代码改到能通过 lint 和测试：处理 `session_unavailable` 的地方删掉，手写 `client_platform` 等日志字段的地方
  删掉。改完跑 `go build ./...`、`go test ./...`、`make lint` 再续跑。

## v0.3.0 — 2026-11-23

可观测性（tracing、统一的进程身份与 HTTP 指标、日志关联字段），以及裸机部署改为 systemd socket activation 的
零排队发布。没有线上数据，所有改动直接到目标形态，不提供兼容层。

### 破坏性变更

- `trace_id` 取代 `request_id`：日志字段、响应头 `X-Trace-Id`、后台操作日志都用同一个值；任务执行是新的 trace，经
  span link 和日志字段 `link_trace_id` 关联入队方。`events.UserDeleted` 删除 `RequestID` 字段。
- 进程身份统一为 `process.Identity`，日志字段和指标标签是 `service_name`、`service_version`、`service_instance_id`；
  删除 `logger.Process`，`logctx` 的字段键不再导出，改用 `WithRoute`、`WithJob` 等函数写入。
- 去掉 echo-prometheus：HTTP 指标改为 `http_server_request_duration_seconds{server, method, route, status}`，
  每个端口一个 Registry、都带 `service_info`。
- sloglint 启用 `context: all`、static-msg、key-naming-case、attr-only、no-global、forbidden-keys：日志一律调用
  `*Context` 方法、字段写成 `slog.Attr`，不用 slog 的全局函数，不手写关联字段。
- `TracerProvider` 必填（`httpserver.Deps.Tracer`、`queue.NewClient`）。
- `HTTP_API_DOCS_ENABLED` 默认改为 `false`。
- `httpserver.Component(name, e, ln, stop)` 改为接收已绑定的 `net.Listener` 和 `httpserver.Stop`（用
  `httpserver.Listen` 绑定）；`httpserver.NewInternal` 接收 Registry。
- river 的表改由 river 自己的迁移器 `rivermigrate` 执行（迁移来源 `river`，版本记在 `river_migration`），删除导出的
  SQL 文件和 `schema_migrations_platform`；Postgres 16 起都能迁移。`migrate.Source` 新增 `Migrator`，
  `api migrate force` 对 river 不适用。
- `deploy/baremetal/` 换成 socket activation 的写法：`<项目>-api.socket` 由实例 `<项目>-api@1`、`@2` 共享，发布时
  轮流接管，排队的连接不会被拒绝；模板由 `render.sh` 按项目渲染，一台机器可以部署多个项目。

### 新增

- OpenTelemetry tracing：HTTP、SQL（otelpgx）、Redis（redisotel）、队列（otelriver）、微信调用建 span，
  `OTEL_EXPORTER_OTLP_ENDPOINT` 为空时不导出。
- `HTTP_SHUTDOWN_DRAIN` 排空期：响应带 `Connection: close`，`/readyz` 返回 503。
- `HTTP_SOCKET_ACTIVATION`：从 systemd 继承监听 socket，依赖检查通过后发 `READY=1`；共享 socket 时收到停止信号立即
  不再 accept。`INSTANCE_ID` 配置实例标识。
- 错误日志按状态码分级，panic 堆栈放进独立的 `stack` 字段；输出接到 journald 时每行带 syslog 优先级前缀
  （systemd 219 没有 `JOURNAL_STREAM` 时按 stdout 的对端识别）。
- `deploy/baremetal/app-cmd`：以服务的用户和环境执行 `api` 子命令。

### 升级说明

#### 合并前

- 日志检索、告警和看板：`request_id` 改为 `trace_id`，`service`/`version`/`instance` 改为 `service_name`/
  `service_version`/`service_instance_id`，HTTP 指标改为 `http_server_request_duration_seconds`。
- 裸机部署按 `docs/agents/deploy-ci.md` 的"裸机发布"用 `deploy/baremetal/render.sh` 重新生成单元、网关和 Alloy
  配置，替换旧的 `app-*` 单元。

#### 合并后迁移前

- 业务模块的代码改到能通过 lint 和测试：日志调用改用 `*Context` 方法和 `slog.Attr`；生成过的 `httpapi`、
  `adminapi` 测试给 `httpserver.Deps` 传 `Tracer`（参考 starter 模块的同名测试）。改完跑 `go build ./...`、
  `go test ./...`、`make lint` 再续跑。
- river 的迁移来源换了版本表，已执行过旧 `schema_migrations_platform` 的本地库删卷重建（`docker compose down -v`）。

## v0.2.0 — 2026-11-20

架构整理：模块名与职责一致、同一事实只声明一处、第三方登录的通用链路接通。没有线上数据，所有改动直接到目标形态，
不提供兼容层。

### 破坏性变更

- 前台用户模块 `auth` 改名为 `user`：目录 `internal/modules/user/`、包 `user`、组合根 `userM` / `Modules.User` /
  `moduleConfigs.User`；配置段 `user`、环境变量 `AUTH_*` → `USER_*`（`JWT_*`、`WECHAT_*` 不变）；迁移源
  `user`（版本表 `schema_migrations_user`）；定时任务 kind `user_cleanup`；日志前缀 `user:`；前台 spec tag
  `user`。HTTP 路径 `/v1/auth/*` 不变。
- `user.UserDataCleaner` → `user.DataCleaner`，`AddUserDataCleaner` → `AddDataCleaner`。
- 模块 `RegisterJobs(*queue.Workers)`，用 `queue.AddWorker` 注册；删除各模块的 `JobKinds()` 与组合根的
  `jobKindRegistrars`。`api queue cancel-orphans` 需要完整配置。
- `module_configs.go` 改为每个模块一行 `loadInto(&c.<M>, <m>.LoadConfig, src)`，`Redacted` 合并全部模块。
- `oauth.Provider` / `oauth.Native` 接口改为 `Capabilities()` + 参数结构体（`AuthorizeParams`、`ExchangeParams`、
  `NativeCredential`）；`oauth.Entry` 去掉未使用的 `LoginProvider`、`ClientID`；`LoginProviderWeChat` →
  `ProviderWeChat`。
- 原生登录请求的 `code` 改为可选。
- `HTTP_GLOBAL_RATE_LIMIT_PER_SECOND`、`HTTP_REQUEST_TIMEOUT` 必须为正数，否则启动失败。
- `starter-owned.txt` 不再列 starter 模块的前端路径，改由模块 `module.yaml` 的 `web_paths` 并入。
- starter 的发版说明从 `CHANGELOG.md` 改名为 `starter-changelog.md`，根目录 `CHANGELOG.md` 留给业务项目。
- 网关信任 header 模式下，依赖会话的操作（† 操作、绑定、重新验证）返回 403 `session_unavailable`，不再返回
  `recent_auth_required`。
- `return_to` 校验更严：整串不能有反斜杠和控制字符，解析后不能有 scheme 和 host。
- 漂移检查只报"相对基线改过、且和目标版本也不一样"的 starter 文件，提前同步过上游修复的文件不再误报。
- 升级基线只取同时是 HEAD 和目标版本祖先的 tag（项目自己的 tag 不会被当成基线）；基线不是版本号时显示目标版本
  及以前的全部升级说明。
- 删除 `scripts/starter-paths.sh` 和 `tools/starter` 的 `paths`、`own` 子命令；`gen fixture` 存档名改为
  `fixture_<资源>.yaml`。

### 新增

- 第三方登录通用链路：PKCE、浏览器与原生 nonce（`POST /v1/auth/native/{provider}/nonce`）、表单 POST 回调
  （`POST /v1/auth/oauth/{provider}/callback`）、原生请求的 `id_token` / `nonce` / `name`。
- `USER_TRUSTED_IDENTITY_HEADER`：配置后前台鉴权信任网关透传的用户 ID。
- `go run ./tools/gen revert <描述文件>`：按生成前的原样精确回退，`gen apply` 不再要求工作区干净；生成之后共享
  文件又被改过时拒绝回退并列出文件。
- `make actionlint`（lefthook 与 CI）；`scripts/check-docs.sh` 检查 Markdown 链接，禁止已提交文档引用本地提案。
- 后台前端会话契约 `src/lib/session.ts`；oxlint 禁止 Feature 之间深入引用、通用目录引用 Feature。

### 升级说明

#### 合并前

- `starter-removed.yaml` 里有 `auth` 的改成 `user`（否则重放会因为目标版本没有 auth 模块而报错）。
- 部署配置里的 `AUTH_*` 环境变量改名为 `USER_*`。

#### 合并后迁移前

- 业务模块的代码只有合并后才能改到能编译：引用 `internal/modules/auth`、`auth.`、`authM`、`AUTH_*` 的地方改成
  `user`；`RegisterJobs` 改为接收 `*queue.Workers`、用 `queue.AddWorker`，删除 `JobKinds()`。改完跑
  `go build ./...`、`go test ./...` 再续跑。
- 后台前端：`useMe`、`usePermissions`、`useCan`、`useLogout`、`meQuery`、`permissionsQuery` 从
  `@/features/auth/queries` 移到 `@/lib/session`，路由守卫 `page`、`loadMe` 从 `@/features/auth/guard` 移到
  `@/lib/guard`，改 import；Feature 之间只能经对方的公开出口
  `@/features/<名字>`（`index.ts`）引用，深入引用 `@/features/<名字>/<文件>` 会被 oxlint 报出。改完在
  `web/admin` 跑 `pnpm typecheck && pnpm lint`。
- `internal/app/modules.go`、`migrate.go`、`module_configs.go`、`api/openapi.yaml` 是项目所有的文件，冲突处按
  上面的命名改：`auth`/`authM`/`Auth` → `user`/`userM`/`User`，删掉 `jobKindRegistrars`，`module_configs.go`
  照 starter 的新写法每个模块一行；openapi.yaml 只改 `tags: [auth]` 和 tag 定义，保留业务新增的内容。
- 没有线上数据时直接重建本地库：迁移源改名后版本表是新的 `schema_migrations_user`。

#### 部署后

- 所有实例升级后执行 `api queue cancel-orphans`，收口旧 kind `auth_cleanup` 的待处理任务。

## v0.1.0 — 2026-11-20

首个支持业务项目裁剪与升级的版本。

### 升级说明

#### 合并前

- 阅读 `docs/agents/project.md` 和 `docs/agents/upgrade.md`，把业务特有内容移到
  `AGENTS.project.md`、`docs/PROJECT.md` 和 `project/`。
- 如果业务项目改过 starter 所有的文件，先按 `project/starter-patches.md` 登记并确认。

#### 合并后迁移前

- 运行固定入口完成合并、生成和检查；迁移已按模块独立编号，不需要转换旧版本表。

#### 迁移后

- 运行 `go test ./...` 和 `make check-modules` 验证保留的模块。

#### 部署后

- 如果删除了模块，所有实例升级后执行 `api queue cancel-orphans`。
