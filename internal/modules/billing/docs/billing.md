# billing：商品、订单、权益与额度

事实来源：`internal/modules/billing/`、`internal/platform/payment/`、`internal/app/adapters_billing_user.go`、`api/openapi.yaml`（tag `billing`）

改 billing 模块、接入支付渠道、让业务模块使用额度或档位之前读这篇。

## 现状

已实现渠道无关的核心：商品目录、订单（下单、幂等、入账、查单与关单）、渠道通知收件箱、档位与功能开关、额度账本、
计量计价、权益快照与事件、前台查询和下单接口。支付渠道已接微信支付、支付宝（见下文"支付渠道"），退款、订阅、优惠还没有。
后台（商品、上架项、计量项与费率的维护，订单和额度的查看）也还没有接入面，Service 方法已经就绪。

## 模型

- **发放的来源**（`domain.Source`）：时段、发放计划和一次性的额度桶都记来源（`SourceType`），目前只有订单；以后的订阅计费
  周期、不经支付的授予走同一个发放函数。周期额度桶的来源是发放它的计划（`allowance`）。
- **商品**（`products`）渠道无关，价格不在商品上；`grants` 声明买了得到什么，**权益只由商品决定**，与价格、优惠、
  渠道无关。类型：`subscription`（自动续费，目前没有渠道能卖）、`non_renewing`（月卡）、`consumable`（加油包、充值）、
  `non_consumable`（买断）。发布后（不是 `draft`）编码、类型、计费周期和 `grants` 不能改，要改就新建商品。
- **grant** 三种：
  - `tier`：`{group, level}`，订阅和月卡恰好一项，订阅组就是档位组；
  - `feature`：`{key}`，一次性商品上可以写 `duration`，不写表示永久；
  - `quota`：`{key, amount}`。带 `per`（如 `P1M`）的每个额度周期发一次（`kind=period`，只用于订阅和月卡），
    否则是一次性的一笔：`kind=addon` 可以写 `valid_for`，`kind=topup` 永不过期。
  - `on_refund` 声明退款后怎么处理，有默认值，退款流程接入渠道时生效。
- **上架项**（`product_listings` + `listing_prices`）是"商品在某渠道、对某些端"：价格来源（`merchant` 我方定价 /
  `channel` 渠道定价）、多币种价格、可见范围（平台、宿主系统、版本、地区）、上下架时间。同一渠道商品只有一个上架项。
- **订单**（`orders`）一单一渠道一个商品，金额只来自服务端；按 `(user_id, Idempotency-Key)` 幂等。对外订单号是
  订单 ID 的 Crockford Base32（`domain.OrderNumber`，26 位），也是渠道的商户订单号。`domain.Service.ConfirmPayment`
  在一个事务里把订单改为 `paid` 并按商品发放权益；重复确认同一笔交易什么也不做；订单已被另一笔交易支付过返回
  `ErrPaidByAnotherTransaction`（重复支付，要退款）；金额或币种不一致时不入账，返回 `ErrPaymentMismatch`（告警）；
  关单后才确认的照常入账；确认方的渠道与订单不一致也按 `ErrPaymentMismatch` 处理。
- **到账以渠道为准，本地向渠道对齐**（`internal/modules/billing/domain/service_payment.go`）：通知、查单、关单扫描三条路径
  都走 `ConfirmPayment`，谁先到、到几次都只入账一次。
  - 通知：`POST /v1/billing/notify/{channel}` 读原始请求体交给渠道验签，验签失败不落库；通过的写进收件箱
    `channel_notifications`（`(渠道, NotificationID)` 去重）并在同一事务里入队 `billing_channel_notification`，再按渠道要求应答。
    worker 锁住通知行入账，入账和通知状态一起提交；渠道、金额不符或重复支付记为 `failed`（人工处理，入账在 savepoint
    里回滚），找不到订单交给队列重试，超过 24 小时记为 `failed`；其它错误重试用完（15 次，按 river 默认退避约 35 小时，
    覆盖上面的 24 小时）时把最后的错误记为 `failed`，所以每条通知最终一定是 `done` 或 `failed`。处理完的（`done`）保留 180 天。
  - 查单：客户端轮询 `GET /v1/billing/orders/{id}` 时订单 pending 超过 10 秒，入队 `billing_order_sync`（同一订单 30 秒内
    只查一次）。
  - 关单：`billing_order_sweep` 处理过期的 pending 订单：先查单，已付的入账；渠道里待支付的先在渠道关单（`Closer`），
    再改为 `closed`。关单失败（包括查单和关单之间用户恰好付了款）时这一轮跳过，下一轮重新查单，查到已支付就入账。渠道里
    没有这笔订单、已关闭或渠道已经停用的只关本地订单。
- **能不能买**只在 `offer`（`internal/modules/billing/domain/offer.go`）里判断：可见性、渠道、资格（`purchase_requires`、
  买断已拥有）和相对当前档位的关系，商品列表和下单共用，以后的升级补差价也加在这里。当前有效档位更高时不能买低档位的卡
  （`plan_change_unsupported`）：不管高档位来自另买的卡、升级还是订阅，低档位那段都会被盖住，等当前档位到期后再买。

## 档位与功能开关

- `entitlement_segments` 是有效时段，任何时刻的有效级别 = 覆盖该时刻的时段里最高的级别。不变量是**不改已经过去的
  部分**：不原地改级别；升级、退款收回把 `ends_at` 截到不早于当前时刻，还没开始的时段直接删除；续费只延长 `ends_at`。
  所以任何过去时刻的档位都能复算（计价按用量发生时刻的档位选费率）。
- 月卡：**同档位首尾相接**（新的一段从已有同级时段的最晚结束开始），**不同档位并行**，有效级别取最高。
- `entitlement_states` 是快照：读接口直接读它；改动时段的事务末尾重新计算，级别变化时版本加 1，并在同一事务里发布
  `billing_entitlement_changed`。只因时间流逝的变化（月卡到期）由 `billing_entitlement_sweep` 每分钟按 `valid_until`
  重新计算；还没处理到的，读接口按时段现算。

## 额度账本

- 带 `per` 的额度由周期发放计划（`quota_allowances`）驱动：锚点是开通时刻，第 n 个周期从锚点加 n 个 `per` 开始，按
  `BILLING_TIMEZONE` 的日历算，没有锚点日的月份取月末。开通时立即发第一个周期，之后由 `billing_quota_allowance`
  （每 10 分钟）发放；周期桶按 `(计划, 周期起点)` 唯一，入账路径和定时任务谁先到都只发一次；停机后补发错过的周期。
  年卡按月发放，额度规则与月卡完全相同。
- **每张卡一条计划**，时间范围就是这张卡的档位时段：首尾相接续上的卡有自己的计划，从上一张结束的时刻开始发。商品校验
  要求计费周期是额度周期的整数倍（同为按月计或同为按天计），所以每张卡的最后一个周期正好在卡结束时结束，续卡之间没有
  空档；退款、升级截断某张卡时也只动它自己的时段和计划。
- 额度桶（`quota_buckets`）每笔发放一个。**扣减顺序**：到期早的先扣，永久的最后；同时到期按 `period`、`addon`、
  `topup`；再按发放先后（充值先进先出）。**按用量发生时刻选桶**：只扣发生时可用的桶，23:59 的用量 00:01 才处理，
  仍从当晚到期的桶里扣。
- 桶不够扣的部分记为欠额（`quota_debts`），该用户该 key **任何新桶入账时先按产生先后抵扣**，每次抵扣记一条
  `quota_allocations`（原用量 + 新桶）。同一个 (用户, key) 的扣减、入账、抵扣由事务级 advisory lock 串行。
- 用量（`quota_usages`）按业务方的 `usage_id` 幂等；用量和扣减明细是财务记录，用户注销后保留。

## 计量与计价

计量项（`meters`）定义单位和扣哪种额度；费率（`meter_rates`）只追加：每 `per_units` 个单位扣 `credits` 点，按用量
发生时刻选 `effective_from` 不晚于它的最新一条；计量项设了 `tier_group` 时，用户在发生时刻的档位有专属费率就用专属的。
每笔用量单独向上取整。计量项或费率还没配置时用量事件交给队列重试，补上配置后自动扣减；事件本身不合法时记错误日志后丢弃。

## 业务模块怎么接入

**查（同步只读）**：业务模块在自己的 domain 定义窄端口，由组合根用 `domain.Service` 的 `Available`、`Quote`、
`TierLevel`、`Entitlements` 适配（`internal/app/adapters_billing_<模块>.go`），在开事务之前调用。

**记账（入站事件）**：业务完成后，在业务模块自己的事务里调用自己 domain 定义的端口（如 `UsageRecorder.Record`）。
组合根适配器把它翻译成 `events.UsageRecorded`（kind `billing_usage_recorded`），用 `queue.Inserter.InsertTx` 在同一个
事务里入队；billing 的 worker 计价后扣减。业务模块不 import billing（连 `billing/events` 也不 import），删除 billing 时
只删适配器，业务模块换一个端口实现。规则见 [queue.md](../../../../docs/agents/queue.md) 的"入站事件"。查与扣之间有窗口，
并发请求可能略微透支，透支记为欠额。

**权益变化**：实现 `billing.EntitlementListener`（`HandleEntitlementChanged`），在 `internal/app/modules.go` 里全部模块构造
之后用一行 `billingM.AddEntitlementListener(chatM.EntitlementListener())` 登记。billing 的 worker 逐个调用，任一失败
整体重试；事件携带的是变化后的状态：按 `(UserID, Type, Name)` 记下处理过的最大 `Version`，不大于它的直接丢弃。
`internal/app` 的 `TestBilling_CrossModuleChains` 演示了这两条链路。

## 支付渠道

- **接入方式**：`channel.Defs`（`internal/modules/billing/channel/channel.go`）是已实现渠道的唯一清单，配置校验和运行时的
  注册表都从它推导。每个渠道两步：`Load` 在启动时读并校验自己的配置（环境变量按外部系统命名），`Settings.New` 在
  `billing.New` 里用运行期依赖（`channel.Deps`）构造。渠道按能力实现 `domain.Checkout`（解析支付场景、预下单、查单）、
  `domain.Closer`（关单）、`domain.NotificationParser`（验签、归一化通知、按渠道要求应答）（`internal/modules/billing/domain/channel.go`），
  外部协议放在 `internal/platform/payment/<渠道>`，只做协议、不认识订单。
- **支付场景**：下单时在建订单之前由 `Checkout.ResolveScene` 解析（客户端没声明时渠道按端选默认的），不支持返回
  `payment_scene_unavailable`、不建订单。解析结果存在订单的 `payment_scene` 上，参与幂等比较：同一个 Idempotency-Key 换了
  场景返回 `idempotency_key_reused`，重新预下单时用订单上的场景。
- **调起参数的有效期**：`CreatePayment` 返回参数和有效期（渠道扣掉余量），存在订单的 `client_payload_expires_at` 上。
  过期的参数不再返回给客户端；订单还能支付时，同一个 Key 再调一次下单就重新预下单。订单已过期，或渠道不再接受这个订单
  （`ErrPaymentWindowClosed`：离过期太近、订单号的参数已不能复用）时返回 `order_expired`，客户端换一个 Key 重新下单。
- **币种**：渠道用 `Checkout.Currencies` 声明能收的币种，建上架项时校验价格的币种（微信支付只收人民币）。
- **预下单失败**：`payer_identity_required`（缺付款人在渠道里的身份）原样返回给客户端；其它错误按渠道暂时不可用
  （`payment_unavailable`）处理，用同一个 Key 重试。
- **iOS App 内不能用我方发起的支付卖数字商品**（App Store 规则，对所有 `Checkout` 渠道都成立）：iOS 的上架项不要配这类
  渠道，用上架项的可见范围挡住；`offer` 对 `ios` 端也一律按不可购买处理，作为配置失误的兜底（iOS 上的浏览器是 `web` 端，
  不受影响）。
- **查单与关单**：`QueryPayment` 返回渠道里的状态（不存在、待支付、已关闭、已支付）；关单扫描先查单，只对待支付的调
  `Closer`，渠道里没有这笔订单或已关闭的只关本地订单。用户付款前查单查不到是正常流程，出站指标里 `error_type` 是渠道的
  错误码（`ORDER_NOT_EXIST`、`ACQ.TRADE_NOT_EXIST`），按渠道的错误率告警要排除它们（见 `docs/agents/observability.md`）。
- **微信支付**（`wechatpay`，`internal/modules/billing/channel/wechatpay.go`，协议在 `internal/platform/payment/wechatpay`）：
  APIv3 直连商户，验签只支持微信支付公钥模式，只收人民币。下单请求的 `payment_scene` 选支付场景，每个场景用
  `WECHATPAY_APP_IDS` 里自己的 appid：
  - `native`：电脑网页扫码，返回 `code_url`；`web` 不传场景时的默认；
  - `h5`：手机浏览器，返回 `h5_url`（5 分钟有效），上送客户端 IP；
  - `jsapi`：微信内打开的网页，appid 是服务号，经 `internal/app/adapters_billing_user.go` 查用户在服务号下的 openid，
    没有时返回 `payer_identity_required`；返回 WeixinJSBridge 的调起参数；
  - `app`：App 支付，返回 OpenSDK PayReq 的参数；`android` 不传场景时的默认。

  `h5_url` 有效 5 分钟，`prepay_id`、`code_url` 有效 2 小时，存下的有效期再扣 1 分钟；离订单过期不到 1 分钟时不再预下单。
  解析出的 appid 记在订单的 `channel_app` 上：重新预下单用它（与第一次参数一致），入账时渠道确认的 appid 必须与它一致；
  所以从 `WECHATPAY_APP_IDS` 里删掉某个 appid 后，用它下的单的通知和查单照常入账。
  通知按微信支付的要求应答（接受 204，否则 500 和 `{"code":"FAIL"}`）；通知里的商户号、appid 与配置不一致按验签失败处理。
  测试用 `internal/platform/payment/wechatpay/wechatpaytest` 的假服务器。
- **支付宝**（`alipay`，`internal/modules/billing/channel/alipay.go`，协议在 `internal/platform/payment/alipay`）：开放平台
  老网关（`gateway.do`，三个支付接口只有老网关，查单、关单也走它，签名和验签只有一套），公钥模式 RSA2，只收人民币。
  三种场景共用一个应用（`ALIPAY_APP_ID`，记在订单的 `channel_app` 上），在 `ALIPAY_SCENES` 里开通：
  - `page`：电脑网站支付，返回收银台的跳转地址 `url`；`web` 不传场景时的默认；
  - `wap`：手机网站支付，返回跳转地址 `url`；
  - `app`：App 支付，返回给支付宝 SDK 的 `order_string`；`android` 不传场景时的默认。

  支付串只在本地签名、不请求支付宝，存 10 分钟，过期后用同样的参数重新签。支付宝在用户输入支付密码后才创建交易，所以
  查单的 `ACQ.TRADE_NOT_EXIST` 按"渠道里没有这笔订单"处理（关单扫描只关本地）。`time_expire` 离现在至少 1 分钟（App 支付
  5 分钟）。通知是 POST 表单，验签时去掉 `sign`、`sign_type`；`app_id`、`seller_id`（`ALIPAY_SELLER_ID`）不是配置的应用和
  收款商户按验签失败处理；`TRADE_SUCCESS`、`TRADE_FINISHED` 都算付款成功，支付结果里的应用取通知里的 `app_id`；收件箱的
  去重键是 `notify_id:trade_status`（不依赖 `notify_id` 是否随状态变化）；接受时应答 `success`。换了 `ALIPAY_APP_ID` 后，
  用旧应用下的、还没付的订单重新预下单时返回 `order_expired`，客户端换 Key 重新下单。测试用
  `internal/platform/payment/alipay/alipaytest` 的假网关；另有对照官方 SDK 固定样例的测试（取被签名原文、密钥格式；微信
  支付的通知解密），它们是和渠道两边都认的外部基准。

## 接口

前台（tag `billing`，除渠道通知外都要登录）：`GET /v1/billing/catalog`（按端、地区、客户端声明的渠道过滤，订阅和月卡按档位组分组并
给出与当前档位的关系，附余额）、`POST /v1/billing/orders`（必须带 `Idempotency-Key`）、`GET /v1/billing/orders`、
`GET /v1/billing/orders/{id}`、`GET /v1/billing/entitlements`、`GET /v1/billing/quota`、`GET /v1/billing/quota/usages`；
`POST /v1/billing/notify/{channel}` 给渠道服务器调用，不登录，由渠道验签，应答的状态码和内容由渠道决定。

## 定时任务与配置

| kind | 周期 | 作用 |
|---|---|---|
| `billing_order_sweep` | 1 分钟 | 过期的 pending 订单：查单入账或在渠道关单后关闭 |
| `billing_quota_allowance` | 10 分钟，启动时先跑 | 发放到期的周期额度 |
| `billing_entitlement_sweep` | 1 分钟 | 重新计算 `valid_until` 已到的快照，级别变化时发事件 |
| `billing_cleanup` | 每天，启动时先跑 | 清扫已注销用户的权益和额度数据（经 `internal/app/adapters_billing_user.go` 查用户状态），删除处理完 180 天的渠道通知 |

扫描到期记录的任务每次最多处理 500 条，单条失败记一条带记录标识的错误日志后跳过；有失败时任务返回只带失败条数的错误，
由队列记录。一直失败的记录按到期时间一直排在最前面，积到 500 条以上会挡住正常记录，失败条数持续出现就要人工处理。

另有两个随业务入队的任务：`billing_channel_notification`（处理一条通知）、`billing_order_sync`（查一次单）。

注销时 user 的 `user_deleted` worker 调 billing 的清理器，删除时段、快照、发放计划、额度桶和欠额。

配置：`BILLING_TIMEZONE`（默认 `Asia/Shanghai`）、`BILLING_ORDER_TTL`（默认 30 分钟，5 分钟到 24 小时）、`BILLING_DEFAULT_CHANNELS`
（各平台的默认支付渠道，只能写已实现的渠道）；微信支付的 `WECHATPAY_*`、支付宝的 `ALIPAY_*` 见
`configs/.env.example`（各渠道一张环境变量表驱动读取和脱敏，见 `internal/modules/billing/channel/env.go`），全部不配时渠道不启用，
只配了一部分或格式不对时启动失败。
