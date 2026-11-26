package web

import (
	"reflect"
	"testing"

	"github.com/nikolaiht/support-qa/internal/rubric"
)

func TestMarkQuotes(t *testing.T) {
	empathy := use{Criterion: "Empathy", Verdict: rubric.Fail}
	order := use{Criterion: "Order verification", Verdict: rubric.Pass}
	tone := use{Criterion: "Tone", Verdict: rubric.Pass}
	const text = "Sorry for the inconvenience. Can you give me the order number please?"

	tests := []struct {
		name   string
		text   string
		quotes []quote
		want   []segment
	}{
		{name: "no quotes", text: text, want: []segment{{Text: text}}},
		{
			name: "one quote in the middle", text: "Thanks. I've refunded the fee. Bye.",
			quotes: []quote{{Text: "I've refunded the fee.", Use: tone}},
			want:   []segment{{Text: "Thanks. "}, {Text: "I've refunded the fee.", Uses: []use{tone}}, {Text: " Bye."}},
		},
		{
			name: "two quotes apart", text: "Hello there. Goodbye now.",
			quotes: []quote{{Text: "Goodbye now.", Use: tone}, {Text: "Hello there.", Use: order}},
			want:   []segment{{Text: "Hello there.", Uses: []use{order}}, {Text: " "}, {Text: "Goodbye now.", Uses: []use{tone}}},
		},
		{
			// conv-001, turn 1: the empathy quote contains the order quote.
			name: "one quote inside another", text: text,
			quotes: []quote{{Text: text, Use: empathy}, {Text: "Can you give me the order number please?", Use: order}},
			want: []segment{
				{Text: "Sorry for the inconvenience. ", Uses: []use{empathy}},
				{Text: "Can you give me the order number please?", Uses: []use{empathy, order}},
			},
		},
		{
			name: "the same words quoted for two criteria", text: "I've refunded the fee.",
			quotes: []quote{{Text: "I've refunded the fee.", Use: order}, {Text: "I've refunded the fee.", Use: tone}},
			want:   []segment{{Text: "I've refunded the fee.", Uses: []use{order, tone}}},
		},
		{
			name: "a quote that is not in the turn marks nothing", text: "Let me check.",
			quotes: []quote{{Text: "sorry for the wait", Use: empathy}},
			want:   []segment{{Text: "Let me check."}},
		},
		{
			// The mark covers the turn as written, typographic characters included.
			name: "matched across typography", text: "I’m sorry   about that. Bye.",
			quotes: []quote{{Text: "I'm sorry about that.", Use: empathy}},
			want:   []segment{{Text: "I’m sorry   about that.", Uses: []use{empathy}}, {Text: " Bye."}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := markQuotes(tt.text, tt.quotes); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("markQuotes() =\n %+v\nwant\n %+v", got, tt.want)
			}
		})
	}
}

func TestSegmentKind(t *testing.T) {
	pass, fail := use{Verdict: rubric.Pass}, use{Verdict: rubric.Fail}
	tests := []struct {
		uses []use
		want string
	}{
		{nil, ""},
		{[]use{pass}, "pass"},
		{[]use{fail, fail}, "fail"},
		{[]use{pass, fail}, "mixed"},
		{[]use{{Verdict: rubric.NotApplicable}}, "neutral"},
	}
	for _, tt := range tests {
		if got := (segment{Uses: tt.uses}).Kind(); got != tt.want {
			t.Errorf("Kind(%v) = %q, want %q", tt.uses, got, tt.want)
		}
	}
}
