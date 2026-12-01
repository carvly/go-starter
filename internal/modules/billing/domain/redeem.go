package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"app.local/internal/kit/errs"
)

// RedeemPurpose 是一批兑换码的用途，只用于统计和报表。
type RedeemPurpose string

const (
	RedeemDistribution RedeemPurpose = "distribution" // 渠道分销的卡密
	RedeemEnterprise   RedeemPurpose = "enterprise"   // 企业批量采购
	RedeemCampaign     RedeemPurpose = "campaign"     // 活动赠送
	RedeemCompensation RedeemPurpose = "compensation" // 客服补偿
)

func (v RedeemPurpose) Valid() bool {
	switch v {
	case RedeemDistribution, RedeemEnterprise, RedeemCampaign, RedeemCompensation:
		return true
	}
	return false
}

// RedeemBatchStatus 是批次状态：作废后没兑换的码立即失效。
type RedeemBatchStatus string

const (
	RedeemBatchActive RedeemBatchStatus = "active"
	RedeemBatchVoided RedeemBatchStatus = "voided"
)

// RedeemBatch 是一批兑换码：每个码兑换一次，得到一份 ProductID × Quantity 的授予（来源 redeem）。
type RedeemBatch struct {
	ID        string
	Name      string
	Purpose   RedeemPurpose
	ProductID string
	// Quantity 是每个码兑换几个计费周期或几件。
	Quantity  int64
	CodeCount int
	// OncePerUser 为 true 时同一用户在这批里只能兑换一个码。
	OncePerUser bool
	StartsAt    *time.Time
	ExpiresAt   *time.Time
	// SettlePriceCents、SettleCurrency 是每个码的结算价，只用于报表，不计收入；没有时为 0 和空串。
	SettlePriceCents int64
	SettleCurrency   string
	Status           RedeemBatchStatus
	CreatedBy        string
	IdempotencyKey   string
	VoidedBy         string
	VoidReason       string
	CreatedAt        time.Time
}

// open 报告 now 时这批码能不能兑换。
func (b *RedeemBatch) open(now time.Time) bool {
	return b.Status == RedeemBatchActive && (b.StartsAt == nil || !now.Before(*b.StartsAt)) && (b.ExpiresAt == nil || now.Before(*b.ExpiresAt))
}

// RedeemCodeStatus 是一个码的状态。
type RedeemCodeStatus string

const (
	RedeemCodeUnused   RedeemCodeStatus = "unused"
	RedeemCodeRedeemed RedeemCodeStatus = "redeemed"
	RedeemCodeVoided   RedeemCodeStatus = "voided"
)

// RedeemCode 是一个兑换码。码是持有即可用的凭证，和密码一样不存明文，只存规范化后的 SHA-256（Hash）。
type RedeemCode struct {
	Hash       string
	BatchID    string
	Status     RedeemCodeStatus
	RedeemedBy string
	RedeemedAt *time.Time
	// AwardID 是兑换产生的授予。
	AwardID    string
	VoidedBy   string
	VoidReason string
}

// 兑换码的写法：16 位 Crockford Base32，分 4 组（XXXX-XXXX-XXXX-XXXX），约 80 位熵。
const (
	redeemAlphabet  = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	redeemCodeChars = 16
)

// newRedeemCode 生成一个兑换码（给人看的写法）。
func newRedeemCode() string {
	buf := make([]byte, redeemCodeChars)
	_, _ = rand.Read(buf) // crypto/rand.Read 不会返回错误
	var b strings.Builder
	for i, x := range buf {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(redeemAlphabet[x&31])
	}
	return b.String()
}

// normalizeRedeemCode 把用户输入规范成 16 位大写：忽略大小写、空格和连字符，O 当 0，I、L 当 1。不是合法的写法时 ok 为 false。
func normalizeRedeemCode(s string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch r {
		case ' ', '-', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(redeemAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	if b.Len() != redeemCodeChars {
		return "", false
	}
	return b.String(), true
}

// hashRedeemCode 是规范化后的码的 SHA-256（十六进制），库里只存它。
func hashRedeemCode(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// maxRedeemCodes 是一批最多几个码：生成和导出都在一个请求里完成。
const maxRedeemCodes = 10000

func invalidRedeemBatch(msg string) error {
	return errs.New(errs.KindInvalid, "billing_redeem_batch_invalid", msg)
}

func (b *RedeemBatch) validate() error {
	switch {
	case b.Name == "" || len([]rune(b.Name)) > 100:
		return invalidRedeemBatch("批次名称不能为空，不超过 100 个字")
	case !b.Purpose.Valid():
		return invalidRedeemBatch("用途只能是 distribution、enterprise、campaign、compensation")
	case b.CodeCount < 1 || b.CodeCount > maxRedeemCodes:
		return invalidRedeemBatch("一批生成 1 到 10000 个码")
	case b.StartsAt != nil && b.ExpiresAt != nil && !b.ExpiresAt.After(*b.StartsAt):
		return invalidRedeemBatch("过期时间要晚于开始时间")
	case b.SettlePriceCents < 0 || (b.SettlePriceCents > 0) != (b.SettleCurrency != ""),
		b.SettleCurrency != "" && !currencyPattern.MatchString(b.SettleCurrency):
		return invalidRedeemBatch("结算价要同时写金额（最小货币单位）和三位大写币种代码，或者都不写")
	}
	return nil
}
