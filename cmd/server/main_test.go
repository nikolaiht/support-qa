package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var listenAddr = regexp.MustCompile(`addr=(\S+)`)

func TestRunServesTheDemoAndShutsDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs syncBuffer
	done := make(chan int, 1)
	// Port 0: the operating system picks a free one, and the log says which.
	go func() { done <- run(ctx, "127.0.0.1:0", &logs) }()

	var addr string
	for deadline := time.Now().Add(10 * time.Second); addr == ""; {
		if m := listenAddr.FindStringSubmatch(logs.String()); m != nil {
			addr = m[1]
			break
		}
		select {
		case code := <-done:
			t.Fatalf("exited with %d before listening:\n%s", code, logs.String())
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("never logged its address:\n%s", logs.String())
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/trust", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "195 of 200") {
		t.Fatalf("GET /trust: status %d", resp.StatusCode)
	}

	cancel() // what SIGTERM does
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exited with %d after shutdown:\n%s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not shut down")
	}
}

func TestListenAddress(t *testing.T) {
	tests := []struct{ port, want string }{
		// A host that sets PORT needs the server on every interface.
		{"3000", ":3000"},
		// Run by hand, it stays on this machine.
		{"", "localhost:8080"},
	}
	for _, tt := range tests {
		if got := listenAddress(tt.port); got != tt.want {
			t.Errorf("listenAddress(%q) = %q, want %q", tt.port, got, tt.want)
		}
	}
}

func TestRunFailsWhenItCannotListen(t *testing.T) {
	var logs syncBuffer
	if code := run(context.Background(), "256.0.0.1:1", &logs); code != 1 {
		t.Fatalf("exit code %d, want 1:\n%s", code, logs.String())
	}
}
