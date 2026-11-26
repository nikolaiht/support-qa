package store

import (
	"context"
	"fmt"
	"os"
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

func sample(id, rubricID, model string, at time.Time) evaluation.Evaluation {
	return evaluation.Evaluation{
		ID:             evaluation.Key(id, rubricID, model),
		ConversationID: id,
		Channel:        "chat",
		Topic:          "late_delivery",
		ConversationAt: at,
		RubricID:       rubricID,
		JudgeModel:     model,
		Outcome:        evaluation.OutcomeScored,
		Findings: []evaluation.Finding{{
			CriterionID: "tone", Verdict: rubric.Pass, Rationale: "ok",
			Evidence: []evaluation.Evidence{{Turn: 1, Quote: "happy to help"}},
			Status:   evaluation.FindingAccepted,
		}},
		EvaluatedAt: at.Add(time.Hour),
	}
}

func TestStoreContract(t *testing.T) {
	t0 := time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC)
	for name, s := range testStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a := sample("c2", "v1-x", "m1", t0.Add(2*time.Hour))
			b := sample("c1", "v1-x", "m1", t0)
			other := sample("c1", "v2-y", "m1", t0)
			for _, ev := range []evaluation.Evaluation{a, b, other} {
				if err := s.Save(ctx, ev); err != nil {
					t.Fatalf("save: %v", err)
				}
			}

			got, ok, err := s.Get(ctx, a.ID)
			if err != nil || !ok {
				t.Fatalf("get: ok=%v err=%v", ok, err)
			}
			if got.ConversationID != "c2" || !got.ConversationAt.Equal(a.ConversationAt) || len(got.Findings) != 1 || got.Findings[0].Evidence[0].Quote != "happy to help" {
				t.Fatalf("round trip lost data: %+v", got)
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

			list, err := s.List(ctx, Filter{RubricID: "v1-x", JudgeModel: "m1"})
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
		})
	}
}
