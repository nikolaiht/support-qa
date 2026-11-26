// Package llm defines the narrow interface the judge needs from a language
// model provider. Keeping it this small lets tests use a scripted fake and
// lets the service swap providers without touching judging logic.
package llm

import (
	"context"
	"errors"
)

// StopReason says why the model stopped generating.
type StopReason string

const (
	StopComplete  StopReason = "complete"
	StopRefused   StopReason = "refused"
	StopTruncated StopReason = "truncated"
)

// Request is one structured completion.
type Request struct {
	System string
	Prompt string
	// Schema is a JSON Schema the response must follow. Providers that
	// support constrained decoding should enforce it; callers validate the
	// response regardless.
	Schema    map[string]any
	MaxTokens int64
}

// Usage is token accounting for one call.
type Usage struct {
	InputTokens     int64 `json:"input_tokens" bson:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens" bson:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens" bson:"cache_read_tokens"`
	// CacheWriteTokens were written to the prompt cache on this call.
	CacheWriteTokens int64 `json:"cache_write_tokens" bson:"cache_write_tokens"`
}

// Response is the model's raw answer.
type Response struct {
	Text       string
	StopReason StopReason
	// Detail carries provider specifics, such as a refusal category.
	Detail string
	Model  string
	Usage  Usage
}

// Provider completes structured requests.
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
	// Model names the model used, stored with every evaluation.
	Model() string
	// Settings describes provider parameters that change answers (such as
	// effort), stored with every evaluation. Empty when there are none.
	Settings() string
}

// ErrPermanent marks provider errors that retrying will not fix, such as an
// invalid request or a bad API key.
var ErrPermanent = errors.New("permanent provider error")
