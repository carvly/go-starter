# billing：支付渠道的开通与配置

每个支付渠道要在四处配好才能卖：**外部平台**（开通能力、拿凭证、填通知地址）、**服务端环境变量**、**我们的后台**（商品与
上架项）、**客户端**。本文按渠道列出每处要做什么和怎么验收；渠道的业务规则（查单、退款、通知处理）见
[billing.md](billing.md) 的"支付渠道"和"Apple 自动续费订阅"。外部平台的规则以各自的官方文档为准，每节末尾给出了依据。

凭证（密钥、AppKey、Token）只写进部署环境（`app.env` 或 compose 同级的 `.env`），不写进仓库和文档。

## 通用

- **启用**：每个渠道的变量全部不配时渠道不启用；配了任何一项就要配齐，格式不对或缺项时 api 和 worker 都起不来。变量的
  格式说明在 `configs/.env.example`，compose 部署时 `deploy/docker-compose.yml` 的 `x-billing-channel-env` 已经把它们传给
  api 和 worker。
- **改完重启 api 和 worker**：两个进程都用渠道（worker 查单、关单、确认发货、处理通知）。裸机部署的
  `deploy/baremetal/rollout.sh --restart` 只换 api 进程，还要 `systemctl restart <名字>-worker`。
- **通知地址**：都是 `https://<API 域名>/v1/billing/notify/<渠道>`，要从公网访问得到、不需要登录：

  | 渠道 | 编码 | 能卖 | 端 | 通知地址填在哪 |
  |---|---|---|---|---|
  | 微信支付 | `wechatpay` | 会员卡 | web、android、harmonyos（iOS App 不能用） | `WECHATPAY_NOTIFY_URL`，下单时带给微信 |
  | 支付宝 | `alipay` | 会员卡 | web（微信内除外）、android | `ALIPAY_NOTIFY_URL`，下单时带给支付宝 |
  | 小程序虚拟支付 | `wechatxpay` | 会员卡 | `wechat-miniprogram`（iOS 上走 Apple 支付） | 小程序后台「消息推送」 |
  | Apple | `apple` | 订阅 | ios | App Store Connect 的 Server Notifications V2 |

- **支付方式由服务端选**：客户端不传支付场景，只带 `X-Client-Platform`、`X-Client-OS`（网页、小程序必须带，没带时商品
  列表和下单返回 400 `client_os_required`），浏览器自动带的 User-Agent 用来识别是不是在微信里。服务端按这些推出支付环境
  （电脑浏览器、手机浏览器、微信内网页、App、小程序），每个渠道在每个环境里用哪个场景见下面各节；在当前环境付不了的渠道
  不出现在商品列表里，下单返回 400 `payment_scene_unavailable`。
- **默认渠道**：客户端没有声明渠道时，各端默认用全部已启用的渠道（付不了的自动排除）；只想让某个端少展示几个渠道时才配
  `BILLING_DEFAULT_CHANNELS`，格式是 `平台:渠道|渠道,平台:渠道`，例如 `web:wechatpay`。
- **后台**：先建商品（会员卡填级别和时长，订阅填级别），发布后给它加上架项。上架项是"这个商品在某个渠道、对哪些端怎么卖"：
  渠道、价格（我方定价的渠道必填；Apple 是渠道定价，填的是参考价）、可见范围（端、系统、版本）、渠道商品标识
  （Apple 的产品 ID、虚拟支付的道具 ID，表单里会提示）、上下架时间。iOS App 只能卖 Apple 订阅，微信支付、支付宝的上架项
  不要对 ios 可见（配错时服务端也按不可购买处理）。可见范围里的"系统"对网页、App、小程序都生效：只想限定小程序时同时选
  端；全选等于不限，不如不选（小程序开发者工具的系统是 `devtools`，没选它在开发者工具里看不到）。
- **币种**：微信支付、支付宝、小程序虚拟支付只收人民币，`BILLING_CURRENCY` 保持默认的 `CNY`。
- **客户端**：购买的调用顺序见 `/docs` 里 billing 的"购买商品"场景；下单响应的 `client_payload` 按渠道不同，原样交给对应
  的 SDK。

## 微信支付（`wechatpay`）

APIv3 直连商户。每种支付场景用一个 appid：`native`（电脑网页扫码）、`h5`（手机浏览器）、`jsapi`（微信里打开的网页）、
`app`（App）。

**微信支付商户平台**（pay.weixin.qq.com）

1. 申请商户号，在「产品中心」开通要用的产品：Native 支付、H5 支付、JSAPI 支付、APP 支付。
2. **把每个场景用的 appid 关联到商户号**：「产品中心 - AppID 账号管理 - 关联 AppID」提交后，到对应的公众平台（服务号）或
   开放平台（移动应用）确认。没关联时下单报 NO_AUTH。JSAPI 的 appid 必须是已认证的服务号，就是用户登录用的
   `WECHAT_MP_APP_ID`；App 支付的 appid 是开放平台移动应用，就是 `WECHAT_APP_APP_ID`。
3. JSAPI：「产品中心 - 开发配置 - 支付授权目录」添加发起支付的网页所在目录（`https://` 加已备案的域名，以 `/` 结尾，最多
   5 个，只配到域名时只校验域名）。没配时调起支付报"当前页面的 URL 未注册"。取 openid 用的网页授权域名在公众平台配置，
   属于服务号登录（见 `internal/modules/user/docs/user.md`）。
4. H5：在商户平台配置 H5 支付域名。
5. 「账户中心 - API 安全」：设置 APIv3 密钥，申请商户 API 证书（拿私钥和证书序列号），开通**微信支付公钥**（拿公钥 ID 和
   公钥）。本渠道只支持微信支付公钥验签，不支持平台证书。

**环境变量**：`WECHATPAY_MCH_ID`、`WECHATPAY_API_V3_KEY`、`WECHATPAY_PRIVATE_KEY`、`WECHATPAY_CERT_SERIAL`、
`WECHATPAY_PUBLIC_KEY_ID`、`WECHATPAY_PUBLIC_KEY`、`WECHATPAY_APP_IDS`（如 `native:wx...,jsapi:wx...`，只列出的场景可用）、
`WECHATPAY_NOTIFY_URL`。可选 `WECHATPAY_BASE_URL`（切备用域名）。

**后台**：上架项选"微信支付"，填价格，可见范围选 web、android。

**客户端**：服务端按环境选场景：电脑浏览器和 PC 版微信是 `native`，用 `code_url` 生成二维码；微信外的手机浏览器是 `h5`，
跳转 `h5_url`（5 分钟有效）；手机微信里的网页是 `jsapi`，把参数交给 WeixinJSBridge（要求用户用服务号登录过）；Android、
鸿蒙 App 是 `app`，交给 OpenSDK。`client_payload` 带 `scene`，客户端按它调起。场景没在 `WECHATPAY_APP_IDS` 配 appid 时，
这个环境里微信支付不可用。

**验收**：本渠道没有沙箱配置，用最低金额真实支付：支付后订单入账、会员到账；再在我们的后台退款，确认退款成功、时长收回。

依据：[JSAPI 支付开发接入准备](https://pay.weixin.qq.com/doc/v3/merchant/4015423216)、
[配置 JSAPI 支付授权目录](https://pay.weixin.qq.com/doc/v3/merchant/4013287088)。

## 支付宝（`alipay`）

开放平台老网关，公钥模式 RSA2。三种场景共用一个应用：`page`（电脑网站）、`wap`（手机网站）、`app`（App）。

**支付宝开放平台**（open.alipay.com）

1. 创建网页/移动应用，拿到 APPID；把应用绑定到商家平台账号。
2. 「开发设置 - 接口加签方式」选**公钥**模式（RSA2）：用密钥工具生成应用私钥和应用公钥，上传应用公钥，拿到**支付宝公钥**。
   本渠道不支持证书模式。
3. 「开发设置 - 应用网关」按开放平台要求填公网可访问的地址；我们每次下单都会带上 `ALIPAY_NOTIFY_URL`。
4. 商家平台「产品中心」开通电脑网站支付、手机网站支付、APP 支付（按 `ALIPAY_SCENES` 要用的）。网站支付要求企业或个体户、
   网站能访问且已 ICP 备案。
5. 记下收款账号的 PID（2088 开头）。

**环境变量**：`ALIPAY_APP_ID`、`ALIPAY_PRIVATE_KEY`（应用私钥）、`ALIPAY_PUBLIC_KEY`（支付宝公钥，不是应用公钥）、
`ALIPAY_SELLER_ID`（PID）、`ALIPAY_SCENES`、`ALIPAY_NOTIFY_URL`；开通了 `page` 或 `wap` 时还要 `ALIPAY_RETURN_URL`（付完或
中途退出后跳回的页面）。可选 `ALIPAY_GATEWAY`。

**后台**：上架项选"支付宝"，填价格，可见范围选 web、android。

**客户端**：服务端按环境选场景：电脑浏览器是 `page`、微信外的手机浏览器是 `wap`，都跳转返回的 `url`；Android App 是
`app`，把 `order_string` 交给支付宝 SDK。微信里（含 PC 微信）付不了支付宝；鸿蒙 App 的支付宝支付未核实，暂不可用。

**验收**：可以先用开放平台的沙箱：`ALIPAY_GATEWAY` 改成沙箱网关（地址以开放平台沙箱页面为准），APPID、密钥、PID 一并换成
沙箱应用的；再用正式应用最低金额真实支付并退款。

依据：[电脑网站支付接入准备](https://opendocs.alipay.com/open/270/01didh)、
[手机网站支付快速接入](https://opendocs.alipay.com/open/203/105285)。

## 小程序虚拟支付（`wechatxpay`）

小程序里卖虚拟商品（会员）必须用它，不能用微信支付。道具直购，只卖会员卡。iOS 上微信把它转到 Apple 支付。

**微信公众平台**（mp.weixin.qq.com，小程序的后台）

1. **开通**：小程序已认证，主体是企业、事业单位或个体工商户。左边栏「虚拟支付」签协议、提交资料（审核 1–7 个工作日），
   账户验证、扫码签约后约 1–2 个工作日开出新的商户号。
2. **虚拟支付 - 基础配置**：记下 OfferID、沙箱 AppKey、现网 AppKey。
3. **iOS**：配置小程序简称，并在「虚拟支付 - 基本配置」开通苹果 IAP 支付（这是虚拟支付后台里的开关，不是 App Store
   Connect，和 `APPLE_IAP_*` 无关）。没开时 iOS 拉起支付提示"当前商户尚未开启 iOS 支付"。用户要 iOS 15 以上、微信 8.0.68
   以上、中国大陆 App Store 账户，单价最低 1 元。
4. **虚拟支付 - 道具管理**：每个在售的会员卡建一个道具，记下道具 ID 和价格，发布。发布后要等几分钟到半小时才能下单（未发布
   报 -15010，刚发布报 -15014）。道具 Android、iOS 通用。
5. **开发管理 - 消息推送**：URL 填 `https://<API 域名>/v1/billing/notify/wechatxpay`（http 只能用 80 端口），加密方式选
   **安全模式**，数据格式选 **JSON**；Token 和 EncodingAESKey 与环境变量一致。**先让服务带着配置启动再提交**，提交时微信会
   先发一次 GET 校验。

一个小程序只有一个推送 URL，推送里带着环境（沙箱或现网），服务只接受与自己的 `WECHATXPAY_SANDBOX` 一致的。所以一个小程序
同一时间只能对接一个部署：上线前可以指向测试环境，上线时改到生产；上线后还要测，就另用一个开通了虚拟支付的小程序。

**环境变量**：`WECHATXPAY_OFFER_ID`、`WECHATXPAY_APP_KEY`（与沙箱开关对应的那套 AppKey）、`WECHATXPAY_SANDBOX`
（`true` 沙箱 / `false` 现网）、`WECHATXPAY_PUSH_TOKEN`、`WECHATXPAY_PUSH_AES_KEY`（43 个字符）。还要配同一个小程序的登录
`WECHAT_MINI_APP_ID`、`WECHAT_MINI_SECRET`，否则启动失败。

**后台**：上架项选"小程序虚拟支付"，**价格和道具价格完全一致**（不一致时客户端报 -15013），填道具 ID，可见范围选
`wechat-miniprogram`。一个道具只对应一个上架项。iOS 上单价低于 1 元下单返回 `payment_amount_too_low`。退款不能在我们的
后台发起：到小程序后台「虚拟支付 - 交易订单」退，iOS 订单由用户向 Apple 申请，结果都由推送自动记账。

**客户端**：请求头带 `X-Client-Platform: wechat-miniprogram` 和 `X-Client-OS`（原样上报 `wx.getDeviceInfo().platform`，
服务端把 `ohos`、`mac` 当作 `harmonyos`、`macos`；服务端靠它区分 iOS）；下单前 `wx.login`，把 code 作为
`wechat_login_code` 提交；`client_payload` 原样传给 `wx.requestVirtualPayment`。拉起失败（取消、-15007 等）时重新
`wx.login`、换一个 Idempotency-Key 重新下单。

**验收**

1. **沙箱**（沙箱 AppKey，`WECHATXPAY_SANDBOX=true`）：只能在**开发者工具**里用开发版或体验版测，真机会被微信拦截（提示
   PAYMENT_ILLEGAL_IN_SANDBOX），正式版报 -15011。开发者工具报的系统是 `devtools`，按其它系统处理，沙箱
   里可以下单（服务端沙箱不接受 iOS，Apple 支付没有沙箱）。验证签名、拉起支付、推送入账与确认发货、查单。
2. **现网**（现网 AppKey，`WECHATXPAY_SANDBOX=false`，重启 api 和 worker）：体验版真机，用低价道具真实支付。Android 测完在
   小程序后台退款，确认推送收回时长；iOS 最低 1 元，退款只能由用户向 Apple 申请，顺带验证退款问询和退款推送。测完下架
   测试商品、删掉或改掉低价道具。

依据：[虚拟支付：企业、个体户](https://developers.weixin.qq.com/miniprogram/dev/platform-capabilities/business-capabilities/virtual-payment.html)、
[使用 AI 工具快速接入小程序虚拟支付](https://developers.weixin.qq.com/miniprogram/dev/wxcloudservice/wxcloud/guide/wechatpay/ai-virtualpayl-person.html)（沙箱限制、iOS 条件、常见错误）、
[wx.requestVirtualPayment](https://developers.weixin.qq.com/miniprogram/dev/api/payment/wx.requestVirtualPayment.html)。

## Apple 自动续费订阅（`apple`）

iOS App 里卖订阅，只走 Apple。

**App Store Connect**

1. 签好付费 App 协议（「协议、税务和银行业务」）。
2. 建**一个**订阅组，组内订阅的级别顺序必须和商品的 `level` 一致（最高的订阅对应最高的级别），每个订阅记下产品 ID。家庭共享
   按订阅逐个决定是否打开。
3. 「用户和访问 - 集成 - App 内购买项目」生成 API 密钥，记下 Issuer ID、Key ID，下载 `.p8` 私钥（只能下载一次）。
4. 记下 App 的 Bundle ID 和 Apple ID（数字）。
5. 「App 信息 - App Store 服务器通知」的生产和 Sandbox 地址都填 `https://<API 域名>/v1/billing/notify/apple`，版本选 V2。
6. 从 Apple PKI 页面下载 Apple Root CA（`.cer`，DER 格式）。

**环境变量**：`APPLE_IAP_ISSUER_ID`、`APPLE_IAP_KEY_ID`、`APPLE_IAP_PRIVATE_KEY`（`.p8` 转成 base64 PKCS#8 DER，命令见
`configs/.env.example`）、`APPLE_IAP_BUNDLE_ID`、`APPLE_IAP_APP_ID`、`APPLE_IAP_ROOT_CA`（base64 DER）、
`APPLE_IAP_ENVIRONMENT`（`production` 或 `sandbox`）。iOS App 里我方发起支付的渠道本来就不可用，不需要配 `BILLING_DEFAULT_CHANNELS`。

**发布顺序**：从没有订阅表结构的版本升级上来、第一次启用时，先执行 expand migration → 全量部署 worker 和 api 但保持 Apple
未启用 → 确认旧 worker 已退出 → 配置 `APPLE_IAP_*` 并发布 → 配置 App Store 通知。这样旧代码可以跑在新表结构上，新任务也不会
在凭据就绪前访问 Apple。执行 down migration（`internal/modules/billing/migrations/0002_create_subscriptions.down.sql`）前必须
停掉新 worker 并排空订阅任务：down 删除订阅来源的时段和 `subscriptions`、`subscription_revocations` 两张表，把受影响用户的会员
快照置为立即到期重算，关闭待支付的 Apple 订单；订单等财务事实保留，但旧结构表达不了的"金额未知"退款会删除，不能拿 0 或虚构
金额冒充。

**后台**：建订阅商品（填级别），上架项选"Apple"，填产品 ID，价格填参考价，可见范围选 ios。

**客户端**：下单拿到 `app_account_token` 和 `product_id`，用 StoreKit 购买时带上 `app_account_token`，把签名交易
`signed_transaction` 提交到 `POST /v1/billing/purchases/apple`；返回 503 时保留未完成交易、稍后重试。

**验收**：用 Sandbox 账号和 TestFlight 做首购、续费、取消、退款与反转；自签 JWS 的测试不能代替。
