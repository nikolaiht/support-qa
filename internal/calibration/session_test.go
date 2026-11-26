package calibration

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

func TestSession(t *testing.T) {
	convs := []conversation.Conversation{
		{ID: "a", Channel: "chat", Turns: []conversation.Turn{{Speaker: "customer", Text: "hi"}}, DesignNote: "SECRET DESIGN NOTE"},
		{ID: "b", Channel: "phone", Turns: []conversation.Turn{{Speaker: "agent", Text: "hello"}}},
	}
	// criteria order: order_verification, empathy, refund_policy, resolution, tone
	tests := []struct {
		name      string
		input     string
		done      map[string]bool
		wantSaved []string
		wantErr   error
		check     func(t *testing.T, saved []Label, out string)
	}{
		{
			name:      "labels both",
			input:     "p\nf\nn\np\np\ngood one\np\np\np\nf\np\n\n",
			wantSaved: []string{"a", "b"},
			check: func(t *testing.T, saved []Label, out string) {
				if saved[0].Verdicts["refund_policy"] != rubric.NotApplicable || saved[0].Note != "good one" {
					t.Fatalf("first label wrong: %+v", saved[0])
				}
				if saved[1].Verdicts["resolution"] != rubric.Fail {
					t.Fatalf("second label wrong: %+v", saved[1])
				}
				if strings.Contains(out, "SECRET") {
					t.Fatal("design note leaked to the labeler")
				}
			},
		},
		{
			name:      "n is refused where not applicable is impossible",
			input:     "p\np\np\nn\np\np\n\n",
			done:      map[string]bool{"b": true},
			wantSaved: []string{"a"},
			check: func(t *testing.T, saved []Label, out string) {
				if !strings.Contains(out, "always applies") || saved[0].Verdicts["resolution"] != rubric.Pass {
					t.Fatalf("n accepted for resolution: %+v", saved[0])
				}
			},
		},
		{
			name:      "guidance and garbage re-ask",
			input:     "?\nmaybe\np\np\np\np\np\n\n",
			done:      map[string]bool{"b": true},
			wantSaved: []string{"a"},
			check: func(t *testing.T, saved []Label, out string) {
				if !strings.Contains(out, "pass: The agent identifies") {
					t.Fatal("guidance not shown")
				}
			},
		},
		{name: "skip then label", input: "s\np\np\np\np\np\n\n", wantSaved: []string{"b"}},
		{name: "resume skips done", input: "p\np\np\np\np\n\n", done: map[string]bool{"a": true}, wantSaved: []string{"b"}},
		{name: "quit keeps earlier labels", input: "p\np\np\np\np\n\nq\n", wantSaved: []string{"a"}, wantErr: ErrQuit},
		{name: "end of input is quit", input: "p\np\n", wantSaved: nil, wantErr: ErrQuit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			var saved []Label
			s := Session{In: strings.NewReader(tt.input), Out: &out, Rubric: rubric.V1, Labeler: "nikolai",
				Now: func() time.Time { return time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC) }}
			n, err := s.Run(convs, tt.done, func(l Label) error {
				if err := l.Validate(rubric.V1); err != nil {
					t.Fatalf("session produced invalid label: %v", err)
				}
				saved = append(saved, l)
				return nil
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			var ids []string
			for _, l := range saved {
				ids = append(ids, l.ConversationID)
			}
			if strings.Join(ids, ",") != strings.Join(tt.wantSaved, ",") || n != len(tt.wantSaved) {
				t.Fatalf("saved %v (n=%d), want %v", ids, n, tt.wantSaved)
			}
			if tt.check != nil {
				tt.check(t, saved, out.String())
			}
		})
	}
}
