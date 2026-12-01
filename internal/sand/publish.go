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

// publishTicket answers a publish.requested: the ticket must be live and finished on the box,
// the operator approves it on the Mac, and then up runs for it. publish.md on the box says how
// it ended, for the run board.
func publishTicket(cfg Config, e Event, show func(title, msg string) error, asks *publishAsks) error {
	td := path.Join(cfg.RemoteDir, e.Repo, "tickets", e.Ticket)
	q := remoteQuote(td)
	out, err := readBox(cfg, "td="+q+`; [ -f "$td/ticket.md" ] && [ ! -e "$td/withdrawn.md" ] && [ ! -e "$td/merged.md" ] && `+
		`[ -f "$td/pr-description.md" ] && { echo ready; head -c 200 "$td/pr-title.txt" 2>/dev/null; }; true`)
	if err != nil {
		return fmt.Errorf("reading ticket %s: %w", e.Ticket, err)
	}
	ready, title, _ := strings.Cut(out, "\n")
	if ready != "ready" || !asks.due(e.Repo+" "+e.Ticket) {
		return nil
	}
	dir, err := checkoutFor(cfg, e.Repo)
	if err != nil {
		return show(e.Repo, fmt.Sprintf("%s: the run board asked for its PR, and %v", e.Ticket, err))
	}
	ok, err := approvePublish(e.Repo, e.Ticket, plainLine(title))
	if err != nil {
		return err
	}
	if !ok {
		return writePublishRecord(cfg, td, "declined", "", "")
	}
	url, err := publishUp(dir, e.Ticket)
	if err != nil {
		show(e.Repo, fmt.Sprintf("%s: sand up failed; the run board has why", e.Ticket))
		return writePublishRecord(cfg, td, "failed", "", err.Error())
	}
	show(e.Repo, fmt.Sprintf("%s: up done %s", e.Ticket, url))
	return writePublishRecord(cfg, td, "opened", url, "")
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
	cmd := boxShell(cfg.Host, "mkdir -p "+q+" && cat > "+q+"/.publish.md.tmp && mv "+q+"/.publish.md.tmp "+q+"/publish.md")
	cmd.Stdin = strings.NewReader(body)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("writing publish.md: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// approvePublish asks the operator in a macOS dialog, defaulting to Decline, and gives up as a
// decline after ten minutes. The box's words go in as an argument, never inside the script.
var approvePublish = func(repo, key, title string) (bool, error) {
	if runtime.GOOS != "darwin" {
		return false, fmt.Errorf("the publish dialog is macOS's; run sand up --ticket %s by hand", key)
	}
	msg := fmt.Sprintf("Sign, push and open the draft PR for %s in %s?\n\n%s", key, repo, title)
	var stderr bytes.Buffer
	cmd := exec.Command("osascript", "-e", "on run argv", "-e",
		`set r to display dialog (item 1 of argv) with title "sand" buttons {"Decline", "Approve"} default button "Decline" cancel button "Decline" giving up after 600`,
		"-e", `if gave up of r then return "Decline"`, "-e", "return button returned of r", "-e", "end run", msg)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") { // the cancel button: Decline
			return false, nil
		}
		return false, fmt.Errorf("the publish dialog: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)) == "Approve", nil
}

// publishUp runs this sand's up for one ticket in its checkout. --yes because the operator just
// approved this ticket by name.
var publishUp = func(dir, key string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "up", "--ticket", key, "--yes")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return "", fmt.Errorf("%w\n%s", err, strings.Join(lines[max(0, len(lines)-8):], "\n"))
	}
	urls := prURLRe.FindAllString(string(out), -1)
	if len(urls) == 0 {
		return "", nil
	}
	return "https://" + urls[len(urls)-1], nil
}
