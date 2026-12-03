package sand

// Starting the agent is the point of pull: the files are useless until something on the box
// reads them, and making a human ssh in to type the same prompt every time is the part of
// the loop that gets skipped. So pull starts the agent as a unit in the checkout on the box,
// and streams its log back here while it runs.

import (
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// agentCommand is what the box runs, minus the prompt, which is appended as one argument:
// the harness's headless invocation from the one harness table, plus the model when the
// config names one. Empty model means whatever the harness defaults to, which is the right
// default for a tool that does not track anyone's model catalogue.
//
// `sand config set harness pi` / `sand config set model <id>` moves it; `pull --agent '<cmd>'`
// bypasses the table entirely for a one-off. Anything the agent prints that is not a
// stream-json event is passed through as is, so a non-Claude harness still reports.
//
// The session id is given in advance rather than read back from the output, so a run can be
// resumed by what run.md recorded whatever the harness printed.
func agentCommand(cfg Config, session string) ([]string, error) {
	h, err := findHarness(cfg.Harness)
	if err != nil {
		return nil, err
	}
	argv := append(append([]string(nil), h.run...), h.sessionFlag, session)
	if cfg.Model == "" {
		return argv, nil
	}
	if h.modelFlag == "" {
		return nil, fmt.Errorf("%s takes no model flag; clear it with `sand config set model \"\"`", h.Name)
	}
	return append(argv, h.modelFlag, cfg.Model), nil
}

// AgentRun is one agent invocation on the box.
type AgentRun struct {
	Host    string
	Dir     string   // working dir on the box: the repo checkout, not the pulled files
	Lock    string   // lockfile on the box, held for the whole run
	Command []string // agent argv, prompt appended
	Prompt  string
	Kind    string // what the run is for: review, ci, description, issue
	Session string // the session id the harness was given; empty for an --agent command
	Unit    string // the systemd unit, unique on the box
	RunDir  string // where run.md, log and end.md live on the box
	Ticket  string // the Jira key of the assignment the run works, empty for none
	Repo    string // owner/repo, for the Mac's records
	PR      int    // the PR a pull works, 0 for none
	Out     io.Writer
}

// Exit codes the remote line uses to say what went wrong, since ssh gives back only a status.
//
// Deliberately outside 64-78. These were sysexits values (66, 69, 75) picked for reading well,
// and flock uses that same range for its own failures: it exits 69, EX_UNAVAILABLE, when it
// cannot exec the command it was given. So a harness missing from the box's PATH came back as
// this tool's code for "no flock", and the operator was told the checkout could not be locked
// when the lock was fine and the agent binary was simply absent. 111 and up collides with
// nothing standard: not sysexits, not the shell's 126/127, not an agent's own 0/1/2.
const (
	exitLocked     = 111
	exitNoCheckout = 112
	exitNoFlock    = 113
	exitNoHarness  = 114
)

// exitFlockExec is flock's, not this tool's: EX_UNAVAILABLE, what it exits when execvp on the
// command fails. Named so the switch below can say what it means instead of printing 69.
const exitFlockExec = 69

// exitNoSystemd is run.sh's: no systemd user manager to start the unit in.
const exitNoSystemd = 115

// errStarted is an agent this command started and left running: not a failure, and not done.
var errStarted = errors.New("started")

// runScript is run.sh, sent on stdin with every call so the box has nothing installed.
//
//go:embed run.sh
var runScript string

// startAgent starts the agent on the box as a systemd --user unit and returns: no Mac command
// waits for an agent. The run board and sand watch follow it, and its end dispatches the next
// step on the box. The error it returns on success is errStarted, naming the unit and the log.
//
// Under flock, because two agents in one checkout is corruption, not a race to lose: they edit
// the same working tree, commit over each other and answer the same thread file twice. And it
// is easy to cause. `pull` is one command per PR, two PRs share a repo, and the operator who
// thinks a run has stalled re-runs it, which is exactly what every message in this tool tells
// them to do. The unit holds the lock for its whole life, so a run nobody watches still holds it.
func startAgent(r AgentRun) error {
	if err := startRun(r); err != nil {
		return err
	}
	if r.PR > 0 && slices.Contains([]string{"review", "ci", "pull"}, r.Kind) {
		if err := recordPull(r.Repo, r.PR, path.Base(r.RunDir)); err != nil {
			warn(fmt.Sprintf("%s#%d's agent started, but the Mac could not record it, so its replies wait "+
				"for `sand up`: %v", r.Repo, r.PR, err))
		}
	}
	return fmt.Errorf("%w as %s on %s (log: %s/log; to stop it: ssh %s systemctl --user stop %s)",
		errStarted, r.Unit, r.Host, r.RunDir, r.Host, r.Unit)
}

// startRun records the run and starts its unit, returning once systemd has it.
func startRun(r AgentRun) error {
	if len(r.Command) == 0 {
		return fmt.Errorf("no agent command: set the harness with `sand config set harness <name>`")
	}
	if r.Lock == "" || r.RunDir == "" || r.Unit == "" {
		return fmt.Errorf("no lockfile, run directory or unit named for the agent run") // caller bug
	}
	if err := writeRunFile(r); err != nil {
		return err
	}
	start := []string{"sh -s -- start", shellQuote(r.Unit), remoteQuote(r.Dir), remoteQuote(r.RunDir), remoteQuote(r.Lock),
		shellQuote(cmp.Or(r.Ticket, "-"))}
	for _, a := range append(append([]string(nil), r.Command...), r.Prompt) {
		start = append(start, shellQuote(a))
	}
	cmd := boxShell(r.Host, strings.Join(start, " "))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(runScript), r.Out, r.Out
	if err := cmd.Run(); err != nil {
		if exitCode(err) == 255 {
			return fmt.Errorf("lost the ssh connection to %s while starting the agent, so it may not be running; "+
				"ssh %s systemctl --user status %s says: %w", r.Host, r.Host, r.Unit, err)
		}
		return runError(r, err)
	}
	return nil
}

// runRecord is run.md's front matter: what was started, so a later reader can resume it.
type runRecord struct {
	Kind      string `yaml:"kind"`
	Command   string `yaml:"command"`
	Session   string `yaml:"session"`
	Unit      string `yaml:"unit"`
	Checkout  string `yaml:"checkout"`
	Ticket    string `yaml:"ticket,omitempty"`
	StartedAt string `yaml:"started_at"`
}

// writeRunFile puts run.md in the run's directory before the unit starts, so no run exists
// without its record.
func writeRunFile(r AgentRun) error {
	fm, err := yaml.Marshal(runRecord{
		Kind: r.Kind, Command: strings.Join(r.Command, " "), Session: r.Session, Unit: r.Unit,
		Checkout: r.Dir, Ticket: r.Ticket, StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "sand-run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "run.md"), []byte("---\n"+string(fm)+"---\n\n"+r.Prompt+"\n"), 0o644); err != nil {
		return err
	}
	return sendDir(r.Host, dir, r.RunDir)
}

// runError turns run.sh's exit status into what the operator can do about it.
func runError(r AgentRun, err error) error {
	if err == nil {
		return nil
	}
	switch exitCode(err) {
	case exitLocked:
		return fmt.Errorf("an agent is already working in %s:%s (lock %s); "+
			"let it finish, or re-run with --no-agent and talk to that one",
			r.Host, r.Dir, r.Lock)
	case exitNoCheckout:
		return fmt.Errorf("no checkout at %s:%s, so no agent was started", r.Host, r.Dir)
	case exitNoFlock:
		return fmt.Errorf("cannot lock %s:%s, so no agent was started", r.Host, r.Dir)
	case exitNoHarness:
		return fmt.Errorf("%s is not on PATH over ssh on %s, so no agent was started: "+
			"an ssh command gets none of an interactive shell's PATH, so put it in "+
			"~/.zshenv or ~/.profile there, or link it into ~/.local/bin, or point "+
			"`sand config set harness <name>` at one that is installed",
			r.Command[0], r.Host)
	case exitNoSystemd:
		return fmt.Errorf("%s has no systemd user manager to run the agent in (message above); "+
			"on the box: loginctl enable-linger $USER", r.Host)
	case exitFlockExec:
		// The pre-flight found it, so this is the binary itself: no execute bit, a bad
		// interpreter line, the wrong architecture. flock's own message is in the log.
		return fmt.Errorf("%s is on %s but could not be started (see %s/log)", r.Command[0], r.Host, r.RunDir)
	case 255:
		return fmt.Errorf("lost the ssh connection to %s; the agent keeps running as %s, log at %s/log: %w",
			r.Host, r.Unit, r.RunDir, err)
	}
	return fmt.Errorf("agent on %s: %w (log at %s/log)", r.Host, err, r.RunDir)
}

// exitCode is the remote command's status, or -1 when there is none: ssh itself failing, or
// the agent dying on a signal.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// agentLock is the lockfile for a checkout, next to the pulled threads because that directory
// exists on the box already and is the tool's own. Keyed by repo rather than by the checkout
// path: `--repo-dir` can point two runs of one repo at different trees, and treating those as
// one is over-locking, which costs a wait, where under-locking costs a corrupted tree.
func agentLock(remoteDir, repo string) string {
	return path.Join(remoteDir, "locks", segment(repo)+".lock")
}

func firstLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// agentPrompt is what the agent is told. Short on purpose: the skill on the box carries the
// rules, and repeating them here is how the two drift apart. It names the directory and the
// PR because those are the parts the skill cannot know.
//
// It names the review summaries separately because they are work with no thread file under
// them: a reviewer whose findings all fell outside the diff leaves threads at zero, and an
// agent told only about threads would open index.md, see none and stop with the review
// unread. The reply route differs too, so the prompt has to say which half is which.
func agentPrompt(t Target, prDir string, threads, reviews int) string {
	var work []string
	if threads > 0 {
		work = append(work, fmt.Sprintf("%d unresolved review thread(s)", threads))
	}
	if reviews > 0 {
		work = append(work, countOf(reviews, "new review summary", "new review summaries")+" in index.md")
	}
	if t.Conflicts {
		work = append(work, "a merge conflict with "+t.Base)
	}
	prompt := fmt.Sprintf(
		"Use the sand skill. %s for %s#%d (%q) are pulled to %s on this box; you are in the "+
			"repo checkout they are about. Fix the code here, prove bugs with a failing test "+
			"first, run make check and commit.",
		strings.Join(work, " and "), t.Slug(), t.Number, t.Title, prDir)
	if threads > 0 {
		prompt += " Work through every thread whose status is pending, and write your reply " +
			"under `## reply` and the fixing commit's short hash in `commit:` in that thread's file."
	}
	if reviews > 0 {
		prompt += " The review summaries are read-only: GitHub has no threaded reply for a review " +
			"body, so there is no file to write a reply into and nothing of yours goes back for " +
			"them. Say what you did about each one in your final report instead."
	}
	if t.Conflicts {
		prompt += fmt.Sprintf(" GitHub says the PR conflicts with %s: run `git fetch origin %s` and `git merge origin/%s`, "+
			"resolve every conflict so both sides' intent survives, never taking one side wholesale to clear the "+
			"markers, run the tests until they pass and commit the merge. Do not rebase, and force nothing. If a "+
			"conflict needs a decision only the operator can make, run `git merge --abort` and ask them with a help "+
			"request `to: operator`.", t.Base, t.Base, t.Base)
	}
	return prompt + " Do not run sand or gh, and do not push: the Mac signs and posts. Finish by " +
		"listing what you answered and what you left, with the reason."
}

func prPrompt(t Target, draftDir, remote, base string) string {
	context := "There is no linked issue; do not add a Fixes line."
	if t.Number > 0 {
		context = fmt.Sprintf("Read the linked issue at %s/issue.md and end the body with Fixes: #%d.", draftDir, t.Number)
	}
	return fmt.Sprintf(
		"Use the sand and voice skills. Draft the pull request for %s from branch %s in this checkout. "+
			"Confirm that branch is checked out and stop without writing a draft if it is not. For all "+
			"writing, use the voice skill's pr-description register: load ~/.claude/voice/rules.md and "+
			"~/.claude/voice/voice.md, then its matching corpus samples. If the skill or either file is "+
			"missing, stop without writing a draft. %s Inspect the complete branch diff and commit history "+
			"against %s/%s, then write a one-line title to %s/pr-title.txt and the body as proper GitHub "+
			"Markdown to %s/pr-description.md. Write only the title and body to those files, without the "+
			"voice skill's register label or sample-source report. Preserve useful code fences. Explain "+
			"what changed and include material risks. Do not edit code, commit, run sand or gh, or push.",
		t.Slug(), t.Branch, context, remote, base, draftDir, draftDir)
}

func issuePrompt(t Target, draftDir, brief string) string {
	return fmt.Sprintf(
		"Use the sand and voice skills. Draft a GitHub issue for %s from the request delimited below. "+
			"No fix needs to exist and the current branch is not part of the issue: consult existing "+
			"code and documentation only when it helps verify or clarify the request. Use the voice skill: load "+
			"~/.claude/voice/rules.md and ~/.claude/voice/voice.md, then matching corpus samples. "+
			"If the skill or either file is missing, stop without writing a draft. Create %s if needed, "+
			"then write one file, %s/issue.md. It must start with YAML front matter containing one "+
			"non-empty, single-line `title`, followed by the issue body as proper GitHub Markdown. "+
			"Write only the front matter and body, without the voice skill's register label or sample-source report. "+
			"Describe the problem, the desired outcome and material constraints; do not invent facts "+
			"or prescribe an implementation the request does not require. Preserve useful code fences. "+
			"Do not edit code, commit, run sand or gh, or push.\n\n<request>\n%s\n</request>",
		t.Slug(), draftDir, draftDir, brief)
}

// ciPrompt is agentPrompt for failing checks: the same shape, and short for the same reason.
// It says not to push because that is the one instruction an agent given a red build will
// otherwise act on, and the box has no key to push with.
func ciPrompt(t Target, ciDir string, failing int) string {
	return fmt.Sprintf(
		"Use the sand skill. %d failing CI check(s) for %s#%d (%q) are pulled to %s on this "+
			"box; you are in the repo checkout they are about. Work through every check whose "+
			"status is pending: read its log, reproduce the failure here, fix it, run make "+
			"check, commit, then write what you changed under `## notes` and the commit's short "+
			"hash in `commit:` in that check's file, and set `status: fixed`. Do not run sand or "+
			"gh, and do not push: the Mac signs and pushes, and CI runs again on what it pushed. "+
			"Finish by listing which checks you fixed and which you left, with the reason.",
		failing, t.Slug(), t.Number, t.Title, ciDir)
}

// checkoutDir is where the agent runs: the box keeps its checkouts in ~/projects/<repo>.
func checkoutDir(t Target) string { return path.Join("~/projects", segment(t.Repo)) }
