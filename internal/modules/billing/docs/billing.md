# billing：会员

事实来源：`internal/modules/billing/`、`internal/platform/payment/`、`internal/app/adapters_billing_user.go`、
`internal/app/adapters_user_billing.go`、`internal/app/capabilities_billing.go`、`api/openapi.yaml`、`api/admin.yaml`（tag 均为 `billing`）

改 billing 模块、接入支付渠道、让业务模块按会员级别判断功能之前读这篇。

## 现状

billing 只做会员：一个项目一种会员，1 到 3 个级别，用户任一时刻至多一个级别。会员从两种商品买到（会员卡、Apple 自动续费
订阅），或经授予得到（免费试用、兑换码、运营发放、补偿、业务发放）；放在时间线的哪里由同一套放置规则决定，用户发起的事能不能
做由同一个判断函数决定。billing 不认识功能：业务拿当前级别（`Level`）按自己的产品规则判断。

已实现：商品与上架项、订单（下单、幂等、入账、查单与关单）、渠道通知收件箱、会员时间线与快照、级别变化事件、退款与时长收回、
待处理记录、授予与免费试用、兑换码、我方算价的优惠与优惠码、注销前检查。支付渠道已接微信支付、支付宝、微信小程序虚拟支付和
Apple 自动续费订阅（见下文"支付渠道"）。后台覆盖商品与上架项、订单、订阅、退款、待处理、渠道通知、用户的会员、授予、优惠、
兑换码、免费试用和业务能力总览。

不做积分：每期发积分、按用量扣、加油包都不在 starter 里，需要的项目自己实现，见"业务模块怎么接入"。

## 术语

本文、代码注释、接口描述和后台文案都用下面的说法，同一个概念不换词；"不说成"一列是容易混用的叫法。

**会员**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 级别 | `Level`（`SetLevels`） | 会员的一级，从 1 连续编号，最多 3 级，越大越高；没有会员是 0 | 档位、等级、套餐 |
| 会员卡 | `ProductMembershipCard`（`membership_card`） | 一次性付费的"级别 + 时长"（`P1M`、`P3M`、`P1Y`），可以一次买多件 | 月卡、时长包 |
| 订阅 | `ProductSubscription`（`subscription`） | Apple 自动续费的级别；周期由 App Store Connect 决定，商品不存周期 | 会员卡 |
| 授予 | `Award` | 不经支付直接给"级别 + 时长"：免费试用、兑换码、运营发放、补偿、业务发放；不引用商品 | 赠送、补单 |
| 时长 | `Term`（`membership_terms`） | 一份卡的事实：级别、来源、件数 × 时长、原始发放时刻；还能用多久由时段推导。一笔会员卡订单或一次授予各产生一份 | 会员期 |
| 时段 | `Segment`（`membership_segments`） | 时长放在时间线上的结果，或订阅按 Apple 状态投影的访问时段；已经过去的部分不改 | |
| 卡 | 来源是订单或授予的时长 | 订阅以外的会员，都按"卡"放置（买 3 个月也是一张卡） | 一个月 |
| 放置 | `place` | 由"时长 + 订阅时段 + 现在"算出卡放在哪里的纯函数，唯一的一处 | 续期、顺延 |
| 重排 | `rearrange` | 改了事实之后调用放置、把结果写回库，刷新快照 | |
| 让位 | `ChangeCut` | 已开始的卡截到现在，剩余部分回去排队 | 暂停、冻结 |
| 判断 | `standing`（`allowCard`、`allowSubscription`、`allowTrial`） | 用户发起的事现在能不能做、不能的原因 | 资格 |
| 会员快照 | `MembershipState`（`membership_states`） | 每个用户现在的级别、保持到什么时候、版本号 | |
| 级别变化事件 | `MembershipChanged` | 级别变化时发给业务模块，带版本号 | 权益变化 |
| 变动记录 | `MembershipChange`（`membership_changes`） | 一份时长被加入、截断、收回的记录，带起因和前后位置 | 收回日志 |

**售卖**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 商品 | `Product` | 卖的东西，渠道无关：会员卡或订阅，带级别（会员卡还带时长）；只用于售卖 | SKU |
| 上架项 | `Listing` | 商品在一个渠道、对某些端的售卖方式：价格、可见范围、上下架时间；商店渠道里对应一个渠道商品（`external_ref`） | |
| 条件 | `Conditions` | 谁能看到、用到：端、系统、版本、最低会员级别、业务登记的资格规则；空的项不限 | 受众 |
| 资格规则 | `EligibilityRule` | 业务按名字登记的判断（新用户、注册多久以内等），免费试用和优惠按名字引用；谁有资格是业务策略 | 白名单 |
| 免费试用 | `Trial`（`trials`） | 全项目一份设置：给哪一级、多长、资格规则、启用与否；每人一次 | 体验会员 |
| 优惠 | `Promotion` | 我方算价时的减价：按百分比或每件减多少 | 折扣活动、促销 |
| 优惠码 | `Promotion.Code` | 下单时输入才用的优惠；没有码的优惠满足资格自动适用 | 兑换码、券 |
| 兑换码 | `RedeemCode` / `RedeemBatch` | 输入一个码得到一份授予，按批次生成，一个码只能兑换一次 | 卡密、优惠码 |
| 报价 | `Offer` | 一个上架项此刻对某个用户、某个端能不能买、自动适用的优惠 | |

**订单与支付**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 渠道 | `Channel` | 收钱的一方（微信支付、支付宝等），按能力实现接口 | 支付方式 |
| 支付环境 | `PaymentEnv` | 客户端调起支付的环境（电脑浏览器、手机浏览器、微信内网页、App、小程序……），由客户端自报的端、系统和网页容器推出 | 支付场景 |
| 支付场景 | `payment_scene` | 渠道在某个支付环境里用的调起方式（扫码、H5、JSAPI、App），由服务端选，客户端不声明 | 支付渠道 |
| 订单 | `Order` | 一个用户在一个渠道买一个商品；`kind` 是购买（`purchase`，含订阅首购和级别变化）或订阅续费（`renewal`） | 交易 |
| 订单号 | `OrderNumber` | 订单 ID 的对外写法，也是渠道的商户订单号 | 流水号 |
| 渠道交易号 | `channel_txn_id` | 渠道给一笔支付的编号，只能入账到一笔订单 | 支付单号 |
| 调起参数 | `Invocation` | 预下单后给客户端拉起支付的参数，有有效期 | 支付链接 |
| 入账 | `ConfirmPayment` | 渠道确认支付后把订单改为已支付；判断通过时放进会员时长，不通过时记待处理并自动退款。同一笔支付只入账一次 | 发货 |
| 渠道通知 | `ChannelNotification` | 渠道主动推来的状态变化，验签后先存进收件箱再处理 | 回调 |
| 查单、关单 | `QueryPayment`、`ClosePayment` | 向渠道查询订单状态；关闭渠道里没付的订单 | |

**退款**

| 术语 | 代码 | 含义 | 不说成 |
|---|---|---|---|
| 退款 | `Refund` | 把钱退给用户的一笔记录，状态由渠道的结果决定 | 撤单 |
| 退款单号 | `RefundNumber` | 退款 ID 的对外写法，也是渠道的商户退款单号，重试一直用它 | |
| 可退余额 | `refundable` | 实付减去没有失败的退款（已退、正在退、异常的都占用） | 剩余金额 |
| 收回 | `revokeTerm` | 全额退款、后台收回授予、作废兑换码批次时收回时长：生效中的截到现在，排队的删除；已经用完的不动 | 回收、撤销 |
| 待处理 | `Issue` | 钱收了但不该发放、退款没退成等要人工处理的记录 | 异常单、工单 |

## 级别、商品与来源

### 级别

业务在业务能力清单 `internal/app/capabilities_billing.go` 里登记 1 到 3 个级别和名称（`definitions.go` 的 `Service.SetLevels`）：

```go
// internal/app/capabilities_billing.go 的 registerBillingCapabilities 里，改已有的这一行，不在别处再调一次
b.SetLevels(
	billing.Level{Level: 1, Title: "基础版"},
	billing.Level{Level: 2, Title: "专业版"},
	billing.Level{Level: 3, Title: "旗舰版"},
)
```

少于 1 个、多于 3 个（`domain.MaxLevels`）、不从 1 连续、缺名称或登记两次（只能调用一次）时启动 panic。业务以后减少级别（如三级减为两级）时，
已有的更高级别的时长、商品、订阅时段按最高登记级别对待（读、放置、显示都按它，`maxLevel`、`LevelTitle`），不改数据；
保存商品、授予、试用、兑换码批次、优惠条件时级别必须已登记（`requireLevel`）。

### 商品：两种，只用于售卖

| 类型 | 内容 | 卖法 |
|---|---|---|
| 会员卡（`membership_card`） | 级别 + 时长 | 一次性付费，可以一次买多件；微信支付、支付宝、小程序虚拟支付 |
| 订阅（`subscription`） | 级别 | Apple 自动续费；周期由 App Store Connect 决定，商品不写时长 |

商品（`products`）字段：编码、名称、说明、类型、级别、时长（只有会员卡）、状态。会员卡的时长是 ISO 8601 写法，不超过 `P10Y`。
发布后（不是 `draft`）编码、类型、级别、时长不能改（`product_immutable`），也不能改回草稿（`product_unpublishable`），要改就
新建商品。价格不在商品上，在上架项上。

### 来源

| 来源 | 谁发起 | 判断不通过时 |
|---|---|---|
| 订单（会员卡、订阅） | 用户付款 | 拒绝下单；付款后才发现的按"入账前重新校验"处理 |
| 免费试用 | 用户领取 | 拒绝 |
| 兑换码 | 用户兑换 | 拒绝，码仍可用 |
| 运营发放、补偿 | 员工在后台 | 不拒绝，按放置规则排队 |
| 业务发放 | 业务模块入队 `events.GrantRequested` | 不拒绝，按放置规则排队 |

时长和时段都记来源（`domain.SourceType`）：订单（`order`）、授予（`award`）或商店订阅（`subscription`）。订阅不产生时长，
只有按 Apple 状态投影的时段。

### 币种

`BILLING_CURRENCY`（默认 `CNY`）是项目唯一的币种：上架项一个价格（`Listing.AmountCents`），优惠的减价金额一个数，兑换码批次的
结算价，我方定价的订单金额都是这个币种。启动时只做纯配置校验（`config.go` 的 `checkCurrency`，不查库）：三位大写的 ISO 4217
代码，每个启用的我方定价渠道都能收它（渠道用 `channel.Def` 的 `Currencies` 声明，微信支付、支付宝、小程序虚拟支付只收人民币），
否则拒绝启动。

订单记下自己的币种，退款、展示都用订单上的币种，所以**改币种只影响之后的新订单**，不需要处理历史订单。但上架价格和优惠金额
不带币种，改配置时要**同时改全部上架价格和优惠金额**，否则旧数字会按新币种收钱。Apple 订阅由 Apple 按地区定价，订单照实记录
Apple 报告的金额和币种（`amount_known` 规则见"Apple 自动续费订阅"），不参与我方算价。

## 规则：放置与判断

规则只有两条，都由同一份输入（时长、时段、订阅）计算：**放置**决定时长放在时间线的哪里，**判断**决定用户发起的事能不能做。
下面的场景表从这两条推出来，只作说明。实现在 `internal/modules/billing/domain/membership.go`（放置）、`judge.go`（判断）、
`service_membership.go`（重排、读路径）。

### 放置（`place`）

1. 卡（所有非订阅时长）按"级别从高到低，同级按原始发放时刻"排队，首尾相接；正在生效的那份是它所在级别的第一份。
2. 订阅不移动。有覆盖现在的订阅时，卡从这些订阅中最晚的访问结束（`subscriptionAccessEnd`，`grace` 时含宽限期）开始放；
   没有时从现在开始放。不看订阅和卡的级别，也不看自动续费：订阅续费时访问结束后移，重排时还没开始的卡跟着后移；关闭
   自动续费时访问结束不变，卡已经排在它后面。
3. 订阅不覆盖现在（`on_hold`、访问已结束但还没同步到续费、过期、撤销、退款）时不挡卡。之后续费或恢复，订阅重新覆盖现在，
   按第 2 条：已开始的卡从现在截断，剩余部分回去排队；已经过去的部分不改。

"让位"只有两种，都由上面推出：已开始的卡被一个覆盖现在的订阅覆盖（第 2、3 条）；有一份级别更高、此刻就能开始的卡
（第 1 条）。其它已开始的时段不动。规则只看订阅的两项事实：是否覆盖现在、访问结束；以后加其它订阅渠道，只需提供这两项。

### 判断（`standing`）

"有订阅"指状态 `active`、`grace` 或 `on_hold`、没有注销清理的订阅（过期、撤销、退款的不算）。

**会员卡、兑换码、免费试用**（`allowCard`、`allowTrial`），按顺序：

| 情况 | 结果 | 错误码 |
|---|---|---|
| 有本人购买的订阅，状态 `active` 或 `grace`（不论是否自动续费） | 拒绝：订阅到期后再买；想换级别在 Apple 订阅里升级 | `subscription_active` |
| 有本人购买的订阅，状态 `on_hold` | 拒绝：Apple 扣款失败，请更新付款方式，或取消订阅后再买 | `subscription_on_hold` |
| 有家庭共享的订阅，状态 `active` 或 `grace` | 拒绝：已通过家庭共享获得会员 | `subscription_family_shared` |
| 有家庭共享的订阅，状态 `on_hold` | 拒绝：家庭共享的订阅扣款失败，请联系家庭组织者 | `subscription_family_shared`（另一条文案） |
| 想要的级别低于现在的级别（会员卡、兑换码） | 拒绝：等当前级别用完 | `plan_change_unsupported` |
| 免费试用：领过 | 拒绝 | `trial_used` |
| 免费试用：现在有会员，或没启用、不满足资格规则 | 拒绝 | `trial_unavailable` |
| 其它 | 允许，按放置规则放 | |

订阅期间不能买卡，不论是否自动续费，堵住"关闭自动续费、买卡、再打开"的口子。`on_hold` 时用户没有会员，排在订阅后面的卡已按
放置第 3 条接上，所以拒绝买新卡不会让用户无会员可用。

**订阅**（iOS 下单，`allowSubscription`）只有一条：想要的级别低于**不含本人订阅**的现在的级别时拒绝（`plan_change_unsupported`）。
本人已有订阅时换级别是 Apple 订阅组内的升降级（升级立即、降级下次续费），交给 Apple，我方不判断。

判断只用 billing 自己的事实，不调资格规则（规则不能在事务里调用，见"条件"）；试用和优惠的资格规则在事务前另外判断。商品列表、
下单、入账前重查、领试用、兑换都调同一个判断，所有用户发起的入口都在事务开头先 `LockUser`，再判断、再放置。

### 场景（由上面推出）

| 当前 | 得到 | 结果 |
|---|---|---|
| 没有会员 | 会员卡或订阅 | 立即生效 |
| 卡 | 同级的卡 | 接在后面 |
| 卡 | 更高级别的卡 | 立即生效；当前的卡截断，剩余部分排到它后面 |
| 卡 | 更低级别的卡 | 用户发起：拒绝；员工、业务发放：排在当前级别用完之后 |
| 卡 | 同级或更高级别的订阅 | 订阅立即生效；卡截断，剩余部分排到订阅后面，订阅一直续就一直排着 |
| 卡 | 更低级别的订阅 | 拒绝 |
| 卡 | 家庭共享的订阅出现（用户没有操作） | 订阅生效，卡截断、剩余部分排到后面；家庭共享级别低于卡时，用户在订阅期间是较低的级别 |
| 订阅 | 员工、业务发放（任何级别） | 排在订阅后面，订阅结束时接上 |
| 订阅 | 用户发起的会员卡、兑换码、试用 | 拒绝（判断表前四行） |
| 订阅 | 另一个级别的订阅 | Apple 组内升级（立即）或降级（下次续费） |
| 订阅进入 `on_hold`，或访问结束还没同步到续费 | | 排在后面的卡从现在接上；之后续费或恢复，卡再让位 |
| 订阅续费 | | 排在后面的卡跟着后移 |
| 订阅过期、撤销、退款 | | 排在后面的卡从现在接上 |
| 收回正在生效的卡（全额退款、后台收回、作废兑换码批次） | | 截断到现在，排在后面的从现在接上 |
| 收回还在排队的卡 | | 删除，后面的往前挪 |
| 下单后、入账前情况变了 | | 入账时用同一个判断重查，不通过就不发放、记待处理并全额退款（见"入账前重新校验"） |

**续费晚到的连带效果**：Apple 续费晚于访问结束时（订阅同步安排在访问结束后 1 分钟），排队的卡会先放上几分钟；续费到达后订阅
重新覆盖现在，卡从现在截断、剩余换成秒，多一条变动记录。这段已经过去，不改。这是放置第 3 条的结果，不是缺陷。

## 时间线

### 时长是事实，时段是放置结果

**时长**（`membership_terms`，`domain.Term`）只存不变的事实：级别、来源、件数 × 时长（如 3 × `P1M`）、原始发放时刻（排序用）和
收回状态。它放在哪里、还剩多少都由时段推导，剩余量没有第二个来源：

- **原始长度**是第一次开始时按 `BILLING_TIMEZONE` 的日历算出的长度：第一段的起点加件数 × 时长（`Period.AddTo`），所以一个月是
  日历上的一个月（1 月 31 日起的一个月到 2 月末）。已开始的时段起点不会再改，原始长度不需要存；没开始过的从放置起点算；
- **已用**是各段已开始部分（截到现在）之和，**剩余** = 原始 − 已用。

每次重排后每份没用完的卡都一定被放置（有覆盖现在的订阅时放在访问结束之后，没有时从现在放），所以截断后的剩余部分在同一次
重排里就成了一段还没开始的时段。一份时长的状态由 `statusOf` 判断：没有已开始的时段是没开始过；最近开始的时段覆盖现在是
生效中；其它按剩余是否大于 0 分为等着放和用完了。对外（后台的 `remaining_seconds`、订单详情和排队的时长）输出的剩余也这样
推导（`remainingOf`）：生效中是时段结束 − 现在，开始过、等着放的是原始 − 已用，用完或收回的是 0，没开始过的不输出（就是
件数 × 时长）。日历形态换成固定时长只发生在第一次开始时（原始长度在那一刻定下）。

收回的时长记 `RevokedAt`，不再放置。**时段**（`membership_segments`）是时长按放置规则放在时间线上的结果；订阅的时段由 Apple
状态投影（`service_subscription_projection.go`），不是时长。

### 不变量

1. 同一用户从现在起任意时刻至多一个级别覆盖；过去的部分不改。唯一例外：多个订阅之间的重叠（本人订阅加家庭共享、两个 Apple ID），
   由 Apple 决定，我方不移动订阅，现在的级别取覆盖现在的最高级别。
2. 卡按"级别从高到低，同级按原始发放时刻"首尾相接、不留空档；被打断的剩余部分保留原始发放时刻。
3. 每份没收回的时长：各段时段长之和（已用 + 生效中到结束 + 还没开始的）= 原始（第一段的起点按日历加件数 × 时长）。
4. 订阅不移动；卡不与覆盖现在的订阅重叠。
5. 只有判断通过的，才允许用户发起。

`timeline_property_test.go` 的 `TestTimeline_MatchesReferenceModel` 用独立的参考模型对随机操作序列逐步核对这些不变量，
`membership_test.go` 是按问题构造的具名反例。

### 重排：唯一的放置计算

所有改动（入账、领试用、兑换、发放、退款收回、后台收回、作废兑换码批次、订阅投影、快照到期）都在同一事务里先 `LockUser`，
改完事实再调同一个 `rearrange`：

1. 一个事务只取一次现在；`starts_at` 早于现在才算已开始；
2. 已开始、要让位的时段截到现在；
3. 按规则重新放置每份还有剩余的卡（开始过的按原始 − 已用，没开始过的按件数 × 时长从新起点按日历算），还没开始的卡时段换成
   放置结果（位置没变的原样保留）；
4. 前后没有变化时不写库、不发事件；级别或快照的有效期变了刷新快照，级别变了版本加 1 并在同一事务里发布
   `billing_membership_changed`。

重排是"时长 + 时段 + 现在"的纯函数：同一时刻重跑结果相同，更晚重跑只多出"已开始"的部分，剩余量不变，所以不写库。
排队的时长随订阅续费、前面的时长变化跟着移动时不写变动记录（位置由规则算出，剩余量没变）。

**快照与定时任务**：快照（`membership_states`）存现在的级别和 `valid_until`（在没有新数据时级别最晚什么时候变）。只因时间流逝的
变化（卡到期、订阅访问结束后排队的卡接上）没有别的事务触发，由 `billing_membership_sweep` 每分钟对 `valid_until` 已到的用户
调同一个重排（`Service.RefreshDueMemberships`），锁顺序和其它入口一样先 `LockUser` 再 `LockState`。

**读路径**：`Level` 读快照；快照的 `valid_until` 已过、定时任务还没处理时，在内存里跑同一个放置得出现在的级别（不写库），所以
定时任务前后读到的结果一致。`GET /v1/billing/membership`、后台用户的会员、判断函数和注销前确认都在内存里放置（`currentTimeline`）。

### 变动记录

`membership_changes`（`domain.MembershipChange`）每条记一份受影响的时长：加入（`added`）、截断让位（`cut`）、收回（`revoked`），
带起因（`ChangeCause`：订单、试用、兑换、发放、订阅、退款、后台收回、作废兑换码批次、到期重排）和前后位置、当时的剩余量（只是记录，不参与放置）。订单详情
按来源、退款详情按起因读取，用户的会员按用户分页读取（`PageChangesByUser`，时间倒序）。后台读取一律不加锁、不开事务。

## 退款：固定规则

| 退款 | 会员卡 |
|---|---|
| 全额，或渠道要求立即收回（`RevokesAccess`） | 收回这笔订单的时长：生效中的截到现在，排队的删除，后面的接上；已经用完的只退钱 |
| 部分 | 只退钱，不动时长 |

实现在 `service_refund.go` 的 `reclaim`，在记下退款成功的同一个事务里执行；"全额"指这次退款等于退款前还没退的金额，所以部分退款
后再退剩下的，第二次收回。其它情况（一笔多件只退一件、给订阅用户补偿等）由运营用退款加授予处理。Apple 订阅的退款、撤销、
反转见"Apple 自动续费订阅"。级别变化事件的 `reason` 是 `refund`。

退款流程：

`internal/modules/billing/domain/service_refund.go`。员工经后台 `RefundOrder` 发起，或系统发起（入账时不能发放）。员工填写的
`reason` 会发给渠道并出现在用户退款消息里，`note` 是只存库的内部说明。

- **流程**：锁住订单，建 `pending` 的退款单（`refunds`）并在同一事务里入队 `billing_refund`；任务在事务外先按退款单号
  查询渠道，查不到才发起；结果对齐到退款单时锁住它，只从 `pending`、`abnormal` 变一次。成功的同一事务里累加订单的
  `refunded_cents`、按上表收回时长；渠道明确拒绝、重试也不会成功的（超过退款期限、订单状态不允许、参数错误）记为 `failed`、
  释放预留的金额；商户在渠道的余额不足时这次申请没有被受理，退款单保持 `pending`、仍占用金额，充值后由定时对齐用原单号
  重试（两家渠道的建议，不需要员工重新发起）；渠道退款异常的记为 `abnormal`（仍占用金额，要在渠道的商户平台人工处理，
  之后可能变为成功）。失败、余额不足、异常各记一条待处理。退款通知带着结果时在通知的事务里对齐，
  不带时入队查询；`billing_refund_sweep` 每 5 分钟把超过 5 分钟没有结果的退款再入队。
- **渠道里发起的退款**（声明 `domain.ChannelRefundReporter` 的渠道，目前是小程序虚拟支付；其它渠道行为不变）：退款通知的
  退款单号对不上本渠道的我方退款时，按渠道发起的退款处理（`applyChannelRefund`，在通知的事务里）：不成功的只记日志；成功的
  按订单号找订单，新建一笔 `initiator = channel`、已成功的退款单（`channel_refund_id` 是渠道退款单号，按它只记一次，重放时
  核对订单与金额），累加 `refunded_cents` 并按上表收回。订单不存在、不是本渠道的、没支付、金额超过已成功退款之外的余额
  （`amount_cents - refunded_cents`，不扣我方未完成退款的预留：钱已经退了）、同一个渠道退款单号记在别的订单上，都不写退款，
  通知记为 `failed` 并记待处理。订单还没有、或还没在本地入账时（退款推送可能比入账先到：渠道里已退款的订单查单
  仍是"已支付"）返回错误交给队列重试，订单入账后再记账收回，超过 24 小时仍对不上才记待处理，所以不会出现钱退了时长还在。
  同时实现 `Refunder` 和 `ChannelRefundReporter` 的渠道登记时直接拒绝：两种退款的余额口径不同（我方发起时预留未完成的
  退款，渠道发起时只扣已成功的），先统一口径再放开。渠道退款通知不带币种，记账用订单的币种。
- **防重复退款**：
  - 发起时锁订单，按 `(订单, Idempotency-Key)` 去重（员工的重复提交返回同一笔，换金额返回 `idempotency_key_reused`；
    系统发起的 Key 由原因推出，同一个原因只退一次），金额不超过可退余额（实付减去没有失败的退款，正在退、异常的也占用），
    超过返回 `refund_exceeds_refundable`；
  - 发给渠道的商户退款单号是退款 ID（`domain.RefundNumber`，与订单号同一种写法），渠道按它去重，超时、重试都用同一个
    单号，不会退两次；
  - 收回时长只随退款单那一次状态变化执行，已经收回过的再收回什么也不做。
- **待处理记录**（`payment_issues`，同一个问题按去重键只记一条）：重复支付（订单已被另一笔交易支付，后到的那笔要退款；
  通知和查单两条路径都记 `duplicate_payment`）、通知处理失败（金额不符、找不到订单等，通知本身记为 `failed`）、查单或
  关单扫描查到的支付与订单不符（不入账，关单扫描只关本地订单）、入账时不能发放、退款失败、商户余额不足、退款异常、要自动退款
  而渠道不能退。`Service.PageIssues`、`ResolveIssue` 给后台列出和标记已处理。

## 订单与支付

- **上架项**（`product_listings`）是"商品在某渠道、对某些端"：价格来源（`merchant` 我方定价 / `channel` 渠道定价）、项目币种的
  一个价格（我方定价时必填，渠道定价时是参考价，0 表示没有）、可见范围（条件里的端、系统、版本）、上下架时间。
  同一渠道商品只有一个上架项。
- **订单**（`orders`）一单一渠道一个商品，金额只来自服务端（上架价 × 件数 − 优惠）；按 `(user_id, Idempotency-Key)` 幂等。对外
  订单号是订单 ID 的 Crockford Base32（`domain.OrderNumber`，26 位），也是渠道的商户订单号。`domain.Service.ConfirmPayment`
  在一个事务里把订单改为 `paid`，判断通过时放进这笔订单的会员时长（件数 × 商品时长）；重复确认同一笔交易什么也不做；订单已被
  另一笔交易支付过返回 `ErrPaidByAnotherTransaction`（重复支付，要退款）；金额或币种不一致时不入账，返回 `ErrPaymentMismatch`
  （告警）；关单后才确认的照常入账；确认方的渠道与订单不一致也按 `ErrPaymentMismatch` 处理。
- **入账前重新校验**（`ineligibility`）：下单之后、付款之前情况可能变了（付款前订阅出现；先下一笔低级别的卡不付，买了高级别的卡
  再回来付）。钱已经收了，不能拒绝入账，所以订单照常改为 `paid`，但不发放、记一条 `ineligible_payment` 待处理、释放优惠，并由
  系统发起全额退款（渠道不能退款时——小程序虚拟支付——记 `refund_unavailable`）。重查用会员卡同一个判断（`allowCard`），在
  `MarkPaid` 之前；发放结果（`orders.fulfillment`：`delivered` / `undeliverable`）与 `paid` 一次写入，不会出现已支付却不知道发没发的
  订单；商店订阅订单不经这一步，为空串。重查和发放都在同一个用户锁（`LockUser`）里，同一用户的两笔订单并发入账时，后一笔看到
  前一笔发放的结果。入账和退款成功都**先拿用户锁再锁订单**。
- **能不能买**只在 `offer`（`internal/modules/billing/domain/offer.go`）里判断：商品已发布、上架项对客户端可见、渠道在客户端可用的
  渠道里并且已启用、渠道能卖这类商品、iOS 端不用我方发起的支付（`Offer.Unavailable`，不出现在商品列表里）；判断函数的结果
  （`Offer.Ineligible`，会员卡按 `allowCard`，订阅按 `allowSubscription`：商品列表照常展示、标成不能买）；自动适用的优惠。商品列表
  和下单共用。持有低级别的卡时买高级别的卡按原价买，立即生效，低级别的剩余排到它后面（不按剩余折价）。
- **到账以渠道为准，本地向渠道对齐**（`internal/modules/billing/domain/service_payment.go`）：通知、查单、关单扫描三条路径
  都走 `ConfirmPayment`，谁先到、到几次都只入账一次。
  - 通知：`POST /v1/billing/notify/{channel}` 读原始请求（请求头、查询参数、请求体）交给渠道验签，验签失败不落库、应答失败。
    按渠道归一化后的类型（`domain.NotificationKind`）处理：结果（支付、退款，默认）写进收件箱
    `channel_notifications`（`(渠道, NotificationID)` 去重）并在同一事务里入队 `billing_channel_notification`，再应答；信号
    （小程序虚拟支付的发货推送）不进收件箱，在 4 秒总时限内当场查单入账，订单已支付且放进了会员时长才应答成功（应答成功渠道即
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
  - 关单（`billing_order_sweep` 入队、`SyncOrder` → `closeExpired` 执行）：处理过期的 pending 订单：先查单，已付的入账；渠道里
    待支付的先在渠道关单（`Closer`），再改为 `closed`。关单失败（包括查单和关单之间用户恰好付了款）时这次跳过，下次重新查单，
    查到已支付就入账。渠道里没有这笔订单、已关闭或渠道已经停用的只关本地订单（过期后渠道不会再收款）。查到已支付但与订单
    不符的记待处理后同样本地关单，不再被每一轮扫描取出来。
  - 取消：`POST /v1/billing/orders/{id}/cancel`（`Service.CancelOrder`，按用户限流，计数独立于兑换码）是用户放弃一笔
    待支付订单。**只有确定它再也付不了款时才关单并释放优惠**，而"确定"只来自渠道的事实或过期：渠道关单成功、渠道里已关闭、
    订单已过期（与扫描相同）。不看本地快照（如还没有调起参数）：并发的下单请求随时可能写入参数交给客户端。渠道里"没有这笔
    订单"也不算（支付宝在用户输入密码前查单就是没有，交易仍可能在过期前创建并支付），渠道不能关单、商店订单、渠道已停用、
    调用渠道失败也一样：订单保持 `pending`，到期后由扫描处理，以免同一个"每人一次"的优惠被用两次。查到已支付就入账、不关单；
    关单失败再查一次，已支付入账、已关闭收尾、其余保持 `pending`。接口总是返回处理后重新读取的订单（`closed` / `paid` /
    `pending`）；只有调用渠道失败（`domain.ChannelCallError`）按无法保证处理，本地错误照常报错。
  - 三条路径共用 `service_payment.go` 里的三块：`alignPayment`（查一次单，已支付就入账或记待处理，返回查单结果）、
    `closeAtChannel`（按查单结果在渠道关单）、`closeLocally`（只对 `pending` 生效的本地关单，同一事务释放优惠，所以与入账、
    另一次关单并发时只释放一次）。

## 授予与免费试用

`internal/modules/billing/domain/service_award.go`。授予（`awards`）是不经支付的一次发放：直接给"级别 + 时长"，不引用商品，
产生一份来源是 `award` 的时长，按放置规则放。时长不超过 `P10Y`，级别必须已登记。没有金额，所以没有部分退款，收回时一律全部收回。
来源有五种（`AwardSource`）：

| 来源 | 例子 | 谁发起、从哪里 |
|---|---|---|
| `trial` 免费试用 | 新用户领 7 天会员 | 用户，`POST /v1/billing/trial`（`StartTrial`） |
| `redeem` 兑换码 | 输入运营发的码，换一个月会员 | 用户，`POST /v1/billing/redeem`（`Redeem`） |
| `admin` 运营发放 | 运营给某个用户送一个月会员 | 员工，后台用户的「会员」页签（`GrantAward`） |
| `compensation` 补偿 | 服务故障，给受影响的用户补 3 天 | 员工，同上 |
| `business` 业务发放 | 邀请好友成功送会员 | 业务模块，入站事件 `billing_grant_requested`（`HandleGrantRequested`） |

- 用户领到试用、兑换成功时，接口返回这一笔授予（`BillingAward`）；前台没有授予列表，后台在用户的「会员」页签里查看；
- 任何来源的授予都能在后台收回（`RevokeAward`）：生效中的截到现在，排队的删除，后面的时长接上；级别变化事件的 `reason` 是
  `revoked`，发放时是 `award`。时长已经用完（到期）的不能收回（`award_used_up`）：收回不再改变会员，员工不需要做这个操作。
  后台授予记录的 `used_up` 由用户的时长和时段推导（`usedUp`，与剩余量同一口径），界面据此显示"未用完 / 已用完 / 已收回"，
  只给未用完的显示收回。作废兑换码时，已兑换的授予不论用没用完都记为收回（变动记录的起因是 `redeem_batch_void`），批次进度按
  授予状态统计；时长已经用完的由 `revokeTerm` 跳过，不留变动。
- **运营发放、补偿**：`GrantAward`（后台），选级别、填时长，用户必须存在且没有注销；不拒绝，按放置规则排队：订阅用户收到的
  发放不论级别都排在订阅后面，订阅结束时接上，不加提示、不加特例。补偿送时长还是送优惠码是业务的决定，
  这里只负责发放并留下记录（员工、原因）。按 `(员工, Idempotency-Key)` 去重，重放返回原授予，同一个 Key 换内容返回 409；
  试用和兑换产生的授予不受这个索引影响。
- **业务发放**：业务模块自己的玩法（邀请奖励、签到奖励、活动赠送）不写进 starter，而是请求 billing 发放一段会员。业务
  在自己的 domain 定义端口（如 `RewardGranter.Grant`），在业务事务里调用；组合根适配器用 `queue.Inserter.InsertTx` 在同一个
  事务里入队 `events.GrantRequested`（kind `billing_grant_requested`：`grant_id`、`user_id`、`level`、`duration`、`reason`），
  业务事务回滚时请求也不存在。billing 的 worker 调 `HandleGrantRequested`，按 `grant_id` 幂等（比较用户、级别、时长；没有员工的
  授予之间唯一，`uk_awards_staff_id_idempotency_key` 是 `NULLS NOT DISTINCT`）。事件不合法、级别没登记、时长不合法、用户不存在
  或已注销、同一个 `grant_id` 内容变了时记错误日志后丢弃，其它错误交给队列重试。后台授予记录里来源是"业务发放"，可以收回。
  `internal/app` 的 `TestBilling_CrossModuleChains` 演示了这条链路（`rewardGranter`）。
- **免费试用**：`internal/modules/billing/domain/service_trial.go`。全项目一份设置（`trials`，一行，主键固定为 1，保存用 upsert）：
  启用与否、级别、时长、条件（只能写资格规则，`trialFields`）。
  - 只给现在没有会员、没有订阅、没领过的用户（`allowTrial`），领到时什么都没有，所以试用总是立即生效、从不排队。每人一次（含
    已收回的）由 `uk_awards_user_id_trial` 保证，并发领取只成功一次。领取人数（`TrialClaims`）按来源是试用的授予统计，含已收回的，
    与每人一次同口径。授予记下领取时的级别和时长，之后改设置不影响已领的。
  - 资格规则判断时 `EligibilityQuery.Trial` 为 true。"买过就不能试用"不内置在试用里，业务能力清单预置的 `never_paid` 在试用上
    勾选即可。
  - **领取与修改的并发**：分两段。资格规则是业务回调、可能读别的模块，不能在事务里调用（见"条件"），所以先在事务外读出设置，
    判断启用、判断函数和资格规则；再开事务，先锁用户（与同一用户的入账、兑换串行），对设置加共享锁重读（`LockTrial`，
    `FOR SHARE`），版本与判断时一致才按这次读到的级别和时长发放，变了就按新版本重新判断（最多 `trialAttempts` 次）；"有没有
    会员、有没有订阅、领没领过"在用户锁里用同一个判断重查。后台保存设置是带版本条件的 upsert，要等正在进行的领取提交：修改
    先提交的，领取按新设置判断（停用了就 409 `trial_unavailable`）；领取先持锁的，修改等它提交，这笔授予按修改前的设置。锁的
    顺序固定为先用户、后设置，修改只锁设置，不会死锁。规则的结果来自事务前，与并发的付款之间有窗口（刚付款的用户可能同时领到
    `never_paid` 试用），这是规则在事务外判断的代价。
  - 前台 `GET /v1/billing/trial`（`AvailableTrial`）和领取用同一个判断，能领的点了就能领到（除非两次请求之间状态变了）。

## 兑换码

`internal/modules/billing/domain/service_redeem.go`、`redeem.go`。`CreateRedeemBatch`（后台）按批次生成：每个码兑换一份批次上的
"级别 + 时长"的授予（来源 `redeem`）；结算价按项目币种，只用于报表。码是 16 位 Crockford Base32（`XXXX-XXXX-XXXX-XXXX`，约 80 位
熵），明文只在生成时返回一次，库里只存规范化后的 SHA-256。

- **兑换**（`Redeem`）在一个事务里：先锁用户，校验批次状态和有效期，用判断函数（`allowCard`）判断批次的级别，条件更新把码从
  `unused` 改为 `redeemed`（并发兑换只有一个成功），每人限一个的批次写 `redeem_claims`（主键冲突即兑换过），写入授予并放置；任一步
  不满足整体回滚，码仍然可用。输入忽略大小写、空格和连字符，`O` 当 `0`，`I`、`L` 当 `1`。
- **不让人枚举**：码不存在、已作废、已被别人兑换、批次不在有效期一律 `redeem_code_invalid`；只有自己兑换过时
  `redeem_code_used`。前台接口按 IP（每分钟 20 次）和用户（每分钟 5 次）限流，配了 Redis 时多实例共享额度。
- **端的限制**：Apple 不允许 App 内用自己的码解锁功能，只在 `BILLING_REDEEM_PLATFORMS` 列出的端可用（默认只有 `web`），
  会员随账户在各端生效。
- **作废**：批次和单码作废让未兑换的码立即失效，已兑换的是否收回授予由员工选择。批次收回在作废的同一事务里逐个入队
  `billing_award_revoke`，每个任务只收回一个授予且可以重复执行，详情按 `award_id` 统计已兑换数、按授予状态显示收回进度；
  单码收回仍同步完成（先锁兑换人再改码，与兑换的锁顺序相同）。后台查码只返回哈希和状态，按哈希作废，操作日志不接触明文。批次
  按 `(员工, Idempotency-Key)` 去重，重放返回 `codes_unavailable=true`，不会再次返回明文。

## 优惠

`internal/modules/billing/domain/service_promotion.go`、`promotion.go`。优惠（`promotions`）是我方算价时的减价，只用于我方
定价的渠道：下单金额 = 原价 × 件数 − 每件优惠 × 件数，订单记下 `promotion_id`、`discount_cents`、输入的 `promotion_code`。

- **减价方式**：`percent`（减去的百分比，1 到 99）、`amount`（每件减多少，项目币种）。优惠后每件至少付 1 个最小货币单位，免费
  发放走兑换码或授予。优惠只减价，不另送东西："买就送"用业务发放实现。
- **适用**：没有 `code` 的满足资格自动适用（取减得最多的，一样多取先建的），商品列表在选项上返回优惠价；有 `code` 的下单时输入
  才用。一单最多一个优惠；判断函数不允许买的商品不算优惠。
- **只适用于会员卡**：订阅只在商店卖，价格和优惠在商店里设置，保存优惠时适用商品里有订阅返回 `promotion_product_not_card`
  （`preparePromotion`），后台选商品也只列会员卡。
- **资格**：`product_ids` 限定商品；`conditions` 是谁能用（见下文"条件"，优惠能写全部条件，`min_level` 表达"会员专享价"、资格
  规则表达"新用户特价"），都满足才能用。
- **名额与每人一次**：下单时在同一事务里预占（`promotion_redemptions`）：总次数用条件更新 `used < total_limit` 判断，用完返回
  `promotion_exhausted`；每人一次由部分唯一索引保证，并发下单只有一单用上，其余 `promotion_used`。入账时核销；没付款的
  订单关单时释放，名额和每人一次都还回去；入账时不发放（见"入账前重新校验"）也释放。关单后才收到支付的照常入账并重新
  占用名额（不看上限，钱已经按优惠价收了），但每人一次已经用在别的订单上时不再核销。用户取消订单只在确定旧订单付不了款时
  释放（见"订单与支付"的取消）。
- **加锁顺序**：预占、释放、核销都先锁 `promotions` 行、再碰 `promotion_redemptions`（`postgres/promotion.go` 的
  `lockPromotionOf`）。顺序不一致时，释放旧订单的"每人一次"与同一用户用新订单预占它会互相等待而死锁
  （`TestPromotionRepository_ReleaseAndReserveDoNotDeadlock`）。

## 业务能力清单与条件

### 业务登记的名字

会员分几级、叫什么，以及免费试用、优惠能选的资格规则，只有写代码的开发知道，所以由开发写在**业务能力清单**
`internal/app/capabilities_billing.go`（`registerBillingCapabilities`，`modules.go` 在 billing 构造之后调用它）里，写上给运营看的
名称。这个文件属于业务项目（在 `starter-shared.txt` 里，升级时三方合并），starter 预置了一份示例（几级会员和几条资格规则，以文件本身为准），
后台搭好就能建商品、试用和优惠，业务项目按产品修改。实现在 `internal/modules/billing/domain/definitions.go`。

文件名符合模块删除工具的规则（`*_billing.go`），删除 billing 时随之删除。登记之后：

- **后台只能选**：`GET /admin/v1/billing/definitions`（`Service.Definitions`）返回级别、资格规则，以及 billing 内置的端、系统
  （固定清单，和客户端上报的 `X-Client-Platform`、`X-Client-OS` 一致，系统就是 `clientenv.OSes`），商品、授予、试用、兑换码批次的级别和各处的条件都从中
  选择，页面把名字显示成名称。条件里不选就是不限；需要开发改清单时，后台「系统 › 业务能力」页有"复制给开发的说明"。
- **保存时校验**：级别（`requireLevel`）和条件（`requireConditions`）引用的名字都必须已登记，否则返回 `billing_*_invalid`。
- **后来不再登记**：已经发放的时长照常生效，按最高登记级别对待（见"级别"）；资格规则不再登记时按没有资格处理并记日志，可以
  修改的引用（免费试用、优惠）保存时要重新选。
- **引用关系**：`GET /admin/v1/billing/capabilities`（`Service.Capabilities`）按级别列出卖它的商品（草稿和已发布）、给它的免费
  试用、兑换它的兑换码批次（没作废的）和要求它的优惠（`min_level`），按资格规则列出引用它的免费试用和优惠（`CapabilityRef`，
  含引用方式），包括已经不登记但还被引用的级别和规则。

### 条件

"谁能看到、用到"只有一种写法 `Conditions`（`internal/modules/billing/domain/conditions.go`），空的项不限，写了的都要满足，按
客户端、会员级别、规则的顺序判断（`satisfied`）：

- **客户端**：端、系统、版本范围，由客户端自报，只决定展示，不是安全边界。限定了版本而客户端没报数字版本
  （网页）时不满足。系统对网页、App、小程序都生效（App 由端决定，见 `docs/agents/http.md` 的"客户端请求头"）：只限 `ios`
  的条件也匹配 iOS App 和 iPhone 浏览器，只想限定小程序时同时写端；小程序开发者工具报 `devtools`。
- **会员级别**：`min_level`，用户现在的级别不低于它（"会员专享价"）。
- **规则**：业务登记的资格规则（新用户、注册多久以内、绑过手机号、老用户召回等业务策略，billing 不内置）。业务实现
  `billing.EligibilityRule`（`func(ctx, EligibilityQuery) (bool, error)`，只读），在业务能力清单里用一行
  `b.AddEligibilityRule(billing.Definition{Name: "new_user", Title: "注册 7 天内的新用户"}, ...)` 登记，`Title` 写成
  运营看得懂的"谁能用"。规则不在 billing 的事务里调用（`eligible` 在事务里被调用时直接报错）：其它模块的 Repository 经
  `handle.Resolve(ctx)` 会悄悄加入 billing 的事务，拆分后就没有这个保证，所以调用方在开事务之前判断。billing 只提供自己的事实
  （`Service.HasPaid`：有没有付款成功过的订单，退款了也算；`Level`），其它模块的事实由它们的公开方法提供（如 user 的
  `SignedUpAt`），口径写在清单里。清单预置的几条（如首单优惠用的"从没付过款"）只是示例，每条的口径写在它的 `Description` 里，业务可以
  改口径、删掉或换成自己的。

每处用途只允许其中一部分，保存时拒绝不允许的项（`ConditionFields`）：上架项的可见范围只有客户端（商品列表要逐条判断，不能
每条都调规则）；免费试用只有规则；优惠都能写。

没有地区条件：客户端自报的地区不可信，真要按地区限制（合规、税务）时，业务登记一条用可信依据（IP 定位、账号注册地）判断的
规则。

## 业务模块怎么接入

**先登记级别**：会员分几级、叫什么写在业务能力清单 `internal/app/capabilities_billing.go` 的 `SetLevels`（见"业务登记的名字"）。

**整个接口只给会员（声明）**：在 `api/openapi.yaml` 这个操作的 `security` 写 `[{bearerAuth: [member]}]`，并声明 401、403
（`$ref: "#/components/responses/Forbidden"`）；模块代码什么都不加。门槛只区分会员和非会员（当前级别大于 0 就是会员），不分
级别。前台 server 用 billing 的 `Membership()`（组合根 `modules.go` 的 `membership()`）统一检查，不是会员返回 403
`membership_required`，客户端打开购买页。规则见 [auth.md](../../../../docs/agents/auth.md) 的"给操作加鉴权"。删除 billing
时，声明了会员门槛的模块一起删除。

**查级别（同步只读）**：要按级别区分时用——某个接口只给专业版、按级别给不同内容（"专业版多给 10 张图"）。`billing.Module.Level(ctx, userID)`（`domain.Service.Level`）返回现在的级别，没有会员是 0。billing 不认识
功能，业务按自己的产品规则判断（`level >= 2`）。业务模块在自己的 domain 定义窄端口（如 `MemberLevels.Level`），由组合根用
billing 适配（`internal/app/adapters_billing_<模块>.go`），在开事务之前调用；构造参数引用了 `billingM`，删除 billing 时这个模块
一起删除。前台按 `GET /v1/billing/membership` 的级别展示。

**发放（入站事件）**：业务自己的奖励玩法请求 billing 发放"级别 + 时长"，入队 `events.GrantRequested`，见"授予与免费试用"的业务发放。
业务模块不 import billing（连 `billing/events` 也不 import），删除 billing 时只删适配器，业务模块换一个端口实现。规则见
[queue.md](../../../../docs/agents/queue.md) 的"入站事件"。

**级别变化**：实现 `billing.MembershipListener`（`HandleMembershipChanged(ctx, events.MembershipChanged)`），在
`internal/app/modules.go` 里全部模块构造之后用一行 `billingM.AddMembershipListener(chatM.MembershipListener())` 登记。billing 的
worker（kind `billing_membership_changed`）逐个调用，任一失败整体重试。事件只在级别变化时发（同级续费、同级的卡接上不发），
携带的是变化后的状态（`level`、`previous_level`、`valid_until`、`version`、`reason`）：按 `UserID` 记下处理过的最大 `Version`，不大于
它的直接丢弃，所以必须幂等、不怕乱序；`reason` 只用于日志和展示，不要据此分支。`internal/app` 的 `TestBilling_CrossModuleChains`
演示了发放和级别变化两条链路。

**需要积分的项目**：starter 不提供积分，也不预留扩展点。billing 能提供的事实只有当前级别（`Level`）和级别变化事件
（`MembershipChanged`）。业务项目据此能做的：

- **每期发积分**：积分模块用自己的定时任务按自己的日历（如每月 1 日）给"此刻 `Level ≥ n`"的用户发放，级别变化时按自己的
  规则补发或停发。要按购买日对齐，需要 billing 提供"时长开始"之类的事实，第一个真实需求出现时再设计；
- **卖加油包**：billing 只卖会员，在 billing 之外卖东西要一个"其它模块的商品"扩展点，第一个真实需求出现时再设计。

## 支付渠道

各渠道在外部平台、环境变量、后台和客户端要配什么，以及怎么验收，见 [channels-setup.md](channels-setup.md)。

- **接入方式**：`channel.Defs`（`internal/modules/billing/channel/channel.go`）是已实现渠道的唯一清单，配置校验和运行时的
  注册表都从它推导。每个渠道两步：`Load` 在启动时读并校验自己的配置（环境变量按外部系统命名），`Settings.New` 在
  `billing.New` 里用运行期依赖（`channel.Deps`）构造。每个渠道都有编码 `Name` 和后台显示名 `Title`，再按能力实现 `domain.Checkout`
  （解析支付场景、预下单、查单）、`domain.Closer`（关单）、`domain.NotificationParser`（验签、归一化通知、按渠道要求应答）、
  `domain.Refunder`（按我方的退款单号发起和查询退款），以及可选的 `ProductRefs`（上架项要写的渠道商品标识，带后台表单的字段名和
  说明）、`AmountFloor`（场景的最低单价，建订单前校验）、`DeliveryConfirmer`（要求确认发货）、`EndpointVerifier`（通知地址的 GET
  校验）、`ChannelRefundReporter`（通知渠道里发起的退款）、`RefundGuide`（不能在后台退款时给管理员的说明）
  （`internal/modules/billing/domain/channel.go`）。新能力都由渠道声明才生效，不声明的渠道行为不变；
  外部协议放在 `internal/platform/payment/<渠道>`，只做协议、不认识订单。接入或删除渠道时同步改 `api/openapi.yaml` 的
  `BillingChannel`（enum 和每个渠道的说明），前台接口里的渠道字段都引用它；`channel/spec_test.go` 核对 enum 与 `Defs`
  一致、每个字段都列出了取值。支付场景不在前台接口里（见下一条）。
- **能卖什么**：我方发起支付（`Checkout`）的渠道只卖会员卡；订阅只由商店渠道（`domain.Store`，目前是 Apple）卖
  （`checkoutFor`、`Channels.Options`）。
- **支付环境与支付场景**：客户端不声明支付场景，只自报端、系统（`X-Client-OS`）和浏览器的 User-Agent。`PaymentEnvOf`
  （`domain/payenv.go`）一处推出支付环境：网页按系统分手机、电脑，按容器（`httpserver.ClientInfo.Container`）分微信内、
  小程序 web-view；App 按端；小程序按系统分 iOS 和其它。网页、小程序没报系统时返回 `client_os_required`（商品列表和下单
  都是，不返回空列表，也不按某个系统猜）；不认识的端推出空环境，我方发起支付的渠道都不可用。每个渠道在 `ResolveScene`
  里用一张表把环境映射到自己的场景（一个环境最多一个），场景没开通或当前环境没有它（如沙箱的 iOS）时返回
  `payment_scene_unavailable`。商品列表和下单都经 `offer` 调用它：不可用的上架项不出现在列表里，下单返回同一个错误码，
  在建订单之前，不建订单。场景和应用存在订单的 `payment_scene`、`channel_app` 上，参与幂等比较：同一个
  Idempotency-Key 换了环境（推出的场景不同）返回 `idempotency_key_reused`，重新预下单时用订单上的场景。
- **调起参数的有效期**：`CreatePayment` 返回参数和有效期（渠道扣掉余量），截到订单的有效期后存在订单的
  `client_payload_expires_at` 上。交出的参数在真正写入时至少还能用 1 分钟（`minInvocationWindow`）：保存限定在 5 秒内
  （`invocationWriteTimeout`，超时取消语句、不交出参数），同一条 UPDATE 要求订单和参数的有效期都晚于"开始保存 + 5 秒 +
  1 分钟"，用的是与关单扫描相同的应用时钟。订单剩下的不够返回 `order_expired`（换 Key 重新下单）；订单还够、是渠道给的
  参数太快过期返回 `payment_unavailable`（同一个 Key 重试）。
  过期的参数不再返回给客户端；订单还能支付时，同一个 Key 再调一次下单就重新预下单。订单已过期，或渠道不再接受这个订单
  （`ErrPaymentWindowClosed`：离过期太近、订单号的参数已不能复用）时返回 `order_expired`，客户端换一个 Key 重新下单。
- **币种**：渠道用 `channel.Def` 的 `Currencies` 声明能收的币种，启动时与 `BILLING_CURRENCY` 核对（见"币种"）。
- **预下单**：参数由 `paymentRequest` 一处构造（金额、件数、原价、上架项的渠道商品标识、客户端随下单提交的付款人凭据
  `PayerCredential`），第一次下单和重新预下单相同。渠道在 `Invocation` 里返回核对过的付款人（`orders.payer`）和环境
  （`orders.sandbox`），与调起参数一次写入，之后查单、确认发货都用订单上的，不再依赖用户模块。
- **预下单失败**：`payer_identity_required`（缺付款人在渠道里的身份、凭据无效或不是本人的）原样返回给客户端；其它错误按
  渠道暂时不可用（`payment_unavailable`）处理，用同一个 Key 重试。单价低于渠道在这个场景的下限（`AmountFloor`）时在建订单
  之前返回 `payment_amount_too_low`，不建订单、不占优惠。
- **iOS App 内不能用我方发起的支付卖数字商品**（App Store 规则，对所有 `Checkout` 渠道都成立）：iOS 的上架项不要配这类
  渠道，用上架项的可见范围挡住；`offer` 对 iOS App 的支付环境一律按不可购买处理（`PaymentEnv.checkoutAllowed`），作为配置
  失误的兜底，由 domain 判断、不交给各渠道（iOS 上的浏览器、小程序是别的环境，不受影响）。
- **查单与关单**：`QueryPayment` 返回渠道里的状态（不存在、待支付、已关闭、已支付）；关单扫描先查单，只对待支付的调
  `Closer`，渠道里没有这笔订单或已关闭的只关本地订单。用户付款前查单查不到是正常流程，出站指标里 `error_type` 是渠道的
  错误码（`ORDER_NOT_EXIST`、`ACQ.TRADE_NOT_EXIST`），按渠道的错误率告警要排除它们（见 `docs/agents/observability.md`）。
- **微信支付**（`wechatpay`，`internal/modules/billing/channel/wechatpay.go`，协议在 `internal/platform/payment/wechatpay`）：
  APIv3 直连商户，验签只支持微信支付公钥模式，只收人民币。每个场景用 `WECHATPAY_APP_IDS` 里自己的 appid，没配 appid 的
  场景不可用（`weChatPayEnvScene`）：
  - `native`：电脑浏览器，以及 PC 版微信里的网页（PC 微信能否调起 JSAPI 官方没有写明，扫码在任何情况下都能付），返回
    `code_url`；
  - `h5`：微信外的手机浏览器，返回 `h5_url`（5 分钟有效），上送客户端 IP；H5 支付在微信内调不起；
  - `jsapi`：手机微信里打开的网页，appid 是服务号，经 `internal/app/adapters_billing_user.go` 查用户在服务号下的 openid，
    没有时返回 `payer_identity_required`；返回 WeixinJSBridge 的调起参数；
  - `app`：Android、鸿蒙 App（鸿蒙用鸿蒙 OpenSDK），返回 OpenSDK PayReq 的参数。

  小程序 web-view 里不能发起支付，小程序和 iOS App 都不可用。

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
  三种场景共用一个应用（`ALIPAY_APP_ID`，记在订单的 `channel_app` 上），在 `ALIPAY_SCENES` 里开通（`alipayEnvScene`）：
  - `page`：电脑浏览器，返回收银台的跳转地址 `url`；
  - `wap`：微信外的手机浏览器，返回跳转地址 `url`；
  - `app`：Android App，返回给支付宝 SDK 的 `order_string`。

  微信里（含 PC 微信）付不了支付宝；鸿蒙 App 的支付宝支付未核实，核实前不可用。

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
  `internal/platform/wechat/miniapp`）：小程序内的虚拟商品在所有终端都要用它（iOS 上路由到 Apple 支付）。只卖会员卡；我方定价，
  只收人民币，上架项要填**道具 ID**（`productId`），价格必须与小程序后台的道具价格一致（否则客户端报 -15013）。一个道具只对应
  一个上架项。
  - 小程序与登录共用 `WECHAT_MINI_APP_ID` / `WECHAT_MINI_SECRET`：组合根（`internal/app/adapters_billing_user.go`）用它构造
    `channel.WeChatMini`（code2session + `stable_token`），不另读一份；配了 `WECHATXPAY_*` 却没配小程序时拒绝启动。
  - 只在小程序的支付环境里可用（`weChatXPayEnvScene`）：小程序在 iOS 上是 `miniprogram_ios`（Apple 支付，单价最低 1 元，
    沙箱没有），其它系统（含开发者工具）是 `miniprogram_other`；渠道应用是小程序 AppID。
  - 下单：客户端先 `wx.login`，把 code 作为 `wechat_login_code` 随下单提交；渠道用它换出 openid 和 session_key，核对 openid 是
    这个用户在本小程序下的（登录时记下的），算 `paySig` 和用户态签名，session_key 不保存。`goodsPrice` 是原价单价，有优惠时
    带 `activitySellingPrice`；`outTradeNo` 是对外订单号（只能用一次），所以调起参数的有效期就是订单的有效期，同一个
    Idempotency-Key 重放返回同一份参数。拉起失败（取消、-15007 等）时客户端重新 `wx.login`、换 Key 重新下单。
  - 查单用订单上的 openid 和环境；没有付款人的订单（从没生成过调起参数）不查、按渠道里没有处理。状态 2–5、7–10 是已支付
    （含之后发货、退款、回收广告金、分账回退的），交易号一律是 `wx_order_id`，金额是 `paid_fee`；6 是已关闭；0、1 是待支付；
    官方没列出的状态报错，不当成待支付。微信说 access_token 失效（40001、42001）时丢掉缓存，下一次重新取。没有关单接口，
    不实现 `Closer`：取消返回 `pending`，过期由关单扫描本地关闭。
  - 发货推送 `xpay_goods_deliver_notify` 是信号（见上文"通知"）；推送的环境必须与本部署一致。应答成功等于告诉微信已发货，
    推送路径不调 `notify_provide_goods`。`orders.delivery_confirmed_at` 只在查单核实渠道不再等待发货后
    写入：`billing_delivery_sweep` 每 5 分钟把入账超过 1 分钟、发放了却还没确认的订单逐个入队 `SyncOrder`，查单是待发货（2）才调
    `notify_provide_goods`，已发货（4）或已转入退款等之后的状态直接记下，发货中（3）留给下一轮。推送丢失、入账来自查单、确认
    失败都由它补上；不发放的订单绝不确认发货。后台"同步订单"也会补做。
  - 退款：`refund_order` 要用户态签名，后台退款时没有 session_key，所以不实现 `Refunder`：后台订单页对本渠道显示
    `RefundGuide` 的说明（到小程序后台「虚拟支付 - 交易订单」退款，iOS 订单由用户向 Apple 申请）；入账时不能发放的订单记
    `refund_unavailable`。员工在小程序后台退款、用户向 Apple 退款的结果都由 `xpay_refund_notify` 按"渠道里发起的退款"记账并
    收回（`NotificationID` 是 `refund:<WxRefundId>:<RetCode>`）。
  - iOS 退款问询（`xpay_subscribe_ios_refund_query_notify`）由渠道直接作答：建议退款（`result_code` 0），退款后时长随退款
    推送收回；换策略只改 `iosRefundAnswer`。
  - 消息推送：小程序后台的推送 URL 填 `/v1/billing/notify/wechatxpay`，**只支持安全模式 + JSON**（明文模式和 XML 拒绝），
    解密后校验明文末尾的 AppID 是本小程序；应答始终 HTTP 200，成功和失败都按安全模式加密（回填请求的 nonce），不处理的事件
    回 `success`。一个小程序只有一个推送 URL，所以一个小程序同一时间只对应一个部署；沙箱只能在开发者工具里测，真机联调用现网
    （见 [channels-setup.md](channels-setup.md)）。
  - 配置：`WECHATXPAY_OFFER_ID`、`WECHATXPAY_APP_KEY`（本部署所用环境的 AppKey）、`WECHATXPAY_SANDBOX`（`true` / `false`）、
    `WECHATXPAY_PUSH_TOKEN`、`WECHATXPAY_PUSH_AES_KEY`（消息推送的 Token、EncodingAESKey）；全不配时只登记不启用，配一项就要
    配齐。订单的环境与本部署不一致（不该出现）时查单、确认发货直接报错。
  - `query_order` 查一笔从没调起支付的订单返回什么，官方错误码表没写：客户端原样返回错误、不猜。上线前在沙箱确认；若是
    错误而非"未支付"，这类过期订单会在关单扫描里每轮查单失败、重试，需要在渠道里把该错误码映射为未支付。
  - 测试用 `internal/platform/payment/wechatxpay/wechatxpaytest` 的假服务器和推送构造器（真实的安全模式加密）。

## Apple 自动续费订阅

Apple 是 billing 的一个渠道，只卖订阅，不另建模块。`channel/apple.go` 把 `internal/platform/payment/appstore`（Server API JWT、
Status、History、通知）和 `storejws`（x5c 证书链、ES256、签名时间）归一化为 `domain.Store` / `SubscriptionSource`；渠道不认识
订单，domain 不出现 Apple 字段名。消耗型商品、促销签名、Retention Messaging、Advanced Commerce 和多席位不在当前能力内。

### 订阅组与家庭共享

- **一个项目一个 Apple 订阅组，组内的级别顺序（rank）必须和商品的 `level` 一致**：rank 最高的订阅对应最高的级别。否则 Apple
  判断的"升级立即生效、降级下次续费"与我方的级别相反——用户在 Apple 里"升级"到我方更低的级别会立即生效，"降级"到更高的级别
  反而要等下次续费。在 App Store Connect 调整订阅组顺序时同步核对商品的级别。
- **家庭共享**由项目在 App Store Connect 逐个订阅商品决定是否打开（默认不开）。打开后，家人共享来的订阅（`family_shared`）与本人
  订阅同样处理：它覆盖现在时，用户的卡排在它后面（放置第 2 条），**即使卡的级别更高**——用户在订阅期间是较低的级别，卡等订阅
  结束后接上，不会丢。遇到用户投诉时由运营用授予补偿。家庭共享的订阅期间用户不能自己买卡、兑换、领试用
  （`subscription_family_shared`），注销时不阻塞。

### 购买与对齐

1. iOS 下单只创建 pending 订单并返回 `app_account_token`（订单 UUID）和 `product_id`，不调我方 Checkout；客户端用 StoreKit
   购买后把签名交易提交到 `POST /v1/billing/purchases/apple`。客户端 JWS 只用于定位和归属，服务端验签后仍查询 Apple 权威状态，
   成功入账才返回 200；Apple 暂不可用返回 503，客户端保留未完成交易并重试。下单前的判断见"判断"的订阅一条。
2. Status 决定当前访问状态，History 补齐首购、续费、级别变化和撤销事实，通知里的具体交易是退款 / 反转事件的事实来源。
   三者都进入唯一的 `ApplyStoreState` 事务。Apple HTTP 全在事务外；订单、退款、订阅时段、重排和事件原子提交。
   History 按 revision 整页推进，数据库游标已变化就丢弃旧页；游标失效时清空后全量重扫。History 还有下一页或旧页被丢弃时只推进
   游标，订阅行保持上次投影时的状态，最后一页按它和 Apple 当前快照的差异投影（换级别、恢复）。
3. 一个 `originalTransactionId` 对应一条 `subscriptions` 行，归属不可转移。`appAccountToken` 指向的订单、渠道交易和已有订阅
   必须属于同一用户；冲突不发放并进入人工处理。续费交易沿用首购的 `appAccountToken`，它指向的订单已经属于首购
   交易时只用来核对归属，续费另建渠道订单。撤销的订阅以撤销时间为结束时间（`ended_at`），不随每次同步变化。通知先到时进入
   `unclaimed`，客户端提交购买后按通知 signedDate 依次认领；尚未开始应用的 `pending` 也参与同一加锁认领，关闭 worker 状态切换
   与客户端查询之间的竞态。180 天未认领的通知随每日清理删除，仍可由 Status / History 重建事实。
4. 商品映射按 `(channel, channel_app, productId)` 查包含归档状态的上架项。未映射交易不伪造空商品订单，完整归一化事实写进
   待处理详情，不阻断同页其它可映射历史订单。金额按 ISO 4217 小数位精确换算，币种或小数位无法确认、 milliunit 不能整除时
   `amount_known=false`，不是免费；Sandbox 单独标记，不计收入。

### 订阅时段与退款

- 订阅不产生时长，按 Apple 状态投影成以 `subscription_id` 为来源的时段（`projectSubscription`），再重排。时段的结束是访问结束
  （`subscriptionAccessEnd`）：`active`（含关闭了自动续费）到已付周期结束，`grace` 含宽限期，撤销时是现在；`on_hold`、过期的
  不覆盖现在。同一商品首尾相接的续费只延长当前时段；换商品（组内升降级）、有间隔、之前不是 `active` 时按订单链逐段重新开始，
  每段用当时商品的级别。时段只截短到现在、不截到过去：`on_hold`、过期时已经过了的宽限期保留；有间隔的新交易到来时，前一段
  只截到现在（`closeSubscriptionSegments`）。已经过去的访问不改。
- 退款或家庭共享撤销记在具体交易上，只有它是当前交易时才把订阅改为撤销、截断访问；旧交易退款不影响新周期。
  `REFUND_REVERSED` 恢复该次撤销，从现在起重新覆盖到访问结束；反转后的新退款按更新的观察时间重新生效，较旧撤销快照不能覆盖
  较新反转，重复处理只记一次。家庭共享 `REVOKE` 没有资金退款，独立写入 `subscription_revocations`，不进退款列表。
- Apple 不实现 `Refunder`，后台不提供商户主动退款。`CONSUMPTION_REQUEST` 验签留痕后直接完成，不自动发送消耗信息；
  summary / TEST 等没有交易引用的通知也只留痕，未知类型有交易引用时仍走同一对齐。
- 商品列表里的订阅商品带可选 `subscription` 摘要（当前生效、宽限期或账单重试中的、是这条订阅当前商品的）和管理入口
  （`SubscriptionManageURL`，固定到 Apple 订阅管理页）；商店订阅不返回我方优惠价。

### 补漏、注销与配置

`billing_subscription_sync` 每次查询一次 Status 和一页 History；`billing_subscription_sweep` 每 10 分钟只负责把到期订阅分别
入队。成功后的下次同步：active 为 `min(now+24h, 访问结束+1分钟)`，grace / on_hold 为 1 小时后；expired / revoked 保留
30 天每天一次，之后停止自动同步，只能由客户端、后台或新通知重新打开。临时同步错误先只记 `sync_error` 并交给 river 重试，
距上次成功满 24 小时才创建 `subscription_sync_failed` 待处理。

注销前复核本人付费订阅（`SubscriptionDeletionBlocker`）：仍在自动续费返回 `billing_active_subscription`，Apple 状态不可确认返回
`billing_subscription_status_unknown`，本地已取消也要复核；家庭共享不阻塞。注销清理与入账用同一用户锁串行，订阅改为已过期并
保留 tombstone 和财务记录、删除会员数据；迟到交易只补订单 / 退款事实，绝不重建会员。

`APPLE_IAP_*` 全部不配时渠道只登记不启用，后台仍可配置上架项；只配一部分、密钥或根证书格式不对时拒绝启动。变量、私钥和根
证书格式见 `configs/.env.example`，开通步骤和发布顺序见 [channels-setup.md](channels-setup.md) 的"Apple 自动续费订阅"。对齐结果 / 耗时和当前同步失败数见下面的指标；真实 App Store Connect / TestFlight 验收不能用自签 JWS 测试替代。

**指标**：在 `ApplyStoreState` 的统一出口记录：

```
billing_subscription_sync_duration_seconds{channel, status, error_type, sandbox}
billing_subscription_sync_failures
```

- 直方图测的是**订阅状态入库事务**，不含事务外 Apple HTTP；外部 API 延迟和错误仍看出站 HTTP 指标。`status` 只有
  `success` / `error`，`error_type` 是成功的空串或 `invalid`、`ownership_conflict`、`product_unmapped`、`unavailable`、
  `timeout`、`canceled`、`internal`，`sandbox` 区分 Sandbox 与生产；标签不含用户、订阅或交易号。
- `billing_subscription_sync_failures` 是当前 `sync_error` 非空且未注销的订阅数，抓取时查数据库，不是进程重启会清零的
  累计计数。多实例都报告同一个数据库的全局值，聚合用 `max`，不要用 `sum`；抓取时数据库不可用会使本次样本无效。

## 注销前确认放弃会员时长

付费买的会员卡时长注销后作废、不能退回。组合根用 `internal/app/adapters_user_billing.go` 把 billing 适配成 user 的注销前置检查
（`userM.AddDeletionGuard`）：

- 还有未用完的付费会员卡时长（正在生效或排队，`Service.MembershipRemaining`）时返回可确认的事项 `billing_membership_remaining`，
  用户在注销请求里确认后才能注销。只算付费订单的时长，不算试用和各种授予（不是用户花钱买的）；
- 本人付费订阅仍在自动续费、或状态不可确认时阻止注销（见上文"补漏、注销与配置"）。

注销时 user 的 `user_deleted` worker 调 billing 的清理器（`DeleteUserData`），删除时长、时段、快照和变动记录；订单、退款、
待处理记录是财务记录，保留；授予、兑换记录和优惠占用也保留（每人一次的判断依赖它们）。流程见
[user.md](../../user/docs/user.md) 的"注销"。

## 接口

前台（tag `billing`，除渠道通知外都要登录）：

| 接口 | 内容 |
|---|---|
| `GET /v1/billing/catalog` | 当前客户端可见的会员卡和订阅（按端、系统、客户端声明的渠道和渠道在支付环境里的场景过滤），按级别从低到高；每项带级别和名称、时长（会员卡）、各渠道的上架项和价格、自动适用的优惠价、能不能买和不能买的原因（错误码与下单相同），订阅商品带当前订阅摘要；附项目币种。不含免费试用 |
| `GET /v1/billing/membership` | 现在的级别（0 表示没有会员）和它保持到什么时候、正在生效的时段、排队的时长（级别、位置、在等订阅还是前面的会员）、有效的订阅 |
| `GET /v1/billing/trial`、`POST /v1/billing/trial` | 免费试用给哪一级、多长、现在能不能领；领取。不带参数，与商品列表无关，入口可以单独放 |
| `POST /v1/billing/orders` | 下单，必须带 `Idempotency-Key`，可以带 `promotion_code`；订单的 `kind` 是 `purchase` 或 `renewal`，`refunded_cents` 是已退款金额 |
| `GET /v1/billing/orders`、`GET /v1/billing/orders/{id}` | 自己的订单；查一笔 pending 超过 10 秒的订单时触发一次查单 |
| `POST /v1/billing/orders/{id}/cancel` | 放弃待支付订单，按用户限流 |
| `POST /v1/billing/purchases/{channel}` | 提交商店签名交易 |
| `GET /v1/billing/subscriptions`、`GET /v1/billing/subscriptions/{id}` | 自己的订阅 |
| `POST /v1/billing/redeem` | 兑换码，限流 |
| `POST /v1/billing/notify/{channel}`、`GET /v1/billing/notify/{channel}` | 给渠道服务器调用，不登录，由渠道验签，应答的状态码和内容由渠道决定 |

用户发起的事被判断拒绝时返回 409，错误码见"判断"：`subscription_active`、`subscription_on_hold`、`subscription_family_shared`、
`plan_change_unsupported`、`trial_used`、`trial_unavailable`。其它前台错误码：下单的 `listing_unavailable`、`channel_unavailable`、
`quantity_invalid`、`idempotency_key_reused`、`payment_scene_unavailable`、`payment_amount_too_low`、`payer_identity_required`、
`client_os_required`（商品列表也会返回）、
`order_expired`、`payment_unavailable`；优惠的 `promotion_invalid`、`promotion_exhausted`、`promotion_used`；兑换的
`redeem_code_invalid`、`redeem_code_used`、`redeem_limit_reached`、`redeem_unavailable`；商店购买的 `purchase_invalid`、
`purchase_owned_by_other_account`、`purchase_product_unmapped`、`store_unavailable`。全部定义在
`internal/modules/billing/domain/errors.go`。

## 后台

后台接口以 `/admin/v1/billing/` 开头，全部使用 `billing` tag；页面在 `web/admin/src/features/billing/`，路由和 E2E 由
`module.yaml` 的 `web_paths` 一并登记。侧边栏分两组："订单与售后"是订单、订阅、退款、待处理、渠道通知（日常处理与排查）；
"商品与价格"是商品、优惠、免费试用、兑换码（售卖配置）。「业务能力」放在"系统"组：内容由开发在业务能力清单里维护，后台只读。
各列表页标题旁的 ⓘ 和一句话说明写在 `web/admin/src/features/billing/shared/guides.tsx`，订单与售后各页共用的显示换算在
`shared/display.tsx`，级别和条件里的名字的换算在 `shared/definitions.ts`；概念与本文一致，但写给运营看，不用开发用语，业务规则
变了一并改它们。选商品、把商品 ID 显示成名称经 `GET /admin/v1/billing/product-options`（登录即可读取，按编码或名称、状态、类型
筛选取最新 20 个，或按 ID 取回），表单里不出现手填的商品 ID。

用户的会员不单独占菜单：它是用户详情的「会员」页签（`routes/_authed/users/$id/billing.tsx`，挂法见 `docs/agents/admin.md` 的
"详情页的子页签"），显示现在的级别、正在生效和排队的时长（`GET /admin/v1/billing/users/{id}/membership`，与前台同一份计算），
以及分页的授予记录、全部时段、变动记录（`/awards`、`/membership-segments`、`/membership-changes`）。订单、订阅、退款、待处理里的用户 ID 直接链到这个页签，员工进不去（缺 `user:read` 或 `billing_membership:read`）时
只显示文字。删除 user 时 billing 一起删除（构造行引用了 `userM`，页签也挂在 user 的路由下）。

| 区域 | 读取权限 | 写操作权限 | 内容 |
|---|---|---|---|
| 商品、上架项 | `billing_catalog:read` | `billing_catalog:write` | 商品的类型、级别、时长，上架项一个价格；发布和乐观锁编辑，发布后不可改的字段只读；列表带每个商品的上架项数和在售数（`Service.ListingSummaries`），已发布却没有在售上架项的标出来 |
| 免费试用 | `billing_catalog:read` | `billing_catalog:write` | 一份设置：启用、级别、时长、资格规则，带领取人数；编辑带乐观锁 |
| 业务能力 | `billing_catalog:read` | — | 开发登记的级别和资格规则，每项被哪些商品、免费试用、兑换码批次、优惠引用 |
| 订单 | `billing_order:read` | `billing_order:operate` | 精确订单号 / 交易号筛选、发放与变动记录、同步入账（只入队，不在请求里调渠道）；退款表单显示最多可退金额；Apple 不提供商户退款按钮 |
| 订阅 | `billing_subscription:read` | `billing_order:operate` | 用户 / 渠道 / 状态 / 续费与到期筛选，订单、家庭共享撤销、通知、待处理、订阅时段和变动记录；手动同步只入队 |
| 退款 | `billing_refund:read` | `billing_refund:write` | 发起、列表、详情、同步；表单区分用户可见原因与内部说明，每笔退款详情带自己引起的变动记录 |
| 待处理 | `billing_issue:read` | `billing_issue:write` | 默认看未处理；处理后再次发生会重新打开，重复处理返回成功 |
| 渠道通知 | `billing_notification:read` | `billing_order:operate` | 收件箱与卡住筛选；`failed` 和超过一小时的 `pending` 可以重新入队 |
| 用户的会员（用户详情的页签，另需 `user:read`） | `billing_membership:read` | — | 现在的级别、时间线、授予记录、变动记录 |
| 授予 | 经用户的会员读取 | `billing_grant:write` | 选级别、填时长发放（运营发放或补偿），收回；都有原因 |
| 优惠 | `billing_promotion:read` | `billing_promotion:write` | 状态 / 有无码 / 商品筛选，搜索选择适用商品，减价和条件；新建默认停用，编辑带乐观锁 |
| 兑换码 | `billing_redeem:read` | `billing_redeem:write` | 批次（级别、时长、每人限一个、有效期、结算价）、一次性 CSV、作废进度、按码查询、按哈希作废；重放不返回明文 |

上架项的渠道从 `GET /admin/v1/billing/channels` 选：它按渠道能力（`domain.Channels.Options`，与 `prepareListing` 的校验同源）
给出每个渠道能卖的商品类型、价格来源、是否要填渠道应用和渠道商品标识（商店是 `domain.StoreProductRefKey`）、是否已启用，页面
据此只列能卖这类商品的渠道并带出要填的字段；订单、订阅、退款、通知页也用它显示渠道名、做渠道筛选，所以这个接口登录即可读取
（`x-permission: authenticated`）。订阅商品的上架项表单提示订阅组的顺序要与级别一致（见"订阅组与家庭共享"）。

退款、授予和新建批次由前端在每次打开表单时生成 `Idempotency-Key`，同一次打开里的重试复用它。CSV 由浏览器 Blob
生成，带 BOM；只有首次创建响应带明文和 `Cache-Control: no-store`，下载前关闭结果对话框要再次确认。作废批次收回是异步的，
页面显示"已收回数 / 已兑换数"。

支付、前台兑换和队列的验收以 `internal/app/admin_billing_integration_test.go` 的 `TestBillingAdmin_AcceptanceFlow` 为准；自动优惠
由 `TestPromotion_AutoAppliesOncePerUser` 覆盖，业务发放由 `TestGrantRequested` 和 `TestBilling_CrossModuleChains` 覆盖，同一用户
并发入账、兑换、发放、订阅同步、重排与串行一致由 `TestService_ConcurrentSourcesMatchSerial` 覆盖；运营主路径与无权限菜单由
`web/admin/e2e/billing.spec.ts` 覆盖。

## 定时任务与配置

| kind | 周期 | 作用 |
|---|---|---|
| `billing_order_sweep` | 1 分钟 | 过期的 pending 订单逐个入队 `billing_order_sync`（查单入账或在渠道关单后关闭），按订单退避 |
| `billing_refund_sweep` | 5 分钟 | 超过 5 分钟还没有结果（`pending`、`abnormal`）的退款再入队对齐 |
| `billing_delivery_sweep` | 5 分钟 | 要求确认发货的渠道上、入账超过 1 分钟、发放了却还没确认发货的订单逐个入队 `billing_order_sync`，按订单退避 |
| `billing_subscription_sweep` | 10 分钟 | 把 `next_sync_at` 到期且未注销的订阅分别入队 |
| `billing_membership_sweep` | 1 分钟 | 对会员快照 `valid_until` 已到的用户重排（卡到期、订阅访问结束后排队的卡接上），级别变化时发事件 |
| `billing_cleanup` | 每天，启动时先跑 | 清扫已注销用户的会员数据（经 `internal/app/adapters_billing_user.go` 查用户状态），删除处理完 180 天的渠道通知 |

扫描到期记录的任务每次最多处理 500 条，单条失败记一条带记录标识的错误日志后跳过；有失败时任务返回只带失败条数的错误，
由队列记录。一直失败的记录按到期时间一直排在最前面，积到 500 条以上会挡住正常记录，失败条数持续出现就要人工处理。

另有随业务入队的任务：`billing_channel_notification`（处理一条通知）、`billing_order_sync`（查一次单）、`billing_refund`（向渠道
发起或对齐一笔退款，同一退款 30 秒内只入队一次）、`billing_award_revoke`（批次作废后收回一个授予）、`billing_subscription_sync`
（对齐一个商店订阅，30 秒内只入队一次）、`billing_grant_requested`（业务发放）、`billing_membership_changed`（调用级别变化的监听方）。

配置：`BILLING_TIMEZONE`（默认 `Asia/Shanghai`，会员时长按它的日历算；上线后改它，已开始的时长按新时区的日历重算原始长度，跨月末的可能差几小时）、`BILLING_ORDER_TTL`（默认 30 分钟，5 分钟到 24 小时）、
`BILLING_DEFAULT_CHANNELS`（各平台展示哪些渠道，只能写已实现的渠道；在支付环境里付不了的渠道本来就不展示，不需要用它排除）、`BILLING_REDEEM_PLATFORMS`（能用兑换码的端，默认
`web`）、`BILLING_CURRENCY`（项目的币种，默认 `CNY`，见"币种"）；微信支付的 `WECHATPAY_*`、支付宝的 `ALIPAY_*` 见
`configs/.env.example`（各渠道一张环境变量表驱动读取和脱敏，见 `internal/modules/billing/channel/env.go`），全部不配时渠道不启用，
只配了一部分或格式不对时启动失败。Apple 的 `APPLE_IAP_*` 和 App Store Server Notifications V2
入口 `/v1/billing/notify/apple` 见上文"Apple 自动续费订阅"。
