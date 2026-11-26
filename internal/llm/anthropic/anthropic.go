// Package anthropic implements llm.Provider with the Claude Messages API,
// using structured outputs so the response is constrained to the judge's
// JSON schema.
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/nikolaiht/support-qa/internal/llm"
)

// DefaultModel is the judge model. A judge is pinned to one model so that
// scores stay comparable; changing it is a calibration event, not a config
// tweak.
const DefaultModel = "claude-opus-5-5"

// Config configures the provider.
type Config struct {
	// Model defaults to DefaultModel.
	Model string
	// Effort is "low", "medium", "high", "xhigh" or "max". Empty uses the
	// model default.
	Effort string
	// MaxRetries is how many times the SDK retries a transient failure (408,
	// 409, 429, 5xx, a connection error or an attempt that timed out), with
	// backoff. Zero means a single attempt.
	MaxRetries int
	// RequestTimeout bounds each HTTP attempt. Zero keeps the SDK default.
	RequestTimeout time.Duration
	// Extra client options, e.g. option.WithAPIKey or option.WithBaseURL.
	Options []option.RequestOption
}

// Provider is a Claude-backed llm.Provider.
type Provider struct {
	client sdk.Client
	model  string
	effort sdk.OutputConfigEffort
}

// Efforts lists the accepted effort values; empty means the model default.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// New builds a provider. The API key is read from ANTHROPIC_API_KEY unless
// an option overrides it. It is not contacted until the first call.
func New(cfg Config) (*Provider, error) {
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.Effort != "" && !slices.Contains(Efforts, cfg.Effort) {
		return nil, fmt.Errorf("unknown effort %q (want one of %s)", cfg.Effort, strings.Join(Efforts, ", "))
	}
	opts := []option.RequestOption{option.WithMaxRetries(cfg.MaxRetries)}
	if cfg.RequestTimeout > 0 {
		opts = append(opts, option.WithRequestTimeout(cfg.RequestTimeout))
	}
	opts = append(opts, cfg.Options...)
	return &Provider{
		client: sdk.NewClient(opts...),
		model:  cfg.Model,
		effort: sdk.OutputConfigEffort(cfg.Effort),
	}, nil
}

// Model implements llm.Provider.
func (p *Provider) Model() string { return p.model }

// Settings implements llm.Provider.
func (p *Provider) Settings() string {
	if p.effort == "" {
		return "effort=default"
	}
	return "effort=" + string(p.effort)
}

// Complete implements llm.Provider.
func (p *Provider) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	params := sdk.MessageNewParams{
		Model:     p.model,
		MaxTokens: req.MaxTokens,
		System: []sdk.TextBlockParam{{
			Text: req.System,
			// The system prompt (rubric and policy) is identical for every
			// conversation in a run, so it is the cacheable prefix.
			CacheControl: sdk.NewCacheControlEphemeralParam(),
		}},
		Messages: []sdk.MessageParam{
			sdk.NewUserMessage(sdk.NewTextBlock(req.Prompt)),
		},
		OutputConfig: sdk.OutputConfigParam{
			Effort: p.effort,
			Format: sdk.JSONOutputFormatParam{Schema: req.Schema},
		},
	}

	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		return llm.Response{}, classify(err)
	}

	var text strings.Builder
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(sdk.TextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	resp := llm.Response{
		Text:  text.String(),
		Model: msg.Model,
		Usage: llm.Usage{
			InputTokens:      msg.Usage.InputTokens,
			OutputTokens:     msg.Usage.OutputTokens,
			CacheReadTokens:  msg.Usage.CacheReadInputTokens,
			CacheWriteTokens: msg.Usage.CacheCreationInputTokens,
		},
	}
	switch msg.StopReason {
	case sdk.StopReasonRefusal:
		resp.StopReason = llm.StopRefused
		resp.Detail = string(msg.StopDetails.Category)
	case sdk.StopReasonMaxTokens, sdk.StopReasonModelContextWindowExceeded:
		resp.StopReason = llm.StopTruncated
		resp.Detail = string(msg.StopReason)
	default:
		resp.StopReason = llm.StopComplete
	}
	return resp, nil
}

// classify marks errors that retrying cannot fix. The SDK has already
// retried transient failures by the time an error reaches us.
func classify(err error) error {
	var apiErr *sdk.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
			http.StatusNotFound, http.StatusUnprocessableEntity:
			return fmt.Errorf("%w: claude api %d (request %s): %w",
				llm.ErrPermanent, apiErr.StatusCode, apiErr.RequestID, err)
		}
		return fmt.Errorf("claude api %d (request %s): %w", apiErr.StatusCode, apiErr.RequestID, err)
	}
	return fmt.Errorf("claude api: %w", err)
}
