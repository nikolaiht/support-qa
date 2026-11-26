package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/nikolaiht/support-qa/internal/llm"
)

func messageBody(stopReason, text string, extra map[string]any) map[string]any {
	body := map[string]any{
		"id":            "msg_test",
		"type":          "message",
		"role":          "assistant",
		"model":         DefaultModel,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"content":       []map[string]any{{"type": "text", "text": text}},
		"usage": map[string]any{
			"input_tokens":                1200,
			"output_tokens":               300,
			"cache_read_input_tokens":     1000,
			"cache_creation_input_tokens": 0,
		},
	}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func TestComplete(t *testing.T) {
	tests := []struct {
		name          string
		status        int
		body          map[string]any
		wantStop      llm.StopReason
		wantDetail    string
		wantText      string
		wantErr       bool
		wantPermanent bool
	}{
		{
			name:     "complete",
			status:   http.StatusOK,
			body:     messageBody("end_turn", `{"ok":true}`, nil),
			wantStop: llm.StopComplete,
			wantText: `{"ok":true}`,
		},
		{
			name:     "truncated",
			status:   http.StatusOK,
			body:     messageBody("max_tokens", `{"ok":`, nil),
			wantStop: llm.StopTruncated, wantDetail: "max_tokens", wantText: `{"ok":`,
		},
		{
			name:   "refused",
			status: http.StatusOK,
			body: messageBody("refusal", "", map[string]any{
				"stop_details": map[string]any{"type": "refusal", "category": "cyber", "explanation": "x"},
			}),
			wantStop: llm.StopRefused, wantDetail: "cyber",
		},
		{
			name:          "bad request is permanent",
			status:        http.StatusBadRequest,
			body:          map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": "bad"}},
			wantErr:       true,
			wantPermanent: true,
		},
		{
			name:    "server error is not permanent",
			status:  http.StatusInternalServerError,
			body:    map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": "boom"}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &got)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_ = json.NewEncoder(w).Encode(tt.body)
			}))
			defer srv.Close()

			p, err := New(Config{
				Effort:     "medium",
				MaxRetries: 0,
				Options:    []option.RequestOption{option.WithBaseURL(srv.URL), option.WithAPIKey("test-key")},
			})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := p.Complete(context.Background(), llm.Request{
				System:    "system prompt",
				Prompt:    "transcript",
				Schema:    map[string]any{"type": "object"},
				MaxTokens: 1000,
			})

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				if got := errors.Is(err, llm.ErrPermanent); got != tt.wantPermanent {
					t.Fatalf("errors.Is(err, ErrPermanent) = %v, want %v (err: %v)", got, tt.wantPermanent, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.StopReason != tt.wantStop || resp.Detail != tt.wantDetail || resp.Text != tt.wantText {
				t.Fatalf("got stop=%q detail=%q text=%q", resp.StopReason, resp.Detail, resp.Text)
			}
			if resp.Usage.InputTokens != 1200 || resp.Usage.CacheReadTokens != 1000 {
				t.Fatalf("usage not mapped: %+v", resp.Usage)
			}

			// The request must ask for structured output and cache the system prompt.
			oc, _ := got["output_config"].(map[string]any)
			format, _ := oc["format"].(map[string]any)
			if format["type"] != "json_schema" || format["schema"] == nil {
				t.Fatalf("output_config.format not sent as json_schema: %v", got["output_config"])
			}
			if oc["effort"] != "medium" {
				t.Fatalf("effort = %v, want medium", oc["effort"])
			}
			system, _ := got["system"].([]any)
			if len(system) != 1 || system[0].(map[string]any)["cache_control"] == nil {
				t.Fatalf("system prompt not marked cacheable: %v", got["system"])
			}
			if got["model"] != DefaultModel {
				t.Fatalf("model = %v", got["model"])
			}
		})
	}
}

func TestNewRejectsUnknownEffort(t *testing.T) {
	tests := []struct {
		effort       string
		wantErr      bool
		wantSettings string
	}{
		{"", false, "effort=default"},
		{"medium", false, "effort=medium"},
		{"max", false, "effort=max"},
		{"extreme", true, ""},
		{"Medium", true, ""},
	}
	for _, tt := range tests {
		p, err := New(Config{Effort: tt.effort})
		if (err != nil) != tt.wantErr {
			t.Fatalf("New(effort=%q) err = %v, wantErr %v", tt.effort, err, tt.wantErr)
		}
		if err == nil && p.Settings() != tt.wantSettings {
			t.Fatalf("Settings() = %q, want %q", p.Settings(), tt.wantSettings)
		}
	}
}
