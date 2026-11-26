// Package store persists evaluations. MongoStore is the service store.
// MemoryStore backs tests, and serves a JSONL export without a database.
package store

import (
	"cmp"
	"context"
	"slices"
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

// JudgeCount is one judge and the number of evaluations stored for it.
type JudgeCount struct {
	Judge       evaluation.Judge
	Evaluations int
}

// Store is the persistence contract. Every implementation passes the same
// contract test.
type Store interface {
	// Save inserts the evaluation, or replaces the one with the same ID.
	// A scored evaluation is never replaced by an unscored one: the stored
	// evaluation is kept and saved is false. The check and the write are one
	// atomic step, so two concurrent runs cannot undo each other.
	Save(ctx context.Context, ev evaluation.Evaluation) (saved bool, err error)
	Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error)
	// List returns matching evaluations ordered by conversation time, then id.
	List(ctx context.Context, f Filter) ([]evaluation.Evaluation, error)
	// Judges returns the distinct judges among matching evaluations, ordered
	// by rubric, prompt, model and settings.
	Judges(ctx context.Context, f Filter) ([]JudgeCount, error)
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
func (m *MemoryStore) Save(ctx context.Context, ev evaluation.Evaluation) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.byID[ev.ID]; ok && prev.Outcome == evaluation.OutcomeScored && ev.Outcome != evaluation.OutcomeScored {
		return false, nil
	}
	m.byID[ev.ID] = normalizeTimes(ev)
	return true, nil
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
	slices.SortFunc(out, func(a, b evaluation.Evaluation) int {
		return cmp.Or(a.ConversationAt.Compare(b.ConversationAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Judges implements Store.
func (m *MemoryStore) Judges(ctx context.Context, f Filter) ([]JudgeCount, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := map[evaluation.Judge]int{}
	for _, ev := range m.byID {
		if f.matches(ev) {
			counts[ev.Judge]++
		}
	}
	var out []JudgeCount
	for j, n := range counts {
		out = append(out, JudgeCount{Judge: j, Evaluations: n})
	}
	sortJudges(out)
	return out, nil
}

// Close implements Store.
func (m *MemoryStore) Close(context.Context) error { return nil }

func (f Filter) matches(ev evaluation.Evaluation) bool {
	eq := func(want, got string) bool { return want == "" || want == got }
	return eq(f.Judge.RubricID, ev.RubricID) && eq(f.Judge.PromptID, ev.PromptID) &&
		eq(f.Judge.Model, ev.Model) && eq(f.Judge.Settings, ev.Settings)
}

func sortJudges(js []JudgeCount) {
	slices.SortFunc(js, func(a, b JudgeCount) int {
		return cmp.Or(
			cmp.Compare(a.Judge.RubricID, b.Judge.RubricID),
			cmp.Compare(a.Judge.PromptID, b.Judge.PromptID),
			cmp.Compare(a.Judge.Model, b.Judge.Model),
			cmp.Compare(a.Judge.Settings, b.Judge.Settings),
		)
	})
}
