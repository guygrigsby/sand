package sand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// boxWithBranches is a box whose primary checkout is on feature with topic and other in linked
// worktrees and one detached worktree, each worktree's commits ahead of origin/main. prs is the
// open PR list GitHub reports. It returns the box and the two worktrees.
func boxWithBranches(t *testing.T, dir, remote, prs string) (box, topic, other string) {
	t.Helper()
	box, topic = boxWithTopicWorktree(t, dir)
	other = filepath.Join(t.TempDir(), "other")
	mustRun(t, box, "git", "worktree", "add", "-b", "other", other)
	mustRun(t, box, "git", "worktree", "add", "--detach", filepath.Join(t.TempDir(), "detached"))
	mustRun(t, box, "git", "remote", "add", "origin", remote)
	mustRun(t, box, "git", "fetch", "--quiet", "origin")
	for _, kv := range [][2]string{{"user.name", "Box Agent"}, {"user.email", "sand@example.invalid"}} {
		mustRun(t, box, "git", "config", kv[0], kv[1])
	}
	mustRun(t, dir, "git", "config", "url."+other+".insteadOf", "box:"+other)
	mustRun(t, dir, "git", "config", "url."+box+".insteadOf", "box:projects/repo")
	list := filepath.Join(t.TempDir(), "prs.json")
	if err := os.WriteFile(list, []byte(prs), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_PR_LIST", list)
	// #43 is the same review on the other branch, so each PR's threads land in its own place.
	f43 := filepath.Join(t.TempDir(), "fixture-43.json")
	body := strings.NewReplacer(`"number":42`, `"number":43`, `"headRefName":"topic"`, `"headRefName":"other"`,
		"pull/42", "pull/43").Replace(fixture)
	if err := os.WriteFile(f43, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_FIXTURE_43", f43)
	flagPR, flagBase = "", "main"
	t.Cleanup(func() { flagBase = "" })
	return box, topic, other
}

const twoPRs = `[{"number":42,"url":"https://github.com/o/r/pull/42","title":"Fix the thing","headRefName":"topic","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
 {"number":43,"url":"https://github.com/o/r/pull/43","title":"Other thing","headRefName":"other","headRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]`

func TestBoxBranchesListsEveryCheckoutWithItsPR(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	boxWithBranches(t, dir, remote, twoPRs)
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := boxBranches(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, b := range got {
		labels = append(labels, b.label())
	}
	if want := "feature (no PR)|#42 topic|#43 other"; strings.Join(labels, "|") != want {
		t.Errorf("got %q, want %q (detached skipped)", strings.Join(labels, "|"), want)
	}
}

func TestBoxBranchesStopsWhenTheBoxDoesNotAnswer(t *testing.T) {
	harness(t)
	ssh := filepath.Join(t.TempDir(), "ssh-down")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	saved := sshBackoff
	sshBackoff = []time.Duration{0, 0}
	t.Cleanup(func() { sshBackoff = saved })
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	_, err := boxBranches(cfg)
	if err == nil || !strings.Contains(err.Error(), "after 3 tries") || !strings.Contains(err.Error(), "ssh box true") {
		t.Fatalf("want an unreachable-box stop with the command to check, got %v", err)
	}
}

// One branch failing must not leave the others' work undone, and the run still fails so the
// shortcut that started it says so.
func TestEachBoxBranchKeepsGoingPastAFailure(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	boxWithBranches(t, dir, remote, twoPRs)
	out := captureStdout(t)
	var ran []string
	err := eachBoxBranch(nil, func(b boxBranch) error {
		ran = append(ran, b.target.Branch)
		switch b.target.Branch {
		case "topic":
			return errors.New("box has uncommitted files\n  commit them there")
		case "feature":
			return errNothingToDo
		}
		return nil
	})
	if strings.Join(ran, ",") != "feature,topic,other" {
		t.Errorf("ran %v, want every branch", ran)
	}
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Errorf("want one failure reported, got %v", err)
	}
	printed := out()
	for _, want := range []string{"nothing  feature (no PR)", "FAILED   #42 topic", "commit them there", "ok       #43 other"} {
		if !strings.Contains(printed, want) {
			t.Errorf("summary missing %q:\n%s", want, printed)
		}
	}
}

// The agents run at once, one per worktree: each waits until the other has started, so run one
// after another the first would give up and the test fails.
func TestPullStartsEveryPRsAgentAtOnce(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	_, topic, other := boxWithBranches(t, dir, remote, twoPRs)
	barrier, cwds := t.TempDir(), filepath.Join(t.TempDir(), "cwds")
	t.Setenv("BARRIER", barrier)
	t.Setenv("CWDS", cwds)
	agent := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(agent, []byte(`#!/bin/sh
touch "$BARRIER/$$"
i=0
while [ "$(ls "$BARRIER" | wc -l)" -lt 2 ]; do
  sleep 0.1; i=$((i+1)); [ $i -gt 100 ] && { echo "alone"; exit 3; }
done
pwd >> "$CWDS"
echo "working in $(basename "$(pwd)")"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	flagNoAgent, flagAgent = false, agent
	out := captureStdout(t)
	if err := runPull(nil); err != nil {
		t.Fatalf("pull: %v\n%s", err, out())
	}
	waitForRuns(t, base)
	got := strings.Split(strings.TrimSpace(read(t, cwds)), "\n")
	if len(got) != 2 || !(slices.Contains(got, topic) && slices.Contains(got, other)) {
		t.Errorf("agents ran in %v, want %s and %s", got, topic, other)
	}
	printed := out()
	for _, want := range []string{"started  #42 topic", "started  #43 other"} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	for _, n := range []string{"42", "43"} {
		if _, err := os.Stat(filepath.Join(base, "o", "r", "pr-"+n, "index.md")); err != nil {
			t.Errorf("no threads for #%s: %v", n, err)
		}
	}
}

func TestPushPostsEveryPRsReplies(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	boxWithBranches(t, dir, remote, twoPRs)
	captureStdout(t)
	if err := runPull(nil); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"42", "43"} {
		p := filepath.Join(base, "o", "r", "pr-"+n, "c-2043881.md")
		if err := os.WriteFile(p, []byte(read(t, p)+"\nClosed it.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runPush(nil); err != nil {
		t.Fatalf("push: %v", err)
	}
	log := read(t, ghLog)
	for _, n := range []string{"42", "43"} {
		if !strings.Contains(log, "repos/o/r/pulls/"+n+"/comments/2043881/replies") {
			t.Errorf("no reply posted on #%s:\n%s", n, log)
		}
	}
}

// Drafting is the review step before anything is public: every branch without a PR gets an
// agent and a draft of its own, an existing draft is kept, and nothing is opened.
func TestPRCreateDraftsEveryBranchWithoutAPR(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[{"number":42,"url":"https://github.com/o/r/pull/42","title":"Fix the thing","headRefName":"topic","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]`)
	drafts := filepath.Join(base, "o", "r", "pr-draft")
	kept := filepath.Join(drafts, "other")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "Edited title\n", "pr-description.md": "Edited body\n"} {
		if err := os.WriteFile(filepath.Join(kept, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	agent := filepath.Join(t.TempDir(), "draft-pr")
	prompt := filepath.Join(t.TempDir(), "prompt")
	t.Setenv("PR_PROMPT", prompt)
	if err := os.WriteFile(agent, []byte(`#!/bin/sh
printf '%s\n' "$@" > "$PR_PROMPT"
d=$(printf '%s\n' "$@" | sed -n 's|.* to \(.*\)/pr-title.txt.*|\1|p')
mkdir -p "$d"
echo "Title for $(git branch --show-current)" > "$d/pr-title.txt"
echo "Body." > "$d/pr-description.md"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := prCreateCmd() // registering its flags resets --agent, so the fake goes in after
	flagAgent = agent
	out := captureStdout(t)
	if err := runPRCreate(cmd); err != nil {
		t.Fatalf("pr create: %v\n%s", err, out())
	}
	waitForRuns(t, base)
	if got, _ := os.ReadFile(filepath.Join(drafts, "feature", "pr-title.txt")); string(got) != "Title for feature\n" {
		t.Errorf("feature draft title %q\n%s", got, out())
	}
	if got := read(t, filepath.Join(kept, "pr-title.txt")); got != "Edited title\n" {
		t.Errorf("redrafted over an existing draft: %q", got)
	}
	if strings.Contains(read(t, ghLog), "pr\ncreate") {
		t.Errorf("pr create opened a PR:\n%s", read(t, ghLog))
	}
	printed := out()
	for _, want := range []string{"started  feature (no PR)", "nothing  other (no PR): a draft is already at"} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	if mustRun(t, box, "git", "branch", "--show-current") != "feature" {
		t.Error("drafting moved the box's primary checkout")
	}
	for _, want := range []string{"voice skills", "pr-description register", "~/.claude/voice/rules.md",
		"~/.claude/voice/voice.md", "sample-source report", "no linked issue", "branch feature", "origin/main"} {
		if !strings.Contains(read(t, prompt), want) {
			t.Errorf("agent prompt missing %q:\n%s", want, read(t, prompt))
		}
	}
}

// A branch named for an issue keeps its draft in the issue's directory, falls back to the
// issue's title, and its body reaches GitHub byte for byte.
func TestUpOpensAnIssueBranchFromItsDraft(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	branch := "guy/42-fix-the-thing-safely"
	wt := filepath.Join(t.TempDir(), "issue")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "fd.txt", "closed\n", "fd: close it")
	mustRun(t, dir, "git", "config", "url."+wt+".insteadOf", "box:"+wt)
	issueDir := filepath.Join(base, "o", "r", "issue-42")
	if err := os.MkdirAll(issueDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "Close descriptors on every return path.\n\n```go\ndefer f.Close()\n```\n"
	if err := os.WriteFile(filepath.Join(issueDir, "pr-description.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("")) // nobody to answer: a draft opens without asking
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	log := read(t, ghLog)
	if !strings.Contains(log, "--head\n"+branch+"\n") || !strings.Contains(log, "Fix the thing, safely!") {
		t.Errorf("did not open the issue branch under the issue's title:\n%s", log)
	}
	if got := read(t, os.Getenv("GH_PR_BODY")); got != body {
		t.Errorf("PR body changed\nwant:\n%s\ngot:\n%s", body, got)
	}
}

// `up` opens a PR for every branch with a draft, and leaves a branch without one alone.
func TestUpOpensAPRForEveryDraft(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	_, _, other := boxWithBranches(t, dir, remote, `[]`)
	commit(t, other, "other.txt", "other\n", "other: work")
	draft := filepath.Join(base, "o", "r", "pr-draft", "other")
	if err := os.MkdirAll(draft, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "Other work\n", "pr-description.md": "Does the other thing.\n"} {
		if err := os.WriteFile(filepath.Join(draft, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	featureBefore := mustRun(t, dir, "git", "rev-parse", "feature")
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("y\n")) // a branch with no PR is asked about even under --yes
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	log := read(t, ghLog)
	if !strings.Contains(log, "create\n--repo\no/r\n--head\nother\n") || !strings.Contains(log, "Other work") {
		t.Errorf("did not open the drafted PR:\n%s", log)
	}
	// pr create's --head, not the PR lookup's, which asks about every branch by name.
	if strings.Contains(log, "create\n--repo\no/r\n--head\nfeature\n") || strings.Contains(log, "create\n--repo\no/r\n--head\ntopic\n") {
		t.Errorf("opened a PR for a branch with no draft:\n%s", log)
	}
	if got := mustRun(t, remote, "git", "cat-file", "commit", "other"); !strings.Contains(got, "gpgsig ") {
		t.Error("the opened branch was not signed before it was pushed")
	}
	if mustRun(t, dir, "git", "rev-parse", "feature") != featureBefore {
		t.Error("signed a branch with no draft")
	}
	// A branch with no draft is asked about for adoption; here there is no dialog to ask in.
	if printed := out(); !strings.Contains(printed, "nothing  feature (no PR): could not ask whether to adopt it") {
		t.Errorf("summary does not say feature could not be asked about:\n%s", printed)
	}
}

// A box branch name reaches git argv on the Mac, so one shaped like an option is refused where
// it enters: `--tags` as a fetch argument imports every box tag.
func TestBoxBranchesRefusesANameShapedLikeAnOption(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, twoPRs)
	mustRun(t, box, "git", "update-ref", "refs/heads/--tags", "HEAD")
	evil := filepath.Join(t.TempDir(), "evil")
	mustRun(t, box, "git", "worktree", "add", "-b", "decoy", evil)
	mustRun(t, evil, "git", "symbolic-ref", "HEAD", "refs/heads/--tags")
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	out := captureStdout(t)
	got, err := boxBranches(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range got {
		if b.target.Branch == "--tags" {
			t.Fatalf("kept a branch named --tags\n%s", out())
		}
	}
}

// Two open PRs from one head is legal on GitHub. Picking the first would post one PR's replies
// on the other, so the branch fails and names both.
func TestBoxBranchesRefusesTwoPRsForOneBranch(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	boxWithBranches(t, dir, remote, `[{"number":42,"headRefName":"topic"},{"number":44,"headRefName":"topic"}]`)
	out := captureStdout(t)
	var ran []string
	err := eachBoxPR(func(args []string) error { ran = append(ran, args[0]); return nil })
	if slices.Contains(ran, "42") || slices.Contains(ran, "44") {
		t.Errorf("acted on topic with two PRs: %v", ran)
	}
	if err == nil || !strings.Contains(out(), "#42 and #44") {
		t.Errorf("want topic failed naming both PRs, got %v\n%s", err, out())
	}
}

// A draft the box cannot read back is not a missing draft: redrafting would clear one the
// operator may have edited.
func TestPRCreateKeepsADraftItCannotRead(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[{"number":42,"headRefName":"topic"},{"number":43,"headRefName":"other"}]`)
	kept := filepath.Join(base, "o", "r", "pr-draft", "feature")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "\n", "pr-description.md": "Hand edited.\n"} {
		if err := os.WriteFile(filepath.Join(kept, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := prCreateCmd()
	flagAgent = "/bin/true"
	captureStdout(t)
	if err := runPRCreate(cmd); err == nil {
		t.Error("reported success over a draft it could not read")
	}
	if got := read(t, filepath.Join(kept, "pr-description.md")); got != "Hand edited.\n" {
		t.Errorf("cleared the operator's draft: %q", got)
	}
}

// A lookup that never reached the box must not send an agent to the primary checkout, which has
// some other branch out.
func TestTargetCheckoutFailsWhenTheBoxDoesNotAnswer(t *testing.T) {
	harness(t)
	ssh := filepath.Join(t.TempDir(), "ssh-down")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	saved := sshBackoff
	sshBackoff = nil
	t.Cleanup(func() { sshBackoff = saved })
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	if co, err := targetCheckout(cfg, Target{Repo: "r", Branch: "topic"}); err == nil {
		t.Errorf("gave %+v for an unreachable box", co)
	}
}

// up skips a PR's branch with nothing to do: the box's head is the PR's head on GitHub, so there
// is nothing to sign, push or verify, and no reply is drafted. Each such branch cost an import, a
// fetch and a round of GitHub queries to find that out.
func TestUpSkipsAPRWithNothingNew(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	topic := strings.TrimSpace(mustRun(t, box, "git", "rev-parse", "topic"))
	other := strings.TrimSpace(mustRun(t, box, "git", "rev-parse", "other"))
	prs := strings.NewReplacer(strings.Repeat("a", 40), topic, strings.Repeat("b", 40), other).Replace(twoPRs)
	t.Setenv("GH_PR_LIST", writeTemp(t, prs))
	// #43 has a reply waiting, so it is not skipped even with nothing new to sign.
	pr43 := filepath.Join(base, "o", "r", "pr-43")
	os.MkdirAll(pr43, 0o755)
	os.WriteFile(filepath.Join(pr43, "c-1.md"), []byte("---\nstatus: pending\n---\n\n## reply\n\n<!-- Write the reply below.\n     More guidance. -->\n\nFixed in abc123.\n"), 0o644)
	pr42 := filepath.Join(base, "o", "r", "pr-42")
	os.MkdirAll(pr42, 0o755)
	os.WriteFile(filepath.Join(pr42, "c-2.md"), []byte("---\nstatus: pending\n---\n\n## reply\n\n<!-- Write the reply below. -->\n\n"), 0o644)
	cmd := upCmd()
	out := captureStdout(t)
	runUp(cmd, nil)
	printed := out()
	if !strings.Contains(printed, "nothing  #42 topic: nothing new") {
		t.Errorf("#42 was not skipped:\n%s", printed)
	}
	if strings.Contains(printed, "nothing  #43") {
		t.Errorf("#43 has a reply drafted and was skipped:\n%s", printed)
	}
	if b, _ := os.ReadFile(ghLog); strings.Count(string(b), "number=42") > 0 {
		t.Errorf("asked GitHub about #42 anyway:\n%s", b)
	}
}

// A repo with more open PRs than one list holds, tailscale/tailscale, is no reason to refuse: the
// box's branches are asked about by name, one query each, and a branch cannot have 500 PRs.
func TestBoxBranchesWorksInARepoWithThousandsOfPRs(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	var prs []string
	for i := range 499 { // with topic's, exactly the 500 gh returns at most
		prs = append(prs, fmt.Sprintf(`{"number":%d,"headRefName":"someone-%d"}`, 1000+i, i))
	}
	prs = append(prs, `{"number":42,"url":"https://github.com/o/r/pull/42","title":"Fix the thing","headRefName":"topic","headRefOid":"`+strings.Repeat("a", 40)+`"}`)
	boxWithBranches(t, dir, remote, "["+strings.Join(prs, ",")+"]")
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	captureStdout(t)
	got, err := boxBranches(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range got {
		if b.target.Branch == "topic" && (!b.hasPR || b.target.Number != 42) {
			t.Errorf("topic's PR not found: %+v", b)
		}
	}
}

// A fork's PR from a branch named like the box's is someone else's, and is not the box branch's.
func TestBoxBranchesIgnoresAForksPRFromABranchOfTheSameName(t *testing.T) {
	dir, remote := signRepo(t)
	harness(t)
	boxWithBranches(t, dir, remote, `[{"number":77,"headRefName":"topic","headRepositoryOwner":{"login":"stranger"}}]`)
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	captureStdout(t)
	got, err := boxBranches(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range got {
		if b.target.Branch == "topic" && b.hasPR {
			t.Errorf("took a fork's #77 as topic's PR")
		}
	}
}

// sign asks GitHub about PRs only to tell which branches --yes covers. Without --yes it asks about
// every branch anyway, so it asks GitHub nothing, and a repo GitHub is slow or awkward about, as
// tailscale/tailscale was, does not stand between the operator and a signature.
func TestSignWithoutYesAsksGitHubNothing(t *testing.T) {
	dir, remote := signRepo(t)
	_, ghLog := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	cmd := signCmd()
	cmd.SetIn(strings.NewReader("n\nn\nn\nn\n"))
	captureStdout(t)
	cmd.RunE(cmd, nil)
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "pr\nlist") {
		t.Errorf("sign without --yes asked GitHub for PRs:\n%s", b)
	}
}
