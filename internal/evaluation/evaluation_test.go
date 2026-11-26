package evaluation

import (
	"testing"

	"github.com/nikolaiht/support-qa/internal/rubric"
)

func TestScore(t *testing.T) {
	acc := func(v rubric.Verdict) Finding { return Finding{Verdict: v, Status: FindingAccepted} }
	disc := func(v rubric.Verdict) Finding { return Finding{Verdict: v, Status: FindingDiscarded} }

	tests := []struct {
		name    string
		ev      Evaluation
		want    float64
		wantOK  bool
	}{
		{name: "all pass", ev: Evaluation{Outcome: OutcomeScored, Findings: []Finding{acc(rubric.Pass), acc(rubric.Pass)}}, want: 1, wantOK: true},
		{name: "half", ev: Evaluation{Outcome: OutcomeScored, Findings: []Finding{acc(rubric.Pass), acc(rubric.Fail)}}, want: 0.5, wantOK: true},
		{name: "n/a ignored", ev: Evaluation{Outcome: OutcomeScored, Findings: []Finding{acc(rubric.Pass), acc(rubric.NotApplicable)}}, want: 1, wantOK: true},
		{name: "discarded ignored", ev: Evaluation{Outcome: OutcomeScored, Findings: []Finding{acc(rubric.Fail), disc(rubric.Pass)}}, want: 0, wantOK: true},
		{name: "nothing applicable", ev: Evaluation{Outcome: OutcomeScored, Findings: []Finding{acc(rubric.NotApplicable)}}, wantOK: false},
		{name: "invalid response never scores", ev: Evaluation{Outcome: OutcomeInvalidResponse, Findings: []Finding{acc(rubric.Pass)}}, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.ev.Score()
			if ok != tt.wantOK || (ok && got != tt.want) {
				t.Fatalf("Score() = %v, %v; want %v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
