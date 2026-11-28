package domain

import "app.local/internal/kit/errs"

// message 原样返回给客户端：前台的错误前台用户直接看，后台的错误员工看。
var (
	ErrProductNotFound  = errs.New(errs.KindNotFound, "product_not_found", "商品不存在")
	ErrProductCodeTaken = errs.New(errs.KindConflict, "product_code_taken", "商品编码已被使用")
	ErrProductConflict  = errs.New(errs.KindConflict, "product_conflict", "商品已被其他人修改，请刷新后重试")
	// ErrProductImmutable 是已发布的商品改了不能改的字段：编码、类型、计费周期和权益是订单、订阅、发放计划的依据。
	// ErrProductUnpublishable 是把已发布或已归档的商品改回草稿：草稿能改权益，改回去就绕过了上面那条。
	ErrProductUnpublishable = errs.New(errs.KindConflict, "product_unpublishable", "已发布的商品不能改回草稿")
	ErrProductImmutable     = errs.New(errs.KindConflict, "product_immutable", "商品发布后不能修改编码、类型、计费周期和权益，请新建商品")

	ErrListingNotFound = errs.New(errs.KindNotFound, "listing_not_found", "上架项不存在")
	ErrListingTaken    = errs.New(errs.KindConflict, "listing_taken", "这个渠道商品已经有上架项了")
	ErrListingConflict = errs.New(errs.KindConflict, "listing_conflict", "上架项已被其他人修改，请刷新后重试")
	ErrUnknownChannel  = errs.New(errs.KindInvalid, "channel_unknown", "渠道不存在，或这个渠道不能卖这类商品")

	ErrMeterNotFound  = errs.New(errs.KindNotFound, "meter_not_found", "计量项不存在")
	ErrMeterCodeTaken = errs.New(errs.KindConflict, "meter_code_taken", "计量项编码已被使用")

	ErrOrderNotFound       = errs.New(errs.KindNotFound, "order_not_found", "订单不存在")
	ErrListingUnavailable  = errs.New(errs.KindConflict, "listing_unavailable", "这个商品当前不能购买，请刷新商品列表")
	ErrChannelUnavailable  = errs.New(errs.KindConflict, "channel_unavailable", "这个支付方式暂不可用")
	ErrCurrencyUnavailable = errs.New(errs.KindInvalid, "currency_unavailable", "这个商品不支持该币种")
	ErrQuantityInvalid     = errs.New(errs.KindInvalid, "quantity_invalid", "购买数量不合法")
	ErrNotEligible         = errs.New(errs.KindForbidden, "not_eligible", "不满足购买条件")
	// ErrPlanChangeUnsupported 是不支持的档位变更：当前有效档位更高时买低档位的卡（月卡不支持降级）。
	ErrPlanChangeUnsupported = errs.New(errs.KindConflict, "plan_change_unsupported", "当前档位更高，不能购买低档位，请在当前档位到期后再买")
	ErrAlreadyOwned          = errs.New(errs.KindConflict, "already_owned", "你已经拥有这个商品")
	ErrIdempotencyKeyReused  = errs.New(errs.KindConflict, "idempotency_key_reused", "同一个 Idempotency-Key 不能用于不同的下单参数")
	// ErrPaymentSceneUnavailable 是渠道不支持客户端声明的支付场景，或这个场景没有配置。
	ErrPaymentSceneUnavailable = errs.New(errs.KindInvalid, "payment_scene_unavailable", "这个支付方式不支持当前的支付场景")
	// ErrPayerIdentityRequired 是支付方式需要付款人在渠道里的身份（如微信 JSAPI 要用户在服务号下的 openid），而用户还没有。
	ErrPayerIdentityRequired = errs.New(errs.KindConflict, "payer_identity_required", "请先用对应的微信账号登录，再在微信里支付")
	// ErrOrderExpired 是订单已经不能支付（过期，或渠道不再接受这个订单），要换一个 Idempotency-Key 重新下单。
	ErrOrderExpired  = errs.New(errs.KindConflict, "order_expired", "订单已过期，请换一个 Idempotency-Key 重新下单")
	ErrPaymentFailed = errs.New(errs.KindUnavailable, "payment_unavailable", "支付渠道暂时不可用，请稍后用同一个 Idempotency-Key 重试")

	ErrInvalidCursor = errs.New(errs.KindInvalid, "invalid_cursor", "分页参数不合法，请从第一页重新加载")

	// 以下只在模块内部使用。
	ErrIdempotencyKeyTaken = errs.New(errs.KindInternal, "billing_idempotency_key_taken", "idempotency key already used by this user")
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
	ErrChannelNotificationNotFound = errs.New(errs.KindInternal, "billing_channel_notification_not_found", "channel notification not found")
	// ErrAllowanceNotFound 是发放计划不存在。
	ErrAllowanceNotFound = errs.New(errs.KindInternal, "billing_allowance_not_found", "quota allowance not found")
	// ErrUnpriceable 是计量项或费率还没配置，用量暂时没法计价：交给队列重试，补上配置后自动扣减。用量事件本身不合法、
	// 计价结果溢出时不返回它，记错误日志后丢弃（重试也不会变好）。
	ErrUnpriceable = errs.New(errs.KindInternal, "billing_usage_unpriceable", "usage cannot be priced")
)
