package main

import (
	"context"
	"testing"
)

func TestRunExitCodes(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	tests := []struct {
		name string
		ctx  context.Context
		args []string
		want int
	}{
		{"no command", context.Background(), nil, 2},
		{"help", context.Background(), []string{"-h"}, 2},
		{"unknown command", context.Background(), []string{"grade"}, 2},
		{"command help", context.Background(), []string{"report", "-h"}, 2},
		{"unknown effort", context.Background(), []string{"report", "-effort", "extreme"}, 1},
		{"attempt timeout not below call timeout", context.Background(), []string{"report", "-attempt-timeout", "5m"}, 1},
		{"unknown provider", context.Background(), []string{"report", "-provider", "gpt"}, 1},
		{"calibrate needs labels", context.Background(), []string{"calibrate"}, 1},
		{"label needs a labeler", context.Background(), []string{"label"}, 1},
		{"interrupted", cancelled, []string{"judge", "-provider", "stub", "-mongo-uri", "mongodb://127.0.0.1:1"}, 130},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := run(tt.ctx, tt.args); got != tt.want {
				t.Fatalf("run(%v) = %d, want %d", tt.args, got, tt.want)
			}
		})
	}
}
