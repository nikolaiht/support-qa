package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// The committed dataset and results, relative to this package.
const (
	conversations        = "../../data/conversations.jsonl"
	referenceLabels      = "../../data/reference/design-intent.jsonl"
	committedEvaluations = "../../reports/evaluations-v1.jsonl"
	committedReport      = "../../reports/calibration-v1.md"
	readme               = "../../README.md"
	// referenceSource is the -source the Makefile passes to calibrate.
	referenceSource = "intended verdicts from the synthetic dataset design"
)

// syncBuffer is a bytes.Buffer that a command can write to while the test
// reads it.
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

// runCLI runs the command line in-process and returns its exit code and
// what it wrote.
func runCLI(ctx context.Context, args ...string) (code int, stdout, stderr string) {
	var out, errOut syncBuffer
	code = run(ctx, args, stdio{in: strings.NewReader(""), out: &out, err: &errOut})
	return code, out.String(), errOut.String()
}

func readEvaluations(t *testing.T, path string) []evaluation.Evaluation {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	evs, err := evaluation.ReadJSONL(f)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// writeEvaluations writes evs to a temporary export and returns its path.
func writeEvaluations(t *testing.T, evs []evaluation.Evaluation) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "evaluations.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := evaluation.WriteJSONL(f, evs); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// asJudge returns copies of evs as if another judge had produced them.
func asJudge(evs []evaluation.Evaluation, model, settings string) []evaluation.Evaluation {
	out := make([]evaluation.Evaluation, len(evs))
	for i, ev := range evs {
		ev.Model, ev.Settings = model, settings
		ev.ID = evaluation.Key(ev.ConversationID, ev.Judge)
		out[i] = ev
	}
	return out
}

func TestRunExitCodes(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	// Nothing listens here, so a command that gets this far fails to connect,
	// and the short timeout keeps that quick.
	const noMongo = "mongodb://127.0.0.1:1/?serverSelectionTimeoutMS=200"
	tests := []struct {
		name       string
		ctx        context.Context
		args       []string
		want       int
		wantStderr string
	}{
		{name: "no command", args: nil, want: 2, wantStderr: "usage: support-qa"},
		{name: "unknown command", args: []string{"grade"}, want: 2, wantStderr: `unknown command "grade"`},
		{name: "help", args: []string{"-h"}, want: 0},
		{name: "command help", args: []string{"report", "-h"}, want: 0, wantStderr: "-evaluations"},
		{name: "unknown effort", args: []string{"judge", "-effort", "extreme"}, want: 1, wantStderr: "unknown effort"},
		{name: "attempt timeout not below call timeout", args: []string{"judge", "-attempt-timeout", "5m"}, want: 1, wantStderr: "must be positive and shorter"},
		{name: "unknown provider", args: []string{"judge", "-provider", "gpt"}, want: 1, wantStderr: "unknown provider"},
		{name: "calibrate needs labels", args: []string{"calibrate"}, want: 1, wantStderr: "-labels is required"},
		{name: "label needs a labeler", args: []string{"label"}, want: 1, wantStderr: "-labeler is required"},
		{name: "missing data file", args: []string{"judge", "-provider", "stub", "-data", "nowhere.jsonl"}, want: 1, wantStderr: "nowhere.jsonl"},
		{
			// An interruption must not hide a failure that has nothing to
			// do with it.
			name: "missing data file after an interruption is still an error", ctx: cancelled,
			args: []string{"judge", "-provider", "stub", "-data", "nowhere.jsonl"}, want: 1, wantStderr: "nowhere.jsonl",
		},
		{
			name: "interrupted while connecting to the store", ctx: cancelled,
			args: []string{"judge", "-provider", "stub", "-data", conversations, "-mongo-uri", noMongo}, want: 130, wantStderr: "interrupted",
		},
		{name: "store unreachable", args: []string{"report", "-mongo-uri", noMongo}, want: 1, wantStderr: "mongodb"},
		{name: "export file missing", args: []string{"report", "-evaluations", "nowhere.jsonl"}, want: 1, wantStderr: "nowhere.jsonl"},
		{name: "serve needs the transcripts", args: []string{"serve", "-evaluations", committedEvaluations, "-data", "nowhere.jsonl"}, want: 1, wantStderr: "nowhere.jsonl"},
		{name: "serve with unreadable labels", args: []string{"serve", "-evaluations", committedEvaluations, "-data", conversations, "-labels", "nowhere.jsonl"}, want: 1, wantStderr: "nowhere.jsonl"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tt.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			code, _, stderr := runCLI(ctx, tt.args...)
			if code != tt.want {
				t.Fatalf("exit code %d, want %d; stderr:\n%s", code, tt.want, stderr)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("stderr does not mention %q:\n%s", tt.wantStderr, stderr)
			}
		})
	}
}

func TestHelpGoesToStdout(t *testing.T) {
	code, stdout, _ := runCLI(context.Background(), "help")
	if code != 0 || !strings.Contains(stdout, "usage: support-qa") {
		t.Fatalf("code %d, stdout %q", code, stdout)
	}
}

func TestReportFromCommittedExport(t *testing.T) {
	code, stdout, stderr := runCLI(context.Background(), "report", "-evaluations", committedEvaluations)
	if code != 0 {
		t.Fatalf("exit code %d; stderr:\n%s", code, stderr)
	}
	for _, want := range []string{
		"judge claude-opus-5-5 (effort=medium max_tokens=16000): 40 evaluations",
		"Outcomes: scored 40.",
		"Weekly pass rate:",
		"Lowest-scoring conversations:",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("report does not contain %q:\n%s", want, stdout)
		}
	}
	// refund_policy: 15 pass, 20 fail, 5 not applicable.
	if !regexp.MustCompile(`refund_policy\s+43%\s+15\s+20\s+5\s+0`).MatchString(stdout) {
		t.Errorf("refund_policy row is wrong:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(context.Background(), "report", "-json", "-evaluations", committedEvaluations)
	if code != 0 {
		t.Fatalf("-json: exit code %d; stderr:\n%s", code, stderr)
	}
	var rep struct {
		Evaluations int `json:"evaluations"`
		Criteria    map[string]struct {
			Pass int `json:"pass"`
			Fail int `json:"fail"`
		} `json:"criteria"`
	}
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("-json output is not JSON: %v\n%s", err, stdout)
	}
	if rep.Evaluations != 40 || rep.Criteria["refund_policy"].Pass != 15 || rep.Criteria["refund_policy"].Fail != 20 {
		t.Fatalf("-json report = %+v", rep)
	}
}

// asPrompt returns copies of evs as if they were judged with another prompt.
func asPrompt(evs []evaluation.Evaluation, promptID string) []evaluation.Evaluation {
	out := make([]evaluation.Evaluation, len(evs))
	for i, ev := range evs {
		ev.PromptID = promptID
		ev.ID = evaluation.Key(ev.ConversationID, ev.Judge)
		out[i] = ev
	}
	return out
}

func TestReportReadsExactlyOneJudge(t *testing.T) {
	t.Setenv("SUPPORT_QA_MODEL", "") // the default judge model, whatever .env says
	const oldPrompt = "p1-000000000000"
	committed := readEvaluations(t, committedEvaluations)
	stub := asJudge(committed[:3], "stub", "max_tokens=16000")
	highEffort := asJudge(committed[:5], "claude-opus-5-5", "effort=high max_tokens=16000")
	otherRubric := committed[0]
	otherRubric.RubricID = "v0-000000000000"
	otherRubric.ID = evaluation.Key(otherRubric.ConversationID, otherRubric.Judge)

	export := func(groups ...[]evaluation.Evaluation) string {
		var all []evaluation.Evaluation
		for _, g := range groups {
			all = append(all, g...)
		}
		return writeEvaluations(t, all)
	}
	withDefault := export(stub, committed, asPrompt(committed[:7], oldPrompt))
	withoutDefault := export(stub, highEffort)

	tests := []struct {
		name       string
		args       []string
		want       int
		wantStdout string
		wantStderr string
	}{
		{name: "the only judge needs no flags", args: []string{"-evaluations", export(highEffort)}, want: 0, wantStdout: "(effort=high max_tokens=16000): 5 evaluations"},
		{
			// Several judges, one of them the judge 'support-qa judge' runs
			// without flags: that one, and only for the current prompt.
			name: "the default judge among several", args: []string{"-evaluations", withDefault}, want: 0,
			wantStdout: "judge claude-opus-5-5 (effort=medium max_tokens=16000): 40 evaluations",
		},
		{name: "several judges and none is the default", args: []string{"-evaluations", withoutDefault}, want: 1, wantStderr: "2 judges have evaluations"},
		{name: "chosen by model", args: []string{"-evaluations", withDefault, "-model", "stub"}, want: 0, wantStdout: "judge stub (max_tokens=16000): 3 evaluations"},
		{name: "chosen by settings", args: []string{"-evaluations", withoutDefault, "-settings", "effort=high max_tokens=16000"}, want: 0, wantStdout: "5 evaluations"},
		{name: "an older prompt on request", args: []string{"-evaluations", withDefault, "-prompt", oldPrompt}, want: 0, wantStdout: "prompt " + oldPrompt + ", judge claude-opus-5-5 (effort=medium max_tokens=16000): 7 evaluations"},
		{
			name: "only an older prompt in the store", args: []string{"-evaluations", export(asPrompt(committed[:7], oldPrompt))}, want: 1,
			wantStderr: oldPrompt,
		},
		{name: "a choice that matches nothing lists what there is", args: []string{"-evaluations", withDefault, "-model", "gpt"}, want: 1, wantStderr: "claude-opus-5-5"},
		{name: "empty export", args: []string{"-evaluations", export()}, want: 1, wantStderr: "no evaluations"},
		{
			// This build renders rubric v1; it cannot report on another.
			name: "evaluations for another rubric", args: []string{"-evaluations", export([]evaluation.Evaluation{otherRubric})}, want: 1,
			wantStderr: rubric.Current.ID(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(context.Background(), append([]string{"report"}, tt.args...)...)
			if code != tt.want {
				t.Fatalf("exit code %d, want %d; stderr:\n%s", code, tt.want, stderr)
			}
			if !strings.Contains(stdout, tt.wantStdout) || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("want stdout containing %q and stderr containing %q\nstdout:\n%s\nstderr:\n%s", tt.wantStdout, tt.wantStderr, stdout, stderr)
			}
		})
	}
}

func TestExportRoundTrip(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.jsonl")
	if code, _, stderr := runCLI(context.Background(), "export", "-evaluations", committedEvaluations, "-out", out); code != 0 {
		t.Fatalf("exit code %d; stderr:\n%s", code, stderr)
	}
	if got, want := readEvaluations(t, out), readEvaluations(t, committedEvaluations); !reflect.DeepEqual(got, want) {
		t.Fatalf("export changed the evaluations: got %d, want %d", len(got), len(want))
	}

	code, stdout, stderr := runCLI(context.Background(), "export", "-evaluations", committedEvaluations)
	if code != 0 || strings.Count(stdout, "\n") != 40 {
		t.Fatalf("export to stdout: code %d, %d lines; stderr:\n%s", code, strings.Count(stdout, "\n"), stderr)
	}
}

var generatedLine = regexp.MustCompile(`(?m)^\| Generated \|.*\n`)

// TestCommittedCalibrationReportIsCurrent regenerates the calibration
// report from the committed evaluations and reference labels. If it differs
// from reports/calibration-v1.md, the report is stale: run
// 'make calibrate EVALUATIONS=reports/evaluations-v1.jsonl'.
func TestCommittedCalibrationReportIsCurrent(t *testing.T) {
	code, stdout, stderr := runCLI(context.Background(), "calibrate",
		"-evaluations", committedEvaluations, "-labels", referenceLabels,
		"-source", referenceSource, "-data", "data/conversations.jsonl")
	if code != 0 {
		t.Fatalf("exit code %d; stderr:\n%s", code, stderr)
	}
	committed, err := os.ReadFile(committedReport)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(generatedLine.ReplaceAllString(stdout, ""), "\n")
	want := strings.Split(generatedLine.ReplaceAllString(string(committed), ""), "\n")
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Fatalf("reports/calibration-v1.md is stale; first difference, ignoring the Generated row, at line %d:\n regenerated: %s\n   committed: %s", i+1, g, w)
		}
	}
}

func TestCalibrateWritesTheReportFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "nested", "report.md")
	code, stdout, stderr := runCLI(context.Background(), "calibrate",
		"-evaluations", committedEvaluations, "-labels", referenceLabels, "-out", out)
	if code != 0 || stdout != "" {
		t.Fatalf("exit code %d, stdout %q; stderr:\n%s", code, stdout, stderr)
	}
	b, err := os.ReadFile(out)
	if err != nil || !strings.HasPrefix(string(b), "# Calibration report") {
		t.Fatalf("report file: %v\n%s", err, b)
	}
}

// TestREADMEResultsMatchTheData keeps the results table in the README in
// step with the committed evaluations and reference labels.
func TestREADMEResultsMatchTheData(t *testing.T) {
	f, err := os.Open(referenceLabels)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	labels, err := calibration.ReadLabels(f, rubric.Current)
	if err != nil {
		t.Fatal(err)
	}
	res := calibration.Compare(rubric.Current, labels, readEvaluations(t, committedEvaluations))
	doc, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	for _, ca := range res.Criteria {
		k, _ := ca.Confusion.Kappa()
		a, _ := ca.Confusion.Agreement()
		lo, hi, _ := ca.Confusion.AgreementInterval()
		row := fmt.Sprintf("| %s | %d/%d (%.1f%%) | %.1f–%.1f%% | %.2f |",
			ca.CriterionID, ca.Confusion.Agreed(), ca.Confusion.N(), a*100, lo*100, hi*100, k)
		if !bytes.Contains(doc, []byte(row)) {
			t.Errorf("README is missing the row the data gives:\n%s", row)
		}
	}
	mean, _ := res.MacroKappa()
	if want := fmt.Sprintf("| **mean of criteria** | **%d/%d (%.1f%%)** | | **%.2f** |",
		res.Overall.Agreed(), res.Overall.N(), 100*float64(res.Overall.Agreed())/float64(res.Overall.N()), mean); !bytes.Contains(doc, []byte(want)) {
		t.Errorf("README is missing the summary row the data gives:\n%s", want)
	}
}

var listenAddr = regexp.MustCompile(`addr=(\S+)`)

func TestServeFromCommittedExportAndShutDown(t *testing.T) {
	t.Setenv("SUPPORT_QA_LOG_FORMAT", "") // text logs, so the address can be read
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{
			"serve", "-addr", "127.0.0.1:0", "-evaluations", committedEvaluations,
			"-data", conversations, "-labels", referenceLabels, "-source", referenceSource,
		}, stdio{in: strings.NewReader(""), out: &out, err: &errOut})
	}()

	// The command logs the address it listens on.
	var addr string
	for deadline := time.Now().Add(10 * time.Second); addr == ""; {
		if m := listenAddr.FindStringSubmatch(errOut.String()); m != nil {
			addr = m[1]
			break
		}
		select {
		case code := <-done:
			t.Fatalf("serve exited with %d before listening:\n%s", code, errOut.String())
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve never logged its address:\n%s", errOut.String())
		}
	}

	for path, want := range map[string]string{
		"/healthz":                "ok",
		"/":                       "What an AI judge found in 40 support conversations",
		"/conversations/conv-001": `<mark class="fail"`,
		"/trust":                  "195 of 200 verdicts",
		"/api/insights":           `"evaluations": 40`,
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Fatalf("GET %s: status %d, body does not contain %q", path, resp.StatusCode, want)
		}
	}

	cancel() // what SIGTERM does
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serve exited with %d after shutdown:\n%s", code, errOut.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not shut down")
	}
}
