// Package conversation defines customer-support conversations (chat or
// transcribed phone calls) and loads them from JSONL.
package conversation

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Channel is how the customer contacted support.
type Channel string

const (
	ChannelChat  Channel = "chat"
	ChannelPhone Channel = "phone"
)

// Speaker identifies who said a turn.
type Speaker string

const (
	SpeakerAgent    Speaker = "agent"
	SpeakerCustomer Speaker = "customer"
)

// Turn is one message (chat) or one diarized utterance (phone).
type Turn struct {
	Speaker Speaker `json:"speaker" bson:"speaker"`
	Text    string  `json:"text" bson:"text"`
}

// Conversation is a single support contact.
type Conversation struct {
	ID        string    `json:"id" bson:"_id"`
	Channel   Channel   `json:"channel" bson:"channel"`
	Topic     string    `json:"topic" bson:"topic"`
	StartedAt time.Time `json:"started_at" bson:"started_at"`
	Turns     []Turn    `json:"turns" bson:"turns"`
	// DesignNote documents what a synthetic conversation was built to test.
	// It is never shown to the judge or to a human labeler.
	DesignNote string `json:"design_note,omitempty" bson:"design_note,omitempty"`
}

// Validate reports the first structural problem with c.
func (c Conversation) Validate() error {
	switch {
	case strings.TrimSpace(c.ID) == "":
		return errors.New("missing id")
	case c.Channel != ChannelChat && c.Channel != ChannelPhone:
		return fmt.Errorf("%s: unknown channel %q", c.ID, c.Channel)
	case c.StartedAt.IsZero():
		return fmt.Errorf("%s: missing started_at", c.ID)
	case len(c.Turns) == 0:
		return fmt.Errorf("%s: no turns", c.ID)
	}
	for i, t := range c.Turns {
		if t.Speaker != SpeakerAgent && t.Speaker != SpeakerCustomer {
			return fmt.Errorf("%s: turn %d: unknown speaker %q", c.ID, i, t.Speaker)
		}
		if strings.TrimSpace(t.Text) == "" {
			return fmt.Errorf("%s: turn %d: empty text", c.ID, i)
		}
		// The prompt wraps the transcript in <transcript> tags; a turn
		// that contains them could close the block and pose as
		// instructions.
		if strings.Contains(strings.ToLower(t.Text), "transcript>") {
			return fmt.Errorf("%s: turn %d: contains a transcript tag", c.ID, i)
		}
	}
	return nil
}

// Transcript renders the conversation with stable turn indices, which the
// judge cites as evidence:
//
//	[0] CUSTOMER: my order is late
//	[1] AGENT: I'm sorry ...
//
// Each turn is rendered on one line, with whitespace runs (newlines
// included) collapsed, so a turn cannot forge a line that looks like
// another speaker's turn.
func (c Conversation) Transcript() string {
	var b strings.Builder
	for i, t := range c.Turns {
		fmt.Fprintf(&b, "[%d] %s: %s\n", i, strings.ToUpper(string(t.Speaker)), strings.Join(strings.Fields(t.Text), " "))
	}
	return b.String()
}

// ReadJSONL decodes one conversation per line and validates each one.
// Blank lines are skipped; duplicate ids are an error.
func ReadJSONL(r io.Reader) ([]Conversation, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var (
		out  []Conversation
		seen = map[string]bool{}
		line int
	)
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var c Conversation
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("line %d: duplicate id %q", line, c.ID)
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read conversations: %w", err)
	}
	return out, nil
}
