package domain

import (
	"context"
	"fmt"
	"slices"
)

// DeletionBlocker 是注销前要用户知道的一件事：Acknowledgeable 为 true 的（如未用完的付费会员卡时长）用户明确确认后可以注销，
// 否则（如仍在自动续费的商店订阅，我方无法替用户取消）要先处理掉。Message 直接显示给用户。
type DeletionBlocker struct {
	Code            string
	Message         string
	Acknowledgeable bool
}

// DeletionGuard 由需要在注销前提醒用户的模块实现，经组合根适配器登记（Module.AddDeletionGuard）。只读，不改数据。
type DeletionGuard interface {
	DeletionBlockers(ctx context.Context, userID string) ([]DeletionBlocker, error)
}

// AddDeletionGuard 在启动时登记注销前置检查，必须在服务开始处理请求前登记完。
func (s *Service) AddDeletionGuard(g DeletionGuard) {
	if g == nil {
		panic("user: AddDeletionGuard: guard is nil")
	}
	s.guards = append(s.guards, g)
}

// DeletionBlockers 依次调用登记的检查，返回注销前要用户知道的全部事项（客户端在注销前展示、让用户确认）。
func (s *Service) DeletionBlockers(ctx context.Context, userID string) ([]DeletionBlocker, error) {
	out := []DeletionBlocker{}
	for _, g := range s.guards {
		bs, err := g.DeletionBlockers(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("deletion blockers: %w", err)
		}
		out = append(out, bs...)
	}
	return out, nil
}

// checkDeletion 在注销前检查：有不能确认的事项，或有可以确认但 acknowledged 里没列出的事项时返回 ErrDeletionBlocked，
// 客户端再用 DeletionBlockers 取出事项展示。检查在注销事务之外：它只是提醒，和注销之间的变化（如刚充了值）不影响数据正确性。
func (s *Service) checkDeletion(ctx context.Context, userID string, acknowledged []string) error {
	bs, err := s.DeletionBlockers(ctx, userID)
	if err != nil {
		return err
	}
	for _, b := range bs {
		if !b.Acknowledgeable || !slices.Contains(acknowledged, b.Code) {
			return ErrDeletionBlocked
		}
	}
	return nil
}
