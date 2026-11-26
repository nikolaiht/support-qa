package judge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

type rawEvidence struct {
	Turn  *int    `json:"turn"`
	Quote *string `json:"quote"`
}

type rawFinding struct {
	Verdict   *rubric.Verdict `json:"verdict"`
	Rationale *string         `json:"rationale"`
	Evidence  *[]rawEvidence  `json:"evidence"`
}

type rawResponse struct {
	Criteria     map[string]rawFinding `json:"criteria"`
	CoachingNote *string               `json:"coaching_note"`
}

// errInvalid wraps every schema violation, so callers can tell a bad answer
// from other failures.
var errInvalid = errors.New("invalid judge response")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalid, fmt.Sprintf(format, args...))
}

// parseResponse validates the model's answer against the rubric. It never
// trusts the provider's constrained decoding: a provider without structured
// outputs, a schema bug or a model regression all end here as a named
// invalid response instead of a score.
func parseResponse(text string, r rubric.Rubric) ([]evaluation.Finding, string, error) {
	// encoding/json keeps the last of duplicate keys silently; a judge that
	// answers a criterion twice has not answered it.
	if err := rejectDuplicateKeys(text); err != nil {
		return nil, "", invalid("%v", err)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var raw rawResponse
	if err := dec.Decode(&raw); err != nil {
		return nil, "", invalid("malformed json: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, "", invalid("trailing data after json object")
	}
	if raw.Criteria == nil {
		return nil, "", invalid("missing criteria")
	}
	if raw.CoachingNote == nil {
		return nil, "", invalid("missing coaching_note")
	}

	var unknown []string
	for id := range raw.Criteria {
		if _, ok := r.Criterion(id); !ok {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, "", invalid("unknown criteria: %s", strings.Join(unknown, ", "))
	}

	findings := make([]evaluation.Finding, 0, len(r.Criteria))
	for _, c := range r.Criteria {
		rf, ok := raw.Criteria[c.ID]
		if !ok {
			return nil, "", invalid("missing criterion %s", c.ID)
		}
		switch {
		case rf.Verdict == nil:
			return nil, "", invalid("%s: missing verdict", c.ID)
		case !rf.Verdict.Valid():
			return nil, "", invalid("%s: invalid verdict %q", c.ID, *rf.Verdict)
		case *rf.Verdict == rubric.NotApplicable && !c.AllowsNotApplicable():
			return nil, "", invalid("%s: not_applicable is not allowed", c.ID)
		case rf.Rationale == nil || strings.TrimSpace(*rf.Rationale) == "":
			return nil, "", invalid("%s: missing rationale", c.ID)
		case rf.Evidence == nil:
			return nil, "", invalid("%s: missing evidence", c.ID)
		}
		f := evaluation.Finding{
			CriterionID: c.ID,
			Verdict:     *rf.Verdict,
			Rationale:   strings.TrimSpace(*rf.Rationale),
			Evidence:    make([]evaluation.Evidence, 0, len(*rf.Evidence)),
		}
		for i, e := range *rf.Evidence {
			if e.Turn == nil || e.Quote == nil {
				return nil, "", invalid("%s: evidence %d needs turn and quote", c.ID, i)
			}
			f.Evidence = append(f.Evidence, evaluation.Evidence{Turn: *e.Turn, Quote: *e.Quote})
		}
		findings = append(findings, f)
	}
	return findings, strings.TrimSpace(*raw.CoachingNote), nil
}

// rejectDuplicateKeys walks the token stream and fails on any object that
// repeats a key, at any depth.
func rejectDuplicateKeys(text string) error {
	dec := json.NewDecoder(strings.NewReader(text))
	type frame struct {
		object    bool
		expectKey bool
		keys      map[string]bool
	}
	var stack []*frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("malformed json: %w", err)
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				if top != nil && top.object {
					top.expectKey = true // the container is this key's value
				}
				stack = append(stack, &frame{object: d == '{', expectKey: d == '{', keys: map[string]bool{}})
			case '}', ']':
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if top == nil || !top.object {
			continue
		}
		if top.expectKey {
			key, _ := tok.(string)
			if top.keys[key] {
				return fmt.Errorf("duplicate key %q", key)
			}
			top.keys[key] = true
			top.expectKey = false
			continue
		}
		top.expectKey = true // a scalar value; the next token is a key
	}
}

// minQuoteWords keeps evidence meaningful: a one-word quote such as "yes"
// can be found in almost any conversation and proves nothing.
const minQuoteWords = 2

// verifyEvidence checks every quote against the transcript. There are two
// kinds of bad evidence, handled differently:
//
//   - Integrity failures (the quote is not verbatim in the cited turn, the
//     turn does not exist, or the speaker is not allowed) discard the whole
//     finding: the rationale was built on something the conversation does
//     not say.
//   - Weak quotes (verbatim, but shorter than minQuoteWords, such as a
//     customer's "no") prove nothing on their own. They are set aside in
//     IgnoredEvidence and the finding stands on its remaining quotes.
//
// Pass and fail verdicts need at least one strong quote; not_applicable
// needs none. A discarded finding is kept with its reason and excluded from
// scores, so the failure stays visible.
func verifyEvidence(f evaluation.Finding, c rubric.Criterion, conv conversation.Conversation) evaluation.Finding {
	discard := func(reason string) evaluation.Finding {
		f.Status = evaluation.FindingDiscarded
		f.DiscardReason = reason
		return f
	}
	strong := make([]evaluation.Evidence, 0, len(f.Evidence))
	var weak []evaluation.Evidence
	for _, e := range f.Evidence {
		if e.Turn < 0 || e.Turn >= len(conv.Turns) {
			return discard(evaluation.DiscardTurnOutOfRange)
		}
		turn := conv.Turns[e.Turn]
		if c.EvidenceFrom != "" && turn.Speaker != c.EvidenceFrom {
			return discard(evaluation.DiscardWrongSpeaker)
		}
		quote := normalize(e.Quote)
		if quote == "" || !containsWords(normalize(turn.Text), quote) {
			return discard(evaluation.DiscardQuoteNotFound)
		}
		if len(strings.Fields(quote)) < minQuoteWords {
			weak = append(weak, e)
			continue
		}
		strong = append(strong, e)
	}
	f.Evidence, f.IgnoredEvidence = strong, weak
	if f.Verdict != rubric.NotApplicable && len(strong) == 0 {
		if len(weak) > 0 {
			return discard(evaluation.DiscardQuoteTooShort)
		}
		return discard(evaluation.DiscardNoEvidence)
	}
	f.Status = evaluation.FindingAccepted
	return f
}

// containsWords reports whether quote occurs in text starting and ending at
// word boundaries, so "able to offer a refund" does not match inside
// "unable to offer a refund". Every occurrence is tried.
func containsWords(text, quote string) bool {
	for from := 0; from <= len(text)-len(quote); {
		i := strings.Index(text[from:], quote)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(quote)
		if boundaryBefore(text, start, quote) && boundaryAfter(text, end, quote) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		from = start + size
	}
	return false
}

// A quote that itself starts (ends) with punctuation is already anchored;
// otherwise the neighbouring rune must not be a letter or digit.
func boundaryBefore(text string, start int, quote string) bool {
	first, _ := utf8.DecodeRuneInString(quote)
	if !isWordRune(first) || start == 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(text[:start])
	return !isWordRune(prev)
}

func boundaryAfter(text string, end int, quote string) bool {
	last, _ := utf8.DecodeLastRuneInString(quote)
	if !isWordRune(last) || end == len(text) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(text[end:])
	return !isWordRune(next)
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// normalize makes the verbatim check robust to differences a model cannot
// see or control: runs of whitespace and typographic quote characters. It is
// deliberately case- and punctuation-sensitive otherwise.
func normalize(s string) string {
	s = typographic.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

var typographic = strings.NewReplacer(
	"‘", "'", "’", "'", "“", `"`, "”", `"`,
	" ", " ", "–", "-", "—", "-",
)

// truncate keeps stored error details bounded.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
