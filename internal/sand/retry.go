package sand

// Retry is the operator asking for a failed step to run again, from the run board, as retry.md
// in a ticket's or a help request's directory. The dispatcher works out what to redo, so the
// reset lives in one place. docs/specs/tickets.md, RetryRequest, has the table this follows.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// retryDone answers a retry.md: it becomes retried-<ts>.md saying what was redone, through a
// write and a remove so the request is never lost half done.
func retryDone(dir, outcome, run string) error {
	now := time.Now().UTC()
	body := "---\noutcome: " + outcome + "\n"
	if run != "" {
		body += "run: " + run + "\n"
	}
	body += "retried_at: " + now.Format(time.RFC3339) + "\n---\n"
	if err := writeAtomic(filepath.Join(dir, "retried-"+now.Format("20060102-150405")+".md"), body); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, "retry.md"))
}

// setAside renames a marker to <stem>.failed-<run>.md, so the steps that follow it run again and
// the record of what failed stays beside it.
func setAside(dir, name, run string) error {
	if !runIDRe.MatchString(run) {
		run = time.Now().UTC().Format("20060102-150405")
	}
	stem := strings.TrimSuffix(name, ".md")
	err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, stem+".failed-"+run+".md"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// failedStep is the first step of a ticket that failed, as Retry and nahid both see it.
type failedStep struct {
	kind  string      // "stuck", "check", "answer" or "work"
	check branchCheck // the check, for "check" and "answer"
	run   string      // the run that failed; for "stuck", when dispatch-error.md was written
}

// what says the failure in a few words, for a prompt or a record. The run id comes from a marker
// the box wrote, so one off its shape is not repeated.
func (f failedStep) what() string {
	if !runIDRe.MatchString(f.run) && f.kind != "stuck" {
		f.run = "unknown"
	}
	switch f.kind {
	case "stuck":
		return "the dispatcher is stuck on its next step (dispatch-error.md)"
	case "check":
		return "its " + f.check.label + " failed (run " + f.run + ")"
	case "answer":
		return "its agent's answer to the " + f.check.label + " did not finish (run " + f.run + ")"
	}
	return "its work run " + f.run + " ended without a PR description"
}

// ticketFailure finds a ticket's first failed step: a stuck dispatch, a check that failed, a
// check's answer that did not finish, or work that ended failed or lost with no PR description.
func ticketFailure(base string, repo Target, dir string) (failedStep, bool) {
	if exists(filepath.Join(dir, "dispatch-error.md")) {
		return failedStep{kind: "stuck", run: frontMatterValue(readFile(filepath.Join(dir, "dispatch-error.md")), "at")}, true
	}
	// The checks start only once the work wrote its PR description.
	if !exists(filepath.Join(dir, "pr-description.md")) {
		run, _ := latestWorkRun(base, repo, filepath.Base(dir))
		switch frontMatterValue(readFile(filepath.Join(base, repo.Owner, repo.Repo, "runs", run, "end.md")), "outcome") {
		case "failed", "lost":
			return failedStep{kind: "work", run: run}, true
		}
		return failedStep{}, false
	}
	for _, c := range branchChecks {
		switch answered(base, repo, dir, c) {
		case checkAnswered:
			continue
		case checkStuck:
			if frontMatterValue(readFile(filepath.Join(dir, c.name+".md")), "outcome") == "failed" {
				return failedStep{kind: "check", check: c, run: frontMatterValue(readFile(filepath.Join(dir, c.name+"-run.md")), "run")}, true
			}
			return failedStep{kind: "answer", check: c, run: frontMatterValue(readFile(filepath.Join(dir, c.name+"-resumed.md")), "run")}, true
		}
		break // not done yet, so nothing after it has run
	}
	return failedStep{}, false
}

// stepRetry takes a ticket's retry.md, redoing its first failed step. The step itself runs in
// the same dispatch, after this.
func stepRetry(base string, repo Target, dir string, out io.Writer) error {
	if !exists(filepath.Join(dir, "retry.md")) {
		return nil
	}
	if exists(filepath.Join(dir, "withdrawn.md")) {
		return retryDone(dir, "withdrawn: reinstate it to carry on", "")
	}
	f, ok := ticketFailure(base, repo, dir)
	if !ok {
		return retryDone(dir, "nothing to retry", "")
	}
	switch f.kind {
	case "stuck":
		if err := setAside(dir, "dispatch-error.md", ""); err != nil {
			return err
		}
		return retryDone(dir, "the step dispatch was stuck on runs again", "")
	case "check":
		if err := setAside(dir, f.check.name+".md", f.run); err != nil {
			return err
		}
		if err := setAside(dir, f.check.name+"-run.md", f.run); err != nil {
			return err
		}
		return retryDone(dir, "the "+f.check.label+" runs again", "")
	case "answer":
		if err := setAside(dir, f.check.name+"-resumed.md", f.run); err != nil {
			return err
		}
		return retryDone(dir, "the agent answers the "+f.check.label+" again", "")
	}
	return retryWork(base, repo, dir, out)
}

// retryWork resumes the agent's session when its newest work or resume run ended failed or lost.
// A locked tree leaves retry.md for the dispatch that run's end starts.
func retryWork(base string, repo Target, dir string, out io.Writer) error {
	key := filepath.Base(dir)
	run, session := latestWorkRun(base, repo, key)
	outcome := frontMatterValue(readFile(filepath.Join(base, repo.Owner, repo.Repo, "runs", run, "end.md")), "outcome")
	ticket := readFile(filepath.Join(dir, "ticket.md"))
	worktree := frontMatterValue(ticket, "worktree")
	if (outcome != "failed" && outcome != "lost") || session == "" || worktree == "" {
		return retryDone(dir, "nothing to retry", "")
	}
	id := runID()
	r := AgentRun{
		Dir: worktree, Lock: dispatchCheckout(worktree).lock(base, repo.Repo),
		Command: resumeArgs(ticket, session),
		Prompt:  fmt.Sprintf("Your last run on ticket %s ended %s. Carry on with the ticket from where it stopped.", key, outcome),
		Kind:    "resume", Session: session, Ticket: key,
		Unit: "sand-" + segment(repo.Repo) + "-" + id, RunDir: filepath.Join(base, repo.Owner, repo.Repo, "runs", id), Out: out,
	}
	if err := startRun(r); err != nil {
		if strings.Contains(err.Error(), "already working") {
			return nil
		}
		return err
	}
	fmt.Fprintf(out, "resumed %s's work on %s after it ended %s, as %s\n", frontMatterValue(ticket, "agent"), key, outcome, r.Unit)
	return retryDone(dir, "the work resumes", id)
}

// stepHelpRetry takes a help request's retry.md: a stuck dispatch, or the requester's resume
// that did not finish, runs again.
func stepHelpRetry(base string, repo Target, dir string) error {
	if !exists(filepath.Join(dir, "retry.md")) {
		return nil
	}
	if exists(filepath.Join(dir, "dispatch-error.md")) {
		if err := setAside(dir, "dispatch-error.md", ""); err != nil {
			return err
		}
		return retryDone(dir, "the step dispatch was stuck on runs again", "")
	}
	run := frontMatterValue(readFile(filepath.Join(dir, "resumed.md")), "run")
	if runIDRe.MatchString(run) {
		switch frontMatterValue(readFile(filepath.Join(base, repo.Owner, repo.Repo, "runs", run, "end.md")), "outcome") {
		case "failed", "lost":
			if err := setAside(dir, "resumed.md", run); err != nil {
				return err
			}
			return retryDone(dir, "the requester resumes with the answer again", "")
		}
	}
	return retryDone(dir, "nothing to retry", "")
}
