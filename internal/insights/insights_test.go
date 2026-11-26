package insights

import (
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

func f(id string, v rubric.Verdict, accepted bool) evaluation.Finding {
	s := evaluation.FindingAccepted
	if !accepted {
		s = evaluation.FindingDiscarded
	}
	return evaluation.Finding{CriterionID: id, Verdict: v, Status: s}
}

func TestWeekStart(t *testing.T) {
	tests := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC), "2026-10-05"},   // Monday
		{time.Date(2026, 10, 11, 23, 0, 0, 0, time.UTC), "2026-10-05"}, // Sunday
		{time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC), "2026-10-12"},
		{time.Date(2026, 11, 1, 1, 0, 0, 0, time.FixedZone("CET", 3600)), "2026-10-26"}, // Sunday 00:00 UTC
	}
	for _, tt := range tests {
		if got := WeekStart(tt.in).Format("2006-01-02"); got != tt.want {
			t.Errorf("WeekStart(%v) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestBuild(t *testing.T) {
	mon := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	evs := []evaluation.Evaluation{
		{ConversationID: "a", Channel: "chat", Topic: "late_delivery", ConversationAt: mon, Outcome: evaluation.OutcomeScored,
			Findings: []evaluation.Finding{f("tone", rubric.Pass, true), f("empathy", rubric.Fail, true)}, CoachingNote: "name the problem"},
		{ConversationID: "b", Channel: "phone", Topic: "late_delivery", ConversationAt: mon.AddDate(0, 0, 7), Outcome: evaluation.OutcomeScored,
			Findings: []evaluation.Finding{f("tone", rubric.Pass, true), f("empathy", rubric.Pass, false), f("refund_policy", rubric.NotApplicable, true)}},
		{ConversationID: "c", Channel: "chat", Topic: "missing_items", ConversationAt: mon, Outcome: evaluation.OutcomeInvalidResponse},
	}
	rep := Build(evs, rubric.V1, 10)

	tests := []struct {
		name string
		got  any
		want any
	}{
		{"evaluations", rep.Evaluations, 3},
		{"invalid counted as outcome", rep.Outcomes[evaluation.OutcomeInvalidResponse], 1},
		{"tone passes", rep.Criteria["tone"].Pass, 2},
		{"empathy fail", rep.Criteria["empathy"].Fail, 1},
		{"empathy discarded is not a pass", rep.Criteria["empathy"].Pass, 0},
		{"empathy discarded counted", rep.Criteria["empathy"].Discarded, 1},
		{"refund n/a", rep.Criteria["refund_policy"].NotApplicable, 1},
		{"phone tone", rep.ByChannel["phone"]["tone"].Pass, 1},
		{"topic split", rep.ByTopic["late_delivery"]["tone"].Pass, 2},
		{"two weeks", len(rep.Weeks), 2},
		{"first week empathy fail", rep.Weeks[0].Criteria["empathy"].Fail, 1},
		{"mean score", rep.MeanScore, 0.75},
		{"coaching only failures", len(rep.Coaching), 1},
		{"coaching note", rep.Coaching[0].Note, "name the problem"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	if r, ok := rep.Criteria["empathy"].PassRate(); !ok || r != 0 {
		t.Errorf("empathy pass rate = %v %v", r, ok)
	}
	if _, ok := (Tally{NotApplicable: 3}).PassRate(); ok {
		t.Error("pass rate of only n/a must be undefined")
	}
}
