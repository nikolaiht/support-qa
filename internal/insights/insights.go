// Package insights turns stored evaluations into scores support teams can
// act on: pass rates per criterion, by channel and topic, weekly trends, and
// the conversations most worth coaching on.
package insights

import (
	"sort"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// Tally counts accepted verdicts for one criterion in one slice of data.
type Tally struct {
	Pass          int `json:"pass"`
	Fail          int `json:"fail"`
	NotApplicable int `json:"not_applicable"`
	// Discarded findings had unverifiable evidence; they are counted so a
	// rising discard rate is visible, but never enter the pass rate.
	Discarded int `json:"discarded"`
}

// Applicable is the number of pass and fail verdicts.
func (t Tally) Applicable() int { return t.Pass + t.Fail }

// PassRate is Pass / (Pass + Fail); ok is false when nothing applied.
func (t Tally) PassRate() (rate float64, ok bool) {
	if t.Applicable() == 0 {
		return 0, false
	}
	return float64(t.Pass) / float64(t.Applicable()), true
}

func (t *Tally) add(f evaluation.Finding) {
	if !f.Counts() {
		t.Discarded++
		return
	}
	switch f.Verdict {
	case rubric.Pass:
		t.Pass++
	case rubric.Fail:
		t.Fail++
	case rubric.NotApplicable:
		t.NotApplicable++
	}
}

// Week is one ISO week (starting Monday, UTC) of tallies per criterion.
type Week struct {
	Start    time.Time        `json:"start"`
	Criteria map[string]Tally `json:"criteria"`
	Scored   int              `json:"scored"`
}

// Coaching is a conversation worth reviewing with the agent.
type Coaching struct {
	ConversationID string    `json:"conversation_id"`
	At             time.Time `json:"at"`
	Score          float64   `json:"score"`
	Failed         []string  `json:"failed"`
	Note           string    `json:"note"`
}

// Report is the full set of insights for one rubric and judge model.
type Report struct {
	Evaluations int                         `json:"evaluations"`
	Outcomes    map[evaluation.Outcome]int  `json:"outcomes"`
	MeanScore   float64                     `json:"mean_score"`
	Criteria    map[string]Tally            `json:"criteria"`
	ByChannel   map[string]map[string]Tally `json:"by_channel"`
	ByTopic     map[string]map[string]Tally `json:"by_topic"`
	Weeks       []Week                      `json:"weeks"`
	Coaching    []Coaching                  `json:"coaching"`
	Rubric      rubric.Rubric               `json:"-"`
}

// Build aggregates evaluations judged against r. coachingLimit caps the
// number of low-scoring conversations returned.
func Build(evs []evaluation.Evaluation, r rubric.Rubric, coachingLimit int) Report {
	rep := Report{
		Evaluations: len(evs),
		Outcomes:    map[evaluation.Outcome]int{},
		Criteria:    map[string]Tally{},
		ByChannel:   map[string]map[string]Tally{},
		ByTopic:     map[string]map[string]Tally{},
		Rubric:      r,
	}
	weeks := map[time.Time]*Week{}
	var scoreSum float64
	var scored int

	for _, ev := range evs {
		rep.Outcomes[ev.Outcome]++
		if ev.Outcome != evaluation.OutcomeScored {
			continue
		}
		ws := WeekStart(ev.ConversationAt)
		w, ok := weeks[ws]
		if !ok {
			w = &Week{Start: ws, Criteria: map[string]Tally{}}
			weeks[ws] = w
		}
		w.Scored++
		var failed []string
		for _, f := range ev.Findings {
			bump(rep.Criteria, f)
			bump(nested(rep.ByChannel, string(ev.Channel)), f)
			bump(nested(rep.ByTopic, ev.Topic), f)
			bump(w.Criteria, f)
			if f.Counts() && f.Verdict == rubric.Fail {
				failed = append(failed, f.CriterionID)
			}
		}
		if s, ok := ev.Score(); ok {
			scoreSum += s
			scored++
			if len(failed) > 0 {
				rep.Coaching = append(rep.Coaching, Coaching{
					ConversationID: ev.ConversationID, At: ev.ConversationAt,
					Score: s, Failed: failed, Note: ev.CoachingNote,
				})
			}
		}
	}
	if scored > 0 {
		rep.MeanScore = scoreSum / float64(scored)
	}
	for _, w := range weeks {
		rep.Weeks = append(rep.Weeks, *w)
	}
	sort.Slice(rep.Weeks, func(i, j int) bool { return rep.Weeks[i].Start.Before(rep.Weeks[j].Start) })
	sort.SliceStable(rep.Coaching, func(i, j int) bool {
		if rep.Coaching[i].Score != rep.Coaching[j].Score {
			return rep.Coaching[i].Score < rep.Coaching[j].Score
		}
		return rep.Coaching[i].At.After(rep.Coaching[j].At)
	})
	if coachingLimit >= 0 && len(rep.Coaching) > coachingLimit {
		rep.Coaching = rep.Coaching[:coachingLimit]
	}
	return rep
}

func bump(m map[string]Tally, f evaluation.Finding) {
	t := m[f.CriterionID]
	t.add(f)
	m[f.CriterionID] = t
}

func nested(m map[string]map[string]Tally, key string) map[string]Tally {
	if m[key] == nil {
		m[key] = map[string]Tally{}
	}
	return m[key]
}

// WeekStart returns 00:00 UTC on the Monday of t's ISO week.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	offset := (int(t.Weekday()) + 6) % 7 // Monday = 0
	d := t.AddDate(0, 0, -offset)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

// SortedKeys returns map keys in order, for stable rendering.
func SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
