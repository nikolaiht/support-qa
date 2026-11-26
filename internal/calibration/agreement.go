package calibration

import (
	"cmp"
	"math"
	"slices"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// Confusion counts human (row) against judge (column) verdicts, indexed in
// rubric.Verdicts order: pass, fail, not_applicable.
type Confusion [3][3]int

func verdictIndex(v rubric.Verdict) int {
	for i, x := range rubric.Verdicts {
		if x == v {
			return i
		}
	}
	return -1
}

func (c *Confusion) add(human, judge rubric.Verdict) {
	c[verdictIndex(human)][verdictIndex(judge)]++
}

// N is the number of compared pairs.
func (c Confusion) N() int {
	n := 0
	for _, row := range c {
		for _, v := range row {
			n += v
		}
	}
	return n
}

// Agreed is the number of pairs on the diagonal.
func (c Confusion) Agreed() int { return c[0][0] + c[1][1] + c[2][2] }

// Agreement is the share of pairs on the diagonal.
func (c Confusion) Agreement() (float64, bool) {
	n := c.N()
	if n == 0 {
		return 0, false
	}
	return float64(c.Agreed()) / float64(n), true
}

// z95 is the 97.5th percentile of the standard normal distribution, which
// bounds a two-sided 95% interval.
const z95 = 1.959964

// AgreementInterval is the 95% Wilson score interval for the agreement
// rate: the range the rate on new pairs could plausibly fall in, given how
// few pairs were compared. Unlike the normal approximation it stays inside
// [0, 1] and keeps its width when every pair agrees.
func (c Confusion) AgreementInterval() (lo, hi float64, ok bool) {
	p, ok := c.Agreement()
	if !ok {
		return 0, 0, false
	}
	n := float64(c.N())
	scale := 1 + z95*z95/n
	centre := (p + z95*z95/(2*n)) / scale
	half := z95 * math.Sqrt(p*(1-p)/n+z95*z95/(4*n*n)) / scale
	return math.Max(0, centre-half), math.Min(1, centre+half), true
}

// Kappa is Cohen's kappa: agreement corrected for the agreement expected by
// chance from each rater's verdict distribution. It is undefined when chance
// agreement is 1, i.e. both raters always gave the same single verdict.
func (c Confusion) Kappa() (float64, bool) {
	n := float64(c.N())
	if n == 0 {
		return 0, false
	}
	po, _ := c.Agreement()
	var pe float64
	for k := range 3 {
		var row, col float64
		for j := range 3 {
			row += float64(c[k][j])
			col += float64(c[j][k])
		}
		pe += (row / n) * (col / n)
	}
	if math.Abs(1-pe) < 1e-12 {
		return 0, false
	}
	return (po - pe) / (1 - pe), true
}

// CriterionAgreement is the comparison for one criterion.
type CriterionAgreement struct {
	CriterionID string
	Confusion   Confusion
	// Discarded are pairs dropped because the judge's evidence failed
	// verification; they are reported, not compared.
	Discarded int
}

// Disagreement is one criterion where human and judge differ.
type Disagreement struct {
	ConversationID string
	CriterionID    string
	Human          rubric.Verdict
	Judge          rubric.Verdict
	Rationale      string
	Evidence       []evaluation.Evidence
	HumanNote      string
}

// Result is the full calibration comparison.
type Result struct {
	Labeled int
	// Compared conversations had a scored judgement.
	Compared int
	// MissingJudgement: labeled but never judged with this rubric and model.
	MissingJudgement []string
	// Unscored: judged, but the outcome was not scored (e.g. invalid_response).
	Unscored      map[evaluation.Outcome][]string
	Criteria      []CriterionAgreement
	Overall       Confusion
	Disagreements []Disagreement
	// ScoreMAE is the mean absolute difference between the human and judge
	// conversation score (share of applicable criteria passed), over
	// conversations where both are defined.
	ScoreMAE   float64
	ScorePairs int
}

// Compare matches labels with evaluations (already filtered to one rubric
// and judge model) by conversation id.
func Compare(r rubric.Rubric, labels []Label, evs []evaluation.Evaluation) Result {
	byConv := make(map[string]evaluation.Evaluation, len(evs))
	for _, ev := range evs {
		byConv[ev.ConversationID] = ev
	}
	res := Result{Labeled: len(labels), Unscored: map[evaluation.Outcome][]string{}}
	crit := make(map[string]*CriterionAgreement, len(r.Criteria))
	for _, c := range r.Criteria {
		res.Criteria = append(res.Criteria, CriterionAgreement{CriterionID: c.ID})
	}
	for i := range res.Criteria {
		crit[res.Criteria[i].CriterionID] = &res.Criteria[i]
	}

	var absSum float64
	for _, l := range labels {
		ev, ok := byConv[l.ConversationID]
		if !ok {
			res.MissingJudgement = append(res.MissingJudgement, l.ConversationID)
			continue
		}
		if ev.Outcome != evaluation.OutcomeScored {
			res.Unscored[ev.Outcome] = append(res.Unscored[ev.Outcome], l.ConversationID)
			continue
		}
		res.Compared++
		for _, c := range r.Criteria {
			human := l.Verdicts[c.ID]
			f, ok := ev.Finding(c.ID)
			ca := crit[c.ID]
			if !ok || !f.Counts() {
				ca.Discarded++
				continue
			}
			ca.Confusion.add(human, f.Verdict)
			res.Overall.add(human, f.Verdict)
			if human != f.Verdict {
				res.Disagreements = append(res.Disagreements, Disagreement{
					ConversationID: l.ConversationID, CriterionID: c.ID,
					Human: human, Judge: f.Verdict,
					Rationale: f.Rationale, Evidence: f.Evidence, HumanNote: l.Note,
				})
			}
		}
		// Score both sides over the same criteria: those where the judge's
		// finding counts. A discarded finding drops out of the judge's
		// score, so it must drop out of the reference score too.
		hs, hok := labelScore(l, ev)
		js, jok := ev.Score()
		if hok && jok {
			absSum += math.Abs(hs - js)
			res.ScorePairs++
		}
	}
	if res.ScorePairs > 0 {
		res.ScoreMAE = absSum / float64(res.ScorePairs)
	}
	slices.Sort(res.MissingJudgement)
	slices.SortStableFunc(res.Disagreements, func(a, b Disagreement) int {
		return cmp.Or(cmp.Compare(a.CriterionID, b.CriterionID), cmp.Compare(a.ConversationID, b.ConversationID))
	})
	return res
}

func labelScore(l Label, ev evaluation.Evaluation) (float64, bool) {
	var pass, total int
	for id, v := range l.Verdicts {
		if f, ok := ev.Finding(id); !ok || !f.Counts() {
			continue
		}
		switch v {
		case rubric.Pass:
			pass++
			total++
		case rubric.Fail:
			total++
		}
	}
	if total == 0 {
		return 0, false
	}
	return float64(pass) / float64(total), true
}

// MacroKappa is the mean of the per-criterion kappas that are defined. It is
// the headline number: pooling all criteria into one matrix mixes their
// different base rates (not_applicable is concentrated in a few criteria)
// and inflates kappa.
func (r Result) MacroKappa() (float64, int) {
	var sum float64
	n := 0
	for _, ca := range r.Criteria {
		if k, ok := ca.Confusion.Kappa(); ok {
			sum += k
			n++
		}
	}
	if n == 0 {
		return 0, 0
	}
	return sum / float64(n), n
}
