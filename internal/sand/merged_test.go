package sand

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A merged PR whose head is the box's branch head has nothing on the box that GitHub lacks, so
// its worktree and branch go and merged.md frees the agent. A worktree with changes of its own,
// or a branch that moved on after the PR's head, keeps everything and is reported.
func TestCleanMergedRemovesOnlyWhatGitHubHas(t *testing.T) {
	base, box, topic, other, moved := mergedBox(t)
	cfg := Config{Host: "box", RemoteDir: base}
	reports, err := cleanMerged(cfg, Target{Owner: "o", Repo: "r"}, box)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(topic); !os.IsNotExist(err) {
		t.Errorf("PLAT-1's worktree is still there: %v", err)
	}
	if out := mustRun(t, box, "git", "branch", "--list", "topic"); strings.TrimSpace(out) != "" {
		t.Errorf("PLAT-1's branch is still there: %q", out)
	}
	if got := read(t, filepath.Join(base, "o", "r", "tickets", "PLAT-1", "merged.md")); !strings.Contains(got, "pr: 42") {
		t.Errorf("merged.md: %q", got)
	}
	for key, wt := range map[string]string{"PLAT-2": other, "PLAT-3": moved} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("%s's worktree went: %v", key, err)
		}
		if _, err := os.Stat(filepath.Join(base, "o", "r", "tickets", key, "merged.md")); err == nil {
			t.Errorf("%s recorded as merged", key)
		}
	}
	all := strings.Join(reports, "\n")
	for _, want := range []string{"PLAT-2", "PLAT-3"} {
		if !strings.Contains(all, want) {
			t.Errorf("no report for %s:\n%s", want, all)
		}
	}
	live, err := liveAssignments(cfg, Target{Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := live["PLAT-1"]; ok {
		t.Error("a merged ticket still holds its agent")
	}
}

// mergedBox is a box with three ticket worktrees whose PRs merged: PLAT-1's clean at the PR's
// head, PLAT-2's with a file of its own, PLAT-3's with a commit after the PR's head.
func mergedBox(t *testing.T) (base, box, topic, other, moved string) {
	t.Helper()
	dir, remote := signRepo(t)
	base, _ = harness(t)
	box, topic, other = boxWithBranches(t, dir, remote, `[]`)
	moved = filepath.Join(t.TempDir(), "moved")
	mustRun(t, box, "git", "worktree", "add", "-b", "moved", moved)
	mustRun(t, moved, "git", "commit", "--allow-empty", "-q", "-m", "after the PR's head")
	head := func(b string) string { return strings.TrimSpace(mustRun(t, box, "git", "rev-parse", "refs/heads/"+b)) }
	prs := fmt.Sprintf(`[{"number":42,"headRefName":"topic","headRefOid":"%s","mergedAt":"2026-12-01T10:00:00Z"},`+
		`{"number":43,"headRefName":"other","headRefOid":"%s","mergedAt":"2026-12-01T10:00:00Z"},`+
		`{"number":44,"headRefName":"moved","headRefOid":"%s","mergedAt":"2026-12-01T10:00:00Z"}]`,
		head("topic"), head("other"), head("topic"))
	t.Setenv("GH_PR_LIST", writeTemp(t, prs))
	if err := os.WriteFile(filepath.Join(other, "notes.txt"), []byte("only here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for key, branch := range map[string]string{"PLAT-1": "topic", "PLAT-2": "other", "PLAT-3": "moved"} {
		d := filepath.Join(base, "o", "r", "tickets", key)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "ticket.md"), []byte("---\nkey: "+key+"\nagent: djinn\nbranch: "+branch+"\nworktree: /wherever\n---\n"), 0o644)
	}
	return base, box, topic, other, moved
}

// watch sweeps every repo with tickets on the box, and tells the operator about a merged ticket
// it had to leave once, not on every sweep.
func TestMergedSweepReportsEachThingOnce(t *testing.T) {
	base, _, topic, _, _ := mergedBox(t) // ~/projects/r is the box's checkout
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r"}
	// A repo the Mac does not check out is not swept: any agent can mint ticket directories,
	// and each one would cost a gh call on the operator's account.
	minted := filepath.Join(base, "evil", "spam", "tickets", "SPAM-1")
	os.MkdirAll(minted, 0o755)
	os.WriteFile(filepath.Join(minted, "ticket.md"), []byte("---\nkey: SPAM-1\nagent: rukh\nbranch: spam\n---\n"), 0o644)
	var shown []string
	seen := map[string]bool{}
	show := func(title, msg string) error { shown = append(shown, title+" "+msg); return nil }
	for range 2 {
		sweepMerged(cfg, seen, show, &strings.Builder{})
	}
	if _, err := os.Stat(topic); !os.IsNotExist(err) {
		t.Errorf("the sweep left PLAT-1's worktree: %v", err)
	}
	if got := strings.Join(shown, "\n"); strings.Count(got, "PLAT-2") != 1 || strings.Count(got, "PLAT-3") != 1 {
		t.Errorf("shown:\n%s", got)
	}
	if strings.Contains(read(t, os.Getenv("GH_LOG")), "evil/spam") {
		t.Error("asked GitHub about a repo the Mac does not check out")
	}
}
