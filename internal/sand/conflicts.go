package sand

// A ticket's open PR that conflicts with its base is merged on the box, by an agent in the
// ticket's worktree, and the branch is then signed and pushed from the Mac: the box merges, the
// Mac signs, as the ring has it. Only GitHub can say a PR conflicts, so the Mac's sweep asks.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// openPR is what the sweep needs of a ticket's open PR to tell a conflict.
type openPR struct {
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
	Mergeable   string `json:"mergeable"`
}

// mergeConflicts takes each approved, live ticket in repo whose open PR GitHub calls
// CONFLICTING one step: start a merge agent for the PR's head, or once that agent's run has
// finished with the base merged in, sign and push the branch. merge-run.md in the ticket's
// directory records the run and the head it was for, so one head gets one merge.
func mergeConflicts(cfg Config, slug string, show func(title, msg string) error, log io.Writer) {
	owner, name, _ := strings.Cut(slug, "/")
	repo := Target{Owner: owner, Repo: name}
	all, err := boxAssignments(cfg, repo)
	if err != nil {
		fmt.Fprintf(log, "%s: %v\n", slug, err)
		return
	}
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for k := range all {
			if !yield(k) {
				return
			}
		}
	}) {
		a := all[key]
		if a.withdrawn || a.merged || !isApproved(slug, key) || !ticketsOwnBranch(cfg, slug, key, a.branch) {
			continue
		}
		var prs []openPR
		if err := ghJSON(&prs, "pr", "list", "-R", slug, "--head", a.branch, "--state", "open",
			"--json", "headRefName,headRefOid,baseRefName,mergeable"); err != nil {
			fmt.Fprintf(log, "%s %s: asking GitHub for its PR: %v\n", slug, key, err)
			continue
		}
		i := slices.IndexFunc(prs, func(p openPR) bool { return p.HeadRefName == a.branch })
		if i < 0 || prs[i].Mergeable != "CONFLICTING" || !oidRe.MatchString(prs[i].HeadRefOid) || !validBranch(prs[i].BaseRefName) {
			continue
		}
		if msg := mergeStep(cfg, repo, key, a.branch, prs[i]); msg != "" {
			show(slug, msg)
		}
	}
}

// mergeStep is one conflicting PR's next step, and what to tell the operator, if anything. What
// it acts on is the Mac's own record of the merge it started (mergeRecord), never the box's
// merge-run.md, and the push is held by sign --merge-of to one merge of the base into the PR head.
func mergeStep(cfg Config, repo Target, key, branch string, pr openPR) string {
	co, err := boxWorktree(cfg.Host, checkoutDir(repo), branch)
	if err != nil || !co.linked {
		return ""
	}
	rec, _ := mergeRecord(repo.Slug(), key)
	if rec.head != pr.HeadRefOid {
		return startMerge(cfg, repo, key, co, pr)
	}
	if rec.done {
		return "" // this head had its one merge; a new head gets the next
	}
	end := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo), "runs", rec.run, "end.md")
	out, err := readBox(cfg, "sed -n '2,/^---$/s/^outcome: //p' "+remoteQuote(end)+" 2>/dev/null; true")
	if err != nil {
		return ""
	}
	outcome := strings.TrimSpace(out)
	if outcome == "" {
		return "" // the merge is running; its end starts a sweep
	}
	// One attempt a head, whatever happens next, so a merge that will not sign is not a loop.
	if err := recordMerge(repo.Slug(), key, mergeRun{head: rec.head, run: rec.run, done: true}); err != nil {
		return fmt.Sprintf("%s: could not record its merge on this Mac: %v", key, err)
	}
	if outcome != "finished" {
		return fmt.Sprintf("%s: its PR conflicts with %s, and the merge agent's run %s ended %s; its log says why",
			key, pr.BaseRefName, rec.run, outcome)
	}
	dir, err := checkoutFor(cfg, repo.Slug())
	if err != nil {
		return fmt.Sprintf("%s: merged %s on the box, and %v", key, pr.BaseRefName, err)
	}
	if err := signAndPush(dir, branch, pr.BaseRefName, pr.HeadRefOid); err != nil {
		return fmt.Sprintf("%s: the merge of %s was not signed or pushed: %v", key, pr.BaseRefName, err)
	}
	return fmt.Sprintf("%s: merged %s and pushed", key, pr.BaseRefName)
}

// mergeRun is the Mac's record of the merge it started for a ticket: the PR head it was for, the
// run, and whether that head has had its one attempt.
type mergeRun struct {
	head, run string
	done      bool
}

// recordMerge writes the Mac's record of a ticket's merge.
func recordMerge(repo, key string, m mergeRun) error {
	p, err := statePath("merges", repo, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, fmt.Appendf(nil, "%s %s %t\n", m.head, m.run, m.done), 0o600)
}

// mergeRecord is the Mac's record of a ticket's merge, if there is one.
func mergeRecord(repo, key string) (mergeRun, bool) {
	p, err := statePath("merges", repo, key)
	if err != nil {
		return mergeRun{}, false
	}
	b, err := os.ReadFile(p)
	f := strings.Fields(string(b))
	if err != nil || len(f) != 3 || !oidRe.MatchString(f[0]) || !runIDRe.MatchString(f[1]) {
		return mergeRun{}, false
	}
	return mergeRun{head: f[0], run: f[1], done: f[2] == "true"}, true
}

// startMerge starts the merge agent for one PR head and records it in merge-run.md. A tree
// with an agent already in it is left for the next sweep.
func startMerge(cfg Config, repo Target, key string, co boxCheckout, pr openPR) string {
	t := Target{Owner: repo.Owner, Repo: repo.Repo, Ticket: key}
	run, err := agentRun(cfg, t, co, "merge", mergePrompt(key, pr.BaseRefName, co.dir))
	if err != nil {
		return fmt.Sprintf("%s: could not ready its merge agent: %v", key, err)
	}
	run.Ticket = key
	if err := startAgent(run); !errors.Is(err, errStarted) {
		if strings.Contains(fmt.Sprint(err), "already working") {
			return ""
		}
		return fmt.Sprintf("%s: could not start its merge agent: %v", key, err)
	}
	if err := recordMerge(repo.Slug(), key, mergeRun{head: pr.HeadRefOid, run: path.Base(run.RunDir)}); err != nil {
		return fmt.Sprintf("%s: started its merge agent, but could not record it on this Mac: %v", key, err)
	}
	// merge-run.md is for the run board to show; nothing on the Mac reads it.
	td := repo.ticketPath(cfg.RemoteDir, key)
	q := remoteQuote(td)
	cmd := boxShell(cfg.Host, "cat > "+q+"/.merge-run.md.tmp && mv "+q+"/.merge-run.md.tmp "+q+"/merge-run.md")
	cmd.Stdin = strings.NewReader("---\nrun: " + path.Base(run.RunDir) + "\nhead: " + pr.HeadRefOid + "\nbase: " + pr.BaseRefName +
		"\nstarted_at: " + time.Now().UTC().Format(time.RFC3339) + "\n---\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Sprintf("%s: started its merge agent, but could not record it: %v (%s)", key, err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("%s: its PR conflicts with %s; an agent is merging it on the box", key, pr.BaseRefName)
}

// mergePrompt is the merge agent's task: the base merged in, conflicts resolved, tests green,
// committed, not pushed.
func mergePrompt(key, base, dir string) string {
	return fmt.Sprintf("Ticket %s's PR conflicts with %s. In %s, run `git fetch origin %s` and `git merge origin/%s`, "+
		"then resolve every conflict so both sides' intent survives: read each conflicted file, "+
		"never take one side wholesale to make the markers go. Run the repo's tests (`make check` "+
		"if it has one) until they pass, and commit the merge. Do not rebase, do not force anything, "+
		"do not push: the Mac signs and pushes once you finish. If a conflict needs a decision only "+
		"the operator can make, run `git merge --abort` and ask them with a help request `to: operator`.",
		key, base, dir, base, base)
}

// signAndPush signs a conflict merge and pushes it, in the repo's Mac checkout: the sign step of
// up without the replies, held by --merge-of to one merge of base into prHead. --yes because the
// ticket was approved.
var signAndPush = func(dir, branch, base, prHead string) error {
	_, err := runSand(dir, "sign", branch, "--yes", "--push", "--base", base, "--merge-of", prHead)
	return err
}
