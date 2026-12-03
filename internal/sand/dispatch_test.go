package sand

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dispatchBox lays out one assignment, PLAT-1 worked by shedu, whose work run has ended, and a
// stand-in harness that records its arguments and answers with a result event.
func dispatchBox(t *testing.T) (base, worktree, calls string) {
	t.Helper()
	base, _ = harness(t)
	worktree = t.TempDir()
	repo := filepath.Join(base, "o", "r")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, "tickets", "PLAT-1", "ticket.md"),
		"---\nkey: PLAT-1\nagent: shedu\ntier: sonnet\nworktree: "+worktree+"\nbase_commit: abc123\n---\n")
	write(filepath.Join(repo, "runs", "20261201-100000-aaaaaa", "run.md"),
		"---\nkind: work\nsession: 11111111-1111-4111-8111-111111111111\nticket: PLAT-1\n---\n")
	write(filepath.Join(repo, "runs", "20261201-100000-aaaaaa", "end.md"), "---\noutcome: finished\nexit_code: 0\n---\n")
	calls = filepath.Join(t.TempDir(), "calls")
	fake := filepath.Join(t.TempDir(), "harness")
	write(fake, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+calls+"\n"+
		`printf '{"type":"result","result":"Use the existing dialer, it already refuses."}\n'`+"\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	saved := dispatchHarness
	dispatchHarness = []string{fake}
	t.Cleanup(func() { dispatchHarness = saved })
	return base, worktree, calls
}

func helpRequest(t *testing.T, base, id, body string) string {
	t.Helper()
	d := filepath.Join(base, "o", "r", "help", id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "request.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// waitForEnd waits for the run that a marker file names to record its end.
func waitForEnd(t *testing.T, base, marker string) {
	t.Helper()
	id := strings.TrimSpace(strings.TrimPrefix(frontMatterValue(read(t, marker), "run"), ""))
	waitFor(t, filepath.Join(base, "o", "r", "runs", id, "end.md"))
}

// A help request gets an agent of the asked tier, read-only in the requester's worktree. Its
// answer becomes response.md and the requester's own session resumes with it.
func TestDispatchAnswersAHelpRequestAndResumesTheRequester(t *testing.T) {
	base, _, calls := dispatchBox(t)
	req := helpRequest(t, base, "shedu-1", "---\nfrom: shedu\nto: opus\nticket: PLAT-1\n---\n\nHow do I refuse outbound calls?\n")

	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	helper := read(t, filepath.Join(req, "helper.md"))
	if !strings.Contains(helper, "helper: marid") {
		t.Errorf("the first opus agent should help:\n%s", helper)
	}
	waitForEnd(t, base, filepath.Join(req, "helper.md"))
	first := read(t, calls)
	for _, want := range []string{"--model opus", "--allowedTools=", "--disallowedTools=Edit,Write,NotebookEdit", "How do I refuse outbound calls?"} {
		if !strings.Contains(first, want) {
			t.Errorf("the helper was not started with %q:\n%s", want, first)
		}
	}
	noToolListBeforeThePrompt(t, first)
	if strings.Contains(first, "bypassPermissions") {
		t.Errorf("a helper must not bypass permissions:\n%s", first)
	}

	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatalf("second dispatch: %v", err)
	}
	if resp := read(t, filepath.Join(req, "response.md")); !strings.Contains(resp, "Use the existing dialer") {
		t.Errorf("response.md:\n%s", resp)
	}
	waitForEnd(t, base, filepath.Join(req, "resumed.md"))
	all := read(t, calls)
	if !strings.Contains(all, "--resume 11111111-1111-4111-8111-111111111111") || !strings.Contains(all, "--model sonnet") {
		t.Errorf("the requester's session was not resumed at its tier:\n%s", all)
	}
	// A third dispatch has nothing left to do for this request.
	before := all
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if read(t, calls) != before {
		t.Error("dispatch repeated a step it had already taken")
	}
}

// A request naming an agent that is not on the roster, or asking itself, gets an answer saying
// so, and the requester resumes with that.
func TestDispatchAnswersABadRequestWithWhy(t *testing.T) {
	base, _, _ := dispatchBox(t)
	req := helpRequest(t, base, "shedu-2", "---\nfrom: shedu\nto: gandalf\nticket: PLAT-1\n---\n\nHelp?\n")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if resp := read(t, filepath.Join(req, "response.md")); !strings.Contains(resp, "gandalf") {
		t.Errorf("response.md:\n%s", resp)
	}
}

// Any run ending starts a dispatch, so nothing waits on a clock or on the Mac.
func TestARunEndingStartsADispatch(t *testing.T) {
	r := testRun(t, "sh", "-c", "true")
	bin := filepath.Join(os.Getenv("HOME"), ".sand", "bin", "sand")
	marker := filepath.Join(t.TempDir(), "dispatched")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runToEnd(t, r)
	waitFor(t, marker)
	if got := read(t, marker); !strings.Contains(got, "box dispatch --remote-dir "+filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(r.RunDir))))) {
		t.Errorf("dispatch started with %q", got)
	}
}

// fakeAuditor stands in for pi, recording its arguments and printing the given report.
func fakeAuditor(t *testing.T, report string) string {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "audit-calls")
	p := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+calls+"\ncat <<'EOF'\n"+report+"\nEOF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := auditHarness
	auditHarness = []string{p}
	t.Cleanup(func() { auditHarness = saved })
	return calls
}

// A finished branch with a PR description is audited by GLM, and its agent's session resumes
// with the findings, so `up` opens a PR whose findings have been answered.
func TestDispatchAuditsAFinishedBranchAndResumesItsAgent(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	auditCalls := fakeAuditor(t, "AUDIT REPORT\n1. leak.go:12 the fd is not closed on error. High.")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	if got := read(t, auditCalls); !strings.Contains(got, "--model") || !strings.Contains(got, "diff.patch") {
		t.Errorf("the auditor was not given a model and the branch's diff:\n%s", got)
	}
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if a := read(t, filepath.Join(tdir, "audit.md")); !strings.Contains(a, "the fd is not closed") {
		t.Errorf("audit.md:\n%s", a)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-resumed.md"))
	if got := read(t, calls); !strings.Contains(got, "--resume 11111111-1111-4111-8111-111111111111") || !strings.Contains(got, "the fd is not closed") {
		t.Errorf("the agent was not resumed with the findings:\n%s", got)
	}
}

// pi exits 0 when it never reached a model, so a report without its first line is a failed
// audit: recorded, and the agent is not resumed with an error message as findings.
func TestDispatchRecordsAnAuditThatNeverRanAsFailed(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	fakeAuditor(t, "Use /login to log into a provider")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if a := read(t, filepath.Join(tdir, "audit.md")); !strings.Contains(a, "outcome: failed") {
		t.Errorf("audit.md:\n%s", a)
	}
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "--resume") {
		t.Error("resumed the agent with a failed audit")
	}
}

// git diff, show, log and status all take --output=<file>, and git runs a diff driver the
// requester can set in .git/config, so allowing any git command lets a helper write. A helper
// gets read tools and nothing that runs.
func TestHelperToolsRunNothing(t *testing.T) {
	if strings.Contains(helperTools, "Bash") {
		t.Errorf("helper tools %q allow a shell command", helperTools)
	}
}

// gitBox makes the fixture's worktree a real repository with one commit over its base, so the
// dispatcher can compute the diff the auditor reads.
func gitBox(t *testing.T, worktree string) string {
	t.Helper()
	mustRun(t, worktree, "git", "init", "--quiet", "--initial-branch=main")
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@example.invalid"}} {
		mustRun(t, worktree, "git", "config", kv[0], kv[1])
	}
	commit(t, worktree, "a.txt", "a\n", "base")
	base := mustRun(t, worktree, "git", "rev-parse", "HEAD")
	commit(t, worktree, "a.txt", "a\nfix\n", "the fix")
	return base
}

// The auditor reads a diff the dispatcher wrote, with git's external diff tools off, and has no
// shell of its own.
func TestAuditorReadsAPreparedDiffWithNoShell(t *testing.T) {
	base, worktree, _ := dispatchBox(t)
	baseCommit := gitBox(t, worktree)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	tmd := strings.Replace(read(t, filepath.Join(tdir, "ticket.md")), "base_commit: abc123", "base_commit: "+baseCommit, 1)
	if err := os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte(tmd), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, "pr-description.md"), []byte("Fixes it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := fakeAuditor(t, "AUDIT REPORT\nNo findings.")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	got := read(t, calls)
	if strings.Contains(got, "bash") {
		t.Errorf("the auditor has a shell:\n%s", got)
	}
	run := frontMatterValue(read(t, filepath.Join(tdir, "audit-run.md")), "run")
	diff := read(t, filepath.Join(base, "o", "r", "runs", run, "diff.patch"))
	if !strings.Contains(diff, "+fix") || !strings.Contains(got, "diff.patch") {
		t.Errorf("the auditor was not pointed at the branch's diff:\ndiff: %q\nargs: %s", diff, got)
	}
}

// A path into tickets/ or runs/ built from a front-matter value is checked first.
func TestDispatchRefusesAHelpRequestForAKeyThatIsAPath(t *testing.T) {
	base, _, _ := dispatchBox(t)
	req := helpRequest(t, base, "shedu-3", "---\nfrom: shedu\nto: opus\nticket: ../../x\n---\n\nHelp?\n")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if resp := read(t, filepath.Join(req, "response.md")); !strings.Contains(resp, "not a ticket key") {
		t.Errorf("response.md:\n%s", resp)
	}
}

// A step that fails for a reason a retry will not fix says so where `up` and the page look,
// rather than failing silently on every dispatch.
func TestDispatchRecordsAStepThatKeepsFailing(t *testing.T) {
	base, worktree, _ := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	saved := auditHarness
	auditHarness = []string{"sand-no-such-auditor"}
	t.Cleanup(func() { auditHarness = saved })
	_ = Dispatch(base, os.Stdout)
	if e := read(t, filepath.Join(tdir, "dispatch-error.md")); !strings.Contains(e, "sand-no-such-auditor") {
		t.Errorf("dispatch-error.md:\n%s", e)
	}
}

// finishedTicket makes PLAT-1's worktree a repository with work over its base, points ticket.md
// at that base, and writes the PR description that says the agent is done.
func finishedTicket(t *testing.T, base, worktree string) string {
	t.Helper()
	baseCommit := gitBox(t, worktree)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	tmd := strings.Replace(read(t, filepath.Join(tdir, "ticket.md")), "base_commit: abc123", "base_commit: "+baseCommit, 1)
	if err := os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte(tmd), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, "pr-description.md"), []byte("Fixes it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return tdir
}

// ticket.md's worktree path is the agent's to edit, and the lock is named from a path, so a
// second spelling of one tree would give it a second lock and two writers. Dispatch takes the path
// git recorded for the tree instead.
func TestDispatchLocksATreeByThePathGitRecorded(t *testing.T) {
	primary := t.TempDir()
	mustRun(t, primary, "git", "init", "--quiet", "--initial-branch=main")
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@example.invalid"}} {
		mustRun(t, primary, "git", "config", kv[0], kv[1])
	}
	commit(t, primary, "a.txt", "a\n", "base")
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, primary, "git", "worktree", "add", "--quiet", "-b", "kim/PLAT-1-x", wt)
	spelled := filepath.Join(filepath.Dir(wt), ".", "PLAT-1") + "/."
	if got := dispatchCheckout(spelled).lock("/b", "r"); got != (boxCheckout{dir: wt, linked: true}).lock("/b", "r") {
		t.Errorf("a second spelling of the tree got lock %s", got)
	}
}

// A question for the operator starts no helper: it waits for the run board to write the answer,
// and the next dispatch resumes the requester with it.
func TestDispatchWaitsForTheOperatorsAnswerThenResumes(t *testing.T) {
	base, _, calls := dispatchBox(t)
	req := helpRequest(t, base, "shedu-4", "---\nfrom: shedu\nto: operator\nticket: PLAT-1\n---\n\nWrap every client, or only the dialer?\n")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"helper.md", "response.md", "resumed.md"} {
		if _, err := os.Stat(filepath.Join(req, f)); err == nil {
			t.Errorf("wrote %s before the operator answered", f)
		}
	}
	if b, _ := os.ReadFile(calls); len(b) > 0 {
		t.Errorf("started a run for an operator's question:\n%s", b)
	}
	// The run board writes the answer the way it writes every file: through a rename.
	if err := writeAtomic(filepath.Join(req, "response.md"), "---\nhelper: operator\noutcome: answered\n---\n\nOnly the dialer for now.\n"); err != nil {
		t.Fatal(err)
	}
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(req, "resumed.md"))
	if got := read(t, calls); !strings.Contains(got, "--resume 11111111-1111-4111-8111-111111111111") || !strings.Contains(got, "Only the dialer for now.") {
		t.Errorf("the requester was not resumed with the operator's answer:\n%s", got)
	}
}

// An answer resumes the ticket's agent, so the requester is checked before resuming, not only
// before a helper starts. A response.md written by hand skips that first check, and would
// otherwise resume another agent's session with whatever it says.
func TestDispatchResumesOnlyTheTicketsOwnAgent(t *testing.T) {
	base, _, calls := dispatchBox(t)
	for name, from := range map[string]string{"forged": "rukh", "withdrawn": "shedu"} {
		req := helpRequest(t, base, name, "---\nfrom: "+from+"\nto: operator\nticket: PLAT-1\n---\n\nQ?\n")
		if err := writeAtomic(filepath.Join(req, "response.md"), "---\nhelper: operator\noutcome: answered\n---\n\nDo the thing.\n"); err != nil {
			t.Fatal(err)
		}
	}
	// The second case: shedu is the ticket's agent, but the ticket is withdrawn.
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.WriteFile(filepath.Join(tdir, "withdrawn.md"), []byte("---\nreason: x\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Contains(string(b), "--resume") {
		t.Errorf("resumed a session for an answer that is not the ticket's agent's:\n%s", b)
	}
}

// Assignments made before agents had tiers have no tier in ticket.md. Resuming them passed
// `--model ""`, which the API refuses, so every resume failed. With no tier the session resumes on
// the model it already had.
func TestResumeWithNoTierPassesNoEmptyModel(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	tmd := strings.Replace(read(t, filepath.Join(tdir, "ticket.md")), "tier: sonnet\n", "", 1)
	if err := os.WriteFile(filepath.Join(tdir, "ticket.md"), []byte(tmd), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeAuditor(t, "AUDIT REPORT\nNo findings.")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-run.md"))
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, base, filepath.Join(tdir, "audit-resumed.md"))
	got := read(t, calls)
	if !strings.Contains(got, "--resume") || strings.Contains(got, "--model  ") || strings.Contains(got, "--model --") {
		t.Errorf("resumed with an empty model:\n%s", got)
	}
}

// fakePeerReviewer stands in for the Claude reviewer: a stream-json result with its report.
func fakePeerReviewer(t *testing.T, report string) string {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "review-calls")
	p := filepath.Join(t.TempDir(), "claude")
	body, _ := json.Marshal(map[string]string{"type": "result", "result": report})
	if err := os.WriteFile(p, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+calls+"\ncat <<'EOF'\n"+string(body)+"\nEOF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := peerReviewHarness
	peerReviewHarness = []string{p}
	t.Cleanup(func() { peerReviewHarness = saved })
	return calls
}

// After the audit has been answered, an Opus peer review reads the branch as a teammate would,
// read-only, and the agent resumes with its findings too.
func TestDispatchPeerReviewsAfterTheAuditIsAnswered(t *testing.T) {
	base, worktree, calls := dispatchBox(t)
	tdir := finishedTicket(t, base, worktree)
	fakeAuditor(t, "AUDIT REPORT\nNo findings.")
	reviewCalls := fakePeerReviewer(t, "PEER REVIEW\n1. a.txt:2 name the fix. Low.")
	step := func(marker string) {
		t.Helper()
		if err := Dispatch(base, os.Stdout); err != nil {
			t.Fatal(err)
		}
		waitForEnd(t, base, filepath.Join(tdir, marker))
	}
	step("audit-run.md")
	step("audit-resumed.md")
	if _, err := os.Stat(filepath.Join(tdir, "peer-review-run.md")); err == nil {
		t.Fatal("peer review started before the audit's answer ended")
	}
	step("peer-review-run.md")
	got := read(t, reviewCalls)
	for _, want := range []string{"--model opus", "--allowedTools=" + helperTools, "diff.patch"} {
		if !strings.Contains(got, want) {
			t.Errorf("the peer reviewer was not started with %q:\n%s", want, got)
		}
	}
	noToolListBeforeThePrompt(t, got)
	step("peer-review-resumed.md")
	if r := read(t, filepath.Join(tdir, "peer-review.md")); !strings.Contains(r, "name the fix") {
		t.Errorf("peer-review.md:\n%s", r)
	}
	if got := read(t, calls); strings.Count(got, "--resume") != 2 || !strings.Contains(got, "name the fix") {
		t.Errorf("the agent was not resumed with the peer review:\n%s", got)
	}
}

// No pass asks for go fix: run over a whole repo it rewrote files the ticket never touched, and
// every PR carried a diff nobody asked for.
func TestNoPassAsksForGoFix(t *testing.T) {
	tk, _ := ParseTicket("PLAT-1", "x", "", "paste")
	for name, prompt := range map[string]string{
		"work":   workPrompt(tk, "shedu", "kim/PLAT-1-x", "/t"),
		"answer": answerPrompt(branchChecks[0], "PLAT-1", "findings", "/t/pr-description.md"),
		"merge":  mergePrompt("PLAT-1", "main", "/t"),
	} {
		if strings.Contains(prompt, "go fix") {
			t.Errorf("the %s prompt asks for go fix", name)
		}
	}
	if strings.Contains(string(skillDoc), "go fix") {
		t.Error("the skill asks for go fix")
	}
}

// The Mac hears of an operator's question once, however many dispatches pass over it while it
// waits for an answer.
func TestDispatchTellsTheMacOfAnOperatorsQuestionOnce(t *testing.T) {
	base, _, _ := dispatchBox(t)
	helpRequest(t, base, "shedu-4", "---\nfrom: shedu\nto: operator\nticket: PLAT-1\n---\n\nWrap every client?\n")
	for range 2 {
		if err := Dispatch(base, os.Stdout); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(base, "events", "*.json"))
	if len(files) != 1 {
		t.Fatalf("%d events for one question, want 1", len(files))
	}
	e, err := ParseEvent(bytes.TrimSpace([]byte(read(t, files[0]))))
	if err != nil {
		t.Fatal(err)
	}
	if e.Type != "question.asked" || e.Ticket != "PLAT-1" || e.Help != "shedu-4" {
		t.Errorf("event %+v", e)
	}
}

// noToolListBeforeThePrompt fails on claude's tool flags in their spaced form. They take a list
// (`<tools...>`), so the prompt after `--disallowedTools Edit,...` was read as one more tool and
// claude got none: every peer review failed in 3 s with "Input must be provided". The one-value
// form, `--disallowedTools=<list>`, cannot take the prompt.
func noToolListBeforeThePrompt(t *testing.T, calls string) {
	t.Helper()
	for _, f := range []string{"--allowedTools ", "--disallowedTools "} {
		if strings.Contains(calls, f) {
			t.Errorf("%q takes the arguments after it, the prompt among them:\n%s", strings.TrimSpace(f), calls)
		}
	}
}

// A run whose unit is gone with no end recorded, a reboot or a crash, is recorded lost, so Retry
// and nahid see it fail. Nothing did once follow went: such a run stayed running for good.
func TestDispatchRecordsARunWhoseUnitIsGoneAsLost(t *testing.T) {
	base, _, _ := dispatchBox(t)
	old := time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339)
	for id, unit := range map[string]string{"20261202-080000-aaaaaa": "sand-r-gone", "20261202-080000-bbbbbb": "sand-r-alive"} {
		d := filepath.Join(base, "o", "r", "runs", id)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "run.md"), []byte("---\nkind: work\nunit: "+unit+"\nstarted_at: \""+old+"\"\n---\n"), 0o644)
	}
	alive := filepath.Join(os.Getenv("FAKE_SYSTEMD"), "sand-r-alive")
	os.MkdirAll(alive, 0o755)
	os.WriteFile(filepath.Join(alive, "state"), []byte("active\n"), 0o644)
	t.Cleanup(func() { os.WriteFile(filepath.Join(alive, "state"), []byte("inactive\n"), 0o644) })
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(base, "o", "r", "runs", "20261202-080000-aaaaaa", "end.md")); !strings.Contains(got, "outcome: lost") {
		t.Errorf("the gone unit's run: %q", got)
	}
	if _, err := os.Stat(filepath.Join(base, "o", "r", "runs", "20261202-080000-bbbbbb", "end.md")); err == nil {
		t.Error("recorded an end for a run still going")
	}
}
