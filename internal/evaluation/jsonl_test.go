package evaluation

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

func TestJSONLRoundTrip(t *testing.T) {
	j := Judge{RubricID: "v1-x", PromptID: "p1-x", Model: "m", Settings: "effort=medium"}
	at := time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC)
	want := []Evaluation{
		{
			ID: Key("c1", j), ConversationID: "c1", Channel: "chat", Topic: "late_delivery", ConversationAt: at, Judge: j,
			Outcome: OutcomeScored,
			Findings: []Finding{{
				CriterionID: "tone", Verdict: rubric.Pass, Rationale: "ok", Status: FindingAccepted,
				Evidence:        []Evidence{{Turn: 1, Quote: "happy to help"}},
				IgnoredEvidence: []Evidence{{Turn: 2, Quote: "ok"}},
			}},
			CoachingNote: "Keep it up.", RawResponse: `{"criteria":{}}`,
			Usage:     llm.Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40},
			LatencyMS: 1200, EvaluatedAt: at.Add(time.Hour),
		},
		{
			ID: Key("c2", j), ConversationID: "c2", Channel: "phone", ConversationAt: at, Judge: j,
			Outcome: OutcomeRefused, OutcomeDetail: "cyber", EvaluatedAt: at.Add(time.Hour),
		},
	}
	var buf bytes.Buffer
	if err := WriteJSONL(&buf, want); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(buf.String(), "\n"); lines != len(want) {
		t.Fatalf("wrote %d lines for %d evaluations", lines, len(want))
	}
	got, err := ReadJSONL(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the evaluations:\n got %+v\nwant %+v", got, want)
	}
}

func TestReadJSONLRejectsBadInput(t *testing.T) {
	const good = `{"id":"c1|j","conversation_id":"c1","outcome":"scored"}`
	tests := []struct {
		name    string
		input   string
		wantN   int
		wantErr string
	}{
		{name: "empty", input: "", wantN: 0},
		{name: "blank lines", input: "\n" + good + "\n\n", wantN: 1},
		{name: "unknown field", input: `{"id":"c1|j","score":1}`, wantErr: "evaluation 1"},
		{name: "not json", input: good + "\nnot json", wantErr: "evaluation 2"},
		{name: "missing id", input: `{"conversation_id":"c1","outcome":"scored"}`, wantErr: "evaluation 1: missing id"},
		{name: "unknown outcome", input: `{"id":"c1|j","outcome":"great"}`, wantErr: `evaluation 1: unknown outcome "great"`},
		{name: "duplicate id", input: good + "\n" + good, wantErr: `evaluation 2: duplicate id "c1|j"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadJSONL(strings.NewReader(tt.input))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || len(got) != tt.wantN {
				t.Fatalf("got %d evaluations, err %v; want %d", len(got), err, tt.wantN)
			}
		})
	}
}
