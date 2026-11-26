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

// testStores returns every implementation to run the contract against.
// MongoDB runs when SUPPORT_QA_TEST_MONGO_URI is set (CI starts a mongo
// service container; locally: docker compose up -d mongo).
func testStores(t *testing.T) map[string]Store {
	t.Helper()
	stores := map[string]Store{"memory": NewMemory()}
	if uri := os.Getenv("SUPPORT_QA_TEST_MONGO_URI"); uri != "" {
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
		stores["mongo"] = s
	}
	return stores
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

func TestStoreContract(t *testing.T) {
	t0 := time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC)
	j1 := evaluation.Judge{RubricID: "v1-x", PromptID: "p1-x", Model: "m1", Settings: "effort=medium"}
	j2 := j1
	j2.Settings = "effort=low"
	for name, s := range testStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a := sample("c2", j1, t0.Add(2*time.Hour))
			b := sample("c1", j1, t0)
			other := sample("c1", j2, t0)
			for _, ev := range []evaluation.Evaluation{a, b, other} {
				if err := s.Save(ctx, ev); err != nil {
					t.Fatalf("save: %v", err)
				}
			}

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

			// Save with the same key replaces.
			a.Outcome = evaluation.OutcomeInvalidResponse
			a.Findings = nil
			if err := s.Save(ctx, a); err != nil {
				t.Fatal(err)
			}
			got, _, _ = s.Get(ctx, a.ID)
			if got.Outcome != evaluation.OutcomeInvalidResponse || len(got.Findings) != 0 {
				t.Fatalf("save did not replace: %+v", got)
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

			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if err := s.Save(cancelled, b); err == nil {
				t.Fatal("save with a cancelled context succeeded")
			}
		})
	}
}
