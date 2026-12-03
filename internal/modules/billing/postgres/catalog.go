// Package postgres 是 billing 的 Repository 实现（pgx/v5，经 dbtx.Handle 取连接）。
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/dbtx"
	platformpg "app.local/internal/platform/postgres"
)

type CatalogRepository struct {
	handle *dbtx.Handle
}

func NewCatalogRepository(handle *dbtx.Handle) *CatalogRepository {
	return &CatalogRepository{handle: handle}
}

const productColumns = `id, code, kind, title, description, period, grants, purchase_requires, trial, status, version, created_at, updated_at`

func scanProduct(row pgx.CollectableRow) (*domain.Product, error) {
	var v domain.Product
	var grants, requires []byte
	if err := row.Scan(&v.ID, &v.Code, &v.Kind, &v.Title, &v.Description, &v.Period, &grants, &requires, &v.Trial, &v.Status, &v.Version, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(grants, &v.Grants); err != nil {
		return nil, fmt.Errorf("decode grants of product %s: %w", v.ID, err)
	}
	if requires != nil {
		if err := json.Unmarshal(requires, &v.PurchaseRequires); err != nil {
			return nil, fmt.Errorf("decode purchase_requires of product %s: %w", v.ID, err)
		}
	}
	return &v, nil
}

func productJSON(v *domain.Product) (grants, requires []byte, err error) {
	if grants, err = json.Marshal(v.Grants); err != nil {
		return nil, nil, err
	}
	if v.PurchaseRequires != nil {
		if requires, err = json.Marshal(v.PurchaseRequires); err != nil {
			return nil, nil, err
		}
	}
	return grants, requires, nil
}

func (r *CatalogRepository) CreateProduct(ctx context.Context, v *domain.Product) error {
	grants, requires, err := productJSON(v)
	if err != nil {
		return fmt.Errorf("postgres: create product: %w", err)
	}
	err = r.handle.Resolve(ctx).QueryRow(ctx, `
		INSERT INTO products (id, code, kind, title, description, period, grants, purchase_requires, trial, status, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now(), now())
		RETURNING created_at, updated_at`,
		v.ID, v.Code, v.Kind, v.Title, v.Description, v.Period, grants, requires, v.Trial, v.Status, v.Version,
	).Scan(&v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_products_code" {
		return domain.ErrProductCodeTaken
	}
	if err != nil {
		return fmt.Errorf("postgres: create product: %w", err)
	}
	return nil
}

func (r *CatalogRepository) UpdateProduct(ctx context.Context, v *domain.Product) error {
	grants, requires, err := productJSON(v)
	if err != nil {
		return fmt.Errorf("postgres: update product: %w", err)
	}
	q := r.handle.Resolve(ctx)
	err = q.QueryRow(ctx, `
		UPDATE products SET code = $3, kind = $4, title = $5, description = $6, period = $7, grants = $8,
			purchase_requires = $9, trial = $11, status = $10, version = version + 1, updated_at = now()
		WHERE id = $1 AND version = $2
		RETURNING version, created_at, updated_at`,
		v.ID, v.Version, v.Code, v.Kind, v.Title, v.Description, v.Period, grants, requires, v.Status, v.Trial,
	).Scan(&v.Version, &v.CreatedAt, &v.UpdatedAt)
	if platformpg.UniqueViolation(err) == "uk_products_code" {
		return domain.ErrProductCodeTaken
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM products WHERE id = $1)`, v.ID).Scan(&exists); err != nil {
			return fmt.Errorf("postgres: update product: %w", err)
		}
		if exists {
			return domain.ErrProductConflict
		}
		return domain.ErrProductNotFound
	}
	if err != nil {
		return fmt.Errorf("postgres: update product: %w", err)
	}
	return nil
}

func (r *CatalogRepository) GetProduct(ctx context.Context, id string) (*domain.Product, error) {
	return r.product(ctx, `WHERE id = $1`, id)
}

func (r *CatalogRepository) ProductByCode(ctx context.Context, code string) (*domain.Product, error) {
	return r.product(ctx, `WHERE code = $1`, code)
}

func (r *CatalogRepository) product(ctx context.Context, where string, arg string) (*domain.Product, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+productColumns+` FROM products `+where, arg)
	if err != nil {
		return nil, fmt.Errorf("postgres: get product: %w", err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanProduct)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrProductNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: get product: %w", err)
	}
	return v, nil
}

func (r *CatalogRepository) ProductsByIDs(ctx context.Context, ids []string) ([]*domain.Product, error) {
	if len(ids) == 0 {
		return []*domain.Product{}, nil
	}
	rows, err := r.handle.Resolve(ctx).Query(ctx, `SELECT `+productColumns+` FROM products WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("postgres: products by ids: %w", err)
	}
	v, err := pgx.CollectRows(rows, scanProduct)
	if err != nil {
		return nil, fmt.Errorf("postgres: products by ids: %w", err)
	}
	return v, nil
}

func (r *CatalogRepository) ListProducts(ctx context.Context, f domain.ProductFilter, s page.Sort, p page.Request) (page.Result[*domain.Product], error) {
	var w platformpg.Where
	w.Contains(f.Keyword, "code", "title")
	w.In("kind", strs(f.Kind))
	w.In("status", strs(f.Status))
	return platformpg.ListPage(ctx, r.handle.Resolve(ctx), "products", productColumns, w, s, p, scanProduct)
}

func strs[T ~string](vs []T) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

const listingColumns = `id, product_id, channel, channel_app, external_ref, price_source, audience, starts_at, ends_at, sort, status, version, created_at, updated_at`

func scanListing(row pgx.CollectableRow) (*domain.Listing, error) {
	var v domain.Listing
	var ref, audience []byte
	if err := row.Scan(&v.ID, &v.ProductID, &v.Channel, &v.ChannelApp, &ref, &v.PriceSource, &audience, &v.StartsAt, &v.EndsAt, &v.Sort, &v.Status, &v.Version, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(ref, &v.ExternalRef); err != nil {
		return nil, fmt.Errorf("decode external_ref of listing %s: %w", v.ID, err)
	}
	if len(v.ExternalRef) == 0 {
		v.ExternalRef = nil
	}
	if err := json.Unmarshal(audience, &v.Audience); err != nil {
		return nil, fmt.Errorf("decode audience of listing %s: %w", v.ID, err)
	}
	return &v, nil
}

func listingJSON(v *domain.Listing) (ref, audience []byte, err error) {
	m := v.ExternalRef
	if m == nil {
		m = map[string]string{}
	}
	if ref, err = json.Marshal(m); err != nil {
		return nil, nil, err
	}
	if audience, err = json.Marshal(v.Audience); err != nil {
		return nil, nil, err
	}
	return ref, audience, nil
}

func (r *CatalogRepository) CreateListing(ctx context.Context, v *domain.Listing) error {
	ref, audience, err := listingJSON(v)
	if err != nil {
		return fmt.Errorf("postgres: create listing: %w", err)
	}
	return r.handle.Run(ctx, func(ctx context.Context) error {
		err := r.handle.Resolve(ctx).QueryRow(ctx, `
			INSERT INTO product_listings (id, product_id, channel, channel_app, external_ref, external_key, price_source, audience,
				starts_at, ends_at, sort, status, version, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now(), now())
			RETURNING created_at, updated_at`,
			v.ID, v.ProductID, v.Channel, v.ChannelApp, ref, v.ExternalKey(), v.PriceSource, audience,
			v.StartsAt, v.EndsAt, v.Sort, v.Status, v.Version,
		).Scan(&v.CreatedAt, &v.UpdatedAt)
		if platformpg.UniqueViolation(err) == "uk_product_listings_channel_channel_app_external_key" {
			return domain.ErrListingTaken
		}
		if err != nil {
			return fmt.Errorf("postgres: create listing: %w", err)
		}
		return r.writePrices(ctx, v)
	})
}

func (r *CatalogRepository) writePrices(ctx context.Context, v *domain.Listing) error {
	q := r.handle.Resolve(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM listing_prices WHERE listing_id = $1`, v.ID); err != nil {
		return fmt.Errorf("postgres: replace listing prices: %w", err)
	}
	for _, p := range v.Prices {
		if _, err := q.Exec(ctx, `INSERT INTO listing_prices (listing_id, currency, amount_cents, created_at) VALUES ($1, $2, $3, now())`,
			v.ID, p.Currency, p.AmountCents); err != nil {
			return fmt.Errorf("postgres: insert listing price: %w", err)
		}
	}
	return nil
}

func (r *CatalogRepository) UpdateListing(ctx context.Context, v *domain.Listing) error {
	ref, audience, err := listingJSON(v)
	if err != nil {
		return fmt.Errorf("postgres: update listing: %w", err)
	}
	return r.handle.Run(ctx, func(ctx context.Context) error {
		q := r.handle.Resolve(ctx)
		err := q.QueryRow(ctx, `
			UPDATE product_listings SET channel_app = $3, external_ref = $4, external_key = $5, price_source = $6, audience = $7,
				starts_at = $8, ends_at = $9, sort = $10, status = $11, version = version + 1, updated_at = now()
			WHERE id = $1 AND version = $2
			RETURNING product_id, channel, version, created_at, updated_at`,
			v.ID, v.Version, v.ChannelApp, ref, v.ExternalKey(), v.PriceSource, audience, v.StartsAt, v.EndsAt, v.Sort, v.Status,
		).Scan(&v.ProductID, &v.Channel, &v.Version, &v.CreatedAt, &v.UpdatedAt)
		if platformpg.UniqueViolation(err) == "uk_product_listings_channel_channel_app_external_key" {
			return domain.ErrListingTaken
		}
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM product_listings WHERE id = $1)`, v.ID).Scan(&exists); err != nil {
				return fmt.Errorf("postgres: update listing: %w", err)
			}
			if exists {
				return domain.ErrListingConflict
			}
			return domain.ErrListingNotFound
		}
		if err != nil {
			return fmt.Errorf("postgres: update listing: %w", err)
		}
		return r.writePrices(ctx, v)
	})
}

func (r *CatalogRepository) GetListing(ctx context.Context, id string) (*domain.Listing, error) {
	ls, err := r.listings(ctx, `SELECT `+listingColumns+` FROM product_listings WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		return nil, domain.ErrListingNotFound
	}
	return ls[0], nil
}

func (r *CatalogRepository) ListingByExternalRef(ctx context.Context, channel, channelApp, externalKey string) (*domain.Listing, error) {
	ls, err := r.listings(ctx, `SELECT `+listingColumns+` FROM product_listings
		WHERE channel = $1 AND channel_app = $2 AND external_key = $3`, channel, channelApp, externalKey)
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		return nil, domain.ErrListingNotFound
	}
	return ls[0], nil
}

func (r *CatalogRepository) ListingsByProduct(ctx context.Context, productID string) ([]*domain.Listing, error) {
	return r.listings(ctx, `SELECT `+listingColumns+` FROM product_listings WHERE product_id = $1 ORDER BY sort, created_at, id`, productID)
}

func (r *CatalogRepository) ListingsByProducts(ctx context.Context, productIDs []string) ([]*domain.Listing, error) {
	return r.listings(ctx, `SELECT `+listingColumns+` FROM product_listings WHERE product_id = ANY($1) ORDER BY sort, created_at, id`, productIDs)
}

func (r *CatalogRepository) ActiveListings(ctx context.Context) ([]*domain.Listing, error) {
	return r.listings(ctx, `SELECT `+listingColumns+` FROM product_listings WHERE status = $1 ORDER BY sort, created_at, id`, domain.ListingActive)
}

func (r *CatalogRepository) GrantKeys(ctx context.Context) (domain.GrantKeys, error) {
	rows, err := r.handle.Resolve(ctx).Query(ctx, `
		SELECT DISTINCT g->>'type', COALESCE(CASE g->>'type' WHEN 'quota' THEN g->>'key' ELSE g->>'group' END, '')
		FROM products, jsonb_array_elements(grants) AS g
		WHERE g->>'type' IN ('quota', 'tier')
		ORDER BY 1, 2`)
	if err != nil {
		return domain.GrantKeys{}, fmt.Errorf("postgres: grant keys: %w", err)
	}
	var keys domain.GrantKeys
	var kind, key string
	_, err = pgx.ForEachRow(rows, []any{&kind, &key}, func() error {
		if kind == string(domain.GrantQuota) {
			keys.QuotaKeys = append(keys.QuotaKeys, key)
		} else {
			keys.TierGroups = append(keys.TierGroups, key)
		}
		return nil
	})
	if err != nil {
		return domain.GrantKeys{}, fmt.Errorf("postgres: grant keys: %w", err)
	}
	return keys, nil
}

// listings 查上架项并一次读出它们的价格。
func (r *CatalogRepository) listings(ctx context.Context, query string, args ...any) ([]*domain.Listing, error) {
	q := r.handle.Resolve(ctx)
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list listings: %w", err)
	}
	ls, err := pgx.CollectRows(rows, scanListing)
	if err != nil {
		return nil, fmt.Errorf("postgres: list listings: %w", err)
	}
	if len(ls) == 0 {
		return ls, nil
	}
	ids := make([]string, len(ls))
	byID := make(map[string]*domain.Listing, len(ls))
	for i, l := range ls {
		ids[i], byID[l.ID] = l.ID, l
	}
	rows, err = q.Query(ctx, `SELECT listing_id, currency, amount_cents FROM listing_prices WHERE listing_id = ANY($1::uuid[]) ORDER BY currency`, ids)
	if err != nil {
		return nil, fmt.Errorf("postgres: list listing prices: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var p domain.Price
		if err := rows.Scan(&id, &p.Currency, &p.AmountCents); err != nil {
			return nil, fmt.Errorf("postgres: scan listing price: %w", err)
		}
		byID[id].Prices = append(byID[id].Prices, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: list listing prices: %w", err)
	}
	return ls, nil
}
