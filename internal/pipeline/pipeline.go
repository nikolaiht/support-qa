// Package pipeline runs a judge over many conversations with a bounded
// worker pool, stores every result, and shuts down cleanly: on cancellation
// it stops handing out work, gives in-flight calls a grace period to finish,
// saves every result that came back, and reports what was left for the next
// run.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/store"
)

// Evaluator judges one conversation. See judge.Judge for the error contract:
// an error means "retry later", never "record a failure".
type Evaluator interface {
	Evaluate(ctx context.Context, c conversation.Conversation) (evaluation.Evaluation, error)
	Identity() evaluation.Judge
}

// Store is what the pipeline needs from persistence. Save reports false
// when it kept a stored scored evaluation instead of an unscored result.
type Store interface {
	Save(ctx context.Context, ev evaluation.Evaluation) (saved bool, err error)
	List(ctx context.Context, f store.Filter) ([]evaluation.Evaluation, error)
}

// Config tunes a run.
type Config struct {
	// Concurrency is the number of simultaneous model calls.
	Concurrency int
	// ShutdownGrace is how long in-flight calls may continue after the run
	// is cancelled.
	ShutdownGrace time.Duration
	// SaveTimeout bounds each write. Saves run on their own deadline, so a
	// result that came back during shutdown is still stored.
	SaveTimeout time.Duration
	// Force re-judges conversations that already have a scored evaluation.
	// The store never replaces a scored evaluation with an unscored one, so
	// a forced run during an outage keeps what was there.
	Force  bool
	Logger *slog.Logger
}

// Summary describes a finished or interrupted run. Every conversation is
// accounted for: Total = Skipped + Saved + KeptPrevious + SaveErrors +
// Interrupted.
type Summary struct {
	Total     int
	Skipped   int
	ByOutcome map[evaluation.Outcome]int
	Saved     int
	// KeptPrevious counts unscored results that were not saved because the
	// store already held a scored evaluation of the same conversation.
	KeptPrevious int
	SaveErrors   int
	Interrupted  int
	Duration     time.Duration
}

type result struct {
	conv conversation.Conversation
	ev   evaluation.Evaluation
	err  error
}

// Run judges convs. It returns ctx.Err() if the run was interrupted, or the
// first permanent provider error, which stops the run because every other
// call would fail the same way. The summary is valid either way.
func Run(ctx context.Context, cfg Config, convs []conversation.Conversation, e Evaluator, st Store) (Summary, error) {
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	if cfg.SaveTimeout <= 0 {
		cfg.SaveTimeout = 10 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	log := cfg.Logger
	start := time.Now()
	sum := Summary{Total: len(convs), ByOutcome: map[evaluation.Outcome]int{}}

	if err := ctx.Err(); err != nil {
		sum.Interrupted = len(convs)
		return sum, err
	}
	todo, err := pending(ctx, cfg, convs, e, st)
	if err != nil {
		sum.Interrupted = len(convs)
		return sum, err
	}
	sum.Skipped = len(convs) - len(todo)

	// dispatchCtx stops new work: on shutdown, or on a permanent error.
	dispatchCtx, stopDispatch := context.WithCancel(ctx)
	defer stopDispatch()

	// workCtx outlives ctx by the grace period, so in-flight calls can
	// finish after a shutdown signal. It ignores stopDispatch: a permanent
	// error stops new calls but lets the ones in flight complete.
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
			// Check first: select picks randomly between ready cases, so a
			// waiting worker could otherwise still receive work after
			// cancellation.
			if dispatchCtx.Err() != nil {
				return
			}
			select {
			case jobs <- c:
			case <-dispatchCtx.Done():
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Go(func() {
			for c := range jobs {
				results <- work(dispatchCtx, workCtx, stopDispatch, e, c)
			}
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	var permanent error
	for r := range results {
		switch {
		case r.err == nil:
			sum.ByOutcome[r.ev.Outcome]++
			save(ctx, cfg, st, r.ev, &sum)
		case errors.Is(r.err, errNotStarted) || isCancel(r.err):
			// Left for the next run.
		case permanent == nil:
			permanent = r.err
			log.Error("permanent provider error, stopping the run", "conversation", r.conv.ID, "err", r.err)
		}
	}

	sum.Interrupted = len(todo) - sum.Saved - sum.KeptPrevious - sum.SaveErrors
	sum.Duration = time.Since(start)
	switch {
	case permanent != nil:
		return sum, permanent
	case ctx.Err() != nil:
		return sum, ctx.Err()
	case sum.SaveErrors > 0:
		return sum, fmt.Errorf("%d evaluations could not be saved", sum.SaveErrors)
	}
	return sum, nil
}

// errNotStarted marks a conversation that a worker received after dispatch
// had stopped. It never carries the reason for the stop: the worker that hit
// a permanent error reports it, with the conversation it happened on.
var errNotStarted = errors.New("not started")

// work judges one conversation. On a permanent error it stops dispatch
// before it reports, so no other worker starts a call that would fail the
// same way.
func work(dispatchCtx, workCtx context.Context, stopDispatch context.CancelFunc, e Evaluator, c conversation.Conversation) result {
	// The dispatcher's select picks randomly between ready cases, so work
	// can still arrive just after the stop.
	if dispatchCtx.Err() != nil {
		return result{conv: c, err: errNotStarted}
	}
	ev, err := e.Evaluate(workCtx, c)
	if err != nil && !isCancel(err) {
		stopDispatch()
	}
	return result{conv: c, ev: ev, err: err}
}

func isCancel(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// save stores one result on its own deadline, detached from shutdown: the
// model call has been paid for, so the result is kept.
func save(ctx context.Context, cfg Config, st Store, ev evaluation.Evaluation, sum *Summary) {
	log := cfg.Logger
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.SaveTimeout)
	defer cancel()

	attrs := []any{
		"conversation", ev.ConversationID, "outcome", ev.Outcome, "latency_ms", ev.LatencyMS,
		"input_tokens", ev.Usage.InputTokens, "output_tokens", ev.Usage.OutputTokens,
		"cache_read_tokens", ev.Usage.CacheReadTokens, "cache_write_tokens", ev.Usage.CacheWriteTokens,
	}
	if s, ok := ev.Score(); ok {
		attrs = append(attrs, "score", fmt.Sprintf("%.2f", s))
	}
	if ev.OutcomeDetail != "" {
		attrs = append(attrs, "detail", ev.OutcomeDetail)
	}

	saved, err := st.Save(saveCtx, ev)
	switch {
	case err != nil:
		sum.SaveErrors++
		log.Error("save evaluation", append(attrs, "err", err)...)
	case !saved:
		sum.KeptPrevious++
		log.Warn("judged without score; kept the stored scored evaluation", attrs...)
	case ev.Outcome == evaluation.OutcomeScored:
		sum.Saved++
		log.Info("judged", attrs...)
	default:
		sum.Saved++
		log.Warn("judged without score", attrs...)
	}
}

// pending drops conversations that already have a scored evaluation from
// this judge, with one query. Failed outcomes are retried.
func pending(ctx context.Context, cfg Config, convs []conversation.Conversation, e Evaluator, st Store) ([]conversation.Conversation, error) {
	if cfg.Force {
		return convs, nil
	}
	existing, err := st.List(ctx, store.ForJudge(e.Identity()))
	if err != nil {
		return nil, fmt.Errorf("list existing evaluations: %w", err)
	}
	scored := make(map[string]bool, len(existing))
	for _, ev := range existing {
		if ev.Outcome == evaluation.OutcomeScored {
			scored[ev.ConversationID] = true
		}
	}
	todo := make([]conversation.Conversation, 0, len(convs))
	for _, c := range convs {
		if !scored[c.ID] {
			todo = append(todo, c)
		}
	}
	return todo, nil
}
