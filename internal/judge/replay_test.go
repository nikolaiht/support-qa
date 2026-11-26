package judge

import (
	"context"
	"os"
	"reflect"
	"testing"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// TestCommittedEvaluationsReplay ties the published results to the code: it
// feeds every raw model answer in reports/evaluations-v1.jsonl back through
// validation and the evidence checks, and expects the findings stored in the
// same file. A change to parsing or evidence rules that would alter a
// published verdict fails here.
func TestCommittedEvaluationsReplay(t *testing.T) {
	convs := map[string]conversation.Conversation{}
	f, err := os.Open("../../data/conversations.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	all, err := conversation.ReadJSONL(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		convs[c.ID] = c
	}
	e, err := os.Open("../../reports/evaluations-v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	stored, err := evaluation.ReadJSONL(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(convs) {
		t.Fatalf("%d evaluations for %d conversations", len(stored), len(convs))
	}

	for _, want := range stored {
		t.Run(want.ConversationID, func(t *testing.T) {
			conv, ok := convs[want.ConversationID]
			if !ok {
				t.Fatal("evaluation of a conversation that is not in the dataset")
			}
			if want.RubricID != rubric.V1.ID() || want.PromptID != PromptID(rubric.V1) {
				t.Fatalf("judged with rubric %s and prompt %s; the code has %s and %s: re-run the judge and commit the new export",
					want.RubricID, want.PromptID, rubric.V1.ID(), PromptID(rubric.V1))
			}
			replay := &llm.Fake{Respond: func(context.Context, llm.Request) (llm.Response, error) {
				return llm.Response{Text: want.RawResponse, StopReason: llm.StopComplete}, nil
			}}
			got, err := New(replay, rubric.V1, Options{}).Evaluate(context.Background(), conv)
			if err != nil {
				t.Fatal(err)
			}
			if got.Outcome != want.Outcome || got.CoachingNote != want.CoachingNote || !reflect.DeepEqual(got.Findings, want.Findings) {
				t.Fatalf("replay differs from the committed evaluation:\n got %s %+v\nwant %s %+v", got.Outcome, got.Findings, want.Outcome, want.Findings)
			}
		})
	}
}
