// Package supportqa embeds the published dataset and results: the synthetic
// conversations, the verdicts they were written to have, and the judge's
// evaluations of them. The demo server runs from these, so one binary shows
// the real results without files, a database or an API key.
package supportqa

import "embed"

// Published holds the files below, at the paths they have in the repository.
//
//go:embed data/conversations.jsonl data/reference/design-intent.jsonl reports/evaluations-v1.jsonl
var Published embed.FS

// Paths in Published.
const (
	Conversations = "data/conversations.jsonl"
	Reference     = "data/reference/design-intent.jsonl"
	Evaluations   = "reports/evaluations-v1.jsonl"
)
