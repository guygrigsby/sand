package sand

// With no PR named, a command works on every branch checked out on the box. The box is where
// the work is, so it is what says which branches have any; the Mac's current branch says only
// where the Mac happens to be. See docs/workflow.md.

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

// boxBranch is a branch checked out on the box, with its open PR when it has one.
type boxBranch struct {
	target Target // Branch always; Number, Title, URL and HeadSHA only when hasPR
	head   string // the commit the box has out on the branch
	hasPR  bool
	main   bool  // the base itself, in a repo listed in push_main: signed and pushed straight
	err    error // why this branch cannot be acted on at all, listed as its failure
}

func (b boxBranch) label() string {
	if b.main {
		return b.target.Branch + " (straight to GitHub)"
	}
	if b.hasPR {
		return fmt.Sprintf("#%d %s", b.target.Number, b.target.Branch)
	}
	return b.target.Branch + " (no PR)"
}

// prArgs is the branch's PR as the argument the single-target commands take.
func (b boxBranch) prArgs() []string { return []string{strconv.Itoa(b.target.Number)} }

// validBranch reports whether git accepts name as a branch. Box-reported names reach git argv on
// the Mac, so `--tags` or a refspec reported as a branch would be read as an option or a mapping.
func validBranch(name string) bool {
	return exec.Command("git", "check-ref-format", "--branch", name).Run() == nil
}

// pushesMain reports whether the operator listed repo in push_main.
func pushesMain(cfg Config, repo Target) bool {
	for r := range strings.SplitSeq(cfg.PushMain, ",") {
		if strings.EqualFold(strings.TrimSpace(r), repo.Slug()) {
			return true
		}
	}
	return false
}

func isProtected(branch string) bool {
	return protectedBranches[branch] || strings.HasPrefix(branch, "release/")
}

// errNothingToDo is a branch with no work for this command: listed, not failed.
var errNothingToDo = errors.New("nothing to do")

// boxBranches is every branch checked out on the box that a command could act on: not
// detached, not protected. One ssh call lists the checkouts, and GitHub is asked about each
// branch by name, all at once. It used to list the repo's open PRs and match, which in
// tailscale/tailscale, with over 500 open, could not say for sure that a branch had none.
func boxBranches(cfg Config) ([]boxBranch, error) {
	repo, err := currentRepo()
	if err != nil {
		return nil, err
	}
	repoDir := cmp.Or(flagRepoDir, checkoutDir(repo))
	checkouts, err := boxCheckouts(cfg.Host, repoDir)
	if err != nil {
		return nil, err
	}
	var prs []boxPR
	if !skipPRLookup {
		if prs, err = openPRsOf(repo, checkouts); err != nil {
			return nil, err
		}
	}
	var out []boxBranch
	var idle []string
	for _, wt := range checkouts {
		onMain := wt.branch != "" && wt.branch == cmp.Or(flagBase, "main") && pushesMain(cfg, repo)
		if wt.branch == "" || isProtected(wt.branch) && !onMain {
			idle = append(idle, fmt.Sprintf("  %s: %s", wt.dir, cmp.Or(wt.branch, "detached HEAD")))
			continue
		}
		if !validBranch(wt.branch) {
			warn(fmt.Sprintf("%s:%s has %q out, which is not a valid branch name; skipped", cfg.Host, wt.dir, wt.branch))
			continue
		}
		b := boxBranch{target: repo, main: onMain, head: wt.head}
		b.target.Branch = wt.branch
		var numbers []string
		for _, pr := range prs {
			if pr.HeadRefName != wt.branch {
				continue
			}
			numbers = append(numbers, fmt.Sprintf("#%d", pr.Number))
			b.target.Number, b.target.Title, b.target.URL, b.target.HeadSHA = pr.Number, pr.Title, pr.URL, pr.HeadRefOID
			b.hasPR = true
		}
		// Two open PRs from one head is legal, and acting on either would post one's replies
		// on the other.
		if len(numbers) > 1 {
			b.err = fmt.Errorf("%s is the head of %s; name the PR to work on", wt.branch, strings.Join(numbers, " and "))
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		fmt.Printf("nothing to do: no checkout on %s has a branch to work on\n%s\n", cfg.Host, strings.Join(idle, "\n"))
	}
	return out, nil
}

// withPR keeps the branches that have an open PR.
func withPR(all []boxBranch) []boxBranch {
	var out []boxBranch
	for _, b := range all {
		if b.hasPR {
			out = append(out, b)
		}
	}
	return out
}

// outcomes is what a run over several branches did to each, printed once at the end.
type outcomes struct {
	lines  []string
	failed int
}

func (o *outcomes) add(label string, err error) {
	switch {
	case err == nil:
		o.lines = append(o.lines, "  ok       "+label)
	case errors.Is(err, errStarted):
		o.lines = append(o.lines, "  started  "+label+" "+strings.TrimPrefix(err.Error(), errStarted.Error()+" "))
	case errors.Is(err, errNothingToDo):
		o.lines = append(o.lines, "  nothing  "+label+": "+strings.TrimPrefix(err.Error(), errNothingToDo.Error()+": "))
	default:
		o.failed++
		o.lines = append(o.lines, "  FAILED   "+label+"\n"+indent(err.Error(), "           "))
	}
}

// err prints the summary and fails the run if any branch failed. Every failure carries its own
// message, which is the instruction: what to fix, then run the same command again. Branches that
// finished have nothing left to do, so the rerun only touches the rest.
func (o *outcomes) err() error {
	if len(o.lines) == 0 {
		return nil
	}
	fmt.Printf("\n%s\n", strings.Join(o.lines, "\n"))
	if o.failed > 0 {
		return fmt.Errorf("%d of %d branch(es) failed; each one says why above, and running this again redoes only those",
			o.failed, len(o.lines))
	}
	return nil
}

// firstLines is s cut to its first n lines, saying how many it left out.
func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n(%d more lines)", len(lines)-n)
}

func indent(s, by string) string {
	return by + strings.ReplaceAll(s, "\n", "\n"+by)
}

// eachBoxBranch runs fn on every branch checked out on the box, one after another, and keeps
// going past a failure: one branch's problem is never a reason to leave another's work undone.
// A cmd shares one reader of its stdin across every branch's prompts, because a reader per
// prompt reads ahead and swallows the next answer.
func eachBoxBranch(cmd *cobra.Command, fn func(boxBranch) error) error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	branches, err := boxBranches(cfg)
	if err != nil {
		return err
	}
	if cmd != nil {
		cmd.SetIn(bufio.NewReader(cmd.InOrStdin()))
	}
	if flagTicket != "" {
		branches = slices.DeleteFunc(branches, func(b boxBranch) bool {
			key, ok := branchTicket(cfg, b.target.Slug(), b.target.Branch)
			return !ok || key != flagTicket
		})
		switch len(branches) {
		case 0:
			return fmt.Errorf("no branch on %s is ticket %s's", cfg.Host, flagTicket)
		case 1:
		default:
			// One approval names one ticket and covers one branch, never every branch that reads as it.
			return fmt.Errorf("%d branches on %s read as ticket %s (%s and %s); publish one by its PR", len(branches),
				cfg.Host, flagTicket, branches[0].target.Branch, branches[1].target.Branch)
		}
	}
	var o outcomes
	for _, b := range branches {
		pendingHeader = "\n== " + b.label() + "\n"
		if !lazyHeaders {
			printHeader()
		}
		if b.err != nil {
			o.add(b.label(), b.err)
			continue
		}
		o.add(b.label(), fn(b))
	}
	return o.err()
}

// eachBoxPR is eachBoxBranch for a command that needs a PR: fn gets it as its argument, and a
// branch without one is listed as having nothing to do.
func eachBoxPR(fn func(args []string) error) error {
	return eachBoxBranch(nil, func(b boxBranch) error {
		if !b.hasPR {
			return fmt.Errorf("%w: no PR", errNothingToDo)
		}
		return fn(b.prArgs())
	})
}

// agentJob is an agent a command has readied and not started, and what reads its work back.
type agentJob struct {
	label string
	run   AgentRun
}

// prepare readies one target's files on the box and returns the agent to start for it, nil when
// there is nothing for one to do.
type prepare func(cfg Config, target Target) (*agentJob, error)

// runAgentCommand is a command whose point is starting an agent on the box. Named, it works on
// that PR. Unnamed, it does every box branch with a PR (runAgentsFor).
func runAgentCommand(args []string, prep prepare) error {
	if len(args) > 0 || flagPR != "" {
		cfg, target, err := setup(args)
		if err != nil {
			return err
		}
		job, err := prep(cfg, target)
		if err != nil || job == nil {
			return err
		}
		if err := ensureRemoteSkill(cfg, os.Stdout); err != nil {
			return err
		}
		err = startAgent(job.run)
		if !errors.Is(err, errStarted) {
			return err
		}
		fmt.Println(err)
		return nil
	}
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	branches, err := boxBranches(cfg)
	if err != nil {
		return err
	}
	return runAgentsFor(cfg, withPR(branches), func(cfg Config, b boxBranch) (*agentJob, error) {
		return prep(cfg, b.target)
	})
}

// runAgentsFor readies every branch in turn, then starts all their agents at once: each one is
// in its own checkout under that checkout's lock, so they share nothing but this terminal, and
// every line they print there carries the branch it came from.
func runAgentsFor(cfg Config, branches []boxBranch, prep func(Config, boxBranch) (*agentJob, error)) error {
	var o outcomes
	var jobs []*agentJob
	for _, b := range branches {
		fmt.Printf("\n== %s\n", b.label())
		if b.err != nil {
			o.add(b.label(), b.err)
			continue
		}
		job, err := prep(cfg, b)
		switch {
		case err != nil:
			o.add(b.label(), err)
		case job == nil:
			o.add(b.label(), fmt.Errorf("%w: no agent needed", errNothingToDo))
		default:
			job.label = b.label()
			jobs = append(jobs, job)
		}
	}
	return startAgents(cfg, &o, jobs)
}

// startAgents runs every readied job at once, adds each outcome, and prints the summary.
func startAgents(cfg Config, o *outcomes, jobs []*agentJob) error {
	if len(jobs) > 0 {
		if err := ensureRemoteSkill(cfg, os.Stdout); err != nil {
			return err
		}
		for i, err := range runAgents(cfg, jobs) {
			o.add(jobs[i].label, err)
		}
	}
	return o.err()
}

// runAgents starts every job at once and returns without waiting for any: each one's outcome is
// errStarted, or why it could not start.
func runAgents(cfg Config, jobs []*agentJob) []error {
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, job := range jobs {
		job.run.Out = os.Stdout
		wg.Go(func() { errs[i] = startAgent(job.run) })
	}
	wg.Wait()
	return errs
}

// lazyHeaders holds each branch's header back until the branch does something, so `up` over a
// box with many idle branches prints no empty ones; the summary at the end names them all.
// pendingHeader is the header waiting.
var (
	lazyHeaders   bool
	pendingHeader string
)

// printHeader prints the branch header waiting, if any, once.
func printHeader() {
	if pendingHeader != "" {
		fmt.Print(pendingHeader)
		pendingHeader = ""
	}
}

// draftedReplies is the PRs of repo with a reply drafted on the box and not yet posted, in one
// ssh for all of them. A reply is text under a thread file's `## reply` heading outside the
// template's comment; the Go reader of thread files is the authority, and this only decides
// whether up has anything to post. An error means "do not know", so nothing is skipped.
func draftedReplies(cfg Config, repo Target) (map[int]bool, error) {
	dir := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo))
	line := "cd " + remoteQuote(dir) + " 2>/dev/null || exit 0; for f in pr-*/c-*.md; do [ -f \"$f\" ] || continue; " +
		`awk 'BEGIN{st="";r=0;c=0;h=0} /^status: /&&st==""{st=$2} /^## reply/{r=1;next} r&&/^## /{r=0} ` +
		`r{if($0~/<!--/)c=1; if(!c&&$0~/[^[:space:]]/)h=1; if($0~/-->/)c=0} END{if(st=="pending"&&h)print FILENAME}' "$f"; done`
	out, err := boxShell(cfg.Host, line).Output()
	if err != nil {
		return nil, err
	}
	drafted := map[int]bool{}
	for f := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		pr, _, _ := strings.Cut(strings.TrimPrefix(f, "pr-"), "/")
		if n, err := strconv.Atoi(pr); err == nil {
			drafted[n] = true
		}
	}
	return drafted, nil
}

// boxPR is what boxBranches needs of an open PR.
type boxPR struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	HeadRefName string `json:"headRefName"`
	HeadRefOID  string `json:"headRefOid"`
	// HeadRepositoryOwner is whose repo the head is in: a fork's PR from a branch of the same
	// name is someone else's.
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
}

// openPRsOf is the open PRs whose head is one of the checkouts' branches, one query per branch,
// run at once. A failed query fails the lot: a branch whose PR could not be found would read as
// having none, which up answers by opening a second.
func openPRsOf(repo Target, checkouts []worktree) ([]boxPR, error) {
	var branches []string
	for _, wt := range checkouts {
		if wt.branch != "" && !slices.Contains(branches, wt.branch) {
			branches = append(branches, wt.branch)
		}
	}
	found := make([][]boxPR, len(branches))
	errs := make([]error, len(branches))
	var wg sync.WaitGroup
	for i, b := range branches {
		wg.Go(func() {
			errs[i] = ghJSON(&found[i], "pr", "list", "--repo", repo.Slug(), "--head", b, "--state", "open",
				"--json", "number,title,url,headRefName,headRefOid,headRepositoryOwner")
		})
	}
	wg.Wait()
	var prs []boxPR
	for i := range branches {
		if errs[i] != nil {
			return nil, fmt.Errorf("asking GitHub for %s's open PR in %s: %w\n  gh auth status    says whether gh is logged in", branches[i], repo.Slug(), errs[i])
		}
		for _, pr := range found[i] {
			// --head matches the name in any fork; sand pushes to the repo itself.
			owner := pr.HeadRepositoryOwner.Login
			if pr.HeadRefName == branches[i] && (owner == "" || strings.EqualFold(owner, repo.Owner)) {
				prs = append(prs, pr)
			}
		}
	}
	return prs, nil
}

// skipPRLookup lists the box's branches without asking GitHub for their PRs, for a command that
// would make no use of them: sign without --yes asks about every branch whatever its PR.
var skipPRLookup bool
