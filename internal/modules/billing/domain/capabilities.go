package domain

import "context"

// CapabilityRelation 是一处配置怎样引用登记的级别或资格规则。
type CapabilityRelation string

const (
	// RelationSells 是商品卖这一级（会员卡、订阅）。
	RelationSells CapabilityRelation = "sells"
	// RelationTrial 是免费试用给这一级，或要满足这个条件。
	RelationTrial CapabilityRelation = "trial"
	// RelationRedeem 是兑换码批次兑换这一级。
	RelationRedeem CapabilityRelation = "redeem"
	// RelationMinLevel 是优惠要求用户的级别不低于这一级（会员专享价）。
	RelationMinLevel CapabilityRelation = "min_level"
	// RelationCondition 是优惠要满足这个条件。
	RelationCondition CapabilityRelation = "condition"
)

// CapabilityRefKind 是引用方的类型。
type CapabilityRefKind string

const (
	RefProduct     CapabilityRefKind = "product"
	RefPromotion   CapabilityRefKind = "promotion"
	RefTrial       CapabilityRefKind = "trial"
	RefRedeemBatch CapabilityRefKind = "redeem_batch"
)

// CapabilityRef 是引用某个级别或资格规则的一处配置：商品、优惠、免费试用、兑换码批次（ID、名称、状态）。免费试用只有一份，
// ID 为空。
type CapabilityRef struct {
	Kind     CapabilityRefKind
	ID       string
	Title    string
	Status   string
	Relation CapabilityRelation
}

// Capabilities 是每个级别、每条资格规则被哪些配置引用；包括已经不登记（业务减少了级别、删掉了规则）但还被引用的。归档的
// 商品、作废的兑换码批次不算。
type Capabilities struct {
	Levels           map[int][]CapabilityRef
	EligibilityRules map[string][]CapabilityRef
}

// Capabilities 汇总登记的级别和资格规则在商品、优惠、免费试用、兑换码批次里的引用（后台「业务能力」页）。
func (s *Service) Capabilities(ctx context.Context) (*Capabilities, error) {
	products, err := s.catalog.ProductsByStatus(ctx, []ProductStatus{ProductDraft, ProductActive})
	if err != nil {
		return nil, err
	}
	promotions, err := s.promotions.AllPromotions(ctx)
	if err != nil {
		return nil, err
	}
	trial, err := s.trials.GetTrial(ctx)
	if err != nil {
		return nil, err
	}
	batches, err := s.redeem.ActiveRedeemBatches(ctx)
	if err != nil {
		return nil, err
	}
	c := &Capabilities{Levels: map[int][]CapabilityRef{}, EligibilityRules: map[string][]CapabilityRef{}}
	for _, p := range products {
		c.Levels[p.Level] = append(c.Levels[p.Level], CapabilityRef{Kind: RefProduct, ID: p.ID, Title: p.Title, Status: string(p.Status), Relation: RelationSells})
	}
	if trial.Version > 0 {
		status := "disabled"
		if trial.Enabled {
			status = "enabled"
		}
		ref := CapabilityRef{Kind: RefTrial, Title: "免费试用", Status: status, Relation: RelationTrial}
		if trial.Level > 0 {
			c.Levels[trial.Level] = append(c.Levels[trial.Level], ref)
		}
		for _, rule := range trial.Conditions.Rules {
			c.EligibilityRules[rule] = append(c.EligibilityRules[rule], ref)
		}
	}
	for _, b := range batches {
		c.Levels[b.Level] = append(c.Levels[b.Level], CapabilityRef{Kind: RefRedeemBatch, ID: b.ID, Title: b.Name, Status: string(b.Status), Relation: RelationRedeem})
	}
	for _, p := range promotions {
		ref := CapabilityRef{Kind: RefPromotion, ID: p.ID, Title: p.Name, Status: string(p.Status)}
		if p.Conditions.MinLevel > 0 {
			r := ref
			r.Relation = RelationMinLevel
			c.Levels[p.Conditions.MinLevel] = append(c.Levels[p.Conditions.MinLevel], r)
		}
		for _, rule := range p.Conditions.Rules {
			r := ref
			r.Relation = RelationCondition
			c.EligibilityRules[rule] = append(c.EligibilityRules[rule], r)
		}
	}
	return c, nil
}
