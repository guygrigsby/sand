package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mainAhead puts two unsigned commits on main past origin/main, the state a box working straight
// on main leaves, and returns origin/main before them.
func mainAhead(t *testing.T, dir string) string {
	t.Helper()
	mustRun(t, dir, "git", "switch", "--quiet", "main")
	before := mustRun(t, dir, "git", "rev-parse", "origin/main")
	commit(t, dir, "m1.txt", "one\n", "main: one")
	commit(t, dir, "m2.txt", "two\n", "main: two")
	return before
}

// Without the opt-in, main is never rewritten, whatever the caller says.
func TestSignRefusesMainWithoutTheOptIn(t *testing.T) {
	dir, _ := signRepo(t)
	mainAhead(t, dir)
	var out strings.Builder
	o := signOpts(&out, "")
	o.Branch = "main"
	if _, err := Sign(o); err == nil || !strings.Contains(err.Error(), "protected branch main") {
		t.Fatalf("want the protected-branch refusal, got %v", err)
	}
}

// With it, only main's commits not yet on origin/main are signed, and the push is a fast forward.
func TestSignMainSignsOnlyUnpublishedCommitsAndFastForwards(t *testing.T) {
	dir, remote := signRepo(t)
	published := mainAhead(t, dir)
	var out strings.Builder
	o := signOpts(&out, "")
	o.Branch, o.Main, o.Push = "main", true, true
	res, err := Sign(o)
	if err != nil {
		t.Fatalf("sign main: %v\n%s", err, out.String())
	}
	if res.Rewritten != 2 || !res.Pushed {
		t.Errorf("rewrote %d, pushed %v, want 2 and true\n%s", res.Rewritten, res.Pushed, out.String())
	}
	head := mustRun(t, dir, "git", "rev-parse", "main")
	if mustRun(t, dir, "git", "--git-dir", remote, "rev-parse", "main") != head {
		t.Error("origin/main did not move to the signed head")
	}
	if mustRun(t, dir, "git", "merge-base", "--is-ancestor", published, head) != "" {
		t.Error("the published commit is not under the new head")
	}
	if !strings.Contains(mustRun(t, dir, "git", "cat-file", "commit", head), "gpgsig ") {
		t.Error("head not signed")
	}
}

// A main that GitHub moved past is merged on the box first, never forced.
func TestSignMainRefusesWhenTheRemoteMoved(t *testing.T) {
	dir, remote := signRepo(t)
	mainAhead(t, dir)
	other := filepath.Join(t.TempDir(), "other")
	mustRun(t, filepath.Dir(other), "git", "clone", "--quiet", remote, other)
	for _, kv := range [][2]string{{"user.name", "o"}, {"user.email", "o@example.invalid"}} {
		mustRun(t, other, "git", "config", kv[0], kv[1])
	}
	commit(t, other, "o.txt", "o\n", "elsewhere")
	mustRun(t, other, "git", "push", "--quiet", "origin", "main")
	moved := mustRun(t, other, "git", "rev-parse", "HEAD")
	var out strings.Builder
	o := signOpts(&out, "")
	o.Branch, o.Main, o.Push = "main", true, true
	_, err := Sign(o)
	if mustRun(t, dir, "git", "--git-dir", remote, "rev-parse", "main") != moved {
		t.Fatalf("rewound or forced origin/main; err=%v\n%s", err, out.String())
	}
	if err == nil || !strings.Contains(err.Error(), "Merge it on the box") {
		t.Errorf("want a refusal saying to merge on the box, got %v\n%s", err, out.String())
	}
	_ = os.Getenv
}

// boxOnMain is a box whose primary checkout is on main, at ~/projects/r and ~/projects/repo, as
// sand's own box is.
func boxOnMain(t *testing.T, dir string) string {
	t.Helper()
	box := boxWorkingCheckout(t, dir, "main")
	for _, kv := range [][2]string{{"user.name", "Sand Test"}, {"user.email", "sand@example.invalid"}} {
		mustRun(t, box, "git", "config", kv[0], kv[1])
	}
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"r", "repo"} {
		if err := os.Symlink(box, filepath.Join(home, "projects", name)); err != nil {
			t.Fatal(err)
		}
	}
	ssh := filepath.Join(t.TempDir(), "ssh-login-home")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nshift\ncd \"$HOME\" || exit 1\nexec $(command -v zsh >/dev/null && echo zsh -f || echo /bin/sh) -c \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	mustRun(t, dir, "git", "config", "url."+box+".insteadOf", "box:projects/repo")
	t.Setenv("GH_PR_LIST", writeTemp(t, "[]"))
	flagPR, flagBase = "", "main"
	t.Cleanup(func() { flagBase = "" })
	return box
}

func writeTemp(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A repo in push_main has its box's main signed and fast-forwarded by `up`, with no PR.
func TestUpPushesMainForAnOptedInRepo(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	mustRun(t, dir, "git", "switch", "--quiet", "main")
	box := boxOnMain(t, dir)
	commit(t, box, "m.txt", "m\n", "main: straight to main")
	t.Setenv("SAND_PUSH_MAIN", "o/r")
	cmd := upCmd()
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	head := mustRun(t, remote, "git", "rev-parse", "main")
	if !strings.Contains(mustRun(t, remote, "git", "cat-file", "commit", head), "gpgsig ") {
		t.Errorf("origin/main is not the signed commit\n%s", out())
	}
	if mustRun(t, box, "git", "rev-parse", "HEAD") != head {
		t.Error("the box was not realigned to the signed main")
	}
}

// Without the opt-in, up leaves main alone, as before.
func TestUpLeavesMainAloneWithoutTheOptIn(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	mustRun(t, dir, "git", "switch", "--quiet", "main")
	box := boxOnMain(t, dir)
	commit(t, box, "m.txt", "m\n", "main: straight to main")
	before := mustRun(t, remote, "git", "rev-parse", "main")
	cmd := upCmd()
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	captureStdout(t)
	_ = runUp(cmd, nil)
	if mustRun(t, remote, "git", "rev-parse", "main") != before {
		t.Error("pushed main for a repo that did not opt in")
	}
}

// Declining main's push says how to push it by hand. That is a plain push: main is never forced,
// and a lease read from a stale tracking ref could rewind it.
func TestDecliningMainsPushNeverAdvisesAForce(t *testing.T) {
	dir, _ := signRepo(t)
	mainAhead(t, dir)
	var out strings.Builder
	o := signOpts(&out, "n\n")
	o.Branch, o.Main = "main", true
	if _, err := Sign(o); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := out.String(); strings.Contains(got, "force") || !strings.Contains(got, "git push origin main") {
		t.Errorf("declining main's push advised:\n%s", got)
	}
}

// A signing key missing from the GitHub account signs fine here and lands unverified there. The PR
// path asks GitHub; main's has to too.
func TestUpChecksGitHubVerifiedTheMainItPushed(t *testing.T) {
	dir, _ := signRepo(t)
	harness(t)
	mustRun(t, dir, "git", "switch", "--quiet", "main")
	box := boxOnMain(t, dir)
	commit(t, box, "m.txt", "m\n", "main: straight to main")
	t.Setenv("SAND_PUSH_MAIN", "o/r")
	t.Setenv("GH_UNVERIFIED", "1")
	cmd := upCmd()
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	err := runUp(cmd, nil)
	if printed := out(); err == nil || !strings.Contains(printed, "not verified") {
		t.Errorf("want main's unverified head reported, got %v\n%s", err, printed)
	}
}
