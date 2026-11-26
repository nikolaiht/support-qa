// Command support-qa judges customer-support conversations against a quality
// rubric with an LLM, stores the results in MongoDB, and turns them into
// scores, trends and a calibration report against human labels.
//
//	support-qa judge     judge conversations and store the evaluations
//	support-qa label     label conversations yourself, blind to the judge
//	support-qa calibrate compare the judge with human labels
//	support-qa report    print scores per criterion, channel and week
//	support-qa serve     serve the dashboard and JSON API
//	support-qa export    write stored evaluations as JSONL
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, restore default handling, so a second Ctrl-C
	// during the shutdown grace period terminates immediately.
	go func() {
		<-ctx.Done()
		stop()
	}()
	code := run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, log *slog.Logger) error
}

var commands = []command{
	{"judge", "judge conversations and store the evaluations", cmdJudge},
	{"label", "label conversations yourself, blind to the judge", cmdLabel},
	{"calibrate", "compare the judge with human labels and write a report", cmdCalibrate},
	{"report", "print scores per criterion, channel, topic and week", cmdReport},
	{"serve", "serve the dashboard and JSON API", cmdServe},
	{"export", "write stored evaluations as JSONL", cmdExport},
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: support-qa <command> [flags]\n\ncommands:")
	for _, c := range commands {
		fmt.Fprintf(os.Stderr, "  %-10s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(os.Stderr, "\nRun 'support-qa <command> -h' for the flags of a command.")
}

func run(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		return 2
	}
	log := newLogger()
	for _, c := range commands {
		if c.name != args[0] {
			continue
		}
		err := c.run(ctx, args[1:], log)
		switch {
		case err == nil:
			return 0
		case errors.Is(err, flag.ErrHelp):
			return 2
		// Any failure after a shutdown signal is the interruption, even
		// when a dependency wraps it without context.Canceled.
		case errors.Is(err, context.Canceled) || ctx.Err() != nil:
			log.Warn("interrupted; run the same command again to resume")
			return 130
		default:
			log.Error(c.name+" failed", "err", err)
			return 1
		}
	}
	fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
	usage()
	return 2
}

// newLogger logs text for terminals and JSON when SUPPORT_QA_LOG_FORMAT=json
// (the container default), always to stderr so stdout stays clean for data.
func newLogger() *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if os.Getenv("SUPPORT_QA_LOG_FORMAT") == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}
