// Package calibration measures how well the LLM judge agrees with a human
// labeler on the same conversations, and provides the interactive labeling
// session that produces the human labels.
package calibration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nikolaiht/support-qa/internal/rubric"
)

// Label is one human judgement of one conversation against a rubric
// version. Labels are tied to the rubric version, not its fingerprint: the
// fingerprint pin guarantees a version's meaning never changes.
type Label struct {
	ConversationID string                    `json:"conversation_id"`
	RubricVersion  string                    `json:"rubric_version"`
	Labeler        string                    `json:"labeler"`
	Verdicts       map[string]rubric.Verdict `json:"verdicts"`
	Note           string                    `json:"note,omitempty"`
	LabeledAt      time.Time                 `json:"labeled_at"`
}

// Validate checks a label against the rubric it claims to use.
func (l Label) Validate(r rubric.Rubric) error {
	if l.RubricVersion != r.Version {
		return fmt.Errorf("%s: label is for rubric %s, not %s", l.ConversationID, l.RubricVersion, r.Version)
	}
	for _, c := range r.Criteria {
		v, ok := l.Verdicts[c.ID]
		switch {
		case !ok:
			return fmt.Errorf("%s: missing verdict for %s", l.ConversationID, c.ID)
		case !v.Valid():
			return fmt.Errorf("%s: %s: invalid verdict %q", l.ConversationID, c.ID, v)
		case v == rubric.NotApplicable && !c.AllowsNotApplicable():
			return fmt.Errorf("%s: %s cannot be not_applicable", l.ConversationID, c.ID)
		}
	}
	for id := range l.Verdicts {
		if _, ok := r.Criterion(id); !ok {
			return fmt.Errorf("%s: unknown criterion %s", l.ConversationID, id)
		}
	}
	return nil
}

// ReadLabels decodes JSONL labels. If a conversation is labeled twice by the
// same labeler, the later line wins, so relabeling is an append.
func ReadLabels(r io.Reader, rb rubric.Rubric) ([]Label, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	index := map[string]int{}
	var out []Label
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var l Label
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			return nil, fmt.Errorf("labels line %d: %w", line, err)
		}
		if err := l.Validate(rb); err != nil {
			return nil, fmt.Errorf("labels line %d: %w", line, err)
		}
		key := l.Labeler + "|" + l.ConversationID
		if i, ok := index[key]; ok {
			out[i] = l
			continue
		}
		index[key] = len(out)
		out = append(out, l)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read labels: %w", err)
	}
	return out, nil
}

// WriteLabel appends one label as a JSON line.
func WriteLabel(w io.Writer, l Label) error {
	b, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode label: %w", err)
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("write label: %w", err)
	}
	return nil
}
