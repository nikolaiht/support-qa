// Package store persists evaluations. MongoStore is the service store;
// MemoryStore backs tests and offline runs.
package store

import (
	"context"
	"sort"
	"sync"

	"github.com/nikolaiht/support-qa/internal/evaluation"
)

// Filter selects evaluations. Each empty field of Judge matches anything;
// reports set all of them, so they read exactly one judge's evaluations.
type Filter struct {
	Judge evaluation.Judge
}

// ForJudge selects exactly one judge's evaluations.
func ForJudge(j evaluation.Judge) Filter { return Filter{Judge: j} }

// Store is the persistence contract shared by every implementation.
type Store interface {
	// Save inserts or replaces the evaluation with the same ID.
	Save(ctx context.Context, ev evaluation.Evaluation) error
	Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error)
	// List returns matching evaluations ordered by conversation time, then id.
	List(ctx context.Context, f Filter) ([]evaluation.Evaluation, error)
	Close(ctx context.Context) error
}

// MemoryStore is an in-process Store.
type MemoryStore struct {
	mu   sync.Mutex
	byID map[string]evaluation.Evaluation
}

// NewMemory returns an empty MemoryStore.
func NewMemory() *MemoryStore {
	return &MemoryStore{byID: map[string]evaluation.Evaluation{}}
}

// Save implements Store.
func (m *MemoryStore) Save(ctx context.Context, ev evaluation.Evaluation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byID[ev.ID] = normalizeTimes(ev)
	return nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error) {
	if err := ctx.Err(); err != nil {
		return evaluation.Evaluation{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, ok := m.byID[id]
	return ev, ok, nil
}

// List implements Store.
func (m *MemoryStore) List(ctx context.Context, f Filter) ([]evaluation.Evaluation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []evaluation.Evaluation
	for _, ev := range m.byID {
		if f.matches(ev) {
			out = append(out, ev)
		}
	}
	sortEvaluations(out)
	return out, nil
}

// Close implements Store.
func (m *MemoryStore) Close(context.Context) error { return nil }

func (f Filter) matches(ev evaluation.Evaluation) bool {
	eq := func(want, got string) bool { return want == "" || want == got }
	return eq(f.Judge.RubricID, ev.RubricID) && eq(f.Judge.PromptID, ev.PromptID) &&
		eq(f.Judge.Model, ev.Model) && eq(f.Judge.Settings, ev.Settings)
}

func sortEvaluations(evs []evaluation.Evaluation) {
	sort.Slice(evs, func(i, j int) bool {
		if !evs[i].ConversationAt.Equal(evs[j].ConversationAt) {
			return evs[i].ConversationAt.Before(evs[j].ConversationAt)
		}
		return evs[i].ID < evs[j].ID
	})
}
