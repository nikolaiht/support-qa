package calibration

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nikolaiht/support-qa/internal/conversation"
	"github.com/nikolaiht/support-qa/internal/rubric"
)

// ErrQuit is returned when the labeler stops early. Labels saved so far are
// kept; the next session resumes with the first unlabeled conversation.
var ErrQuit = errors.New("labeling stopped")

// Session is an interactive, blind labeling session: it never shows the
// judge's output or the dataset's design notes.
type Session struct {
	In      io.Reader
	Out     io.Writer
	Rubric  rubric.Rubric
	Labeler string
	Now     func() time.Time
}

// Run asks for a verdict on every criterion of every conversation that is
// not in done, and calls save after each completed conversation.
func (s Session) Run(convs []conversation.Conversation, done map[string]bool, save func(Label) error) (labeled int, err error) {
	if s.Now == nil {
		s.Now = time.Now
	}
	in := bufio.NewReader(s.In)
	todo := make([]conversation.Conversation, 0, len(convs))
	for _, c := range convs {
		if !done[c.ID] {
			todo = append(todo, c)
		}
	}
	fmt.Fprintf(s.Out, "%d of %d conversations left to label against rubric %s.\n", len(todo), len(convs), s.Rubric.Version)
	fmt.Fprintln(s.Out, "Answer p (pass), f (fail), n (not applicable), ? (show guidance), s (skip conversation), q (quit and save).")

	for i, c := range todo {
		fmt.Fprintf(s.Out, "\n=== %d/%d  %s  (%s) ===\n%s", i+1, len(todo), c.ID, c.Channel, c.Transcript())
		l, err := s.labelOne(in, c)
		if errors.Is(err, errSkip) {
			fmt.Fprintln(s.Out, "skipped")
			continue
		}
		if err != nil {
			return labeled, err
		}
		if err := save(l); err != nil {
			return labeled, err
		}
		labeled++
	}
	fmt.Fprintf(s.Out, "\nDone: %d labeled in this session.\n", labeled)
	return labeled, nil
}

var errSkip = errors.New("skip")

func (s Session) labelOne(in *bufio.Reader, c conversation.Conversation) (Label, error) {
	l := Label{
		ConversationID: c.ID,
		RubricVersion:  s.Rubric.Version,
		Labeler:        s.Labeler,
		Verdicts:       map[string]rubric.Verdict{},
	}
	for _, crit := range s.Rubric.Criteria {
		opts := "p/f"
		if crit.AllowsNotApplicable() {
			opts = "p/f/n"
		}
		for {
			fmt.Fprintf(s.Out, "\n%s: %s [%s] ", crit.ID, crit.Question, opts)
			answer, err := readLine(in)
			if err != nil {
				return l, err
			}
			switch strings.ToLower(answer) {
			case "p":
				l.Verdicts[crit.ID] = rubric.Pass
			case "f":
				l.Verdicts[crit.ID] = rubric.Fail
			case "n":
				if !crit.AllowsNotApplicable() {
					fmt.Fprintln(s.Out, "  this criterion always applies: answer p or f")
					continue
				}
				l.Verdicts[crit.ID] = rubric.NotApplicable
			case "?":
				fmt.Fprintf(s.Out, "  pass: %s\n  fail: %s\n", crit.PassWhen, crit.FailWhen)
				if crit.AllowsNotApplicable() {
					fmt.Fprintf(s.Out, "  n/a:  %s\n", crit.NotApplicableWhen)
				}
				continue
			case "s":
				return l, errSkip
			case "q":
				return l, ErrQuit
			default:
				fmt.Fprintf(s.Out, "  answer %s, ?, s or q\n", opts)
				continue
			}
			break
		}
	}
	fmt.Fprint(s.Out, "\nnote (optional, Enter to skip): ")
	note, err := readLine(in)
	if err != nil {
		return l, err
	}
	l.Note = note
	l.LabeledAt = s.Now().UTC()
	return l, nil
}

// readLine treats end of input as quitting, so piping a partial script or
// pressing Ctrl-D never loses saved labels.
func readLine(in *bufio.Reader) (string, error) {
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		if errors.Is(err, io.EOF) {
			return "", ErrQuit
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}
