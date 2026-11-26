package judge

import "testing"

func TestLocate(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		quote string
		want  string // the located part of text; "" when not found
	}{
		{name: "plain", text: "Thanks, I can see order A-48213.", quote: "I can see order", want: "I can see order"},
		{name: "whole turn", text: "A-48213", quote: "A-48213", want: "A-48213"},
		{
			// The match covers the original characters, not the normalized ones.
			name: "typographic apostrophe and a run of spaces in the turn", text: "I’m so sorry your ice cream melted after   such a long wait.",
			quote: "I'm so sorry your ice cream melted after such a long wait.", want: "I’m so sorry your ice cream melted after   such a long wait.",
		},
		{name: "typographic dash in the quote", text: "window 18:00-18:20, delivered late", quote: "18:00–18:20", want: "18:00-18:20"},
		{name: "newline in the turn", text: "first line\nsecond line", quote: "line second", want: "line\nsecond"},
		{name: "leading whitespace in the turn", text: "  hello there  ", quote: "hello there", want: "hello there"},
		{name: "multibyte characters before the match", text: "Amélie here – I’ve refunded €2.99 today", quote: "refunded €2.99", want: "refunded €2.99"},
		{name: "second occurrence is the one at a word boundary", text: "unable to help, but able to help tomorrow", quote: "able to help", want: "able to help"},
		{name: "starts inside a word", text: "unable to offer a refund", quote: "able to offer a refund"},
		{name: "ends inside a word", text: "added a 5 EUR voucher", quote: "added a 5 EUR vouch"},
		{name: "not in the turn", text: "Let me check that.", quote: "sorry for the inconvenience"},
		{name: "empty quote", text: "Let me check that.", quote: "   "},
		{name: "different case", text: "Sorry for the inconvenience.", quote: "sorry for the inconvenience"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, ok := Locate(tt.text, tt.quote)
			if !ok {
				if tt.want != "" {
					t.Fatalf("Locate() did not find %q in %q", tt.quote, tt.text)
				}
				return
			}
			if got := tt.text[start:end]; got != tt.want {
				t.Fatalf("Locate() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The second occurrence must be reported at its own position, not the first.
func TestLocateReportsThePositionOfTheMatch(t *testing.T) {
	const text = "unable to help, but able to help tomorrow"
	start, _, ok := Locate(text, "able to help")
	if !ok || start != 20 {
		t.Fatalf("start = %d, ok = %v; want 20", start, ok)
	}
}
