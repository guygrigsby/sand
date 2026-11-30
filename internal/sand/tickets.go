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
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Ticket is a Jira issue as sand received it. ParseTicket is the only way to make one.
type Ticket struct {
	Key, Summary, Description string
	Source                    string // csv or paste
}

var ticketKeyRe = regexp.MustCompile(`\A[A-Z][A-Z0-9]+-[0-9]+\z`)

// ParseTicket checks a ticket's key and summary, so a Ticket that exists is a valid one.
func ParseTicket(key, summary, description, source string) (Ticket, error) {
	key, summary = strings.TrimSpace(key), strings.TrimSpace(summary)
	if !ticketKeyRe.MatchString(key) {
		return Ticket{}, fmt.Errorf("%q is not a Jira key like PLAT-123", key)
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

// promptTicket reads one ticket at the terminal: key, summary, then the description until
// end of input, because a pasted description has blank lines of its own.
func promptTicket(in *bufio.Reader, out io.Writer) (Ticket, error) {
	line := func(q string) (string, error) {
		fmt.Fprint(out, q)
		s, err := in.ReadString('\n')
		if err != nil && s == "" {
			return "", err
		}
		return strings.TrimSpace(s), nil
	}
	key, err := line("Jira key: ")
	if err != nil {
		return Ticket{}, fmt.Errorf("no ticket given: %w", err)
	}
	summary, err := line("Summary: ")
	if err != nil {
		return Ticket{}, fmt.Errorf("no summary given: %w", err)
	}
	fmt.Fprintln(out, "Description (paste it, then Ctrl-D on a line of its own):")
	desc, err := io.ReadAll(in)
	if err != nil {
		return Ticket{}, err
	}
	return ParseTicket(strings.ToUpper(key), summary, string(desc), "paste")
}

// agentNames are the names assignments take, the first free one each time: the peoples and
// creatures of the Daevabad books, the run board's theme, from the author's glossary and the
// named ifrit and marid. Lowercase letters only, so a name is safe anywhere it lands: a unit, a
// prefix, a prompt. Nineteen names is nineteen live assignments.
var agentNames = []string{
	"djinn", "ifrit", "marid", "daeva", "peri", "shedu", "simurgh", "karkadann", "zahhak", "rukh",
	"ghoul", "nasnas", "ishta", "aeshma", "vizaresh", "qandisha", "sakhr", "sobek", "tiamat",
}

// ticketBranch is the branch an assignment works on: the prefix, the key, then the summary.
func ticketBranch(prefix string, t Ticket) string {
	return branchPrefix(prefix) + t.Key + "-" + branchSlug(t.Summary, "ticket")
}

var ticketBranchRe = regexp.MustCompile(`\A([A-Z][A-Z0-9]+-[0-9]+)-.`)

// ticketFromBranch takes the key back out of a branch ticketBranch named.
func ticketFromBranch(prefix, branch string) (string, bool) {
	rest, ok := strings.CutPrefix(branch, branchPrefix(prefix))
	if m := ticketBranchRe.FindStringSubmatch(rest); ok && m != nil {
		return m[1], true
	}
	return "", false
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
	Branch     string `yaml:"branch"`
	Worktree   string `yaml:"worktree"`
	Base       string `yaml:"base"`
	BaseCommit string `yaml:"base_commit"`
	CreatedAt  string `yaml:"created_at"`
}

// liveAssignments is every ticket key on the box that is not withdrawn, with its agent. A key
// or a name in here is taken.
func liveAssignments(cfg Config, repo Target) (map[string]string, error) {
	dir := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo), "tickets")
	remote := "cd " + remoteQuote(dir) + " 2>/dev/null || exit 0; for d in */; do k=${d%/}; " +
		`[ -e "$k/withdrawn.md" ] && continue; [ -e "$k/ticket.md" ] || continue; ` +
		// The agent from the front matter only: a description can have an "agent:" line too.
		`printf '%s\t%s\n' "$k" "$(sed -n '2,/^---$/s/^agent: //p' "$k/ticket.md")"; done`
	out, err := exec.Command(sshBin(), cfg.Host, remote).Output()
	if err != nil {
		return nil, fmt.Errorf("listing the assignments on %s: %w", cfg.Host, err)
	}
	live := map[string]string{}
	for l := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		// A directory not named for a key is not an assignment, whatever is in it.
		if k, a, ok := strings.Cut(l, "\t"); ok && ticketKeyRe.MatchString(k) {
			live[k] = a
		}
	}
	return live, nil
}

func freeName(taken map[string]bool) (string, error) {
	for _, n := range agentNames {
		if !taken[n] {
			return n, nil
		}
	}
	return "", fmt.Errorf("all %d agent names are taken; withdraw an assignment first", len(agentNames))
}

// runNew turns tickets into assignments and starts every one's agent at once.
func runNew(args []string, in io.Reader) error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	if err := requireBranchPrefix(cfg); err != nil {
		return err
	}
	var tickets []Ticket
	answers := bufio.NewReader(in)
	if len(args) > 0 {
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		if tickets, err = ParseTicketsCSV(f); err != nil {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		// A CSV can come from the box's inbox, which any agent there can write, and every ticket
		// in it becomes a prompt. So the operator sees them all and says yes first.
		fmt.Printf("%s has %d ticket(s):\n", args[0], len(tickets))
		for _, t := range tickets {
			fmt.Printf("  %s  %s\n", t.Key, t.Summary)
		}
		if !flagDryRun && !confirm(answers, os.Stdout, "Assign them and start their agents?") {
			return nil
		}
	} else {
		t, err := promptTicket(answers, os.Stdout)
		if err != nil {
			return err
		}
		tickets = []Ticket{t}
	}
	repo, err := currentRepo()
	if err != nil {
		return err
	}
	live, err := liveAssignments(cfg, repo)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, a := range live {
		taken[a] = true
	}
	repoDir := cmp.Or(flagRepoDir, checkoutDir(repo))
	if !flagDryRun {
		fetch := "cd -- " + remoteQuote(repoDir) + " && git fetch --quiet " + shellQuote(flagRemote)
		if out, err := exec.Command(sshBin(), cfg.Host, fetch).CombinedOutput(); err != nil {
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
		name, err := freeName(taken)
		if err != nil {
			o.add(label, err)
			continue
		}
		job, err := assign(cfg, repo, repoDir, t, name)
		if err != nil {
			o.add(label, err)
			continue
		}
		taken[name] = true
		if job == nil {
			o.add(label, fmt.Errorf("%w: dry run", errNothingToDo))
			continue
		}
		job.label = name + " " + t.Key
		jobs = append(jobs, job)
	}
	return startAgents(cfg, &o, jobs)
}

// assign makes one ticket's assignment on the box: the worktree on its own branch from a fresh
// base, then ticket.md, and readies its work agent. The worktree path is absolute because git
// records it as given, and the agent lock is named from what git records.
func assign(cfg Config, repo Target, repoDir string, t Ticket, agent string) (*agentJob, error) {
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
	addCmd := exec.Command(sshBin(), cfg.Host, add)
	addCmd.Stderr = &stderr
	out, err := addCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("adding a worktree for %s on %s: %w (%s)", branch, cfg.Host, err, strings.TrimSpace(stderr.String()))
	}
	worktree, baseCommit, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")

	fm, err := yaml.Marshal(assignmentRecord{
		Key: t.Key, Summary: t.Summary, Source: t.Source, Agent: agent, Branch: branch,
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
	run, err := agentRun(cfg, target, boxCheckout{dir: worktree, linked: true}, "work", workPrompt(t, agent, branch, dir))
	if err != nil {
		return nil, err
	}
	run.Ticket = t.Key
	return &agentJob{run: run, report: func() error {
		if _, err := loadPRDraft(cfg, Target{Owner: repo.Owner, Repo: repo.Repo, Ticket: t.Key}, true); err != nil {
			return fmt.Errorf("%s finished without a PR description in %s:%s: %w", agent, cfg.Host, dir, err)
		}
		fmt.Printf("%s has a PR description in %s:%s; `sand up` opens the draft PR\n", agent, cfg.Host, dir)
		return nil
	}}, nil
}

func workPrompt(t Ticket, agent, branch, dir string) string {
	return fmt.Sprintf(
		"Use the sand skill. You are %s, working Jira ticket %s on branch %s in this checkout. "+
			"Read %s/ticket.md first: its body is the ticket. Confirm %s is checked out and stop if it "+
			"is not. Do what the ticket asks: change the code, run the project's own checks, and commit "+
			"as you go on %s, never another branch. When it is done, write a one-line PR title to "+
			"%s/pr-title.txt and the PR body as GitHub Markdown to %s/pr-description.md, starting with "+
			"the line `Jira: %s`. For both, use the voice skill's pr-description register when it is "+
			"there (~/.claude/voice/rules.md, ~/.claude/voice/voice.md). If the ticket cannot be done "+
			"as written, write no PR description and end by saying why. Do not run sand or gh, or push.",
		agent, t.Key, branch, dir, branch, branch, dir, dir, t.Key)
}
