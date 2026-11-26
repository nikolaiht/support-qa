package calibration

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

func TestKappa(t *testing.T) {
	tests := []struct {
		name   string
		c      Confusion
		want   float64
		wantOK bool
	}{
		{name: "perfect", c: Confusion{{5, 0, 0}, {0, 5, 0}, {0, 0, 0}}, want: 1, wantOK: true},
		{name: "chance level", c: Confusion{{25, 25, 0}, {25, 25, 0}, {0, 0, 0}}, want: 0, wantOK: true},
		// Classic textbook example: po = 0.7, pe = 0.5, kappa = 0.4.
		{name: "textbook", c: Confusion{{20, 5, 0}, {10, 15, 0}, {0, 0, 0}}, want: 0.4, wantOK: true},
		// Three classes: po = 0.9, row totals 4/3/3, column totals 4/4/2,
		// pe = (16+12+6)/100 = 0.34, kappa = 0.56/0.66.
		{name: "three classes", c: Confusion{{4, 0, 0}, {0, 3, 0}, {0, 1, 2}}, want: 0.56 / 0.66, wantOK: true},
		{name: "worse than chance", c: Confusion{{0, 5, 0}, {5, 0, 0}, {0, 0, 0}}, want: -1, wantOK: true},
		{name: "single class both raters", c: Confusion{{7, 0, 0}, {0, 0, 0}, {0, 0, 0}}, wantOK: false},
		{name: "empty", c: Confusion{}, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.c.Kappa()
			if ok != tt.wantOK || (ok && math.Abs(got-tt.want) > 1e-9) {
				t.Fatalf("Kappa() = %v, %v; want %v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAgreementInterval(t *testing.T) {
	diag := func(agree, disagree int) Confusion { return Confusion{{agree, disagree, 0}, {0, 0, 0}, {0, 0, 0}} }
	tests := []struct {
		name           string
		c              Confusion
		wantLo, wantHi float64
		wantOK         bool
	}{
		// Newcombe (1998), the standard worked example: 81 of 263.
		{name: "published example", c: diag(81, 182), wantLo: 0.2553, wantHi: 0.3662, wantOK: true},
		// Every pair agrees: the interval still has width, unlike the normal
		// approximation, which collapses to a point.
		{name: "all agree", c: diag(40, 0), wantLo: 0.9124, wantHi: 1, wantOK: true},
		{name: "one disagreement in 40", c: diag(39, 1), wantLo: 0.8712, wantHi: 0.9956, wantOK: true},
		{name: "three disagreements in 40", c: diag(37, 3), wantLo: 0.8014, wantHi: 0.9742, wantOK: true},
		{name: "none agree", c: diag(0, 40), wantLo: 0, wantHi: 0.0876, wantOK: true},
		{name: "no pairs", c: Confusion{}, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lo, hi, ok := tt.c.AgreementInterval()
			if ok != tt.wantOK || math.Abs(lo-tt.wantLo) > 5e-5 || math.Abs(hi-tt.wantHi) > 5e-5 {
				t.Fatalf("AgreementInterval() = %.4f, %.4f, %v; want %.4f, %.4f, %v", lo, hi, ok, tt.wantLo, tt.wantHi, tt.wantOK)
			}
		})
	}
}

func label(id string, v map[string]rubric.Verdict) Label {
	return Label{ConversationID: id, RubricVersion: "v1", Labeler: "nikolai", Verdicts: v}
}

func all(v rubric.Verdict) map[string]rubric.Verdict {
	m := map[string]rubric.Verdict{}
	for _, c := range rubric.V1.Criteria {
		m[c.ID] = v
	}
	return m
}

func scored(id string, v rubric.Verdict, discard string) evaluation.Evaluation {
	ev := evaluation.Evaluation{ConversationID: id, Outcome: evaluation.OutcomeScored}
	for _, c := range rubric.V1.Criteria {
		f := evaluation.Finding{CriterionID: c.ID, Verdict: v, Status: evaluation.FindingAccepted, Rationale: "r"}
		if c.ID == discard {
			f.Status = evaluation.FindingDiscarded
		}
		ev.Findings = append(ev.Findings, f)
	}
	return ev
}

func TestCompare(t *testing.T) {
	labels := []Label{
		label("a", all(rubric.Pass)),
		label("b", all(rubric.Pass)),
		label("c", all(rubric.Pass)),
		label("d", all(rubric.Pass)),
	}
	evs := []evaluation.Evaluation{
		scored("a", rubric.Pass, ""),
		scored("b", rubric.Fail, "tone"),
		{ConversationID: "c", Outcome: evaluation.OutcomeInvalidResponse},
	}
	res := Compare(rubric.V1, labels, evs)

	if res.Labeled != 4 || res.Compared != 2 {
		t.Fatalf("labeled=%d compared=%d", res.Labeled, res.Compared)
	}
	if len(res.MissingJudgement) != 1 || res.MissingJudgement[0] != "d" {
		t.Fatalf("missing = %v", res.MissingJudgement)
	}
	if got := res.Unscored[evaluation.OutcomeInvalidResponse]; len(got) != 1 || got[0] != "c" {
		t.Fatalf("unscored = %v", res.Unscored)
	}
	n := len(rubric.V1.Criteria)
	if res.Overall.N() != 2*n-1 {
		t.Fatalf("overall pairs = %d, want %d (one discarded)", res.Overall.N(), 2*n-1)
	}
	if len(res.Disagreements) != n-1 {
		t.Fatalf("disagreements = %d, want %d", len(res.Disagreements), n-1)
	}
	for _, ca := range res.Criteria {
		if ca.CriterionID == "tone" && ca.Discarded != 1 {
			t.Fatalf("tone discarded = %d", ca.Discarded)
		}
	}
	// a: reference 1.0 vs judge 1.0. b: judge fails every counted criterion
	// (tone is discarded, so it drops out of both scores): 1.0 vs 0.0.
	// MAE = 0.5.
	if res.ScorePairs != 2 || res.ScoreMAE != 0.5 {
		t.Fatalf("score MAE = %v over %d", res.ScoreMAE, res.ScorePairs)
	}

	md := Markdown(res, ReportMeta{Judge: evaluation.Judge{RubricID: "v1-x", PromptID: "p1-x", Model: "m", Settings: "s"}, Labeler: "nikolai", Generated: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)}, rubric.V1)
	for _, want := range []string{
		"# Calibration report", "Cohen", "Disagreements",
		"Not judged with this rubric and model: 1 (`d`)", "Judged as `invalid_response`, so not compared: 1 (`c`)",
		// Agreement is shown as a count and an interval, not a rounded
		// percentage: a agrees, b disagrees, and b's tone was discarded.
		"| order_verification | 1/2 (50.0%) | 9.5–90.5% |",
		"| tone | 1/1 (100.0%) | 20.7–100.0% |",
		// Every section heading starts a new block.
		"\n\n### resolution\n\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("report missing %q", want)
		}
	}
}

func TestLabelValidate(t *testing.T) {
	good := all(rubric.Pass)
	tests := []struct {
		name    string
		mut     func(l *Label)
		wantErr string
	}{
		{name: "valid", mut: func(*Label) {}},
		{name: "wrong rubric", mut: func(l *Label) { l.RubricVersion = "v0" }, wantErr: "not v1"},
		{name: "missing criterion", mut: func(l *Label) { delete(l.Verdicts, "tone") }, wantErr: "missing verdict for tone"},
		{name: "n/a where forbidden", mut: func(l *Label) { l.Verdicts["resolution"] = rubric.NotApplicable }, wantErr: "cannot be not_applicable"},
		{name: "unknown criterion", mut: func(l *Label) { l.Verdicts["speed"] = rubric.Pass }, wantErr: "unknown criterion"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := map[string]rubric.Verdict{}
			for k, x := range good {
				v[k] = x
			}
			l := label("a", v)
			tt.mut(&l)
			err := l.Validate(rubric.V1)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Validate() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestReadLabelsLaterLineWins(t *testing.T) {
	var b strings.Builder
	first := label("a", all(rubric.Pass))
	second := label("a", all(rubric.Fail))
	for _, l := range []Label{first, second} {
		if err := WriteLabel(&b, l); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadLabels(strings.NewReader(b.String()), rubric.V1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Verdicts["tone"] != rubric.Fail {
		t.Fatalf("got %+v", got)
	}
}

func TestScoreMAEUsesTheSameCriteria(t *testing.T) {
	// The reference fails tone, everything else passes. The judge passes
	// everything but its tone finding was discarded. Over the criteria that
	// count for the judge, both scores are 1.0.
	ref := all(rubric.Pass)
	ref["tone"] = rubric.Fail
	res := Compare(rubric.V1, []Label{label("a", ref)}, []evaluation.Evaluation{scored("a", rubric.Pass, "tone")})
	if res.ScorePairs != 1 || res.ScoreMAE != 0 {
		t.Fatalf("MAE = %v over %d, want 0: a discarded finding must drop out of both scores", res.ScoreMAE, res.ScorePairs)
	}
}

func TestMacroKappa(t *testing.T) {
	res := Result{Criteria: []CriterionAgreement{
		{CriterionID: "a", Confusion: Confusion{{5, 0, 0}, {0, 5, 0}, {0, 0, 0}}},    // 1.0
		{CriterionID: "b", Confusion: Confusion{{20, 5, 0}, {10, 15, 0}, {0, 0, 0}}}, // 0.4
		{CriterionID: "c", Confusion: Confusion{{7, 0, 0}, {0, 0, 0}, {0, 0, 0}}},    // undefined
	}}
	k, n := res.MacroKappa()
	if n != 2 || math.Abs(k-0.7) > 1e-9 {
		t.Fatalf("MacroKappa() = %v over %d, want 0.7 over 2", k, n)
	}
}
