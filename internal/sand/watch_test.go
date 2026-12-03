package sand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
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
		if err := handleEvent(cfg, Event{Type: "run.ended", Repo: "o/r", Run: run}, notify, &publishAsks{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || got[0] != "o/r PLAT-1: audit run failed" {
		t.Errorf("notices %q", got)
	}
}

// A run's files are the box's to make, so one can be a FIFO that never opens, or a file of any
// size. Reading it is bounded in time and bytes, and a stuck read fails the event rather than
// stopping watch.
func TestRunEndedReadIsBounded(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "o", "r", "runs", "20261201-170000-aaaaaa")
	os.MkdirAll(dir, 0o755)
	if err := syscall.Mkfifo(filepath.Join(dir, "end.md"), 0o600); err != nil {
		t.Skip(err)
	}
	saved := boxReadTimeout
	boxReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { boxReadTimeout = saved })
	start := time.Now()
	err := handleEvent(Config{RemoteDir: base}, Event{Type: "run.ended", Repo: "o/r", Run: "20261201-170000-aaaaaa"}, func(string, string) error { return nil }, &publishAsks{})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("a FIFO end.md: err %v after %s", err, time.Since(start))
	}
}

// A question or an upload is checked on the box before the operator is told: an event naming
// something that is not there says nothing.
func TestEventsAreCheckedOnTheBoxBeforeNotifying(t *testing.T) {
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "o", "r", "help", "shedu-1"), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "help", "shedu-1", "request.md"), []byte("---\n---\n"), 0o644)
	var got []string
	show := func(title, msg string) error { got = append(got, msg); return nil }
	for _, e := range []Event{
		{Type: "question.asked", Repo: "o/r", Ticket: "PLAT-1", Help: "shedu-1"},
		{Type: "question.asked", Repo: "o/r", Ticket: "PLAT-1", Help: "forged-1"},
		{Type: "inbox.waiting", Repo: "o/r", File: "20261201-1-a.csv"},
	} {
		if err := handleEvent(Config{RemoteDir: base}, e, show, &publishAsks{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "shedu") {
		t.Errorf("notices %q", got)
	}
}

// Every agent can write events, so the operator's notifications are rationed: past the budget
// they are logged, and the operator is told once that there were more.
func TestNoticesAreRationed(t *testing.T) {
	var shown []string
	var log strings.Builder
	n := &notices{per: 2, window: time.Hour, notify: func(_, msg string) error { shown = append(shown, msg); return nil }, log: &log}
	for i := range 5 {
		n.show("o/r", fmt.Sprint("event ", i))
	}
	if len(shown) != 3 || !strings.Contains(shown[2], "More events") {
		t.Errorf("shown %q", shown)
	}
	if !strings.Contains(log.String(), "event 4") {
		t.Errorf("the rest were not logged:\n%s", log.String())
	}
}

// What the box sends to the Mac's log is capped, since launchd never rotates it.
func TestBoxTextIsCapped(t *testing.T) {
	var log strings.Builder
	w := &capWriter{w: &log, left: 10}
	fmt.Fprint(w, "0123456789abcdef")
	fmt.Fprint(w, "zzz")
	if got := log.String(); !strings.HasPrefix(got, "0123456789") || strings.Contains(got, "abc") || strings.Contains(got, "zzz") {
		t.Errorf("logged %q", got)
	}
}

// The log cap is written by the event loop and the merge sweep at once.
func TestBoxTextCapTakesConcurrentWriters(t *testing.T) {
	w := &capWriter{w: &lockedBuffer{}, left: 1 << 20}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				fmt.Fprint(w, "line\n")
			}
		})
	}
	wg.Wait()
}

// A withdrawal on the run board closes the ticket's open PR, once the box shows the withdrawal,
// and only a PR whose branch is that ticket's.
func TestAWithdrawalClosesTheTicketsPR(t *testing.T) {
	base, ghLog := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "guy")
	t.Setenv("SAND_CHECKOUTS", "o/r=/mac/r")
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	// Only a PR this Mac recorded opening for the ticket is closed: withdrawn.md is box text.
	if err := recordOpened("o/r", "APT-549", 3445); err != nil {
		t.Fatal(err)
	}
	tdir := filepath.Join(base, "o", "r", "tickets", "APT-549")
	os.MkdirAll(tdir, 0o755)
	os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte("---\nkey: APT-549\nbranch: guy/APT-549-fix\n---\n"), 0o644)
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":3445,"url":"https://github.com/o/r/pull/3445","headRefName":"guy/APT-549-fix"}]`))
	e := Event{Type: "ticket.withdrawn", Repo: "o/r", Ticket: "APT-549"}
	show := func(string, string) error { return nil }
	var asked []string
	saved := askOperator
	askOperator = func(msg string) (bool, error) { asked = append(asked, msg); return true, nil }
	t.Cleanup(func() { askOperator = saved })
	if err := handleEvent(cfg, e, show, &publishAsks{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "close") {
		t.Fatal("closed a PR for a ticket the box does not show withdrawn")
	}
	os.WriteFile(filepath.Join(tdir, "withdrawn.md"), []byte("---\nreason: not now\n---\n"), 0o644)
	if err := handleEvent(cfg, e, show, &publishAsks{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, ghLog), "close\n3445\n") {
		t.Errorf("did not close #3445:\n%s", read(t, ghLog))
	}
	// withdrawn.md and the event are box text, so the close is the operator's, in a dialog.
	if len(asked) != 1 || !strings.Contains(asked[0], "#3445") || !strings.Contains(asked[0], "APT-549") {
		t.Errorf("asked %q", asked)
	}
	if got := read(t, filepath.Join(tdir, "publish.md")); !strings.Contains(got, "outcome: closed") || !strings.Contains(got, "pull/3445") {
		t.Errorf("publish.md: %q", got)
	}
}

// A withdrawal is box text, so it closes nothing the Mac did not open: not a PR in a repo the Mac
// does not check out, not one it never recorded opening.
func TestAWithdrawalClosesOnlyWhatTheMacOpened(t *testing.T) {
	base, ghLog := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "guy")
	t.Setenv("SAND_CHECKOUTS", "o/r=/mac/r")
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	for _, repo := range []string{"o/r", "x/y"} {
		td := filepath.Join(base, repo, "tickets", "APT-1")
		os.MkdirAll(td, 0o755)
		os.WriteFile(filepath.Join(td, "ticket.md"), []byte("---\nkey: APT-1\nbranch: guy/APT-1-fix\n---\n"), 0o644)
		os.WriteFile(filepath.Join(td, "withdrawn.md"), []byte("---\nreason: x\n---\n"), 0o644)
	}
	recordOpened("x/y", "APT-1", 7) // recorded, but x/y is not checked out here
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":7,"url":"https://github.com/x/y/pull/7","headRefName":"guy/APT-1-fix"}]`))
	show := func(string, string) error { return nil }
	for _, repo := range []string{"o/r", "x/y"} {
		if err := handleEvent(cfg, Event{Type: "ticket.withdrawn", Repo: repo, Ticket: "APT-1"}, show, &publishAsks{}); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "close") {
		t.Errorf("closed a PR the Mac did not open here:\n%s", b)
	}
}

// A withdrawal the operator declines in the dialog closes nothing.
func TestAWithdrawalDeclinedClosesNothing(t *testing.T) {
	base, ghLog := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "guy")
	t.Setenv("SAND_CHECKOUTS", "o/r=/mac/r")
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	recordOpened("o/r", "APT-1", 7)
	td := filepath.Join(base, "o", "r", "tickets", "APT-1")
	os.MkdirAll(td, 0o755)
	os.WriteFile(filepath.Join(td, "ticket.md"), []byte("---\nkey: APT-1\nbranch: guy/APT-1-fix\n---\n"), 0o644)
	os.WriteFile(filepath.Join(td, "withdrawn.md"), []byte("---\nreason: x\n---\n"), 0o644)
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":7,"url":"https://github.com/o/r/pull/7","headRefName":"guy/APT-1-fix"}]`))
	saved := askOperator
	askOperator = func(string) (bool, error) { return false, nil }
	t.Cleanup(func() { askOperator = saved })
	handleEvent(cfg, Event{Type: "ticket.withdrawn", Repo: "o/r", Ticket: "APT-1"}, func(string, string) error { return nil }, &publishAsks{})
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "close") {
		t.Errorf("closed a PR the operator declined to close:\n%s", b)
	}
}
