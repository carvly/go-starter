package domain

import "app.local/internal/kit/errs"

// message 原样返回给客户端：前台的错误前台用户直接看，后台的错误员工看。
var (
	ErrProductNotFound  = errs.New(errs.KindNotFound, "product_not_found", "商品不存在")
	ErrProductCodeTaken = errs.New(errs.KindConflict, "product_code_taken", "商品编码已被使用")
	ErrProductConflict  = errs.New(errs.KindConflict, "product_conflict", "商品已被其他人修改，请刷新后重试")
	// ErrProductImmutable 是已发布的商品改了不能改的字段：编码、类型、计费周期和权益声明是订单、订阅、发放计划的依据。
	// ErrProductUnpublishable 是把已发布或已归档的商品改回草稿：草稿能改权益声明，改回去就绕过了上面那条。
	ErrProductUnpublishable = errs.New(errs.KindConflict, "product_unpublishable", "已发布的商品不能改回草稿")
	ErrProductImmutable     = errs.New(errs.KindConflict, "product_immutable", "商品发布后不能修改编码、类型、计费周期和权益声明，请新建商品")

	ErrListingNotFound = errs.New(errs.KindNotFound, "listing_not_found", "上架项不存在")
	ErrListingTaken    = errs.New(errs.KindConflict, "listing_taken", "这个渠道商品已经有上架项了")
	ErrListingConflict = errs.New(errs.KindConflict, "listing_conflict", "上架项已被其他人修改，请刷新后重试")
	ErrUnknownChannel  = errs.New(errs.KindInvalid, "channel_unknown", "渠道不存在，或这个渠道不能卖这类商品")

	ErrProductIDsInvalid = errs.New(errs.KindInvalid, "billing_product_ids_invalid", "商品 ID 不对，最多 100 个")
	ErrMeterNotFound     = errs.New(errs.KindNotFound, "meter_not_found", "计量项不存在")

	ErrOrderNotFound       = errs.New(errs.KindNotFound, "order_not_found", "订单不存在")
	ErrListingUnavailable  = errs.New(errs.KindConflict, "listing_unavailable", "这个商品当前不能购买，请刷新商品列表")
	ErrChannelUnavailable  = errs.New(errs.KindConflict, "channel_unavailable", "这个渠道暂不可用")
	ErrCurrencyUnavailable = errs.New(errs.KindInvalid, "currency_unavailable", "这个商品不支持该币种")
	ErrQuantityInvalid     = errs.New(errs.KindInvalid, "quantity_invalid", "购买数量不合法")
	ErrNotEligible         = errs.New(errs.KindForbidden, "not_eligible", "不满足购买资格")
	// ErrPlanChangeUnsupported 是不支持的档位变更：当前有效档位更高时买低档位的卡（月卡不支持降级）。
	ErrPlanChangeUnsupported = errs.New(errs.KindConflict, "plan_change_unsupported", "当前档位更高，不能购买低档位，请在当前档位到期后再买")
	ErrAlreadyOwned          = errs.New(errs.KindConflict, "already_owned", "你已经拥有这个商品")
	ErrIdempotencyKeyReused  = errs.New(errs.KindConflict, "idempotency_key_reused", "同一个 Idempotency-Key 不能用于不同的下单参数")
	// ErrPaymentSceneUnavailable 是渠道不支持客户端声明的支付场景，或这个场景没有配置。
	ErrPaymentSceneUnavailable = errs.New(errs.KindInvalid, "payment_scene_unavailable", "这个渠道不支持当前的支付场景")
	// ErrPaymentAmountTooLow 是实付单价低于渠道在这个场景的最低支付金额（如 iOS 上的小程序虚拟支付最低 1 元）。
	ErrPaymentAmountTooLow = errs.New(errs.KindInvalid, "payment_amount_too_low", "支付金额低于当前支付方式的最低金额")
	// ErrPayerIdentityRequired 是渠道需要付款人在渠道里的身份（如微信 JSAPI 要用户在服务号下的 openid），而用户还没有。
	ErrPayerIdentityRequired = errs.New(errs.KindConflict, "payer_identity_required", "请先用对应的微信账号登录，再在微信里支付")
	// ErrOrderExpired 是订单已经不能支付（过期，或渠道不再接受这个订单），要换一个 Idempotency-Key 重新下单。
	ErrOrderExpired  = errs.New(errs.KindConflict, "order_expired", "订单已过期，请换一个 Idempotency-Key 重新下单")
	ErrPaymentFailed = errs.New(errs.KindUnavailable, "payment_unavailable", "支付渠道暂时不可用，请稍后用同一个 Idempotency-Key 重试")

	// 不经支付的授予、免费试用。
	ErrAwardNotFound = errs.New(errs.KindNotFound, "award_not_found", "授予记录不存在")
	ErrUserNotFound  = errs.New(errs.KindNotFound, "user_not_found", "用户不存在或已注销")
	// ErrAwardProductInvalid 是授予引用的商品还是草稿：草稿能改权益声明，发出去的权益就对不上了。
	ErrAwardProductInvalid = errs.New(errs.KindConflict, "award_product_invalid", "草稿商品不能用于授予，请先发布")
	ErrAwardSourceInvalid  = errs.New(errs.KindInvalid, "award_source_invalid", "授予来源只能是 admin 或 compensation")
	ErrTrialUnavailable    = errs.New(errs.KindConflict, "trial_unavailable", "你当前不能开通这个试用")
	ErrTrialUsed           = errs.New(errs.KindConflict, "trial_used", "这个档位你已经试用过了")
	ErrTrialNotFound       = errs.New(errs.KindNotFound, "trial_not_found", "免费试用不存在")
	ErrTrialConflict       = errs.New(errs.KindConflict, "trial_conflict", "免费试用已被其他人修改，请刷新后重试")
	// ErrTrialGroupTaken 是同一档位组已经有一份启用的试用：每个档位组只对应一份试用、一次领取机会。
	ErrTrialGroupTaken = errs.New(errs.KindConflict, "trial_group_taken", "这个会员已经有启用的免费试用，请先停用原来那份")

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
	// ErrPromotionInvalid 是下单时输入的优惠码不存在、已停用、不在有效期、不适用这个商品或币种，或用户不满足资格。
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
	ErrBucketNotFound              = errs.New(errs.KindNotFound, "bucket_not_found", "额度桶不存在")
	ErrSubscriptionNotFound        = errs.New(errs.KindNotFound, "subscription_not_found", "订阅不存在")
	ErrPurchaseInvalid             = errs.New(errs.KindInvalid, "purchase_invalid", "购买凭证无效")
	ErrPurchaseOwnedByOther        = errs.New(errs.KindConflict, "purchase_owned_by_other_account", "这笔购买已归属其他账号")
	ErrPurchaseProductUnmapped     = errs.New(errs.KindConflict, "purchase_product_unmapped", "购买商品尚未配置，请联系客服")
	ErrStoreUnavailable            = errs.New(errs.KindUnavailable, "store_unavailable", "商店服务暂时不可用，请稍后重试")
	ErrAlreadySubscribed           = errs.New(errs.KindConflict, "already_subscribed", "你已有自动续费订阅，请先管理现有订阅")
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
	// ErrAllowanceNotFound 是发放计划不存在。
	ErrAllowanceNotFound = errs.New(errs.KindInternal, "billing_allowance_not_found", "quota allowance not found")
	// ErrUnpriceable 是计量项或费率还没配置，用量暂时没法计价：交给队列重试，补上配置后自动扣减。用量事件本身不合法、
	// 计价结果溢出时不返回它，记错误日志后丢弃（重试也不会变好）。
	ErrUnpriceable = errs.New(errs.KindInternal, "billing_usage_unpriceable", "usage cannot be priced")
	// ErrUnregistered 是业务代码查询或上报时用了没登记的功能、额度、档位组、计量项，是开发漏了登记。
	ErrUnregistered = errs.New(errs.KindInternal, "billing_name_unregistered", "name is not registered")
)
