package sand

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Mac acts on what parses and acks what it handled. A line off the protocol is never acked,
// and nor is an event whose handling failed, so the box sends it again on the next connection.
func TestWatchBoxAcksOnlyWhatItHandled(t *testing.T) {
	in := strings.Join([]string{
		`{"v":1,"id":"1","type":"question.asked","repo":"o/r","ticket":"PLAT-1","help":"shedu-4"}`,
		`{"v":1,"id":"2","type":"rm -rf","repo":"o/r"}`,
		`{"v":1,"id":"3","type":"run.ended","repo":"o/r","run":"20261201-170000-abcdef"}`,
		`{"v":1,"id":"4","type":"inbox.waiting","repo":"o/r","file":"tickets.csv"}`,
	}, "\n") + "\n"
	var acks, log strings.Builder
	var handled []string
	err := watchBox(strings.NewReader(in), &acks, &log, func(e Event) error {
		handled = append(handled, e.ID)
		if e.ID == "3" {
			return errors.New("box unreachable")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(handled, ","); got != "1,3,4" {
		t.Errorf("handled %s, want 1,3,4", got)
	}
	if got := acks.String(); got != "ack 1\nack 4\n" {
		t.Errorf("acks %q", got)
	}
	if !strings.Contains(log.String(), "rm -rf") || !strings.Contains(log.String(), "box unreachable") {
		t.Errorf("the refusal and the failure were not logged:\n%s", log.String())
	}
}

// What the operator reads is made of the event's checked identifiers and nothing else.
func TestEventNoticeNamesTheTicket(t *testing.T) {
	got := eventNotice(Event{Type: "question.asked", Repo: "o/r", Ticket: "PLAT-1", Help: "shedu-20261201-170000"})
	if !strings.Contains(got, "PLAT-1") || !strings.Contains(got, "shedu") {
		t.Errorf("notice %q", got)
	}
}

// A run that ended is read back from the box: a failure notifies, with what run.md says it was,
// and a finished run says nothing.
func TestRunEndedNotifiesOnlyAFailure(t *testing.T) {
	base := t.TempDir()
	cfg := Config{RemoteDir: base} // no host: the box's lines run here
	runs := map[string]string{"20261201-170000-aaaaaa": "finished", "20261201-170000-bbbbbb": "failed"}
	for run, outcome := range runs {
		dir := filepath.Join(base, "o", "r", "runs", run)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "end.md"), []byte("---\noutcome: "+outcome+"\nexit_code: 1\n---\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "run.md"), []byte("---\nkind: audit\nticket: PLAT-1\n---\n"), 0o644)
	}
	var got []string
	saved := notify
	notify = func(title, msg string) error { got = append(got, title+" "+msg); return nil }
	t.Cleanup(func() { notify = saved })
	for run := range runs {
		if err := handleEvent(cfg, Event{Type: "run.ended", Repo: "o/r", Run: run}); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || got[0] != "o/r PLAT-1: audit run failed" {
		t.Errorf("notices %q", got)
	}
}
