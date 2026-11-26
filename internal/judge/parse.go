package judge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/evaluation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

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
//
// The answer is read one object at a time with object, which is strict where
// decoding into structs is lenient: encoding/json keeps the last of two
// equal keys and matches field names regardless of case, so it would accept
// an answer that gives a criterion, or a verdict, twice.
func parseResponse(text string, r rubric.Rubric) ([]evaluation.Finding, string, error) {
	top, err := object([]byte(text), "criteria", "coaching_note")
	if err != nil {
		return nil, "", invalid("%v", err)
	}
	rawCriteria, err := member[json.RawMessage](top, "criteria")
	if err != nil {
		return nil, "", invalid("%v", err)
	}
	note, err := member[string](top, "coaching_note")
	if err != nil {
		return nil, "", invalid("%v", err)
	}
	// Criteria are keyed by id: any key is read here and checked against
	// the rubric below.
	criteria, err := object(rawCriteria)
	if err != nil {
		return nil, "", invalid("criteria: %v", err)
	}

	var unknown []string
	for id := range criteria {
		if _, ok := r.Criterion(id); !ok {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, "", invalid("unknown criteria: %s", strings.Join(unknown, ", "))
	}

	findings := make([]evaluation.Finding, 0, len(r.Criteria))
	for _, c := range r.Criteria {
		raw, ok := criteria[c.ID]
		if !ok {
			return nil, "", invalid("missing criterion %s", c.ID)
		}
		f, err := parseFinding(raw, c)
		if err != nil {
			return nil, "", invalid("%s: %v", c.ID, err)
		}
		findings = append(findings, f)
	}
	return findings, strings.TrimSpace(note), nil
}

func parseFinding(raw json.RawMessage, c rubric.Criterion) (evaluation.Finding, error) {
	fields, err := object(raw, "verdict", "rationale", "evidence")
	if err != nil {
		return evaluation.Finding{}, err
	}
	verdict, err := member[rubric.Verdict](fields, "verdict")
	switch {
	case err != nil:
		return evaluation.Finding{}, err
	case !verdict.Valid():
		return evaluation.Finding{}, fmt.Errorf("invalid verdict %q", verdict)
	case verdict == rubric.NotApplicable && !c.AllowsNotApplicable():
		return evaluation.Finding{}, errors.New("not_applicable is not allowed")
	}
	rationale, err := member[string](fields, "rationale")
	if err != nil {
		return evaluation.Finding{}, err
	}
	if rationale = strings.TrimSpace(rationale); rationale == "" {
		return evaluation.Finding{}, errors.New("missing rationale")
	}
	items, err := member[[]json.RawMessage](fields, "evidence")
	if err != nil {
		return evaluation.Finding{}, err
	}
	f := evaluation.Finding{
		CriterionID: c.ID,
		Verdict:     verdict,
		Rationale:   rationale,
		Evidence:    make([]evaluation.Evidence, 0, len(items)),
	}
	for i, item := range items {
		e, err := parseEvidence(item)
		if err != nil {
			return evaluation.Finding{}, fmt.Errorf("evidence %d: %w", i, err)
		}
		f.Evidence = append(f.Evidence, e)
	}
	return f, nil
}

func parseEvidence(raw json.RawMessage) (evaluation.Evidence, error) {
	fields, err := object(raw, "turn", "quote")
	if err != nil {
		return evaluation.Evidence{}, err
	}
	turn, err := member[int](fields, "turn")
	if err != nil {
		return evaluation.Evidence{}, err
	}
	quote, err := member[string](fields, "quote")
	if err != nil {
		return evaluation.Evidence{}, err
	}
	return evaluation.Evidence{Turn: turn, Quote: quote}, nil
}

// object reads one JSON object into its members. A repeated key, a key
// outside allowed (compared exactly, case included) and anything after the
// closing brace are errors. Without allowed, any key is accepted.
func object(raw []byte, allowed ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	switch tok, err := dec.Token(); {
	case err != nil:
		return nil, fmt.Errorf("malformed json: %w", err)
	case tok != json.Delim('{'):
		return nil, errors.New("not a json object")
	}
	members := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("malformed json: %w", err)
		}
		key, _ := tok.(string) // an object key is always a string
		if _, repeated := members[key]; repeated {
			return nil, fmt.Errorf("duplicate key %q", key)
		}
		if len(allowed) > 0 && !slices.Contains(allowed, key) {
			return nil, fmt.Errorf("unknown field %q", key)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("malformed json: %w", err)
		}
		members[key] = value
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, fmt.Errorf("malformed json: %w", err)
	}
	switch _, err := dec.Token(); {
	case errors.Is(err, io.EOF):
		return members, nil
	case err != nil:
		return nil, fmt.Errorf("malformed json: %w", err)
	default:
		return nil, errors.New("trailing data after json object")
	}
}

// member decodes a required member of an object. JSON null counts as
// missing.
func member[T any](obj map[string]json.RawMessage, key string) (T, error) {
	var v T
	raw, ok := obj[key]
	if !ok || string(raw) == "null" {
		return v, fmt.Errorf("missing %s", key)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, fmt.Errorf("%s: %w", key, err)
	}
	return v, nil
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
