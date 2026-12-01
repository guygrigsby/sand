package sand

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A ticket's PR that conflicts with its base is merged on the box by an agent, once per PR
// head, and the branch is signed and pushed when that merge holds the base: sign and push only,
// so no drafted reply goes out with it.
func TestConflictingPRIsMergedOnTheBoxThenSignedAndPushed(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	branch := "guy/PLAT-7-fix"
	wt := filepath.Join(t.TempDir(), "PLAT-7")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-7")
	os.MkdirAll(tdir, 0o755)
	os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte("---\nkey: PLAT-7\nagent: sobek\nbranch: "+branch+"\n---\n"), 0o644)
	if err := approve("o/r", "PLAT-7"); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(mustRun(t, box, "git", "rev-parse", branch))
	prs := func(oid, state string) {
		t.Setenv("GH_PR_LIST", writeTemp(t, fmt.Sprintf(`[{"number":7,"headRefName":%q,"headRefOid":%q,"baseRefName":"main","mergeable":%q}]`, branch, oid, state)))
	}
	prs(head, "CONFLICTING")
	agent := filepath.Join(t.TempDir(), "merge-agent")
	os.WriteFile(agent, []byte("#!/bin/sh\necho \"$@\" > \"$MERGE_PROMPT\"\ngit merge -q --no-edit origin/main\n"), 0o755)
	prompt := filepath.Join(t.TempDir(), "prompt")
	t.Setenv("MERGE_PROMPT", prompt)
	flagAgent = agent
	var signed []string
	saved := signAndPush
	signAndPush = func(macDir, b, baseBranch, prHead string) error {
		signed = append(signed, macDir+" "+b+" "+baseBranch+" "+prHead[:7])
		prs(strings.Repeat("b", 40), "MERGEABLE") // the push moved the PR's head
		return nil
	}
	t.Cleanup(func() { signAndPush = saved })
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r", BranchPrefix: "guy"}
	show := func(string, string) error { return nil }

	mergeConflicts(cfg, "o/r", show, &strings.Builder{})
	waitForRuns(t, base)
	if got := read(t, prompt); !strings.Contains(got, "origin/main") || !strings.Contains(got, "PLAT-7") {
		t.Errorf("merge prompt: %s", got)
	}
	mergeConflicts(cfg, "o/r", show, &strings.Builder{}) // the merge ran; same PR head, so push
	mergeConflicts(cfg, "o/r", show, &strings.Builder{}) // pushed and mergeable: nothing
	if len(signed) != 1 || signed[0] != "/mac/r "+branch+" main "+head[:7] {
		t.Errorf("signed %q", signed)
	}
	runs, _ := filepath.Glob(filepath.Join(base, "o", "r", "runs", "*", "run.md"))
	if len(runs) != 1 {
		t.Errorf("%d merge runs for one conflict, want 1", len(runs))
	}
}

// A merge agent that gives up is reported once, and the same PR head gets no second agent: the
// operator decides, and a new head after that gets a merge of its own.
func TestAMergeThatFailsIsReportedOnce(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	branch := "guy/PLAT-7-fix"
	mustRun(t, box, "git", "worktree", "add", "-b", branch, filepath.Join(t.TempDir(), "PLAT-7"))
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-7")
	os.MkdirAll(tdir, 0o755)
	os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte("---\nkey: PLAT-7\nagent: sobek\nbranch: "+branch+"\n---\n"), 0o644)
	approve("o/r", "PLAT-7")
	head := strings.TrimSpace(mustRun(t, box, "git", "rev-parse", branch))
	t.Setenv("GH_PR_LIST", writeTemp(t, fmt.Sprintf(`[{"number":7,"headRefName":%q,"headRefOid":%q,"baseRefName":"main","mergeable":"CONFLICTING"}]`, branch, head)))
	agent := filepath.Join(t.TempDir(), "gives-up")
	os.WriteFile(agent, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	flagAgent = agent
	saved := signAndPush
	signAndPush = func(string, string, string, string) error { t.Error("pushed a merge that failed"); return nil }
	t.Cleanup(func() { signAndPush = saved })
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r", BranchPrefix: "guy"}
	var shown []string
	show := func(_, msg string) error { shown = append(shown, msg); return nil }
	mergeConflicts(cfg, "o/r", show, &strings.Builder{})
	waitForRuns(t, base)
	for range 3 {
		mergeConflicts(cfg, "o/r", show, &strings.Builder{})
	}
	if got := strings.Join(shown, "\n"); strings.Count(got, "ended failed") != 1 {
		t.Errorf("shown:\n%s", got)
	}
	if runs, _ := filepath.Glob(filepath.Join(base, "o", "r", "runs", "*", "run.md")); len(runs) != 1 {
		t.Errorf("%d merge runs for one head, want 1", len(runs))
	}
}

// The box writes merge-run.md and every run's end.md, so a forged pair naming the PR's head and
// a finished run is not a merge: the Mac pushes only for a merge it started and recorded itself.
func TestAForgedMergeRecordGetsNothingSigned(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	branch := "guy/PLAT-7-fix"
	mustRun(t, box, "git", "worktree", "add", "-b", branch, filepath.Join(t.TempDir(), "PLAT-7"))
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-7")
	os.MkdirAll(tdir, 0o755)
	os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte("---\nkey: PLAT-7\nbranch: "+branch+"\n---\n"), 0o644)
	approve("o/r", "PLAT-7")
	head := strings.TrimSpace(mustRun(t, box, "git", "rev-parse", branch))
	t.Setenv("GH_PR_LIST", writeTemp(t, fmt.Sprintf(`[{"number":7,"headRefName":%q,"headRefOid":%q,"baseRefName":"main","mergeable":"CONFLICTING"}]`, branch, head)))
	forged := "20261201-090000-ffffff"
	os.WriteFile(filepath.Join(tdir, "merge-run.md"), []byte("---\nrun: "+forged+"\nhead: "+head+"\n---\n"), 0o644)
	os.MkdirAll(filepath.Join(base, "o", "r", "runs", forged), 0o755)
	os.WriteFile(filepath.Join(base, "o", "r", "runs", forged, "end.md"), []byte("---\noutcome: finished\n---\n"), 0o644)
	flagAgent = "true"
	saved := signAndPush
	signAndPush = func(string, string, string, string) error { t.Error("signed for a forged merge"); return nil }
	t.Cleanup(func() { signAndPush = saved })
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r", BranchPrefix: "guy"}
	mergeConflicts(cfg, "o/r", func(string, string) error { return nil }, &strings.Builder{})
	if rec, ok := mergeRecord("o/r", "PLAT-7"); !ok || rec.run == forged {
		t.Errorf("the Mac's record is %+v %v; want a merge of its own started", rec, ok)
	}
}

// ticket.md names the branch, and the box writes ticket.md: an approved ticket pointed at another
// ticket's branch gets nothing merged, signed or published.
func TestAnApprovalActsOnlyOnItsOwnBranch(t *testing.T) {
	base, _ := harness(t)
	cfg := Config{Host: "box", RemoteDir: base, Checkouts: "o/r=/mac/r", BranchPrefix: "guy"}
	readyTicket(t, base, "PLAT-7", "guy/PLAT-9-fix")
	approve("o/r", "PLAT-7")
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":9,"headRefName":"guy/PLAT-9-fix","headRefOid":"`+strings.Repeat("a", 40)+`","baseRefName":"main","mergeable":"CONFLICTING"}]`))
	savedUp, savedSign := publishUp, signAndPush
	publishUp = func(string, string) (string, error) { t.Error("published another ticket's branch"); return "", nil }
	signAndPush = func(string, string, string, string) error { t.Error("signed another ticket's branch"); return nil }
	t.Cleanup(func() { publishUp, signAndPush = savedUp, savedSign })
	show := func(string, string) error { return nil }
	publishApproved(cfg, "o/r", show, &strings.Builder{})
	mergeConflicts(cfg, "o/r", show, &strings.Builder{})
	if _, ok := mergeRecord("o/r", "PLAT-7"); ok {
		t.Error("started a merge on another ticket's branch")
	}
}
