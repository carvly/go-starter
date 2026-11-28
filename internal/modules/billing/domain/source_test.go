package domain

import (
	"testing"
	"time"
)

// 订阅的时段不参与首尾相接；订单和以后新加的非订阅来源都接在同级时段后面。
func TestChainStart_SkipsOnlySubscriptions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := now.AddDate(0, 1, 0)
	for src, want := range map[SourceType]time.Time{
		SourceOrder:         end,
		SourceType("grant"): end,
		SourceSubscription:  now,
	} {
		segs := []*Segment{{Level: 2, SourceType: src, StartsAt: now, EndsAt: &end}}
		if got := chainStart(segs, 2, now); !got.Equal(want) {
			t.Errorf("来源 %s：chainStart = %s, want %s", src, got, want)
		}
	}
}
