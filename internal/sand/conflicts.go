package sand

// A ticket's open PR that conflicts with its base is merged on the box, by an agent in the
// ticket's worktree, and the branch is then signed and pushed from the Mac: the box merges, the
// Mac signs, as the ring has it. Only GitHub can say a PR conflicts, so the Mac's sweep asks.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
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
		if a.withdrawn || a.merged || !isApproved(slug, key) || !validBranch(a.branch) {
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

// mergeStep is one conflicting PR's next step, and what to tell the operator, if anything.
func mergeStep(cfg Config, repo Target, key, branch string, pr openPR) string {
	co, err := boxWorktree(cfg.Host, checkoutDir(repo), branch)
	if err != nil || !co.linked {
		return ""
	}
	td := repo.ticketPath(cfg.RemoteDir, key)
	runs := path.Join(cfg.RemoteDir, segment(repo.Owner), segment(repo.Repo), "runs")
	out, err := readBox(cfg, "td="+remoteQuote(td)+" runs="+remoteQuote(runs)+" wt="+remoteQuote(co.dir)+
		" b="+shellQuote(branch)+" base="+shellQuote(pr.BaseRefName)+"; "+
		`fm() { sed -n "2,/^---$/s/^$1: //p" "$2" 2>/dev/null; }; r=$(fm run "$td/merge-run.md"); h=$(fm head "$td/merge-run.md"); `+
		`o=; [ -n "$r" ] && o=$(fm outcome "$runs/$r/end.md"); `+
		`git -C "$wt" fetch -q origin "$base" >/dev/null 2>&1; m=0; `+
		`git -C "$wt" merge-base --is-ancestor "origin/$base" "refs/heads/$b" 2>/dev/null && m=1; `+
		`printf '%s\t%s\t%s\t%s\n' "$r" "$h" "$o" "$m"`)
	if err != nil {
		return ""
	}
	f := strings.Split(strings.TrimRight(out, "\n"), "\t")
	if len(f) != 4 {
		return ""
	}
	run, head, outcome, merged := f[0], f[1], f[2], f[3] == "1"
	switch {
	case head != pr.HeadRefOid || !runIDRe.MatchString(run):
		return startMerge(cfg, repo, key, co, pr)
	case outcome == "":
		return "" // the merge is running; its end starts a sweep
	case outcome == "finished" && merged:
		dir, err := checkoutFor(cfg, repo.Slug())
		if err != nil {
			return fmt.Sprintf("%s: merged %s on the box, and %v", key, pr.BaseRefName, err)
		}
		if err := signAndPush(dir, branch, pr.BaseRefName); err != nil {
			return fmt.Sprintf("%s: merged %s on the box, but signing and pushing failed: %v", key, pr.BaseRefName, err)
		}
		return fmt.Sprintf("%s: merged %s and pushed", key, pr.BaseRefName)
	}
	// Reported once a run: the next PR head, after someone fixes it, gets a merge of its own.
	if first, _ := boxHolds(cfg, "[ ! -e "+remoteQuote(td+"/merge-run.reported")+" ] && touch "+remoteQuote(td+"/merge-run.reported")); !first {
		return ""
	}
	return fmt.Sprintf("%s: its PR conflicts with %s, and the merge agent's run %s ended %s without merging it; "+
		"its log says why", key, pr.BaseRefName, run, cmp.Or(outcome, "unknown"))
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
	td := repo.ticketPath(cfg.RemoteDir, key)
	q := remoteQuote(td)
	cmd := boxShell(cfg.Host, "rm -f "+q+"/merge-run.reported && cat > "+q+"/.merge-run.md.tmp && mv "+q+"/.merge-run.md.tmp "+q+"/merge-run.md")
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
		"the operator can make, run `git merge --abort` and ask them with a help request `to: operator`. "+
		goFixPass, key, base, dir, base, base)
}

// signAndPush signs the commits a box branch adds and pushes it, in the repo's Mac checkout: the
// sign step of up without the replies. --yes because the ticket was approved.
var signAndPush = func(dir, branch, base string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "sign", branch, "--yes", "--push", "--base", base)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("%w\n%s", err, strings.Join(lines[max(0, len(lines)-8):], "\n"))
	}
	return nil
}
