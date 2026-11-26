package web

import (
	"cmp"
	"slices"

	"github.com/nikolaiht/support-qa/internal/judge"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// use says which criterion a quote was evidence for, and with what verdict.
type use struct {
	Criterion string // the criterion's title
	Verdict   rubric.Verdict
}

// Word is the verdict in plain words, for the tooltip on a marked passage.
func (u use) Word() string { return verdictWord(u.Verdict) }

// quote is a piece of evidence to mark in a turn.
type quote struct {
	Text string
	Use  use
}

// segment is a stretch of a turn's text. A stretch that was quoted as
// evidence carries what it was used for.
type segment struct {
	Text string
	Uses []use
}

// Kind names how a segment is drawn: by its verdict when the uses agree,
// "mixed" when the same words support different verdicts, and "" for text
// that was not quoted.
func (s segment) Kind() string {
	if len(s.Uses) == 0 {
		return ""
	}
	verdict := s.Uses[0].Verdict
	for _, u := range s.Uses[1:] {
		if u.Verdict != verdict {
			return "mixed"
		}
	}
	switch verdict {
	case rubric.Pass:
		return "pass"
	case rubric.Fail:
		return "fail"
	default:
		return "neutral"
	}
}

// markQuotes splits a turn's text into segments, so that every quote found
// in it can be highlighted. Quotes are located exactly as evidence
// verification locates them. They may overlap or coincide: each segment
// lists every use that covers it, in the order the quotes were given. A
// quote that is not in the text marks nothing.
func markQuotes(text string, quotes []quote) []segment {
	type span struct {
		start, end int
		use        use
	}
	var spans []span
	cuts := []int{0, len(text)}
	for _, q := range quotes {
		start, end, ok := judge.Locate(text, q.Text)
		if !ok {
			continue
		}
		spans = append(spans, span{start, end, q.Use})
		cuts = append(cuts, start, end)
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	var out []segment
	for i := 0; i+1 < len(cuts); i++ {
		seg := segment{Text: text[cuts[i]:cuts[i+1]]}
		for _, sp := range spans {
			if sp.start <= cuts[i] && cuts[i+1] <= sp.end {
				seg.Uses = append(seg.Uses, sp.use)
			}
		}
		out = append(out, seg)
	}
	return out
}

// usesOf lists each distinct use among the segments once, ordered by
// criterion, for the caption under a turn.
func usesOf(segments []segment) []use {
	var out []use
	for _, s := range segments {
		for _, u := range s.Uses {
			if !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b use) int { return cmp.Compare(a.Criterion, b.Criterion) })
	return out
}
