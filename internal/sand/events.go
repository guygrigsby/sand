package sand

// Events are how the box tells the Mac what happened, over the ssh the Mac holds open: facts with
// identifiers, never commands. The Mac re-derives everything from them and acts only through its
// own gated commands. docs/adr/0003-box-to-mac-events-over-ssh.md has the design.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Event is one fact the box reports. Only the fields its type names are set.
type Event struct {
	V      int    `json:"v"`
	ID     string `json:"id"`
	Type   string `json:"type"`
	Repo   string `json:"repo"`
	Ticket string `json:"ticket,omitempty"`
	Run    string `json:"run,omitempty"`
	Help   string `json:"help,omitempty"`
	File   string `json:"file,omitempty"`
}

const eventVersion = 1

// eventFields is the protocol: every event type and the fields it carries. Anything else is not an
// event.
var eventFields = map[string][]string{
	"run.ended":         {"run"},
	"question.asked":    {"ticket", "help"},
	"inbox.waiting":     {"file"},
	"publish.requested": {"ticket"},
	"ticket.withdrawn":  {"ticket"},
}

var (
	eventIDRe = regexp.MustCompile(`\A[0-9]{1,20}\z`)
	repoRe    = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*\z`)
	helpIDRe  = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._-]{0,99}\z`)
)

// maxEventLine bounds a line: an event is a handful of identifiers.
const maxEventLine = 1024

// ParseEvent reads one line of the protocol, refusing anything off it: an unknown type or field, a
// field its type does not carry, a value off its pattern, a line too long.
func ParseEvent(line []byte) (Event, error) {
	if len(line) > maxEventLine {
		return Event{}, fmt.Errorf("event line of %d bytes, over %d", len(line), maxEventLine)
	}
	var e Event
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if err := d.Decode(&e); err != nil {
		return Event{}, fmt.Errorf("not an event: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return Event{}, fmt.Errorf("not an event: more after the object")
	}
	if e.V != eventVersion {
		return Event{}, fmt.Errorf("event version %d, this sand speaks %d", e.V, eventVersion)
	}
	want, ok := eventFields[e.Type]
	if !ok {
		return Event{}, fmt.Errorf("unknown event type %q", e.Type)
	}
	if !eventIDRe.MatchString(e.ID) || !repoRe.MatchString(e.Repo) {
		return Event{}, fmt.Errorf("event id %q or repo %q off its pattern", e.ID, e.Repo)
	}
	fields := map[string]struct {
		v  string
		re *regexp.Regexp
	}{"ticket": {e.Ticket, ticketKeyRe}, "run": {e.Run, runIDRe}, "help": {e.Help, helpIDRe}, "file": {e.File, inboxName}}
	for name, f := range fields {
		needed := false
		for _, w := range want {
			needed = needed || w == name
		}
		switch {
		case needed && !f.re.MatchString(f.v):
			return Event{}, fmt.Errorf("%s event's %s %q is missing or off its pattern", e.Type, name, f.v)
		case !needed && f.v != "":
			return Event{}, fmt.Errorf("%s event carries %s, which it does not have", e.Type, name)
		}
	}
	return e, nil
}

// writeEvent spools an event for the Mac under base/events, through a rename so `box events`
// never reads half a file. Its id is the time it was written, so events sort in order.
// ponytail: two producers in one nanosecond would share a file; a suffix if that is ever seen.
func writeEvent(base string, e Event) error {
	e.V, e.ID = eventVersion, strconv.FormatInt(time.Now().UnixNano(), 10)
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := ParseEvent(b); err != nil {
		return err // a producer's bug: never spool what the Mac would refuse
	}
	dir := filepath.Join(base, "events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, e.ID+".json"), string(b)+"\n")
}
