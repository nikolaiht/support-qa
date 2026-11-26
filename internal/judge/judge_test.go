package judge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

var testConv = conversation.Conversation{
	ID:        "conv-test",
	Channel:   conversation.ChannelChat,
	Topic:     "late_delivery",
	StartedAt: time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC),
	Turns: []conversation.Turn{
		{Speaker: conversation.SpeakerCustomer, Text: "My groceries arrived an hour late and the ice cream had melted."},
		{Speaker: conversation.SpeakerAgent, Text: "I’m so sorry your ice cream melted after   such a long wait."},
		{Speaker: conversation.SpeakerCustomer, Text: "It was order A-48213."},
		{Speaker: conversation.SpeakerAgent, Text: "Thanks, I can see order A-48213. I've refunded the delivery fee and added a 5 EUR voucher."},
	},
}

type finding struct {
	Verdict   string           `json:"verdict"`
	Rationale string           `json:"rationale"`
	Evidence  []map[string]any `json:"evidence"`
}

func ev(turn int, quote string) []map[string]any {
	return []map[string]any{{"turn": turn, "quote": quote}}
}

// validFindings is a fully valid answer for testConv; tests mutate copies.
func validFindings() map[string]finding {
	return map[string]finding{
		"order_verification": {"pass", "Confirms the order.", ev(3, "I can see order A-48213.")},
		"empathy":            {"pass", "Refers to the melted ice cream.", ev(1, "I'm so sorry your ice cream melted after such a long wait.")},
		"refund_policy":      {"pass", "Over 60 minutes late.", ev(3, "refunded the delivery fee and added a 5 EUR voucher")},
		"resolution":         {"pass", "Compensation applied.", ev(3, "I've refunded the delivery fee")},
		"tone":               {"pass", "Courteous.", ev(3, "Thanks, I can see order")},
	}
}

func answer(t *testing.T, findings map[string]finding) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"criteria": findings, "coaching_note": "Keep naming the customer's actual problem."})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func with(mut func(map[string]finding)) map[string]finding {
	f := validFindings()
	mut(f)
	return f
}

func TestEvaluate(t *testing.T) {
	tests := []struct {
		name        string
		resp        func(t *testing.T) (llm.Response, error)
		wantOutcome evaluation.Outcome
		wantDetail  string
		// wantDiscarded maps criterion id to discard reason ("" = accepted).
		wantDiscarded map[string]string
		wantScore     float64
		// check holds assertions that only one case needs.
		check func(t *testing.T, got evaluation.Evaluation)
	}{
		{
			name: "valid answer is scored",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, validFindings()), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"empathy": "", "tone": ""},
			wantScore:     1,
		},
		{
			name: "paraphrased quote is discarded, not scored",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["empathy"] = finding{"fail", "Generic.", ev(1, "sorry for the inconvenience")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"empathy": evaluation.DiscardQuoteNotFound},
			wantScore:     1, // the discarded fail does not count
		},
		{
			name: "quote from the customer where agent words are required",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"fail", "x", ev(0, "arrived an hour late")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardWrongSpeaker},
		},
		{
			name: "resolution may quote anyone",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["resolution"] = finding{"pass", "x", ev(2, "It was order A-48213.")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"resolution": ""},
		},
		{
			name: "turn out of range",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(9, "Thanks, I can see order")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardTurnOutOfRange},
		},
		{
			name: "pass without evidence",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", []map[string]any{}}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardNoEvidence},
		},
		{
			name: "one-word quote",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(3, "Thanks,")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardQuoteTooShort},
		},
		{
			name: "short verbatim quote next to a strong one is ignored, not fatal",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["resolution"] = finding{"pass", "x", []map[string]any{
						{"turn": 3, "quote": "I've refunded the delivery fee"},
						{"turn": 2, "quote": "A-48213."},
					}}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"resolution": ""},
			check: func(t *testing.T, got evaluation.Evaluation) {
				f, _ := got.Finding("resolution")
				if len(f.Evidence) != 1 || len(f.IgnoredEvidence) != 1 || f.IgnoredEvidence[0].Quote != "A-48213." {
					t.Fatalf("evidence not split into strong and ignored: %+v", f)
				}
			},
		},
		{
			name: "short quote that is not verbatim still discards",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["resolution"] = finding{"pass", "x", []map[string]any{
						{"turn": 3, "quote": "I've refunded the delivery fee"},
						{"turn": 2, "quote": "nope"},
					}}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"resolution": evaluation.DiscardQuoteNotFound},
		},
		{
			name: "not_applicable needs no evidence",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["order_verification"] = finding{"not_applicable", "x", []map[string]any{}}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"order_verification": ""},
		},
		{
			name: "malformed json",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: `{"criteria": {`, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "malformed json",
		},
		{
			name: "prose instead of json",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: "The agent did well.", StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "malformed json",
		},
		{
			name: "missing criterion",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) { delete(f, "tone") })), StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "missing criterion tone",
		},
		{
			name: "unknown criterion",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) { f["speed"] = finding{"pass", "x", nil} })), StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "unknown criteria: speed",
		},
		{
			name: "invalid verdict",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) { f["tone"] = finding{"mostly", "x", ev(3, "Thanks, I can see order")} })), StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: `tone: invalid verdict "mostly"`,
		},
		{
			name: "not_applicable where the rubric forbids it",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) { f["resolution"] = finding{"not_applicable", "x", nil} })), StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "resolution: not_applicable is not allowed",
		},
		{
			name: "empty rationale",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) { f["tone"] = finding{"pass", "  ", ev(3, "Thanks, I can see order")} })), StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "tone: missing rationale",
		},
		{
			name: "refusal",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{StopReason: llm.StopRefused, Detail: "general_harms"}, nil
			},
			wantOutcome: evaluation.OutcomeRefused, wantDetail: "general_harms",
		},
		{
			name: "truncated",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: `{"criteria":`, StopReason: llm.StopTruncated, Detail: "max_tokens"}, nil
			},
			wantOutcome: evaluation.OutcomeTruncated, wantDetail: "max_tokens",
		},
		{
			name: "transient provider error is an outcome",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{}, errors.New("claude api 529 (request req_1): overloaded")
			},
			wantOutcome: evaluation.OutcomeProviderError, wantDetail: "claude api 529",
		},
		{
			name: "quote that starts inside a word",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(3, "hanks, I can see order")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardQuoteNotFound},
		},
		{
			name: "quote that ends inside a word",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(3, "added a 5 EUR vouch")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardQuoteNotFound},
		},
		{
			name: "empty quote",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(3, "  ")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardQuoteNotFound},
		},
		{
			name: "negative turn",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, with(func(f map[string]finding) {
					f["tone"] = finding{"pass", "x", ev(-1, "Thanks, I can see order")}
				})), StopReason: llm.StopComplete}, nil
			},
			wantOutcome:   evaluation.OutcomeScored,
			wantDiscarded: map[string]string{"tone": evaluation.DiscardTurnOutOfRange},
		},
		{
			name: "trailing brace after the object",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, validFindings()) + "}", StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "malformed json",
		},
		{
			name: "second object after the answer",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: answer(t, validFindings()) + ` {"criteria":{}}`, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "trailing data",
		},
		{
			name: "criterion answered twice",
			resp: func(t *testing.T) (llm.Response, error) {
				// Keys marshal sorted, so the criteria object closes the
				// document: insert a second "tone" before its closing brace.
				valid := answer(t, validFindings())
				if !strings.HasSuffix(valid, "}}}") {
					t.Fatalf("unexpected answer shape: %s", valid)
				}
				text := valid[:len(valid)-2] + `,"tone":{"verdict":"fail","rationale":"x","evidence":[]}}}`
				return llm.Response{Text: text, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: `duplicate key "tone"`,
		},
		{
			// encoding/json would read "Verdict" as the verdict field and
			// keep the later of the two values.
			name: "field repeated in another case",
			resp: func(t *testing.T) (llm.Response, error) {
				text := strings.Replace(answer(t, validFindings()), `"tone":{"verdict":"pass"`, `"tone":{"verdict":"pass","Verdict":"fail"`, 1)
				return llm.Response{Text: text, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: `tone: unknown field "Verdict"`,
		},
		{
			name: "field outside the schema",
			resp: func(t *testing.T) (llm.Response, error) {
				text := strings.Replace(answer(t, validFindings()), `"tone":{`, `"tone":{"confidence":0.9,`, 1)
				return llm.Response{Text: text, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: `tone: unknown field "confidence"`,
		},
		{
			name: "evidence turn repeated",
			resp: func(t *testing.T) (llm.Response, error) {
				text := strings.Replace(answer(t, validFindings()), `{"quote":"Thanks, I can see order","turn":3}`, `{"quote":"Thanks, I can see order","turn":3,"turn":1}`, 1)
				return llm.Response{Text: text, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: `tone: evidence 0: duplicate key "turn"`,
		},
		{
			name: "verdict of the wrong type",
			resp: func(t *testing.T) (llm.Response, error) {
				text := strings.Replace(answer(t, validFindings()), `"tone":{"verdict":"pass"`, `"tone":{"verdict":1`, 1)
				return llm.Response{Text: text, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "tone: verdict:",
		},
		{
			name: "answer is not an object",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{Text: `["criteria"]`, StopReason: llm.StopComplete}, nil
			},
			wantOutcome: evaluation.OutcomeInvalidResponse, wantDetail: "not a json object",
		},
		{
			// The provider gave up before this call's own deadline, for
			// example because every HTTP attempt timed out.
			name: "provider deadline is not reported as the call timeout",
			resp: func(t *testing.T) (llm.Response, error) {
				return llm.Response{}, fmt.Errorf("claude api: %w", context.DeadlineExceeded)
			},
			wantOutcome: evaluation.OutcomeProviderError, wantDetail: "claude api: context deadline exceeded",
			check: func(t *testing.T, got evaluation.Evaluation) {
				if strings.Contains(got.OutcomeDetail, "timeout after") {
					t.Fatalf("detail %q blames the call timeout, which had not expired", got.OutcomeDetail)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
				if !strings.Contains(req.Prompt, "[3] AGENT: Thanks") {
					t.Errorf("prompt does not carry indexed transcript:\n%s", req.Prompt)
				}
				return tt.resp(t)
			}}
			got, err := New(p, rubric.V1, Options{}).Evaluate(context.Background(), testConv)
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}
			if got.Outcome != tt.wantOutcome {
				t.Fatalf("outcome = %s (%s), want %s", got.Outcome, got.OutcomeDetail, tt.wantOutcome)
			}
			if !strings.Contains(got.OutcomeDetail, tt.wantDetail) {
				t.Fatalf("detail = %q, want containing %q", got.OutcomeDetail, tt.wantDetail)
			}
			if tt.wantOutcome == evaluation.OutcomeInvalidResponse && got.RawResponse == "" {
				t.Fatal("raw response not kept for an invalid answer")
			}
			if tt.check != nil {
				tt.check(t, got)
			}
			if got.Outcome != evaluation.OutcomeScored {
				if len(got.Findings) != 0 {
					t.Fatalf("unscored evaluation carries findings")
				}
				if _, ok := got.Score(); ok {
					t.Fatalf("unscored evaluation has a score")
				}
				return
			}
			for id, reason := range tt.wantDiscarded {
				f, ok := got.Finding(id)
				if !ok {
					t.Fatalf("no finding for %s", id)
				}
				if f.DiscardReason != reason || (reason == "") != (f.Status == evaluation.FindingAccepted) {
					t.Fatalf("%s: status=%s reason=%q, want reason %q", id, f.Status, f.DiscardReason, reason)
				}
			}
			if tt.wantScore != 0 {
				if s, _ := got.Score(); s != tt.wantScore {
					t.Fatalf("score = %v, want %v", s, tt.wantScore)
				}
			}
			wantJudge := evaluation.Judge{RubricID: rubric.V1.ID(), PromptID: PromptID(rubric.V1), Model: "fake", Settings: "max_tokens=16000"}
			if got.Judge != wantJudge || got.ID != evaluation.Key("conv-test", wantJudge) {
				t.Fatalf("unexpected key %q", got.ID)
			}
		})
	}
}

func TestEvaluateTimeoutIsAnOutcome(t *testing.T) {
	p := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}}
	got, err := New(p, rubric.V1, Options{CallTimeout: 10 * time.Millisecond}).Evaluate(context.Background(), testConv)
	if err != nil {
		t.Fatalf("a per-call timeout must not be returned as an error: %v", err)
	}
	if got.Outcome != evaluation.OutcomeProviderError || !strings.Contains(got.OutcomeDetail, "timeout") {
		t.Fatalf("outcome = %s %q", got.Outcome, got.OutcomeDetail)
	}
}

func TestEvaluateParentCancelIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		cancel()
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}}
	_, err := New(p, rubric.V1, Options{}).Evaluate(ctx, testConv)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled so the caller retries instead of recording a failure", err)
	}
}

func TestStubProviderProducesValidAnswers(t *testing.T) {
	got, err := New(StubProvider{Rubric: rubric.V1}, rubric.V1, Options{}).Evaluate(context.Background(), testConv)
	if err != nil || got.Outcome != evaluation.OutcomeScored {
		t.Fatalf("stub: outcome %s %q err %v", got.Outcome, got.OutcomeDetail, err)
	}
	for _, f := range got.Findings {
		if f.Status != evaluation.FindingAccepted {
			t.Fatalf("stub finding %s discarded: %s", f.CriterionID, f.DiscardReason)
		}
	}
}

func TestEvaluatePermanentErrorIsAnError(t *testing.T) {
	p := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		return llm.Response{}, fmt.Errorf("%w: claude api 401", llm.ErrPermanent)
	}}
	_, err := New(p, rubric.V1, Options{}).Evaluate(context.Background(), testConv)
	if !errors.Is(err, llm.ErrPermanent) {
		t.Fatalf("err = %v, want ErrPermanent so the run stops instead of recording 40 failures", err)
	}
}

func TestPromptIDIsPinned(t *testing.T) {
	const pinned = "p1-37ab4c0a6e19"
	if got := PromptID(rubric.V1); got != pinned {
		t.Fatalf("PromptID(v1) = %s, pinned %s: bump PromptVersion when you change what the model receives", got, pinned)
	}
}

func TestPromptIDCoversRubricRenderingAndSchema(t *testing.T) {
	changed := rubric.V1
	changed.Criteria = append([]rubric.Criterion(nil), rubric.V1.Criteria...)
	changed.Criteria[0].NotApplicableWhen = "" // changes the rendered rubric and the schema enum
	if PromptID(changed) == PromptID(rubric.V1) {
		t.Fatal("PromptID did not change with the rendered prompt and schema")
	}
}

func TestSchemaMatchesRubric(t *testing.T) {
	s := ResponseSchema(rubric.V1)
	crit := s["properties"].(map[string]any)["criteria"].(map[string]any)
	if got, want := len(crit["required"].([]string)), len(rubric.V1.Criteria); got != want {
		t.Fatalf("schema requires %d criteria, rubric has %d", got, want)
	}
	tone := crit["properties"].(map[string]any)["tone"].(map[string]any)
	enum := tone["properties"].(map[string]any)["verdict"].(map[string]any)["enum"].([]string)
	if len(enum) != 2 {
		t.Fatalf("tone cannot be not_applicable, schema offers %v", enum)
	}
}
