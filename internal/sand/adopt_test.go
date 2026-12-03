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
