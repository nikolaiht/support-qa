package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
)

func TestHandler(t *testing.T) {
	judgeID := evaluation.Judge{RubricID: rubric.V1.ID(), PromptID: "p1-x", Model: "m", Settings: "s"}
	st := store.NewMemory()
	at := time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC)
	for i, o := range []evaluation.Outcome{evaluation.OutcomeScored, evaluation.OutcomeScored, evaluation.OutcomeInvalidResponse} {
		ev := evaluation.Evaluation{
			ID: string(rune('a' + i)), ConversationID: string(rune('a' + i)), Channel: "chat", Topic: "late_delivery",
			ConversationAt: at.AddDate(0, 0, 7*i), Judge: judgeID, Outcome: o,
		}
		if o == evaluation.OutcomeScored {
			ev.Findings = []evaluation.Finding{
				{CriterionID: "tone", Verdict: rubric.Pass, Status: evaluation.FindingAccepted},
				{CriterionID: "empathy", Verdict: rubric.Fail, Status: evaluation.FindingAccepted},
			}
			ev.CoachingNote = "Name the <customer's> problem."
		}
		if err := st.Save(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer((&Server{Store: st, Rubric: rubric.V1, Judge: judgeID, Logger: slog.New(slog.DiscardHandler)}).Handler())
	defer srv.Close()

	tests := []struct {
		path     string
		status   int
		contains []string
	}{
		{"/", 200, []string{"Support conversation quality", "invalid_response", "<svg class=\"spark\"", "Name the &lt;customer&#39;s&gt; problem."}},
		{"/api/insights", 200, []string{`"evaluations": 3`, `"tone"`}},
		{"/healthz", 200, []string{"ok"}},
		{"/nope", 404, nil},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+tt.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			for _, want := range tt.contains {
				if !strings.Contains(string(body), want) {
					t.Errorf("body missing %q", want)
				}
			}
		})
	}
}
