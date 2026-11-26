// Package web serves a small read-only dashboard of scores and trends per
// criterion, plus the same data as JSON.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/insights"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
)

//go:embed dashboard.html
var files embed.FS

var page = template.Must(template.New("dashboard.html").Funcs(template.FuncMap{
	"pct":       pct,
	"sparkline": sparkline,
	"date":      func(t time.Time) string { return t.Format("2 Jan") },
	"mul100":    func(f float64) float64 { return f * 100 },
}).ParseFS(files, "dashboard.html"))

// Lister is the read side of a store.
type Lister interface {
	List(ctx context.Context, f store.Filter) ([]evaluation.Evaluation, error)
}

// Server renders insights for one rubric and judge model.
type Server struct {
	Store      Lister
	Rubric     rubric.Rubric
	JudgeModel string
	Logger     *slog.Logger
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.dashboard)
	mux.HandleFunc("GET /api/insights", s.api)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

func (s *Server) report(ctx context.Context) (insights.Report, error) {
	evs, err := s.Store.List(ctx, store.Filter{RubricID: s.Rubric.ID(), JudgeModel: s.JudgeModel})
	if err != nil {
		return insights.Report{}, err
	}
	return insights.Build(evs, s.Rubric, 8), nil
}

type view struct {
	insights.Report
	RubricID   string
	JudgeModel string
	Criteria   []rubric.Criterion
	Channels   []string
	Topics     []string
	Scored     int
	Unscored   []outcomeCount
}

type outcomeCount struct {
	Outcome evaluation.Outcome
	N       int
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	rep, err := s.report(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := view{
		Report: rep, RubricID: s.Rubric.ID(), JudgeModel: s.JudgeModel, Criteria: s.Rubric.Criteria,
		Channels: insights.SortedKeys(rep.ByChannel), Topics: insights.SortedKeys(rep.ByTopic),
		Scored: rep.Outcomes[evaluation.OutcomeScored],
	}
	for _, o := range evaluation.Outcomes {
		if n := rep.Outcomes[o]; o != evaluation.OutcomeScored && n > 0 {
			v.Unscored = append(v.Unscored, outcomeCount{Outcome: o, N: n})
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Execute(w, v); err != nil {
		s.Logger.Error("render dashboard", "err", err)
	}
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	rep, err := s.report(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		s.Logger.Error("encode insights", "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Logger.Error("load insights", "path", r.URL.Path, "err", err)
	http.Error(w, "could not load evaluations", http.StatusInternalServerError)
}

func pct(t insights.Tally) string {
	rate, ok := t.PassRate()
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", rate*100)
}

// sparkline draws weekly pass rates for one criterion as inline SVG. Weeks
// where the criterion never applied leave a gap rather than a fake zero.
func sparkline(weeks []insights.Week, criterionID string) template.HTML {
	const w, h, pad = 160.0, 36.0, 3.0
	if len(weeks) == 0 {
		return ""
	}
	step := 0.0
	if len(weeks) > 1 {
		step = (w - 2*pad) / float64(len(weeks)-1)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="spark" viewBox="0 0 %.0f %.0f" role="img" aria-label="weekly pass rate">`, w, h)
	// Faint lines at 100% and 0% give the trend a fixed scale.
	fmt.Fprintf(&b, `<line x1="0" y1="%.1f" x2="%.0f" y2="%.1f"/><line x1="0" y1="%.1f" x2="%.0f" y2="%.1f"/>`, pad, w, pad, h-pad, w, h-pad)
	var path strings.Builder
	pen := false
	for i, wk := range weeks {
		rate, ok := wk.Criteria[criterionID].PassRate()
		if !ok {
			pen = false
			continue
		}
		x := pad + float64(i)*step
		y := pad + (1-rate)*(h-2*pad)
		if pen {
			fmt.Fprintf(&path, " L%.1f %.1f", x, y)
		} else {
			fmt.Fprintf(&path, " M%.1f %.1f", x, y)
			pen = true
		}
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="2"><title>%s: %.0f%%</title></circle>`, x, y, wk.Start.Format("2 Jan"), rate*100)
	}
	fmt.Fprintf(&b, `<path d="%s"/></svg>`, strings.TrimSpace(path.String()))
	return template.HTML(b.String()) //nolint:gosec // built only from numbers and formatted dates
}
