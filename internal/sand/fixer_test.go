package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A ticket's failed step brings nahid in, once for that failure: with full tools, in the
// ticket's worktree, told what failed and where its log is.
func TestNahidComesOnceForAFailedStep(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	fakeAuditor(t, "Use /login to log into a provider")
	Dispatch(base, os.Stdout)
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	if err := Dispatch(base, os.Stdout); err != nil { // records the audit as failed, and calls nahid
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "fix-run.md"))
	got := read(t, calls)
	for _, want := range []string{"You are nahid", "audit", "bypassPermissions", "--model claude-fable-5-1"} {
		if !strings.Contains(got, want) {
			t.Errorf("nahid was not started with %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "--allowedTools") {
		t.Errorf("nahid was given a read-only helper's tools:\n%s", got)
	}
	before := strings.Count(got, "You are nahid")
	Dispatch(base, os.Stdout)
	if n := strings.Count(read(t, calls), "You are nahid"); n != before {
		t.Errorf("nahid came %d times for one failure", n)
	}
}

// Two fixes a ticket at most: a step that fails again after them is the operator's, so a box
// that keeps breaking cannot become a loop of opus runs.
func TestNahidStopsAfterTwoFixes(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	os.WriteFile(filepath.Join(tdir, "audit-run.md"), []byte("---\nrun: 20261201-100500-cccccc\n---\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit.md"), []byte("---\noutcome: failed\nrun: 20261201-100500-cccccc\n---\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "fix-run.md"), []byte("---\nrun: 20261201-100400-dddddd\nfor: audit 20261201-100300-eeeeee\nfixes: 2\n---\n"), 0o644)
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "You are nahid") {
		t.Errorf("nahid came a third time:\n%s", b)
	}
}

// An agent can ask nahid like any agent, and nahid answers with the tools to change things,
// where a helper only reads.
func TestHelpToNahidHasFullTools(t *testing.T) {
	base, _, calls := dispatchBox(t)
	req := helpRequest(t, base, "shedu-5", "---\nfrom: shedu\nto: nahid\nticket: PLAT-1\n---\n\ngo is not on PATH in this worktree.\n")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(req, "helper.md"))
	got := read(t, calls)
	if !strings.Contains(got, "You are nahid") || !strings.Contains(got, "bypassPermissions") || strings.Contains(got, "--allowedTools") {
		t.Errorf("nahid's help run:\n%s", got)
	}
}
