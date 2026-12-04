package domain

import "context"

// CapabilityRelation 是一处配置怎样引用登记的名字。
type CapabilityRelation string

const (
	// RelationGrant 是商品发放它（档位、功能、额度）。
	RelationGrant CapabilityRelation = "grant"
	// RelationPurchaseRequires 是商品要求先有这个档位才能买。
	RelationPurchaseRequires CapabilityRelation = "purchase_requires"
	// RelationPurchaseRequires 也用于购买资格里的业务规则。RelationTrial 是商品的免费试用要满足这个条件。
	RelationTrial CapabilityRelation = "trial"
	// RelationMinTier 是优惠要求用户的档位不低于某一级。
	RelationMinTier CapabilityRelation = "min_tier"
	// RelationCondition 是优惠要满足这个条件。
	RelationCondition CapabilityRelation = "condition"
	// RelationDeducts 是计量项扣这种额度。
	RelationDeducts CapabilityRelation = "deducts"
	// RelationTierPricing 是计量项按这个档位组的级别定专属价格。
	RelationTierPricing CapabilityRelation = "tier_pricing"
)

// CapabilityRefKind 是引用方的类型。
type CapabilityRefKind string

const (
	RefProduct   CapabilityRefKind = "product"
	RefPromotion CapabilityRefKind = "promotion"
	RefMeter     CapabilityRefKind = "meter"
)

// CapabilityRef 是引用某个登记名字的一处配置：商品、优惠（ID、名称、状态），或计量项（ID 是计量项名字）。
type CapabilityRef struct {
	Kind     CapabilityRefKind
	ID       string
	Title    string
	Status   string
	Relation CapabilityRelation
	// Level 是档位相关的引用涉及的级别（发放第几级、最低第几级），其它为 0。
	Level int
}

// Capabilities 是每个名字被哪些配置引用，按名字分组；包括已停用（没登记）但还被引用的名字。归档的商品不算。
type Capabilities struct {
	Features         map[string][]CapabilityRef
	Quotas           map[string][]CapabilityRef
	TierGroups       map[string][]CapabilityRef
	EligibilityRules map[string][]CapabilityRef
}

// addConditions 记下条件里引用的档位组（tierRel，带最低级别）和业务规则（ruleRel）。
func addConditions(c *Capabilities, cond Conditions, ref CapabilityRef, tierRel, ruleRel CapabilityRelation) {
	if t := cond.MinTier; t != nil {
		r := ref
		r.Relation, r.Level = tierRel, t.MinTierLevel
		c.TierGroups[t.Group] = append(c.TierGroups[t.Group], r)
	}
	for _, rule := range cond.Rules {
		r := ref
		r.Relation = ruleRel
		c.EligibilityRules[rule] = append(c.EligibilityRules[rule], r)
	}
}

// Capabilities 汇总登记的名字在商品、优惠、计量项里的引用（后台「业务能力」页）。
func (s *Service) Capabilities(ctx context.Context) (*Capabilities, error) {
	products, err := s.catalog.ProductsByStatus(ctx, []ProductStatus{ProductDraft, ProductActive})
	if err != nil {
		return nil, err
	}
	promotions, err := s.promotions.AllPromotions(ctx)
	if err != nil {
		return nil, err
	}
	c := &Capabilities{
		Features: map[string][]CapabilityRef{}, Quotas: map[string][]CapabilityRef{},
		TierGroups: map[string][]CapabilityRef{}, EligibilityRules: map[string][]CapabilityRef{},
	}
	add := func(m map[string][]CapabilityRef, name string, ref CapabilityRef) { m[name] = append(m[name], ref) }
	for _, p := range products {
		ref := CapabilityRef{Kind: RefProduct, ID: p.ID, Title: p.Title, Status: string(p.Status), Relation: RelationGrant}
		for _, g := range p.Grants {
			switch g.Type {
			case GrantTier:
				r := ref
				r.Level = g.Level
				add(c.TierGroups, g.Group, r)
			case GrantFeature:
				add(c.Features, g.Key, ref)
			case GrantQuota:
				add(c.Quotas, g.Key, ref)
			}
		}
		addConditions(c, p.PurchaseRequires, ref, RelationPurchaseRequires, RelationPurchaseRequires)
		if p.Trial != nil {
			addConditions(c, p.Trial.Conditions, ref, RelationTrial, RelationTrial)
		}
	}
	for _, p := range promotions {
		ref := CapabilityRef{Kind: RefPromotion, ID: p.ID, Title: p.Name, Status: string(p.Status)}
		addConditions(c, p.Conditions, ref, RelationMinTier, RelationCondition)
	}
	for _, m := range s.defs.list.Meters {
		ref := CapabilityRef{Kind: RefMeter, ID: m.Name, Title: m.Title, Relation: RelationDeducts}
		add(c.Quotas, m.Quota, ref)
		if m.TierGroup != "" {
			ref.Relation = RelationTierPricing
			add(c.TierGroups, m.TierGroup, ref)
		}
	}
	return c, nil
}
