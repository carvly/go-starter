# 配置、部署与 CI

事实来源：`internal/config/`、`internal/platform/systemd/`、`internal/app/listeners.go`、`deploy/`、`configs/`、`.github/`、`Makefile`、`go.mod`、`scripts/run-local.sh`、`scripts/check-versions.sh`、`scripts/outdated.sh`、`scripts/upgrade.sh`、`scripts/lib-deps.sh`

改 `internal/config/`、`deploy/`、`configs/`、`Makefile`、`.github/` 之前读这篇。
改受保护的检查文件（`Makefile`、CI 工作流、`scripts/check-*.sh` 等，完整清单只在
[workflow.md](workflow.md) 的“规则变更的标记”）属于规则变更，先看那一节。

## 配置

- 环境变量优先，`CONFIG_FILE` 指向的可选 YAML 覆盖非敏感默认值。`internal/config`
  只加载基础设施配置和共享 Argon2 参数；模块在自己的包里定义 `Config` / `LoadConfig`，
  经 `config.Source.Section` 认领同名顶层段，再用 `Source.Env` 覆盖环境变量。组合根加载全部
  模块后调用 `Source.Finish()`，未认领的顶层段启动失败；
- 必需字段缺失、`CONFIG_FILE` 读不了、值格式错误（比如 duration 没写单位）都在启动时
  直接报错退出，不静默用零值或旧值；`CONFIG_FILE` 严格加载（`yaml.WithKnownFields()`、
  `yaml.WithUniqueKeys()`，只允许单个文档），拼错的键、重复键、多个文档、空文件、
  `yaml:"-"` 的密钥字段写进文件都会报错；
- 可插拔能力（如微信各登录入口）的配置是可选项，按项启用（见 ARCHITECTURE.md 的
  "能力和启用分开"）：启动校验只拦"配错"（一个入口的凭据只配一半），不拦"没配"，也不要求
  "至少启用一个"，启用哪些由项目的真实业务决定。只有所有部署都离不开的配置才是必需项；
  需要填占位值才能启动，说明必需项定错了；
- secrets 不进 git：断言签名私钥、验证码 HMAC 密钥和微信各应用的 AppID / Secret 只能来自环境变量
  （字段是 `yaml:"-"`）；
- **明文 HTTP 的测试环境**（`HTTP_INSECURE_ORIGINS`）：会话 cookie 是否带 `Secure` 跟下发它的 origin 走，不设开关。
  `HTTP_PUBLIC_BASE_URL`（前台的会话 cookie、绑定 cookie）、`HTTP_ADMIN_ORIGIN`（后台会话 cookie）是 `https://` 或本机地址
  （localhost、127.0.0.1、::1，浏览器当安全上下文）时一律 `Secure`，前台用 `__Host-session`、后台用 `__Host-admin_session`；
  是其它 `http://` 时（`internal/config` 的 `IsInsecureOrigin`）不带 `Secure`——浏览器不保存明文下发的 Secure cookie——
  cookie 名换成 `session`、`admin_session`（`__Host-` 要求 Secure），前台的绑定 cookie 从 `SameSite=None` 退到 `Lax`（None
  要求 Secure；微信的顶层跳回照常，Apple 本来只接受 https 回调）。没有 `__Host-` 前缀，同一个可注册域名下的兄弟子域名就能
  写入同名 cookie（把受害者的浏览器换成攻击者的会话，或塞进第二个同名 cookie 让请求按 `invalid_token` 处理），所以明文环境
  不要和不受信任的子域名共用可注册域名。防止生产误用：
  - 明文 origin 必须逐个登记在 `HTTP_INSECURE_ORIGINS`（只能写 `http://` 的非本机 origin），没登记的启动失败；
  - 登记了却没有配置用到的项也启动失败（`config.Source.Finish`）：测试环境的 app.env 复制到 origin 是 https 的环境时
    拦下来。生产要误用，得同时把 origin 配成 `http://` 并把它写进名单；
  - 名单不为空时 api 启动日志有一条 WARN。`APP_ENV` 不参与判断（它不允许做代码分支）；
  - `render.sh --no-tls` 在 app.env 里写好这一项，见下文"裸机发布"；
- 数据库 DSN 和 Redis 密码技术上也能写进 `CONFIG_FILE`，但含密码的配置文件不能提交，
  生产环境用环境变量注入。`configs/.env.example` 只放占位符，本地用 `.env`（godotenv
  加载，不提交）；
- `APP_ENV` 只出现在启动日志的配置快照里，不允许拿它做代码分支；日志和指标的环境标签由采集端加（见
  [observability.md](observability.md) 的"命名约定"）。多环境靠同一套 key 注入不同的值；
- `INSTANCE_ID` 是日志和 `service_info` 指标的 `service_instance_id`，默认取主机名；同一台机器上跑同一服务的多个实例时必须分别设置
  （见 [observability.md](observability.md) 的"每条日志都带的字段"）；
- Redis 可选：配置了 `REDIS_ADDR` 时缓存（模块按需接入 `internal/platform/cache`）和限流计数用 Redis，
  否则缓存退回 Noop、限流按进程内存计数（启动时会 Warn 一次）；
- 大模型可选：配置了 `LLM_BASE_URL`、`LLM_API_KEY` 时构造 `Infra.LLM`，两项只配一个拒绝启动；密钥只从环境变量读。
  没有超时配置，时限由调用它的任务决定（见 [llm.md](llm.md)）。

## 进程与部署

- `cmd/api`、`cmd/worker` 只做"加载配置 + healthcheck 子命令 + 调 `app.RunAPI` /
  `app.RunWorker`"，不知道任何业务模块；`api migrate` 在全量配置校验前分派，只读数据库配置；
  `api queue cancel-orphans` 需要完整配置（它构造模块、从实际注册的 worker 得出任务类型）；其余带参数调用交给 `app.RunCommand`，
  执行模块提供的子命令（`api help` 列出全部）。容器里用
  `docker compose run --rm api <模块> <动作> [参数]` 运行（镜像的 `ENTRYPOINT` 是
  `/app/api`），需要和 api 相同的环境变量。退出码：0 成功，1 执行出错，2 用法错误；
- 进程内的长期组件由 `internal/kit/lifecycle` 统一启停：任一组件出错或提前退出，
  其余组件按逆序停止，进程以非零退出码结束；
- `deploy/Dockerfile` 多阶段构建，最终镜像是 distroless nonroot（不用 root 跑是安全
  基线），`CGO_ENABLED=0`；Node 阶段构建后台前端，产物经 go:embed 打进 api 二进制，worker
  镜像不经过这个阶段（见 [admin.md](admin.md) 的“构建与部署”）。根目录的 `.dockerignore`
  排除本地的 `web/admin/node_modules`、`dist`。构建参数 `VERSION`（如 `--build-arg VERSION=v1.2.3`）
  经 `-ldflags` 注入日志和 `service_info` 的 `service_version`。镜像里的构建不带 VCS 信息，不传时是 `dev`，
  发布构建必须传；
- **网关只转发业务路径**。`/healthz`、`/readyz`、`/metrics` 不需要登录，经网关转发会暴露版本号、主机名、运行时信息
  和依赖是否可用；探活、发布脚本、指标采集在内网直接访问端口。前台按白名单只转发 `/v1/`，其余返回 404；后台前端是
  单页应用，`/` 必须转发；后台端口上 `/admin/v1` 之外的根路径只有前端页面、`/healthz`、`/readyz`、`/metrics`、`/docs`、
  `/admin.yaml`，网关按精确匹配拦掉 `/healthz`、`/readyz`、`/metrics`，生产环境再拦文档。后台端口新增根路径时同步这里和网关配置
  （`TestAdmin_RoutesOutsideAPIPrefix` 会提醒）。网关不按来源 IP 限制：`/admin/v1` 靠员工会话和逐操作
  授权保护（见 [staff.md](../../internal/modules/staff/docs/staff.md)），前端页面只是构建产物；
- **文档按环境开关**（`HTTP_API_DOCS_ENABLED`，默认 `false`）：
  - 测试环境打开并**公开转发**（前台 `/docs`、`/openapi.yaml`，后台 `/docs`、`/admin.yaml`），不加认证；渲染测试环境的
    部署文件时加 `render.sh --public-docs`，网关转发和 app.env 的这一项一起生成，见下文"裸机发布"。前端开发直接打开
    `/docs`，AI 直接取 spec 原文；内容就是测试环境当前部署的版本。spec 不是安全边界，见 [http.md](http.md) 的"API 文档"；
  - 生产环境关闭，网关也不转发这几条路径（前台白名单本来就不含，后台按精确匹配拦掉）；上线的版本先在测试环境跑过，
    看测试环境的文档；
- `deploy/docker-compose.yml`：postgres → `migrate`（执行 `api migrate up`，只需 `DB_DSN`）→
  api / worker，长期运行的 service 都声明了资源上限。api/worker 不会自己建表；
- 本地完整环境用 `make run-local`（`scripts/run-local.sh`）：构建并启动 compose 栈、保留 Postgres 数据卷、
  等待后台就绪，然后创建默认超级管理员 `root`。只有首次创建时输出临时密码；账号已存在时不修改密码。
  忘记密码需显式执行 `staff reset-password`；`ADMIN_URL`、`ADMIN_USERNAME` 可覆盖默认值，`COMPOSE` 可指定 compose 命令。
  socktainer 并发构建两个镜像时会报 `archive/tar: invalid tar header`，脚本检测到 socktainer 且没设置
  `COMPOSE_PARALLEL_LIMIT` 时设为 1，串行构建；
- api 进程可以同时跑后台 server：配置 `HTTP_ADMIN_ADDR`（为空不启动）和
  `HTTP_ADMIN_ORIGIN`（后台前端的 origin，配置了地址时必填）。前台和后台端口都只绑
  localhost 或内网，由网关对外；它和前台共用数据库连接池，连接数上限按两者合计规划。后台必须用独立域名
  （如 `admin.example.com`，前台是 `api.example.com`），后台前端页面和 `/admin/v1` 都在这个域名下、同源：
  cookie 不按端口和路径隔离，和前台同一个主机名时，后台会话 cookie 也会被发到前台 server。
  后台端口的 `/metrics` 只有后台的 HTTP 指标，进程的运行时和业务指标在前台端口：后台独立部署时前台端口也要抓取，
  见 [observability.md](observability.md) 的"两种 Registry 的归属不同"。
  首个超级管理员
  用 `docker compose run --rm api staff create -username root` 创建（见 `internal/modules/staff/docs/staff.md`），
  会话和日志参数是 `STAFF_*` 环境变量。前台用户的登录会话和微信凭据是 `USER_*` /
  `WECHAT_*` 环境变量（见 `internal/modules/user/docs/user.md` 和 `configs/.env.example`），前台 server 的公开地址和会话
  cookie 来源名单是基础设施配置 `HTTP_PUBLIC_BASE_URL`、`HTTP_SESSION_COOKIE_ORIGINS`（`internal/config`）。其中
  `HTTP_PUBLIC_BASE_URL` 在有前台登录时是必需项（前台 server 有用户识别器时缺了它 api 起不来）；`WECHAT_*` 四个入口按产品
  需要组合，每个入口的 `_APP_ID` / `_SECRET` 成对配置才启用，只配一半启动失败；`USER_SESSION_MAX_AGE`（默认 30 天，绝对过期）、
  `USER_SESSION_IDLE_TIMEOUT`（默认 7 天）、`USER_REAUTH_WINDOW`（默认 10 分钟）有默认值，`HTTP_SESSION_COOKIE_ORIGINS`
  （没有 Web 端时留空）、`USER_AUTH_MODE` 与断言密钥（网关鉴权，见下文"网关鉴权"）、`USER_SESSION_SLOT_LIMIT`（按设备类别互踢，默认不启用，见 user.md 的"会话策略"）可选；`USER_OTP_HMAC_KEY`、`USER_SMS_DAILY_BUDGET` 和一个短信服务商（`ALIYUN_SMS_*`）启用手机号验证码（默认不启用）：三者要么都配、要么都不配，阿里云凭证只配一部分也启动失败；启用后组合根没有用 `SetCaptchaVerifier` 登记人机验证时 api 启动失败（见 user.md 的"手机号验证码"）。`HTTP_GLOBAL_RATE_LIMIT_PER_SECOND`、`HTTP_REQUEST_TIMEOUT`、
  `HTTP_BODY_LIMIT_BYTES` 必须为正数，否则启动失败；默认值只在 `internal/config` 一处。计费的 `BILLING_*` 都有默认值
  （见 `internal/modules/billing/docs/billing.md`），`BILLING_TIMEZONE` 不是合法时区、`BILLING_DEFAULT_CHANNELS` 写了没有实现的渠道、
  `BILLING_CURRENCY`（项目唯一的币种，默认 `CNY`）不是三位大写币种代码或有启用的我方定价渠道收不了它（微信支付、支付宝、
  小程序虚拟支付只收人民币）时启动失败。改币种只影响之后的新订单，上线后要改时同时改全部上架价格和优惠金额。支付渠道的凭证按外部系统
  命名（如 `WECHATPAY_*`，见 `configs/.env.example`）：全部不配时渠道不启用，只配了一部分或格式不对时启动失败。各渠道在外部
  平台、环境变量、后台要配什么见 `internal/modules/billing/docs/channels-setup.md`。
  `HTTP_PUBLIC_BASE_URL` 和 `HTTP_SESSION_COOKIE_ORIGINS` 里的每一项都必须是规范的 origin
  （小写 `scheme://host[:port]`，不带默认端口和路径），否则启动失败。compose 在 `x-user-env` 里给了开发默认值（微信各入口默认不启用，
  要用的入口在 compose 文件同级的 `.env` 里配上凭据），新增必需配置时同样要在 compose 里补默认值。compose 里
  后台监听 8081（页面和接口都在这个端口，
  只发布到宿主机的 127.0.0.1），`HTTP_ADMIN_ORIGIN` 默认 `http://localhost:8081`；
- **支付渠道的变量在 compose 里**：`deploy/docker-compose.yml` 的 `x-billing-channel-env` 把每个已实现渠道读的变量
  （`channel.Def.EnvVars`）都传给 api 和 worker，在 compose 同级的 `.env` 配上即可；接入新渠道时补上，
  `internal/modules/billing/channel/compose_test.go` 会核对。
- **微信小程序虚拟支付**：`WECHATXPAY_*` 见 `configs/.env.example`，业务规则见 `internal/modules/billing/docs/billing.md`。
  要求同时配小程序登录的 `WECHAT_MINI_*`，否则启动失败。
  小程序后台的消息推送 URL 指向 `https://<API 域名>/v1/billing/notify/wechatxpay`（安全模式、JSON；提交配置时微信先发 GET
  校验，服务要先带着 `WECHATXPAY_*` 启动）。一个小程序只有一个推送 URL，同一时间只对接一个部署：上线前可以指向测试环境，
  上线后还要测就另用一个开通了虚拟支付的小程序。改了渠道配置要同时重启 api 和 worker（`rollout.sh --restart` 只换 api）。
- **Apple 自动续费订阅**：`APPLE_IAP_*` 的凭据、应用标识、私钥 / 根证书格式见 `configs/.env.example`，业务规则见
  `internal/modules/billing/docs/billing.md`。App Store Connect 的生产和
  Sandbox Server Notifications V2 都指向 `https://<API 域名>/v1/billing/notify/apple`；通知保留验签后的归一化事实，
  不存原始 JWS。首次启用按这个顺序：先执行 expand migration → 全量部署 worker 和 api 但保持 Apple 未启用 → 确认旧 worker
  已退出 → 配置 `APPLE_IAP_*` 并发布 → 配置 App Store 通知，最后再用 TestFlight 做首购、续费、取消、退款与反转验收。
  这样旧代码可以跑在新表结构上，新任务也不会在凭据就绪前访问 Apple；自签 JWS 测试不能替代真实渠道验收。
  执行 down migration 前必须停掉新 worker 并排空订阅任务：down 会删除订阅来源的时段、计划和桶，把受影响快照置为立即重算，
  并关闭待支付 Apple 订单；订单等财务事实保留，但旧结构无法表达的“金额未知”退款会删除，不能拿 0 或虚构金额冒充。
- 用 Podman 跑 compose 时（`podman compose` 调用 podman-compose）有两处和 Docker 不同：
  `up -d --build` 会重建镜像，但**不替换正在运行的容器**，要加 `--force-recreate`
  （`podman compose -f deploy/docker-compose.yml up -d --build --force-recreate --no-deps api`），否则跑的
  还是旧镜像；在终端里执行 `compose run` 会分配 TTY，输出的行尾带 `\r`，脚本解析输出（如
  `staff create` 打印的临时密码）前先 `tr -d '\r'`；
- api 只监听 HTTP，TLS 由上游反代/LB 终止；HSTS 由终止 TLS 的那一层加：网关加（推荐，网关自己返回的 404 也带）时
  `HTTP_HSTS_MAX_AGE` 保持 0，不重复发；网关不加时才在应用里打开；
- 排空：`HTTP_SHUTDOWN_DRAIN`（默认 0）是收到停止信号后继续服务的时间，期间每个响应带 `Connection: close`、`/readyz`
  返回 503，空闲连接留给网关按自己的 `keepalive_timeout` 关掉。网关后的部署必须设，且 ≥ 网关 upstream 的
  `keepalive_timeout` + 1s：否则服务端关闭空闲连接的瞬间，网关可能复用它发出请求，非幂等请求不会被重试，直接失败；
- 关停顺序（`httpserver.Component`，行为由 `httpserver.Stop` 决定）：收到停止信号起每个响应带 `Connection: close`；自己绑定
  的端口排空期内照常 accept（一关闭新连接就被拒绝，要等网关按 `/readyz` 的 503 摘掉实例），排空结束才关闭 listener；
  与其它进程共享的 socket（`Stop.SharedListener`，socket activation）立即关闭本进程这份 fd、不再 accept，新连接由接班的实例
  接走，排空期只服务已建立的连接、连接都关闭后提前结束。之后等 `Serve` 返回（≤1s），再等没有"正在处理"的连接、"已 accept
  还没发来第一个请求"的连接最多等 1s，最后 `http.Server.Shutdown` 关掉剩下的空闲连接，后两步合计 ≤15s。不能一开始就
  `Shutdown`：它开始后读完请求的连接会被直接关闭而不响应（网关收到 EOF，502）。api 的关停上限是排空期 + 20s，再加 tracing
  关停的 3s，进程管理器的停止超时要大于总和；同组组件出错（如后台端口监听失败）导致的停止不排空，立即关闭
  （`lifecycle.Failed`）；worker 的内部端口没有网关转来的流量，不排空；
- tracing：`OTEL_EXPORTER_OTLP_ENDPOINT` 为空时不导出、不建立连接（trace_id 照样有），设置后全量导出，由 Collector
  做尾部采样（见 [observability.md](observability.md) 的"tracing"）；
- Postgres 备份/PITR 是基础设施职责，不在应用代码里，但部署时必须确认已经覆盖。

### 前台登录的部署约束

- **web 前端和 API 必须同站**（同一个可注册域名），推荐反代成同源：前台会话 cookie 是
  SameSite=Strict，跨站请求浏览器不带它，web 就始终是未登录；浏览器授权流程的绑定 cookie 是 SameSite=None，跨站时会被
  浏览器的第三方 cookie 限制拦掉。不同源（同站的不同子域名）时前端每个请求都要带浏览器凭据（`credentials: 'include'`）；
- **两张来源名单分开配**：`CORS_ALLOW_ORIGINS` 列 web 和混合 App 的 origin；
  `HTTP_SESSION_COOKIE_ORIGINS` 只列 web：名单内的登录请求令牌只进 httpOnly cookie（不进响应体），cookie 凭据的写请求也只
  接受这些 Origin，漏配的 web 写请求返回 403 `cross_site_request`（见 [auth.md](auth.md) 的"前台鉴权：按需识别"）。浏览器微信授权（登录、绑定、重新验证）也只跳回这些 origin，前端没登记时发起授权返回 400
  `web_origin_invalid`；
- **web 前端提供 `/auth/complete`**：浏览器授权完成后跳回发起页面的 `<origin>/auth/complete`，由前端提供这个页面（不经
  API 域名）；前端和 API 反代成同源时，网关要把 `/auth/complete` 转给前端（starter 的 openresty 模板 API 域名只转发
  `/v1/`）；
- **明文环境的前台 cookie 没有 `__Host-` 保护**：`--no-tls` 时 cookie 名是 `session`，同一个可注册域名下的兄弟子域名能写入
  同名 cookie，明文环境不要和不受信任的子域名共用可注册域名（见上文"配置"的"明文 HTTP 的测试环境"）；
- **微信 API 的 IP 白名单**：各类微信应用开启 API IP 白名单后，服务端的出口 IP 要逐个登记，否则
  报 40164；部署时固定出口 IP（NAT）；
- **平台侧的回调配置都指向 API 域名**：服务号"网页授权域名"填全域名、不带协议，域名需要备案并在根
  目录放校验文件；开放平台网站应用填授权回调域；网站应用的"业务域名"校验文件和授权回调域是两回事；
- **网关的职责**：网关只做 TLS 终止、同源反代、`X-Forwarded-For`（配合 `HTTP_TRUSTED_PROXY=true`）、
  粗粒度限流。不在网关里做登录和会话校验：网关直接查会话表会把会话判断写成第二份。开了网关鉴权时网关调 user 服务的校验端点
  换身份断言，会话是否有效仍由 user 服务判断（见下文"网关鉴权"和 [auth.md](auth.md) 的"网关鉴权"）。

### 裸机发布

单台应用机（裸机/VM），systemd 管理进程，OpenResty 同机反代。适用于 CentOS 7（内核 3.10、systemd 219）及以上
（CentOS Stream 9/10 实测通过），所有单元和脚本只用 systemd 219 具备的功能。发布、`rollout.sh --restart`、api 进程崩溃时，
经网关的请求不失败（崩溃那一刻在途的请求除外）。同一台机器可以部署多个项目。

`deploy/baremetal/` 里的文件分两类。**每个项目一份**的是带占位符的模板，由 `deploy/baremetal/render.sh` 按项目名、端口、域名
生成（不启用后台时省略 `--admin-port`、`--admin-domain`，后台相关的行全部去掉；`--internal-port` 启用网关鉴权，见下文
"网关鉴权"）：

```bash
deploy/baremetal/render.sh --name myshop --api-port 8080 --admin-port 8081 --worker-port 9090 \
    --api-domain api.myshop.com --admin-domain admin.myshop.com \
    [--internal-port 8082] [--root /data/myshop] [--conf-dir /data/myshop] [--gateway-dir /data/apigateway] [--no-tls] \
    [--public-docs]
    # 生成到 ./rendered-myshop：渲染出的文件、install.sh、deploy.env（项目参数）
```

`--no-tls` 给没有证书的测试环境用：网关只开 80，没有 443、跳转 https 和 HSTS，`HTTP_PUBLIC_BASE_URL`、`HTTP_ADMIN_ORIGIN` 是
`http://`，app.env 里写好 `HTTP_INSECURE_ORIGINS`（登记这两个明文 origin，会话 cookie 不带 `Secure`、名字不带 `__Host-` 前缀，
后台和 web 前端照常登录，见上文"配置"的"明文 HTTP 的测试环境"），`install.sh` 不检查证书。生产环境不要用 `--no-tls`。模板里以
`@tls`、`@notls` 开头的行分别只在有、没有 TLS 时保留。

`--public-docs` 给测试环境用（与有没有证书无关）：网关转发前台 `/docs`、`/openapi.yaml` 和后台 `/docs`、`/admin.yaml`，
`app.env.example` 带 `HTTP_API_DOCS_ENABLED=true`；不给时（生产）前台不转发这几条路径，后台按精确匹配拦掉，应用也不开。模板里以
`@docs`、`@nodocs` 开头的行分别只在给了、没给时保留。已部署的机器 `install.sh` 不覆盖 app.env，补开关要手工加这一项。
渲染结果就是最终配置，不需要再手改，`deploy/baremetal/gatewaytest` 在真实 OpenResty 里验证两种渲染。

渲染结果不提交（含项目的域名和端口，按需在业务项目里管理）；首次部署和之后的发布见下文"发布脚本"。

| 模板 | 生成 | 作用 |
|---|---|---|
| `systemd/api.socket` | `<项目>-api.socket` | systemd 绑定并持有前台、后台、内部端口 |
| `systemd/api@.service` | `<项目>-api@.service` | api 实例（`%i` 为 `1`、`2`），`Sockets=` 继承同一个 socket |
| `systemd/worker.service` | `<项目>-worker.service` | worker，单实例 |
| `systemd/migrate@.service` | `<项目>-migrate@.service` | 迁移（`%i` 为版本号），一次性服务，环境与 api 相同 |
| `openresty/project.conf`、`openresty/admin.conf` | `<项目>.conf` | 网关：单地址 upstream、只转发业务路径；后台是独立域名。自带 `$trace_id` 的 map、带项目名的访问日志格式（`<项目>_trace_json`）和转发设置，不依赖其它配置文件 |
| `openresty/lua/gateway_auth.lua` | `<项目>_auth.lua` | 网关鉴权（只在给了 `--internal-port` 时生成），见下文"网关鉴权" |
| `alloy/project.alloy` | `<项目>.alloy` | 抓本项目 3 个端口的指标、按 `SYSLOG_IDENTIFIER` 读 journald，打 `project` 标签 |
| `rollout.sh` | `/data/<项目>/bin/rollout.sh` | 发布、回滚、零排队重启 |
| `app-cmd` | `/data/<项目>/bin/app-cmd` | 以服务的用户和环境执行子命令 |
| `app.env.example` | `/data/<项目>/app.env` | 配置骨架，地址与 socket 一致 |
| `install.sh`（不是模板，原样复制） | 输出目录的 `install.sh` | 在目标机器上安装、首次启动，读同目录的 `deploy.env`，见下文"发布脚本" |

网关每个项目只有 `<项目>.conf` 和（开了网关鉴权时的）`<项目>_auth.lua`，加上整机一份的 `openresty/00-default.conf`。
**同一个 OpenResty 代理多个项目时互不冲突**，`TestGateway` 逐条验证：
- 各项目自带 `$trace_id` 的 map（`map` 重复定义同一个变量不报错），日志格式、upstream、Lua、访问日志都带项目名
  （`log_format` 重名会让 `openresty -t` 失败）：两个项目的配置装进同一个 OpenResty，`openresty -t` 通过；
- `00-default.conf` 是 80、443 的 `default_server`：不认识的 Host（用 IP 直接访问、扫描器）没有它时会落到 `conf.d` 里按字母
  排第一的项目，拿到它的证书、请求被转给它；有它时 HTTPS 拒绝握手（`ssl_reject_handshake`，不需要证书），HTTP 直接断开。
  它随渲染结果输出、各项目内容相同，重复安装无害。`install.sh` 发现 `nginx.conf` 或 `conf.d` 里已经有 `default_server`
  （比如网关自带的默认站点）时不装它：每个 listen 地址只能有一个 `default_server`，而且共用网关的默认行为归网关的维护方决定；
- 端口：渲染时看不到同机其它项目，`install.sh` 先用 `ss` 检查这组端口是否已被占用（本项目已在监听的跳过）；
- 密钥：每个项目单独生成，不从别的项目复制。断言的 `iss`/`aud` 不区分项目、后端只验签名不查会话，共用断言密钥时 A 项目
  签发的断言 B 项目也认（见下文"网关鉴权"）；
- 所有项目共用一个 OpenResty：一个项目的配置写错，`openresty -t` 失败，所有项目都 reload 不了。`install.sh` 改网关文件后先
  `openresty -t`，失败时恢复原文件再退出，通过了才 reload。
  某个项目的实例全挂时请求挂到 `proxy_read_timeout`（30s），连接会累积，项目多时按总量规划 `worker_connections`；
- 机器上非 go-starter 的站点定义了含义不同的 `$trace_id` 时，最后加载的定义对所有站点生效，改它们的变量名。

**全机一份**、不随项目渲染：`alloy/host.alloy`（remote_write、Loki 写入、日志 JSON 解析、OTLP 接收与尾部采样；Alloy
以目录方式加载，各项目的片段引用它的组件）、`sysctl/90-somaxconn.conf`。

部署目录由 `--root` 指定（默认 `/data/<项目>`，下有 `releases/<版本>/`、`current`、`bin/`），配置目录由 `--conf-dir` 指定（默认
与 `--root` 相同，放 `app.env`），下文以默认值举例。OpenResty 的目录由 `--gateway-dir` 指定（默认 `/data/apigateway`，全机共用）：
`conf.d/` 放各项目的 `<项目>.conf`，OpenResty 的 `nginx.conf` 在 http 块里 `include /data/apigateway/conf.d/*.conf;`；
`lua/<项目>_auth.lua` 由项目配置按绝对路径引用（不加 `lua_package_path`）；证书放
`ssl/<域名>/<域名>.pem`、`ssl/<域名>/<域名>.key`；访问日志写到 `logs/<项目>_access.log`、`logs/<项目>_admin_access.log`。项目名派生其余名字：运行用户、单元名、锁
`/run/<项目>-rollout.lock`、日志标识 `<项目>-api-1`、`<项目>-api-2`、`<项目>-worker`、`<项目>-migrate`、网关 upstream 名、Alloy 组件名。
端口和域名由参数给出，同机的项目各用一组。`service_name` 固定是 `api`/`worker`，多个项目共用观测后端时靠指标和日志的
`project` 标签与 `INSTANCE_ID`（`<主机>-<项目>-api-<n>`）区分。

`/data/<项目>/app.env` 放全部配置（属主 `root:<项目>`、权限 640）：业务配置（`DB_DSN`、`REDIS_ADDR`、密钥、`CORS_ALLOW_ORIGINS`
和 `HTTP_SESSION_COOKIE_ORIGINS` 列 web 前端、`OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318`），以及渲染时填好的
`HTTP_ADDR`、`HTTP_ADMIN_ADDR`、`HTTP_ADMIN_ORIGIN`、`HTTP_PUBLIC_BASE_URL`。格式：每行 `KEY=VALUE`，`#` 开头为注释，
值不加引号、不含反斜杠、行首行尾没有空白、不续行：这个范围内 systemd 的 `EnvironmentFile=` 和 `app-cmd` 读到的值相同
（`&`、`$`、`;` 原样保留），超出范围的行 `app-cmd` 直接报错。**单元里用 `Environment=` 设定的键不能写进 app.env**
（`APP_ENV`、`HTTP_TRUSTED_PROXY`、`HTTP_SOCKET_ACTIVATION`、`HTTP_SHUTDOWN_DRAIN`、`INSTANCE_ID`、`HTTP_INTERNAL_ADDR`）：
`EnvironmentFile=` 的值会覆盖 `Environment=`，与书写顺序无关，照 `configs/.env.example` 抄进来会悄悄关掉 socket activation
或排空；`rollout.sh` 发现这些键就拒绝执行。

**原理**：平时只有一个 api 实例在线。`<项目>-api@1`、`<项目>-api@2` 都写 `Sockets=<项目>-api.socket`，继承的是 systemd 持有的**同一个**
监听 socket、同一个 accept 队列（`HTTP_SOCKET_ACTIVATION=true`，见 `internal/config` 的 `SocketActivation`）。发布时启动
备用实例：它取得 socket（`systemd.Listeners`，按地址认领前台、后台）、初始化、用 `/readyz` 的同一组 `Pinger` 确认依赖可用
（连接池是惰性建连的），之后才 `systemd.Notify(systemd.Ready)`，`Type=notify` 的 `systemctl start` 阻塞到这时。观察 5 秒：这时
旧实例还没收到停止信号，两个实例一起 accept，新实例已承接真实流量，若它崩溃，旧实例照常服务。然后停掉旧实例：它立即关闭
自己那份 fd、不再 accept（新连接全部由新实例接），已建立的 keep-alive 连接回完当前请求就关（`Connection: close`），连接
关完即退出，最多排空 5 秒。socket 始终由 systemd 和存活的实例持有，旧实例下线时队列里的连接由新实例接走，不会被 RST，
也不用排队等新进程启动。网关的 upstream 只有一个地址，看不到实例切换，不需要主动健康检查、
发布不 reload。不用 SO_REUSEPORT：每个 socket 有自己的队列，关闭时队列里已握手的连接被 RST，内核 5.14 的
`tcp_migrate_req` 才能迁移，CentOS 7 没有。

两个实例共享端口，外部探测分不清实例，**READY 是唯一的就绪信号**。指标照常在前台、后台端口的 `/metrics` 由 Alloy 在本机
抓取：抓到的是当时在线的实例，1、2 是同一个服务的前后两任，是一条连续的序列（交接的几秒里可能交替抓到新旧进程）。

单元里三项是必须的：
- `NonBlocking=yes`：默认 no 时 systemd 在启动新实例前清除共享 socket 的 `O_NONBLOCK`，正在服务的实例的 accept 被改成阻塞；
- `[Service]` 段的 `StartLimitInterval=0`：启动频率限制被触发时，systemd 252 起会让 `<项目>-api.socket` 失败并关闭，新实例再也起不来，
  在线实例一停连接即被拒绝；`[Unit]` 段的 `StartLimitIntervalSec=` 在 219 上无效；代价是崩溃循环的实例每秒重启、不会自己停下；
- `Service=<项目>-api@1.service`（socket 单元里）：219 要求 socket 有对应的服务。只有两个实例都停止后有连接进来时才会拉起它（兜底），
  交接期间不会触发。

**systemd 219 的限制**（CentOS 7）：没有 `Type=exec`（worker 用 `simple`）；可执行文件路径里的 `%i` 不展开（迁移经
`/usr/bin/env` 执行）；没有 `FileDescriptorName=`（进程按地址认领 socket，`ListenStream=` 的顺序无关；认领不了、重复、
后台 socket 的有无与后台是否启动不一致时启动失败）；没有 `systemd-run --wait/--pipe`（子命令用 `app-cmd`）；启动即退出的进程日志没有 `_SYSTEMD_UNIT`
（排查用 `journalctl -t <项目>-api-1`，单元都设了 `SyslogIdentifier=`）；不设置 `JOURNAL_STREAM`（日志级别见
[observability.md](observability.md) 的"排查"）；`somaxconn` 默认 128，要装 `sysctl/90-somaxconn.conf`，并在 socket 里写 `Backlog=4096`。

**发布**：`/data/<项目>/bin/rollout.sh v1.2.3`，顺序是迁移 → 原子切换 `current` → worker（等它的 `/healthz`）→ api（启动不在线的
那个实例、等 READY、观察 5 秒、停掉在线的），1、2 轮流上线，在线实例被 `enable`、下线的被 `disable`。观察期每秒检查新实例
仍在运行且 `MainPID` 没变（219 没有 `NRestarts`），发现被 `Restart=` 重新拉起也算失败。发布前的版本记在
`/data/<项目>/.rollout-prev`，发布或回滚成功、或退回后删除；`--restart` 不换版本，不动它。worker 必须先于 api，见
[queue.md](queue.md) 的"发布顺序"。实测一次约 10–12 秒。同时只允许一个 `rollout.sh`（`flock`）；在 tmux/screen 里执行：
ssh 断开会中断脚本，已提交给 systemd 的操作会继续，重跑脚本时会先收敛实例状态。`systemctl stop` 打印的
"can still be activated by <项目>-api.socket" 是 systemd 的正常提示。

**失败时自动退回**：新 worker、新 api 起不来，或新 api 在观察期内退出，脚本停掉新实例，把 `current`（发布时还有 worker）
切回原版本，在线实例一直在服务。必须切回：兜底拉起、崩溃重启、开机启动的都是 `current` 指向的版本。上次发布中断过时
（`.rollout-prev` 还在），退回目标是中断前的版本，而不是中断时已经切过去的 `current`。

**回滚**：`rollout.sh --rollback v1.2.2`，跳过迁移，顺序是切换 `current` → api → worker（与发布相反：仍在线的新 api 入队的任务
不能交给旧 worker）。不能不带参数重跑旧版本：旧二进制执行 `migrate up` 时数据库已在新版本，旧二进制里没有这个迁移文件，
golang-migrate 直接报错。前提是迁移遵守 expand/contract，旧代码能跑在新表结构上。

**重启**：`rollout.sh --restart` 不换版本换一个 api 进程。不要用 `systemctl restart <项目>-api@1`：单实例 restart 是先停后起，
请求不会失败，但要在队列里等排空 + 初始化的时间。

**子命令**（`staff create`、`queue cancel-orphans`）：`/data/<项目>/bin/app-cmd staff create -username root`，以项目用户执行
`/data/<项目>/current/api`，env 文件逐行 `export`，不经 shell 求值，输出和退出码直接回到终端。

**首次部署**：全机一份的只做一次，`install.sh` 不改全机配置，只检查和提示（CentOS 7 装 `sysctl/90-somaxconn.conf`；
OpenResty 的 `nginx.conf` 在 http 块里 `include conf.d/*.conf;`；Alloy 的 `host.alloy`）。每个项目用下文"发布脚本"的
`release.sh --install`：`install.sh <版本>` 建用户、目录、单元、`app.env`，装网关和 Alloy 片段，然后 `current` → 迁移 →
worker（等 `/healthz`）→ `<项目>-api.socket`、`<项目>-api@1`（等 READY、`/readyz`）→ reload OpenResty；之后一律用 `rollout.sh`。
**不要在发布中 stop/restart `<项目>-api.socket`**：会关闭 systemd 持有的 fd，`Requires=` 连带停止实例；改端口是维护操作（停实例
→ 重新渲染、替换 socket 和 `app.env` → `daemon-reload` → 启动），期间服务中断。

**发布脚本**：本机的 `deploy/baremetal/release.sh` 构建、上传，再调目标机器上的 `install.sh` 或 `rollout.sh`（ssh 到 root，
或者免密 sudo）：

```bash
deploy/baremetal/release.sh --host <ssh 目标> --rendered rendered-myshop --install   # 首次部署；改了渲染结果时也带上
deploy/baremetal/release.sh --host <ssh 目标> --rendered rendered-myshop             # 之后每次发布：只换二进制
    [--version <版本>] [--arch amd64|arm64] [--keep 5] [--install --skip-gateway]
```

- **构建**：后台前端（`pnpm build`，不启用后台时跳过）→ `api`、`worker`（`linux/<arch>`、`CGO_ENABLED=0`、`-trimpath`，
  版本号经 `-ldflags` 注入日志的 `service_version`）。版本默认 `git describe --tags --always`，已跟踪文件有未提交的改动时拒绝，
  显式给 `--version` 才放行（未跟踪的渲染目录不算）；
- **上传**：解到 `releases/<版本>.upload` 再换名，中断不会留下半个版本。已部署时这个版本正在使用（`current` 或
  `.rollout-prev`）则拒绝覆盖，换个版本号；首次部署中途失败后重跑可以覆盖（没有实例在服务）；
- **`--install`**：上传渲染目录到 `/tmp/<项目>-install`，执行其中的 `install.sh`。没部署过：安装并首次启动。第一次执行时
  `app.env` 还不存在，`install.sh` 放好骨架（`root:<项目>`、640）后停下：到服务器上填好，原样重跑同一条命令。部署过：同步文件
  （单元、`bin/`、网关、Alloy；不覆盖 `app.env`；运行中的 `<项目>-api.socket` 不替换，改端口是下面的维护操作），再 `rollout.sh`；
- **`--skip-gateway`**（只和 `--install` 一起用，透传给 `install.sh`）：不碰网关——不写 `conf.d/<项目>.conf`、
  `lua/<项目>_auth.lua`、`00-default.conf`，不检查证书，不 `openresty -t`、不 reload。网关由别人维护，或者在服务器上手工改过、
  不想被渲染结果覆盖时用。不带它时，服务器上和渲染结果不同的网关文件会被覆盖（先备份，`openresty -t` 不通过就恢复，通过后
  备份删除），所以网关配置以本机的渲染目录为准；
- **只同步文件**：已部署、版本就是当前版本时，`--install` 不构建、不上传、不 rollout，只执行 `install.sh` 同步渲染出的文件
  （发布后单独改了网关配置、单元等）；不带 `--install` 时拒绝；
- **不带 `--install`**：`rollout.sh <版本>`，没部署过时拒绝；本来就不碰网关；
- **清理**：成功后 `releases/` 只保留最近 `--keep` 个，`current` 和退回目标不删。

`install.sh [--skip-gateway] [<版本>]` 可以重复执行，不带版本时只同步文件。它检查：端口没被占用、`app.env` 没有 `<...>` 占位符、没有单元里设定的键、
`HTTP_ADDR` 等地址和 socket 一致、`DB_DSN` 不为空（空着的其它项只提示，必需项缺失时进程启动失败，日志写明缺哪一项）、
证书文件存在。网关：OpenResty 的命令在 `<gateway-dir>/nginx.conf` 存在时是 `openresty -p <gateway-dir>/ -c nginx.conf`，
否则是 `openresty`，`OPENRESTY` 环境变量可以覆盖。首次启动的任一步失败，停掉失败的单元（否则 `Restart=` 一直重试），
带上最后几行日志退出；修好后带同一个版本重跑。实测（xw-test，CentOS 7 / systemd 219，独立的 OpenResty master 和 Postgres）：
首次部署（含 `app.env` 缺项失败后重跑）、两次发布（其中一次带 `--install`）、网关配置写错被 `openresty -t` 拦下并恢复、
配置变更触发 reload、回滚、清理旧版本；发布和回滚期间经网关持续请求 843 次，全部正常返回。`--skip-gateway` 的首次部署和
已部署后的发布：网关目录始终没有被创建。

**故障**：

| 情况 | 结果 | 处理 |
|---|---|---|
| 迁移失败 | 实例都没动 | 修迁移后重跑 |
| 新 worker 起不来 | `current` 和 worker 切回原版本，api 都没动 | 查 `journalctl -t <项目>-worker`；修复后重跑 |
| 新 api 初始化失败、依赖一直不可用（`TimeoutStartSec=60` 内没有 READY）、观察期内退出 | 新实例被停掉，`current`（发布时还有 worker）切回原版本，在线实例继续服务 | 查 `journalctl -t <项目>-api-<1/2>` |
| socket 地址与配置不符、fd 数量与后台是否启动不一致 | 新实例启动失败，同上 | 对照 `<项目>-api.socket` 的 `ListenStream=` 与 `HTTP_ADDR`、`HTTP_ADMIN_ADDR` |
| api 进程崩溃 | 崩溃那一刻在途的请求失败；之后的连接不被拒绝，在 socket 队列里等待：1 秒后 systemd 重启进程，初始化和依赖检查通过后开始处理 | 无需处理 |
| 没有实例在 accept（崩溃循环、依赖一直不可用） | 请求挂起到网关 `proxy_read_timeout`（30s）才失败，不会快速失败；网关连接数随之累积 | 尽快恢复一个实例；崩溃循环的实例要显式 stop 或回滚 |
| worker 被 `kill -9` | 崩溃时 `running` 的任务 1 小时后由 river 的 rescuer 救回重试 | 等 rescuer，不手工改任务状态 |
| 误停 `<项目>-api.socket` | `Requires=` 连带停止实例，服务中断 | `systemctl start <项目>-api.socket <项目>-api@<在线实例>` |

前置：Postgres 版本按 [database.md](database.md) 的"选型"；`HTTP_TRUSTED_PROXY=true`；配置 Redis（交接期间两个
进程各自按内存计数限流）；数据库连接数按两个 api 实例 + worker 计算（交接期间短暂并存，一般十余秒）；Alloy 的运行用户加入
`systemd-journal` 组。
SELinux enforcing 的机器上未验证：若 OpenResty 以 `httpd_t` 受限运行，需要 `setsebool -P httpd_can_network_connect 1`。
Alloy 在 CentOS 7 上读 systemd 219 的 journald 未验证，部署前单独确认；不行就改用 rsyslog 或 filebeat 采集日志。

### 网关鉴权

按业务模块拆出独立部署的服务、或同一个网关后面有其它语言的后端需要识别前台用户时才开；单体部署用默认的
`USER_AUTH_MODE=session`。机制和契约见 [auth.md](auth.md) 的"网关鉴权"。

- **渲染**：`render.sh --internal-port <端口>` 生成 api 的内部端口（socket 的 `ListenStream=`、`app.env` 的
  `HTTP_API_INTERNAL_ADDR`，两个实例共享，和前台端口一样按地址认领）、网关的 `/_auth` 子请求和 `access_by_lua`、带
  `auth` 字段的访问日志格式（`<项目>_trace_json_auth`，前台用它）。渲染出的
  `openresty/lua/<项目>_auth.lua` 装到 `/data/apigateway/lua/`；
- **Lua 做什么**：不解析凭据。没有 `Authorization`、`Cookie` 里也没有 `session` 子串时匿名放行（弱检测，见 auth.md），否则
  把两者原样转给校验端点，由它按
  `httpserver.ParseCredential` 取凭据；主请求的请求头不改，CSRF 检查和失效时清 cookie 由后端做（见 [auth.md](auth.md) 的
  "网关鉴权"）。会话 cookie 的名字只在 Go 里定义，网关配置不用跟着改；
- **拆出去的服务**（没有 user 模块，只有 platform 的网关识别器）也要配 `HTTP_PUBLIC_BASE_URL`（有前台识别器时必填，漏配启动
  失败）和与 user 服务相同的 `HTTP_SESSION_COOKIE_ORIGINS`：它自己识别会话 cookie、做 CSRF 检查和清 cookie；
- **密钥**（ES256/P-256）：`openssl ecparam -name prime256v1 -genkey -noout -out k.pem`，私钥
  `openssl pkcs8 -topk8 -nocrypt -in k.pem -outform DER | base64 | tr -d '\n'` 配到 user 服务的
  `USER_ASSERTION_SIGNING_KEY`（`kid` 配 `USER_ASSERTION_SIGNING_KID`），公钥
  `openssl ec -in k.pem -pubout -outform DER | base64 | tr -d '\n'` 以 `kid:公钥` 配到所有服务的
  `GATEWAY_ASSERTION_PUBLIC_KEYS`。启动时检查：私钥和公钥都是 P-256；user 服务的签名 `kid` 必须在公钥清单里且公钥匹配；
  `USER_AUTH_MODE=gateway` 时必须有公钥清单。同机多个项目时每个项目各生成一对，不能共用（见上文"裸机发布"）；
- **切换顺序**（每一步可以单独回滚，回滚按相反顺序）：
  1. 应用保持 `USER_AUTH_MODE=session`，配好上面的密钥和 `HTTP_API_INTERNAL_ADDR`，发布；
  2. 装网关配置（`openresty -t` 后 reload）。后端仍用会话识别器，断言被忽略，这一步每个带令牌、读身份的请求查两次会话；
  3. 改 `USER_AUTH_MODE=gateway`，发布。

  做反了的后果：先开网关、没配密钥，带令牌的请求全部 503 `auth_unavailable`；先切后端模式、网关没开，读身份的接口收到带令牌
  的请求全部 503 `auth_unavailable`（后端看到 `Authorization` 却没有断言和状态头，判定网关没处理），不会把用户登出；
- **密钥轮换**分三次发布，先让所有验证方认识新密钥：
  1. 所有服务的 `GATEWAY_ASSERTION_PUBLIC_KEYS` 加上新 `kid`，全部发布完成；
  2. user 服务换签名私钥和 `kid`，发布；
  3. 等"断言有效期 30 秒 + 时钟偏差 5 秒 + 最长请求耗时"（一两分钟）后，从所有服务删掉旧 `kid`。

  第 2 步之前查每个实例的 `gateway_assertion_key_info{kid}` 指标都有新 `kid`：漏了的服务对新断言返回 503（不认识的 `kid`
  是服务端的问题，不返回 401、不让客户端清令牌）。私钥泄露时顺序不变、不等待：加新公钥 → 切签名私钥 → 立即删旧公钥；
- **故障表现**：user 服务不可用、查会话失败时带令牌的请求 503 `auth_unavailable`，不带令牌的请求不经过子请求。客户端持有
  令牌时所有请求都带它（`api/openapi.yaml` 的"登录与令牌"），所以 user 服务不可用时已登录用户的所有请求都 503，未登录
  用户不受影响。
  内部端口按客户端 IP 限流（与前台分开计数，额度相同），被限流时网关把 429 原样回给客户端。前台端口和内部端口都只能让
  网关连到（绑 127.0.0.1 或内网地址）：能直连的人可以伪造断言制造 503 和错误日志；
  网关自己返回的 503 不带 CORS 头（网关不知道应用的 CORS 名单），跨域的浏览器只看到网络错误，按客户端约定保留令牌重试；
- **验证**：`deploy/baremetal/gatewaytest` 在真实的 OpenResty 容器里跑渲染出的配置（`make test-integration`）。

## 版本固定

同一个版本出现在多处时，`scripts/check-versions.sh` 以一处为准校验其余各处：
Go（以 `go.mod` 为准：CI 的 `setup-go` 一律写 `go-version-file: go.mod`，不自己写版本，
否则只写 major.minor 时会用到 runner 缓存的旧补丁版本；`deploy/Dockerfile` 的 golang 镜像按 major.minor 校验，
构建阶段设 `GOTOOLCHAIN=auto`，镜像里的 Go 低于 `go.mod` 时自动下载对应的工具链，补丁版本不用改镜像标签）、govulncheck / golangci-lint（以 `Makefile` 为准，golangci-lint
还要和生成器夹具测试 `tools/gen/fixture_test.go` 里的一致）、
Postgres 镜像（以 compose 为准）、Node 主版本（以 `web/admin/package.json` 的 `engines` 为准）、
pnpm（以 `packageManager` 为准），并要求后台前端的客户端生成器写确切版本。找不到应有的版本号、或者写成 `latest`，同样会失败。
oapi-codegen、lefthook 由 `go.mod` 的 `tool` 指令固定；本地的 golangci-lint 由 `Makefile`
用 `go run` 固定版本运行（第一次要编译约 1 分钟）。不用 `@latest`：版本漂移会让 CI 因为
上游发版而变色，与本仓库的改动无关。

依赖升级由 dependabot 每周合并成一个 PR（`.github/dependabot.yml`），覆盖 Go 模块、
GitHub Actions、后台前端（`web/admin`）的 npm 依赖和 Dockerfile 里的镜像，不提议 3 天内刚发布的
版本。Go 版本、Node 镜像的主版本、
compose 里的 postgres 镜像不交给 dependabot：它写在多处，要人一起改（postgres 跨大版本
还要处理数据目录升级）。dependabot 之外，`make upgrade` 可以随时在本地做同样的兼容升级。

### 依赖升级

- `make outdated`（`scripts/outdated.sh`）只读，列出所有能升级的版本：Go 直接依赖（标出发布
  日期，冷却期内的标"冷却中"）、Go 工具链、`Makefile` 固定的两个工具、后台前端依赖、镜像，
  每项附 changelog 链接；
- `make upgrade`（`scripts/upgrade.sh`）只做兼容范围内的升级：Go 直接依赖升到同一主版本内
  的最新版（跳过发布不满 3 天的，和 dependabot 一致，`COOLDOWN_DAYS` 可改），后台前端在
  `package.json` 的范围内 `pnpm update`（pnpm 按 `pnpm-workspace.yaml` 的 `minimumReleaseAge`
  跳过刚发布的版本）；然后 `go mod tidy`、`go generate ./...`，跑 `go build`/`vet`/`test` 和前端
  的 `typecheck`/`lint`/`test`，最后列出每项"旧版本 → 新版本 + changelog 链接"。开始前要求
  `go.mod`、`go.sum`、`web/admin/package.json`、`pnpm-lock.yaml` 没有未提交的改动，检查失败时
  打印放弃这次升级的命令；
- 跨大版本、Go 工具链、`Makefile` 固定的工具、镜像不自动升：它们写在多处或可能不兼容，按上面
  "版本固定"一起改，改完跑 `make check-versions`。

**看 changelog 是升级的一部分，不是可选项。** 对 `make upgrade` 列出的每一项（以及手动升级的
每一项），读当前版本到新版本之间的 changelog / release notes，逐条归到下面三类：

1. **不兼容变更、废弃的 API、行为变化**：查本项目是否用到，用到就在同一个改动里改掉；
2. **新特性、性能优化、安全修复**：判断能不能用来替换本项目手写的实现、简化代码、改善性能
   或安全性（例如 river 新的任务选项、pgx 的新能力、oxlint 新规则、vite 的构建优化）。改动小、
   收益明确的，在同一个改动里采用并补测试；改动大或需要取舍的，写进 `docs/proposals/` 或列给
   用户决定，不要顺手做大改；
3. **和本项目无关的**：不处理。

数据库驱动、river、testcontainers 这类和 Postgres 打交道的依赖升级后，还要跑
`make test-integration`。汇报时逐项写：升了什么、changelog 里和本项目相关的要点、采用了
什么、建议了什么。dependabot 的周 PR 合并前同样按这三类过一遍。

postgres 18 起官方镜像的 `PGDATA` 是 `/var/lib/postgresql/<大版本>/docker`，数据卷挂在
`/var/lib/postgresql`（挂在旧的 `.../data` 上容器会拒绝启动）。旧大版本的数据卷**不会**报错：
17 的集群文件在卷根目录，18 只看 `18/docker`，会静默初始化一个空库，看起来一切正常但数据
都不见了。所以升级前必须先处理旧卷：本地开发 `docker compose down -v` 后重建；有数据的环境
用 `pg_upgrade` 或 `pg_dump` / 恢复迁移。

## CI

`.github/workflows/ci.yml`：

| job | 内容 |
|---|---|
| test | vet、golangci-lint（两者都带 `integration`、`genfixture` tag，见 `.golangci.yml` 的 `run.build-tags`）、`shellcheck -x scripts/*.sh`、govulncheck、`make actionlint`（workflow 文件）、`go mod verify`、生成代码一致性（`go generate ./...` 后，各模块 `httpapi/oapi`、`adminapi/oapi` 的 `api.gen.go` 和 `web/admin/src/api/meta.gen.ts` 不能有改动）、tidy 一致性、`go test ./...`（含架构测试）、`scripts/check-docs.sh`、`scripts/check-versions.sh`、构建 |
| integration | `go test -tags=integration ./...`，testcontainers 起真实 Postgres；先装后台前端依赖（升级工具和删除执行器的集成测试要重新生成前端） |
| gitleaks | 密钥泄露扫描：`make gitleaks`（开源 CLI，版本固定在 Makefile；不用 gitleaks-action，它对组织账号要求付费许可证） |
| openapi-lint | redocly 校验 spec |
| docker-build | api / worker 镜像能构建 |
| compose-integration | 起完整栈，等 api `/readyz` 与 worker 健康；按 `starter-removed.yaml` 跑 starter 通用冒烟（`scripts/ci-staff-smoke.sh`：CLI 建管理员、登录、改密、员工与角色、操作日志；worker 启动时执行 user 清理任务），再跑项目的 `project/ci/smoke.sh`（存在时） |

`.github/workflows/modules.yml`：只在 `internal/**`、`api/**`、`web/admin/src/**`、
`web/admin/scripts/**`、`tools/starter/**`（删除演练的执行器）、`tools/internal/**`（模块和归属的解析）变化时跑 `scripts/check-module-removal.sh`（约 1 分钟）。它先装好后台前端的
依赖：演练删掉模块的后台页面后，先重新生成前端的派生文件（API 类型、路由树），再跑 `go test` 和类型检查；
没装依赖时按锁文件安装（`tools/starter` 的 `regenerateAdmin`，升级流程也用它），不会跳过前端。

`.github/workflows/admin-web.yml`：后台前端的检查和 compose 栈上的端到端测试，只在
`web/admin/**`、`api/admin.yaml`、`internal/modules/*/adminapi/**`、`internal/modules/*/domain/**`、
`internal/platform/httpserver/`、`deploy/` 等路径变化时运行（见 [admin.md](admin.md) 的“检查”）。
新增带后台页面的模块时，把它加进触发路径。

`.github/workflows/generator.yml`：生成器的夹具 CI（见 [generator.md](generator.md) 的“夹具与 CI”），
在仓库的临时副本里用 `tools/gen/testdata/` 的每份夹具和两份示例生成代码，再跑检查；按编号分成 7 片
并行，每片上限 25 分钟。
`tools/gen/**`、`tools/internal/**`（生成器从代码推导模块信息的共享包）、提供前台登录检查的 `internal/modules/user/module.go`、生成代码依赖的公共包和前端零件（`internal/platform/postgres/`、
`internal/platform/httpserver/`、`web/admin/src/lib/`、`web/admin/src/components/` 等，以工作流里的
`paths` 为准）、两份 spec、`.golangci.yml` 变化时运行，另外每周一定时跑一次。各分片共用 `warm-cache`
job 准备的缓存（Go 依赖、编译结果、golangci-lint 及其分析缓存），`go.sum` 和 `Makefile` 不变时直接命中。

`.github/workflows/guard-rules.yml`：PR 改动了检查规则时，要求 `rule-change` 标签和
"规则变更说明"（见 [workflow.md](workflow.md)）。

所有工作流共用的设置，新增工作流时照做：

- 顶层 `permissions: contents: read`，需要更多权限的 job 单独声明（如 gitleaks 的
  `pull-requests: read`）；
- `actions/checkout` 一律 `persist-credentials: false`：没有 job 需要推送，token 不留在
  `.git/config` 里给后续步骤（`npx`、`pnpm install` 的依赖脚本、`go run` 的工具）读到；
- 每个 job 设 `timeout-minutes`，卡住的 job 不跑满默认的 6 小时；
- `concurrency` 按工作流和 PR 分组，同一个 PR 连续推送时取消旧的运行，main 上的推送都跑完；
- action 用主版本 tag（如 `@v7`），由 dependabot 升级；
- `ci.yml` 不对纯文档改动加 `paths-ignore`：`scripts/check-docs.sh` 在其中检查文档引用的路径和
  标识符，跳过会让坏引用直接进 main。确实要省时间，先把文档检查拆成不带 `paths-ignore` 的独立 job。

本地 `make ci` 复现 test job，要求改动已经提交（它检查 `go.mod` 和生成代码是否已提交）。
改了 `api/openapi.yaml` 或 `api/admin.yaml` 后跑 `make generate`，把生成的文件一起提交。
