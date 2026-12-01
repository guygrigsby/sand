package sand

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readyTicket is a ticket on the box with its checks answered and a PR description: what a
// finished assignment looks like.
func readyTicket(t *testing.T, base, key, branch string) string {
	t.Helper()
	tdir := filepath.Join(base, "o", "r", "tickets", key)
	os.MkdirAll(tdir, 0o755)
	os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte("---\nkey: "+key+"\nagent: djinn\nbranch: "+branch+"\n---\n"), 0o644)
	auditDone(t, base, key)
	os.WriteFile(filepath.Join(tdir, "pr-title.txt"), []byte("Fix it\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "pr-description.md"), []byte("Fixes it.\n"), 0o644)
	return tdir
}

// Only a ticket this Mac approved publishes on its own, only once its checks are answered, and
// never one whose PR is already open: the automatic path opens PRs, it does not post replies.
func TestApprovedTicketsPublishOnTheirOwn(t *testing.T) {
	base, _ := harness(t)
	mac := t.TempDir()
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=" + mac, BranchPrefix: "guy"}
	ready := readyTicket(t, base, "PLAT-7", "guy/PLAT-7-fix")
	readyTicket(t, base, "PLAT-8", "guy/PLAT-8-fix") // never approved here
	readyTicket(t, base, "PLAT-9", "guy/PLAT-9-fix") // its PR is open already
	waiting := readyTicket(t, base, "PLAT-6", "guy/PLAT-6-fix")
	os.Remove(filepath.Join(waiting, "peer-review-resumed.md")) // still answering its review
	for _, k := range []string{"PLAT-6", "PLAT-7", "PLAT-9"} {
		if err := approve("o/r", k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":5,"headRefName":"guy/PLAT-9-fix"}]`))
	var ran []string
	saved := publishUp
	publishUp = func(dir, key string) (string, error) {
		ran = append(ran, dir+" "+key)
		return "https://github.com/o/r/pull/9", nil
	}
	t.Cleanup(func() { publishUp = saved })
	var shown []string
	show := func(_, msg string) error { shown = append(shown, msg); return nil }
	publishApproved(cfg, "o/r", show, &strings.Builder{})
	if len(ran) != 1 || ran[0] != mac+" PLAT-7" {
		t.Errorf("published %q, want only PLAT-7", ran)
	}
	if got := read(t, filepath.Join(ready, "publish.md")); !strings.Contains(got, "outcome: opened") {
		t.Errorf("publish.md: %q", got)
	}
	// Once opened, it is done: the next sweep does not run up again.
	ran = nil
	publishApproved(cfg, "o/r", show, &strings.Builder{})
	if len(ran) != 0 {
		t.Errorf("published again: %q", ran)
	}
}

// Assigning a ticket is the operator approving it, so it is recorded on the Mac. A key that is
// not a key, or a repo that is not a repo, is never a path.
func TestApprovalIsRecordedOnTheMac(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if isApproved("o/r", "PLAT-1") {
		t.Fatal("approved before approving")
	}
	if err := approve("o/r", "PLAT-1"); err != nil || !isApproved("o/r", "PLAT-1") {
		t.Fatalf("approve: %v", err)
	}
	if isApproved("o/r", "PLAT-2") || isApproved("o/x", "PLAT-1") {
		t.Error("approval leaked to another ticket")
	}
	if approve("o/r", "../../x") == nil || approve("o/../..", "PLAT-1") == nil {
		t.Error("approved a path")
	}
}

// A sweep takes waiting uploads by running intake, but only when a repo this Mac checks out has
// one: intake asks in a dialog, and nothing waiting must not mean a process every minute.
func TestSweepTakesUploadsOnlyWhenOneWaits(t *testing.T) {
	base := t.TempDir()
	cfg := Config{RemoteDir: base, Checkouts: "o/r=/mac/r"}
	runs := 0
	saved := runIntake
	runIntake = func(io.Writer) error { runs++; return nil }
	t.Cleanup(func() { runIntake = saved })
	st := &sweepState{}
	takeUploads(cfg, st, &strings.Builder{})
	os.MkdirAll(filepath.Join(base, "x", "y", "inbox"), 0o755)
	os.WriteFile(filepath.Join(base, "x", "y", "inbox", "20261201-1-a.csv"), []byte("k\n"), 0o644)
	takeUploads(cfg, st, &strings.Builder{}) // not a repo this Mac works on
	if runs != 0 {
		t.Fatalf("ran intake %d times with nothing waiting here", runs)
	}
	os.MkdirAll(filepath.Join(base, "o", "r", "inbox"), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "inbox", "20261201-1-a.csv"), []byte("k\n"), 0o644)
	takeUploads(cfg, st, &strings.Builder{})
	// Rationed: an upload that keeps coming back, re-dropped or left claimed by a trick, does not
	// make a dialog every minute.
	takeUploads(cfg, st, &strings.Builder{})
	if runs != 1 {
		t.Errorf("ran intake %d times, want 1 in ten minutes", runs)
	}
}

// The sweep does not reopen a PR the operator closed: it records why on the box, once, and asks
// no more.
func TestTheSweepLeavesAClosedPRClosed(t *testing.T) {
	base, _ := harness(t)
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r", BranchPrefix: "guy"}
	tdir := readyTicket(t, base, "PLAT-7", "guy/PLAT-7-fix")
	approve("o/r", "PLAT-7")
	t.Setenv("GH_PR_LIST", writeTemp(t, `[]`))
	t.Setenv("GH_PR_CLOSED", writeTemp(t, `[{"number":44,"headRefName":"guy/PLAT-7-fix","mergedAt":null}]`))
	saved := publishUp
	publishUp = func(string, string) (string, error) { t.Error("reopened a closed PR"); return "", nil }
	t.Cleanup(func() { publishUp = saved })
	publishApproved(cfg, "o/r", func(string, string) error { return nil }, &strings.Builder{})
	if got := read(t, filepath.Join(tdir, "publish.md")); !strings.Contains(got, "outcome: closed") || !strings.Contains(got, "#44") {
		t.Errorf("publish.md: %q", got)
	}
}
