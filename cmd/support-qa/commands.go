package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/insights"
	"github.com/nikolaiht/support-qa/internal/judge"
	"github.com/nikolaiht/support-qa/internal/llm"
	"github.com/nikolaiht/support-qa/internal/llm/anthropic"
	"github.com/nikolaiht/support-qa/internal/pipeline"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
	"github.com/nikolaiht/support-qa/internal/web"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// storeFlags select the MongoDB database.
type storeFlags struct{ uri, db string }

func (s *storeFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&s.uri, "mongo-uri", envOr("SUPPORT_QA_MONGO_URI", "mongodb://localhost:27017"), "MongoDB connection string (env SUPPORT_QA_MONGO_URI)")
	fs.StringVar(&s.db, "db", envOr("SUPPORT_QA_DB", "support_qa"), "MongoDB database (env SUPPORT_QA_DB)")
}

func (s *storeFlags) open(ctx context.Context) (store.Store, error) {
	return store.OpenMongo(ctx, s.uri, s.db)
}

// judgeFlags identify the judge whose evaluations a command writes or
// reads. Every setting that changes answers is part of the judge's identity,
// so a report never mixes evaluations from different settings.
type judgeFlags struct {
	provider       string
	model          string
	effort         string
	maxTokens      int64
	callTimeout    time.Duration
	attemptTimeout time.Duration
}

func (j *judgeFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&j.provider, "provider", "claude", "claude, or stub for an offline run without an API key")
	fs.StringVar(&j.model, "model", envOr("SUPPORT_QA_MODEL", anthropic.DefaultModel), "Claude model used as judge (env SUPPORT_QA_MODEL)")
	fs.StringVar(&j.effort, "effort", "medium", "Claude effort: "+strings.Join(anthropic.Efforts, ", "))
	fs.Int64Var(&j.maxTokens, "max-tokens", 16000, "response limit per judgement, thinking included")
	fs.DurationVar(&j.callTimeout, "call-timeout", 3*time.Minute, "time limit for one judgement, retries included")
	fs.DurationVar(&j.attemptTimeout, "attempt-timeout", 90*time.Second, "time limit for one HTTP attempt; must be shorter than -call-timeout so a stalled attempt is retried")
}

// build returns the configured judge. It does not contact the provider, so
// read-only commands use it to compute the judge identity without a key.
func (j *judgeFlags) build() (*judge.Judge, error) {
	if j.maxTokens <= 0 {
		return nil, errors.New("-max-tokens must be positive")
	}
	var p llm.Provider
	switch j.provider {
	case "stub":
		p = judge.StubProvider{Rubric: rubric.Current}
	case "claude":
		if j.attemptTimeout <= 0 || j.attemptTimeout >= j.callTimeout {
			return nil, fmt.Errorf("-attempt-timeout (%s) must be positive and shorter than -call-timeout (%s)", j.attemptTimeout, j.callTimeout)
		}
		cp, err := anthropic.New(anthropic.Config{
			Model:          j.model,
			Effort:         j.effort,
			MaxRetries:     4,
			RequestTimeout: j.attemptTimeout,
		})
		if err != nil {
			return nil, err
		}
		p = cp
	default:
		return nil, fmt.Errorf("unknown provider %q (want claude or stub)", j.provider)
	}
	return judge.New(p, rubric.Current, judge.Options{CallTimeout: j.callTimeout, MaxTokens: j.maxTokens}), nil
}

// identity is the judge a read-only command reports on.
func (j *judgeFlags) identity() (evaluation.Judge, error) {
	jd, err := j.build()
	if err != nil {
		return evaluation.Judge{}, err
	}
	return jd.Identity(), nil
}

func readConversations(path string) ([]conversation.Conversation, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cs, err := conversation.ReadJSONL(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cs, nil
}

func cmdJudge(ctx context.Context, args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("judge", flag.ContinueOnError)
	var sf storeFlags
	var jf judgeFlags
	sf.register(fs)
	jf.register(fs)
	data := fs.String("data", "data/conversations.jsonl", "conversations, one JSON object per line")
	concurrency := fs.Int("concurrency", 4, "simultaneous model calls")
	grace := fs.Duration("grace", 30*time.Second, "time in-flight judgements may finish after Ctrl-C or SIGTERM")
	force := fs.Bool("force", false, "re-judge conversations that already have a scored evaluation")
	limit := fs.Int("limit", 0, "judge at most this many conversations (0 = all)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	convs, err := readConversations(*data)
	if err != nil {
		return err
	}
	if *limit > 0 && *limit < len(convs) {
		convs = convs[:*limit]
	}
	j, err := jf.build()
	if err != nil {
		return err
	}
	if jf.provider == "claude" && os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return errors.New("ANTHROPIC_API_KEY is not set: add it to .env (see .env.example), or use -provider stub to run offline")
	}
	st, err := sf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)

	id := j.Identity()
	log.Info("judging", "conversations", len(convs), "rubric", id.RubricID, "prompt", id.PromptID,
		"model", id.Model, "settings", id.Settings, "concurrency", *concurrency)
	sum, err := pipeline.Run(ctx, pipeline.Config{
		Concurrency: *concurrency, ShutdownGrace: *grace, Force: *force, Logger: log,
	}, convs, j, st)
	attrs := []any{"total", sum.Total, "skipped", sum.Skipped, "saved", sum.Saved, "kept_previous", sum.KeptPrevious,
		"interrupted", sum.Interrupted, "save_errors", sum.SaveErrors, "duration", sum.Duration.Round(time.Millisecond)}
	for _, o := range evaluation.Outcomes {
		if n := sum.ByOutcome[o]; n > 0 {
			attrs = append(attrs, string(o), n)
		}
	}
	log.Info("run finished", attrs...)
	return err
}

func closeStore(st store.Store, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.Close(ctx); err != nil {
		log.Warn("close store", "err", err)
	}
}

func cmdLabel(_ context.Context, args []string, _ *slog.Logger) error {
	fs := flag.NewFlagSet("label", flag.ContinueOnError)
	data := fs.String("data", "data/conversations.jsonl", "conversations to label")
	labeler := fs.String("labeler", "", "your name, stored with every label (required)")
	labelsPath := fs.String("labels", "", "labels file (default data/labels/<labeler>.jsonl)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *labeler == "" {
		return errors.New("-labeler is required")
	}
	if *labelsPath == "" {
		*labelsPath = filepath.Join("data", "labels", *labeler+".jsonl")
	}
	convs, err := readConversations(*data)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	if f, err := os.Open(*labelsPath); err == nil {
		existing, rerr := calibration.ReadLabels(f, rubric.Current)
		_ = f.Close()
		if rerr != nil {
			return rerr
		}
		for _, l := range existing {
			if l.Labeler == *labeler {
				done[l.ConversationID] = true
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*labelsPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(*labelsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	s := calibration.Session{In: os.Stdin, Out: os.Stdout, Rubric: rubric.Current, Labeler: *labeler}
	n, err := s.Run(convs, done, func(l calibration.Label) error {
		if err := calibration.WriteLabel(out, l); err != nil {
			return err
		}
		return out.Sync()
	})
	fmt.Printf("\n%d labels saved to %s (%d of %d conversations labeled).\n", n, *labelsPath, len(done)+n, len(convs))
	if errors.Is(err, calibration.ErrQuit) {
		return nil
	}
	return err
}

func cmdCalibrate(ctx context.Context, args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	var sf storeFlags
	var jf judgeFlags
	sf.register(fs)
	jf.register(fs)
	labelsPath := fs.String("labels", "", "reference labels, from 'support-qa label' or the dataset design (required)")
	source := fs.String("source", "", "how the reference labels were made, shown in the report")
	data := fs.String("data", "data/conversations.jsonl", "dataset the labels refer to, named in the report")
	out := fs.String("out", "", "write the Markdown report here (default stdout)")
	minLabels := fs.Int("min-labels", 30, "refuse to report on fewer labeled conversations")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *labelsPath == "" {
		return errors.New("-labels is required")
	}
	f, err := os.Open(*labelsPath)
	if err != nil {
		return err
	}
	labels, err := calibration.ReadLabels(f, rubric.Current)
	_ = f.Close()
	if err != nil {
		return err
	}
	if len(labels) < *minLabels {
		return fmt.Errorf("%d labeled conversations, need at least %d for a meaningful report", len(labels), *minLabels)
	}
	labelers := map[string]bool{}
	for _, l := range labels {
		labelers[l.Labeler] = true
	}
	if len(labelers) != 1 {
		return fmt.Errorf("labels file has %d labelers; calibrate one labeler at a time", len(labelers))
	}

	id, err := jf.identity()
	if err != nil {
		return err
	}
	st, err := sf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)
	evs, err := st.List(ctx, store.ForJudge(id))
	if err != nil {
		return err
	}
	res := calibration.Compare(rubric.Current, labels, evs)
	md := calibration.Markdown(res, calibration.ReportMeta{
		Judge:   id,
		Labeler: labels[0].Labeler, Source: *source, Dataset: *data, Generated: time.Now(),
	}, rubric.Current)
	if *out == "" {
		_, err = io.WriteString(os.Stdout, md)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(md), 0o644); err != nil {
		return err
	}
	k, _ := res.Overall.Kappa()
	a, _ := res.Overall.Agreement()
	log.Info("calibration report written", "path", *out, "compared", res.Compared, "agreement", fmt.Sprintf("%.2f", a), "kappa", fmt.Sprintf("%.2f", k))
	return nil
}

func cmdReport(ctx context.Context, args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	var sf storeFlags
	var jf judgeFlags
	sf.register(fs)
	jf.register(fs)
	asJSON := fs.Bool("json", false, "print JSON instead of tables")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := jf.identity()
	if err != nil {
		return err
	}
	st, err := sf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)
	evs, err := st.List(ctx, store.ForJudge(id))
	if err != nil {
		return err
	}
	rep := insights.Build(evs, rubric.Current, 5)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printReport(os.Stdout, rep, id)
	return nil
}

func rate(t insights.Tally) string {
	r, ok := t.PassRate()
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", r*100)
}

func printReport(w io.Writer, rep insights.Report, id evaluation.Judge) {
	fmt.Fprintf(w, "Rubric %s, prompt %s, judge %s (%s): %d evaluations\n", id.RubricID, id.PromptID, id.Model, id.Settings, rep.Evaluations)
	var outcomes []string
	for _, o := range evaluation.Outcomes {
		if n := rep.Outcomes[o]; n > 0 {
			outcomes = append(outcomes, fmt.Sprintf("%s %d", o, n))
		}
	}
	fmt.Fprintf(w, "Outcomes: %s. Mean conversation score %.0f%%.\n\n", strings.Join(outcomes, ", "), rep.MeanScore*100)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "criterion\tpass rate\tpass\tfail\tn/a\tdiscarded\t\n")
	for _, c := range rep.Rubric.Criteria {
		t := rep.Criteria[c.ID]
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t\n", c.ID, rate(t), t.Pass, t.Fail, t.NotApplicable, t.Discarded)
	}
	_ = tw.Flush()

	fmt.Fprintln(w, "\nWeekly pass rate:")
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "week\t")
	for _, c := range rep.Rubric.Criteria {
		fmt.Fprintf(tw, "%s\t", c.ID)
	}
	fmt.Fprintln(tw)
	for _, wk := range rep.Weeks {
		fmt.Fprintf(tw, "%s\t", wk.Start.Format("2006-01-02"))
		for _, c := range rep.Rubric.Criteria {
			fmt.Fprintf(tw, "%s\t", rate(wk.Criteria[c.ID]))
		}
		fmt.Fprintln(tw)
	}
	_ = tw.Flush()

	if len(rep.Coaching) > 0 {
		fmt.Fprintln(w, "\nLowest-scoring conversations:")
		for _, c := range rep.Coaching {
			fmt.Fprintf(w, "  %s  %.0f%%  failed %s\n    %s\n", c.ConversationID, c.Score*100, strings.Join(c.Failed, ", "), c.Note)
		}
	}
}

func cmdServe(ctx context.Context, args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	var sf storeFlags
	var jf judgeFlags
	sf.register(fs)
	jf.register(fs)
	addr := fs.String("addr", envOr("SUPPORT_QA_ADDR", ":8080"), "listen address (env SUPPORT_QA_ADDR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := jf.identity()
	if err != nil {
		return err
	}
	st, err := sf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           (&web.Server{Store: st, Rubric: rubric.Current, Judge: id, Logger: log}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Request contexts deliberately do not derive from the signal
		// context: Shutdown drains in-flight requests, which must not be
		// cancelled the moment the signal arrives.
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("serving dashboard", "addr", *addr, "rubric", id.RubricID, "prompt", id.PromptID, "model", id.Model, "settings", id.Settings)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func cmdExport(ctx context.Context, args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	var sf storeFlags
	var jf judgeFlags
	sf.register(fs)
	jf.register(fs)
	out := fs.String("out", "", "output file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := jf.identity()
	if err != nil {
		return err
	}
	st, err := sf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)
	evs, err := st.List(ctx, store.ForJudge(id))
	if err != nil {
		return err
	}
	if *out == "" {
		return writeEvaluations(os.Stdout, evs)
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	if err := writeEvaluations(f, evs); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", *out, err)
	}
	log.Info("exported evaluations", "count", len(evs), "path", *out)
	return nil
}

func writeEvaluations(w io.Writer, evs []evaluation.Evaluation) error {
	enc := json.NewEncoder(w)
	for _, ev := range evs {
		if err := enc.Encode(ev); err != nil {
			return err
		}
	}
	return nil
}
