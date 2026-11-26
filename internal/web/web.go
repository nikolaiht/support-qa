// Package web serves the dashboard: what the judge found across the
// conversations, each judged conversation with its evidence marked in the
// transcript, and how far the judge can be trusted. Pages are rendered on
// the server with html/template and need no JavaScript. The overview's
// numbers are also available as JSON.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"log/slog"
	"net/http"

	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/insights"
	"github.com/nikolaiht/support-qa/internal/rubric"
	"github.com/nikolaiht/support-qa/internal/store"
)

//go:embed templates static
var files embed.FS

// pages holds one template set per page: the shared layout plus the page.
var pages = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, name := range []string{"overview", "conversation", "trust"} {
		out[name] = template.Must(template.New("layout.html").ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	return out
}()

// Reader is the read side of a store.
type Reader interface {
	List(ctx context.Context, f store.Filter) ([]evaluation.Evaluation, error)
	Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error)
}

// Server renders one judge's evaluations of a set of conversations.
type Server struct {
	Store  Reader
	Rubric rubric.Rubric
	Judge  evaluation.Judge
	// Conversations are the transcripts the evaluations refer to.
	Conversations []conversation.Conversation
	// Reference holds the labels the judge is compared with on the trust
	// page, and ReferenceSource says how they were made. Without labels the
	// page explains how to add them.
	Reference       []calibration.Label
	ReferenceSource string
	// About is one sentence on what the data is, shown on every page.
	About  string
	Logger *slog.Logger
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.overview)
	mux.HandleFunc("GET /conversations/{id}", s.conversation)
	mux.HandleFunc("GET /trust", s.trust)
	mux.HandleFunc("GET /api/insights", s.api)
	mux.Handle("GET /static/", http.FileServerFS(files))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	evs, err := s.Store.List(r.Context(), store.ForJudge(s.Judge))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, "overview", s.overviewView(evs))
}

func (s *Server) conversation(w http.ResponseWriter, r *http.Request) {
	i := s.find(r.PathValue("id"))
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	ev, judged, err := s.Store.Get(r.Context(), evaluation.Key(s.Conversations[i].ID, s.Judge))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, "conversation", s.conversationView(i, ev, judged))
}

func (s *Server) trust(w http.ResponseWriter, r *http.Request) {
	evs, err := s.Store.List(r.Context(), store.ForJudge(s.Judge))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, "trust", s.trustView(evs))
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	evs, err := s.Store.List(r.Context(), store.ForJudge(s.Judge))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(insights.Build(evs, coachingLimit)); err != nil {
		s.Logger.Error("encode insights", "err", err)
	}
}

// render executes the page into a buffer first, so a template error becomes
// a 500 instead of half a page with status 200.
func (s *Server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := pages[name].Execute(&buf, data); err != nil {
		s.Logger.Error("render page", "page", name, "err", err)
		http.Error(w, "could not render the page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Logger.Error("load evaluations", "path", r.URL.Path, "err", err)
	http.Error(w, "could not load evaluations", http.StatusInternalServerError)
}

// find returns the index of the conversation with the given id, or -1.
func (s *Server) find(id string) int {
	for i, c := range s.Conversations {
		if c.ID == id {
			return i
		}
	}
	return -1
}
