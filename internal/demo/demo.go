// Package demo assembles the dashboard from the published dataset and
// results that are embedded in the binary.
package demo

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	supportqa "github.com/nikolaiht/support-qa"
	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
	"github.com/nikolaiht/support-qa/internal/web"
)

// What the published data is, in the words the pages show.
const (
	about           = "These conversations are synthetic: written, with the help of a language model, for a fictional food and grocery delivery service."
	referenceSource = "the verdicts each conversation was written to have"
)

// Handler returns the dashboard over the published conversations, the
// judge's evaluations of them and the reference verdicts. It makes no model
// calls and needs no database.
func Handler(log *slog.Logger) (http.Handler, error) {
	conversations, err := read(supportqa.Conversations, conversation.ReadJSONL)
	if err != nil {
		return nil, err
	}
	evaluations, err := read(supportqa.Evaluations, evaluation.ReadJSONL)
	if err != nil {
		return nil, err
	}
	f, err := supportqa.Published.Open(supportqa.Reference)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reference, err := calibration.ReadLabels(f, rubric.Current)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", supportqa.Reference, err)
	}

	ctx := context.Background()
	st := store.NewMemory()
	for _, ev := range evaluations {
		if _, err := st.Save(ctx, ev); err != nil {
			return nil, err
		}
	}
	judges, err := st.Judges(ctx, store.Filter{})
	if err != nil {
		return nil, err
	}
	if len(judges) != 1 {
		return nil, fmt.Errorf("%s holds evaluations from %d judges, want one", supportqa.Evaluations, len(judges))
	}
	return (&web.Server{
		Store: st, Rubric: rubric.Current, Judge: judges[0].Judge,
		Conversations: conversations, Reference: reference, ReferenceSource: referenceSource,
		About: about, Logger: log,
	}).Handler(), nil
}

// read decodes one of the published files.
func read[T any](path string, decode func(r io.Reader) ([]T, error)) ([]T, error) {
	f, err := supportqa.Published.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, err := decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}
