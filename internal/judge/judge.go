// Package judge scores one conversation against a rubric with an LLM. It
// owns the prompt, the response schema, response validation and evidence
// verification. It never turns a failure into a score: every failure mode is
// a named evaluation.Outcome.
package judge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// maxRawResponse bounds the stored raw answer (in runes); a valid answer is
// a few thousand characters, so this only trims runaway output.
const maxRawResponse = 32000

// Options tune a Judge.
type Options struct {
	// CallTimeout bounds one judgement, including SDK retries.
	CallTimeout time.Duration
	// MaxTokens caps the response, thinking included.
	MaxTokens int64
	// Now is injectable for tests.
	Now func() time.Time
}

// Judge evaluates conversations.
type Judge struct {
	provider llm.Provider
	rubric   rubric.Rubric
	opts     Options
	system   string
	schema   map[string]any
	identity evaluation.Judge
}

// New builds a Judge. Zero options get sensible defaults.
func New(p llm.Provider, r rubric.Rubric, opts Options) *Judge {
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = 3 * time.Minute
	}
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 16000
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	settings := fmt.Sprintf("max_tokens=%d", opts.MaxTokens)
	if s := p.Settings(); s != "" {
		settings = s + " " + settings
	}
	return &Judge{
		provider: p,
		rubric:   r,
		opts:     opts,
		system:   SystemPrompt(r),
		schema:   ResponseSchema(r),
		identity: evaluation.Judge{
			RubricID: r.ID(),
			PromptID: PromptID(r),
			Model:    p.Model(),
			Settings: settings,
		},
	}
}

// Identity is what this judge stores with every evaluation and what
// reports filter on.
func (j *Judge) Identity() evaluation.Judge {
	return j.identity
}

// Key is the idempotency key this judge writes for a conversation.
func (j *Judge) Key(conversationID string) string {
	return evaluation.Key(conversationID, j.identity)
}

// Evaluate judges one conversation. It returns an error only when retrying
// later is the right response and recording a failure would be wrong:
//
//   - ctx was cancelled (the caller is shutting down), or
//   - the provider reported a permanent error (bad key, invalid request),
//     which would fail every other conversation the same way.
//
// Everything else, including a timeout of this single call, is an Outcome.
func (j *Judge) Evaluate(ctx context.Context, c conversation.Conversation) (evaluation.Evaluation, error) {
	ev := evaluation.Evaluation{
		ID:             j.Key(c.ID),
		ConversationID: c.ID,
		Channel:        c.Channel,
		Topic:          c.Topic,
		ConversationAt: c.StartedAt,
		Judge:          j.identity,
	}

	callCtx, cancel := context.WithTimeout(ctx, j.opts.CallTimeout)
	defer cancel()
	start := j.opts.Now()
	resp, err := j.provider.Complete(callCtx, llm.Request{
		System:    j.system,
		Prompt:    UserPrompt(c),
		Schema:    j.schema,
		MaxTokens: j.opts.MaxTokens,
	})
	ev.LatencyMS = j.opts.Now().Sub(start).Milliseconds()
	ev.EvaluatedAt = j.opts.Now().UTC()

	if err != nil {
		if ctx.Err() != nil {
			return ev, ctx.Err()
		}
		if errors.Is(err, llm.ErrPermanent) {
			return ev, err
		}
		ev.Outcome = evaluation.OutcomeProviderError
		// Only this call's own deadline is reported as its timeout. A
		// provider can also give up earlier, for example when every HTTP
		// attempt timed out, and then its error says so.
		if callCtx.Err() != nil {
			ev.OutcomeDetail = fmt.Sprintf("timeout after %s", j.opts.CallTimeout)
		} else {
			ev.OutcomeDetail = truncate(err.Error(), 500)
		}
		return ev, nil
	}
	ev.Usage = resp.Usage
	ev.RawResponse = truncate(resp.Text, maxRawResponse)

	switch resp.StopReason {
	case llm.StopRefused:
		ev.Outcome = evaluation.OutcomeRefused
		ev.OutcomeDetail = resp.Detail
		return ev, nil
	case llm.StopTruncated:
		ev.Outcome = evaluation.OutcomeTruncated
		ev.OutcomeDetail = resp.Detail
		return ev, nil
	}

	findings, note, err := parseResponse(resp.Text, j.rubric)
	if err != nil {
		ev.Outcome = evaluation.OutcomeInvalidResponse
		ev.OutcomeDetail = truncate(err.Error(), 500)
		return ev, nil
	}
	for i, f := range findings {
		crit, _ := j.rubric.Criterion(f.CriterionID)
		findings[i] = verifyEvidence(f, crit, c)
	}
	ev.Outcome = evaluation.OutcomeScored
	ev.Findings = findings
	ev.CoachingNote = note
	return ev, nil
}
