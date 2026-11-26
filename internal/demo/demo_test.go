package demo

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	res := rec.Result()
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func TestHandlerServesThePublishedResults(t *testing.T) {
	h, err := Handler(slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path     string
		contains []string
	}{
		{"/", []string{"What an AI judge found in 40 support conversations", "40 of 40 conversations were scored", `href="/conversations/conv-040"`, "synthetic"}},
		// conv-001: a correct refund, but only a generic apology.
		{"/conversations/conv-001", []string{
			`<mark class="fail"`, ">Sorry for the inconvenience. </mark>",
			"The agent passed 4 of 5 questions that applied.",
			"I&#39;ve refunded the €2.99 delivery fee to your original payment method.",
		}},
		{"/trust", []string{"The judge agreed with the reference on 195 of 200 verdicts", "37 of 40", "0.93", `href="/conversations/conv-021"`, "synthetic"}},
	}
	for _, tt := range tests {
		status, body := get(t, h, tt.path)
		if status != http.StatusOK {
			t.Fatalf("GET %s: status %d", tt.path, status)
		}
		for _, want := range tt.contains {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s: body does not contain %q", tt.path, want)
			}
		}
	}
}

// Every published conversation has a page, and on every page the judge's
// evidence is marked in the transcript and no verdict is thrown out.
func TestEveryPublishedConversationHasItsEvidenceMarked(t *testing.T) {
	h, err := Handler(slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 40; i++ {
		path := fmt.Sprintf("/conversations/conv-%03d", i)
		status, body := get(t, h, path)
		if status != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, status)
		}
		if !strings.Contains(body, "<mark class=") || strings.Contains(body, "Thrown out") {
			t.Errorf("GET %s: evidence is not marked, or a verdict was thrown out", path)
		}
	}
}
