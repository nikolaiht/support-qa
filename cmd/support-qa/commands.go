package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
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

func newFlagSet(name string, std stdio) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(std.err)
	return fs
}

// mongoFlags select the MongoDB database.
type mongoFlags struct{ uri, db string }

func (m *mongoFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&m.uri, "mongo-uri", envOr("SUPPORT_QA_MONGO_URI", "mongodb://localhost:27017"), "MongoDB connection string (env SUPPORT_QA_MONGO_URI)")
	fs.StringVar(&m.db, "db", envOr("SUPPORT_QA_DB", "support_qa"), "MongoDB database (env SUPPORT_QA_DB)")
}

func (m *mongoFlags) open(ctx context.Context) (*store.MongoStore, error) {
	return store.OpenMongo(ctx, m.uri, m.db)
}

// judgeFlags configure the judge that 'support-qa judge' runs. Every setting
// that changes answers becomes part of the judge's identity, which is stored
// with each evaluation.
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

// build returns the configured judge without contacting the provider.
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

// defaultJudge is the identity of the judge that 'support-qa judge' runs when
// given no flags.
func defaultJudge() (evaluation.Judge, error) {
	var jf judgeFlags
	jf.register(flag.NewFlagSet("judge", flag.ContinueOnError))
	j, err := jf.build()
	if err != nil {
		return evaluation.Judge{}, err
	}
	return j.Identity(), nil
}

// readFlags select what a read-only command reports on: where the
// evaluations are, and which judge produced them.
//
// A report never mixes judges. It covers the rubric and, unless -prompt says
// otherwise, the prompt of this build, and takes the judge from the stored
// data: the only one there is, or the default judge when there are several.
// The flags choose another. A choice that matches no evaluations, or leaves
// several judges, is an error that lists what the store holds.
type readFlags struct {
	mongoFlags
	file                    string
	model, settings, prompt string
}

func (r *readFlags) register(fs *flag.FlagSet) {
	r.mongoFlags.register(fs)
	fs.StringVar(&r.file, "evaluations", "", "read evaluations from this JSONL export instead of MongoDB")
	fs.StringVar(&r.model, "model", "", "judge model to report on (default: the only one stored, or the judge's default model)")
	fs.StringVar(&r.settings, "settings", "", `judge settings to report on, for example "effort=high max_tokens=16000" (default: as for -model)`)
	fs.StringVar(&r.prompt, "prompt", "", "prompt id to report on (default: the prompt of this build)")
}

// open returns the store to read from: MongoDB, or a JSONL export loaded
// into memory.
func (r *readFlags) open(ctx context.Context) (store.Store, error) {
	if r.file == "" {
		st, err := r.mongoFlags.open(ctx)
		if err != nil {
			return nil, err
		}
		return st, nil
	}
	f, err := os.Open(r.file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	evs, err := evaluation.ReadJSONL(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.file, err)
	}
	st := store.NewMemory()
	for _, ev := range evs {
		if _, err := st.Save(ctx, ev); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// judge returns the one judge to report on. See readFlags for the rule.
func (r *readFlags) judge(ctx context.Context, st store.Store) (evaluation.Judge, error) {
	def, err := defaultJudge()
	if err != nil {
		return evaluation.Judge{}, err
	}
	want := evaluation.Judge{RubricID: def.RubricID, PromptID: cmp.Or(r.prompt, def.PromptID), Model: r.model, Settings: r.settings}
	matching, err := st.Judges(ctx, store.Filter{Judge: want})
	if err != nil {
		return evaluation.Judge{}, err
	}
	switch {
	case len(matching) == 1:
		return matching[0].Judge, nil
	case slices.ContainsFunc(matching, func(jc store.JudgeCount) bool { return jc.Judge == def }):
		return def, nil
	case len(matching) > 1:
		return evaluation.Judge{}, fmt.Errorf("%d judges have evaluations, and a report covers one: choose with -model or -settings among: %s",
			len(matching), listJudges(matching))
	}
	all, err := st.Judges(ctx, store.Filter{})
	if err != nil {
		return evaluation.Judge{}, err
	}
	if len(all) == 0 {
		return evaluation.Judge{}, errors.New("no evaluations yet: run 'support-qa judge', or read an export with -evaluations")
	}
	return evaluation.Judge{}, fmt.Errorf("no evaluations for %s; there are evaluations from: %s", describe(want), listJudges(all))
}

// load opens the store, resolves the judge and returns its evaluations, for
// commands that read once and are done.
func (r *readFlags) load(ctx context.Context, log *slog.Logger) (evaluation.Judge, []evaluation.Evaluation, error) {
	st, err := r.open(ctx)
	if err != nil {
		return evaluation.Judge{}, nil, err
	}
	defer closeStore(st, log)
	id, err := r.judge(ctx, st)
	if err != nil {
		return evaluation.Judge{}, nil, err
	}
	evs, err := st.List(ctx, store.ForJudge(id))
	if err != nil {
		return evaluation.Judge{}, nil, err
	}
	return id, evs, nil
}

// describe names the non-empty parts of a judge, in the words of the flags.
func describe(j evaluation.Judge) string {
	var parts []string
	for _, p := range []struct{ name, value string }{
		{"rubric", j.RubricID}, {"prompt", j.PromptID}, {"model", j.Model}, {"settings", j.Settings},
	} {
		if p.value != "" {
			parts = append(parts, fmt.Sprintf("%s %q", p.name, p.value))
		}
	}
	return strings.Join(parts, ", ")
}

func listJudges(js []store.JudgeCount) string {
	parts := make([]string, len(js))
	for i, j := range js {
		parts[i] = fmt.Sprintf("[%s: %d evaluations]", describe(j.Judge), j.Evaluations)
	}
	return strings.Join(parts, " ")
}

func closeStore(st store.Store, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.Close(ctx); err != nil {
		log.Warn("close store", "err", err)
	}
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

func readLabels(path string) ([]calibration.Label, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	labels, err := calibration.ReadLabels(f, rubric.Current)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return labels, nil
}

func cmdJudge(ctx context.Context, args []string, std stdio, log *slog.Logger) error {
	fs := newFlagSet("judge", std)
	var mf mongoFlags
	var jf judgeFlags
	mf.register(fs)
	jf.register(fs)
	data := fs.String("data", "data/conversations.jsonl", "conversations, one JSON object per line")
	concurrency := fs.Int("concurrency", 4, "simultaneous model calls")
	grace := fs.Duration("grace", 30*time.Second, "time in-flight judgements may finish after Ctrl-C or SIGTERM")
	force := fs.Bool("force", false, "re-judge conversations that already have a scored evaluation")
	limit := fs.Int("limit", 0, "judge at most this many conversations (0 = all)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	j, err := jf.build()
	if err != nil {
		return err
	}
	convs, err := readConversations(*data)
	if err != nil {
		return err
	}
	if *limit > 0 && *limit < len(convs) {
		convs = convs[:*limit]
	}
	if jf.provider == "claude" && os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return errors.New("ANTHROPIC_API_KEY is not set: add it to .env (see .env.example), or use -provider stub to run offline")
	}
	st, err := mf.open(ctx)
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

func cmdLabel(_ context.Context, args []string, std stdio, _ *slog.Logger) error {
	fs := newFlagSet("label", std)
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

	s := calibration.Session{In: std.in, Out: std.out, Rubric: rubric.Current, Labeler: *labeler}
	n, err := s.Run(convs, done, func(l calibration.Label) error {
		if err := calibration.WriteLabel(out, l); err != nil {
			return err
		}
		return out.Sync()
	})
	fmt.Fprintf(std.out, "\n%d labels saved to %s (%d of %d conversations labeled).\n", n, *labelsPath, len(done)+n, len(convs))
	if errors.Is(err, calibration.ErrQuit) {
		return nil
	}
	return err
}

func cmdCalibrate(ctx context.Context, args []string, std stdio, log *slog.Logger) error {
	fs := newFlagSet("calibrate", std)
	var rf readFlags
	rf.register(fs)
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
	labels, err := readLabels(*labelsPath)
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

	id, evs, err := rf.load(ctx, log)
	if err != nil {
		return err
	}
	res := calibration.Compare(rubric.Current, labels, evs)
	md := calibration.Markdown(res, calibration.ReportMeta{
		Judge:   id,
		Labeler: labels[0].Labeler, Source: *source, Dataset: *data, Generated: time.Now(),
	}, rubric.Current)
	if *out == "" {
		_, err = io.WriteString(std.out, md)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(md), 0o644); err != nil {
		return err
	}
	k, _ := res.MacroKappa()
	log.Info("calibration report written", "path", *out, "compared", res.Compared,
		"agreed", fmt.Sprintf("%d/%d", res.Overall.Agreed(), res.Overall.N()), "mean_kappa", fmt.Sprintf("%.2f", k))
	return nil
}

func cmdReport(ctx context.Context, args []string, std stdio, log *slog.Logger) error {
	fs := newFlagSet("report", std)
	var rf readFlags
	rf.register(fs)
	asJSON := fs.Bool("json", false, "print JSON instead of tables")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, evs, err := rf.load(ctx, log)
	if err != nil {
		return err
	}
	rep := insights.Build(evs, 5)
	if *asJSON {
		enc := json.NewEncoder(std.out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printReport(std.out, rep, rubric.Current, id)
	return nil
}

func rate(t insights.Tally) string {
	r, ok := t.PassRate()
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", r*100)
}

func printReport(w io.Writer, rep insights.Report, r rubric.Rubric, id evaluation.Judge) {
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
	for _, c := range r.Criteria {
		t := rep.Criteria[c.ID]
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t\n", c.ID, rate(t), t.Pass, t.Fail, t.NotApplicable, t.Discarded)
	}
	_ = tw.Flush()

	fmt.Fprintln(w, "\nWeekly pass rate:")
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "week\t")
	for _, c := range r.Criteria {
		fmt.Fprintf(tw, "%s\t", c.ID)
	}
	fmt.Fprintln(tw)
	for _, wk := range rep.Weeks {
		fmt.Fprintf(tw, "%s\t", wk.Start.Format("2006-01-02"))
		for _, c := range r.Criteria {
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

func cmdServe(ctx context.Context, args []string, std stdio, log *slog.Logger) error {
	fs := newFlagSet("serve", std)
	var rf readFlags
	rf.register(fs)
	addr := fs.String("addr", envOr("SUPPORT_QA_ADDR", ":8080"), "listen address (env SUPPORT_QA_ADDR)")
	data := fs.String("data", "data/conversations.jsonl", "the conversations that were judged, for the transcripts")
	labelsPath := fs.String("labels", "", "reference labels to compare the judge with on the trust page")
	source := fs.String("source", "", "how the reference labels were made, shown on the trust page")
	if err := fs.Parse(args); err != nil {
		return err
	}
	convs, err := readConversations(*data)
	if err != nil {
		return err
	}
	var labels []calibration.Label
	if *labelsPath != "" {
		if labels, err = readLabels(*labelsPath); err != nil {
			return err
		}
	}
	st, err := rf.open(ctx)
	if err != nil {
		return err
	}
	defer closeStore(st, log)
	id, err := rf.judge(ctx, st)
	if err != nil {
		return err
	}

	// Listen first, so the logged address is the real one (also for ":0")
	// and a busy port fails before anything is announced.
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", *addr)
	if err != nil {
		return err
	}
	log.Info("serving dashboard", "addr", ln.Addr().String(), "rubric", id.RubricID, "prompt", id.PromptID, "model", id.Model, "settings", id.Settings)
	return web.Serve(ctx, ln, (&web.Server{
		Store: st, Rubric: rubric.Current, Judge: id, Conversations: convs,
		Reference: labels, ReferenceSource: *source, Logger: log,
	}).Handler(), log)
}

func cmdExport(ctx context.Context, args []string, std stdio, log *slog.Logger) error {
	fs := newFlagSet("export", std)
	var rf readFlags
	rf.register(fs)
	out := fs.String("out", "", "output file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, evs, err := rf.load(ctx, log)
	if err != nil {
		return err
	}
	if *out == "" {
		return evaluation.WriteJSONL(std.out, evs)
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	if err := evaluation.WriteJSONL(f, evs); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", *out, err)
	}
	log.Info("exported evaluations", "count", len(evs), "path", *out)
	return nil
}
