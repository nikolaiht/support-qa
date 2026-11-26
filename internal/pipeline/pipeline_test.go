package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/judge"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
)

func convs(n int) []conversation.Conversation {
	out := make([]conversation.Conversation, n)
	for i := range out {
		out[i] = conversation.Conversation{
			ID:        fmt.Sprintf("c%02d", i),
			Channel:   conversation.ChannelChat,
			StartedAt: time.Date(2026, 10, 6, 18, i, 0, 0, time.UTC),
			Turns: []conversation.Turn{
				{Speaker: conversation.SpeakerCustomer, Text: "my order is late"},
				{Speaker: conversation.SpeakerAgent, Text: "I am sorry, let me check that for you."},
			},
		}
	}
	return out
}

var stub = judge.StubProvider{Rubric: rubric.V1}

// scripted wraps the offline stub: wait for delay (honouring ctx unless
// ignoreCancel), then answer validly.
func scripted(delay time.Duration, ignoreCancel bool, started chan<- struct{}) *llm.Fake {
	return &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		if started != nil {
			started <- struct{}{}
		}
		if ignoreCancel {
			time.Sleep(delay)
			return stub.Complete(context.Background(), req)
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
		return stub.Complete(ctx, req)
	}}
}

func checkAccounting(t *testing.T, sum Summary) {
	t.Helper()
	if got := sum.Skipped + sum.Saved + sum.KeptPrevious + sum.SaveErrors + sum.Interrupted; got != sum.Total {
		t.Fatalf("summary does not account for every conversation (%d of %d): %+v", got, sum.Total, sum)
	}
}

func TestRun(t *testing.T) {
	tests := []struct {
		name        string
		n           int
		concurrency int
		preScored   int
		force       bool
		wantCalls   int64
		wantSkipped int
		wantPeak    int64
	}{
		{name: "sequential", n: 5, concurrency: 1, wantCalls: 5, wantPeak: 1},
		{name: "bounded pool", n: 20, concurrency: 4, wantCalls: 20, wantPeak: 4},
		{name: "more workers than work", n: 2, concurrency: 8, wantCalls: 2, wantPeak: 2},
		{name: "resume skips scored", n: 10, concurrency: 3, preScored: 4, wantCalls: 6, wantSkipped: 4, wantPeak: 3},
		{name: "force re-judges", n: 10, concurrency: 3, preScored: 4, force: true, wantCalls: 10, wantPeak: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// In the bubble every worker is blocked in its call before the
			// fake clock moves, so the peak is exact, not just bounded.
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				fake := scripted(5*time.Millisecond, false, nil)
				j := judge.New(fake, rubric.V1, judge.Options{})
				st := store.NewMemory()
				cs := convs(tt.n)
				for _, c := range cs[:tt.preScored] {
					ev, _ := j.Evaluate(ctx, c)
					if _, err := st.Save(ctx, ev); err != nil {
						t.Fatal(err)
					}
				}
				before := fake.Calls()

				sum, err := Run(ctx, Config{Concurrency: tt.concurrency, Force: tt.force}, cs, j, st)
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if calls := fake.Calls() - before; calls != tt.wantCalls {
					t.Fatalf("calls = %d, want %d", calls, tt.wantCalls)
				}
				if peak := fake.PeakConcurrency(); peak != tt.wantPeak {
					t.Fatalf("peak concurrency = %d, want exactly %d", peak, tt.wantPeak)
				}
				if sum.Skipped != tt.wantSkipped || sum.Saved != int(tt.wantCalls) || sum.Interrupted != 0 {
					t.Fatalf("summary = %+v", sum)
				}
				checkAccounting(t, sum)
				list, _ := st.List(ctx, store.ForJudge(j.Identity()))
				if len(list) != tt.n {
					t.Fatalf("stored %d evaluations, want %d", len(list), tt.n)
				}
			})
		})
	}
}

func TestRunRetriesUnscoredOutcomes(t *testing.T) {
	ctx := context.Background()
	var broken atomic.Bool
	broken.Store(true)
	fake := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		if broken.Load() {
			return llm.Response{Text: "not json", StopReason: llm.StopComplete}, nil
		}
		return stub.Complete(ctx, req)
	}}
	j := judge.New(fake, rubric.V1, judge.Options{})
	st := store.NewMemory()
	cs := convs(3)

	sum, err := Run(ctx, Config{Concurrency: 2}, cs, j, st)
	if err != nil || sum.ByOutcome[evaluation.OutcomeInvalidResponse] != 3 {
		t.Fatalf("first run: %+v %v", sum, err)
	}
	broken.Store(false)
	sum, err = Run(ctx, Config{Concurrency: 2}, cs, j, st)
	if err != nil || sum.Skipped != 0 || sum.ByOutcome[evaluation.OutcomeScored] != 3 {
		t.Fatalf("second run should retry invalid responses: %+v %v", sum, err)
	}
}

func TestRunForceNeverReplacesAScoredResult(t *testing.T) {
	ctx := context.Background()
	var outage atomic.Bool
	fake := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		if outage.Load() {
			return llm.Response{}, errors.New("claude api 529: overloaded")
		}
		return stub.Complete(ctx, req)
	}}
	j := judge.New(fake, rubric.V1, judge.Options{})
	st := store.NewMemory()
	cs := convs(4)
	if _, err := Run(ctx, Config{Concurrency: 2}, cs, j, st); err != nil {
		t.Fatal(err)
	}

	outage.Store(true)
	sum, err := Run(ctx, Config{Concurrency: 2, Force: true}, cs, j, st)
	if err != nil {
		t.Fatal(err)
	}
	if sum.KeptPrevious != 4 || sum.Saved != 0 {
		t.Fatalf("summary = %+v, want 4 kept", sum)
	}
	checkAccounting(t, sum)
	list, _ := st.List(ctx, store.ForJudge(j.Identity()))
	for _, ev := range list {
		if ev.Outcome != evaluation.OutcomeScored {
			t.Fatalf("%s: scored result replaced by %s", ev.ConversationID, ev.Outcome)
		}
	}
}

func TestRunStopsOnPermanentError(t *testing.T) {
	fake := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		return llm.Response{}, fmt.Errorf("%w: claude api 401", llm.ErrPermanent)
	}}
	j := judge.New(fake, rubric.V1, judge.Options{})
	st := store.NewMemory()
	sum, err := Run(context.Background(), Config{Concurrency: 2}, convs(20), j, st)
	if !errors.Is(err, llm.ErrPermanent) {
		t.Fatalf("err = %v, want the permanent error", err)
	}
	if calls := fake.Calls(); calls > 2 {
		t.Fatalf("%d calls after a permanent error, want at most the 2 already in flight", calls)
	}
	if sum.Saved != 0 {
		t.Fatalf("saved %d, want 0: a bad key is not a judgement", sum.Saved)
	}
	checkAccounting(t, sum)
}

func TestWorkReceivedAfterTheStopIsNotReportedAsTheCause(t *testing.T) {
	// A worker can still be handed a conversation after another worker hit
	// a permanent error. It must report "not started": if it reported the
	// error, the run would name a conversation that was never judged.
	dispatchCtx, stopDispatch := context.WithCancel(context.Background())
	stopDispatch()
	fake := scripted(0, false, nil)

	r := work(dispatchCtx, context.Background(), stopDispatch, judge.New(fake, rubric.V1, judge.Options{}), convs(1)[0])

	if !errors.Is(r.err, errNotStarted) {
		t.Fatalf("err = %v, want errNotStarted", r.err)
	}
	if fake.Calls() != 0 {
		t.Fatalf("%d model calls for work received after the stop", fake.Calls())
	}
}

func TestRunLogsThePermanentErrorOnceWithItsConversation(t *testing.T) {
	fake := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		if strings.Contains(req.Prompt, "conversation zero") {
			return llm.Response{}, fmt.Errorf("%w: claude api 401", llm.ErrPermanent)
		}
		return stub.Complete(ctx, req)
	}}
	cs := convs(40)
	cs[0].Turns[0].Text = "conversation zero"
	var logs bytes.Buffer
	_, err := Run(context.Background(), Config{Concurrency: 8, Logger: slog.New(slog.NewTextHandler(&logs, nil))},
		cs, judge.New(fake, rubric.V1, judge.Options{}), store.NewMemory())
	if !errors.Is(err, llm.ErrPermanent) {
		t.Fatalf("err = %v, want the permanent error", err)
	}
	var lines []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "permanent provider error") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "conversation=c00") {
		t.Fatalf("want one log line naming c00, got %q", lines)
	}
}

func TestRunCancelledBeforeDispatchMakesNoCalls(t *testing.T) {
	// Repeated because the bug this guards against (select picking a ready
	// send over ctx.Done) only shows up some of the time.
	for range 50 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		fake := scripted(0, false, nil)
		sum, err := Run(ctx, Config{Concurrency: 4}, convs(10), judge.New(fake, rubric.V1, judge.Options{}), store.NewMemory())
		if !errors.Is(err, context.Canceled) || fake.Calls() != 0 || sum.Interrupted != 10 {
			t.Fatalf("calls=%d err=%v summary=%+v", fake.Calls(), err, sum)
		}
	}
}

func TestRunGracefulShutdown(t *testing.T) {
	tests := []struct {
		name         string
		grace        time.Duration
		ignoreCancel bool // the response arrives even though the call was cancelled
		wantSaved    int
	}{
		{name: "in-flight calls finish within grace", grace: time.Second, wantSaved: 2},
		{name: "in-flight calls are cut after grace", grace: 0, wantSaved: 0},
		{name: "results that arrive after grace are still saved", grace: 0, ignoreCancel: true, wantSaved: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				started := make(chan struct{}, 10)
				fake := scripted(100*time.Millisecond, tt.ignoreCancel, started)
				j := judge.New(fake, rubric.V1, judge.Options{})
				st := store.NewMemory()

				go func() {
					<-started
					<-started
					cancel() // both workers are mid-call
				}()
				sum, err := Run(ctx, Config{Concurrency: 2, ShutdownGrace: tt.grace}, convs(10), j, st)
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
				list, _ := st.List(context.Background(), store.Filter{})
				if len(list) != tt.wantSaved || sum.Saved != tt.wantSaved {
					t.Fatalf("saved %d (summary %d), want %d", len(list), sum.Saved, tt.wantSaved)
				}
				if fake.Calls() != 2 {
					t.Fatalf("%d calls, want only the 2 in flight at shutdown", fake.Calls())
				}
				checkAccounting(t, sum)
			})
		})
	}
}

type failingStore struct{ *store.MemoryStore }

func (failingStore) Save(context.Context, evaluation.Evaluation) (bool, error) {
	return false, errors.New("disk full")
}

func TestRunReportsSaveErrors(t *testing.T) {
	j := judge.New(stub, rubric.V1, judge.Options{})
	sum, err := Run(context.Background(), Config{Concurrency: 2}, convs(3), j, failingStore{store.NewMemory()})
	if err == nil || sum.SaveErrors != 3 || sum.Saved != 0 {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
	checkAccounting(t, sum)
}
