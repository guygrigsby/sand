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
		"ticket.md":    "---\nkey: PLAT-7\nagent: djinn\nbranch: guy/PLAT-7-fix-it\n---\n",
		"pr-title.txt": "Fix it\n", "pr-description.md": "Fixes it.\n",
	} {
		os.WriteFile(filepath.Join(d, name), []byte(body), 0o644)
	}
	return base
}

// The run board's Up is a request: the Mac re-reads the ticket, asks the operator in a dialog,
// and runs up only on Approve, in the repo's checkout. Either way the box hears what happened.
func TestPublishRunsUpOnlyOnApprove(t *testing.T) {
	for _, approve := range []bool{false, true} {
		base := publishBox(t)
		mac := t.TempDir()
		cfg := Config{RemoteDir: base, Checkouts: "o/r=" + mac}
		var asked, ran []string
		savedAsk, savedUp := approvePublish, publishUp
		approvePublish = func(repo, key, title string) (bool, error) { asked = append(asked, key+" "+title); return approve, nil }
		publishUp = func(dir, key string) (string, error) {
			ran = append(ran, dir+" "+key)
			return "https://github.com/o/r/pull/9", nil
		}
		t.Cleanup(func() { approvePublish, publishUp = savedAsk, savedUp })
		e := Event{Type: "publish.requested", Repo: "o/r", Ticket: "PLAT-7"}
		if err := handleEvent(cfg, e, func(string, string) error { return nil }, &publishAsks{}); err != nil {
			t.Fatal(err)
		}
		if len(asked) != 1 || asked[0] != "PLAT-7 Fix it" {
			t.Errorf("approve=%v: asked %q", approve, asked)
		}
		record := read(t, filepath.Join(base, "o", "r", "tickets", "PLAT-7", "publish.md"))
		switch {
		case approve && (len(ran) != 1 || ran[0] != mac+" PLAT-7" || !strings.Contains(record, "outcome: opened") || !strings.Contains(record, "pull/9")):
			t.Errorf("approved: ran %q, publish.md %q", ran, record)
		case !approve && (len(ran) != 0 || !strings.Contains(record, "outcome: declined")):
			t.Errorf("declined: ran %q, publish.md %q", ran, record)
		}
	}
}

// A request for a ticket with nothing to publish, or one asked about a moment ago, opens no
// dialog: any agent can write the request.
func TestPublishAsksOnlyForAFinishedTicketAndNotTwice(t *testing.T) {
	base := publishBox(t)
	os.MkdirAll(filepath.Join(base, "o", "r", "tickets", "PLAT-8"), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "tickets", "PLAT-8", "ticket.md"), []byte("---\nkey: PLAT-8\n---\n"), 0o644)
	cfg := Config{RemoteDir: base, Checkouts: "o/r=" + t.TempDir()}
	asks := 0
	savedAsk, savedUp := approvePublish, publishUp
	approvePublish = func(string, string, string) (bool, error) { asks++; return false, nil }
	publishUp = func(string, string) (string, error) { t.Error("ran up"); return "", nil }
	t.Cleanup(func() { approvePublish, publishUp = savedAsk, savedUp })
	a := &publishAsks{}
	for _, key := range []string{"PLAT-8", "PLAT-9", "PLAT-7", "PLAT-7"} {
		if err := handleEvent(cfg, Event{Type: "publish.requested", Repo: "o/r", Ticket: key}, func(string, string) error { return nil }, a); err != nil {
			t.Fatal(err)
		}
	}
	if asks != 1 {
		t.Errorf("%d dialogs, want 1: PLAT-7's first request", asks)
	}
}
