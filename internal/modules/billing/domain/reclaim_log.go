package domain

import (
	"context"
	"time"
)

// ReclaimLog 记录一次收回实际改了什么；时段、计划和桶被改写或删除后，仍能逐次还原退款与人工操作的效果。
type ReclaimLog struct {
	ID         string        `json:"id"`
	UserID     string        `json:"user_id"`
	SourceType SourceType    `json:"source_type"`
	SourceID   string        `json:"source_id"`
	CauseType  string        `json:"cause_type"`
	CauseID    string        `json:"cause_id"`
	Items      []ReclaimItem `json:"items"`
	CreatedAt  time.Time     `json:"created_at"`
}

// ReclaimItem 是收回的一项变化。PreviousEndsAt/EndsAt 记录时段截断，PreviousRemaining/Remaining 记录桶变化；
// 删除和前移保留相关 ID 与起止时间。Kind 的取值是 segment_ended、segment_deleted、segment_moved、allowance_ended、
// allowance_deleted、bucket_reduced、bucket_revoked。
type ReclaimItem struct {
	Kind              string     `json:"kind"`
	ID                string     `json:"id"`
	ReplacementID     string     `json:"replacement_id,omitempty"`
	Type              string     `json:"type,omitempty"`
	Name              string     `json:"name,omitempty"`
	CardID            string     `json:"card_id,omitempty"`
	StartsAt          *time.Time `json:"starts_at,omitempty"`
	PreviousEndsAt    *time.Time `json:"previous_ends_at,omitempty"`
	EndsAt            *time.Time `json:"ends_at,omitempty"`
	PreviousRemaining int64      `json:"previous_remaining,omitempty"`
	Remaining         int64      `json:"remaining,omitempty"`
}

type reclaimCollector struct {
	items []ReclaimItem
}

func (c *reclaimCollector) add(item ReclaimItem) {
	c.items = append(c.items, item)
}

func (c *reclaimCollector) segment(kind string, v *Segment, endsAt *time.Time) {
	c.add(ReclaimItem{Kind: kind, ID: v.ID, Type: v.Type, Name: v.Name, CardID: v.CardID, StartsAt: &v.StartsAt, PreviousEndsAt: v.EndsAt, EndsAt: endsAt})
}

func (c *reclaimCollector) allowance(kind string, v *Allowance, endsAt time.Time) {
	c.add(ReclaimItem{Kind: kind, ID: v.ID, Name: v.Key, CardID: v.CardID, StartsAt: &v.AnchorAt, PreviousEndsAt: &v.EndsAt, EndsAt: &endsAt})
}

func (c *reclaimCollector) bucket(kind string, v *Bucket, remaining int64) {
	c.add(ReclaimItem{Kind: kind, ID: v.ID, Name: v.Key, PreviousRemaining: v.Remaining, Remaining: remaining})
}

func (s *Service) writeReclaimLog(ctx context.Context, src Source, causeType, causeID string, c *reclaimCollector) error {
	if len(c.items) == 0 {
		return nil
	}
	return s.reclaims.CreateReclaimLog(ctx, &ReclaimLog{
		ID: newID(), UserID: src.UserID, SourceType: src.Type, SourceID: src.ID,
		CauseType: causeType, CauseID: causeID, Items: c.items,
	})
}

// ReclaimRepository 保存和读取收回记录。
type ReclaimRepository interface {
	CreateReclaimLog(ctx context.Context, v *ReclaimLog) error
	ReclaimLogsBySource(ctx context.Context, sourceType SourceType, sourceID string) ([]*ReclaimLog, error)
	ReclaimLogsByCause(ctx context.Context, causeType, causeID string) ([]*ReclaimLog, error)
	ReclaimLogsByUser(ctx context.Context, userID string) ([]*ReclaimLog, error)
}
