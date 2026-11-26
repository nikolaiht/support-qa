// Package rubric holds the versioned quality rubric that conversations are
// judged against. The rubric lives in code so every change is reviewed, and
// each version carries a content fingerprint that is stored with every
// evaluation. A test pins the fingerprint, so editing a rubric without
// bumping its version fails CI.
package rubric

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/nikolaiht/support-qa/internal/conversation"
)

// Verdict is the outcome for one criterion on one conversation.
type Verdict string

const (
	Pass          Verdict = "pass"
	Fail          Verdict = "fail"
	NotApplicable Verdict = "not_applicable"
)

// Verdicts lists every valid verdict in a stable order.
var Verdicts = []Verdict{Pass, Fail, NotApplicable}

// Valid reports whether v is a known verdict.
func (v Verdict) Valid() bool {
	return v == Pass || v == Fail || v == NotApplicable
}

// Criterion is one thing a support agent is assessed on.
type Criterion struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Question string `json:"question"`
	PassWhen string `json:"pass_when"`
	FailWhen string `json:"fail_when"`
	// NotApplicableWhen is empty when the criterion always applies.
	NotApplicableWhen string `json:"not_applicable_when,omitempty"`
	// EvidenceFrom restricts whose turns may be quoted as evidence.
	// Empty means any speaker.
	EvidenceFrom conversation.Speaker `json:"evidence_from,omitempty"`
}

// AllowsNotApplicable reports whether not_applicable is a legal verdict.
func (c Criterion) AllowsNotApplicable() bool { return c.NotApplicableWhen != "" }

// Rubric is a named, versioned set of criteria plus the policy they refer to.
type Rubric struct {
	Version  string      `json:"version"`
	Policy   string      `json:"policy"`
	Criteria []Criterion `json:"criteria"`
}

// Criterion returns the criterion with the given id.
func (r Rubric) Criterion(id string) (Criterion, bool) {
	for _, c := range r.Criteria {
		if c.ID == id {
			return c, true
		}
	}
	return Criterion{}, false
}

// Fingerprint is a short content hash of the rubric. It changes whenever any
// criterion, guidance text or policy line changes.
func (r Rubric) Fingerprint() string {
	b, err := json.Marshal(r)
	if err != nil {
		// Rubric only contains strings; Marshal cannot fail.
		panic(fmt.Sprintf("rubric: marshal: %v", err))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// ID is the identifier stored with evaluations, e.g. "v1-3f2a9c01b7de".
func (r Rubric) ID() string { return r.Version + "-" + r.Fingerprint() }
