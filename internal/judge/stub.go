package judge

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// StubProvider is an offline llm.Provider for trying the pipeline without an
// API key. It is not a judge: it passes every criterion that cannot be
// not_applicable, marks the rest not_applicable, and quotes the first agent
// turn. Its model name makes stub results impossible to mistake for real
// ones, and they never mix with them because the model is part of the key.
type StubProvider struct {
	Rubric rubric.Rubric
}

var agentTurn = regexp.MustCompile(`(?m)^\[(\d+)\] AGENT: (.+)$`)

// Model implements llm.Provider.
func (s StubProvider) Model() string { return "stub" }

// Settings implements llm.Provider.
func (s StubProvider) Settings() string { return "" }

// Complete implements llm.Provider.
func (s StubProvider) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	turn, quote := 0, ""
	if m := agentTurn.FindStringSubmatch(req.Prompt); m != nil {
		turn, _ = strconv.Atoi(m[1])
		words := strings.Fields(m[2])
		quote = strings.Join(words[:min(4, len(words))], " ")
	}
	criteria := map[string]any{}
	for _, c := range s.Rubric.Criteria {
		if c.AllowsNotApplicable() {
			criteria[c.ID] = map[string]any{"verdict": rubric.NotApplicable, "rationale": "Stub provider: no judgement made.", "evidence": []any{}}
			continue
		}
		criteria[c.ID] = map[string]any{
			"verdict":   rubric.Pass,
			"rationale": "Stub provider: no judgement made.",
			"evidence":  []any{map[string]any{"turn": turn, "quote": quote}},
		}
	}
	b, err := json.Marshal(map[string]any{"criteria": criteria, "coaching_note": "Stub provider: run with a real model for feedback."})
	if err != nil {
		return llm.Response{}, err
	}
	return llm.Response{Text: string(b), StopReason: llm.StopComplete, Model: "stub"}, nil
}
