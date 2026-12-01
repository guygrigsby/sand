package sand

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A pull's agent is recorded on the Mac when it starts, which is what lets watch post its
// replies later: thread files on the box are any agent's to write, a pull the Mac started is not.
func TestStartingAPullRecordsItOnTheMac(t *testing.T) {
	r := testRun(t, "true")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r.Kind, r.Repo, r.PR = "review", "o/r", 42
	if err := startAgent(r); !errors.Is(err, errStarted) {
		t.Fatal(err)
	}
	if run, ok := pullRun("o/r", 42); !ok || run != filepath.Base(r.RunDir) {
		t.Errorf("recorded %q %v, want %s", run, ok, filepath.Base(r.RunDir))
	}
	other := testRun(t, "true")
	other.Kind, other.Repo = "description", "o/r" // a PR draft, not a pull
	startAgent(other)
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("XDG_STATE_HOME"), "sand", "pulls", "o", "r")); len(entries) != 1 {
		t.Errorf("%d pulls recorded, want 1", len(entries))
	}
}

// Once a recorded pull's run has finished, the sweep runs up for its PR, once. A run still going
// waits, and one that failed is dropped: the failure was its own notice.
func TestFinishedPullsArePostedOnce(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := Config{RemoteDir: base, Checkouts: "o/r=/mac/r"}
	runs := map[int]string{42: "finished", 43: "", 44: "failed"}
	for pr, outcome := range runs {
		id := "20261201-1000" + string(rune('0'+pr-40)) + "0-aaaaaa"
		d := filepath.Join(base, "o", "r", "runs", id)
		os.MkdirAll(d, 0o755)
		if outcome != "" {
			os.WriteFile(filepath.Join(d, "end.md"), []byte("---\noutcome: "+outcome+"\n---\n"), 0o644)
		}
		if err := recordPull("o/r", pr, id); err != nil {
			t.Fatal(err)
		}
	}
	var upped []string
	saved := upPR
	upPR = func(dir string, n int) error { upped = append(upped, dir+" "+string(rune('0'+n-40))); return nil }
	t.Cleanup(func() { upPR = saved })
	for range 2 {
		postPulls(cfg, "o/r", func(string, string) error { return nil }, &strings.Builder{})
	}
	if len(upped) != 1 || upped[0] != "/mac/r 2" {
		t.Errorf("ran up for %q, want only #42", upped)
	}
	if _, ok := pullRun("o/r", 43); !ok {
		t.Error("dropped a pull whose agent is still working")
	}
	if _, ok := pullRun("o/r", 44); ok {
		t.Error("kept a pull whose agent failed")
	}
}

// A post that fails, a blip in ssh or GitHub's rate limit, keeps the pull for the next sweep, three
// tries in all, so honest replies are not lost to one failure.
func TestAFailedPostIsTriedAgain(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := Config{RemoteDir: base, Checkouts: "o/r=/mac/r"}
	id := "20261201-100000-aaaaaa"
	os.MkdirAll(filepath.Join(base, "o", "r", "runs", id), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "runs", id, "end.md"), []byte("---\noutcome: finished\n---\n"), 0o644)
	recordPull("o/r", 42, id)
	tries := 0
	saved := upPR
	upPR = func(string, int) error { tries++; return errors.New("secondary rate limit") }
	t.Cleanup(func() { upPR = saved })
	for range 5 {
		postPulls(cfg, "o/r", func(string, string) error { return nil }, &strings.Builder{})
	}
	if tries != 3 {
		t.Errorf("tried %d times, want 3", tries)
	}
	if _, ok := pullRun("o/r", 42); ok {
		t.Error("kept the pull after its last try")
	}
}
