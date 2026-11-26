package llm

import (
	"context"
	"sync"
	"sync/atomic"
)

// Fake is a scripted Provider for tests. Respond is called for every
// request; it is safe for concurrent use as long as Respond is.
type Fake struct {
	ModelName string
	Respond   func(ctx context.Context, req Request) (Response, error)

	calls    atomic.Int64
	inFlight atomic.Int64
	mu       sync.Mutex
	peak     int64
}

// Complete implements Provider.
func (f *Fake) Complete(ctx context.Context, req Request) (Response, error) {
	f.calls.Add(1)
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	f.mu.Lock()
	if n > f.peak {
		f.peak = n
	}
	f.mu.Unlock()
	return f.Respond(ctx, req)
}

// Model implements Provider.
func (f *Fake) Model() string {
	if f.ModelName == "" {
		return "fake"
	}
	return f.ModelName
}

// Settings implements Provider.
func (f *Fake) Settings() string { return "" }

// Calls is the number of Complete calls so far.
func (f *Fake) Calls() int64 { return f.calls.Load() }

// PeakConcurrency is the largest number of simultaneous Complete calls seen.
func (f *Fake) PeakConcurrency() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}
