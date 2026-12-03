package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkouts maps a repo to where it is checked out on the Mac, and a malformed entry is an error
// naming it rather than a repo silently left unmapped.
func TestCheckoutFor(t *testing.T) {
	cfg := Config{Checkouts: "tailscale/aperture=~/src/aperture, guygrigsby/sand=/Users/g/sand"}
	t.Setenv("HOME", "/Users/g")
	if got, err := checkoutFor(cfg, "tailscale/aperture"); err != nil || got != "/Users/g/src/aperture" {
		t.Errorf("aperture: %q %v", got, err)
	}
	if _, err := checkoutFor(cfg, "o/r"); err == nil || !strings.Contains(err.Error(), "sand config set checkouts") {
		t.Errorf("unmapped repo: %v", err)
	}
	if _, err := checkoutFor(Config{Checkouts: "o/r"}, "o/r"); err == nil {
		t.Error("accepted an entry with no path")
	}
}

// `up --ticket` works the one branch that ticket names, which is what the run board's Up asks
// for, and says so when the box has no branch for it.
func TestUpForOneTicket(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	wt := filepath.Join(t.TempDir(), "PLAT-7")
	mustRun(t, box, "git", "worktree", "add", "-b", "guy/PLAT-7-fix-it", wt)
	flagTicket = "PLAT-7"
	t.Cleanup(func() { flagTicket = "" })
	var seen []string
	captureStdout(t)
	if err := eachBoxBranch(nil, func(b boxBranch) error { seen = append(seen, b.target.Branch); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "guy/PLAT-7-fix-it" {
		t.Errorf("worked %v", seen)
	}
	flagTicket = "PLAT-8"
	if err := eachBoxBranch(nil, func(boxBranch) error { return nil }); err == nil || !strings.Contains(err.Error(), "PLAT-8") {
		t.Errorf("no branch for the ticket: %v", err)
	}
	// One Approve covers one branch: two that read as the ticket are refused, not both published.
	mustRun(t, box, "git", "worktree", "add", "-b", "guy/PLAT-7-again", filepath.Join(t.TempDir(), "again"))
	flagTicket, seen = "PLAT-7", nil
	if err := eachBoxBranch(nil, func(b boxBranch) error { seen = append(seen, b.target.Branch); return nil }); err == nil || len(seen) > 0 {
		t.Errorf("two branches for PLAT-7: err %v, worked %v", err, seen)
	}
}

// publishBox is a box with PLAT-7 finished: its ticket, title and description.
func publishBox(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	d := filepath.Join(base, "o", "r", "tickets", "PLAT-7")
	os.MkdirAll(d, 0o755)
	for name, body := range map[string]string{
		"ticket.md":    "---\nkey: PLAT-7\nsummary: Fix it\nagent: djinn\nbranch: guy/PLAT-7-fix-it\n---\n",
		"pr-title.txt": "Fix it\n", "pr-description.md": "Fixes it.\n",
	} {
		os.WriteFile(filepath.Join(d, name), []byte(body), 0o644)
	}
	return base
}

// Up for a ticket this Mac never approved asks, by ticket, and Approve records it: the sweep
// publishes it, not the dialog. Decline says so on the box. Neither runs up.
func TestUpAsksToApproveAnUnapprovedTicket(t *testing.T) {
	for _, yes := range []bool{false, true} {
		base := publishBox(t)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		cfg := Config{RemoteDir: base, Checkouts: "o/r=" + t.TempDir()}
		var asked []string
		savedAsk, savedUp := askOperator, publishUp
		askOperator = func(msg string) (bool, error) { asked = append(asked, msg); return yes, nil }
		publishUp = func(string, string) (string, error) { t.Error("the dialog ran up"); return "", nil }
		t.Cleanup(func() { askOperator, publishUp = savedAsk, savedUp })
		e := Event{Type: "publish.requested", Repo: "o/r", Ticket: "PLAT-7"}
		if err := handleEvent(cfg, e, func(string, string) error { return nil }, &publishAsks{}); err != nil {
			t.Fatal(err)
		}
		if len(asked) != 1 || !strings.Contains(asked[0], "Approve PLAT-7 in o/r") || !strings.Contains(asked[0], "Fix it") {
			t.Errorf("yes=%v: asked %q", yes, asked)
		}
		if isApproved("o/r", "PLAT-7") != yes {
			t.Errorf("yes=%v: approved is %v", yes, !yes)
		}
		if !yes && !strings.Contains(read(t, filepath.Join(base, "o", "r", "tickets", "PLAT-7", "publish.md")), "outcome: declined") {
			t.Error("a decline was not recorded")
		}
	}
}

// Up for an approved ticket asks nothing: it sets aside a publish that failed, so the next
// sweep tries again. Any agent can write the request, so dialogs are rationed, and a ticket
// that is not live gets none.
func TestUpAsksOnlyWhatItMustAndNotTwice(t *testing.T) {
	base := publishBox(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, k := range []string{"PLAT-5", "PLAT-8"} {
		os.MkdirAll(filepath.Join(base, "o", "r", "tickets", k), 0o755)
		os.WriteFile(filepath.Join(base, "o", "r", "tickets", k, "ticket.md"), []byte("---\nkey: "+k+"\n---\n"), 0o644)
	}
	// Any outcome, a forged "opened" included, so the box cannot pin a ticket past Up.
	failed := filepath.Join(base, "o", "r", "tickets", "PLAT-5", "publish.md")
	os.WriteFile(failed, []byte("---\noutcome: opened\n---\n"), 0o644)
	approve("o/r", "PLAT-5")
	cfg := Config{RemoteDir: base, Checkouts: "o/r=" + t.TempDir()}
	var asked []string
	saved := askOperator
	askOperator = func(msg string) (bool, error) { asked = append(asked, msg); return false, nil }
	t.Cleanup(func() { askOperator = saved })
	a := &publishAsks{}
	for _, key := range []string{"PLAT-5", "PLAT-8", "PLAT-9", "PLAT-7", "PLAT-7"} {
		if err := handleEvent(cfg, Event{Type: "publish.requested", Repo: "o/r", Ticket: key}, func(string, string) error { return nil }, a); err != nil {
			t.Fatal(err)
		}
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "PLAT-8") || !strings.Contains(asked[1], "PLAT-7") {
		t.Errorf("asked %q, want PLAT-8 and PLAT-7 once each", asked)
	}
	if _, err := os.Stat(failed); err == nil {
		t.Error("the failed publish of an approved ticket was not set aside")
	}
}
