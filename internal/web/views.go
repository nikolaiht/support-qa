package web

import (
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/nikolaiht/support-qa/internal/calibration"
	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/insights"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// coachingLimit is how many of the lowest-scoring conversations the
// overview lists.
const coachingLimit = 5

// The views below hold everything a page shows, already worded and
// formatted. The templates only lay it out.

// page is what the shared layout needs.
type page struct {
	Title  string
	Active string // the navigation entry to mark, if any
	About  string
	Judge  evaluation.Judge
}

func (s *Server) page(title, active string) page {
	return page{Title: title, Active: active, About: s.About, Judge: s.Judge}
}

type overviewView struct {
	page
	Judged, Scored, Unscored int
	MeanScore                string
	Questions                int
	Example                  *example
	Criteria                 []criterionRow
	Weakest                  []conversationRow
	All                      []conversationRow
	Breakdowns               []breakdown
}

// example is one finding shown in place, as the overview's opening.
type example struct {
	ID, Heading string
	Turns       []turnView
	Finding     findingView
}

type criterionRow struct {
	Title, Question                 string
	Pass, Applicable, NotApplicable int
	Discarded                       int
	Rate                            string
	Percent                         float64 // pass rate, 0 to 100, for the bar
	Trend                           template.HTML
}

type conversationRow struct {
	ID, Heading, When string
	Score             string   // "3 of 5", or "" when there is no score
	Status            string   // why there is no score
	Failed            []string // titles of the criteria that failed
	Note              string
}

// breakdown is the pass rate per criterion for each value of one dimension.
type breakdown struct {
	Name    string
	Columns []string
	Rows    []breakdownRow
}

type breakdownRow struct {
	Label string
	Rates []string
}

type conversationView struct {
	page
	ID, Heading, When string
	Score             string
	Status, Detail    string // set when there is no score
	Note              string
	Turns             []turnView
	Findings          []findingView
	Prev, Next        *conversationRow
}

type turnView struct {
	Index    int
	Speaker  string
	Agent    bool
	Segments []segment
	Uses     []useView
}

type useView struct {
	Criterion, Verdict, Kind string
}

type findingView struct {
	Title, Question string
	Verdict         string // "Passed", "Failed", "Did not apply"
	Kind            string // pass, fail, neutral or discarded
	Rationale       string
	Evidence        []evaluation.Evidence
	Turns           []int  // the turns quoted, each once, in the order first quoted
	Base            string // prefix for links to turns: the conversation's page, or "" on that page
	Ignored         []evaluation.Evidence
	ThrownOut       string // why the verdict does not count, or ""
	Reference       string // the reference verdict, when it differs
}

type trustView struct {
	page
	HasReference         bool
	Source               string
	Agreed, Pairs        int
	Compared             int
	Rows                 []trustRow
	MeanKappa            string
	Disagreements        []disagreementRow
	Discarded, NotScored int
	ThrownOut            string // a sentence on verdicts that were thrown out
}

type trustRow struct {
	Title         string
	Agreed, Pairs int
	Rate          string
	Low, High     string
	// Chart geometry, in percent of the track.
	Percent, LowX, HighX float64
	Kappa                string
}

type disagreementRow struct {
	ID, Heading, Criterion string
	Reference, Judge       string
	Rationale              string
}

func (s *Server) overviewView(evs []evaluation.Evaluation) overviewView {
	rep := insights.Build(evs, coachingLimit)
	byConversation := make(map[string]evaluation.Evaluation, len(evs))
	for _, ev := range evs {
		byConversation[ev.ConversationID] = ev
	}
	scored := rep.Outcomes[evaluation.OutcomeScored]
	v := overviewView{
		page:   s.page("What the judge found", "overview"),
		Judged: rep.Evaluations, Scored: scored, Unscored: rep.Evaluations - scored,
		MeanScore: percent(rep.MeanScore), Questions: len(s.Rubric.Criteria),
	}
	for _, c := range s.Rubric.Criteria {
		t := rep.Criteria[c.ID]
		row := criterionRow{
			Title: c.Title, Question: c.Question,
			Pass: t.Pass, Applicable: t.Applicable(), NotApplicable: t.NotApplicable, Discarded: t.Discarded,
			Rate: "–", Trend: sparkline(rep.Weeks, c.ID),
		}
		if rate, ok := t.PassRate(); ok {
			row.Rate, row.Percent = percent(rate), rate*100
		}
		v.Criteria = append(v.Criteria, row)
	}
	for _, c := range s.Conversations {
		ev, judged := byConversation[c.ID]
		v.All = append(v.All, s.row(c, ev, judged))
	}
	for _, coach := range rep.Coaching {
		if i := s.find(coach.ConversationID); i >= 0 {
			v.Weakest = append(v.Weakest, s.row(s.Conversations[i], byConversation[coach.ConversationID], true))
		}
	}
	if len(v.Weakest) > 0 {
		c := s.Conversations[s.find(v.Weakest[0].ID)]
		v.Example = s.example(c, byConversation[c.ID])
	}
	v.Breakdowns = []breakdown{
		s.breakdown("Channel", rep.ByChannel),
		s.breakdown("Topic", rep.ByTopic),
	}
	return v
}

// example picks the first failed finding of a conversation and shows its
// first quote where it was said, with the turn before it for context.
func (s *Server) example(c conversation.Conversation, ev evaluation.Evaluation) *example {
	for _, f := range ev.Findings {
		if !f.Counts() || f.Verdict != rubric.Fail || len(f.Evidence) == 0 {
			continue
		}
		crit, _ := s.Rubric.Criterion(f.CriterionID)
		at := f.Evidence[0].Turn
		only := []evaluation.Finding{f}
		ex := &example{ID: c.ID, Heading: heading(c), Finding: s.finding(crit, f, nil, "/conversations/"+c.ID)}
		for i := max(0, at-1); i <= at && i < len(c.Turns); i++ {
			ex.Turns = append(ex.Turns, s.turn(c, i, only))
		}
		return ex
	}
	return nil
}

func (s *Server) breakdown(name string, by map[string]map[string]insights.Tally) breakdown {
	b := breakdown{Name: name}
	for _, c := range s.Rubric.Criteria {
		b.Columns = append(b.Columns, c.Title)
	}
	for _, key := range insights.SortedKeys(by) {
		row := breakdownRow{Label: sentence(key)}
		for _, c := range s.Rubric.Criteria {
			rate := "–"
			if r, ok := by[key][c.ID].PassRate(); ok {
				rate = percent(r)
			}
			row.Rates = append(row.Rates, rate)
		}
		b.Rows = append(b.Rows, row)
	}
	return b
}

// row summarises one conversation for a list.
func (s *Server) row(c conversation.Conversation, ev evaluation.Evaluation, judged bool) conversationRow {
	r := conversationRow{ID: c.ID, Heading: heading(c), When: day(c.StartedAt), Note: ev.CoachingNote}
	switch {
	case !judged:
		r.Status = "Not judged"
	case ev.Outcome != evaluation.OutcomeScored:
		r.Status = "Could not be scored"
	default:
		r.Score = score(ev)
		for _, f := range ev.Findings {
			if f.Counts() && f.Verdict == rubric.Fail {
				if crit, ok := s.Rubric.Criterion(f.CriterionID); ok {
					r.Failed = append(r.Failed, crit.Title)
				}
			}
		}
	}
	return r
}

func (s *Server) conversationView(i int, ev evaluation.Evaluation, judged bool) conversationView {
	c := s.Conversations[i]
	v := conversationView{
		page: s.page(heading(c), ""),
		ID:   c.ID, Heading: heading(c), When: day(c.StartedAt), Note: ev.CoachingNote,
	}
	switch {
	case !judged:
		v.Status = "This conversation has not been judged yet."
	case ev.Outcome != evaluation.OutcomeScored:
		v.Status, v.Detail = unscored(ev.Outcome), ev.OutcomeDetail
	default:
		v.Score = score(ev)
	}
	for t := range c.Turns {
		v.Turns = append(v.Turns, s.turn(c, t, ev.Findings))
	}
	reference := s.reference(c.ID)
	for _, f := range ev.Findings {
		if crit, ok := s.Rubric.Criterion(f.CriterionID); ok {
			v.Findings = append(v.Findings, s.finding(crit, f, reference, ""))
		}
	}
	if i > 0 {
		v.Prev = &conversationRow{ID: s.Conversations[i-1].ID, Heading: heading(s.Conversations[i-1])}
	}
	if i+1 < len(s.Conversations) {
		v.Next = &conversationRow{ID: s.Conversations[i+1].ID, Heading: heading(s.Conversations[i+1])}
	}
	return v
}

// turn renders one turn with the quotes that the given findings rest on.
// Only quotes that passed verification are marked: a quote from a finding
// that was thrown out, or one set aside as too short, proves nothing.
func (s *Server) turn(c conversation.Conversation, index int, findings []evaluation.Finding) turnView {
	t := c.Turns[index]
	var quotes []quote
	for _, f := range findings {
		if !f.Counts() {
			continue
		}
		crit, _ := s.Rubric.Criterion(f.CriterionID)
		for _, e := range f.Evidence {
			if e.Turn == index {
				quotes = append(quotes, quote{Text: e.Quote, Use: use{Criterion: crit.Title, Verdict: f.Verdict}})
			}
		}
	}
	v := turnView{
		Index: index, Speaker: sentence(string(t.Speaker)), Agent: t.Speaker == conversation.SpeakerAgent,
		Segments: markQuotes(t.Text, quotes),
	}
	for _, u := range usesOf(v.Segments) {
		v.Uses = append(v.Uses, useView{Criterion: u.Criterion, Verdict: verdictWord(u.Verdict), Kind: segment{Uses: []use{u}}.Kind()})
	}
	return v
}

// finding words one verdict. base prefixes its links to turns.
func (s *Server) finding(crit rubric.Criterion, f evaluation.Finding, reference map[string]rubric.Verdict, base string) findingView {
	v := findingView{
		Title: crit.Title, Question: crit.Question,
		Verdict: sentence(verdictWord(f.Verdict)), Kind: segment{Uses: []use{{Verdict: f.Verdict}}}.Kind(),
		Rationale: f.Rationale, Evidence: f.Evidence, Ignored: f.IgnoredEvidence, Base: base,
	}
	for _, e := range f.Evidence {
		if !slices.Contains(v.Turns, e.Turn) {
			v.Turns = append(v.Turns, e.Turn)
		}
	}
	if !f.Counts() {
		v.Kind, v.ThrownOut = "discarded", discardReason(f.DiscardReason)
		return v
	}
	if ref, ok := reference[crit.ID]; ok && ref != f.Verdict {
		v.Reference = verdictWord(ref)
	}
	return v
}

// reference returns the reference verdicts for a conversation, if any.
func (s *Server) reference(conversationID string) map[string]rubric.Verdict {
	for _, l := range s.Reference {
		if l.ConversationID == conversationID {
			return l.Verdicts
		}
	}
	return nil
}

func (s *Server) trustView(evs []evaluation.Evaluation) trustView {
	v := trustView{page: s.page("How far to trust it", "trust"), Source: s.ReferenceSource}
	if len(s.Reference) == 0 {
		return v
	}
	res := calibration.Compare(s.Rubric, s.Reference, evs)
	v.HasReference = true
	v.Agreed, v.Pairs, v.Compared = res.Overall.Agreed(), res.Overall.N(), res.Compared
	v.NotScored = res.Labeled - res.Compared
	for _, ca := range res.Criteria {
		crit, _ := s.Rubric.Criterion(ca.CriterionID)
		v.Discarded += ca.Discarded
		row := trustRow{Title: crit.Title, Agreed: ca.Confusion.Agreed(), Pairs: ca.Confusion.N(), Rate: "–", Kappa: "not defined"}
		if rate, ok := ca.Confusion.Agreement(); ok {
			lo, hi, _ := ca.Confusion.AgreementInterval()
			row.Rate, row.Percent = fmt.Sprintf("%.1f%%", rate*100), rate*100
			row.Low, row.High = fmt.Sprintf("%.0f%%", lo*100), fmt.Sprintf("%.0f%%", hi*100)
			row.LowX, row.HighX = lo*100, hi*100
		}
		if k, ok := ca.Confusion.Kappa(); ok {
			row.Kappa = fmt.Sprintf("%.2f", k)
		}
		v.Rows = append(v.Rows, row)
	}
	if mean, n := res.MacroKappa(); n > 0 {
		v.MeanKappa = fmt.Sprintf("%.2f", mean)
	}
	switch v.Discarded {
	case 0:
		v.ThrownOut = "No verdict was thrown out for a quote that did not check out."
	case 1:
		v.ThrownOut = "1 verdict was thrown out because its quote did not check out. It is counted nowhere above."
	default:
		v.ThrownOut = fmt.Sprintf("%d verdicts were thrown out because their quotes did not check out. They are counted nowhere above.", v.Discarded)
	}
	for _, d := range res.Disagreements {
		crit, _ := s.Rubric.Criterion(d.CriterionID)
		row := disagreementRow{
			ID: d.ConversationID, Heading: d.ConversationID, Criterion: crit.Title,
			Reference: verdictWord(d.Human), Judge: verdictWord(d.Judge), Rationale: d.Rationale,
		}
		if i := s.find(d.ConversationID); i >= 0 {
			row.Heading = heading(s.Conversations[i])
		}
		v.Disagreements = append(v.Disagreements, row)
	}
	return v
}

// score words a conversation's score as passed out of applicable criteria.
func score(ev evaluation.Evaluation) string {
	var pass, applicable int
	for _, f := range ev.Findings {
		if !f.Counts() || f.Verdict == rubric.NotApplicable {
			continue
		}
		applicable++
		if f.Verdict == rubric.Pass {
			pass++
		}
	}
	return fmt.Sprintf("%d of %d", pass, applicable)
}

func percent(share float64) string { return fmt.Sprintf("%.0f%%", share*100) }

func day(t time.Time) string { return t.Format("2 January 2006") }

// heading names a conversation by what it was about and how it came in.
func heading(c conversation.Conversation) string {
	return fmt.Sprintf("%s, by %s", sentence(c.Topic), c.Channel)
}

// sentence turns an identifier such as "late_delivery" into "Late delivery".
func sentence(id string) string {
	words := strings.ReplaceAll(id, "_", " ")
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

func verdictWord(v rubric.Verdict) string {
	switch v {
	case rubric.Pass:
		return "passed"
	case rubric.Fail:
		return "failed"
	default:
		return "did not apply"
	}
}

func unscored(o evaluation.Outcome) string {
	switch o {
	case evaluation.OutcomeInvalidResponse:
		return "This conversation could not be scored: the judge's answer did not follow the required format."
	case evaluation.OutcomeRefused:
		return "This conversation could not be scored: the model declined to judge it."
	case evaluation.OutcomeTruncated:
		return "This conversation could not be scored: the judge's answer was cut off before it was complete."
	default:
		return "This conversation could not be scored: the model could not be reached."
	}
}

func discardReason(reason string) string {
	switch reason {
	case evaluation.DiscardQuoteNotFound:
		return "the quote is not in the turn it points to"
	case evaluation.DiscardTurnOutOfRange:
		return "it points to a turn that does not exist"
	case evaluation.DiscardWrongSpeaker:
		return "it quotes the customer where the agent's own words are required"
	case evaluation.DiscardQuoteTooShort:
		return "its only quote is too short to prove anything"
	default:
		return "it gives no quote"
	}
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
	fmt.Fprintf(&b, `<svg class="spark" viewBox="0 0 %.0f %.0f" role="img" aria-label="pass rate week by week">`, w, h)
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
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="2"><title>week of %s: %.0f%%</title></circle>`, x, y, wk.Start.Format("2 January"), rate*100)
	}
	fmt.Fprintf(&b, `<path d="%s"/></svg>`, strings.TrimSpace(path.String()))
	return template.HTML(b.String()) //nolint:gosec // built only from numbers and formatted dates
}
