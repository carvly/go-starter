package domain

import (
	"context"

	"app.local/internal/kit/page"
)

// UserSegments 是后台用户详情「会员」的全部时段（卡和订阅，含已结束的），按开始时间倒序，页码分页。现在的会员见
// Membership，授予记录见 Awards。
func (s *Service) UserSegments(ctx context.Context, userID string, p page.Request) (page.Result[*Segment], error) {
	return s.memberships.PageSegmentsByUser(ctx, userID, p)
}

// UserMembershipChanges 是后台用户详情「会员」的变动记录，按时间倒序，页码分页。
func (s *Service) UserMembershipChanges(ctx context.Context, userID string, p page.Request) (page.Result[*MembershipChange], error) {
	return s.memberships.PageChangesByUser(ctx, userID, p)
}
