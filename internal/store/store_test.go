package store

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// implementations lists every Store the contract runs against. open returns
// a fresh, empty store, or skips the subtest when the store is unavailable.
var implementations = []struct {
	name string
	open func(t *testing.T) Store
}{
	{"memory", func(*testing.T) Store { return NewMemory() }},
	{"mongo", openTestMongo},
}

// openTestMongo connects to SUPPORT_QA_TEST_MONGO_URI (CI starts a mongo
// service container; locally: make test-mongo) and uses a database of its
// own, dropped when the test ends.
func openTestMongo(t *testing.T) Store {
	t.Helper()
	uri := os.Getenv("SUPPORT_QA_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("SUPPORT_QA_TEST_MONGO_URI is not set; run 'make test-mongo' to include MongoDB")
	}
	ctx := context.Background()
	db := fmt.Sprintf("support_qa_test_%d", time.Now().UnixNano())
	s, err := OpenMongo(ctx, uri, db)
	if err != nil {
		t.Fatalf("open mongo: %v", err)
	}
	t.Cleanup(func() {
		_ = s.client.Database(db).Drop(ctx)
		_ = s.Close(ctx)
	})
	return s
}

func sample(id string, j evaluation.Judge, at time.Time) evaluation.Evaluation {
	return evaluation.Evaluation{
		ID:             evaluation.Key(id, j),
		ConversationID: id,
		Channel:        "chat",
		Topic:          "late_delivery",
		ConversationAt: at,
		Judge:          j,
		Outcome:        evaluation.OutcomeScored,
		Findings: []evaluation.Finding{
			{
				CriterionID: "tone", Verdict: rubric.Pass, Rationale: "ok",
				Evidence:        []evaluation.Evidence{{Turn: 1, Quote: "happy to help"}},
				IgnoredEvidence: []evaluation.Evidence{{Turn: 2, Quote: "ok"}},
				Status:          evaluation.FindingAccepted,
			},
			{
				CriterionID: "empathy", Verdict: rubric.Fail, Rationale: "generic",
				Evidence:      []evaluation.Evidence{{Turn: 9, Quote: "sorry for that"}},
				Status:        evaluation.FindingDiscarded,
				DiscardReason: evaluation.DiscardTurnOutOfRange,
			},
		},
		RawResponse: `{"criteria":{}}`,
		// Sub-millisecond precision: MongoDB stores milliseconds, and the
		// memory store must behave the same.
		EvaluatedAt: at.Add(time.Hour + 1234567*time.Nanosecond),
	}
}

// unscored is the result of a failed judgement of the same conversation.
func unscored(ev evaluation.Evaluation, o evaluation.Outcome) evaluation.Evaluation {
	ev.Outcome = o
	ev.OutcomeDetail = "claude api 529: overloaded"
	ev.Findings = nil
	ev.RawResponse = ""
	return ev
}

func mustSave(t *testing.T, s Store, ev evaluation.Evaluation) {
	t.Helper()
	saved, err := s.Save(context.Background(), ev)
	if err != nil || !saved {
		t.Fatalf("save %s: saved=%v err=%v", ev.ID, saved, err)
	}
}

var (
	t0 = time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC)
	j1 = evaluation.Judge{RubricID: "v1-x", PromptID: "p1-x", Model: "m1", Settings: "effort=medium"}
	j2 = evaluation.Judge{RubricID: "v1-x", PromptID: "p1-x", Model: "m1", Settings: "effort=low"}
)

func TestStoreContract(t *testing.T) {
	for _, impl := range implementations {
		t.Run(impl.name, func(t *testing.T) {
			ctx := context.Background()

			t.Run("round trip keeps every field", func(t *testing.T) {
				s := impl.open(t)
				a := sample("c1", j1, t0)
				mustSave(t, s, a)
				got, ok, err := s.Get(ctx, a.ID)
				if err != nil || !ok {
					t.Fatalf("get: ok=%v err=%v", ok, err)
				}
				want := a
				want.EvaluatedAt = a.EvaluatedAt.Truncate(time.Millisecond)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("round trip changed the evaluation:\n got %+v\nwant %+v", got, want)
				}
				if _, ok, err := s.Get(ctx, "missing"); ok || err != nil {
					t.Fatalf("get missing: ok=%v err=%v", ok, err)
				}
			})

			t.Run("save replaces, but never a scored result with an unscored one", func(t *testing.T) {
				tests := []struct {
					name      string
					first     evaluation.Outcome
					second    evaluation.Outcome
					wantSaved bool
				}{
					{"scored replaces scored", evaluation.OutcomeScored, evaluation.OutcomeScored, true},
					{"scored replaces unscored", evaluation.OutcomeProviderError, evaluation.OutcomeScored, true},
					{"unscored replaces unscored", evaluation.OutcomeProviderError, evaluation.OutcomeRefused, true},
					{"unscored does not replace scored", evaluation.OutcomeScored, evaluation.OutcomeProviderError, false},
				}
				for i, tt := range tests {
					t.Run(tt.name, func(t *testing.T) {
						s := impl.open(t)
						outcome := func(o evaluation.Outcome, note string) evaluation.Evaluation {
							ev := sample(fmt.Sprintf("c%d", i), j1, t0)
							ev.CoachingNote = note
							if o != evaluation.OutcomeScored {
								ev = unscored(ev, o)
							}
							return ev
						}
						first, second := outcome(tt.first, "first"), outcome(tt.second, "second")
						mustSave(t, s, first)
						saved, err := s.Save(ctx, second)
						if err != nil || saved != tt.wantSaved {
							t.Fatalf("second save: saved=%v err=%v, want saved=%v", saved, err, tt.wantSaved)
						}
						want := first
						if tt.wantSaved {
							want = second
						}
						got, _, err := s.Get(ctx, first.ID)
						if err != nil || got.Outcome != want.Outcome || got.CoachingNote != want.CoachingNote {
							t.Fatalf("stored outcome=%s note=%q err=%v, want outcome=%s note=%q",
								got.Outcome, got.CoachingNote, err, want.Outcome, want.CoachingNote)
						}
					})
				}
			})

			t.Run("list filters by judge and orders by conversation time", func(t *testing.T) {
				s := impl.open(t)
				for _, ev := range []evaluation.Evaluation{sample("c2", j1, t0.Add(2*time.Hour)), sample("c1", j1, t0), sample("c1", j2, t0)} {
					mustSave(t, s, ev)
				}
				list, err := s.List(ctx, ForJudge(j1))
				if err != nil {
					t.Fatal(err)
				}
				if len(list) != 2 || list[0].ConversationID != "c1" || list[1].ConversationID != "c2" {
					t.Fatalf("list filter/order wrong: %+v", list)
				}
				all, _ := s.List(ctx, Filter{})
				if len(all) != 3 {
					t.Fatalf("unfiltered list = %d, want 3", len(all))
				}
				byModel, _ := s.List(ctx, Filter{Judge: evaluation.Judge{Model: "m1"}})
				if len(byModel) != 3 {
					t.Fatalf("partial filter = %d, want 3", len(byModel))
				}
			})

			t.Run("judges counts evaluations per judge", func(t *testing.T) {
				s := impl.open(t)
				if got, err := s.Judges(ctx, Filter{}); err != nil || len(got) != 0 {
					t.Fatalf("empty store: %+v %v", got, err)
				}
				for _, ev := range []evaluation.Evaluation{sample("c2", j1, t0.Add(2*time.Hour)), sample("c1", j1, t0), sample("c1", j2, t0)} {
					mustSave(t, s, ev)
				}
				tests := []struct {
					name   string
					filter Filter
					want   []JudgeCount
				}{
					// Ordered by judge: "effort=low" sorts before "effort=medium".
					{"all", Filter{}, []JudgeCount{{Judge: j2, Evaluations: 1}, {Judge: j1, Evaluations: 2}}},
					{"one judge", ForJudge(j1), []JudgeCount{{Judge: j1, Evaluations: 2}}},
					{"partial filter", Filter{Judge: evaluation.Judge{Settings: "effort=low"}}, []JudgeCount{{Judge: j2, Evaluations: 1}}},
					{"no match", Filter{Judge: evaluation.Judge{Model: "other"}}, nil},
				}
				for _, tt := range tests {
					got, err := s.Judges(ctx, tt.filter)
					if err != nil || !reflect.DeepEqual(got, tt.want) {
						t.Fatalf("%s: Judges() = %+v, %v; want %+v", tt.name, got, err, tt.want)
					}
				}
			})

			t.Run("a cancelled context fails the save", func(t *testing.T) {
				s := impl.open(t)
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				if saved, err := s.Save(cancelled, sample("c1", j1, t0)); err == nil || saved {
					t.Fatalf("save with a cancelled context: saved=%v err=%v", saved, err)
				}
			})
		})
	}
}
