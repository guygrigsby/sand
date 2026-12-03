package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A branch made on the box by hand is asked about once, in a dialog, and on a yes becomes a ticket:
// a task number under the run board's lock, its ticket.md, the Mac's adoption and approval, and
// the agent that drafts its PR. The checks and the sweep take it from there, as for any ticket.
func TestUpAdoptsABranchMadeByHandOnAYes(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	_, _, other := boxWithBranches(t, dir, remote, `[]`)
	commit(t, other, "other.txt", "other\n", "other: work")
	os.MkdirAll(base, 0o755)
	if err := os.WriteFile(filepath.Join(base, "task-number"), []byte("10007\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	saved := askOperator
	askOperator = func(msg string) (bool, error) { asked = append(asked, msg); return strings.Contains(msg, "other"), nil }
	t.Cleanup(func() { askOperator = saved })
	cmd := upCmd()
	flagAgent = "true"
	cmd.SetIn(strings.NewReader(""))
	captureStdout(t)
	runUp(cmd, nil)

	tm := read(t, filepath.Join(base, "o", "r", "tickets", "10007", "ticket.md"))
	for _, want := range []string{"key: \"10007\"", "branch: other", "source: adopted", "base_commit: "} {
		if !strings.Contains(tm, want) {
			t.Errorf("ticket.md missing %q:\n%s", want, tm)
		}
	}
	if got := strings.TrimSpace(read(t, filepath.Join(base, "task-number"))); got != "10008" {
		t.Errorf("task-number is %q, want 10008", got)
	}
	if key, ok := branchTicket(Config{BranchPrefix: "guy"}, "o/r", "other"); !ok || key != "10007" || !isApproved("o/r", "10007") {
		t.Errorf("not adopted and approved on the Mac: %q %v", key, ok)
	}
	if _, err := os.Stat(filepath.Join(base, "o", "r", "tickets", "10007", "ticket.md")); err != nil {
		t.Fatal(err)
	}
	// The other hand-made branches were declined, and are not asked about again.
	n := len(asked)
	cmd = upCmd()
	flagAgent = "true"
	cmd.SetIn(strings.NewReader(""))
	captureStdout(t)
	waitForRuns(t, base)
	runUp(cmd, nil)
	for _, m := range asked[n:] {
		if !strings.Contains(m, "other") {
			t.Errorf("asked again about a declined branch: %q", m)
		}
	}
}

// A check's findings with no session to resume, an adopted branch's, go to a fresh agent in the
// ticket's worktree rather than nobody: before, the gate counted them answered and the PR opened
// with every finding unread.
func TestFindingsWithNoSessionGetAFreshAgent(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	os.RemoveAll(filepath.Join(base, "o", "r", "runs", "20261201-100000-aaaaaa")) // no work run: no session
	p := filepath.Join(tdir, "ticket.md")
	os.WriteFile(p, []byte(strings.Replace(read(t, p), "agent: shedu", "agent: local\nsource: adopted", 1)), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit-run.md"), []byte("---\nrun: 20261201-105000-cccccc\n---\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit.md"), []byte("---\noutcome: done\nrun: 20261201-105000-cccccc\n---\n\nleak.go:12 the fd leaks\n"), 0o644)
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-resumed.md"))
	got := read(t, calls)
	if !strings.Contains(got, "leak.go:12") || strings.Contains(got, "--resume") || !strings.Contains(got, "--session-id") {
		t.Errorf("the findings did not go to a fresh agent:\n%s", got)
	}
}

// The adoption is filed under a name made safe for a file, and two branches can share that name:
// guy/foo and guy-foo. One yes adopts one branch, so the record holds the branch it was for.
func TestAnAdoptionCoversOnlyItsOwnBranch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := recordAdoption("o/r", "guy/foo", "10001"); err != nil {
		t.Fatal(err)
	}
	if key, ok := branchTicket(Config{BranchPrefix: "kim"}, "o/r", "guy/foo"); !ok || key != "10001" {
		t.Errorf("the adopted branch: %q %v", key, ok)
	}
	if key, ok := branchTicket(Config{BranchPrefix: "kim"}, "o/r", "guy-foo"); ok {
		t.Errorf("guy-foo took guy/foo's adoption as %q", key)
	}
}

// An adopted ticket's findings must have been answered by a run: the box writes ticket.md, so an
// agent that edits its own to source: local, or blanks its worktree, gets "run: none" from
// dispatch. For a ticket the Mac adopted, the gate does not take that as answered.
func TestTheGateWantsARunAnsweringAnAdoptedTicket(t *testing.T) {
	base, _ := harness(t)
	auditDone(t, base, "10007")
	os.WriteFile(filepath.Join(base, "o", "r", "tickets", "10007", "peer-review-resumed.md"), []byte("---\nrun: none\nwhy: no session to resume\n---\n"), 0o644)
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	target := Target{Owner: "o", Repo: "r", Ticket: "10007"}
	if err := checkAudit(cfg, target); err != nil {
		t.Fatalf("a ticket nobody adopted still takes run: none: %v", err)
	}
	recordAdoption("o/r", "made-by-hand", "10007")
	if err := checkAudit(cfg, target); err == nil {
		t.Error("an adopted ticket's findings passed the gate with nobody answering them")
	}
}
