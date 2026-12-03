package sand

// An approval is the operator's yes to a ticket running to its draft PR: given when `sand new`
// assigns it, or from the run board's Up for a ticket assigned before approvals existed. It is
// recorded on the Mac, where no agent can write, and only approved tickets publish on their own.
// docs/adr/0004-one-approval-at-intake-then-draft-prs-on-their-own.md.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// statePath is a file of the Mac's own record, under $XDG_STATE_HOME or ~/.local/state:
// sand/<kind>/<owner>/<repo>/<name>. No agent on the box can write there.
func statePath(kind, repo, name string) (string, error) {
	owner, rest, ok := strings.Cut(repo, "/")
	if !ok || !repoRe.MatchString(repo) || !stateNameRe.MatchString(name) {
		return "", fmt.Errorf("%s %s is not a repo and a name", repo, name)
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "sand", kind, owner, rest, name), nil
}

// stateNameRe is a ticket key or a PR number: what names one record.
var stateNameRe = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9-]{0,63}\z`)

// approvalPath is the file that records an approval.
func approvalPath(repo, key string) (string, error) {
	if !ticketKeyRe.MatchString(key) {
		return "", fmt.Errorf("%q is not a ticket key", key)
	}
	return statePath("approved", repo, key)
}

// approve records the operator's approval of a ticket.
func approve(repo, key string) error {
	p, err := approvalPath(repo, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte("approved_at: "+time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// isApproved reports whether the operator approved the ticket on this Mac.
func isApproved(repo, key string) bool {
	p, err := approvalPath(repo, key)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// publishApproved opens the draft PR of every ticket in repo that the operator approved, that is
// live with a PR description and no PR yet, once checkAudit says its checks are answered. It
// only opens: a branch with an open PR is left to `sand up` by hand, which also posts replies.
// A publish that failed or was declined is not tried again until the operator presses Up.
func publishApproved(cfg Config, slug string, show func(title, msg string) error, log io.Writer) {
	owner, name, _ := strings.Cut(slug, "/")
	repo := Target{Owner: owner, Repo: name}
	all, err := boxAssignments(cfg, repo)
	if err != nil {
		fmt.Fprintf(log, "%s: %v\n", slug, err)
		return
	}
	dir, err := checkoutFor(cfg, slug)
	if err != nil {
		fmt.Fprintf(log, "%s: %v\n", slug, err)
		return
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range all {
			if !yield(k) {
				return
			}
		}
	})
	for _, key := range keys {
		a := all[key]
		if a.withdrawn || a.merged || !a.described || a.published != "" || !isApproved(slug, key) || !ticketsOwnBranch(cfg, slug, key, a.branch) {
			continue
		}
		if checkAudit(cfg, Target{Owner: owner, Repo: name, Ticket: key}) != nil {
			continue // not answered yet, or stuck; the run board shows which
		}
		var open []struct {
			HeadRefName string `json:"headRefName"`
		}
		if err := ghJSON(&open, "pr", "list", "-R", slug, "--head", a.branch, "--state", "open", "--json", "headRefName"); err != nil {
			fmt.Fprintf(log, "%s %s: asking GitHub for its PR: %v\n", slug, key, err)
			continue
		}
		if slices.ContainsFunc(open, func(p struct {
			HeadRefName string `json:"headRefName"`
		}) bool {
			return p.HeadRefName == a.branch
		}) {
			continue
		}
		td := repo.ticketPath(cfg.RemoteDir, key)
		// A PR the operator closed stays closed, and saying so on the box ends the asking.
		if err := checkPublishable(cfg, Target{Owner: owner, Repo: name, Ticket: key}, a.branch); errors.Is(err, errNothingToDo) {
			if err := writePublishRecord(cfg, td, "closed", "", err.Error()); err != nil {
				fmt.Fprintf(log, "%s %s: %v\n", slug, key, err)
			}
			continue
		}
		url, err := publishUp(dir, key)
		if err != nil {
			show(slug, fmt.Sprintf("%s: its draft PR did not open; the run board has why", key))
			if err := writePublishRecord(cfg, td, "failed", "", err.Error()); err != nil {
				fmt.Fprintf(log, "%s %s: %v\n", slug, key, err)
			}
			continue
		}
		show(slug, fmt.Sprintf("%s: draft PR opened %s", key, cmp.Or(url, "")))
		if err := writePublishRecord(cfg, td, "opened", url, ""); err != nil {
			fmt.Fprintf(log, "%s %s: %v\n", slug, key, err)
		}
	}
}

// sweep is all watch does on its own: merged tickets cleaned, waiting uploads taken, then each
// approved ticket that is ready published, each whose PR conflicts with its base merged, and
// each pull whose agent finished posted. It runs on connecting, after events and on a clock.
func sweep(cfg Config, st *sweepState, n *notices, log io.Writer) {
	sweepMerged(cfg, st.seen, n.show, log)
	takeUploads(cfg, st, log)
	for _, slug := range checkoutRepos(cfg) {
		publishApproved(cfg, slug, n.show, log)
		mergeConflicts(cfg, slug, n.show, log)
		postPulls(cfg, slug, n.show, log)
	}
}

// sweepState is what the sweep remembers between runs: the reports already shown, and when it
// last ran intake.
type sweepState struct {
	seen       map[string]bool
	lastIntake time.Time
}

// intakeGap is the least time between two intakes. Intake asks in a dialog, and any agent can
// make an upload wait, so it is rationed as the publish dialog is.
const intakeGap = 10 * time.Minute

// takeUploads runs intake when a repo this Mac checks out has an upload waiting, or one claimed
// by an intake that died. Intake asks the operator in a dialog before anything is assigned.
func takeUploads(cfg Config, st *sweepState, log io.Writer) {
	if !st.lastIntake.IsZero() && time.Since(st.lastIntake) < intakeGap {
		return
	}
	var test strings.Builder
	test.WriteString("false")
	for _, slug := range checkoutRepos(cfg) {
		d := remoteQuote(path.Join(cfg.RemoteDir, slug, "inbox"))
		test.WriteString(" || ls " + d + "/*.csv >/dev/null 2>&1 || ls " + d + "/*.csv.taking >/dev/null 2>&1")
	}
	waiting, err := boxHolds(cfg, test.String())
	if err != nil {
		fmt.Fprintf(log, "looking for uploads: %v\n", err)
		return
	}
	if waiting {
		st.lastIntake = time.Now()
		if err := runIntake(log); err != nil {
			fmt.Fprintf(log, "intake: %v\n", err)
		}
	}
}

// runIntake is `sand new --inbox --dialog` as its own process: intake reads its flags, and a
// failure in it is not watch's. Thirty minutes covers triage and a dialog left open.
var runIntake = func(log io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "new", "--inbox", "--dialog")
	cmd.Stdout, cmd.Stderr = log, log
	return cmd.Run()
}

// ticketsOwnBranch reports whether branch is key's, by its name or by the Mac's adoption of it:
// ticket.md says which branch a ticket works, and the box writes ticket.md, so an approval acts
// only on the branch the Mac knows is that ticket's.
func ticketsOwnBranch(cfg Config, repo, key, branch string) bool {
	k, ok := branchTicket(cfg, repo, branch)
	return ok && k == key && validBranch(branch)
}

// recordOpened notes on the Mac which PR it saw open for a ticket, so a withdrawal, which is box
// text, can close that PR and no other.
func recordOpened(repo, key string, pr int) error {
	p, err := statePath("opened", repo, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strconv.Itoa(pr)+"\n"), 0o600)
}

// openedPR is the PR this Mac recorded opening for a ticket, or 0.
func openedPR(repo, key string) int {
	p, err := statePath("opened", repo, key)
	if err != nil {
		return 0
	}
	b, _ := os.ReadFile(p)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}
