package sand

// nahid is the box's fixer, named for the healers of Daevabad: an agent outside the roster's
// tiers, on Fable, that unblocks other agents. Dispatch starts it once for each failed step of a
// ticket, and any agent can ask it for help as it asks any agent. Unlike a helper it can change
// things, within rules that start strict: it retries what failed for a transient reason, fixes
// the box's environment, and answers what does not need the operator. Anything that does goes
// to the operator. docs/adr/0007-nahid-unblocks-agents-on-the-box.md.

import (
	"cmp"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	fixerName  = "nahid"
	fixerModel = "claude-fable-5-1"
	// maxFixes is how many times nahid comes to one ticket: a step that fails again after that is
	// the operator's, so a box that keeps breaking is not a loop of runs.
	maxFixes = 2
)

// fixerArgs is nahid's harness line: Fable, a session of its own, and every tool.
func fixerArgs(session string) []string {
	return append(append([]string(nil), dispatchHarness...), "--model", fixerModel, "--session-id", session,
		"--permission-mode", "bypassPermissions")
}

// fixPrompt is what nahid is asked to do, and the rules it works under.
func fixPrompt(key, ticketDir, worktree, situation string) string {
	return fmt.Sprintf("Use the sand skill. You are %s, the box's fixer. Ticket %s, in %s with its files in %s: %s\n\n"+
		"Find out why, from the run logs under the repo's runs/ directory and the ticket's files. Then, strictly:\n"+
		"- If it failed for a reason that is gone or that you can fix on this box (a tool missing from PATH, a "+
		"worktree left mid-merge, a network blip, a file in the wrong place), fix that, then write retry.md in the "+
		"ticket's directory as the skill says, and the dispatcher redoes the step.\n"+
		"- If it is a bug in sand itself, change nothing: say what and where in fix.md, so the operator fixes sand.\n"+
		"- If it needs a decision about the ticket (scope, design, a trade-off, what the ticket means), ask the "+
		"operator with a help request `to: operator`.\n"+
		"Never edit the ticket's code, its branch or its commits; never write or move the check markers "+
		"(audit*, peer-review*), merge-run.md, publish.md, withdrawn.md or anything in another ticket's directory; "+
		"never run sand, gh or git push. End by writing fix.md in the ticket's directory: what failed, why, and "+
		"what you did, in a few lines.",
		fixerName, key, worktree, ticketDir, situation)
}

// stepFix brings nahid to a ticket whose step failed, once for that failure and at most
// maxFixes times a ticket. fix-run.md records the run, the failure it was for, and the count.
// A retry the operator already asked for comes first.
func stepFix(base string, repo Target, dir string, out io.Writer) error {
	if exists(filepath.Join(dir, "withdrawn.md")) || exists(filepath.Join(dir, "merged.md")) || exists(filepath.Join(dir, "retry.md")) {
		return nil
	}
	f, ok := ticketFailure(base, repo, dir)
	if !ok {
		return nil
	}
	rec := readFile(filepath.Join(dir, "fix-run.md"))
	failure := f.kind + " " + cmp.Or(f.run, "-")
	fixes, _ := strconv.Atoi(frontMatterValue(rec, "fixes"))
	if frontMatterValue(rec, "for") == failure || fixes >= maxFixes {
		return nil
	}
	key := filepath.Base(dir)
	ticket := readFile(filepath.Join(dir, "ticket.md"))
	worktree := frontMatterValue(ticket, "worktree")
	if worktree == "" {
		return nil
	}
	id, session := runID(), newSessionID()
	run := AgentRun{
		Dir: worktree, Lock: dispatchCheckout(worktree).lock(base, repo.Repo),
		Command: fixerArgs(session), Prompt: fixPrompt(key, dir, worktree, f.what()),
		Kind: "fix", Session: session, Ticket: key,
		Unit: "sand-" + segment(repo.Repo) + "-" + id, RunDir: filepath.Join(base, repo.Owner, repo.Repo, "runs", id), Out: out,
	}
	if err := startRun(run); err != nil {
		if strings.Contains(err.Error(), "already working") {
			return nil // someone is in the tree; that run's end dispatches again
		}
		return err
	}
	fmt.Fprintf(out, "%s is looking at %s: %s, as %s\n", fixerName, key, f.what(), run.Unit)
	return writeAtomic(filepath.Join(dir, "fix-run.md"), fmt.Sprintf("---\nrun: %s\nfor: %s\nfixes: %d\nstarted_at: %s\n---\n",
		id, failure, fixes+1, time.Now().UTC().Format(time.RFC3339)))
}
