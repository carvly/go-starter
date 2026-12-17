package domain

import "app.local/internal/kit/errs"

// message 原样返回给客户端：前台的错误前台用户直接看，后台的错误员工看。
var (
	ErrProductNotFound  = errs.New(errs.KindNotFound, "product_not_found", "商品不存在")
	ErrProductCodeTaken = errs.New(errs.KindConflict, "product_code_taken", "商品编码已被使用")
	ErrProductConflict  = errs.New(errs.KindConflict, "product_conflict", "商品已被其他人修改，请刷新后重试")
	// ErrProductImmutable 是已发布的商品改了不能改的字段：编码、类型、级别和时长是订单、订阅的依据。
	// ErrProductUnpublishable 是把已发布或已归档的商品改回草稿：草稿能改级别和时长，改回去就绕过了上面那条。
	ErrProductUnpublishable = errs.New(errs.KindConflict, "product_unpublishable", "已发布的商品不能改回草稿")
	ErrProductImmutable     = errs.New(errs.KindConflict, "product_immutable", "商品发布后不能修改编码、类型、级别和时长，请新建商品")

	ErrListingNotFound = errs.New(errs.KindNotFound, "listing_not_found", "上架项不存在")
	ErrListingTaken    = errs.New(errs.KindConflict, "listing_taken", "这个渠道商品已经有上架项了")
	ErrListingConflict = errs.New(errs.KindConflict, "listing_conflict", "上架项已被其他人修改，请刷新后重试")
	ErrUnknownChannel  = errs.New(errs.KindInvalid, "channel_unknown", "渠道不存在，或这个渠道不能卖这类商品")

	ErrProductIDsInvalid = errs.New(errs.KindInvalid, "billing_product_ids_invalid", "商品 ID 不对，最多 100 个")

	ErrOrderNotFound      = errs.New(errs.KindNotFound, "order_not_found", "订单不存在")
	ErrListingUnavailable = errs.New(errs.KindConflict, "listing_unavailable", "这个商品当前不能购买，请刷新商品列表")
	ErrChannelUnavailable = errs.New(errs.KindConflict, "channel_unavailable", "这个渠道暂不可用")
	ErrQuantityInvalid    = errs.New(errs.KindInvalid, "quantity_invalid", "购买数量不合法")
	// ErrPlanChangeUnsupported 是想要的级别低于现在的级别：等当前级别用完（订阅的升降级交给商店）。
	ErrPlanChangeUnsupported = errs.New(errs.KindConflict, "plan_change_unsupported", "你现在的会员级别更高，请在当前级别用完后再买更低的级别")
	ErrIdempotencyKeyReused  = errs.New(errs.KindConflict, "idempotency_key_reused", "同一个 Idempotency-Key 不能用于不同的下单参数")
	// ErrPaymentSceneUnavailable 是渠道在客户端的支付环境里没有可用的支付场景：不支持这个环境、场景没有开通，或沙箱环境
	// 没有这个场景。
	ErrPaymentSceneUnavailable = errs.New(errs.KindInvalid, "payment_scene_unavailable", "当前环境不能用这个支付方式")
	// ErrClientOSRequired 是网页、小程序没有上报系统（X-Client-OS），推不出支付环境：客户端漏报，不按某个系统猜。
	ErrClientOSRequired = errs.New(errs.KindInvalid, "client_os_required", "请求缺少客户端所在的系统（X-Client-OS）")
	// ErrPaymentAmountTooLow 是实付单价低于渠道在这个场景的最低支付金额（如 iOS 上的小程序虚拟支付最低 1 元）。
	ErrPaymentAmountTooLow = errs.New(errs.KindInvalid, "payment_amount_too_low", "支付金额低于当前支付方式的最低金额")
	// ErrPayerIdentityRequired 是渠道需要付款人在渠道里的身份（如微信 JSAPI 要用户在服务号下的 openid），而用户还没有。
	ErrPayerIdentityRequired = errs.New(errs.KindConflict, "payer_identity_required", "请先用对应的微信账号登录，再在微信里支付")
	// ErrOrderExpired 是订单已经不能支付（过期，或渠道不再接受这个订单），要换一个 Idempotency-Key 重新下单。
	ErrOrderExpired  = errs.New(errs.KindConflict, "order_expired", "订单已过期，请换一个 Idempotency-Key 重新下单")
	ErrPaymentFailed = errs.New(errs.KindUnavailable, "payment_unavailable", "支付渠道暂时不可用，请稍后用同一个 Idempotency-Key 重试")

	// 不经支付的授予、免费试用。
	ErrAwardNotFound      = errs.New(errs.KindNotFound, "award_not_found", "授予记录不存在")
	ErrUserNotFound       = errs.New(errs.KindNotFound, "user_not_found", "用户不存在或已注销")
	ErrAwardUsedUp        = errs.New(errs.KindConflict, "award_used_up", "这次授予的会员时长已经用完，不用收回")
	ErrAwardSourceInvalid = errs.New(errs.KindInvalid, "award_source_invalid", "授予来源只能是 admin 或 compensation")
	ErrTrialUnavailable   = errs.New(errs.KindConflict, "trial_unavailable", "免费试用只给还没有会员的用户，你当前不能领取")
	ErrTrialUsed          = errs.New(errs.KindConflict, "trial_used", "你已经领过免费试用了")
	// 订阅期间不能买卡、兑换、领试用（不论是否自动续费）：订阅到期后再买，想换级别在商店的订阅里升级。
	ErrSubscriptionActive = errs.New(errs.KindConflict, "subscription_active", "你已有订阅会员，订阅到期后再买；想换级别请在 App Store 的订阅里升级")
	ErrSubscriptionOnHold = errs.New(errs.KindConflict, "subscription_on_hold", "订阅扣款失败，请在 App Store 更新付款方式，或取消订阅后再买")
	// 家庭共享的订阅两种状态用同一个错误码、不同的文案：客户端按错误码分支，按文案提示。
	ErrSubscriptionFamilyShared       = errs.New(errs.KindConflict, "subscription_family_shared", "你已通过家庭共享获得会员")
	ErrSubscriptionFamilySharedOnHold = errs.New(errs.KindConflict, "subscription_family_shared", "家庭共享的订阅扣款失败，请联系家庭组织者")
	// ErrTermNotFound 是来源没有会员时长（如订阅订单、渠道补录的订单）。
	ErrTermNotFound  = errs.New(errs.KindNotFound, "membership_term_not_found", "会员时长不存在")
	ErrTrialConflict = errs.New(errs.KindConflict, "trial_conflict", "免费试用已被其他人修改，请刷新后重试")

	// 兑换码。码不存在、已作废、已被别人兑换、批次不在有效期统一返回 ErrRedeemCodeInvalid，不让人枚举出哪些码存在。
	ErrRedeemCodeInvalid   = errs.New(errs.KindInvalid, "redeem_code_invalid", "兑换码无效或已过期")
	ErrRedeemCodeUsed      = errs.New(errs.KindConflict, "redeem_code_used", "这个兑换码你已经兑换过了")
	ErrRedeemLimitReached  = errs.New(errs.KindConflict, "redeem_limit_reached", "这批兑换码每人只能兑换一个")
	ErrRedeemUnavailable   = errs.New(errs.KindForbidden, "redeem_unavailable", "当前客户端不支持兑换，请在网页上兑换")
	ErrRedeemBatchNotFound = errs.New(errs.KindNotFound, "redeem_batch_not_found", "兑换码批次不存在")

	// 优惠。
	ErrPromotionNotFound  = errs.New(errs.KindNotFound, "promotion_not_found", "优惠不存在")
	ErrPromotionCodeTaken = errs.New(errs.KindConflict, "promotion_code_taken", "优惠码已被使用")
	ErrPromotionConflict  = errs.New(errs.KindConflict, "promotion_conflict", "优惠已被其他人修改，请刷新后重试")
	// ErrPromotionProductNotCard 是优惠的适用商品里有订阅：订阅只在商店卖，价格和优惠在商店里设置。
	ErrPromotionProductNotCard = errs.New(errs.KindInvalid, "promotion_product_not_card", "优惠只能用于会员卡，订阅的价格和优惠在 App Store Connect 里设置")
	// ErrPromotionInvalid 是下单时输入的优惠码不存在、已停用、不在有效期、不适用这个商品，或用户不满足资格。
	ErrPromotionInvalid   = errs.New(errs.KindConflict, "promotion_invalid", "优惠码无效，或不能用于这个商品")
	ErrPromotionExhausted = errs.New(errs.KindConflict, "promotion_exhausted", "优惠已经被领完了")
	ErrPromotionUsed      = errs.New(errs.KindConflict, "promotion_used", "这个优惠你已经用过了")

	ErrInvalidCursor = errs.New(errs.KindInvalid, "invalid_cursor", "分页参数不合法，请从第一页重新加载")

	// 后台的退款与待处理。
	ErrRefundNotFound = errs.New(errs.KindNotFound, "refund_not_found", "退款不存在")
	// ErrOrderNotRefundable 是订单不能退款：还没支付，或订单的渠道不支持商户发起退款、已停用。
	ErrOrderNotRefundable = errs.New(errs.KindConflict, "order_not_refundable", "这笔订单不能退款：还没支付，或渠道不支持退款")
	// ErrRefundExceedsRefundable 是退款金额超过可退余额（实付减去没有失败的退款）。
	ErrRefundExceedsRefundable = errs.New(errs.KindConflict, "refund_exceeds_refundable", "退款金额超过可退余额")
	ErrRefundAmountInvalid     = errs.New(errs.KindInvalid, "refund_amount_invalid", "退款金额必须大于 0")
	// ErrRefundKeyReused 是同一个 Idempotency-Key 用于同一订单不同金额的退款。
	ErrRefundKeyReused             = errs.New(errs.KindConflict, "idempotency_key_reused", "同一个 Idempotency-Key 不能用于不同的退款参数")
	ErrIssueNotFound               = errs.New(errs.KindNotFound, "issue_not_found", "待处理记录不存在")
	ErrNotificationNotRetryable    = errs.New(errs.KindConflict, "notification_not_retryable", "只有失败或卡住超过一小时的待处理通知可以重试")
	ErrSubscriptionNotFound        = errs.New(errs.KindNotFound, "subscription_not_found", "订阅不存在")
	ErrPurchaseInvalid             = errs.New(errs.KindInvalid, "purchase_invalid", "购买凭证无效")
	ErrPurchaseOwnedByOther        = errs.New(errs.KindConflict, "purchase_owned_by_other_account", "这笔购买已归属其他账号")
	ErrPurchaseProductUnmapped     = errs.New(errs.KindConflict, "purchase_product_unmapped", "购买商品尚未配置，请联系客服")
	ErrStoreUnavailable            = errs.New(errs.KindUnavailable, "store_unavailable", "商店服务暂时不可用，请稍后重试")
	ErrDeletionSubscriptionActive  = errs.New(errs.KindConflict, "billing_active_subscription", "仍有自动续费订阅，请先在 App Store 取消")
	ErrDeletionSubscriptionUnknown = errs.New(errs.KindUnavailable, "billing_subscription_status_unknown", "暂时无法确认订阅状态，请稍后重试")

	// 以下只在模块内部使用。
	ErrIdempotencyKeyTaken = errs.New(errs.KindInternal, "billing_idempotency_key_taken", "idempotency key already used by this user")
	ErrAwardKeyTaken       = errs.New(errs.KindInternal, "billing_award_key_taken", "idempotency key already used by this staff member")
	ErrRedeemBatchKeyTaken = errs.New(errs.KindInternal, "billing_redeem_batch_key_taken", "idempotency key already used by this staff member")
	// ErrRefundKeyTaken 是同一订单的退款 Idempotency-Key 已被使用（调用方读出已有退款比较参数）。
	ErrRefundKeyTaken = errs.New(errs.KindInternal, "billing_refund_key_taken", "refund idempotency key already used for this order")
	// ErrPaymentMismatch 是渠道确认的金额或币种与订单不一致：不入账，由调用方告警人工处理。
	ErrPaymentMismatch = errs.New(errs.KindInternal, "billing_payment_mismatch", "payment amount or currency does not match the order")
	// ErrPaidByAnotherTransaction 是订单已经被另一笔渠道交易支付过：用户重复支付，第二笔要退款。
	ErrPaidByAnotherTransaction = errs.New(errs.KindInternal, "billing_paid_by_another_transaction", "order already paid by another channel transaction")
	// ErrChannelTxnTaken 是渠道交易号已经入账到另一笔订单。
	ErrChannelTxnTaken = errs.New(errs.KindInternal, "billing_channel_txn_taken", "channel transaction already recorded on another order")
	// ErrPaymentWindowClosed 是渠道不再给这个订单预下单：离订单过期太近（不够渠道要求的最短时间），或渠道里这个订单号
	// 已关闭、参数已不能复用。对客户端是 ErrOrderExpired。
	ErrPaymentWindowClosed = errs.New(errs.KindInternal, "billing_payment_window_closed", "channel no longer accepts this order")
	// ErrNotificationInvalid 是渠道通知验签失败、解不开，或商户号、应用与配置不一致：不落库，应答失败。
	ErrNotificationInvalid = errs.New(errs.KindInternal, "billing_notification_invalid", "channel notification failed verification")
	// ErrChannelNotificationNotFound 是收件箱里没有这条通知。
	ErrChannelNotificationNotFound = errs.New(errs.KindNotFound, "notification_not_found", "渠道通知不存在")
	ErrSubscriptionTaken           = errs.New(errs.KindInternal, "billing_subscription_taken", "channel subscription already exists")
	ErrInvalidHistoryRevision      = errs.New(errs.KindInternal, "billing_invalid_history_revision", "store history revision is invalid")
)
