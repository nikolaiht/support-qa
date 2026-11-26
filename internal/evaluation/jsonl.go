package evaluation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// WriteJSONL writes one evaluation per line, the format of
// 'support-qa export'.
func WriteJSONL(w io.Writer, evs []Evaluation) error {
	enc := json.NewEncoder(w)
	for _, ev := range evs {
		if err := enc.Encode(ev); err != nil {
			return fmt.Errorf("write evaluation %s: %w", ev.ID, err)
		}
	}
	return nil
}

// ReadJSONL decodes evaluations written by WriteJSONL. It is strict about
// what it accepts, because reports are built from the result: unknown
// fields, unknown outcomes, missing and duplicate ids are errors.
func ReadJSONL(r io.Reader) ([]Evaluation, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var out []Evaluation
	seen := map[string]bool{}
	for n := 1; ; n++ {
		var ev Evaluation
		err := dec.Decode(&ev)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		switch {
		case err != nil:
			return nil, fmt.Errorf("evaluation %d: %w", n, err)
		case ev.ID == "":
			return nil, fmt.Errorf("evaluation %d: missing id", n)
		case !slices.Contains(Outcomes, ev.Outcome):
			return nil, fmt.Errorf("evaluation %d: unknown outcome %q", n, ev.Outcome)
		case seen[ev.ID]:
			return nil, fmt.Errorf("evaluation %d: duplicate id %q", n, ev.ID)
		}
		seen[ev.ID] = true
		out = append(out, ev)
	}
}
