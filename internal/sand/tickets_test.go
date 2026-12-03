package sand

import (
	"bufio"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

// Jira's export: columns in its own order, headers repeated, a BOM, multi-line descriptions.
func TestParseTicketsCSVReadsJirasExport(t *testing.T) {
	in := "\ufeffSummary,Issue key,Issue id,Labels,Labels,Description\n" +
		"Fix the fd leak,PLAT-1,10001,a,b,\"It leaks.\n\nOn every return path.\"\n" +
		"Second thing,PLAT-2,10002,,,\n"
	got, err := ParseTicketsCSV(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Key != "PLAT-1" || got[0].Summary != "Fix the fd leak" ||
		got[0].Description != "It leaks.\n\nOn every return path." || got[1].Description != "" || got[0].Source != "csv" {
		t.Errorf("%+v", got)
	}
}

func TestParseTicketsCSVNamesTheBadRow(t *testing.T) {
	for in, want := range map[string]string{
		"Summary,Description\nx,y\n":                  `no "issue key" column`,
		"Issue key,Summary\nPLAT-1,ok\nnot a key,x\n": "CSV row 3",
		"Issue key,Summary\nPLAT-1,ok\nPLAT-2,\n":     "PLAT-2 needs a one-line summary",
		"Issue key,Summary\nPLAT-1,\"two\nlines\"\n":  "one-line summary",
		"Issue key,Summary,Description\n":             "no ticket rows",
	} {
		if _, err := ParseTicketsCSV(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", in, want, err)
		}
	}
}

// A lone dot ends the description, so the confirmation can still be read after it.
func TestPromptTicketStopsAtALoneDot(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("PLAT-8\nThing\nBody.\n\nMore.\n.\ny\n"))
	got, err := promptTicket(in, io.Discard)
	if err != nil || got.Description != "Body.\n\nMore." {
		t.Fatalf("%q %v", got.Description, err)
	}
	if rest, _ := in.ReadString('\n'); rest != "y\n" {
		t.Errorf("read past the dot: left %q", rest)
	}
}

func TestPromptTicketReadsTheDescriptionToTheEnd(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("plat-7\nDo the thing\nFirst paragraph.\n\nSecond.\n"))
	got, err := promptTicket(in, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "PLAT-7" || got.Summary != "Do the thing" || got.Description != "First paragraph.\n\nSecond." || got.Source != "paste" {
		t.Errorf("%+v", got)
	}
}

// One CSV becomes one worktree, branch, ticket.md and named agent per ticket, every agent
// running at once, and a key already assigned is left to the agent that has it.
func TestNewAssignsEveryTicketAndStartsTheirAgentsAtOnce(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	home := os.Getenv("HOME")
	live := filepath.Join(base, "o", "r", "tickets", "PLAT-9")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "ticket.md"), []byte("---\nkey: PLAT-9\nagent: sobek\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A withdrawn ticket keeps its name: it stays on the board and can be reinstated, and two
	// agents called shedu would be two answers to one name.
	withdrawn := filepath.Join(base, "o", "r", "tickets", "PLAT-8")
	os.MkdirAll(withdrawn, 0o755)
	os.WriteFile(filepath.Join(withdrawn, "ticket.md"), []byte("---\nkey: PLAT-8\nagent: shedu\n---\n"), 0o644)
	os.WriteFile(filepath.Join(withdrawn, "withdrawn.md"), []byte("---\nreason: not now\n---\n"), 0o644)
	csvFile := filepath.Join(t.TempDir(), "tickets.csv")
	if err := os.WriteFile(csvFile, []byte("Issue key,Summary,Description\nPLAT-1,Fix the leak,It leaks.\nPLAT-2,Add a flag,Needs --x.\nPLAT-9,Taken,Already going.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	barrier, cwds := t.TempDir(), filepath.Join(t.TempDir(), "cwds")
	t.Setenv("BARRIER", barrier)
	t.Setenv("CWDS", cwds)
	agent := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(agent, []byte(`#!/bin/sh
touch "$BARRIER/$$"
i=0
while [ "$(ls "$BARRIER" | wc -l)" -lt 2 ]; do
  sleep 0.1; i=$((i+1)); [ $i -gt 100 ] && { echo alone; exit 3; }
done
pwd >> "$CWDS"
d=$(printf '%s\n' "$@" | sed -n 's|.* to \(.*\)/pr-title.txt.*|\1|p')
echo "Title from $(git branch --show-current)" > "$d/pr-title.txt"
echo "Jira: body" > "$d/pr-description.md"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := newCmd() // registering the flags sets --agent, so the fake goes in after
	flagAgent = agent
	out := captureStdout(t)
	if err := runNew([]string{csvFile}, strings.NewReader("y\n")); err != nil {
		t.Fatalf("new: %v\n%s", err, out())
	}
	_ = cmd
	printed := out()
	waitForRuns(t, base)

	wt := func(key string) string { return filepath.Join(home, "projects", "r-worktrees", key) }
	got := strings.Split(strings.TrimSpace(read(t, cwds)), "\n")
	if len(got) != 2 || !slices.Contains(got, wt("PLAT-1")) || !slices.Contains(got, wt("PLAT-2")) {
		t.Errorf("agents ran in %v", got)
	}
	for key, want := range map[string][]string{
		"PLAT-1": {"agent: simurgh", "branch: kim/PLAT-1-fix-the-leak", "worktree: " + wt("PLAT-1"), "It leaks."},
		"PLAT-2": {"agent: zahhak", "branch: kim/PLAT-2-add-a-flag", "Needs --x."},
	} {
		rec := read(t, filepath.Join(base, "o", "r", "tickets", key, "ticket.md"))
		for _, w := range want {
			if !strings.Contains(rec, w) {
				t.Errorf("%s ticket.md missing %q:\n%s", key, w, rec)
			}
		}
	}
	if got := mustRun(t, wt("PLAT-1"), "git", "branch", "--show-current"); got != "kim/PLAT-1-fix-the-leak" {
		t.Errorf("PLAT-1 worktree on %q", got)
	}
	if mustRun(t, box, "git", "branch", "--show-current") != "feature" {
		t.Error("new moved the box's primary checkout")
	}
	for _, w := range []string{"nothing  PLAT-9: already assigned to sobek", "started  simurgh PLAT-1", "started  zahhak PLAT-2"} {
		if !strings.Contains(printed, w) {
			t.Errorf("output missing %q:\n%s", w, printed)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "o", "r", "tickets", "PLAT-9", "pr-title.txt")); err == nil {
		t.Error("worked a ticket that was already assigned")
	}
	// Assigning is the operator approving: those two may now publish on their own.
	if !isApproved("o/r", "PLAT-1") || !isApproved("o/r", "PLAT-2") || isApproved("o/r", "PLAT-9") {
		t.Error("the assigned tickets, and only those, should be approved on the Mac")
	}
}

// An assignment's PR opens from its ticket's directory, as a draft.
func TestUpOpensATicketAsADraftPR(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	t.Setenv("SAND_JIRA_URL", "https://tailscale.atlassian.net/")
	branch := "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	mustRun(t, dir, "git", "config", "url."+wt+".insteadOf", "box:"+wt)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	auditDone(t, base, "PLAT-1")
	for name, body := range map[string]string{"pr-title.txt": "Close the leaked fd\n", "pr-description.md": "Jira: PLAT-1\n\nCloses it.\n"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("y\n"))
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	log := read(t, ghLog)
	if !strings.Contains(log, "--head\n"+branch+"\n") || !strings.Contains(log, "Close the leaked fd") || !strings.Contains(log, "\n--draft\n") {
		t.Errorf("did not open the ticket as a draft PR:\n%s", log)
	}
	if body := read(t, os.Getenv("GH_PR_BODY")); !strings.HasSuffix(body, "\n\nFixes https://tailscale.atlassian.net/browse/PLAT-1\n") {
		t.Errorf("the PR body does not end with the ticket's Fixes link:\n%q", body)
	}
	// The ticket's Publication, which the run board reads as "its PR is open".
	head := strings.TrimSpace(mustRun(t, remote, "git", "rev-parse", branch))
	pub := read(t, filepath.Join(tdir, "published.md"))
	for _, want := range []string{"pr: 42", "url: https://github.com/o/r/pull/42", "head: " + head, "published_at: "} {
		if !strings.Contains(pub, want) {
			t.Errorf("published.md missing %q:\n%s", want, pub)
		}
	}
}

// The link is the Mac's to add, so with no Jira site configured the PR does not open, and
// nothing is signed first.
func TestUpRefusesATicketPRWithoutAJiraURL(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	t.Setenv("SAND_JIRA_URL", "")
	branch := "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "Close the leaked fd\n", "pr-description.md": "Closes it.\n"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := mustRun(t, wt, "git", "rev-parse", "HEAD")
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("y\n"))
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	_ = runUp(cmd, nil)
	if printed := out(); !strings.Contains(printed, "jira_url") {
		t.Errorf("did not say what to set:\n%s", printed)
	}
	if strings.Contains(read(t, ghLog), "pr\ncreate") {
		t.Error("opened a ticket PR with no Fixes link")
	}
	if mustRun(t, wt, "git", "rev-parse", "HEAD") != before {
		t.Error("signed the branch before refusing")
	}
}

// git's warnings go to stderr, and the worktree path was read out of stdout and stderr mixed:
// an ambiguous base ref made the warning the recorded worktree.
func TestNewRecordsTheWorktreePathPastGitWarnings(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	mustRun(t, box, "git", "update-ref", "refs/heads/origin/main", "HEAD") // origin/main is now ambiguous
	cmd := newCmd()
	flagAgent = "true"
	captureStdout(t)
	_ = runNew(nil, strings.NewReader("PLAT-3\nA thing\n.\ny\n"))
	_ = cmd
	want := filepath.Join(os.Getenv("HOME"), "projects", "r-worktrees", "PLAT-3")
	if rec := read(t, filepath.Join(base, "o", "r", "tickets", "PLAT-3", "ticket.md")); !strings.Contains(rec, "worktree: "+want+"\n") {
		t.Errorf("ticket.md does not record %s:\n%s", want, rec)
	}
}

// Only a directory named for a key, and only its front matter, says a ticket is assigned.
func TestLiveAssignmentsReadsOnlyKeysAndFrontMatter(t *testing.T) {
	base, _ := harness(t)
	tickets := filepath.Join(base, "o", "r", "tickets")
	for dir, body := range map[string]string{
		"PLAT-1 junk": "---\nkey: PLAT-1\nagent: djinn\n---\n",
		"PLAT-2":      "---\nkey: PLAT-2\nagent: ifrit\n---\n\nagent: impostor\n",
	} {
		if err := os.MkdirAll(filepath.Join(tickets, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tickets, dir, "ticket.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	live, err := liveAssignments(cfg, Target{Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := live["PLAT-1"]; ok || live["PLAT-2"] != "ifrit" || len(live) != 1 {
		t.Errorf("live = %v, want only PLAT-2 by ifrit", live)
	}
}

// A CSV can come from the box, where any agent can write one, so `sand new` shows its tickets and
// assigns nothing unless the operator says yes.
func TestNewAsksBeforeAssigningACSV(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	csvFile := filepath.Join(t.TempDir(), "tickets.csv")
	if err := os.WriteFile(csvFile, []byte("Issue key,Summary\nPLAT-1,Fix the leak\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := newCmd()
	flagAgent = "true"
	out := captureStdout(t)
	_ = runNew([]string{csvFile}, strings.NewReader("n\n"))
	_ = cmd
	if _, err := os.Stat(filepath.Join(base, "o", "r", "tickets", "PLAT-1")); err == nil {
		t.Error("assigned a ticket the operator declined")
	}
	if printed := out(); !strings.Contains(printed, "PLAT-1  Fix the leak") {
		t.Errorf("asked without listing the tickets:\n%s", printed)
	}
}

// inboxFile puts a CSV in the box's inbox the way the run board does.
func inboxFile(t *testing.T, base, name, body string) string {
	t.Helper()
	dir := filepath.Join(base, "o", "r", "inbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The inbox is consumed file by file: a confirmed one assigns its tickets and moves to done/, a
// declined one and one that does not parse move to rejected/ with the reason beside them.
func TestNewFromInboxConsumesEveryFile(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	inbox := inboxFile(t, base, "20261130-100000-a.csv", "Issue key,Summary\nPLAT-1,Fix the leak\n")
	inboxFile(t, base, "20261130-100001-b.csv", "Issue key,Summary\nPLAT-2,Declined one\n")
	inboxFile(t, base, "20261130-100002-c.csv", "Issue key,Summary\nnot a key,x\n")
	inboxFile(t, base, "20261130-100003-d.csv.tmp", "Issue key,Summary\nPLAT-4,Half written\n")
	cmd := newCmd()
	flagAgent, flagInbox = "true", true
	t.Cleanup(func() { flagInbox = false })
	out := captureStdout(t)
	err := runNew(nil, strings.NewReader("y\nn\n"))
	printed := out()
	if err != nil {
		t.Fatalf("new --inbox: %v\n%s", err, printed)
	}
	_ = cmd
	tickets := filepath.Join(base, "o", "r", "tickets")
	if _, err := os.Stat(filepath.Join(tickets, "PLAT-1", "ticket.md")); err != nil {
		t.Errorf("the confirmed ticket was not assigned: %v\n%s", err, printed)
	}
	for _, k := range []string{"PLAT-2", "PLAT-4"} {
		if _, err := os.Stat(filepath.Join(tickets, k)); err == nil {
			t.Errorf("assigned %s", k)
		}
	}
	for p, want := range map[string]string{
		"done/20261130-100000-a.csv":           "PLAT-1",
		"rejected/20261130-100001-b.csv.error": "declined by the operator",
		"rejected/20261130-100002-c.csv.error": "CSV row 2",
		"20261130-100003-d.csv.tmp":            "PLAT-4",
	} {
		if got, err := os.ReadFile(filepath.Join(inbox, p)); err != nil || !strings.Contains(string(got), want) {
			t.Errorf("%s: want %q, got %q, %v", p, want, got, err)
		}
	}
	if !strings.Contains(printed, "PLAT-1  Fix the leak") {
		t.Errorf("did not list the tickets before asking:\n%s", printed)
	}
}

// A symlinked inbox could point one repo's uploads at another repo's agents. It is skipped, with
// a warning, and every other repo's inbox is still taken.
func TestNewFromInboxSkipsASymlinkedInbox(t *testing.T) {
	base, _ := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "20261130-100000-a.csv"), []byte("Issue key,Summary\nPLAT-1,x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "o", "r"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(base, "o", "r", "inbox")); err != nil {
		t.Fatal(err)
	}
	flagInbox = true
	t.Cleanup(func() { flagInbox = false })
	captureStdout(t)
	if err := runNew(nil, strings.NewReader("y\n")); err != nil {
		t.Fatalf("one linked inbox stopped the run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "20261130-100000-a.csv")); err != nil {
		t.Errorf("took a file through a symlinked inbox: %v", err)
	}
}

// The run board writes one inbox per repo, and the operator runs this wherever they are. It used
// to read only the inbox of the checkout it ran in, so an aperture upload sat unseen while it ran
// in sand's. Every repo's inbox is taken, and the repo comes from the inbox's path.
func TestNewFromInboxTakesEveryRepoWhereverItRuns(t *testing.T) {
	base, ghLog := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	t.Chdir(t.TempDir()) // not a checkout of anything
	other := filepath.Join(base, "tailscale", "aperture", "inbox")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "20261130-234634-Tailscale-1.csv"
	if err := os.WriteFile(filepath.Join(other, name), []byte("Issue key,Summary\nAPER-124,No-egress hardening\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	flagInbox = true
	t.Cleanup(func() { flagInbox = false })
	out := captureStdout(t)
	if err := runNew(nil, strings.NewReader("n\n")); err != nil {
		t.Fatalf("new --inbox: %v\n%s", err, out())
	}
	printed := out()
	for _, want := range []string{"tailscale/aperture", "APER-124  No-egress hardening"} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	if got, err := os.ReadFile(filepath.Join(other, "rejected", name+".error")); err != nil || !strings.Contains(string(got), "declined") {
		t.Errorf("the aperture file was not taken: %q %v", got, err)
	}
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "repo view") {
		t.Error("asked gh which repo this is; the inbox's path already says")
	}
}

// A withdrawn ticket's worktree, branch and directory are still on the box, and assigning it
// again over them would fail at the worktree, or leave the new ticket.md beside the old
// withdrawn.md. So it is refused, naming what to clear, and nothing is touched.
func TestNewRefusesAWithdrawnKeyUntilItIsCleared(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-5")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"ticket.md":    "---\nkey: PLAT-5\nagent: djinn\nbranch: kim/PLAT-5-old\nworktree: /box/r-worktrees/PLAT-5\n---\n",
		"withdrawn.md": "---\nreason: wrong ticket\nwithdrawn_at: 2026-11-30T10:00:00Z\n---\n",
	} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := newCmd()
	flagAgent = "true"
	out := captureStdout(t)
	err := runNew(nil, strings.NewReader("PLAT-5\nAgain\n.\ny\n"))
	_ = cmd
	printed := out()
	if err == nil {
		t.Errorf("assigned a withdrawn key again\n%s", printed)
	}
	for _, want := range []string{"PLAT-5 was withdrawn", "kim/PLAT-5-old", "/box/r-worktrees/PLAT-5"} {
		if !strings.Contains(printed, want) {
			t.Errorf("summary missing %q:\n%s", want, printed)
		}
	}
	if _, err := os.Stat(filepath.Join(tdir, "withdrawn.md")); err != nil {
		t.Error("the withdrawal went missing")
	}
}

// claimProbe answers the confirmation, noting what the inbox held at that moment.
type claimProbe struct {
	inbox, name string
	seen        []string
	answer      *strings.Reader
}

func (c *claimProbe) Read(p []byte) (int, error) {
	if c.seen == nil {
		entries, _ := os.ReadDir(c.inbox)
		c.seen = []string{}
		for _, e := range entries {
			c.seen = append(c.seen, e.Name())
		}
	}
	return c.answer.Read(p)
}

// done/ is the record of what was assigned, so the file is claimed before it is read: an edit
// on the page after the read would otherwise be what moved to done/.
func TestNewFromInboxClaimsAFileBeforeReadingIt(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	name := "20261130-100000-a.csv"
	inbox := inboxFile(t, base, name, "Issue key,Summary\nPLAT-1,Fix the leak\n")
	// A claim left by a run that died: taken again, under its own name.
	inboxFile(t, base, "20261130-090000-old.csv.taking", "Issue key,Summary\nPLAT-2,Left over\n")
	cmd := newCmd()
	flagAgent, flagInbox = "true", true
	t.Cleanup(func() { flagInbox = false })
	probe := &claimProbe{inbox: inbox, name: name, answer: strings.NewReader("y\ny\n")}
	out := captureStdout(t)
	if err := runNew(nil, probe); err != nil {
		t.Fatalf("new --inbox: %v\n%s", err, out())
	}
	_ = cmd
	if !slices.Contains(probe.seen, name+".taking") || slices.Contains(probe.seen, name) {
		t.Errorf("asked before claiming %s; the inbox held %v", name, probe.seen)
	}
	for _, p := range []string{"done/" + name, "done/20261130-090000-old.csv"} {
		if _, err := os.Stat(filepath.Join(inbox, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{name, name + ".taking", "20261130-090000-old.csv.taking"} {
		if _, err := os.Stat(filepath.Join(inbox, p)); err == nil {
			t.Errorf("%s is still in the inbox", p)
		}
	}
}

func TestParseTriageReadsOneTierAndItsReason(t *testing.T) {
	for in, want := range map[string]triaged{
		"haiku: rename one flag\n":                 {tierHaiku, "rename one flag"},
		"  Opus — needs a design call\nmore words": {tierOpus, "needs a design call"},
		"sonnet - scoped change with tests":        {tierSonnet, "scoped change with tests"},
	} {
		if got := parseTriage(in); got != want {
			t.Errorf("parseTriage(%q) = %+v, want %+v", in, got, want)
		}
	}
	if got := parseTriage("I think this needs gpt-9"); got.tier != tierSonnet || !strings.Contains(got.reason, "no tier") {
		t.Errorf("an answer naming no tier should fall back to sonnet and say so, got %+v", got)
	}
}

func TestParseAssignAnswerTakesOverrides(t *testing.T) {
	keys := []string{"PLAT-1", "PLAT-2"}
	yes, over, err := parseAssignAnswer("y PLAT-2=opus", keys)
	if err != nil || !yes || over["PLAT-2"] != tierOpus || len(over) != 1 {
		t.Errorf("got %v %v %v", yes, over, err)
	}
	for _, bad := range []string{"y PLAT-9=opus", "y PLAT-1=gpt", "y PLAT-1"} {
		if _, _, err := parseAssignAnswer(bad, keys); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if yes, _, _ := parseAssignAnswer("n", keys); yes {
		t.Error("n read as yes")
	}
}

// fakeTriage answers every ticket with the same tier, the way a Haiku pass would. Like the
// harness, it fails when the ticket is not on stdin: `--tools` takes every argument after it,
// so a prompt passed as one reaches no one.
func fakeTriage(t *testing.T, answer string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "triage")
	script := "#!/bin/sh\n[ $# -eq 0 ] && grep -q '<ticket>' || { echo 'Error: Input must be provided' >&2; exit 1; }\necho '" + answer + "'\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := triageCommand
	triageCommand = []string{p}
	t.Cleanup(func() { triageCommand = saved })
}

// Triage picks the tier, the first free agent of that tier gets the ticket, and an override at
// the confirmation wins over triage.
func TestNewGivesEachTicketAnAgentOfItsTier(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	fakeTriage(t, "haiku: a one-line change")
	csvFile := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(csvFile, []byte("Issue key,Summary\nPLAT-1,One\nPLAT-2,Two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := newCmd()
	flagAgent = "true"
	out := captureStdout(t)
	if err := runNew([]string{csvFile}, strings.NewReader("y PLAT-2=opus\n")); err != nil {
		t.Fatalf("new: %v\n%s", err, out())
	}
	_ = cmd
	printed := out()
	if !strings.Contains(printed, "PLAT-1  One  → haiku: a one-line change") {
		t.Errorf("the confirmation does not show triage's tier and reason:\n%s", printed)
	}
	for key, want := range map[string][]string{
		"PLAT-1": {"agent: rukh", "tier: haiku", "tier_reason: a one-line change"},
		"PLAT-2": {"agent: marid", "tier: opus", "tier_reason: operator"},
	} {
		rec := read(t, filepath.Join(base, "o", "r", "tickets", key, "ticket.md"))
		for _, w := range want {
			if !strings.Contains(rec, w) {
				t.Errorf("%s ticket.md missing %q:\n%s", key, w, rec)
			}
		}
	}
}

// Four agents per tier: a fifth ticket for a full tier fails, saying what holds the names.
func TestNewFailsATicketWhoseTierIsFull(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	fakeTriage(t, "haiku: small")
	for i, name := range []string{"rukh", "karkadann", "ghoul", "nasnas"} {
		d := filepath.Join(base, "o", "r", "tickets", fmt.Sprintf("BUSY-%d", i+1))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "ticket.md"), []byte("---\nagent: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := newCmd()
	flagAgent = "true"
	out := captureStdout(t)
	err := runNew(nil, strings.NewReader("PLAT-1\nSmall thing\n.\ny\n"))
	_ = cmd
	if printed := out(); err == nil || !strings.Contains(printed, "all 4 haiku agents are taken") {
		t.Errorf("want a full-tier failure, got %v\n%s", err, printed)
	}
}

// One-off tasks from the run board have bare numeric keys. Their branch is task-<n>, because
// <prefix>/<n>-<title> is already a hand-made GitHub-issue branch and would be read both ways.
func TestNumericTaskKeys(t *testing.T) {
	tk, err := ParseTicket("10000", "Do a one-off thing", "", "csv")
	if err != nil {
		t.Fatalf("refused a numeric key: %v", err)
	}
	branch := ticketBranch("kim", tk)
	if branch != "kim/task-10000-do-a-one-off-thing" {
		t.Errorf("branch %q", branch)
	}
	if key, ok := ticketFromBranch("kim", branch); !ok || key != "10000" {
		t.Errorf("ticketFromBranch = %q, %v", key, ok)
	}
	if _, ok := issueNumberFromBranch("kim", branch); ok {
		t.Error("a task branch read as a GitHub-issue branch")
	}
	if _, ok := ticketFromBranch("kim", "kim/10000-fix"); ok {
		t.Error("a GitHub-issue branch read as a task")
	}
	link, err := ticketLink(Config{JiraURL: "https://x.atlassian.net"}, "10000")
	if err != nil || link != "" {
		t.Errorf("a task has no Jira issue to link, got %q %v", link, err)
	}
	if got := string(withFixes([]byte("Body.\n"), link)); got != "Body.\n" {
		t.Errorf("added a Fixes line with no link: %q", got)
	}
}

// auditDone records a ticket's audit as answered: the report, and an agent run that took it in
// and ended.
func auditDone(t *testing.T, base, key string) {
	t.Helper()
	// Run ids of the key's own, so two tickets on one box do not share their evidence.
	id := func(stamp string) string {
		return fmt.Sprintf("%s-%06x", stamp, crc32.ChecksumIEEE([]byte(key+stamp))&0xffffff)
	}
	r1, r2, r3, r4 := id("20261201-110000"), id("20261201-120000"), id("20261201-130000"), id("20261201-140000")
	tdir := filepath.Join(base, "o", "r", "tickets", key)
	run := filepath.Join(base, "o", "r", "runs", r2)
	audit := filepath.Join(base, "o", "r", "runs", r1)
	for p, body := range map[string]string{
		filepath.Join(tdir, "audit.md"):         "---\noutcome: done\nrun: " + r1 + "\n---\n\nNo findings.\n",
		filepath.Join(tdir, "audit-resumed.md"): "---\nrun: " + r2 + "\n---\n",
		filepath.Join(audit, "run.md"):          "---\nkind: audit\nticket: " + key + "\n---\n",
		filepath.Join(audit, "log"):             "AUDIT REPORT\nNo findings.\n",
		filepath.Join(audit, "end.md"):          "---\noutcome: finished\n---\n",
		filepath.Join(run, "run.md"):            "---\nkind: resume\nticket: " + key + "\n---\n",
		filepath.Join(run, "end.md"):            "---\noutcome: finished\n---\n",
		// The peer review after it, answered too.
		filepath.Join(tdir, "peer-review.md"):               "---\noutcome: done\nrun: " + r3 + "\n---\n\nNo findings.\n",
		filepath.Join(tdir, "peer-review-resumed.md"):       "---\nrun: " + r4 + "\n---\n",
		filepath.Join(base, "o", "r", "runs", r3, "run.md"): "---\nkind: peer-review\nticket: " + key + "\n---\n",
		filepath.Join(base, "o", "r", "runs", r3, "log"):    `{"type":"result","result":"PEER REVIEW\nNo findings."}` + "\n",
		filepath.Join(base, "o", "r", "runs", r3, "end.md"): "---\noutcome: finished\n---\n",
		filepath.Join(base, "o", "r", "runs", r4, "run.md"): "---\nkind: resume\nticket: " + key + "\n---\n",
		filepath.Join(base, "o", "r", "runs", r4, "end.md"): "---\noutcome: finished\n---\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A ticket's PR opens only once GLM's audit has been answered, so it is never opened over
// findings nobody looked at.
func TestUpWaitsForATicketsAudit(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	branch := "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	mustRun(t, dir, "git", "config", "url."+wt+".insteadOf", "box:"+wt)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "Close it\n", "pr-description.md": "Closes it.\n"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := mustRun(t, wt, "git", "rev-parse", "HEAD")
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("y\n"))
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	if printed := out(); !strings.Contains(printed, "waiting for its audit") {
		t.Errorf("did not say the PR waits for the audit:\n%s", printed)
	}
	if strings.Contains(read(t, ghLog), "pr\ncreate") || mustRun(t, wt, "git", "rev-parse", "HEAD") != before {
		t.Error("signed or opened a ticket whose audit has not run")
	}
}

// The audit markers are files the audited agent can write, so the gate checks what a dispatched
// audit leaves too: an audit run on record for this ticket whose log holds a report, and an
// ended resume run for it. Marker files alone do not open the PR.
func TestCheckAuditWantsTheRunsNotJustTheMarkers(t *testing.T) {
	base, _ := harness(t)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"audit.md":         "---\noutcome: done\nrun: whatever\n---\n\nNo findings.\n",
		"audit-resumed.md": "---\nrun: none\n---\n",
	} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	if err := checkAudit(cfg, Target{Owner: "o", Repo: "r", Ticket: "PLAT-1"}); err == nil {
		t.Error("forged audit markers opened the gate")
	}
}

// A ticket with no audit is one whose run ended with nothing to start it, so `up` starts one
// rather than only saying it waits.
func TestUpStartsTheAuditItIsWaitingFor(t *testing.T) {
	dir, remote := signRepo(t)
	base, _ := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	calls := fakeBoxSand(t)
	branch := "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pr-title.txt": "Close it\n", "pr-description.md": "Closes it.\n"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("y\n"))
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	_ = runUp(cmd, nil)
	if printed := out(); !strings.Contains(printed, "started its audit") {
		t.Errorf("did not say it started the audit:\n%s", printed)
	}
	waitFor(t, calls)
	if !strings.Contains(read(t, calls), "box dispatch") {
		t.Errorf("no dispatch started: %q", read(t, calls))
	}
}

// A resume that failed answered nothing, so the audit gate stays shut and says why.
func TestCheckAuditTreatsAFailedResumeAsNotAnswered(t *testing.T) {
	base, _ := harness(t)
	auditDone(t, base, "PLAT-1")
	resumed := frontMatterValue(read(t, filepath.Join(base, "o", "r", "tickets", "PLAT-1", "audit-resumed.md")), "run")
	end := filepath.Join(base, "o", "r", "runs", resumed, "end.md")
	if err := os.WriteFile(end, []byte("---\noutcome: failed\nexit_code: 1\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	err := checkAudit(cfg, Target{Owner: "o", Repo: "r", Ticket: "PLAT-1"})
	if err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("want the failed resume reported, got %v", err)
	}
}

// A ticket's PR opens as a draft, after its audit, from a ticket the operator confirmed at intake,
// so `up` signs and opens it without asking, with or without --yes.
func TestUpOpensATicketsDraftPRWithoutAsking(t *testing.T) {
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	branch := "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	mustRun(t, dir, "git", "config", "url."+wt+".insteadOf", "box:"+wt)
	tdir := filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	auditDone(t, base, "PLAT-1")
	for name, body := range map[string]string{"pr-title.txt": "Close it\n", "pr-description.md": "Closes it.\n"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := upCmd()
	cmd.SetIn(strings.NewReader("")) // nobody to answer
	out := captureStdout(t)
	if err := runUp(cmd, nil); err != nil {
		t.Fatalf("up: %v\n%s", err, out())
	}
	if log := read(t, ghLog); !strings.Contains(log, "--head\n"+branch+"\n") || !strings.Contains(log, "\n--draft\n") {
		t.Errorf("did not open the ticket's draft PR without being asked:\n%s\n%s", log, out())
	}
}

// With --dialog, as sand watch runs it, the question is a macOS dialog listing the tickets, and
// the terminal is never read: nobody is at it.
func TestNewFromInboxAsksInADialog(t *testing.T) {
	base, _ := harness(t)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	inbox := filepath.Join(base, "o", "r", "inbox")
	os.MkdirAll(inbox, 0o755)
	name := "20261201-100000-a.csv"
	os.WriteFile(filepath.Join(inbox, name), []byte("Issue key,Summary\nPLAT-1,Fix the leak\n"), 0o644)
	var asked string
	saved := askOperatorAnswer
	askOperatorAnswer = func(msg string) (string, bool, error) { asked = msg; return "", false, nil }
	flagInbox, flagDialog = true, true
	t.Cleanup(func() { askOperatorAnswer, flagInbox, flagDialog = saved, false, false })
	t.Setenv("SAND_CHECKOUTS", "o/r=/mac/r")
	// A repo this Mac does not check out is not asked about: any agent can make an inbox.
	other := filepath.Join(base, "x", "y", "inbox")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, name), []byte("Issue key,Summary\nEVIL-1,x\n"), 0o644)
	captureStdout(t)
	if err := runNew(nil, iotest.ErrReader(errors.New("read the terminal"))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "PLAT-1") || !strings.Contains(asked, "Fix the leak") || !strings.Contains(asked, "o/r") || !strings.Contains(asked, name) {
		t.Errorf("the dialog said %q; it must name the repo and the file", asked)
	}
	if got := read(t, filepath.Join(inbox, "rejected", name+".error")); !strings.Contains(got, "declined") {
		t.Errorf("declined in the dialog, the file was not rejected: %q", got)
	}
}

// upForTicket is TestUpOpensATicketAsADraftPR's box: PLAT-1 finished and answered on a signed-off
// branch, ready to open. It returns the ticket's directory and the branch.
func upForTicket(t *testing.T) (tdir, branch string, ghLog string) {
	t.Helper()
	dir, remote := signRepo(t)
	base, ghLog := harness(t)
	box, _, _ := boxWithBranches(t, dir, remote, `[]`)
	t.Setenv("SAND_BRANCH_PREFIX", "kim")
	branch = "kim/PLAT-1-fix-the-leak"
	wt := filepath.Join(t.TempDir(), "PLAT-1")
	mustRun(t, box, "git", "worktree", "add", "-b", branch, wt)
	commit(t, wt, "leak.txt", "fixed\n", "leak: close the fd")
	mustRun(t, dir, "git", "config", "url."+wt+".insteadOf", "box:"+wt)
	tdir = filepath.Join(base, "o", "r", "tickets", "PLAT-1")
	os.MkdirAll(tdir, 0o755)
	auditDone(t, base, "PLAT-1")
	os.WriteFile(filepath.Join(tdir, "pr-title.txt"), []byte("Close the leaked fd\n"), 0o644)
	os.WriteFile(filepath.Join(tdir, "pr-description.md"), []byte("Closes it.\n"), 0o644)
	return tdir, branch, ghLog
}

// A withdrawn ticket opens no PR, however up was asked: by hand over every box branch, by the
// sweep, or by Up. APT-549 got #3444 nine seconds after its withdrawal and #3445 five minutes
// later, because nothing looked at withdrawn.md when the PR was about to open.
func TestUpOpensNoPRForAWithdrawnTicket(t *testing.T) {
	tdir, _, ghLog := upForTicket(t)
	os.WriteFile(filepath.Join(tdir, "withdrawn.md"), []byte("---\nreason: not now\n---\n"), 0o644)
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	captureStdout(t)
	runUp(upCmd(), nil)
	if strings.Contains(read(t, ghLog), "pr\ncreate") {
		t.Errorf("opened a PR for a withdrawn ticket:\n%s", read(t, ghLog))
	}
}

// A PR closed by hand is the operator saying no: the branch gets no new PR until it is
// reopened on GitHub, or every up reopened what the operator closed.
func TestUpDoesNotReopenAClosedTicketPR(t *testing.T) {
	_, branch, ghLog := upForTicket(t)
	t.Setenv("GH_PR_CLOSED", writeTemp(t, `[{"number":44,"headRefName":"`+branch+`","mergedAt":null}]`))
	flagYes = true
	t.Cleanup(func() { flagYes = false })
	out := captureStdout(t)
	runUp(upCmd(), nil)
	if strings.Contains(read(t, ghLog), "pr\ncreate") {
		t.Errorf("opened a new PR over #44, which was closed by hand:\n%s", read(t, ghLog))
	}
	if printed := out(); !strings.Contains(printed, "#44") {
		t.Errorf("did not say why:\n%s", printed)
	}
}

// A batch longer than the dialog shows is not approved unseen: it is refused, and the terminal is
// where to take it.
func TestTheIntakeDialogRefusesWhatItCannotShow(t *testing.T) {
	tickets := make([]Ticket, 13)
	tiers := make([]triaged, 13)
	for i := range tickets {
		tickets[i] = Ticket{Key: fmt.Sprintf("PLAT-%d", i+1), Summary: "x"}
	}
	saved := askOperatorAnswer
	askOperatorAnswer = func(string) (string, bool, error) { t.Error("asked about more than it showed"); return "", true, nil }
	t.Cleanup(func() { askOperatorAnswer = saved })
	if got := dialogTickets("o/r inbox/a.csv", tickets, tiers); got != nil {
		t.Errorf("approved %d tickets unseen", len(got))
	}
}

// The dialog takes the terminal's tier changes in its text field: one it cannot read is asked
// again, saying why, and a ticket not named keeps triage's tier.
func TestTheIntakeDialogTakesTierChanges(t *testing.T) {
	tickets := []Ticket{{Key: "PLAT-1", Summary: "One"}, {Key: "PLAT-2", Summary: "Two"}}
	tiers := []triaged{{tierSonnet, "scoped"}, {tierHaiku, "small"}}
	answers := []string{"PLAT-1=gpt", "PLAT-1=opus"}
	var asked []string
	saved := askOperatorAnswer
	askOperatorAnswer = func(msg string) (string, bool, error) {
		asked = append(asked, msg)
		a := answers[0]
		answers = answers[1:]
		return a, true, nil
	}
	t.Cleanup(func() { askOperatorAnswer = saved })

	got := dialogTickets("o/r inbox/a.csv", tickets, tiers)

	if len(asked) != 2 || !strings.Contains(asked[1], `"PLAT-1=gpt"`) {
		t.Fatalf("a bad change was not asked again with its error: %q", asked)
	}
	if got["PLAT-1"] != (triaged{tierOpus, "operator"}) || got["PLAT-2"] != tiers[1] {
		t.Errorf("tiers %v; want PLAT-1 opus by the operator and PLAT-2 triage's haiku", got)
	}
}

// The automatic path only opens PRs. Its up runs with --open-only, which refuses a branch that
// has a PR by the time up looks, rather than falling into the reply path; a PR that appeared
// after the sweep's own check would otherwise have its replies posted.
func TestUpOpenOnlyRefusesABranchWithAPR(t *testing.T) {
	_, branch, ghLog := upForTicket(t)
	t.Setenv("GH_PR_LIST", writeTemp(t, `[{"number":42,"url":"https://github.com/o/r/pull/42","title":"x","headRefName":"`+branch+`","headRefOid":"`+strings.Repeat("a", 40)+`"}]`))
	cmd := upCmd() // registering its flags resets them, so they are set after
	flagTicket, flagOpenOnly, flagYes = "PLAT-1", true, true
	t.Cleanup(func() { flagTicket, flagOpenOnly, flagYes = "", false, false })
	out := captureStdout(t)
	err := runUp(cmd, nil)
	if printed := out(); err == nil || !strings.Contains(printed, "already has a PR") {
		t.Errorf("want a refusal, got %v\n%s", err, printed)
	}
	if b, _ := os.ReadFile(ghLog); strings.Contains(string(b), "graphql") {
		t.Errorf("went on to the reply path:\n%s", b)
	}
}

// run.md is YAML, which quotes a task's numeric key, `ticket: "10000"`. The audit gate matched the
// line exactly and read every task's checks as forged, so no task's PR could open.
func TestCheckAuditPassesATaskWithANumericKey(t *testing.T) {
	base, _ := harness(t)
	auditDone(t, base, "10000")
	runs, _ := filepath.Glob(filepath.Join(base, "o", "r", "runs", "*", "run.md"))
	for _, r := range runs {
		os.WriteFile(r, []byte(strings.Replace(read(t, r), "ticket: 10000", `ticket: "10000"`, 1)), 0o644)
	}
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	if err := checkAudit(cfg, Target{Owner: "o", Repo: "r", Ticket: "10000"}); err != nil {
		t.Errorf("a task's answered checks: %v", err)
	}
}
