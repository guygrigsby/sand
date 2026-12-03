package sand

// Tickets come from Jira on the Mac, as a CSV export or typed at a prompt. Each becomes an
// assignment on the box: its own worktree, branch and named agent, and every agent works at
// once. docs/specs/tickets.md has the model, docs/adr/0001-tickets-run-as-units-on-the-box.md
// the decisions.

import (
	"bufio"
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Ticket is a Jira issue as sand received it. ParseTicket is the only way to make one.
type Ticket struct {
	Key, Summary, Description string
	Source                    string // csv or paste
}

// A ticket key is a Jira key, or a bare number for a one-off task from the run board.
var (
	ticketKeyRe = regexp.MustCompile(`\A(?:[A-Z][A-Z0-9]+-[0-9]+|[0-9]+)\z`)
	taskKeyRe   = regexp.MustCompile(`\A[0-9]+\z`)
)

// isTask reports whether a key is a one-off task's number rather than a Jira issue's key.
func isTask(key string) bool { return taskKeyRe.MatchString(key) }

// ParseTicket checks a ticket's key and summary, so a Ticket that exists is a valid one.
func ParseTicket(key, summary, description, source string) (Ticket, error) {
	key, summary = strings.TrimSpace(key), strings.TrimSpace(summary)
	if !ticketKeyRe.MatchString(key) {
		return Ticket{}, fmt.Errorf("%q is not a Jira key like PLAT-123 or a task number", key)
	}
	if summary == "" || strings.ContainsAny(summary, "\r\n") {
		return Ticket{}, fmt.Errorf("%s needs a one-line summary", key)
	}
	return Ticket{Key: key, Summary: summary, Description: strings.TrimSpace(description), Source: source}, nil
}

// ParseTicketsCSV reads a Jira CSV export by header name, so column order and every other
// column are Jira's business. Jira repeats some headers (Labels, Sprint); the first of each wins.
// One bad row fails the file, naming the row: a half-imported batch is harder to reason about
// than fixing one line and running it again. A file with no rows is a wrong file, not an empty
// batch, so it fails too.
func ParseTicketsCSV(r io.Reader) ([]Ticket, error) {
	rows := csv.NewReader(r)
	rows.FieldsPerRecord = -1
	header, err := rows.Read()
	if err != nil {
		return nil, fmt.Errorf("reading the CSV header: %w", err)
	}
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		if _, seen := col[h]; !seen {
			col[h] = i
		}
	}
	for _, need := range []string{"issue key", "summary"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("the CSV has no %q column; it needs Issue key and Summary, and reads Description when there is one", need)
		}
	}
	field := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return rec[i]
		}
		return ""
	}
	var out []Ticket
	for n := 2; ; n++ {
		rec, err := rows.Read()
		if errors.Is(err, io.EOF) && len(out) == 0 {
			return nil, fmt.Errorf("no ticket rows under the header")
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", n, err)
		}
		t, err := ParseTicket(field(rec, "issue key"), field(rec, "summary"), field(rec, "description"), "csv")
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", n, err)
		}
		out = append(out, t)
	}
}

// promptTicket reads one ticket at the terminal: key, summary, then the description.
func promptTicket(in *bufio.Reader, out io.Writer) (Ticket, error) {
	line := func(q string) (string, error) {
		fmt.Fprint(out, q)
		s, err := in.ReadString('\n')
		if err != nil && s == "" {
			return "", err
		}
		return strings.TrimSpace(s), nil
	}
	key, err := line("Jira key or task number: ")
	if err != nil {
		return Ticket{}, fmt.Errorf("no ticket given: %w", err)
	}
	summary, err := line("Summary: ")
	if err != nil {
		return Ticket{}, fmt.Errorf("no summary given: %w", err)
	}
	// A lone dot ends it, as in mail: a pasted description has blank lines of its own, and
	// the confirmation still has to be read after it.
	fmt.Fprintln(out, "Description (paste it, then a line holding only a dot, or Ctrl-D):")
	var desc strings.Builder
	for {
		l, err := in.ReadString('\n')
		if strings.TrimRight(l, "\r\n") == "." {
			break
		}
		desc.WriteString(l)
		if err != nil {
			break
		}
	}
	return ParseTicket(strings.ToUpper(key), summary, desc.String(), "paste")
}

// ticketBranch is the branch an assignment works on: the prefix, the key, then the summary. A
// task's key gets `task-` in front, because `<prefix>/<n>-<title>` is already a hand-made
// GitHub-issue branch, and `up` would read a bare number both ways.
func ticketBranch(prefix string, t Ticket) string {
	key := t.Key
	if isTask(key) {
		key = "task-" + key
	}
	return branchPrefix(prefix) + key + "-" + branchSlug(t.Summary, "ticket")
}

var ticketBranchRe = regexp.MustCompile(`\A(?:task-([0-9]+)|([A-Z][A-Z0-9]+-[0-9]+))-.`)

// ticketFromBranch takes the key back out of a branch ticketBranch named.
func ticketFromBranch(prefix, branch string) (string, bool) {
	rest, ok := strings.CutPrefix(branch, branchPrefix(prefix))
	if m := ticketBranchRe.FindStringSubmatch(rest); ok && m != nil {
		return m[1] + m[2], true
	}
	return "", false
}

// ticketLink is the ticket's page on the configured Jira site, and empty for a task, which has
// no Jira issue.
func ticketLink(cfg Config, key string) (string, error) {
	if isTask(key) {
		return "", nil
	}
	if cfg.JiraURL == "" {
		return "", fmt.Errorf("no jira_url, so a ticket's PR cannot link its ticket: " +
			"`sand config set jira_url https://<site>.atlassian.net`")
	}
	return strings.TrimRight(cfg.JiraURL, "/") + "/browse/" + key, nil
}

// withFixes ends a PR body with the ticket's Fixes line, unless the body already has it or
// there is no link to give.
func withFixes(body []byte, link string) []byte {
	if link == "" {
		return body
	}
	line := "Fixes " + link
	if strings.Contains(string(body), line) {
		return body
	}
	return []byte(strings.TrimRight(string(body), "\n") + "\n\n" + line + "\n")
}

func (t Target) ticketPath(base, key string) string {
	return path.Join(base, segment(t.Owner), segment(t.Repo), "tickets", segment(key))
}

// assignmentRecord is ticket.md's front matter; the ticket's description is its body.
type assignmentRecord struct {
	Key        string `yaml:"key"`
	Summary    string `yaml:"summary"`
	Source     string `yaml:"source"`
	Agent      string `yaml:"agent"`
	Tier       Tier   `yaml:"tier"`
	TierReason string `yaml:"tier_reason"`
	Branch     string `yaml:"branch"`
	Worktree   string `yaml:"worktree"`
	Base       string `yaml:"base"`
	BaseCommit string `yaml:"base_commit"`
	CreatedAt  string `yaml:"created_at"`
}

// boxAssignment is what the box's tickets/ says about one key.
type boxAssignment struct {
	agent, branch, worktree string
	withdrawn, merged       bool
	described               bool   // pr-description.md is there: the agent says it is done
	published               string // publish.md's outcome, or empty when there is none
}

// boxAssignments is every ticket key on the box with an assignment, withdrawn or not.
func boxAssignments(cfg Config, repo Target) (map[string]boxAssignment, error) {
	dir := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo), "tickets")
	// Fields from the front matter only: a description can have an "agent:" line too.
	field := func(name string) string {
		return `"$(sed -n '2,/^---$/s/^` + name + `: //p' "$k/ticket.md")"`
	}
	remote := "cd " + remoteQuote(dir) + " 2>/dev/null || exit 0; for d in */; do k=${d%/}; " +
		`[ -e "$k/ticket.md" ] || continue; w=0; [ -e "$k/withdrawn.md" ] && w=1; m=0; [ -e "$k/merged.md" ] && m=1; d=0; [ -e "$k/pr-description.md" ] && d=1; ` +
		`p=$(sed -n '2,/^---$/s/^outcome: //p' "$k/publish.md" 2>/dev/null); ` +
		`printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$k" "$w" "$m" "$d" "$p" ` + field("agent") + " " + field("branch") + " " + field("worktree") + "; done"
	out, err := remoteSh(cfg.Host, remote).Output()
	if err != nil {
		return nil, fmt.Errorf("listing the assignments on %s: %w", cfg.Host, err)
	}
	all := map[string]boxAssignment{}
	// Newlines only: a record whose last fields are empty ends in tabs, and TrimSpace takes them.
	for l := range strings.SplitSeq(strings.TrimRight(string(out), "\n"), "\n") {
		f := strings.Split(l, "\t")
		// A directory not named for a key is not an assignment, whatever is in it.
		if len(f) == 8 && ticketKeyRe.MatchString(f[0]) {
			all[f[0]] = boxAssignment{withdrawn: f[1] == "1", merged: f[2] == "1", described: f[3] == "1", published: f[4],
				agent: f[5], branch: f[6], worktree: f[7]}
		}
	}
	return all, nil
}

// liveAssignments is every ticket key on the box that is neither withdrawn nor merged, with its
// agent. A key or a name in here is taken.
func liveAssignments(cfg Config, repo Target) (map[string]string, error) {
	all, err := boxAssignments(cfg, repo)
	if err != nil {
		return nil, err
	}
	live := map[string]string{}
	for k, a := range all {
		if !a.withdrawn && !a.merged {
			live[k] = a.agent
		}
	}
	return live, nil
}

// runNew turns tickets into assignments and starts every one's agent at once: from a CSV, from
// the box's inbox, or one typed at the prompt.
func runNew(args []string, in io.Reader) error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	if err := requireBranchPrefix(cfg); err != nil {
		return err
	}
	answers := bufio.NewReader(in)
	if flagInbox {
		if len(args) > 0 || flagRepoDir != "" {
			return fmt.Errorf("--inbox takes every repo's CSVs from the box, so it takes no file and no --repo-dir")
		}
		return newFromInbox(cfg, answers)
	}
	repo, err := currentRepo()
	if err != nil {
		return err
	}
	var tickets []Ticket
	if len(args) > 0 {
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		if tickets, err = ParseTicketsCSV(f); err != nil {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		fmt.Printf("%s has %d ticket(s):\n", args[0], len(tickets))
	} else {
		t, err := promptTicket(answers, os.Stdout)
		if err != nil {
			return err
		}
		tickets = []Ticket{t}
	}
	// A CSV can come from the box's inbox, which any agent there can write, and every ticket
	// becomes a prompt. So the operator sees them all, with triage's tiers, and says yes first.
	tiers := confirmTickets(cfg, "the prompt", tickets, answers, os.Stdout)
	if tiers == nil {
		return nil
	}
	return assignTickets(cfg, repo, tickets, tiers)
}

// assignTickets gives every ticket not already assigned its assignment, then starts every one's
// agent at once.
func assignTickets(cfg Config, repo Target, tickets []Ticket, tiers map[string]triaged) error {
	all, err := boxAssignments(cfg, repo)
	if err != nil {
		return err
	}
	live, taken := map[string]string{}, map[string]bool{}
	for k, a := range all {
		// A withdrawn ticket keeps its agent's name: it stays on the run board and can be
		// reinstated. Only a merge, or clearing its directory, frees the name.
		if !a.merged {
			taken[a.agent] = true
		}
		if !a.withdrawn && !a.merged {
			live[k] = a.agent
		}
	}
	repoDir := cmp.Or(flagRepoDir, checkoutDir(repo))
	if !flagDryRun {
		fetch := "cd -- " + remoteQuote(repoDir) + " && git fetch --quiet " + shellQuote(flagRemote)
		if out, err := remoteSh(cfg.Host, fetch).CombinedOutput(); err != nil {
			return fmt.Errorf("fetching %s in %s:%s: %w (%s)", flagRemote, cfg.Host, repoDir, err, strings.TrimSpace(string(out)))
		}
	}

	var o outcomes
	var jobs []*agentJob
	for _, t := range tickets {
		label := t.Key
		fmt.Printf("\n== %s %s\n", t.Key, t.Summary)
		if agent, ok := live[t.Key]; ok {
			o.add(label, fmt.Errorf("%w: already assigned to %s", errNothingToDo, agent))
			continue
		}
		// Its worktree, branch and directory outlive the withdrawal, and may hold work worth
		// keeping, so clearing them is the operator's call, not this command's.
		if a, ok := all[t.Key]; ok && a.withdrawn {
			o.add(label, fmt.Errorf("%s was withdrawn, and its worktree, branch and ticket directory are still on %s. "+
				"To assign it again, clear them there first, which deletes %s's work:\n"+
				"  git -C %s worktree remove --force %s\n  git -C %s branch -D %s\n  rm -r %s",
				t.Key, cfg.Host, a.agent, repoDir, a.worktree, repoDir, a.branch, repo.ticketPath(cfg.RemoteDir, t.Key)))
			continue
		}
		// Its worktree and branch are gone with the merge, but its directory records the PR.
		if a, ok := all[t.Key]; ok && a.merged {
			o.add(label, fmt.Errorf("%s was merged. To assign it again, remove its record on %s first:\n  rm -r %s",
				t.Key, cfg.Host, repo.ticketPath(cfg.RemoteDir, t.Key)))
			continue
		}
		// Asked now, not when the PR opens an hour of agent work later.
		if _, err := ticketLink(cfg, t.Key); err != nil {
			o.add(label, err)
			continue
		}
		tier, ok := tiers[t.Key]
		if !ok {
			tier = triaged{tierSonnet, "no triage; sonnet by default"}
		}
		agent, err := freeAgent(tier.tier, taken)
		if err != nil {
			o.add(label, err)
			continue
		}
		name := agent.Name
		job, err := assign(cfg, repo, repoDir, t, agent, tier)
		if err != nil {
			o.add(label, err)
			continue
		}
		// A key twice in one batch is one assignment: the second would find the branch taken.
		taken[name], live[t.Key] = true, name
		if job == nil {
			o.add(label, fmt.Errorf("%w: dry run", errNothingToDo))
			continue
		}
		// Assigning is the operator's approval: this ticket may now publish on its own (ADR 0004).
		if err := approve(repo.Slug(), t.Key); err != nil {
			warn(fmt.Sprintf("%s is assigned, but recording its approval on this Mac failed, so its PR "+
				"waits for Up on the run board: %v", t.Key, err))
		}
		job.label = name + " " + t.Key
		jobs = append(jobs, job)
	}
	return startAgents(cfg, &o, jobs)
}

// assign makes one ticket's assignment on the box: the worktree on its own branch from a fresh
// base, then ticket.md, and readies its work agent. The worktree path is absolute because git
// records it as given, and the agent lock is named from what git records.
func assign(cfg Config, repo Target, repoDir string, t Ticket, a rosterAgent, tier triaged) (*agentJob, error) {
	agent := a.Name
	branch := ticketBranch(cfg.BranchPrefix, t)
	base := flagRemote + "/" + flagBase
	dir := repo.ticketPath(cfg.RemoteDir, t.Key)
	fmt.Printf("agent %s, branch %s\n", agent, branch)
	if flagDryRun {
		fmt.Printf("dry run: would add a worktree on %s from %s and start %s in it\n", branch, base, agent)
		return nil, nil
	}
	add := "set -e; cd -- " + remoteQuote(repoDir) + "; b=$(git rev-parse " + shellQuote(base) + "); " +
		`w="$HOME"/projects/` + shellQuote(segment(repo.Repo)+"-worktrees/"+segment(t.Key)) + `; ` +
		`mkdir -p "$(dirname "$w")"; git worktree add --quiet -b ` + shellQuote(branch) + ` "$w" "$b"; ` +
		`printf '%s\n%s\n' "$w" "$b"`
	// Stdout only: git's warnings go to stderr, and one in the output became the worktree path.
	var stderr strings.Builder
	addCmd := remoteSh(cfg.Host, add)
	addCmd.Stderr = &stderr
	out, err := addCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("adding a worktree for %s on %s: %w (%s)", branch, cfg.Host, err, strings.TrimSpace(stderr.String()))
	}
	worktree, baseCommit, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")

	fm, err := yaml.Marshal(assignmentRecord{
		Key: t.Key, Summary: t.Summary, Source: t.Source, Agent: agent, Tier: a.Tier, TierReason: tier.reason, Branch: branch,
		Worktree: worktree, Base: base, BaseCommit: baseCommit, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}
	local, err := os.MkdirTemp("", "sand-ticket-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(local)
	body := "---\n" + string(fm) + "---\n\n" + t.Description + "\n"
	if err := os.WriteFile(filepath.Join(local, "ticket.md"), []byte(body), 0o644); err != nil {
		return nil, err
	}
	if err := sendDir(cfg.Host, local, dir); err != nil {
		return nil, err
	}

	target := repo
	target.Branch = branch
	// Every run of an agent uses its tier, whatever harness and model the config names for pulls.
	runCfg := cfg
	runCfg.Harness, runCfg.Model = "claude", string(a.Tier)
	run, err := agentRun(runCfg, target, boxCheckout{dir: worktree, linked: true}, "work", workPrompt(t, agent, branch, dir))
	if err != nil {
		return nil, err
	}
	run.Ticket = t.Key
	return &agentJob{run: run}, nil
}

func workPrompt(t Ticket, agent, branch, dir string) string {
	return fmt.Sprintf(
		"Use the sand skill. You are %s, working ticket %s on branch %s in this checkout. "+
			"Read %s/ticket.md first: its body is the ticket. Confirm %s is checked out and stop if it "+
			"is not. Do what the ticket asks: change the code, run the project's own checks, and commit "+
			"as you go on %s, never another branch. When it is done, write a one-line PR title to "+
			"%s/pr-title.txt and the PR body as GitHub Markdown to %s/pr-description.md. Add no Jira or "+
			"Fixes line: sand adds the ticket's link (%s) itself. For both, use the voice skill's pr-description register when it is "+
			"there (~/.claude/voice/rules.md, ~/.claude/voice/voice.md). If the ticket cannot be done "+
			"as written, write no PR description and end by saying why. If you are stuck, or need a decision "+
			"only the operator can make, ask through the sand skill's help section, in %s, rather than "+
			"ending with a question nobody will read. "+
			"Do not run sand or gh, or push.",
		agent, t.Key, branch, dir, branch, branch, dir, dir, t.Key, path.Join(path.Dir(path.Dir(dir)), "help"))
}

// inboxName is the shape of a file the run board leaves in the inbox. The name reaches ssh
// command lines, quoted, and anything else in the inbox is not ours to read.
var inboxName = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._-]*\.csv\z`)

// newFromInbox takes every CSV waiting in every repo's inbox on the box, whichever checkout it
// runs in. The run board writes one inbox per repo, and reading only the inbox of the checkout
// it ran in left an aperture upload unseen while it ran in sand's. The repo comes from the
// inbox's path, `<owner>/<repo>/inbox`, so nothing asks gh, and a Mac with no checkout of that
// repo can still assign its tickets: they are worked on the box. A symlinked owner, repo or inbox
// directory is skipped with a warning, so one upload cannot start agents in another repo's
// checkout and one bad directory cannot stop the rest.
func newFromInbox(cfg Config, answers *bufio.Reader) error {
	list := "cd " + remoteQuote(cfg.RemoteDir) + " 2>/dev/null || exit 0; for d in */*/inbox; do " +
		`[ -d "$d" ] || continue; o=${d%%/*}; r=${d#*/}; r=${r%/inbox}; ` +
		`if [ -L "$o" ] || [ -L "$o/$r" ] || [ -L "$d" ]; then printf 'link\t%s\t%s\n' "$o" "$r"; continue; fi; ` +
		`for f in "$d"/*.csv "$d"/*.csv.taking; do [ -f "$f" ] && [ ! -L "$f" ] && printf 'file\t%s\t%s\t%s\n' "$o" "$r" "${f##*/}"; done; ` +
		`done; exit 0`
	var stderr strings.Builder
	listCmd := remoteSh(cfg.Host, list)
	listCmd.Stderr = &stderr
	out, err := listCmd.Output()
	if err != nil {
		return fmt.Errorf("reading the inboxes on %s: %w (%s)", cfg.Host, err, strings.TrimSpace(stderr.String()))
	}
	files := map[Target][]string{}
	for l := range strings.SplitSeq(strings.TrimRight(string(out), "\n"), "\n") {
		f := strings.Split(l, "\t")
		switch {
		case len(f) == 3 && f[0] == "link":
			warn(fmt.Sprintf("%s:%s/%s/%s or its inbox is a symlink; skipped", cfg.Host, cfg.RemoteDir, f[1], f[2]))
		case len(f) == 4 && f[0] == "file":
			repo := Target{Owner: f[1], Repo: f[2]}
			// Asked in a dialog with nobody at a terminal: only repos this Mac works on, since any
			// agent can make an inbox, and a dialog is easy to approve out of habit.
			if flagDialog && !slices.Contains(checkoutRepos(cfg), repo.Slug()) {
				continue
			}
			files[repo] = append(files[repo], f[3])
		}
	}
	if len(files) == 0 {
		fmt.Printf("nothing waiting in any inbox under %s:%s\n", cfg.Host, cfg.RemoteDir)
		return nil
	}
	repos := slices.SortedFunc(maps.Keys(files), func(a, b Target) int { return strings.Compare(a.Slug(), b.Slug()) })
	var errs []error
	for _, repo := range repos {
		fmt.Printf("\n=== %s\n", repo.Slug())
		if err := takeInbox(cfg, repo, files[repo], answers); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", repo.Slug(), err))
		}
	}
	return errors.Join(errs...)
}

// takeInbox takes one repo's inbox files, names as listed: F waiting, or F.taking left claimed.
//
// A file is claimed before it is read: F is renamed F.taking, which the run board shows as being
// taken and will not edit, so what was asked about is what moves to done/. A confirmed file moves
// to done/F once its tickets are assigned. A declined one, or one that does not parse, moves to
// rejected/F with F.error saying why. A run that dies leaves F.taking, and the next run takes it
// again: it asks again, and keys already assigned are skipped then.
func takeInbox(cfg Config, repo Target, listed []string, answers *bufio.Reader) error {
	inbox := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo), "inbox")
	// waiting and taken are file names without .taking: F.
	var waiting, taken []string
	for _, f := range listed {
		base, claimed := strings.CutSuffix(f, ".taking")
		switch {
		case !inboxName.MatchString(base):
			warn(fmt.Sprintf("%s:%s/%s is not an inbox file name; skipped", cfg.Host, inbox, f))
		case claimed:
			taken = append(taken, base)
		default:
			waiting = append(waiting, base)
		}
	}
	if len(waiting)+len(taken) == 0 {
		return nil
	}
	if flagDryRun {
		taken = append(taken, waiting...)
	} else if len(waiting) > 0 {
		var claim strings.Builder
		claim.WriteString("cd " + remoteQuote(inbox) + " && for f in")
		for _, f := range waiting {
			claim.WriteString(" " + shellQuote(f))
		}
		claim.WriteString(`; do [ -f "$f" ] && mv -- "$f" "$f.taking" && printf '%s\n' "$f"; done; exit 0`)
		out, err := remoteSh(cfg.Host, claim.String()).Output()
		if err != nil {
			return fmt.Errorf("claiming the inbox files on %s: %w", cfg.Host, err)
		}
		// A file gone before its claim was removed on the page: nothing to ask about.
		taken = append(taken, strings.Fields(string(out))...)
	}
	slices.Sort(taken)

	var tickets []Ticket
	var confirmed []string
	tiers := map[string]triaged{}
	for _, f := range taken {
		src := f + ".taking"
		if flagDryRun && slices.Contains(waiting, f) {
			src = f
		}
		raw, err := remoteSh(cfg.Host, "cat -- "+remoteQuote(path.Join(inbox, src))).Output()
		if err != nil {
			return fmt.Errorf("reading %s:%s/%s: %w", cfg.Host, inbox, src, err)
		}
		fmt.Printf("\n%s:\n", f)
		ts, err := ParseTicketsCSV(strings.NewReader(string(raw)))
		if err != nil {
			fmt.Printf("  %v\n", err)
			if !flagDryRun {
				moveInbox(cfg, inbox, f, "rejected", err.Error())
			}
			continue
		}
		got := confirmTickets(cfg, repo.Slug()+" inbox/"+f, ts, answers, os.Stdout)
		if flagDryRun {
			continue
		}
		if got == nil {
			moveInbox(cfg, inbox, f, "rejected", "declined by the operator")
			continue
		}
		maps.Copy(tiers, got)
		tickets = append(tickets, ts...)
		confirmed = append(confirmed, f)
	}
	if len(tickets) == 0 {
		return nil
	}
	err := assignTickets(cfg, repo, tickets, tiers)
	for _, f := range confirmed {
		moveInbox(cfg, inbox, f, "done", "")
	}
	return err
}

// moveInbox moves a claimed inbox file, F.taking, to done/F or rejected/F, and writes why
// beside a rejected one. A move that fails is a warning: F.taking stays, and the next run
// takes it again.
func moveInbox(cfg Config, inbox, f, to, why string) {
	dest := path.Join(to, f)
	remote := "cd " + remoteQuote(inbox) + " && mkdir -p " + shellQuote(to) + " && mv -- " + shellQuote(f+".taking") + " " + shellQuote(dest)
	if why != "" {
		remote += " && cat > " + shellQuote(dest+".error")
	}
	cmd := remoteSh(cfg.Host, remote)
	cmd.Stdin = strings.NewReader(why + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		warn(fmt.Sprintf("could not move %s.taking to %s/ on %s (%v, %s); the next run takes it again", f, to, cfg.Host, err, strings.TrimSpace(string(out))))
	}
}

// checkAudit is the gate before a ticket's PR opens: every branch check has run, GLM's audit and
// then the peer review, and the agent's session that took each one's findings in has finished. The
// marker files are the agent's to write, so the gate also checks what a dispatched check leaves:
// a run of that kind on record for this ticket whose log holds a report, and a resume run for it
// that finished. That stops a careless or lazy forgery. It is not a boundary: everything on the box
// runs as one user, which could write the runs too (docs/workflow.md).
func checkAudit(cfg Config, target Target) error {
	dir := target.ticketPath(cfg.RemoteDir, target.Ticket)
	runs := remoteQuote(path.Join(cfg.RemoteDir, segment(target.Owner), segment(target.Repo), "runs"))
	// run.md is YAML, which quotes a key that reads as a number: a task's is `ticket: "10000"`.
	ticket := "-e " + shellQuote("ticket: "+target.Ticket) + " -e " + shellQuote(`ticket: "`+target.Ticket+`"`)
	id := `[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]`
	// check prints where one branch check stands and returns 1, or returns 0 when it is answered.
	check := `check() { n=$1 h=$2; ` +
		`[ -e "$n.md" ] || { echo "none $n"; return 1; }; ` +
		`if grep -q '^outcome: failed' "$n.md"; then echo "failed $n"; cat "$n.md"; return 1; fi; ` +
		`a=$(fm run "$n.md"); case $a in ` + id + `) ;; *) echo "forged $n"; return 1 ;; esac; ` +
		`grep -qx "kind: $n" ` + runs + `/"$a"/run.md && grep -qxF ` + ticket + ` ` + runs + `/"$a"/run.md && ` +
		`grep -qF "$h" ` + runs + `/"$a"/log || { echo "forged $n"; return 1; }; ` +
		`r=$(fm run "$n-resumed.md" 2>/dev/null); ` +
		`case $r in "") echo "answering $n"; return 1 ;; none) [ "$adopted" = 1 ] && { echo "unanswered $n"; return 1; }; return 0 ;; ` + id + `) ;; *) echo "forged $n"; return 1 ;; esac; ` +
		`grep -q '^kind: resume$' ` + runs + `/"$r"/run.md && grep -qxF ` + ticket + ` ` + runs + `/"$r"/run.md || { echo "forged $n"; return 1; }; ` +
		`[ -e ` + runs + `/"$r"/end.md ] || { echo "answering $n"; return 1; }; ` +
		`o=$(fm outcome ` + runs + `/"$r"/end.md); [ "$o" = finished ] || { echo "resume-failed $n $o $r"; return 1; }; return 0; }; `
	var remote strings.Builder
	// A ticket the Mac adopted has a fresh agent for its findings, so "run: none" is not its answer,
	// whatever its box-written ticket.md says it is.
	adopted := "0"
	if adoptedKey(target.Slug(), target.Ticket) {
		adopted = "1"
	}
	remote.WriteString("adopted=" + adopted + "; cd " + remoteQuote(dir) + " 2>/dev/null || exit 0; " +
		`if [ -e dispatch-error.md ]; then echo error; cat dispatch-error.md; exit 0; fi; ` +
		`fm() { sed -n "2,/^---$/s/^$1: //p" "$2"; }; ` + check)
	for _, c := range branchChecks {
		remote.WriteString("check " + shellQuote(c.name) + " " + shellQuote(c.head) + " || exit 0; ")
	}
	remote.WriteString("echo done")
	out, err := boxShell(cfg.Host, remote.String()).Output()
	if err != nil {
		return fmt.Errorf("reading %s's checks on %s: %w", target.Ticket, cfg.Host, err)
	}
	line, rest, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	f := strings.Fields(line)
	if len(f) == 0 {
		return fmt.Errorf("%s's checks could not be read on %s", target.Ticket, cfg.Host)
	}
	label := "audit"
	for _, c := range branchChecks {
		if len(f) > 1 && f[1] == c.name {
			label = c.label
		}
	}
	switch f[0] {
	case "done":
		return nil
	case "error":
		return fmt.Errorf("the box's dispatcher cannot take %s's next step, so its PR does not open:\n%s",
			target.Ticket, indent(frontMatterBody(rest), "  "))
	case "failed":
		return fmt.Errorf("%s's %s failed, so its PR does not open:\n%s", target.Ticket, label, indent(frontMatterBody(rest), "  "))
	case "forged":
		return fmt.Errorf("%s's %s markers do not match a run the dispatcher made, so its PR does not open. "+
			"Delete its *-run.md, .md and -resumed.md in %s:%s, then `sand dispatch` runs it again",
			target.Ticket, label, cfg.Host, dir)
	case "answering":
		return fmt.Errorf("%w: its agent is still answering its %s", errNothingToDo, label)
	case "unanswered":
		return fmt.Errorf("%s's %s findings were never answered: its marker says no agent was resumed, which an "+
			"adopted ticket never says unless its ticket.md was edited. Check ticket.md's source and worktree, "+
			"delete the -resumed.md in %s:%s, then `sand dispatch`", target.Ticket, label, cfg.Host, dir)
	case "resume-failed":
		if len(f) == 4 {
			return fmt.Errorf("%s's agent did not answer its %s: its resume run %s ended %s (log: %s:%s/%s/log). "+
				"Once the cause is fixed, Retry on the run board, or delete %s-resumed.md in %s:%s and `sand dispatch`",
				target.Ticket, label, f[3], f[2], cfg.Host,
				path.Join(cfg.RemoteDir, segment(target.Owner), segment(target.Repo), "runs"), f[3], f[1], cfg.Host, dir)
		}
	}
	// No such check yet, and nothing running will start it: start it here.
	if _, err := installBoxBinary(cfg, os.Stdout); err == nil {
		_ = writeAuditModel(cfg)
		if err := kickDispatch(cfg); err == nil {
			return fmt.Errorf("%w: started its %s; `sand up` opens the PR once its agent has answered it", errNothingToDo, label)
		}
	}
	return fmt.Errorf("%w: waiting for its %s, and the box's dispatcher would not start; `sand dispatch` says why", errNothingToDo, label)
}
