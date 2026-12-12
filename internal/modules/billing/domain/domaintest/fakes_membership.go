package domaintest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/domain"
)

// ---- MembershipRepository ----

func (f *Store) LockUser(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LockedUsers = append(f.LockedUsers, userID)
	return nil
}

func cloneTerm(v *domain.Term) *domain.Term {
	c := clone(v)
	if v.RevokedAt != nil {
		c.RevokedAt = clone(v.RevokedAt)
	}
	return c
}

func (f *Store) CreateTerm(_ context.Context, v *domain.Term) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.terms {
		if t.SourceType == v.SourceType && t.SourceID == v.SourceID {
			return fmt.Errorf("domaintest: membership term of %s %s already exists", v.SourceType, v.SourceID)
		}
	}
	now := f.now()
	v.CreatedAt, v.UpdatedAt = now, now
	f.terms[v.ID] = cloneTerm(v)
	return nil
}

func (f *Store) SaveTerm(_ context.Context, v *domain.Term) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.terms[v.ID]
	if !ok {
		return domain.ErrTermNotFound
	}
	c := cloneTerm(cur)
	c.RevokedAt = nil
	if v.RevokedAt != nil {
		c.RevokedAt = clone(v.RevokedAt)
	}
	c.UpdatedAt = f.now()
	v.UpdatedAt = c.UpdatedAt
	f.terms[v.ID] = c
	return nil
}

func (f *Store) sortedTerms(keep func(*domain.Term) bool) []*domain.Term {
	out := []*domain.Term{}
	for _, t := range f.terms {
		if keep(t) {
			out = append(out, cloneTerm(t))
		}
	}
	slices.SortFunc(out, func(a, b *domain.Term) int {
		return cmp.Or(a.GrantedAt.Compare(b.GrantedAt), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (f *Store) TermsByUser(_ context.Context, userID string) ([]*domain.Term, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedTerms(func(t *domain.Term) bool { return t.UserID == userID }), nil
}

func (f *Store) TermBySource(_ context.Context, sourceType domain.SourceType, sourceID string) (*domain.Term, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.terms {
		if t.SourceType == sourceType && t.SourceID == sourceID {
			return cloneTerm(t), nil
		}
	}
	return nil, domain.ErrTermNotFound
}

func cloneSegment(v *domain.Segment) *domain.Segment { return clone(v) }

func (f *Store) sortedSegments(keep func(*domain.Segment) bool) []*domain.Segment {
	out := []*domain.Segment{}
	for _, s := range f.segments {
		if keep(s) {
			out = append(out, cloneSegment(s))
		}
	}
	slices.SortStableFunc(out, func(a, b *domain.Segment) int {
		return cmp.Or(a.StartsAt.Compare(b.StartsAt), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (f *Store) Segments(_ context.Context, userID string) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedSegments(func(s *domain.Segment) bool { return s.UserID == userID }), nil
}

func (f *Store) PageSegmentsByUser(_ context.Context, userID string, p page.Request) (page.Result[*domain.Segment], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sortedSegments(func(s *domain.Segment) bool { return s.UserID == userID })
	slices.Reverse(out)
	return resultPage(out, p), nil
}

func (f *Store) SegmentsBySource(_ context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedSegments(func(s *domain.Segment) bool { return s.SourceType == sourceType && s.SourceID == sourceID }), nil
}

func (f *Store) InsertSegment(_ context.Context, v *domain.Segment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v.CreatedAt = f.now()
	f.segments = append(f.segments, cloneSegment(v))
	f.SegmentWrites++
	return nil
}

func (f *Store) EndSegment(_ context.Context, id string, endsAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.segments {
		if s.ID == id {
			s.EndsAt = endsAt
		}
	}
	f.SegmentWrites++
	return nil
}

func (f *Store) DeleteSegment(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.segments = slices.DeleteFunc(f.segments, func(s *domain.Segment) bool { return s.ID == id })
	f.SegmentWrites++
	return nil
}

func cloneState(v *domain.MembershipState) *domain.MembershipState {
	c := clone(v)
	if v.ValidUntil != nil {
		c.ValidUntil = clone(v.ValidUntil)
	}
	return c
}

func (f *Store) LockState(_ context.Context, userID string) (*domain.MembershipState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.states[userID]
	if !ok {
		st = &domain.MembershipState{UserID: userID, UpdatedAt: f.now()}
		f.states[userID] = st
	}
	return cloneState(st), nil
}

func (f *Store) SaveState(_ context.Context, v *domain.MembershipState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.states[v.UserID]; !ok {
		return fmt.Errorf("domaintest: membership state of %s not locked", v.UserID)
	}
	v.UpdatedAt = f.now()
	f.states[v.UserID] = cloneState(v)
	f.StateWrites++
	return nil
}

func (f *Store) State(_ context.Context, userID string) (*domain.MembershipState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.states[userID]; ok {
		return cloneState(st), nil
	}
	return &domain.MembershipState{UserID: userID}, nil
}

func (f *Store) DueStates(_ context.Context, now time.Time, limit int) ([]*domain.MembershipState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.MembershipState
	for _, id := range slices.Sorted(maps.Keys(f.states)) {
		st := f.states[id]
		if st.ValidUntil != nil && !st.ValidUntil.After(now) && len(out) < limit {
			out = append(out, cloneState(st))
		}
	}
	return out, nil
}

func (f *Store) CreateChanges(_ context.Context, v []*domain.MembershipChange) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range v {
		c.CreatedAt = f.now()
		cp := *c
		f.changes = append(f.changes, &cp)
	}
	return nil
}

func (f *Store) listChanges(keep func(*domain.MembershipChange) bool) []*domain.MembershipChange {
	out := []*domain.MembershipChange{}
	for _, c := range f.changes {
		if keep(c) {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out
}

func (f *Store) ChangesBySource(_ context.Context, sourceType domain.SourceType, sourceID string) ([]*domain.MembershipChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listChanges(func(c *domain.MembershipChange) bool { return c.SourceType == sourceType && c.SourceID == sourceID }), nil
}

func (f *Store) ChangesByCause(_ context.Context, cause domain.ChangeCause, causeID string) ([]*domain.MembershipChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listChanges(func(c *domain.MembershipChange) bool { return c.Cause == cause && c.CauseID == causeID }), nil
}

func (f *Store) PageChangesByUser(_ context.Context, userID string, p page.Request) (page.Result[*domain.MembershipChange], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.listChanges(func(c *domain.MembershipChange) bool { return c.UserID == userID })
	slices.Reverse(out)
	return resultPage(out, p), nil
}

// Terms 是用户的全部时长（含已收回的），测试检查用。
func (f *Store) Terms(userID string) []*domain.Term {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedTerms(func(t *domain.Term) bool { return t.UserID == userID })
}

// UserSegments 是用户的全部时段，测试检查用。
func (f *Store) UserSegments(userID string) []*domain.Segment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sortedSegments(func(s *domain.Segment) bool { return s.UserID == userID })
}

// Changes 是全部变动记录，按写入先后。
func (f *Store) Changes() []*domain.MembershipChange {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listChanges(func(*domain.MembershipChange) bool { return true })
}

// StoredState 是快照（没有时为 nil），测试检查用。
func (f *Store) StoredState(userID string) *domain.MembershipState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.states[userID]; ok {
		return cloneState(st)
	}
	return nil
}

// ---- UserDataStore ----

func (f *Store) DeleteUserData(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = slices.DeleteFunc(f.changes, func(v *domain.MembershipChange) bool { return v.UserID == userID })
	f.segments = slices.DeleteFunc(f.segments, func(s *domain.Segment) bool { return s.UserID == userID })
	delete(f.states, userID)
	maps.DeleteFunc(f.terms, func(_ string, t *domain.Term) bool { return t.UserID == userID })
	return nil
}

func (f *Store) UserIDsAfter(_ context.Context, after string, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := map[string]bool{}
	for _, v := range f.changes {
		set[v.UserID] = true
	}
	for _, s := range f.segments {
		set[s.UserID] = true
	}
	for id := range f.states {
		set[id] = true
	}
	for _, t := range f.terms {
		set[t.UserID] = true
	}
	for _, sub := range f.subscriptions {
		set[sub.UserID] = true
	}
	out := []string{}
	for _, id := range slices.Sorted(maps.Keys(set)) {
		if id > after && len(out) < limit {
			out = append(out, id)
		}
	}
	return out, nil
}
