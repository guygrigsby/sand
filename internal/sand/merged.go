package sand

// A merged PR's worktree and branch are cleaned off the box from the Mac, because the box cannot
// see a merge: it has no gh, and a squash leaves no trace in its git. ADR 0003, decision 6.

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var oidRe = regexp.MustCompile(`\A[0-9a-f]{40}\z`)

// mergedPR is the part of a merged PR that decides whether the box holds anything it lacks.
type mergedPR struct {
	Number      int    `json:"number"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	MergedAt    string `json:"mergedAt"`
}

// Exits of the removal line that are answers, not failures.
const (
	exitHeadMoved  = 3
	exitTreeDirty  = 4
	exitNoWorktree = 5
)

// cleanMerged removes the worktree and branch of every live assignment whose PR merged with the
// box's branch head as its head, and records merged.md, which frees the agent. Anything the box
// has that GitHub does not, uncommitted changes or commits after the PR's head, keeps it all,
// and comes back as a report. A tree an agent is working in is left for the next check.
func cleanMerged(cfg Config, repo Target, repoDir string) ([]string, error) {
	all, err := boxAssignments(cfg, repo)
	if err != nil {
		return nil, err
	}
	var reports []string
	for key, a := range all {
		if a.withdrawn || a.merged || !validBranch(a.branch) {
			continue
		}
		var prs []mergedPR
		if err := ghJSON(&prs, "pr", "list", "-R", repo.Slug(), "--head", a.branch, "--state", "merged",
			"--json", "number,headRefName,headRefOid,mergedAt"); err != nil {
			reports = append(reports, fmt.Sprintf("%s: asking GitHub for its merged PR: %v", key, err))
			continue
		}
		pr, ok := mergedPRFor(prs, a.branch)
		if !ok {
			continue
		}
		co, err := boxWorktree(cfg.Host, repoDir, a.branch)
		if err != nil {
			return reports, err
		}
		if !co.linked {
			reports = append(reports, fmt.Sprintf("%s: #%d merged, but %s is in no worktree of its own on %s; left as it is",
				key, pr.Number, a.branch, cfg.Host))
			continue
		}
		reports = append(reports, removeMerged(cfg, repo, repoDir, co, key, a.branch, pr)...)
	}
	return reports, nil
}

// sweepMerged runs cleanMerged for every repo in the checkouts config, each in its box checkout
// at ~/projects/<repo>, and shows each report the first time it is made.
func sweepMerged(cfg Config, seen map[string]bool, show func(title, msg string) error, log io.Writer) {
	// Only the repos this Mac checks out: any agent can make a tickets directory, and each of its
	// tickets costs a gh call on the operator's account.
	for _, slug := range checkoutRepos(cfg) {
		owner, name, _ := strings.Cut(slug, "/")
		repo := Target{Owner: owner, Repo: name}
		reports, err := cleanMerged(cfg, repo, checkoutDir(repo))
		if err != nil {
			fmt.Fprintf(log, "%s: %v\n", slug, err)
		}
		if len(seen) > 1000 {
			clear(seen) // report strings carry box names; repeats after this are the price
		}
		for _, r := range reports {
			if !seen[r] {
				seen[r] = true
				show(slug, r)
			}
		}
	}
}

// mergedPRFor is the merged PR whose head is branch, with fields of the shape GitHub gives.
func mergedPRFor(prs []mergedPR, branch string) (mergedPR, bool) {
	for _, pr := range prs {
		at, err := time.Parse(time.RFC3339, pr.MergedAt)
		if pr.HeadRefName == branch && oidRe.MatchString(pr.HeadRefOid) && pr.Number > 0 && err == nil {
			pr.MergedAt = at.UTC().Format(time.RFC3339)
			return pr, true
		}
	}
	return mergedPR{}, false
}

// removeMerged is the one box line that checks and removes, under the worktree's lock so no agent
// is in it: the branch head is the PR's, git removes the tree only if it is clean, then the
// branch, then merged.md through a rename. It returns what the operator should hear.
func removeMerged(cfg Config, repo Target, repoDir string, co boxCheckout, key, branch string, pr mergedPR) []string {
	script := `wt=$1 b=$2 oid=$3 td=$4; ` +
		`[ "$(git rev-parse --verify -q "refs/heads/$b")" = "$oid" ] || exit 3; ` +
		// The tree is checked here, under the lock, not trusted from the listing made before it.
		`[ -d "$wt" ] && [ "$(git worktree list --porcelain | awk -v b="branch refs/heads/$b" '/^worktree /{w=substr($0,10)} $0==b{print w}')" = "$wt" ] || exit 5; ` +
		`git worktree remove "$wt" >/dev/null 2>&1 || exit 4; ` +
		`git branch -D "$b" >/dev/null && mkdir -p "$td" && ` +
		`printf -- '---\npr: %s\nhead: %s\nmerged_at: %s\n---\n' "$5" "$oid" "$6" >"$td/.merged.md.tmp" && ` +
		`mv "$td/.merged.md.tmp" "$td/merged.md"`
	lock := co.lock(cfg.RemoteDir, repo.Repo)
	line := "cd -- " + remoteQuote(repoDir) + " && mkdir -p " + remoteQuote(lock[:strings.LastIndex(lock, "/")]) +
		" && exec flock -n -E " + strconv.Itoa(exitLocked) + " " + remoteQuote(lock) + " sh -c " + shellQuote(script) + " sh " +
		strings.Join([]string{shellQuote(co.dir), shellQuote(branch), shellQuote(pr.HeadRefOid),
			remoteQuote(repo.ticketPath(cfg.RemoteDir, key)), strconv.Itoa(pr.Number), shellQuote(pr.MergedAt)}, " ")
	out, err := boxShell(cfg.Host, line).CombinedOutput()
	switch exitCode(err) {
	case 0:
		return nil
	case exitLocked:
		return nil // an agent is in it; the next check tries again
	case exitHeadMoved:
		return []string{fmt.Sprintf("%s: #%d merged, but %s on %s has commits after the PR's head; left as it is", key, pr.Number, branch, cfg.Host)}
	case exitTreeDirty:
		return []string{fmt.Sprintf("%s: #%d merged, but %s:%s has changes of its own; left as it is", key, pr.Number, cfg.Host, co.dir)}
	case exitNoWorktree:
		return []string{fmt.Sprintf("%s: #%d merged, but %s is no longer at %s, where git recorded it; left as it is", key, pr.Number, branch, co.dir)}
	}
	return []string{fmt.Sprintf("%s: removing #%d's worktree on %s: %v (%s)", key, pr.Number, cfg.Host, err, strings.TrimSpace(string(out)))}
}
