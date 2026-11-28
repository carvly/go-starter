package domain

// 供 domain_test 包直接测商品的规范化和校验。
func (p *Product) Normalize()      { p.normalize() }
func (p *Product) Validate() error { return p.validate() }
