// Package pipeline runs a judge over many conversations with a bounded
// worker pool, stores every result, and shuts down cleanly: on cancellation
// it stops handing out work, gives in-flight calls a grace period to finish
// and be saved, and reports what was left for the next run.
package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
)

// Evaluator judges one conversation. See judge.Judge.
type Evaluator interface {
	Evaluate(ctx context.Context, c conversation.Conversation) (evaluation.Evaluation, error)
	Key(conversationID string) string
}

// Store is what the pipeline needs from persistence.
type Store interface {
	Save(ctx context.Context, ev evaluation.Evaluation) error
	Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error)
}

// Config tunes a run.
type Config struct {
	// Concurrency is the number of simultaneous model calls.
	Concurrency int
	// ShutdownGrace is how long in-flight calls may continue after the run
	// is cancelled.
	ShutdownGrace time.Duration
	// Force re-judges conversations that already have a scored evaluation.
	Force  bool
	Logger *slog.Logger
}

// Summary describes a finished or interrupted run.
type Summary struct {
	Total       int
	Skipped     int
	ByOutcome   map[evaluation.Outcome]int
	SaveErrors  int
	Interrupted int
	Duration    time.Duration
}

// Done is the number of conversations judged and saved in this run.
func (s Summary) Done() int {
	n := 0
	for _, v := range s.ByOutcome {
		n += v
	}
	return n - s.SaveErrors
}

type result struct {
	conv conversation.Conversation
	ev   evaluation.Evaluation
	err  error
}

// Run judges convs. It returns ctx.Err() if the run was interrupted; the
// summary is valid either way. Already scored conversations are skipped
// unless cfg.Force is set, so an interrupted run resumes where it stopped.
func Run(ctx context.Context, cfg Config, convs []conversation.Conversation, e Evaluator, st Store) (Summary, error) {
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	log := cfg.Logger
	start := time.Now()
	sum := Summary{Total: len(convs), ByOutcome: map[evaluation.Outcome]int{}}

	todo, err := pending(ctx, cfg, convs, e, st)
	if err != nil {
		return sum, err
	}
	sum.Skipped = len(convs) - len(todo)

	// workCtx outlives ctx by the grace period, so in-flight calls can
	// finish and be saved after a shutdown signal.
	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelWork()
	runDone := make(chan struct{})
	defer close(runDone)
	go func() {
		select {
		case <-ctx.Done():
			log.Warn("shutdown requested, finishing in-flight calls", "grace", cfg.ShutdownGrace)
			select {
			case <-time.After(cfg.ShutdownGrace):
				cancelWork()
			case <-runDone:
			}
		case <-runDone:
		}
	}()

	jobs := make(chan conversation.Conversation)
	results := make(chan result)

	go func() {
		defer close(jobs)
		for _, c := range todo {
			select {
			case jobs <- c:
			case <-ctx.Done():
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Go(func() {
			for c := range jobs {
				ev, err := e.Evaluate(workCtx, c)
				results <- result{conv: c, ev: ev, err: err}
			}
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	processed := 0
	for r := range results {
		if r.err != nil {
			log.Warn("judgement interrupted", "conversation", r.conv.ID, "err", r.err)
			continue
		}
		processed++
		sum.ByOutcome[r.ev.Outcome]++
		attrs := []any{
			"conversation", r.conv.ID, "outcome", r.ev.Outcome,
			"latency_ms", r.ev.LatencyMS,
			"input_tokens", r.ev.Usage.InputTokens, "output_tokens", r.ev.Usage.OutputTokens,
			"cache_read_tokens", r.ev.Usage.CacheReadTokens, "cache_write_tokens", r.ev.Usage.CacheWriteTokens,
		}
		if s, ok := r.ev.Score(); ok {
			attrs = append(attrs, "score", fmt.Sprintf("%.2f", s))
		}
		if r.ev.OutcomeDetail != "" {
			attrs = append(attrs, "detail", r.ev.OutcomeDetail)
		}
		if err := st.Save(workCtx, r.ev); err != nil {
			sum.SaveErrors++
			log.Error("save evaluation", append(attrs, "err", err)...)
			continue
		}
		if r.ev.Outcome == evaluation.OutcomeScored {
			log.Info("judged", attrs...)
		} else {
			log.Warn("judged without score", attrs...)
		}
	}

	sum.Interrupted = len(todo) - processed
	sum.Duration = time.Since(start)
	if ctx.Err() != nil {
		return sum, ctx.Err()
	}
	if sum.SaveErrors > 0 {
		return sum, fmt.Errorf("%d evaluations could not be saved", sum.SaveErrors)
	}
	return sum, nil
}

func pending(ctx context.Context, cfg Config, convs []conversation.Conversation, e Evaluator, st Store) ([]conversation.Conversation, error) {
	if cfg.Force {
		return convs, nil
	}
	todo := make([]conversation.Conversation, 0, len(convs))
	for _, c := range convs {
		prev, ok, err := st.Get(ctx, e.Key(c.ID))
		if err != nil {
			return nil, fmt.Errorf("check existing evaluation for %s: %w", c.ID, err)
		}
		// Only a scored result is final; failed outcomes are retried.
		if ok && prev.Outcome == evaluation.OutcomeScored {
			continue
		}
		todo = append(todo, c)
	}
	return todo, nil
}
