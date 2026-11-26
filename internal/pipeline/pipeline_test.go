package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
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

// slowStub wraps the offline stub with a delay, so concurrency is observable.
func slowStub(delay time.Duration) *llm.Fake {
	stub := judge.StubProvider{Rubric: rubric.V1}
	return &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
		return stub.Complete(ctx, req)
	}}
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
	}{
		{name: "sequential", n: 5, concurrency: 1, wantCalls: 5},
		{name: "bounded pool", n: 20, concurrency: 4, wantCalls: 20},
		{name: "more workers than work", n: 2, concurrency: 8, wantCalls: 2},
		{name: "resume skips scored", n: 10, concurrency: 3, preScored: 4, wantCalls: 6, wantSkipped: 4},
		{name: "force re-judges", n: 10, concurrency: 3, preScored: 4, force: true, wantCalls: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			fake := slowStub(5 * time.Millisecond)
			j := judge.New(fake, rubric.V1, judge.Options{})
			st := store.NewMemory()
			cs := convs(tt.n)
			for _, c := range cs[:tt.preScored] {
				ev, _ := judge.New(judge.StubProvider{Rubric: rubric.V1}, rubric.V1, judge.Options{}).Evaluate(ctx, c)
				ev.ID = j.Key(c.ID)
				if err := st.Save(ctx, ev); err != nil {
					t.Fatal(err)
				}
			}

			sum, err := Run(ctx, Config{Concurrency: tt.concurrency, Force: tt.force}, cs, j, st)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if fake.Calls() != tt.wantCalls {
				t.Fatalf("calls = %d, want %d", fake.Calls(), tt.wantCalls)
			}
			if peak := fake.PeakConcurrency(); peak > int64(tt.concurrency) {
				t.Fatalf("peak concurrency %d exceeds limit %d", peak, tt.concurrency)
			}
			if sum.Skipped != tt.wantSkipped || sum.Done() != int(tt.wantCalls) || sum.Interrupted != 0 {
				t.Fatalf("summary = %+v", sum)
			}
			list, _ := st.List(ctx, store.Filter{})
			if len(list) != tt.n {
				t.Fatalf("stored %d evaluations, want %d", len(list), tt.n)
			}
		})
	}
}

func TestRunRetriesUnscoredOutcomes(t *testing.T) {
	ctx := context.Background()
	var failFirst atomic.Bool
	failFirst.Store(true)
	stub := judge.StubProvider{Rubric: rubric.V1}
	fake := &llm.Fake{Respond: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		if failFirst.Load() {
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
	failFirst.Store(false)
	sum, err = Run(ctx, Config{Concurrency: 2}, cs, j, st)
	if err != nil || sum.Skipped != 0 || sum.ByOutcome[evaluation.OutcomeScored] != 3 {
		t.Fatalf("second run should retry invalid responses: %+v %v", sum, err)
	}
}

func TestRunGracefulShutdown(t *testing.T) {
	tests := []struct {
		name  string
		grace time.Duration
		// wantSavedInFlight: in-flight calls finish within the grace period.
		wantSavedInFlight bool
	}{
		{name: "in-flight calls finish within grace", grace: time.Second, wantSavedInFlight: true},
		{name: "in-flight calls are cut after grace", grace: 0, wantSavedInFlight: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			started := make(chan struct{}, 10)
			stub := judge.StubProvider{Rubric: rubric.V1}
			fake := &llm.Fake{Respond: func(cctx context.Context, req llm.Request) (llm.Response, error) {
				started <- struct{}{}
				select {
				case <-time.After(100 * time.Millisecond):
				case <-cctx.Done():
					return llm.Response{}, cctx.Err()
				}
				return stub.Complete(cctx, req)
			}}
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
			if tt.wantSavedInFlight && len(list) != 2 {
				t.Fatalf("saved %d, want the 2 in-flight evaluations", len(list))
			}
			if !tt.wantSavedInFlight && len(list) != 0 {
				t.Fatalf("saved %d, want 0: cut calls must not be recorded as failures", len(list))
			}
			if sum.Done()+sum.Interrupted != 10 {
				t.Fatalf("summary does not account for every conversation: %+v", sum)
			}
			if fake.Calls() > 2 {
				t.Fatalf("dispatched %d calls after shutdown, want 2", fake.Calls())
			}
		})
	}
}

type failingStore struct{ *store.MemoryStore }

func (failingStore) Save(context.Context, evaluation.Evaluation) error {
	return errors.New("disk full")
}

func TestRunReportsSaveErrors(t *testing.T) {
	j := judge.New(judge.StubProvider{Rubric: rubric.V1}, rubric.V1, judge.Options{})
	sum, err := Run(context.Background(), Config{Concurrency: 2}, convs(3), j, failingStore{store.NewMemory()})
	if err == nil || sum.SaveErrors != 3 || sum.Done() != 0 {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
}
