package sand

// With no PR named, a command works on every branch checked out on the box. The box is where
// the work is, so it is what says which branches have any; the Mac's current branch says only
// where the Mac happens to be. See docs/workflow.md.

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

// boxBranch is a branch checked out on the box, with its open PR when it has one.
type boxBranch struct {
	target Target // Branch always; Number, Title, URL and HeadSHA only when hasPR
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
// detached, not protected. One ssh call lists the checkouts and one gh call the open PRs, so
// the cost does not grow with the number of worktrees.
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
	var prs []struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		URL         string `json:"url"`
		HeadRefName string `json:"headRefName"`
		HeadRefOID  string `json:"headRefOid"`
	}
	const limit = 500
	if err := ghJSON(&prs, "pr", "list", "--repo", repo.Slug(), "--state", "open", "--limit", strconv.Itoa(limit),
		"--json", "number,title,url,headRefName,headRefOid"); err != nil {
		return nil, fmt.Errorf("asking GitHub for the open PRs of %s: %w\n  gh auth status    says whether gh is logged in", repo.Slug(), err)
	}
	// A full page may be a truncated one, and a branch whose PR fell off the end would read as
	// having none, which `up` answers by opening a second.
	if len(prs) == limit {
		return nil, fmt.Errorf("%s has %d or more open PRs, more than one list can say for sure; name the PR", repo.Slug(), limit)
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
		b := boxBranch{target: repo, main: onMain}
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
	case errors.Is(err, errStillRunning):
		o.lines = append(o.lines, "  running  "+label+": "+strings.TrimPrefix(err.Error(), errStillRunning.Error()+": "))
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
			key, ok := ticketFromBranch(cfg.BranchPrefix, b.target.Branch)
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
		fmt.Printf("\n== %s\n", b.label())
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
	label  string
	run    AgentRun
	report func() error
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
		fmt.Printf("\nstarting the agent in %s:%s\n\n", cfg.Host, job.run.Dir)
		return errors.Join(RunAgent(job.run), job.report())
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

// runAgents starts every job at once, waits for all of them, then has each report back in
// turn so the reports do not interleave.
func runAgents(cfg Config, jobs []*agentJob) []error {
	errs := make([]error, len(jobs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	fmt.Println()
	for i, job := range jobs {
		fmt.Printf("starting the agent for %s in %s:%s\n", job.label, cfg.Host, job.run.Dir)
		w := &prefixWriter{mu: &mu, w: os.Stdout, prefix: "[" + job.label + "] "}
		job.run.Out = w
		wg.Go(func() {
			errs[i] = RunAgent(job.run)
			w.flush()
		})
	}
	fmt.Printf("%d agent(s) running; Ctrl-C stops watching, and they keep going on the box\n\n", len(jobs))
	wg.Wait()
	for i, job := range jobs {
		fmt.Printf("\n== %s\n", job.label)
		if !errors.Is(errs[i], errStillRunning) { // its work is not done, so there is nothing to read back
			errs[i] = errors.Join(errs[i], job.report())
		}
	}
	return errs
}

// prefixWriter writes whole lines, each with its prefix, under a lock several writers share, so
// concurrent agents never break into each other's lines. RunAgent writes to it from two
// goroutines (the stream and ssh's stderr), which the same lock covers.
type prefixWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		fmt.Fprintf(p.w, "%s%s", p.prefix, p.buf[:i+1])
		p.buf = p.buf[i+1:]
	}
}

func (p *prefixWriter) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) > 0 {
		fmt.Fprintf(p.w, "%s%s\n", p.prefix, p.buf)
		p.buf = nil
	}
}
