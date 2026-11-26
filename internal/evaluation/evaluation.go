// Package evaluation defines the stored result of judging one conversation.
package evaluation

import (
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// Outcome is what happened when a conversation was judged. Only
// OutcomeScored carries findings; every other outcome is a named failure and
// never contributes to scores.
type Outcome string

const (
	OutcomeScored          Outcome = "scored"
	OutcomeInvalidResponse Outcome = "invalid_response"
	OutcomeRefused         Outcome = "refused"
	OutcomeTruncated       Outcome = "truncated"
	OutcomeProviderError   Outcome = "provider_error"
)

// Outcomes lists every outcome in a stable order.
var Outcomes = []Outcome{OutcomeScored, OutcomeInvalidResponse, OutcomeRefused, OutcomeTruncated, OutcomeProviderError}

// FindingStatus says whether a finding survived evidence checks.
type FindingStatus string

const (
	FindingAccepted  FindingStatus = "accepted"
	FindingDiscarded FindingStatus = "discarded"
)

// Discard reasons.
const (
	DiscardNoEvidence     = "no_evidence"
	DiscardTurnOutOfRange = "turn_out_of_range"
	DiscardWrongSpeaker   = "wrong_speaker"
	DiscardQuoteTooShort  = "quote_too_short"
	DiscardQuoteNotFound  = "quote_not_verbatim"
)

// Evidence is a verbatim quote from one turn.
type Evidence struct {
	Turn  int    `json:"turn" bson:"turn"`
	Quote string `json:"quote" bson:"quote"`
}

// Finding is the judge's verdict on one criterion.
type Finding struct {
	CriterionID string         `json:"criterion_id" bson:"criterion_id"`
	Verdict     rubric.Verdict `json:"verdict" bson:"verdict"`
	Rationale   string         `json:"rationale" bson:"rationale"`
	Evidence    []Evidence     `json:"evidence" bson:"evidence"`
	// IgnoredEvidence holds verbatim quotes too short to prove anything.
	IgnoredEvidence []Evidence    `json:"ignored_evidence,omitempty" bson:"ignored_evidence,omitempty"`
	Status          FindingStatus `json:"status" bson:"status"`
	DiscardReason   string        `json:"discard_reason,omitempty" bson:"discard_reason,omitempty"`
}

// Counts returns true for findings that may enter scores.
func (f Finding) Counts() bool { return f.Status == FindingAccepted }

// Evaluation is the result of judging one conversation with one rubric
// version and one judge model.
type Evaluation struct {
	ID             string               `json:"id" bson:"_id"`
	ConversationID string               `json:"conversation_id" bson:"conversation_id"`
	Channel        conversation.Channel `json:"channel" bson:"channel"`
	Topic          string               `json:"topic" bson:"topic"`
	ConversationAt time.Time            `json:"conversation_at" bson:"conversation_at"`

	RubricID   string `json:"rubric_id" bson:"rubric_id"`
	PromptID   string `json:"prompt_id" bson:"prompt_id"`
	JudgeModel string `json:"judge_model" bson:"judge_model"`

	Outcome       Outcome   `json:"outcome" bson:"outcome"`
	OutcomeDetail string    `json:"outcome_detail,omitempty" bson:"outcome_detail,omitempty"`
	Findings      []Finding `json:"findings,omitempty" bson:"findings,omitempty"`
	CoachingNote  string    `json:"coaching_note,omitempty" bson:"coaching_note,omitempty"`
	// RawResponse is the model's answer as received, kept for debugging
	// invalid responses and auditing verdicts.
	RawResponse string `json:"raw_response,omitempty" bson:"raw_response,omitempty"`

	Usage       llm.Usage `json:"usage" bson:"usage"`
	LatencyMS   int64     `json:"latency_ms" bson:"latency_ms"`
	EvaluatedAt time.Time `json:"evaluated_at" bson:"evaluated_at"`
}

// Key is the idempotency key: one evaluation per conversation, rubric
// version and judge model. Re-running with the same triple overwrites.
func Key(conversationID, rubricID, judgeModel string) string {
	return conversationID + "|" + rubricID + "|" + judgeModel
}

// Finding returns the finding for a criterion.
func (e Evaluation) Finding(criterionID string) (Finding, bool) {
	for _, f := range e.Findings {
		if f.CriterionID == criterionID {
			return f, true
		}
	}
	return Finding{}, false
}

// Score is the share of applicable, accepted criteria that passed. ok is
// false when the evaluation was not scored or no criterion applied.
func (e Evaluation) Score() (score float64, ok bool) {
	if e.Outcome != OutcomeScored {
		return 0, false
	}
	var pass, total int
	for _, f := range e.Findings {
		if !f.Counts() || f.Verdict == rubric.NotApplicable {
			continue
		}
		total++
		if f.Verdict == rubric.Pass {
			pass++
		}
	}
	if total == 0 {
		return 0, false
	}
	return float64(pass) / float64(total), true
}
