package domain

import (
	"context"
	"time"

	"app.local/internal/kit/page"
)

// ChangeKind 是一条权益变动记录对一份时长做了什么。
type ChangeKind string

const (
	// ChangeAdded 是新的时长放进时间线（入账、领试用、兑换、发放）。
	ChangeAdded ChangeKind = "added"
	// ChangeCut 是已开始的时长让位：截到当时，剩余部分回去排队。
	ChangeCut ChangeKind = "cut"
	// ChangeRevoked 是时长被收回：生效中的截到当时，排队的删除。
	ChangeRevoked ChangeKind = "revoked"
)

// ChangeCause 是变动的起因。
type ChangeCause string

const (
	CauseOrder        ChangeCause = "order"
	CauseTrial        ChangeCause = "trial"
	CauseRedeem       ChangeCause = "redeem"
	CauseAward        ChangeCause = "award"
	CauseSubscription ChangeCause = "subscription"
	CauseRefund       ChangeCause = "refund"
	CauseAwardRevoke  ChangeCause = "award_revoke"
	CauseBatchVoid    ChangeCause = "redeem_batch_void"
	CauseExpiry       ChangeCause = "expiry"
)

// TermPosition 是变动记录里一份时长在时间线上的位置：生效中或排队的时段，以及截断时剩下的时长（只是记录，不是放置的输入）。
type TermPosition struct {
	StartsAt  *time.Time     `json:"starts_at,omitempty"`
	EndsAt    *time.Time     `json:"ends_at,omitempty"`
	Remaining *time.Duration `json:"remaining,omitempty"`
}

// MembershipChange 是一条权益变动记录：一份受影响的时长、起因和前后位置。只有时长被加入、截断、收回时才写；排队的时长随
// 订阅续费、前面的时长变化跟着移动不写（位置由放置规则算出，剩余量没变）。
type MembershipChange struct {
	ID     string
	UserID string
	TermID string
	// SourceType、SourceID 是这份时长的来源（订单、授予）。
	SourceType SourceType
	SourceID   string
	Level      int
	Kind       ChangeKind
	Cause      ChangeCause
	CauseID    string
	Before     TermPosition
	After      TermPosition
	CreatedAt  time.Time
}

// MembershipRepository 管 membership_terms、membership_segments、membership_states、membership_changes。
type MembershipRepository interface {
	// LockUser 在事务里锁住用户的会员时间线：同一用户的入账、领取、兑换、发放、收回、订阅投影和重排串行执行。用 advisory
	// lock，锁得住还不存在的行。锁的顺序统一是先 LockUser 再 LockState。
	LockUser(ctx context.Context, userID string) error
	CreateTerm(ctx context.Context, v *Term) error
	// SaveTerm 保存收回时刻（时长的其它字段写入后不变）。
	SaveTerm(ctx context.Context, v *Term) error
	// TermsByUser 是用户的全部时长（含已收回的），按原始发放时刻排序。
	TermsByUser(ctx context.Context, userID string) ([]*Term, error)
	// TermBySource 是来源产生的时长；不存在返回 ErrTermNotFound。
	TermBySource(ctx context.Context, sourceType SourceType, sourceID string) (*Term, error)
	// Segments 是用户的全部时段（卡和订阅，含已结束的），按开始时间排序。
	Segments(ctx context.Context, userID string) ([]*Segment, error)
	// PageSegmentsByUser 是用户的全部时段（含已结束的），按开始时间倒序，页码分页。
	PageSegmentsByUser(ctx context.Context, userID string, p page.Request) (page.Result[*Segment], error)
	// SegmentsBySource 是一个来源的全部时段。
	SegmentsBySource(ctx context.Context, sourceType SourceType, sourceID string) ([]*Segment, error)
	InsertSegment(ctx context.Context, v *Segment) error
	// EndSegment 把时段的结束时间改为 endsAt。
	EndSegment(ctx context.Context, id string, endsAt time.Time) error
	DeleteSegment(ctx context.Context, id string) error
	// LockState 读出快照并加行锁，没有时先建一行（级别 0、版本 0）。必须在事务里、LockUser 之后调用。
	LockState(ctx context.Context, userID string) (*MembershipState, error)
	// SaveState 保存 LockState 读出的快照。
	SaveState(ctx context.Context, v *MembershipState) error
	// State 读快照，不加锁；没有时返回级别 0、ValidUntil 为空的快照。
	State(ctx context.Context, userID string) (*MembershipState, error)
	// DueStates 是 ValidUntil 已到、需要重排的快照，最多 limit 条。
	DueStates(ctx context.Context, now time.Time, limit int) ([]*MembershipState, error)
	CreateChanges(ctx context.Context, v []*MembershipChange) error
	ChangesBySource(ctx context.Context, sourceType SourceType, sourceID string) ([]*MembershipChange, error)
	ChangesByCause(ctx context.Context, cause ChangeCause, causeID string) ([]*MembershipChange, error)
	// PageChangesByUser 是用户的变动记录，按时间倒序，页码分页。
	PageChangesByUser(ctx context.Context, userID string, p page.Request) (page.Result[*MembershipChange], error)
}
