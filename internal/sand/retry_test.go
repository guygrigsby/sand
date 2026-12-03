package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// retried is the one retried-*.md a retry became, or "" if retry.md was not taken.
func retried(t *testing.T, dir string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "retry.md")); err == nil {
		return ""
	}
	got, _ := filepath.Glob(filepath.Join(dir, "retried-*.md"))
	if len(got) != 1 {
		t.Fatalf("want one retried-*.md, have %v", got)
	}
	return read(t, got[0])
}

func askRetry(t *testing.T, dir string) {
	t.Helper()
	if err := writeAtomic(filepath.Join(dir, "retry.md"), "---\nrequested_at: 2026-12-01T18:00:00Z\nby: operator\n---\n"); err != nil {
		t.Fatal(err)
	}
}

// A failed audit is set aside, kept beside it as a record, and the audit runs again.
func TestRetryRedoesAFailedAudit(t *testing.T) {
	base, worktree, _ := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	fakeAuditor(t, "Use /login to log into a provider")
	Dispatch(base, os.Stdout)
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	Dispatch(base, os.Stdout)
	failedRun := frontMatterValue(read(t, filepath.Join(tdir, "audit-run.md")), "run")
	askRetry(t, tdir)
	fakeAuditor(t, "AUDIT REPORT\nNo findings.")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"audit.failed-" + failedRun + ".md", "audit-run.failed-" + failedRun + ".md"} {
		if _, err := os.Stat(filepath.Join(tdir, kept)); err != nil {
			t.Errorf("the failed audit was not kept as %s", kept)
		}
	}
	if run := frontMatterValue(read(t, filepath.Join(tdir, "audit-run.md")), "run"); run == failedRun || run == "" {
		t.Errorf("no new audit started: audit-run.md names %q", run)
	}
	if got := retried(t, tdir); !strings.Contains(got, "audit") {
		t.Errorf("retried: %q", got)
	}
}

// A resume after a check that did not finish is set aside and the agent resumed again.
func TestRetryRedoesAFailedResume(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	failed := "20261201-110000-bbbbbb"
	repo := filepath.Join(base, "o", "r")
	os.MkdirAll(filepath.Join(repo, "runs", failed), 0o755)
	os.WriteFile(filepath.Join(repo, "runs", failed, "end.md"), []byte("---\noutcome: failed\n---\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit-run.md"), []byte("---\nrun: 20261201-105000-cccccc\n---\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit.md"), []byte("---\noutcome: done\nrun: 20261201-105000-cccccc\n---\n\nleak.go:12\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "audit-resumed.md"), []byte("---\nrun: "+failed+"\n---\n"), 0o644)
	askRetry(t, tdir)
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tdir, "audit-resumed.failed-"+failed+".md")); err != nil {
		t.Error("the failed resume was not kept")
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-resumed.md"))
	if got := read(t, calls); !strings.Contains(got, "--resume") || !strings.Contains(got, "leak.go:12") {
		t.Errorf("the agent was not resumed with the findings again:\n%s", got)
	}
}

// Work that ended without a PR description resumes the agent's session to carry on.
func TestRetryResumesWorkThatFailed(t *testing.T) {
	base, _, calls := dispatchBox(t)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	os.WriteFile(filepath.Join(base, "o", "r", "runs", "20261201-100000-aaaaaa", "end.md"), []byte("---\noutcome: lost\n---\n"), 0o644)
	askRetry(t, tdir)
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if got := retried(t, tdir); !strings.Contains(got, "work") {
		t.Errorf("retried: %q", got)
	}
	files, _ := filepath.Glob(filepath.Join(tdir, "retried-*.md"))
	waitForEnd(t, base, files[0])
	if got := read(t, calls); !strings.Contains(got, "--resume 11111111-1111-4111-8111-111111111111") || !strings.Contains(got, "ended lost") {
		t.Errorf("the agent was not told its last run was lost:\n%s", got)
	}
}

// Nothing failed, or the ticket was withdrawn: the request is answered, and nothing runs.
func TestRetryWithNothingToRetryRunsNothing(t *testing.T) {
	for name, withdrawn := range map[string]bool{"nothing failed": false, "withdrawn": true} {
		base, _, calls := dispatchBox(t)
		tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
		if withdrawn {
			os.WriteFile(filepath.Join(base, "o", "r", "runs", "20261201-100000-aaaaaa", "end.md"), []byte("---\noutcome: failed\n---\n"), 0o644)
			os.WriteFile(filepath.Join(tdir, "withdrawn.md"), []byte("---\nreason: no\n---\n"), 0o644)
		}
		askRetry(t, tdir)
		if err := Dispatch(base, os.Stdout); err != nil {
			t.Fatal(err)
		}
		want := "nothing to retry"
		if withdrawn {
			want = "withdrawn"
		}
		if got := retried(t, tdir); !strings.Contains(got, want) {
			t.Errorf("%s: retried %q", name, got)
		}
		if b, _ := os.ReadFile(calls); len(b) > 0 {
			t.Errorf("%s: ran %s", name, b)
		}
	}
}

// A requester's resume that failed after its answer came is set aside, and it resumes again.
func TestRetryResumesARequesterAgain(t *testing.T) {
	base, _, calls := dispatchBox(t)
	req := helpRequest(t, base, "shedu-4", "---\nfrom: shedu\nto: operator\nticket: PLAT-1\n---\n\nWhich?\n")
	failed := "20261201-110000-dddddd"
	os.MkdirAll(filepath.Join(base, "o", "r", "runs", failed), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "runs", failed, "end.md"), []byte("---\noutcome: failed\n---\n"), 0o644)
	os.WriteFile(filepath.Join(req, "response.md"), []byte("---\nhelper: operator\noutcome: answered\n---\n\nThe dialer.\n"), 0o644)
	os.WriteFile(filepath.Join(req, "resumed.md"), []byte("---\nrun: "+failed+"\n---\n"), 0o644)
	askRetry(t, req)
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(req, "resumed.failed-"+failed+".md")); err != nil {
		t.Error("the failed resume was not kept")
	}
	waitForEnd(t, base, filepath.Join(req, "resumed.md"))
	if got := read(t, calls); !strings.Contains(got, "The dialer.") {
		t.Errorf("the requester was not resumed with the answer again:\n%s", got)
	}
}
