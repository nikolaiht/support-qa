package calibration

import (
	"fmt"
	"strings"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// ReportMeta identifies what was calibrated.
type ReportMeta struct {
	Judge evaluation.Judge
	// Labeler names who produced the reference labels; Source says how.
	Labeler   string
	Source    string
	Dataset   string
	Generated time.Time
}

// Strength names a kappa value on the Landis & Koch scale, the convention
// most annotation work reports against.
func Strength(k float64) string {
	switch {
	case k < 0:
		return "worse than chance"
	case k <= 0.20:
		return "slight"
	case k <= 0.40:
		return "fair"
	case k <= 0.60:
		return "moderate"
	case k <= 0.80:
		return "substantial"
	default:
		return "almost perfect"
	}
}

// agreement renders the agreement as a count and a rate, "39/40 (97.5%)".
// The count keeps a small sample visible, and one decimal avoids rounding
// 37 of 40 down and 39 of 40 up.
func agreement(c Confusion) string {
	a, ok := c.Agreement()
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%d/%d (%.1f%%)", c.Agreed(), c.N(), a*100)
}

func interval(c Confusion) string {
	lo, hi, ok := c.AgreementInterval()
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%.1f–%.1f%%", lo*100, hi*100)
}

func kappa(c Confusion) string {
	k, ok := c.Kappa()
	if !ok {
		return "undefined"
	}
	return fmt.Sprintf("%.2f (%s)", k, Strength(k))
}

// Markdown renders the calibration result as a report for the repository.
func Markdown(res Result, meta ReportMeta, r rubric.Rubric) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	w("# Calibration report\n\n")
	w("Agreement between the LLM judge and reference labels on the same conversations.\n\n")
	w("| | |\n|---|---|\n")
	w("| Rubric | `%s` |\n| Prompt | `%s` |\n| Judge model | `%s` |\n| Judge settings | `%s` |\n| Reference labels | %s |\n",
		meta.Judge.RubricID, meta.Judge.PromptID, meta.Judge.Model, meta.Judge.Settings, meta.Labeler)
	if meta.Source != "" {
		w("| Reference source | %s |\n", meta.Source)
	}
	if meta.Dataset != "" {
		w("| Dataset | `%s` |\n", meta.Dataset)
	}
	w("| Generated | %s |\n\n", meta.Generated.UTC().Format("2006-01-02 15:04 MST"))

	w("## Coverage\n\n")
	w("- Conversations labeled: %d\n", res.Labeled)
	w("- Compared (labeled and scored by the judge): %d\n", res.Compared)
	if len(res.MissingJudgement) > 0 {
		w("- Not judged with this rubric and model: %d (%s)\n", len(res.MissingJudgement), codeList(res.MissingJudgement))
	}
	for _, o := range evaluation.Outcomes {
		if ids := res.Unscored[o]; len(ids) > 0 {
			w("- Judged as `%s`, so not compared: %d (%s)\n", o, len(ids), codeList(ids))
		}
	}
	discarded := 0
	for _, ca := range res.Criteria {
		discarded += ca.Discarded
	}
	w("- Criterion verdicts discarded because the judge's evidence failed verification: %d\n\n", discarded)

	w("## Agreement per criterion\n\n")
	w("Agreement is the share of conversations where the judge and the reference gave the same verdict. ")
	w("The interval is the 95%% Wilson score interval for that share: it shows how much a sample of this size can tell. ")
	w("Cohen's kappa corrects agreement for what two raters would reach by chance. It rests on the same sample, so read it with the same caution. ")
	w("It is undefined when both raters gave one single verdict throughout.\n\n")
	w("| Criterion | Agreement | 95%% interval | Cohen's kappa | Discarded |\n|---|---:|---:|---|---:|\n")
	for _, ca := range res.Criteria {
		w("| %s | %s | %s | %s | %d |\n", ca.CriterionID, agreement(ca.Confusion), interval(ca.Confusion), kappa(ca.Confusion), ca.Discarded)
	}
	// No interval for the pooled row: the five verdicts on one conversation
	// are not independent, so an interval over all of them would be too narrow.
	w("| all criteria, pooled | %s | – | %s | %d |\n\n", agreement(res.Overall), kappa(res.Overall), discarded)
	if mk, n := res.MacroKappa(); n > 0 {
		w("**Mean kappa across criteria: %.2f (%s)**, over %d criteria with a defined kappa. ", mk, Strength(mk), n)
		w("This is the headline figure. The pooled row mixes the criteria's different verdict distributions, which inflates its kappa.\n\n")
	}
	if res.ScorePairs > 0 {
		w("Conversation score (share of applicable criteria passed): mean absolute difference between reference and judge is %.2f over %d conversations.\n\n", res.ScoreMAE, res.ScorePairs)
	}

	w("## Confusion matrices\n\nRows are the reference verdict, columns the judge verdict.\n\n")
	for _, ca := range res.Criteria {
		if ca.Confusion.N() == 0 {
			continue
		}
		title := ca.CriterionID
		if c, ok := r.Criterion(ca.CriterionID); ok {
			title = c.Title
		}
		w("### %s\n\n| reference \\ judge | pass | fail | n/a |\n|---|---:|---:|---:|\n", title)
		for i, v := range rubric.Verdicts {
			row := ca.Confusion[i]
			w("| %s | %d | %d | %d |\n", v, row[0], row[1], row[2])
		}
		w("\n")
	}

	w("## Disagreements\n\n")
	if len(res.Disagreements) == 0 {
		w("None.\n")
		return b.String()
	}
	w("Each disagreement is a candidate for a rubric clarification, a prompt change or a labeling correction. ")
	w("Review them before changing anything: a disagreement is not automatically the judge's error.\n\n")
	current := ""
	for _, d := range res.Disagreements {
		if d.CriterionID != current {
			if current != "" {
				w("\n")
			}
			current = d.CriterionID
			w("### %s\n\n", current)
		}
		w("- conversation `%s`: reference **%s**, judge **%s**. %s", d.ConversationID, d.Human, d.Judge, oneLine(d.Rationale))
		for _, e := range d.Evidence {
			w(" Evidence [%d]: \"%s\".", e.Turn, oneLine(e.Quote))
		}
		if d.HumanNote != "" {
			w(" Reference note: %s", oneLine(d.HumanNote))
		}
		w("\n")
	}
	return b.String()
}

func codeList(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = "`" + id + "`"
	}
	return strings.Join(q, ", ")
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
