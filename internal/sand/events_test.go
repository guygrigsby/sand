package sand

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Box events are facts with identifiers, nothing else: anything off the protocol is dropped.
func TestParseEventTakesOnlyTheProtocol(t *testing.T) {
	good := `{"v":1,"id":"1733000000000000001","type":"question.asked","repo":"tailscale/aperture","ticket":"APER-124","help":"djinn-20261201-170000"}`
	if e, err := ParseEvent([]byte(good)); err != nil || e.Ticket != "APER-124" {
		t.Fatalf("refused a good event: %v %+v", err, e)
	}
	for name, line := range map[string]string{
		"unknown type":           `{"v":1,"id":"1","type":"run.command","repo":"o/r"}`,
		"unknown field":          `{"v":1,"id":"1","type":"run.ended","repo":"o/r","run":"20261201-100000-aaaaaa","cmd":"rm -rf"}`,
		"field for another type": `{"v":1,"id":"1","type":"run.ended","repo":"o/r","run":"20261201-100000-aaaaaa","ticket":"PLAT-1"}`,
		"missing field":          `{"v":1,"id":"1","type":"run.ended","repo":"o/r"}`,
		"bad repo":               `{"v":1,"id":"1","type":"inbox.waiting","repo":"o/r;x","file":"20261201-1-a.csv"}`,
		"path as file":           `{"v":1,"id":"1","type":"inbox.waiting","repo":"o/r","file":"../../x.csv"}`,
		"bad ticket":             `{"v":1,"id":"1","type":"publish.requested","repo":"o/r","ticket":"$(x)"}`,
		"wrong version":          `{"v":2,"id":"1","type":"run.ended","repo":"o/r","run":"20261201-100000-aaaaaa"}`,
		"bad id":                 `{"v":1,"id":"a/b","type":"run.ended","repo":"o/r","run":"20261201-100000-aaaaaa"}`,
		"trailing bytes":         good + ` {"v":1}`,
		"withdrawn with a run":   `{"v":1,"id":"1","type":"ticket.withdrawn","repo":"o/r","ticket":"PLAT-1","run":"20261201-100000-aaaaaa"}`,
		"too long":               `{"v":1,"id":"1","type":"run.ended","repo":"o/r","run":"` + strings.Repeat("a", 1100) + `"}`,
	} {
		if _, err := ParseEvent([]byte(line)); err == nil {
			t.Errorf("%s: accepted %s", name, line)
		}
	}
}

// `box events` sends what is waiting, then what arrives, and forgets an event only once the Mac
// has acked it: an unacked one is sent again on the next connection.
func TestBoxEventsSendsWaitsAndForgetsOnAck(t *testing.T) {
	base := t.TempDir()
	first := Event{Type: "run.ended", Repo: "o/r", Run: "20261201-100000-aaaaaa"}
	if err := writeEvent(base, first); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- boxEvents(base, inR, outW) }()
	lines := bufio.NewScanner(outR)
	next := func() Event {
		t.Helper()
		got := make(chan Event, 1)
		go func() {
			if lines.Scan() {
				e, err := ParseEvent(lines.Bytes())
				if err != nil {
					t.Errorf("box events sent %q: %v", lines.Text(), err)
				}
				got <- e
			}
		}()
		select {
		case e := <-got:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
			return Event{}
		}
	}
	e := next()
	if e.Run != first.Run {
		t.Fatalf("sent %+v", e)
	}
	if err := writeEvent(base, Event{Type: "question.asked", Repo: "o/r", Ticket: "PLAT-1", Help: "shedu-1"}); err != nil {
		t.Fatal(err)
	}
	if e2 := next(); e2.Type != "question.asked" {
		t.Fatalf("an event written while connected was not sent: %+v", e2)
	}
	if _, err := io.WriteString(inW, "ack "+e.ID+"\n"); err != nil {
		t.Fatal(err)
	}
	waitGone(t, filepath.Join(base, "events", e.ID+".json"))
	inW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("box events did not end when the Mac hung up")
	}
	left, _ := filepath.Glob(filepath.Join(base, "events", "*.json"))
	if len(left) != 1 {
		t.Errorf("want the unacked event kept for the next connection, have %v", left)
	}
}

func waitGone(t *testing.T, p string) {
	t.Helper()
	for range 100 {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s is still there", p)
}

// A run ending is an event the Mac hears about, written by the run's own end.
func TestARunEndingWritesARunEndedEvent(t *testing.T) {
	r := testRun(t, "sh", "-c", "true")
	runToEnd(t, r)
	base := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(r.RunDir))))
	// end.sh writes the event just after end.md, which is what runToEnd returns on.
	var files []string
	for range 100 {
		if files, _ = filepath.Glob(filepath.Join(base, "events", "*.json")); len(files) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(files) != 1 {
		t.Fatalf("events: %v", files)
	}
	e, err := ParseEvent([]byte(read(t, files[0])))
	if err != nil || e.Type != "run.ended" || e.Repo != "o/r" || e.Run != filepath.Base(r.RunDir) {
		t.Errorf("event %+v %v", e, err)
	}
}

// The Mac acks the id inside an event, and the box deletes the file of that name, so a file
// whose name is not its id could have another event deleted unsent, and would itself never be
// acked. It is dropped.
func TestBoxEventsDropsAFileNotNamedForItsID(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "events")
	os.MkdirAll(dir, 0o700)
	ev := func(id string) string {
		return `{"v":1,"id":"` + id + `","type":"run.ended","repo":"o/r","run":"20261201-100000-aaaaaa"}` + "\n"
	}
	os.WriteFile(filepath.Join(dir, "5.json"), []byte(ev("6")), 0o600)
	os.WriteFile(filepath.Join(dir, "6.json"), []byte(ev("6")), 0o600)
	var out strings.Builder
	if err := boxEvents(base, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), `"id":"6"`); got != 1 {
		t.Errorf("sent id 6 %d times:\n%s", got, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "5.json")); err == nil {
		t.Error("kept a file not named for its id")
	}
}
