# billing：商品、订单、权益与额度

事实来源：`internal/modules/billing/`、`internal/platform/payment/`、`internal/app/adapters_billing_user.go`、
`internal/app/adapters_user_billing.go`、`api/openapi.yaml`、`api/admin.yaml`（tag 均为 `billing`）

改 billing 模块、接入支付渠道、让业务模块使用额度或档位之前读这篇。

## 现状

已实现渠道无关的核心：商品目录、订单（下单、幂等、入账、查单与关单）、渠道通知收件箱、档位与功能开关、额度账本、
计量计价、权益快照与事件、前台查询和下单接口、退款与权益收回、待处理记录、不经支付的授予与免费试用、
兑换码、我方算价的优惠与优惠码、注销前检查。支付渠道已接微信支付、支付宝和 Apple 自动续费订阅（见下文"支付渠道"）。
后台已覆盖商品与上架项、计量项与费率、订单、订阅、退款、待处理、渠道通知、用户权益与额度、授予、优惠、兑换码和业务能力总览；
接口和页面都归在同一个 `billing` tag / feature 下，按资源拆分权限码。

## 术语

本文、代码注释、接口描述和后台文案都用下面的说法，同一个概念不换词；"不说成"一列是容易混用的叫法。

**商品与售卖**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 商品 | `Product` | 卖的东西，渠道无关；买了得到什么只由它的权益声明决定 | 套餐、SKU |
| 权益声明 | `Grant`（`grants`） | 商品给什么：档位、功能开关、额度，各带退款策略 | 权益配置 |
| 订阅 | `ProductSubscription` | 自动续费的档位商品，每个计费周期由渠道或我方扣款续期 | 月卡、会员 |
| 月卡 | `ProductNonRenewing` | 一次性购买的一段时长，不续费；月卡、季卡、年卡都是它 | 订阅、时长包 |
| 消耗型商品 | `ProductConsumable` | 可重复购买，权益可以是加油包、充值或功能开关；功能开关可以带时长 | 一次性商品 |
| 加油包 | `ProductConsumable`（`kind=addon`） | 一次性的一笔额度，可以带有效期，可以重复购买 | 额度包、流量包 |
| 充值 | `ProductConsumable`（`kind=topup`） | 永不过期的额度，可以重复购买 | 钱包 |
| 买断 | `ProductNonConsumable`（`non_consumable`） | 永久的功能开关，已拥有时不能重复购买 | 非消耗型商品、永久会员 |
| 计费周期 | `Product.Period` | 订阅、月卡一个周期的长度（`P1M`、`P1Y`） | 有效期 |
| 上架项 | `Listing` | 商品在一个渠道、对某些端的售卖方式：价格、可见范围、上下架时间；商店渠道里对应一个渠道商品（`external_ref`） | |
| 条件 | `Conditions` | 谁能看到、买到、用到：端、小程序所在系统、版本、最低会员级别、业务登记的条件规则；空的项不限 | 资格、受众 |
| 购买资格 | `purchase_requires` | 商品上的条件（只能写会员级别和条件规则），不设表示不限 | 购买条件 |
| 资格规则 | `EligibilityRule` | 业务按名字登记的判断（新用户、注册多久以内等），免费试用和优惠按名字引用；谁有资格是业务策略 | 白名单 |
| 免费试用 | `Trial`（`trials`） | 档位组上的设置：不付款按一个内容商品的权益用一段时间；每个档位组最多一份启用的，每人每个档位组一次 | 体验会员 |
| 优惠 | `Promotion` | 我方算价时的减价：按百分比、每件减多少或每件卖多少；可以另送一笔额度 | 折扣活动、促销 |
| 优惠码 | `Promotion.Code` | 下单时输入才用的优惠；没有码的优惠满足资格自动适用 | 兑换码、券 |
| 报价 | `Offer` | 一个上架项此刻对某个用户、某个端能不能买、什么价、与当前档位的关系 | |

**订单与支付**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 渠道 | `Channel` | 收钱的一方（微信支付、支付宝等），按能力实现接口 | 支付方式 |
| 支付场景 | `payment_scene` | 同一渠道里不同的调起方式（扫码、H5、JSAPI、App） | 支付渠道 |
| 订单 | `Order` | 一个用户在一个渠道买一个商品；`kind` 是首购 / 档位变化或订阅续费 | 交易 |
| 订单号 | `OrderNumber` | 订单 ID 的对外写法，也是渠道的商户订单号 | 流水号 |
| 渠道交易号 | `channel_txn_id` | 渠道给一笔支付的编号，只能入账到一笔订单 | 支付单号 |
| 调起参数 | `Invocation` | 预下单后给客户端拉起支付的参数，有有效期 | 支付链接 |
| 入账 | `ConfirmPayment` | 渠道确认支付后把订单改为已支付；满足购买资格时发放权益，不满足时记待处理并自动退款。同一笔支付只入账一次（到账是渠道那边的事实，入账是我方的动作） | 发货 |
| 渠道通知 | `ChannelNotification` | 渠道主动推来的状态变化，验签后先存进收件箱再处理 | 回调 |
| 查单、关单 | `QueryPayment`、`ClosePayment` | 向渠道查询订单状态；关闭渠道里没付的订单 | |

**权益**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 档位组 / 档位 | `GrantTier`（`group`、`level`） | 档位组是一组互斥的等级（如 plan），档位是其中一个级别（Basic 1、Pro 2、Max 3） | 等级、套餐 |
| 功能开关 | `GrantFeature` | 开或关的单项能力 | 权限 |
| 来源 | `Source` | 一次发放从哪来（订单、授予），收回时按它找到发出的全部权益 | |
| 授予 | `Award` | 不经支付、按一个商品的权益发放：免费试用、兑换码、运营发放、补偿、业务发放；没有金额，收回时一律收回 | 赠送、补单 |
| 兑换码 | `RedeemCode` / `RedeemBatch` | 输入一个码得到一份授予，按批次生成，一个码只能兑换一次 | 卡密、优惠码 |
| 时段 | `Segment` | 一段档位或功能开关的有效时间，已经过去的部分不改 | 会员期 |
| 有效级别 | `effectiveAt` | 某一时刻覆盖它的时段里最高的级别 | 当前等级 |
| 权益快照 | `EntitlementState` | 每个用户每个档位组、功能开关当前的有效级别，读接口直接读它 | |
| 权益变化事件 | `EntitlementChanged` | 有效级别变化时发给业务模块，带版本号 | |
| 卡 | 一笔月卡订单 | 这笔订单买到的那段时长（买 3 个月也是一张卡） | 一个月 |
| 首尾相接 | `chainStart` | 同档位的卡、带时长的功能开关接在已有的最晚结束之后；不同档位并行 | 续期 |
| 前移 | `replacePending` | 收回一张卡后，后面还没开始的卡按原来的先后重新接上，不留空档 | 顺延 |

**额度**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 额度 | `quota`（`key`） | 按 key 计的可消耗数量（如 credits） | 积分、点数 |
| 余额 | `QuotaBalance` | 一个额度 key 现在可用的合计，按桶的种类分开，另列欠额 | |
| 桶 | `Bucket` | 一笔发放的额度，有剩余、开始、到期；种类是 `period`（周期额度）、`addon`、`award`（授予）、`topup` | 账户 |
| 额度周期 | `per` | 周期额度多久发一次；计费周期是额度周期的整数倍 | 计费周期 |
| 发放计划 | `Allowance` | 一张卡（或一次订阅）的周期额度，每个额度周期发一个桶 | 定时任务 |
| 扣减 | `RecordUsage` | 按用量发生的时刻选桶：到期早的先扣，同时到期按周期额度、加油包、授予、充值 | 消费 |
| 欠额 | `Debt` | 扣减时桶不够（透支）的部分，下一笔额度入账时先抵扣 | |
| 用量 | `Usage` | 业务模块上报的一笔用量，按 `usage_id` 幂等 | 消耗记录 |
| 计量项 / 费率 | `MeterDefinition` / `Rate` | 计量项由开发登记单位、扣哪种额度、是否按档位定价；费率是每多少单位扣多少额度，只追加 | 价格 |

**退款**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 退款 | `Refund` | 把钱退给用户的一笔记录，状态由渠道的结果决定 | 撤单 |
| 退款单号 | `RefundNumber` | 退款 ID 的对外写法，也是渠道的商户退款单号，重试一直用它 | |
| 可退余额 | `refundable` | 实付减去没有失败的退款（已退、正在退、异常的都占用） | 剩余金额 |
| 收回 | `reclaim`、`Reclaim` | 退款成功后按退款策略处理权益：截断时段、停发计划、作废额度剩余 | 回收、撤销 |
| 退款策略 | `RefundPolicy`（`on_refund`） | 每项权益在全额、部分退款时怎么收回 | |
| 待处理 | `Issue` | 钱收了但不该发放、退款没退成等要人工处理的记录 | 异常单、工单 |

## 模型

- **发放的来源**（`domain.Source`）：时段、发放计划和一次性的额度桶都记来源（`SourceType`）：订单（`order`）、不经支付的授予
  （`award`）或商店订阅（`subscription`）。周期额度桶的来源是发放它的计划（`allowance`）。
- **商品**（`products`）渠道无关，价格不在商品上；`grants` 声明买了得到什么，**权益只由商品决定**，与价格、优惠、
  渠道无关。类型：`subscription`（自动续费，目前由 Apple 销售）、`non_renewing`（月卡）、`consumable`（消耗型商品）、
  `non_consumable`（买断）。发布后（不是 `draft`）编码、类型、计费周期和 `grants` 不能改，要改就新建商品。
- **grant** 三种：
  - `tier`：`{group, level}`，订阅和月卡恰好一项，订阅组就是档位组；
  - `feature`：`{key}`，消耗型商品可以写 `duration`，不写表示永久；买断的功能开关必须永久；
  - `quota`：`{key, amount}`。带 `per`（如 `P1M`）的每个额度周期发一次（`kind=period`），否则是一次性的一笔：
    `kind=addon` 可以写 `valid_for`，`kind=topup` 永不过期。订阅和月卡的额度只能按周期发放（必须写 `per`），不能带
    一次性额度，月卡和加油包分别购买；充值只能是消耗型商品。扣减顺序见下文"额度账本"。
  - `on_refund` 声明退款后怎么处理，有默认值，见下文"退款收回"。
- **上架项**（`product_listings` + `listing_prices`）是"商品在某渠道、对某些端"：价格来源（`merchant` 我方定价 /
  `channel` 渠道定价）、多币种价格、可见范围（条件里的端、小程序所在系统、版本）、上下架时间。同一渠道商品只有一个上架项。
- **订单**（`orders`）一单一渠道一个商品，金额只来自服务端；按 `(user_id, Idempotency-Key)` 幂等。对外订单号是
  订单 ID 的 Crockford Base32（`domain.OrderNumber`，26 位），也是渠道的商户订单号。`domain.Service.ConfirmPayment`
  在一个事务里把订单改为 `paid`，满足购买资格时按商品发放权益；重复确认同一笔交易什么也不做；订单已被另一笔交易支付过返回
  `ErrPaidByAnotherTransaction`（重复支付，要退款）；金额或币种不一致时不入账，返回 `ErrPaymentMismatch`（告警）；
  关单后才确认的照常入账；确认方的渠道与订单不一致也按 `ErrPaymentMismatch` 处理。
- **入账前重新校验**（`ineligibility`）：下单之后、付款之前情况可能变了。钱已经收了，不能拒绝入账，所以订单照常改为 `paid`，
  但不发放、记一条待处理并由系统发起全额退款（渠道不能退款时记 `refund_unavailable`）：档位商品的当前有效档位已经比它高
  （先下一笔 Pro 不付，买了 Max 再回来付），买断商品已经拥有（两笔都付了）。校验在 `MarkPaid` 之前，发放结果
  （`orders.fulfillment`：`delivered` / `undeliverable`）与 `paid` 一次写入，不会出现已支付却不知道发没发的订单；商店订阅订单
  不经这一步，为空串。校验和发放都在同一个用户锁（`LockUser`）里，同一用户的两笔订单并发入账时，后一笔看到前一笔发放的
  结果。入账和退款成功都**先拿用户锁再锁订单**。
- **到账以渠道为准，本地向渠道对齐**（`internal/modules/billing/domain/service_payment.go`）：通知、查单、关单扫描三条路径
  都走 `ConfirmPayment`，谁先到、到几次都只入账一次。
  - 通知：`POST /v1/billing/notify/{channel}` 读原始请求（请求头、查询参数、请求体）交给渠道验签，验签失败不落库、应答失败。
    按渠道归一化后的类型（`domain.NotificationKind`）处理：结果（支付、退款，默认）写进收件箱
    `channel_notifications`（`(渠道, NotificationID)` 去重）并在同一事务里入队 `billing_channel_notification`，再应答；信号
    （小程序虚拟支付的发货推送）不进收件箱，在 4 秒总时限内当场查单入账，订单已支付且发放了权益才应答成功（应答成功渠道即
    记为已发货），其余都应答失败让渠道重推；问询（iOS 退款问询）由渠道作答；本渠道不处理的事件应答成功、不入库。应答由渠道
    的 `Reply(原始请求, 解析结果, 是否成功)` 生成（加密应答要回填请求里的 nonce）。配置通知地址时要先校验的渠道
    （`domain.EndpointVerifier`）由 `GET /v1/billing/notify/{channel}` 处理。
    worker 锁住通知行入账，入账和通知状态一起提交；渠道、金额不符或重复支付记为 `failed`（人工处理，入账在 savepoint
    里回滚），找不到订单交给队列重试，超过 24 小时记为 `failed`；其它错误重试用完（15 次，按 river 默认退避约 35 小时，
    覆盖上面的 24 小时）时把最后的错误记为 `failed`，所以每条通知最终一定是 `done` 或 `failed`。处理完的（`done`）保留 180 天。
  - 查单：客户端轮询 `GET /v1/billing/orders/{id}` 时订单 pending 超过 10 秒，入队 `billing_order_sync`（同一订单 30 秒内
    只查一次）。
  - 定时扫描只入队、不调渠道：关单扫描和确认发货扫描（`scheduleCheck`）只选出到期的订单，在一个事务里记一次取出
    （`orders.check_attempts` 加 1，按 1、2、4…分钟、最长 1 小时退避到 `next_check_at` 之前不再取）并入队
    `billing_order_sync`；外部调用都在每笔订单自己的任务里（各有任务时限和重试），扫描不受渠道快慢影响。对齐成功的订单
    离开待核对的集合；连续取出 10 次（约 4 小时）仍没对齐记一条 `order_check_failed` 待处理、继续按最长间隔重试；入账时
    清零。一直对不齐的订单不会每一轮都占着批次（每批 500 笔）。`SyncOrder` 是所有查单任务的唯一入口：已过期的 pending
    订单按下面的关单处理，其余查单入账，已发放的补做确认发货。
  - 关单（`billing_order_sweep` 入队、`SyncOrder` → `closeExpired` 执行）：处理过期的 pending 订单：先查单，已付的入账；渠道里待支付的先在渠道关单（`Closer`），
    再改为 `closed`。关单失败（包括查单和关单之间用户恰好付了款）时这次跳过，下次重新查单，查到已支付就入账。渠道里
    没有这笔订单、已关闭或渠道已经停用的只关本地订单（过期后渠道不会再收款）。查到已支付但与订单不符的记待处理后同样
    本地关单，不再被每一轮扫描取出来。
  - 取消：`POST /v1/billing/orders/{id}/cancel`（`Service.CancelOrder`，按用户限流，计数独立于兑换码）是用户放弃一笔
    待支付订单。**只有确定它再也付不了款时才关单并释放优惠**，而"确定"只来自渠道的事实或过期：渠道关单成功、渠道里已关闭、
    订单已过期（与扫描相同）。不看本地快照（如还没有调起参数）：并发的下单请求随时可能写入参数交给客户端。渠道里"没有这笔
    订单"也不算（支付宝在用户输入密码前查单就是没有，交易仍可能在过期前
    创建并支付），渠道不能关单、商店订单、渠道已停用、调用渠道失败也一样：订单保持 `pending`，到期后由扫描处理，以免同一个
    "每人一次"的优惠被用两次。查到已支付就入账、不关单；关单失败再查一次，已支付入账、已关闭收尾、其余保持 `pending`。
    接口总是返回处理后重新读取的订单（`closed` / `paid` / `pending`）；只有调用渠道失败（`domain.ChannelCallError`）按无法
    保证处理，本地错误照常报错。
  - 三条路径共用 `service_payment.go` 里的三块：`alignPayment`（查一次单，已支付就入账或记待处理，返回查单结果）、
    `closeAtChannel`（按查单结果在渠道关单）、`closeLocally`（只对 `pending` 生效的本地关单，同一事务释放优惠，所以与入账、
    另一次关单并发时只释放一次）。
- **能不能买**只在 `offer`（`internal/modules/billing/domain/offer.go`）里判断：可见性、渠道、资格（`purchase_requires` 的条件、
  买断已拥有）、相对当前档位的关系和自动适用的优惠，商品列表和下单共用。比当前档位高的月卡按原价购买一张新卡，与当前档位
  并行，有效级别取最高；starter 不提供补差价升级。买断商品是否已拥有按权益判断：有仍然有效的时段来自
  这个商品（时段记了 `product_id`），退款截断后自然不再拥有，所以买断商品至少要给一个功能开关。当前有效档位更高时不能买低档位的卡
  （`plan_change_unsupported`）：不管高档位来自另买的卡还是订阅，低档位那段都会被盖住，等当前档位到期后再买。

## 档位与功能开关

- `entitlement_segments` 是有效时段，任何时刻的有效级别 = 覆盖该时刻的时段里最高的级别。不变量是**不改已经过去的
  部分**：不原地改级别；退款收回把 `ends_at` 截到不早于当前时刻，还没开始的时段直接删除；续费只延长 `ends_at`。
  所以任何过去时刻的档位都能复算（计价按用量发生时刻的档位选费率）。
- 月卡：**同档位首尾相接**（新的一段从已有同级时段的最晚结束开始），**不同档位并行**，有效级别取最高。每条权益链各自
  接链：档位接在同档位的链上，卡上的功能开关接在同一功能的链上，周期额度跟着档位时段。平常两条链一样长，一张卡就是同一段
  时长；退款只收回了档位、保留了功能的卡不再占档位链，后面的卡在档位链上前移，在功能链上接在保留的那段之后，不重叠。同一用户的
  发放和收回由事务级 advisory lock（`LockUser`）串行，并发入账的卡依次接在链尾。
- `entitlement_states` 是快照：读接口直接读它；改动时段的事务末尾重新计算，级别变化时版本加 1，并在同一事务里发布
  `billing_entitlement_changed`。只因时间流逝的变化（月卡到期）由 `billing_entitlement_sweep` 每分钟按 `valid_until`
  重新计算；还没处理到的，读接口按时段现算。

## 额度账本

- 带 `per` 的额度由发放计划（`quota_allowances`）驱动：锚点是开通时刻，第 n 个周期从锚点加 n 个 `per` 开始，按
  `BILLING_TIMEZONE` 的日历算，没有锚点日的月份取月末。开通时立即发第一个周期，之后由 `billing_quota_allowance`
  （每 10 分钟）发放；周期桶按 `(计划, 周期起点)` 唯一，入账路径和定时任务谁先到都只发一次；停机后补发错过的周期。
  年卡按月发放，额度规则与月卡完全相同。
- **每张卡一条计划**，时间范围就是这张卡的档位时段：首尾相接续上的卡有自己的计划，从上一张结束的时刻开始发。商品校验
  要求计费周期是额度周期的整数倍（同为按月计或同为按天计），所以每张卡的最后一个周期正好在卡结束时结束，续卡之间没有
  空档；退款收回一张卡时停掉它的计划，后面还没开始的卡连同计划一起前移（见"退款收回"）。
- 额度桶（`quota_buckets`）每笔发放一个。**扣减顺序**：到期早的先扣，永久的最后；同时到期按 `period`、`addon`、
  `award`、`topup`；再按发放先后（充值先进先出）。**按用量发生时刻选桶**：只扣发生时可用的桶，23:59 的用量 00:01 才处理，
  仍从当晚到期的桶里扣。
- 桶不够扣的部分记为欠额（`quota_debts`），该用户该 key **任何新桶入账时先按产生先后抵扣**，每次抵扣记一条
  `quota_allocations`（原用量 + 新桶）。同一个 (用户, key) 的扣减、入账、抵扣由事务级 advisory lock 串行。
- 用量（`quota_usages`）按业务方的 `usage_id` 幂等；用量和扣减明细是财务记录，用户注销后保留。

## 退款

`internal/modules/billing/domain/service_refund.go`。员工经后台 `RefundOrder` 发起，或系统发起（入账时不能发放）。员工填写的 `reason` 会发给渠道并出现在用户退款消息里，`note` 是只存库的内部说明。

- **流程**：锁住订单，建 `pending` 的退款单（`refunds`）并在同一事务里入队 `billing_refund`；任务在事务外先按退款单号
  查询渠道，查不到才发起；结果对齐到退款单时锁住它，只从 `pending`、`abnormal` 变一次。成功的同一事务里累加订单的
  `refunded_cents`、收回权益；渠道明确拒绝、重试也不会成功的（超过退款期限、订单状态不允许、参数错误）记为 `failed`、
  释放预留的金额；商户在渠道的余额不足时这次申请没有被受理，退款单保持 `pending`、仍占用金额，充值后由定时对齐用原单号
  重试（两家渠道的建议，不需要员工重新发起）；渠道退款异常的记为 `abnormal`（仍占用金额，要在渠道的商户平台人工处理，
  之后可能变为成功）。失败、余额不足、异常各记一条待处理。退款通知带着结果时在通知的事务里对齐，
  不带时入队查询；`billing_refund_sweep` 每 5 分钟把超过 5 分钟没有结果的退款再入队。
- **渠道里发起的退款**（声明 `domain.ChannelRefundReporter` 的渠道，目前是小程序虚拟支付；其它渠道行为不变）：退款通知的
  退款单号对不上本渠道的我方退款时，按渠道发起的退款处理（`applyChannelRefund`，在通知的事务里）：不成功的只记日志；成功的
  按订单号找订单，新建一笔 `initiator = channel`、已成功的退款单（`channel_refund_id` 是渠道退款单号，按它只记一次，重放时
  核对订单与金额），累加 `refunded_cents` 并收回权益。订单不存在、不是本渠道的、没支付、金额超过已成功退款之外的余额
  （`amount_cents - refunded_cents`，不扣我方未完成退款的预留：钱已经退了）、同一个渠道退款单号记在别的订单上，都不写退款，
  通知记为 `failed` 并记待处理。订单还没有、或还没在本地入账时（退款推送可能比入账先到：渠道里已退款的订单查单
  仍是"已支付"）返回错误交给队列重试，订单入账后再记账收回，超过 24 小时仍对不上才记待处理，所以不会出现钱退了权益还在。
  同时实现 `Refunder` 和 `ChannelRefundReporter` 的渠道登记时直接拒绝：两种退款的余额口径不同（我方发起时预留未完成的
  退款，渠道发起时只扣已成功的），先统一口径再放开。渠道退款通知不带币种，记账用订单的币种（目前唯一的这类渠道只收人民币）。
- **防重复退款**：
  - 发起时锁订单，按 `(订单, Idempotency-Key)` 去重（员工的重复提交返回同一笔，换金额返回 `idempotency_key_reused`；
    系统发起的 Key 由原因推出，同一个原因只退一次），金额不超过可退余额（实付减去没有失败的退款，正在退、异常的也占用），
    超过返回 `refund_exceeds_refundable`；
  - 发给渠道的商户退款单号是退款 ID（`domain.RefundNumber`，与订单号同一种写法），渠道按它去重，超时、重试都用同一个
    单号，不会退两次；
  - 收回权益只随退款单那一次状态变化执行。
- **待处理记录**（`payment_issues`，同一个问题按去重键只记一条）：重复支付（订单已被另一笔交易支付，后到的那笔要退款；
  通知和查单两条路径都记 `duplicate_payment`）、通知处理失败（金额不符、找不到订单等，通知本身记为 `failed`）、查单或
  关单扫描查到的支付与订单不符（不入账，关单扫描只关本地订单）、入账时不能发放、退款失败、商户余额不足、退款异常、要自动退款而渠道不能退。`Service.Issues`、`ResolveIssue` 给后台列出和标记已处理。

## 退款收回

`internal/modules/billing/domain/service_reclaim.go`。一次退款归一化成 `domain.Reclaim`：这次退的金额、退款前还没退的
金额、实付、渠道是否要求立即收回（`RevokesAccess`）。收回在记下退款成功的同一个事务里，按商品 grants 上的 `on_refund`：

| grant | 取值（默认加粗） | 全额退款 | 部分退款 |
|---|---|---|---|
| `tier`、`feature` | **`revoke`** / `keep` | 收回 / 保留 | 保留 |
| `quota`（周期额度、加油包） | **`revoke_remaining`** / `prorate` / `keep` | 剩余作废 / 剩余作废 / 保留 | 保留 / 按这次退款占未退金额的比例扣减剩余 / 保留 |
| `quota`（`kind=topup`） | **`revoke_refunded`** | 剩余作废 | 按退款金额占实付的比例折算额度（向上取整）扣减剩余 |

`RevokesAccess` 时一律收回。额度只收回剩余，已经用掉的不追扣、不形成欠额。

- **时段**：已经开始的截到现在，还没开始的删除；卡的档位被收回时，它的周期额度计划也停发（还没开始的删除）。
- **还没开始的卡前移**：收回改动了时段时，把用户全部还没开始的时长（月卡；消耗型商品上带 `duration` 的功能开关）连同发放
  计划先删掉，再按原来的先后用入账同一套计算（`placeCard`、`placeFeature`）重新接到链上，结果等于被收回的那笔从没买过，
  同档位的链上不留空档。每张卡只重建前移前还在的时段和发放计划：按退款策略只收回了一部分的卡（如档位 `revoke`、功能
  `keep`），已经收回的部分不会因为前移复活。还没开始的时长没有生效过、也没发过额度，重排只改时间；前移到现在的卡立即发第一个周期。订阅的时段不接链，
  不参与。
- 受影响的权益在同一事务里重新计算快照，级别变化时事件的 `reason` 是 `refund`。
- 每次实际收回都在同一事务写一条 `reclaim_logs`：逐项记录时段截断、删除、前移，计划结束、删除，以及桶扣减、作废的前后值。
  退款详情按退款、订单详情按来源、用户权益按用户读取这些记录；空变化不写空日志，重复收回不新增记录。后台读取订单、用户
  权益一律不加锁、不开事务，不复用收回用的 `FOR UPDATE` 查询。

## 授予与免费试用

`internal/modules/billing/domain/service_award.go`。授予（`awards`）是不经支付的一次发放：按一个商品的 grants，派生的时段、
发放计划、额度桶与买了这件商品完全一样（来源 `award`），带时长的同样首尾相接；一次性额度的桶种类是 `award`（不是 `addon` /
`topup`，不算用户花钱买的）。

和订单的区别只在没有付款：授予总是引用一个商品，用户得到的就是这个商品的权益（级别、时长、额度、功能开关），不能脱离商品
单独发一个级别或一笔额度；没有金额，所以没有部分退款，收回时一律全部收回。来源有五种（`AwardSource`）：

| 来源 | 例子 | 谁发起、从哪里 |
|---|---|---|
| `trial` 免费试用 | 新用户领 7 天会员 | 用户，`POST /v1/billing/trials`（`StartTrial`） |
| `redeem` 兑换码 | 输入运营发的码，换一张月卡 | 用户，`POST /v1/billing/redeem`（`Redeem`） |
| `admin` 运营发放 | 运营给某个用户送一个月会员 | 员工，后台用户详情（`GrantAward`） |
| `compensation` 补偿 | 服务故障，给受影响的用户补 3 天 | 员工，同上 |
| `business` 业务发放 | 邀请好友成功送会员 | 业务模块，入站事件 `billing_grant_requested`（`HandleGrantRequested`） |

- 用户领到试用、兑换成功时，接口返回这一笔授予（`BillingAward`）；前台没有授予列表，后台在用户详情的“授予记录”里查看；
- 任何来源的授予都能在后台收回（`RevokeAward`，见下面的“收回”）；作废兑换码批次时，已兑换的授予随之收回（`redeem_batch_void`）。

- **运营发放、补偿**：`GrantAward`（后台），商品不能是草稿（草稿能改权益声明），用户必须存在且没有注销。补偿送时长、送额度
  还是送优惠码是业务的决定，这里只负责发放并留下记录（员工、原因）。按 `(员工, Idempotency-Key)` 去重，重放返回原授予，
  同一个 Key 换内容返回 409；试用和兑换产生的授予不受这个索引影响。
- **业务发放**：业务模块自己的玩法（邀请奖励、签到奖励、活动赠送）不写进 starter，而是请求 billing 发放一个商品。业务
  在自己的 domain 定义端口（如 `RewardGranter.Grant`），在业务事务里调用；组合根适配器用 `queue.Inserter.InsertTx` 在同一个
  事务里入队 `events.GrantRequested`（kind `billing_grant_requested`：`grant_id`、`user_id`、`product_code`、`quantity`、
  `reason`），业务事务回滚时请求也不存在。billing 的 worker 调 `HandleGrantRequested`，按 `grant_id` 幂等（没有员工的授予之间
  唯一，`uk_awards_staff_id_idempotency_key` 是 `NULLS NOT DISTINCT`）。事件不合法、商品不存在或是草稿、用户不存在或已注销、
  同一个 `grant_id` 内容变了时记错误日志后丢弃，其它错误交给队列重试。后台“授予记录”里来源是“业务发放”，可以收回。
  运营只需建好并发布要发的商品。`internal/app` 的 `TestBilling_CrossModuleChains` 演示了这条链路（`rewardGranter`）。
- **收回**：`RevokeAward` 一律收回，不看商品的退款策略：时段截到现在、还没开始的删除，周期额度停发，发出的桶作废剩余（用掉
  的不追扣），后面还没开始的时长前移补上（与退款收回同一套计算）；事件的 `reason` 是 `revoked`，发放时是 `award`。
- **免费试用**：`internal/modules/billing/domain/service_trial.go`。用户试用的是档位组里的一级，商品只提供发放内容，所以试用是
  档位组上的设置（`trials`：`{tier_group, product_id, duration, conditions, status}`），不是商品的属性：
  - 每个档位组最多一份启用的试用（`uk_trials_tier_group`，并发启用只成功一次，第二份返回 409 `trial_group_taken`）；
    “每人一次”“前台一个入口”“一份配置”一一对应。档位组由内容商品的档位项推出，保存时写入；换内容商品只能换成同一档位组的。
  - 内容商品（`product_id`）是该档位组下的订阅或月卡，不能是草稿（草稿还能改权益）；可以已归档、可以没有上架项。
    **归档只停止售卖**：归档的商品不再出售，但引用它的试用照常列出、照常可领；要停掉试用就停用试用本身。
    权益只由商品决定这条不变：试用期额度比正式会员少，就建一个只用于试用、不上架的商品作为内容。
  - 条件只能写条件规则（`trialFields`）；规则判断时 `EligibilityQuery.TrialID` 是试用 ID。“买过就不能试用”不内置在试用里，
    业务能力清单预置的 `never_paid` 在试用上勾选即可。
  - `StartTrial(user, tier_group)` 按内容商品的权益发放 `duration` 这么长（周期额度照常按周期发，截到试用结束），接在同档位
    已有的时长之后；授予的 `source_ref` 是试用 ID，`product_id`、`duration` 记下领取时的内容。同一用户在同一档位组只能
    试用一次（含已收回的、换了内容的），由 `uk_awards_user_id_tier_group` 保证，并发领取只成功一次。当前档位不低于试用的
    档位时不能领（会被盖住）。
  - **领取与修改的并发**：分两段。资格规则是业务回调、可能读别的模块，不能在事务里调用（见"条件"），所以先在事务外读出
    启用的试用，判断“试用过”、当前档位和条件；再开事务，先锁用户（与同一用户的入账串行），对试用加共享锁重读
    （`LockActiveTrial`，`FOR SHARE`），版本与判断条件时的一致才按这次读到的商品和时长发放，变了就按新版本重新判断（最多
    `trialAttempts` 次）；“试用过”和当前档位在锁里重新判断。后台修改、停用试用要对这一行加写锁，所以：修改先提交的，领取
    按新内容判断（停用了就 409 `trial_unavailable`）；领取先持锁的，修改等它提交，这笔授予按修改前的内容。停用提交之后不会
    再有领取成功。锁的顺序固定为先用户、后试用，修改只锁试用，不会死锁。规则的结果来自事务前，与并发的付款之间有窗口
    （刚付款的用户可能同时领到 `never_paid` 试用），这是规则在事务外判断的代价。
  - 前台 `AvailableTrials` 和领取用同一个判断（`trialEligible` 加“试用过”），列出的点了就能领到（除非两次请求之间状态变了）。
    领取人数（`TrialClaims`）按授予的 `source_ref` 统计，含已收回的，与每人一次同口径。

## 兑换码

`internal/modules/billing/domain/service_redeem.go`、`redeem.go`。`CreateRedeemBatch`（后台）按批次生成：每个码兑换一份
`product_id × quantity` 的授予（来源 `redeem`）。码是 16 位 Crockford Base32（`XXXX-XXXX-XXXX-XXXX`，约 80 位熵），明文只在
生成时返回一次，库里只存规范化后的 SHA-256。

- **兑换**（`Redeem`）在一个事务里：校验批次状态和有效期，条件更新把码从 `unused` 改为 `redeemed`（并发兑换只有一个成功），
  每人限一个的批次写 `redeem_claims`（主键冲突即兑换过），写入授予并发放；任一步不满足整体回滚，码仍然可用。输入忽略大小写、
  空格和连字符，`O` 当 `0`，`I`、`L` 当 `1`。
- **不让人枚举**：码不存在、已作废、已被别人兑换、批次不在有效期一律 `redeem_code_invalid`；只有自己兑换过时
  `redeem_code_used`。前台接口按 IP（每分钟 20 次）和用户（每分钟 5 次）限流，配了 Redis 时多实例共享额度。
- **端的限制**：Apple 不允许 App 内用自己的码解锁功能，只在 `BILLING_REDEEM_PLATFORMS` 列出的端可用（默认只有 `web`），
  权益随账户在各端生效。
- **作废**：批次和单码作废让未兑换的码立即失效，已兑换的是否收回授予由员工选择。批次收回在作废的同一事务里逐个入队
  `billing_award_revoke`，每个任务只收回一个授予且可以重复执行，详情按 `award_id` 统计已兑换数、按授予状态显示收回进度；
  单码收回仍同步完成。后台查码只返回哈希和状态，按哈希作废，操作日志不接触明文。批次按 `(员工, Idempotency-Key)` 去重，
  重放返回 `codes_unavailable=true`，不会再次返回明文。

## 优惠

`internal/modules/billing/domain/service_promotion.go`、`promotion.go`。优惠（`promotions`）是我方算价时的减价，只用于我方
定价的渠道：下单金额 = 原价 × 件数 − 每件优惠 × 件数，订单记下 `promotion_id`、`discount_cents`、输入的 `promotion_code`。

- **减价方式**：`percent`（减去的百分比，1 到 99）、`amount`（按币种每件减多少）。没写这个币种的金额时这个币种不享受；
  优惠后每件至少付 1 分，免费发放走兑换码或授予。优惠只减价，不另送东西：“买就送”用业务发放实现。
- **适用**：没有 `code` 的满足资格自动适用（同一币种取减得最多的，一样多取先建的），商品列表在选项上返回
  `promotion_prices`；有 `code` 的下单时输入才用。一单最多一个优惠。
- **资格**：`product_ids` 限定商品；`conditions` 是谁能用（见下文"条件"，优惠能写全部条件），都满足才能用。
- **名额与每人一次**：下单时在同一事务里预占（`promotion_redemptions`）：总次数用条件更新 `used < total_limit` 判断，用完返回
  `promotion_exhausted`；每人一次由部分唯一索引保证，并发下单只有一单用上，其余 `promotion_used`。入账时核销；没付款的
  订单关单时释放，名额和每人一次都还回去；入账时不发放（见"入账前重新校验"）也释放。关单后才收到支付的照常入账并重新
  占用名额（不看上限，钱已经按优惠价收了），但每人一次已经用在别的订单上时不再核销。用户取消订单只在确定旧订单付不了款时
  释放（见"到账以渠道为准"的取消）。
- **加锁顺序**：预占、释放、核销都先锁 `promotions` 行、再碰 `promotion_redemptions`（`postgres/promotion.go` 的
  `lockPromotionOf`）。顺序不一致时，释放旧订单的"每人一次"与同一用户用新订单预占它会互相等待而死锁
  （`TestPromotionRepository_ReleaseAndReserveDoNotDeadlock`）。

## 业务登记的名字

业务代码按名字判断和上报：功能开关（`Entitlements` 里的功能名）、额度（`Available` 的 key）、档位组和级别（`TierLevel`）、
计量项（用量事件的 meter）、资格规则（见下一节）。这些名字和它们的含义只有写代码的开发知道，所以由开发
写在**业务能力清单** `internal/app/capabilities_billing.go`（`registerBillingCapabilities`，`modules.go` 在 billing 构造之后调用
它）里，每个一行，写上给运营看的名称。这个文件属于业务项目（不在 `starter-owned.txt` 里），starter 预置了会员
（`plan`：基础版、专业版）、积分（`credits`）和三条资格规则（见"条件"），后台搭好就能建商品、试用和优惠，业务项目按产品修改：

```go
billingM.AddFeature(billing.Definition{Name: "export_pdf", Title: "导出 PDF"})
billingM.AddQuota(billing.Definition{Name: "credits", Title: "积分", Description: "对话、生图都扣它"})
billingM.AddTierGroup(billing.TierGroupDefinition{Definition: billing.Definition{Name: "plan", Title: "会员"},
	Levels: []billing.TierLevelDefinition{{Level: 1, Title: "基础版"}, {Level: 2, Title: "专业版"}}})
billingM.AddMeter(billing.MeterDefinition{Definition: billing.Definition{Name: "chat_tokens", Title: "对话"},
	Unit: "token", Quota: "credits", TierGroup: "plan"})
```

实现在 `internal/modules/billing/domain/definitions.go`。`Title` 必填（档位组的每一级也要有名称），判断口径不明显时补
`Description`。计量项的单位、扣哪种额度（`Quota`）、按哪个档位组定专属价格（`TierGroup`，可空）决定了已扣用量的含义，
也由代码决定，改它们要发版；额度和档位组要先于引用它们的计量项登记。缺名称、同名重复登记、计量项引用没登记的额度或
档位组，在启动时 panic。

文件名符合模块删除工具的规则（`*_billing.go`），删除 billing 时随之删除。漏了登记时：

- **查询、估价立即报错**：`Available`（额度）、`TierLevel`（档位组）、`Quote`（计量项）收到没登记的名字返回
  `domain.ErrUnregistered`，错误信息指向业务能力清单，开发第一次跑测试或本地调用就会发现，而不是静默当成"没有"。上报用量的计量项没登记时按
  "暂时没法计价"（`ErrUnpriceable`）交给队列重试，补上登记发版后自动扣减。
- **后台只能选**：`GET /admin/v1/billing/definitions`（`Service.Definitions`，各类按登记顺序，级别从低到高）返回全部名字，
  商品权益、条件里的会员级别和规则、价格的级别都从中选择，各页面把名字显示成名称，运营不需要知道
  `Name`。某一类没有可选项时，必须选的（商品权益）提示去后台「系统 › 业务能力」查看；条件里不选就是不限，只说明“不限”，
  需要按它限定时再去那一页。那一页有“复制给开发的说明”，运营把说明连同需求发给开发，开发照着改清单即可。
- **保存时校验**：商品权益（`requireGrants`）、各处的条件（`requireConditions`）和专属费率的级别引用的名字
  都必须已登记，否则返回 `billing_*_invalid`。写错的名字只会让权益永远判断不到、用量永远扣不到，所以在保存时拦下。
- **后来不再登记**：已经发放的权益照常生效，名字只影响后台的选择和显示，后台显示为"已停用（名字）"。已发布商品的
  权益不能改，所以只在新建和草稿时校验权益，已发布的商品照样能改名称、状态；可以改的引用（购买资格、免费试用的条件、优惠）
  保存时要重新选。资格规则不再登记时按没有资格处理并记日志。计量项不再登记时已有的费率保留，但不能再调价
  （`ErrMeterNotFound`），新上报的用量按"暂时没法计价"重试。

**端、小程序所在系统**是 billing 内置的固定清单（`definitions.go`），随 `Definitions` 返回，条件里只能从中选。端和客户端
上报的 `X-Client-Platform` 一致，是 starter 客户端用到的五个。它们不是业务定义的名字，所以不由业务登记。

**引用关系**：`GET /admin/v1/billing/capabilities`（`Service.Capabilities`）按名字列出引用它的草稿和已发布商品、优惠、
免费试用（试用的档位组和级别、条件规则；名称是内容商品的名称，内容商品归档了也照样列出）和计量项（`CapabilityRef`，含引用
方式和级别），包括已停用但还被引用的名字。后台「业务能力」页和计量项页据此显示每个名字
用在哪里，并提醒漏配，例如有计量项扣这种额度却没有已发布的商品发放它。

## 条件

“谁能看到、买到、用到”只有一种写法 `Conditions`（`internal/modules/billing/domain/conditions.go`），空的项不限，写了的都要
满足，按客户端、档位、规则的顺序判断（`satisfied`）：

- **客户端**：端、小程序所在系统、版本范围，由客户端自报，只决定展示，不是安全边界。限定了版本而客户端没报数字版本
  （网页）时不满足。
- **档位**：`min_tier`，用户在某个档位组的当前级别不低于某一级。
- **规则**：业务登记的资格规则（新用户、注册多久以内、绑过手机号、老用户召回等业务策略，billing 不内置）。业务实现
  `billing.EligibilityRule`（`func(ctx, EligibilityQuery) (bool, error)`，只读），在业务能力清单里用一行
  `b.AddEligibilityRule(billing.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, ...)` 登记，`Title` 写成
  运营看得懂的"谁能用"。规则不在 billing 的事务里调用（`eligible` 在事务里被调用时直接报错）：其它模块的 Repository 经
  `handle.Resolve(ctx)` 会悄悄加入 billing 的事务，拆分后就没有这个保证，所以调用方在开事务之前判断。billing 只提供自己的事实（`Service.HasPaid`：有没有付款成功过的订单，退款了也算；`TierLevel`），
  其它模块的事实由它们的公开方法提供（如 user 的 `SignedUpAt`），口径（几天、按哪个档位组）写在清单里。清单预置了三条，
  业务可以改口径、删掉或换成自己的：`never_paid`（从没付过款，首单优惠、只给没付过费的人试用）、`lapsed_member`（付过款、
  现在不是 `plan` 会员，老用户召回）、`new_user`（注册 7 天内）。

每处用途只允许其中一部分，保存时拒绝不允许的项（`ConditionFields`）：上架项的可见范围只有客户端（商品列表要逐条判断，不能
每条都调规则）；商品的购买资格是档位和规则；免费试用只有规则；优惠都能写。

没有地区条件：客户端自报的地区不可信，真要按地区限制（合规、税务）时，业务登记一条用可信依据（IP 定位、账号注册地）判断的
规则。

## 注销前确认放弃充值余额

充值是用户花钱买的、永不过期。组合根用 `internal/app/adapters_user_billing.go` 把 `domain.Service.TopupBalances` 适配成 user
的注销前置检查（`userM.AddDeletionGuard`）：还有充值余额时返回可确认的事项 `billing_topup_balance`，用户在注销请求里确认后
才能注销，余额随注销清理作废。流程见 [user.md](../../user/docs/user.md) 的"注销"。

## 计量与计价

计量项由业务在代码里登记（名字、名称、单位、扣哪种额度、按哪个档位组定价，见"业务登记的名字"），数据库里只有运营设置的
费率；"每千个"由费率的 `per_units` 表达。费率（`meter_rates`）
只追加：每 `per_units` 个单位扣 `credits` 对应的额度，按用量发生时刻选 `effective_from` 不晚于它的最新一条；计量项设了
`tier_group` 时，用户在发生时刻的档位有专属费率就用专属的，没设时只能加通用费率。
每笔用量单独向上取整。计量项没登记或费率还没设置时用量事件交给队列重试，补上后自动扣减；事件本身不合法时记错误日志后丢弃。
后台计量项列表（`Service.ListMeters`）是登记的全部计量项和各自现在生效的价格（通用一条，加上每个有专属价格的级别各一条）。

## 业务模块怎么接入

**先登记名字**：业务代码用到的功能、额度、档位组、计量项都要加进业务能力清单 `internal/app/capabilities_billing.go`
（见"业务登记的名字"），运营才能在后台配置
商品和计价；漏了登记，查询和估价直接返回 `ErrUnregistered`。

**查（同步只读）**：业务模块在自己的 domain 定义窄端口，由组合根用 `domain.Service` 的 `Available`、`Quote`、
`TierLevel`、`Entitlements` 适配（`internal/app/adapters_billing_<模块>.go`），在开事务之前调用。

**记账（入站事件）**：业务完成后，在业务模块自己的事务里调用自己 domain 定义的端口（如 `UsageRecorder.Record`）。
组合根适配器把它翻译成 `events.UsageRecorded`（kind `billing_usage_recorded`），用 `queue.Inserter.InsertTx` 在同一个
事务里入队；billing 的 worker 计价后扣减。业务模块不 import billing（连 `billing/events` 也不 import），删除 billing 时
只删适配器，业务模块换一个端口实现。规则见 [queue.md](../../../../docs/agents/queue.md) 的"入站事件"。查与扣之间有窗口，
并发请求可能略微透支，透支记为欠额。

**发放（入站事件）**：业务自己的奖励玩法请求 billing 发放一个商品，入队 `events.GrantRequested`，见"授予与免费试用"的
业务发放。

**权益变化**：实现 `billing.EntitlementListener`（`HandleEntitlementChanged`），在 `internal/app/modules.go` 里全部模块构造
之后用一行 `billingM.AddEntitlementListener(chatM.EntitlementListener())` 登记。billing 的 worker 逐个调用，任一失败
整体重试；事件携带的是变化后的状态：按 `(UserID, Type, Name)` 记下处理过的最大 `Version`，不大于它的直接丢弃。
`internal/app` 的 `TestBilling_CrossModuleChains` 演示了这两条链路。

## 支付渠道

- **接入方式**：`channel.Defs`（`internal/modules/billing/channel/channel.go`）是已实现渠道的唯一清单，配置校验和运行时的
  注册表都从它推导。每个渠道两步：`Load` 在启动时读并校验自己的配置（环境变量按外部系统命名），`Settings.New` 在
  `billing.New` 里用运行期依赖（`channel.Deps`）构造。每个渠道都有编码 `Name` 和后台显示名 `Title`，再按能力实现 `domain.Checkout`（解析支付场景、预下单、查单）、
  `domain.Closer`（关单）、`domain.NotificationParser`（验签、归一化通知、按渠道要求应答）、`domain.Refunder`（按我方的退款单号
  发起和查询退款），以及可选的 `ProductRefs`（上架项要写的渠道商品标识，带后台表单的字段名和说明）、`AmountFloor`（场景的
  最低单价，建订单前校验）、`DeliveryConfirmer`（要求确认发货）、`EndpointVerifier`（通知地址的 GET 校验）、
  `ChannelRefundReporter`（通知渠道里发起的退款）、`RefundGuide`（不能在后台退款时给管理员的说明）
  （`internal/modules/billing/domain/channel.go`）。新能力都由渠道声明才生效，不声明的渠道行为不变；
  外部协议放在 `internal/platform/payment/<渠道>`，只做协议、不认识订单。`Def.Scenes` 是渠道支持的全部支付场景，
  `ResolveScene` 和配置校验都从同一份清单判断。接入或删除渠道时同步改 `api/openapi.yaml` 的 `BillingChannel`（enum 和每个
  渠道的说明）和 `BillingPaymentScene`（enum 是各渠道场景按 `Defs` 顺序去重，描述里每个渠道一行列出自己的场景），前台
  接口里的渠道、支付场景字段都引用它们；`channel/spec_test.go` 核对 enum 与 `Defs` 一致、每个字段都列出了取值。
- **支付场景**：下单时在建订单之前由 `Checkout.ResolveScene` 解析（客户端没声明时渠道按端选默认的），不支持返回
  `payment_scene_unavailable`、不建订单。解析结果存在订单的 `payment_scene` 上，参与幂等比较：同一个 Idempotency-Key 换了
  场景返回 `idempotency_key_reused`，重新预下单时用订单上的场景。
- **调起参数的有效期**：`CreatePayment` 返回参数和有效期（渠道扣掉余量），截到订单的有效期后存在订单的
  `client_payload_expires_at` 上。交出的参数在真正写入时至少还能用 1 分钟（`minInvocationWindow`）：保存限定在 5 秒内
  （`invocationWriteTimeout`，超时取消语句、不交出参数），同一条 UPDATE 要求订单和参数的有效期都晚于"开始保存 + 5 秒 +
  1 分钟"，用的是与关单扫描相同的应用时钟。订单剩下的不够返回 `order_expired`（换 Key 重新下单）；订单还够、是渠道给的
  参数太快过期返回 `payment_unavailable`（同一个 Key 重试）。
  过期的参数不再返回给客户端；订单还能支付时，同一个 Key 再调一次下单就重新预下单。订单已过期，或渠道不再接受这个订单
  （`ErrPaymentWindowClosed`：离过期太近、订单号的参数已不能复用）时返回 `order_expired`，客户端换一个 Key 重新下单。
- **币种**：渠道用 `Checkout.Currencies` 声明能收的币种，建上架项时校验价格的币种（微信支付只收人民币）。
- **预下单**：参数由 `paymentRequest` 一处构造（金额、件数、原价、上架项的渠道商品标识、客户端随下单提交的付款人凭据
  `PayerCredential`），第一次下单和重新预下单相同。渠道在 `Invocation` 里返回核对过的付款人（`orders.payer`）和环境
  （`orders.sandbox`），与调起参数一次写入，之后查单、确认发货都用订单上的，不再依赖用户模块。
- **预下单失败**：`payer_identity_required`（缺付款人在渠道里的身份、凭据无效或不是本人的）原样返回给客户端；其它错误按
  渠道暂时不可用（`payment_unavailable`）处理，用同一个 Key 重试。单价低于渠道在这个场景的下限（`AmountFloor`）时在建订单
  之前返回 `payment_amount_too_low`，不建订单、不占优惠。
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
  退款：支付成功后 365 天内、一笔订单最多 50 次部分退款；退款通知发到申请时传的地址（复用 `WECHATPAY_NOTIFY_URL`，与
  支付通知同一个入口），只在成功、关闭、异常时发，带完整的退款状态。参数错误、超过期限等明确拒绝先查一次退款单，查不到
  才按失败处理；余额不足（`NOT_ENOUGH`）同样先查，查不到按暂时退不了处理；5xx、限频、网络错误按结果未知，都用同一个单号
  重试。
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
  用旧应用下的、还没付的订单重新预下单时返回 `order_expired`，客户端换 Key 重新下单。
  退款（`alipay.trade.refund`）是同步的，但 `code=10000` 不代表成功，`fund_change=Y` 才算；否则用
  `alipay.trade.fastpay.refund.query` 查询，`refund_status=REFUND_SUCCESS` 才算成功。同一个 `out_request_no` 用同样的金额
  重试是幂等的；退款期限由签约决定（超过时返回 `ACQ.TRADE_HAS_FINISHED`）；卖家余额不足（`ACQ.SELLER_BALANCE_NOT_ENOUGH`）
  按暂时退不了处理，充值后用原请求号重试。支付宝没有独立的退款单号。退款后的异步通知
  带 `out_biz_no`（我方的退款单号），不带本次退款的结果，按退款通知入队查询；收件箱的去重键加上 `out_biz_no`。测试用
  `internal/platform/payment/alipay/alipaytest` 的假网关；另有对照官方 SDK 固定样例的测试（取被签名原文、密钥格式；微信
  支付的通知解密），它们是和渠道两边都认的外部基准。

- **微信小程序虚拟支付**（`wechatxpay`，道具直购，`internal/modules/billing/channel/wechatxpay.go`；协议在
  `internal/platform/payment/wechatxpay`，消息推送的加解密在 `internal/platform/wechat/push`，access_token 在
  `internal/platform/wechat/miniapp`）：小程序内的虚拟商品在所有终端都要用它（iOS 上路由到 Apple 支付）。只做单次付费：
  会员卡、消耗型、买断；我方定价，只收人民币，上架项要填**道具 ID**（`productId`），价格必须与小程序后台的道具价格一致
  （否则客户端报 -15013）。一个道具只对应一个上架项。
  - 小程序与登录共用 `WECHAT_MINI_APP_ID` / `WECHAT_MINI_SECRET`：组合根（`internal/app/adapters_billing_user.go`）用它构造
    `channel.WeChatMini`（code2session + `stable_token`），不另读一份；配了 `WECHATXPAY_*` 却没配小程序时拒绝启动。
  - 只接受小程序端（`X-Client-Platform: wechat-miniprogram`），场景按 `X-Client-OS` 选：`miniprogram_ios`（Apple 支付，单价
    最低 1 元，沙箱没有）、`miniprogram_other`；渠道应用是小程序 AppID。
  - 下单：客户端先 `wx.login`，把 code 作为 `wechat_login_code` 随下单提交；渠道用它换出 openid 和 session_key，核对 openid 是
    这个用户在本小程序下的（登录时记下的），算 `paySig` 和用户态签名，session_key 不保存。`goodsPrice` 是原价单价，有优惠时
    带 `activitySellingPrice`；`outTradeNo` 是对外订单号（只能用一次），所以调起参数的有效期就是订单的有效期，同一个
    Idempotency-Key 重放返回同一份参数。拉起失败（取消、-15007 等）时客户端重新 `wx.login`、换 Key 重新下单。
  - 查单用订单上的 openid 和环境；没有付款人的订单（从没生成过调起参数）不查、按渠道里没有处理。状态 2–5、7–10 是已支付
    （含之后发货、退款、回收广告金、分账回退的），交易号一律是 `wx_order_id`，金额是 `paid_fee`；6 是已关闭；0、1 是待支付；
    官方没列出的状态报错，不当成待支付。微信说 access_token 失效（40001、42001）时丢掉缓存，下一次重新取。没有关单接口，不实现 `Closer`：取消返回 `pending`，过期由关单
    扫描本地关闭。
  - 发货推送 `xpay_goods_deliver_notify` 是信号（见上文"通知"）；推送的环境必须与本部署一致。应答成功等于告诉微信已发货，
    推送路径不调 `notify_provide_goods`。`orders.delivery_confirmed_at` 只在查单核实渠道不再等待发货后
    写入：`billing_delivery_sweep` 每 5 分钟把入账超过 1 分钟、发放了却还没确认的订单逐个入队 `SyncOrder`，查单是待发货（2）才调
    `notify_provide_goods`，已发货（4）或已转入退款等之后的状态直接记下，发货中（3）留给下一轮。推送丢失、入账来自查单、确认失败都由它补上；不发放的订单
    绝不确认发货。后台"同步订单"也会补做。
  - 退款：`refund_order` 要用户态签名，后台退款时没有 session_key，所以不实现 `Refunder`：后台订单页对本渠道显示
    `RefundGuide` 的说明（到小程序后台「虚拟支付 - 交易订单」退款，iOS 订单由用户向 Apple 申请）；入账时不能发放的订单记
    `refund_unavailable`。员工在小程序后台退款、用户向 Apple 退款的结果都由 `xpay_refund_notify` 按"渠道里发起的退款"记账并
    收回（`NotificationID` 是 `refund:<WxRefundId>:<RetCode>`）。
  - iOS 退款问询（`xpay_subscribe_ios_refund_query_notify`）由渠道直接作答：建议退款（`result_code` 0），退款后权益随退款
    推送收回；换策略只改 `iosRefundAnswer`。
  - 消息推送：小程序后台的推送 URL 填 `/v1/billing/notify/wechatxpay`，**只支持安全模式 + JSON**（明文模式和 XML 拒绝），
    解密后校验明文末尾的 AppID 是本小程序；应答始终 HTTP 200，成功和失败都按安全模式加密（回填请求的 nonce），不处理的事件
    回 `success`。一个小程序只有一个推送 URL，所以一个小程序只对应一个部署：测试环境用测试小程序（沙箱），生产用正式小程序。
  - 配置：`WECHATXPAY_OFFER_ID`、`WECHATXPAY_APP_KEY`（本部署所用环境的 AppKey）、`WECHATXPAY_SANDBOX`（`true` / `false`）、
    `WECHATXPAY_PUSH_TOKEN`、`WECHATXPAY_PUSH_AES_KEY`（消息推送的 Token、EncodingAESKey）；全不配时只登记不启用，配一项就要
    配齐。订单的环境与本部署不一致（不该出现）时查单、确认发货直接报错。
  - `query_order` 查一笔从没调起支付的订单返回什么，官方错误码表没写：客户端原样返回错误、不猜。上线前在沙箱确认；若是
    错误而非"未支付"，这类过期订单会在关单扫描里每轮查单失败、重试，需要在渠道里把该错误码映射为未支付。
  - 测试用 `internal/platform/payment/wechatxpay/wechatxpaytest` 的假服务器和推送构造器（真实的安全模式加密）。

## Apple 自动续费订阅

Apple 是 billing 的一个渠道，只实现自动续费订阅，不另建模块。`channel/apple.go` 把
`internal/platform/payment/appstore`（Server API JWT、Status、History、通知）和 `storejws`（x5c 证书链、ES256、签名时间）
归一化为 `domain.Store` / `SubscriptionSource`；渠道不认识订单，domain 不出现 Apple 字段名。只支持 `ProductSubscription`，
消耗型商品、充值、买断、促销签名、Retention Messaging、Advanced Commerce 和多席位不在当前能力内。

### 购买与对齐

1. iOS 下单只创建 pending 订单并返回 `app_account_token`（订单 UUID）和 `product_id`，不调我方 Checkout；客户端用 StoreKit
   购买后把签名交易提交到 `POST /v1/billing/purchases/apple`。客户端 JWS 只用于定位和归属，服务端验签后仍查询 Apple 权威状态，
   成功入账才返回 200；Apple 暂不可用返回 503，客户端保留未完成交易并重试。
2. Status 决定当前访问状态，History 补齐首购、续费、档位变化和撤销事实，通知里的具体交易是退款 / 反转事件的事实来源。
   三者都进入唯一的 `ApplyStoreState` 事务。Apple HTTP 全在事务外；订单、退款、权益、额度、收回记录和事件原子提交。
   History 按 revision 整页推进，数据库游标已变化就丢弃旧页；游标失效时清空后全量重扫。History 还有下一页或旧页被丢弃时只推进游标，订阅行保持上次投影时的状态，最后一页按它和
   Apple 当前快照的差异投影（换档、恢复）。
3. 一个 `originalTransactionId` 对应一条 `subscriptions` 行，归属不可转移。`appAccountToken` 指向的订单、渠道交易和已有订阅
   必须属于同一用户；冲突不发放并进入人工处理。续费交易沿用首购的 `appAccountToken`，它指向的订单已经属于首购
   交易时只用来核对归属，续费另建渠道订单。撤销的订阅以撤销时间为结束时间（`ended_at`），不随每次同步变化。通知先到时进入 `unclaimed`，客户端提交购买后按通知 signedDate 依次认领；
   尚未开始应用的 `pending` 也参与同一加锁认领，关闭 worker 状态切换与客户端查询之间的竞态。180 天未认领的通知随每日清理删除，
   仍可由 Status / History 重建事实。
4. 商品映射按 `(channel, channel_app, productId)` 查包含归档状态的上架项。未映射交易不伪造空商品订单，完整归一化事实写进
   待处理详情，不阻断同页其它可映射历史订单。金额按 ISO 4217 小数位精确换算，币种或小数位无法确认、 milliunit 不能整除时
   `amount_known=false`，不是免费；Sandbox 单独标记，不计收入。

### 权益、额度与退款

- `active + auto_renew=false` 保留到已付周期结束；宽限期保留权益，账单重试期停发并冻结周期额度。状态以 Apple 当前快照为准，
  取消续费不另写本地状态，管理入口固定到 Apple 订阅管理页。
- 订阅权益和周期额度以 `subscription_id` 为来源，不接月卡链。年付仍按商品的 `per` 逐周期发放；
  同商品连续续费延长当前计划，换档在新交易实际生效时结束旧计划并在新锚点创建计划；订单链按连续付费区间逐段投影，
  每段使用当时的商品和起止边界，不补发空档额度，也不漏掉区间内的连续周期。同一来源、Key、卡和锚点只能有一条计划，同一计划、周期起点只能有一个桶。
- 退款或家庭共享撤销记在具体交易上，只有它仍是当前访问周期时才收回当前权益。旧交易退款不影响新周期；已用额度不追扣。
  `REFUND_REVERSED` 只恢复该次退款收回且仍未过期的剩余量，不重发已消耗额度或撤销期间的新周期；反转后的新退款按更新观察时间
  重新生效，较旧撤销快照不能覆盖较新反转。家庭共享 `REVOKE` 没有资金退款，独立写入 `subscription_revocations`，不进退款列表。
  `REFUND_REVERSED` 的重复处理只冲减一次。
- Apple 不实现 `Refunder`，后台不提供商户主动退款。`CONSUMPTION_REQUEST` 验签留痕后直接完成，不自动发送消耗信息；
  summary / TEST 等没有交易引用的通知也只留痕，未知类型有交易引用时仍走同一对齐。
- 商品目录的当前商品带可选 `subscription` 摘要和管理入口。商店订阅允许渠道延期降级，不返回我方优惠价；
  月卡降级规则不变。

### 补漏、注销与配置

`billing_subscription_sync` 每次查询一次 Status 和一页 History；`billing_subscription_sweep` 每 10 分钟只负责把到期订阅分别
入队。成功后的下次同步：active 为 `min(now+24h, 当前权益截止+1分钟)`，grace / on_hold 为 1 小时后；expired / revoked 保留
30 天每天一次，之后停止自动同步，只能由客户端、后台或新通知重新打开。临时同步错误先只记 `sync_error` 并交给 river 重试，
距上次成功满 24 小时才创建 `subscription_sync_failed` 待处理。

注销前复核本人付费订阅：仍在自动续费返回 `billing_active_subscription`，Apple 状态不可确认返回
`billing_subscription_status_unknown`，本地已取消也要复核；家庭共享不阻塞。注销清理与入账用同一用户锁串行，保留订阅
tombstone 和财务记录、删除权益数据；迟到交易只补订单 / 退款事实，绝不重建权益。

`APPLE_IAP_*` 全部不配时渠道只登记不启用，后台仍可配置上架项；只配一部分、密钥或根证书格式不对时拒绝启动。变量、私钥和根
证书格式见 `configs/.env.example`，发布顺序见 `docs/agents/deploy-ci.md`。对齐结果 / 耗时和当前同步失败数见
`docs/agents/observability.md`；真实 App Store Connect / TestFlight 验收不能用自签 JWS 测试替代。

## 接口

前台（tag `billing`，除渠道通知外都要登录）：`GET /v1/billing/catalog`（按端、客户端声明的渠道过滤，订阅和月卡按档位组分组并
给出与当前档位的关系、自动适用的 `promotion_prices`，附余额；不含免费试用）、
`POST /v1/billing/orders`（必须带 `Idempotency-Key`，可以带 `promotion_code`；订单的 `kind` 是 `purchase`、`upgrade` 或 `renewal`，
`refunded_cents` 是已退款金额）、`POST /v1/billing/orders/{id}/cancel`（放弃待支付订单，按用户限流）、`POST /v1/billing/purchases/{channel}`（提交商店签名交易）、
`GET /v1/billing/subscriptions`、`GET /v1/billing/subscriptions/{id}`、`GET /v1/billing/trials`（现在能领的免费试用，与商品列表
无关，入口可以单独放）、`POST /v1/billing/trials`（按 `tier_group` 领取）、
`POST /v1/billing/redeem`（兑换码，限流）、`GET /v1/billing/orders`、`GET /v1/billing/orders/{id}`、
`GET /v1/billing/entitlements`、`GET /v1/billing/quota`、`GET /v1/billing/quota/usages`；
`POST /v1/billing/notify/{channel}` 给渠道服务器调用，不登录，由渠道验签，应答的状态码和内容由渠道决定。

## 后台

后台接口以 `/admin/v1/billing/` 开头，全部使用 `billing` tag；页面在 `web/admin/src/features/billing/`，路由和 E2E 由
`module.yaml` 的 `web_paths` 一并登记。侧边栏分两组：“订单与售后”是订单、订阅、退款、待处理、渠道通知（日常处理与
排查）；“商品与价格”是商品、优惠、免费试用、兑换码、用量计费（计量项与费率）（售卖配置）。「业务能力」放在“系统”组：内容由开发在业务能力
清单里维护，后台只读，是配置商品时的参考。菜单名“用量计费”指计量项和费率这一块，对象仍叫计量项。
各列表页标题旁的 ⓘ 和一句话说明写在 `web/admin/src/features/billing/shared/guides.tsx`，商品与上架项的字段说明写在
`web/admin/src/features/billing/products/help.tsx`；订单与售后各页共用的显示换算（渠道显示名、权益与额度的来源、收回原因、
每种待处理的含义和处理办法）在 `shared/display.tsx`，订单、订阅、用户页共用的“档位与功能”“额度”两张表在 `shared/grants.tsx`；概念与本文一致，但写给运营看，不用开发用语，业务规则变了一并改它们；
业务登记的名字（功能、额度、档位、计量项、条件、端、系统）的选项和名称换算在 `shared/definitions.ts`，所有显示这些名字的地方都经过它；
条件的编辑和白话说法在 `shared/conditions.tsx`（`ConditionsField`、`conditionsText`），上架项、商品、免费试用、优惠共用；
选商品、把商品 ID 显示成名称在 `shared/products.tsx`（经 `GET /admin/v1/billing/product-options`，登录即可读取，没有商品页
权限的员工也能在优惠、兑换码、发放权益里选商品；按状态、类型、档位组在后端先筛再取最新 20 个，免费试用的内容商品用
`trialContentSource` 只列该档位组已发布或已归档的订阅、月卡），表单里不出现手填的商品 ID；
用户的权益不单独占菜单：它是用户详情的「权益与额度」页签（`routes/_authed/users/$id/billing.tsx`，order 20，挂法见
`docs/agents/admin.md` 的"详情页的子页签"），从「用户」列表按昵称或用户 ID 找到人进入；订单、订阅、退款、待处理里的用户 ID
（`UserRef`）直接链到这个页签，员工进不去（缺 `user:read` 或 `billing_quota:read`）时只显示文字；计费页面之间的链接（来源订单、
退款、兑换码批次等）同样用 `GuardedLink`，进不去的只显示文字。删除 user 时 billing 一起删除
（构造行引用了 `userM`，页签也挂在 user 的路由下）。
商品与价格下的页面和「权益与额度」页签的 ⓘ 还带"计费怎么运作"（`BillingFlowGuide`）：商品决定权益，购买、免费试用、兑换码、授予（含业务发放）几种途径发放，
优惠只在购买时减价，计量项决定用量扣多少额度。

| 区域 | 读取权限 | 写操作权限 | 页面与操作 |
|---|---|---|---|
| 商品、上架项 | `billing_catalog:read` | `billing_catalog:write` | 商品筛选、嵌套权益、价格行、发布和乐观锁编辑；发布后不可改的字段只读；列表带每个商品的上架项数和在售数，没有任何上架项、被启用的免费试用引用的标为“只用于试用”，其余已发布却没有在售上架项的标为“用户买不到”（有上架项却卖不出去是配置问题，即使被试用引用也照常提示原因）；详情列出引用它的免费试用 |
| 免费试用 | `billing_catalog:read` | `billing_catalog:write` | 列表带会员与级别、内容商品（已归档的标“已停售”）、时长、条件、领取人数；内容商品的级别、名称和状态随列表返回（`Service.TrialContents` 按去重后的 ID 一次读出），前端不再按 ID 另查——试用不能删除，历史试用会超过商品选项接口一次 100 个 ID 的限制；表单先选档位组（只有一个时自动选上，编辑时不能改），再从该组的订阅、月卡里选内容；新建默认停用，同组已有启用的返回 409，编辑带乐观锁 |
| 计量项、费率 | `billing_meter:read` | `billing_meter:write` | 列出业务登记的全部计量项、扣哪种额度和现在的价格，提醒还没有通用价格、没有在售商品发放要扣的额度；费率按生效时间只追加，级别从登记的档位里选 |
| 订单 | `billing_order:read` | `billing_order:operate` | 精确订单号 / 交易号筛选、发放与收回详情、同步入账；同步只入队，不在请求里调渠道；Apple 不提供商户退款按钮；退款表单显示最多可退金额（实付减去处理中、已退款、异常的退款） |
| 订阅 | `billing_subscription:read` | `billing_order:operate` | 用户 / 渠道 / 状态 / 续费与到期筛选，订单、通知、待处理、权益和收回详情；手动同步只入队 |
| 退款 | `billing_refund:read` | `billing_refund:write` | 发起、列表、详情、同步；表单区分用户可见原因与内部说明，每笔退款详情带自己的收回记录 |
| 待处理 | `billing_issue:read` | `billing_issue:write` | 默认看未处理；处理后再次发生会重新打开，重复处理返回成功 |
| 渠道通知 | `billing_notification:read` | `billing_order:operate` | 收件箱与卡住筛选；`failed` 和超过一小时的 `pending` 可以重新入队 |
| 用户权益（用户详情的页签，另需 `user:read`）、回收桶 | `billing_quota:read` | `billing_quota:write` | 全部时段、余额 / 计划 / 欠额、桶分页、cursor 用量；回收只作废当前桶，周期计划下期照常发放 |
| 授予 | 经用户权益读取 | `billing_grant:write` | 按商品发放、收回，授予分页；授予与收回都有原因，收回写记录 |
| 优惠 | `billing_promotion:read` | `billing_promotion:write` | 状态 / 有无码 / 商品筛选，搜索选择适用商品，减价、币种（从渠道币种选）和条件；新建默认停用，编辑带乐观锁 |
| 兑换码 | `billing_redeem:read` | `billing_redeem:write` | 批次（按商品筛选，选已发布的商品）、一次性 CSV、作废进度、按码查询、按哈希作废；重放不返回明文 |
| 业务能力 | `billing_catalog:read` | — | 开发登记的功能、额度、会员级别、计量项、条件，每项被哪些商品、优惠、免费试用、计量项引用，以及漏配提醒和已停用但还在用的名字 |

商品与上架项页面按商品类型只显示用得上的字段（如消耗型没有计费周期、不能给档位），时长填数字选单位，存成 `P1M` 这样的写法。
上架项的渠道从 `GET /admin/v1/billing/channels` 选：它按渠道能力（`domain.Channels.Options`，与 `prepareListing` 的校验同源）
给出每个渠道能卖的商品类型、价格来源、可用币种、是否要填渠道应用和渠道商品标识（商店是 `domain.StoreProductRefKey`）、
是否已启用，页面据此只列能卖这类商品的渠道并带出要填的字段；订单、订阅、退款、通知页也用它显示渠道名、做渠道筛选，
所以这个接口登录即可读取（`x-permission: authenticated`），不要求商品权限。

商品详情页下方列出适用这个商品的优惠、兑换这个商品的兑换码批次（`product_id` 筛选），可以直接新建，商品自动带上；
还能跳到只看这个商品的订单。优惠、兑换码、订单页按商品筛选时显示商品名称，不让运营输入商品 ID。商品列表的在售数（`Service.ListingSummaries`）只数已上架、
在上下架时间内、渠道已启用的上架项，可见范围因端而异不计入。渠道的显示名是 `domain.Channel.Title`。

退款、授予和新建批次由前端在每次打开表单时生成 `Idempotency-Key`，同一次打开里的重试复用它。CSV 由浏览器 Blob
生成，带 BOM；只有首次创建响应带明文和 `Cache-Control: no-store`，下载前关闭结果对话框要再次确认。作废批次收回是异步的，
页面显示“已收回数 / 已兑换数”。

### 最终效果验收

compose 栈上准备种子用户、一个只有“订单只读 + 退款”的员工和一个超级管理员，手工走一遍：

1. 新建含档位与周期额度的月卡，加微信支付 CNY 上架项并发布；前台商品列表能看到它。再建一个不上架的体验月卡，在「免费试用」
   里引用它并启用；商品列表把它标为“只用于试用”，前台 `GET /v1/billing/trials` 能列出、领取一次后不再列出。
2. 已发布商品的 grants 在页面上不可改；直接改接口返回 409（`product_immutable`）。
3. 两个员工同时编辑一个商品，后保存的一方看到冲突提示，表单刷新为最新内容。
4. 只读员工看不到商品、优惠菜单和退款按钮，直接调写接口返回 403。
5. 授予一个月，权益时段接在原时段后；收回后截到当前时刻并留下收回记录。
6. 回收一个周期额度桶，确认框说明下期照常发放；余额减少且留下记录。
7. 新建五个码并下载一次 CSV；刷新拿不到明文，查码不回显明文，按哈希作废单码。
8. 用 SQL 分别构造 failed 和一小时前 pending 的通知，在页面重试；卡住筛选正确。
9. 待处理连续处理两次不报错。
10. 操作日志覆盖每个写操作，路径参数正确，单码作废的 target 是哈希，没有兑换码明文。

支付、前台兑换和队列的验收以 `internal/app/admin_billing_integration_test.go` 的 `TestBillingAdmin_AcceptanceFlow` 为准：
下单通知入账、部分退款再全额退款及各自收回记录、授予与权益事件、兑换后作废并跑完收回任务、关单后已付同步入账、
处理后的通知再次失败重新打开待处理，以及只有订单只读权限退款得到 403。自动优惠由 `TestPromotion_AutoAppliesOncePerUser`
覆盖，业务发放由 `TestGrantRequested` 和 `TestBilling_CrossModuleChains` 覆盖；运营主路径与无权限菜单由 `web/admin/e2e/billing.spec.ts` 覆盖。

## 定时任务与配置

| kind | 周期 | 作用 |
|---|---|---|
| `billing_order_sweep` | 1 分钟 | 过期的 pending 订单逐个入队 `billing_order_sync`（查单入账或在渠道关单后关闭），按订单退避 |
| `billing_refund_sweep` | 5 分钟 | 超过 5 分钟还没有结果（`pending`、`abnormal`）的退款再入队对齐 |
| `billing_delivery_sweep` | 5 分钟 | 要求确认发货的渠道上、入账超过 1 分钟、发放了却还没确认发货的订单逐个入队 `billing_order_sync`，按订单退避 |
| `billing_subscription_sweep` | 10 分钟 | 把 `next_sync_at` 到期且未注销的订阅分别入队 |
| `billing_quota_allowance` | 10 分钟，启动时先跑 | 发放到期的周期额度 |
| `billing_entitlement_sweep` | 1 分钟 | 重新计算 `valid_until` 已到的快照，级别变化时发事件 |
| `billing_cleanup` | 每天，启动时先跑 | 清扫已注销用户的权益和额度数据（经 `internal/app/adapters_billing_user.go` 查用户状态），删除处理完 180 天的渠道通知 |

扫描到期记录的任务每次最多处理 500 条，单条失败记一条带记录标识的错误日志后跳过；有失败时任务返回只带失败条数的错误，
由队列记录。一直失败的记录按到期时间一直排在最前面，积到 500 条以上会挡住正常记录，失败条数持续出现就要人工处理。

另有五个随业务入队的任务：`billing_channel_notification`（处理一条通知）、`billing_order_sync`（查一次单）、
`billing_refund`（向渠道发起或对齐一笔退款，同一退款 30 秒内只入队一次）、`billing_award_revoke`（批次作废后收回一个授予）、
`billing_subscription_sync`（对齐一个商店订阅，30 秒内只入队一次）。

注销时 user 的 `user_deleted` worker 调 billing 的清理器，删除时段、快照、发放计划、额度桶、欠额和收回记录；订单、
退款、待处理记录和用量是财务记录，保留；授予、兑换记录和优惠占用也保留（试用、每人一次的判断依赖它们）。商店订阅保留
tombstone 和财务映射，迟到交易不能重建已删除的权益。

配置：`BILLING_TIMEZONE`（默认 `Asia/Shanghai`）、`BILLING_ORDER_TTL`（默认 30 分钟，5 分钟到 24 小时）、`BILLING_DEFAULT_CHANNELS`
（各平台的默认支付渠道，只能写已实现的渠道）、`BILLING_REDEEM_PLATFORMS`（能用兑换码的端，默认 `web`）；微信支付的 `WECHATPAY_*`、支付宝的 `ALIPAY_*` 见
`configs/.env.example`（各渠道一张环境变量表驱动读取和脱敏，见 `internal/modules/billing/channel/env.go`），全部不配时渠道不启用，
只配了一部分或格式不对时启动失败。Apple 的 `APPLE_IAP_*`、iOS 默认渠道 `ios=apple` 和 App Store Server Notifications V2
入口 `/v1/billing/notify/apple` 见上文"Apple 自动续费订阅"。
