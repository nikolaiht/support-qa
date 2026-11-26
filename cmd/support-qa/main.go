// Command support-qa judges customer-support conversations against a quality
// rubric with an LLM, stores the results in MongoDB, and turns them into
// scores, trends and a calibration report against reference labels.
//
//	support-qa judge     judge conversations and store the evaluations
//	support-qa label     label conversations yourself, blind to the judge
//	support-qa calibrate compare the judge with reference labels
//	support-qa report    print scores per criterion, channel and week
//	support-qa serve     serve the dashboard and JSON API
//	support-qa export    write stored evaluations as JSONL
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	code := run(ctx, os.Args[1:], stdio{in: os.Stdin, out: os.Stdout, err: os.Stderr})
	stop()
	os.Exit(code)
}

// stdio is what a command reads and writes. Data goes to out; logs and usage
// go to err, so output can be piped. Tests pass buffers.
type stdio struct {
	in  io.Reader
	out io.Writer
	err io.Writer
}

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, std stdio, log *slog.Logger) error
}

var commands = []command{
	{"judge", "judge conversations and store the evaluations", cmdJudge},
	{"label", "label conversations yourself, blind to the judge", cmdLabel},
	{"calibrate", "compare the judge with reference labels and write a report", cmdCalibrate},
	{"report", "print scores per criterion, channel, topic and week", cmdReport},
	{"serve", "serve the dashboard and JSON API", cmdServe},
	{"export", "write stored evaluations as JSONL", cmdExport},
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: support-qa <command> [flags]\n\ncommands:")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-10s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(w, "\nRun 'support-qa <command> -h' for the flags of a command.")
}

// run executes one command and returns the process exit code: 0 on success
// and for help that was asked for, 2 for a missing or unknown command, 130
// when interrupted, and 1 for any other failure.
func run(ctx context.Context, args []string, std stdio) int {
	if len(args) == 0 {
		usage(std.err)
		return 2
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage(std.out)
		return 0
	}
	log := newLogger(std.err)
	for _, c := range commands {
		if c.name != args[0] {
			continue
		}
		err := c.run(ctx, args[1:], std, log)
		switch {
		case err == nil, errors.Is(err, flag.ErrHelp):
			return 0
		// Only a cancellation counts as an interruption. Any other error is
		// reported as itself, also when it arrives after a shutdown signal.
		case errors.Is(err, context.Canceled):
			log.Warn("interrupted; run the same command again to resume")
			return 130
		default:
			log.Error(c.name+" failed", "err", err)
			return 1
		}
	}
	fmt.Fprintf(std.err, "unknown command %q\n\n", args[0])
	usage(std.err)
	return 2
}

// newLogger logs text for terminals and JSON when SUPPORT_QA_LOG_FORMAT=json
// (the container default).
func newLogger(w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if os.Getenv("SUPPORT_QA_LOG_FORMAT") == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
