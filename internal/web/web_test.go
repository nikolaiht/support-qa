package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/insights"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
)

var testJudge = evaluation.Judge{RubricID: rubric.V1.ID(), PromptID: "p1-x", Model: "m", Settings: "s"}

func turn(s conversation.Speaker, text string) conversation.Turn {
	return conversation.Turn{Speaker: s, Text: text}
}

// testConversations: c1 has markup-like text and a typographic apostrophe,
// c2 is a clean phone call, c3 was judged but not scored, c4 was never judged.
var testConversations = []conversation.Conversation{
	{
		ID: "c1", Channel: conversation.ChannelChat, Topic: "late_delivery", StartedAt: time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC),
		Turns: []conversation.Turn{
			turn(conversation.SpeakerCustomer, "My order is 45 minutes late & the fries are <b>cold</b>."),
			turn(conversation.SpeakerAgent, "Sorry for the inconvenience. Can you give me the order number please?"),
			turn(conversation.SpeakerCustomer, "A-48213"),
			turn(conversation.SpeakerAgent, "Thanks, I can see order A-48213. I’ve refunded the delivery fee."),
		},
	},
	{
		ID: "c2", Channel: conversation.ChannelPhone, Topic: "missing_items", StartedAt: time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC),
		Turns: []conversation.Turn{
			turn(conversation.SpeakerAgent, "hi this is sanna how can i help"),
			turn(conversation.SpeakerCustomer, "two items missing"),
			turn(conversation.SpeakerAgent, "i am so sorry the milk and bread were missing i have refunded both"),
		},
	},
	{
		ID: "c3", Channel: conversation.ChannelChat, Topic: "wrong_order", StartedAt: time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC),
		Turns: []conversation.Turn{turn(conversation.SpeakerCustomer, "wrong pizza"), turn(conversation.SpeakerAgent, "Let me look.")},
	},
	{
		ID: "c4", Channel: conversation.ChannelChat, Topic: "wrong_order", StartedAt: time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC),
		Turns: []conversation.Turn{turn(conversation.SpeakerCustomer, "hello?")},
	},
}

func finding(id string, v rubric.Verdict, rationale string, evidence ...evaluation.Evidence) evaluation.Finding {
	return evaluation.Finding{CriterionID: id, Verdict: v, Rationale: rationale, Evidence: evidence, Status: evaluation.FindingAccepted}
}

func ev(turn int, q string) evaluation.Evidence { return evaluation.Evidence{Turn: turn, Quote: q} }

func testEvaluations() []evaluation.Evaluation {
	base := func(c conversation.Conversation) evaluation.Evaluation {
		return evaluation.Evaluation{
			ID: evaluation.Key(c.ID, testJudge), ConversationID: c.ID, Channel: c.Channel, Topic: c.Topic,
			ConversationAt: c.StartedAt, Judge: testJudge, Outcome: evaluation.OutcomeScored,
		}
	}
	c1 := base(testConversations[0])
	discarded := finding("tone", rubric.Pass, "Stayed friendly.", ev(1, "happy to help"))
	discarded.Status, discarded.DiscardReason = evaluation.FindingDiscarded, evaluation.DiscardQuoteNotFound
	resolution := finding("resolution", rubric.Pass, "The fee was refunded in the chat.", ev(3, "I've refunded the delivery fee."))
	resolution.IgnoredEvidence = []evaluation.Evidence{ev(2, "A-48213")}
	c1.Findings = []evaluation.Finding{
		finding("order_verification", rubric.Pass, "Asked for and confirmed the order.", ev(3, "I can see order A-48213."), ev(1, "Can you give me the order number please?")),
		finding("empathy", rubric.Fail, "Only a generic apology.", ev(1, "Sorry for the inconvenience. Can you give me the order number please?")),
		finding("refund_policy", rubric.Pass, "Fee refund matches the policy.", ev(3, "I've refunded the delivery fee.")),
		resolution,
		discarded,
	}
	c1.CoachingNote = "Name the customer's <actual> problem."

	c2 := base(testConversations[1])
	c2.Findings = []evaluation.Finding{
		finding("order_verification", rubric.NotApplicable, "No order was changed."),
		finding("empathy", rubric.Pass, "Names the missing items.", ev(2, "i am so sorry the milk and bread were missing")),
		finding("refund_policy", rubric.Pass, "Both items refunded.", ev(2, "i have refunded both")),
		finding("resolution", rubric.Pass, "Refund done.", ev(2, "i have refunded both")),
		finding("tone", rubric.Pass, "Friendly.", ev(0, "how can i help")),
	}
	c2.CoachingNote = "Keep naming what went missing."

	c3 := base(testConversations[2])
	c3.Outcome, c3.OutcomeDetail = evaluation.OutcomeInvalidResponse, "invalid judge response: missing criterion tone"
	return []evaluation.Evaluation{c1, c2, c3}
}

// testReference agrees with the judge except on order verification in c2.
func testReference() []calibration.Label {
	all := func(v rubric.Verdict) map[string]rubric.Verdict {
		m := map[string]rubric.Verdict{}
		for _, c := range rubric.V1.Criteria {
			m[c.ID] = v
		}
		return m
	}
	c1 := all(rubric.Pass)
	c1["empathy"] = rubric.Fail
	return []calibration.Label{
		{ConversationID: "c1", RubricVersion: "v1", Labeler: "design-intent", Verdicts: c1},
		{ConversationID: "c2", RubricVersion: "v1", Labeler: "design-intent", Verdicts: all(rubric.Pass), Note: "Clean call."},
	}
}

func testServer(t *testing.T, reference []calibration.Label) http.Handler {
	t.Helper()
	st := store.NewMemory()
	for _, e := range testEvaluations() {
		if _, err := st.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	return (&Server{
		Store: st, Rubric: rubric.V1, Judge: testJudge, Conversations: testConversations,
		Reference: reference, ReferenceSource: "intended verdicts from the dataset design",
		Logger: slog.New(slog.DiscardHandler),
	}).Handler()
}

func get(t *testing.T, h http.Handler, path string) (int, http.Header, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	res := rec.Result()
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(body)
}

func TestPages(t *testing.T) {
	h := testServer(t, testReference())
	tests := []struct {
		name     string
		path     string
		status   int
		contains []string
		excludes []string
	}{
		{
			name: "overview", path: "/", status: 200,
			contains: []string{
				`href="/conversations/c1"`, `href="/trust"`, `href="/static/style.css"`,
				"Empathy", "Refund policy",
				"1 of 2", // empathy: one pass, one fail
				"<mark",  // the worked example quotes the conversation
				// Its evidence links lead into the conversation, not to
				// anchors that the overview does not have.
				`href="/conversations/c1#turn-1"`,
				"Name the customer&#39;s &lt;actual&gt; problem.",
				"1 could not be scored",
			},
			excludes: []string{"<actual>"},
		},
		{
			name: "conversation: quotes are marked in the transcript", path: "/conversations/c1", status: 200,
			contains: []string{
				`id="turn-3"`, `<span class="n">3</span>`,
				`href="#turn-3"`,
				// Turn 1: the empathy quote covers the whole turn, and the
				// order question inside it is evidence for another verdict.
				`<mark class="fail"`, `>Sorry for the inconvenience. </mark>`,
				`<mark class="mixed"`, `>Can you give me the order number please?</mark>`,
				// Turn 3: the quote has a plain apostrophe, the turn a typographic one.
				`>I’ve refunded the delivery fee.</mark>`,
				"Only a generic apology.",
				// Text from the conversation is never markup.
				"&lt;b&gt;cold&lt;/b&gt;",
				// A verdict whose quote is not in the turn is shown as thrown out.
				"Thrown out", "happy to help",
				// A quote too short to prove anything is listed, not marked.
				"A-48213",
			},
			excludes: []string{"<b>cold</b>", `>happy to help</mark>`, `>A-48213</mark>`},
		},
		{
			name: "conversation: reference verdict shown where it differs", path: "/conversations/c2", status: 200,
			contains: []string{"Did not apply", "The reference says: passed"},
		},
		{name: "conversation that could not be scored", path: "/conversations/c3", status: 200, contains: []string{"could not be scored", "missing criterion tone", "Let me look."}},
		{name: "conversation that was never judged", path: "/conversations/c4", status: 200, contains: []string{"has not been judged", "hello?"}},
		{name: "unknown conversation", path: "/conversations/nope", status: 404},
		{
			name: "trust", path: "/trust", status: 200,
			contains: []string{
				"8 of 9", // c1 tone was thrown out, c2 order verification differs
				"<svg", `href="/conversations/c2"`,
				"intended verdicts from the dataset design",
				"No order was changed.", // the judge's rationale for the disagreement
			},
		},
		{name: "json", path: "/api/insights", status: 200, contains: []string{`"evaluations": 3`, `"tone"`}},
		{name: "health", path: "/healthz", status: 200, contains: []string{"ok"}},
		{name: "unknown path", path: "/nope", status: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, _, body := get(t, h, tt.path)
			if status != tt.status {
				t.Fatalf("status = %d, want %d\n%s", status, tt.status, body)
			}
			for _, want := range tt.contains {
				if !strings.Contains(body, want) {
					t.Errorf("body does not contain %q", want)
				}
			}
			for _, not := range tt.excludes {
				if strings.Contains(body, not) {
					t.Errorf("body contains %q", not)
				}
			}
			if t.Failed() {
				t.Logf("body:\n%s", body)
			}
		})
	}
}

func TestFindingListsEachTurnOnce(t *testing.T) {
	s := &Server{Rubric: rubric.V1}
	crit, _ := rubric.V1.Criterion("refund_policy")
	f := finding("refund_policy", rubric.Pass, "x", ev(5, "refunded the fee"), ev(3, "I can see the order"), ev(5, "in 3-5 business days"))
	if got := s.finding(crit, f, nil, "").Turns; len(got) != 2 || got[0] != 5 || got[1] != 3 {
		t.Fatalf("Turns = %v, want [5 3]: each turn once, in the order first quoted", got)
	}
}

func TestTrustPageSaysWhenVerdictsWereThrownOut(t *testing.T) {
	// c1's tone verdict was thrown out.
	_, _, body := get(t, testServer(t, testReference()), "/trust")
	if !strings.Contains(body, "1 verdict was thrown out") {
		t.Fatalf("trust page does not say that a verdict was thrown out:\n%s", body)
	}
}

func TestTrustPageWithoutReferenceLabels(t *testing.T) {
	status, _, body := get(t, testServer(t, nil), "/trust")
	if status != 200 || !strings.Contains(body, "No reference labels") || strings.Contains(body, "<svg") {
		t.Fatalf("status %d, body:\n%s", status, body)
	}
}

func TestStylesheetIsServed(t *testing.T) {
	status, header, body := get(t, testServer(t, nil), "/static/style.css")
	if status != 200 || !strings.HasPrefix(header.Get("Content-Type"), "text/css") || !strings.Contains(body, "mark") {
		t.Fatalf("status %d, content type %q", status, header.Get("Content-Type"))
	}
}

type failingReader struct{}

func (failingReader) List(context.Context, store.Filter) ([]evaluation.Evaluation, error) {
	return nil, errors.New("connection reset by peer")
}

func (failingReader) Get(context.Context, string) (evaluation.Evaluation, bool, error) {
	return evaluation.Evaluation{}, false, errors.New("connection reset by peer")
}

func TestStoreFailureIsAServerError(t *testing.T) {
	var logs strings.Builder
	h := (&Server{
		Store: failingReader{}, Rubric: rubric.V1, Conversations: testConversations, Reference: testReference(),
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}).Handler()
	for _, path := range []string{"/", "/conversations/c1", "/trust", "/api/insights"} {
		status, _, body := get(t, h, path)
		if status != http.StatusInternalServerError {
			t.Fatalf("GET %s: status %d, want 500", path, status)
		}
		// The cause is logged, not shown to the visitor.
		if strings.Contains(body, "connection reset") {
			t.Fatalf("GET %s leaks the store error: %s", path, body)
		}
	}
	if !strings.Contains(logs.String(), "connection reset by peer") {
		t.Fatalf("store error was not logged: %s", logs.String())
	}
}

func TestSparklineLeavesGapsWhereNothingApplied(t *testing.T) {
	week := func(pass, fail int) insights.Week {
		return insights.Week{Criteria: map[string]insights.Tally{"empathy": {Pass: pass, Fail: fail}}}
	}
	// Week 2 has no applicable verdict: two line segments, three points.
	svg := string(sparkline([]insights.Week{week(1, 1), week(0, 0), week(3, 1), week(1, 0)}, "empathy"))
	if got := strings.Count(svg, "<circle"); got != 3 {
		t.Fatalf("%d points, want 3: %s", got, svg)
	}
	if got := strings.Count(svg, " M") + strings.Count(svg, `d="M`); got != 2 {
		t.Fatalf("%d line segments, want 2 (a gap, not a fake zero): %s", got, svg)
	}
	if sparkline(nil, "empathy") != "" {
		t.Fatal("no weeks should render nothing")
	}
}
