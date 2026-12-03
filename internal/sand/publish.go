package sand

// The run board's Up button is a request the box makes and the Mac answers: watch re-reads the
// ticket, the operator approves or declines in a macOS dialog, which no agent can reach, and
// `sand up` runs only on Approve. ADR 0003, decision 4.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// checkoutRepos is every owner/repo in the checkouts config: the repos this Mac works on.
func checkoutRepos(cfg Config) []string {
	var repos []string
	for entry := range strings.SplitSeq(cfg.Checkouts, ",") {
		if slug, _, ok := strings.Cut(strings.TrimSpace(entry), "="); ok && repoRe.MatchString(strings.TrimSpace(slug)) {
			repos = append(repos, strings.TrimSpace(slug))
		}
	}
	return repos
}

// checkoutFor is where repo is checked out on this Mac, from the checkouts config.
func checkoutFor(cfg Config, repo string) (string, error) {
	for entry := range strings.SplitSeq(cfg.Checkouts, ",") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		slug, dir, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || strings.TrimSpace(dir) == "" {
			return "", fmt.Errorf("checkouts entry %q is not owner/repo=path", entry)
		}
		if !strings.EqualFold(strings.TrimSpace(slug), repo) {
			continue
		}
		dir = strings.TrimSpace(dir)
		if rest, ok := strings.CutPrefix(dir, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, rest)
		}
		return dir, nil
	}
	return "", fmt.Errorf("no checkout of %s on this Mac is known: sand config set checkouts %s=<path>", repo, repo)
}

// publishAsks rations publish dialogs, since any agent can write the request: one per ticket in
// ten minutes, and six in any hour.
type publishAsks struct {
	mu sync.Mutex
	at map[string]time.Time
}

// due reports whether key may be asked about now, and counts it if so.
func (a *publishAsks) due(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	recent := 0
	for k, t := range a.at {
		if now.Sub(t) > time.Hour {
			delete(a.at, k)
		} else {
			recent++
		}
	}
	if last, ok := a.at[key]; (ok && now.Sub(last) < 10*time.Minute) || recent >= 6 {
		return false
	}
	if a.at == nil {
		a.at = map[string]time.Time{}
	}
	a.at[key] = now
	return true
}

// publishTicket answers the run board's Up. An approved ticket publishes on its own on the next
// sweep, which every event starts, so Up only sets aside a publish that failed or was declined,
// for the sweep to try again. A ticket assigned before approvals existed is asked about, by
// name: Approve records it, and the sweep does the rest. The dialog approves the ticket, never
// a title the box could change before the PR opens.
func publishTicket(cfg Config, e Event, show func(title, msg string) error, asks *publishAsks) error {
	td := path.Join(cfg.RemoteDir, e.Repo, "tickets", e.Ticket)
	q := remoteQuote(td)
	out, err := readBox(cfg, "td="+q+`; [ -f "$td/ticket.md" ] && [ ! -e "$td/withdrawn.md" ] && [ ! -e "$td/merged.md" ] && `+
		`{ echo live; printf 'published=%s\n' "$(sed -n '2,/^---$/s/^outcome: //p' "$td/publish.md" 2>/dev/null)"; `+
		`printf 'summary=%s\n' "$(sed -n '2,/^---$/s/^summary: //p' "$td/ticket.md" | head -c 300)"; }; true`)
	if err != nil {
		return fmt.Errorf("reading ticket %s: %w", e.Ticket, err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 || lines[0] != "live" {
		return nil
	}
	published := strings.TrimPrefix(lines[1], "published=")
	summary := plainLine(strings.Trim(strings.TrimPrefix(lines[2], "summary="), `"`))
	if isApproved(e.Repo, e.Ticket) {
		// Any outcome is set aside, a forged one included, so box text cannot pin a ticket past Up.
		// The sweep then asks GitHub, which is where an open PR is known.
		if boxWordRe.MatchString(published) {
			return boxShell(cfg.Host, "mv "+q+"/publish.md "+q+"/publish."+published+"-"+time.Now().UTC().Format("20060102-150405")+".md").Run()
		}
		return nil
	}
	if !asks.due(e.Repo + " " + e.Ticket) {
		return nil
	}
	if _, err := checkoutFor(cfg, e.Repo); err != nil {
		return show(e.Repo, fmt.Sprintf("%s: the run board asked for its PR, and %v", e.Ticket, err))
	}
	// The summary is the box's word for what the ticket is, shown plain: better than a bare key,
	// which is easy to approve out of habit.
	ok, err := askOperator(fmt.Sprintf("Approve %s in %s, %q? Its draft PR opens on its own once its checks are answered.", e.Ticket, e.Repo, summary))
	if err != nil {
		return err
	}
	if !ok {
		return writePublishRecord(cfg, td, "declined", "", "")
	}
	return approve(e.Repo, e.Ticket)
}

// plainLine is the first line of box text, printable characters only and short enough for a
// dialog, so a title cannot dress itself up as more of the dialog.
func plainLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	return strings.TrimSpace(s)
}

// writePublishRecord puts publish.md beside the ticket, through a rename.
func writePublishRecord(cfg Config, td, outcome, url, why string) error {
	body := fmt.Sprintf("---\noutcome: %s\n", outcome)
	if url != "" {
		body += "pr: " + url + "\n"
	}
	body += "at: " + time.Now().UTC().Format(time.RFC3339) + "\n---\n"
	if why != "" {
		body += "\n" + why + "\n"
	}
	q := remoteQuote(td)
	if out, err := writeBox(cfg, "mkdir -p "+q+" && cat > "+q+"/.publish.md.tmp && mv "+q+"/.publish.md.tmp "+q+"/publish.md", body); err != nil {
		return fmt.Errorf("writing publish.md: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// askOperator asks the operator a yes or no in a macOS dialog, defaulting to Decline, and gives up
// as a decline after ten minutes. The words go in as an argument, never inside the script.
var askOperator = func(msg string) (bool, error) {
	out, err := operatorDialog(msg, "")
	return err == nil && out == "Approve", err
}

// askOperatorAnswer is askOperator with a one-line text field under the words, returning what was
// typed there and whether the operator approved.
var askOperatorAnswer = func(msg string) (string, bool, error) {
	out, err := operatorDialog(msg, `default answer ""`)
	button, typed, _ := strings.Cut(out, "\n")
	return strings.TrimSpace(typed), err == nil && button == "Approve", err
}

// operatorDialog shows the Decline and Approve dialog, with extra display dialog parameters, and
// returns the button pressed, then a newline and the text typed when there is a field. Cancel and
// the ten-minute give-up both read as Decline.
func operatorDialog(msg, extra string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("the dialog is macOS's, and this is %s", runtime.GOOS)
	}
	var stderr bytes.Buffer
	cmd := exec.Command("osascript", "-e", "on run argv", "-e",
		`set r to display dialog (item 1 of argv) `+extra+` with title "sand" buttons {"Decline", "Approve"} default button "Decline" cancel button "Decline" giving up after 600`,
		"-e", `if gave up of r then return "Decline"`, "-e", "try", "-e", `return (button returned of r) & linefeed & (text returned of r)`,
		"-e", "end try", "-e", "return button returned of r", "-e", "end run", msg)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") { // the cancel button: Decline
			return "Decline", nil
		}
		return "", fmt.Errorf("the dialog: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// publishUp runs this sand's up for one ticket in its checkout and returns the PR it opened.
// --yes because the operator approved this ticket by name, at intake or from Up.
var publishUp = func(dir, key string) (string, error) {
	out, err := runSand(dir, "up", "--ticket", key, "--yes", "--open-only")
	if err != nil {
		return "", err
	}
	urls := prURLRe.FindAllString(out, -1)
	if len(urls) == 0 {
		return "", fmt.Errorf("up finished without naming the PR it opened")
	}
	return "https://" + urls[len(urls)-1], nil
}

// runSand runs this sand in a Mac checkout and returns what it printed. A failure carries the
// last lines, which is where sand says why. Twenty minutes covers signing and a slow push.
func runSand(dir string, args ...string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return string(out), fmt.Errorf("%w\n%s", err, strings.Join(lines[max(0, len(lines)-8):], "\n"))
	}
	return string(out), nil
}

// closeWithdrawn answers a withdrawal on the run board: once the box shows withdrawn.md, the PR
// this Mac recorded opening for the ticket is closed, with a comment saying why, and publish.md
// records it. withdrawn.md and the event are box text, so they close nothing else: no PR in a
// repo the Mac does not check out, no PR it did not open, no branch that is not the ticket's.
func closeWithdrawn(cfg Config, e Event, show func(title, msg string) error, asks *publishAsks) error {
	mine := openedPR(e.Repo, e.Ticket)
	if mine == 0 || !slices.Contains(checkoutRepos(cfg), e.Repo) {
		return nil
	}
	td := path.Join(cfg.RemoteDir, e.Repo, "tickets", e.Ticket)
	out, err := readBox(cfg, "td="+remoteQuote(td)+`; [ -e "$td/withdrawn.md" ] && sed -n '2,/^---$/s/^branch: //p' "$td/ticket.md"; true`)
	if err != nil {
		return fmt.Errorf("reading ticket %s: %w", e.Ticket, err)
	}
	branch := strings.TrimSpace(out)
	if key, ok := branchTicket(cfg, e.Repo, branch); !ok || key != e.Ticket || !validBranch(branch) {
		return nil // not withdrawn, or not a branch that is this ticket's
	}
	var open []struct {
		Number      int    `json:"number"`
		URL         string `json:"url"`
		HeadRefName string `json:"headRefName"`
	}
	if err := ghJSON(&open, "pr", "list", "-R", e.Repo, "--head", branch, "--state", "open", "--json", "number,url,headRefName"); err != nil {
		return fmt.Errorf("asking GitHub for %s's PR: %w", branch, err)
	}
	for _, pr := range open {
		if pr.HeadRefName != branch || pr.Number != mine {
			continue
		}
		// Closing a PR is an action on GitHub, and withdrawn.md and the event are box text, so it
		// is the operator's, in a dialog, rationed as the others are.
		if !asks.due("close " + e.Repo + " " + e.Ticket) {
			return nil
		}
		ok, err := askOperator(fmt.Sprintf("The run board reports %s in %s withdrawn. Close #%d? Decline if you did not withdraw it.", e.Ticket, e.Repo, pr.Number))
		if err != nil || !ok {
			return err
		}
		if _, err := gh("pr", "close", strconv.Itoa(pr.Number), "-R", e.Repo, "--comment", "Withdrawn on the run board."); err != nil {
			return fmt.Errorf("closing #%d: %w", pr.Number, err)
		}
		show(e.Repo, fmt.Sprintf("%s: withdrawn, so #%d is closed", e.Ticket, pr.Number))
		if err := writePublishRecord(cfg, td, "closed", pr.URL, "withdrawn"); err != nil {
			return err
		}
	}
	return nil
}
