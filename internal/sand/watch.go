package sand

// sand watch is the Mac's half of ADR 0003: it holds `ssh <box> sand box events` open, takes each
// event the protocol allows, re-derives what it means from the box itself, and tells the operator.
// Nothing an event says is acted on as an instruction.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

func watchCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "watch",
		Short: "Hear what the box reports, and notify: questions for you, failed runs, uploads",
		Long: "Holds an ssh connection to the box open and reads its events: a run that ended, a\n" +
			"question an agent asked you, a ticket upload waiting, a PR the run board asked for. Each\n" +
			"is checked against the protocol, re-read from the box, and shown as a notification.\n" +
			"It reconnects when the connection drops. `sand watch install` runs it at login.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := Resolve(flagHost, flagRemoteDir)
			if err != nil {
				return err
			}
			return runWatch(cfg, cmd.ErrOrStderr())
		},
	}
	c.AddCommand(&cobra.Command{
		Use:   "install",
		Short: "Run sand watch at login, as a launchd agent that restarts it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return installWatchAgent(cmd.OutOrStdout())
		},
	})
	return c
}

// watchBackoff spaces reconnects: doubling from the first, up to the last.
var watchBackoff = []time.Duration{time.Second, 5 * time.Minute}

// runWatch connects, reads until the connection drops, and connects again, for as long as it
// runs. A connection that lasted a minute counts as healthy and resets the backoff. What the box
// sends to the log is capped for the life of the process, and notices are rationed, because any
// agent can write events.
func runWatch(cfg Config, log io.Writer) error {
	boxText := &capWriter{w: log, left: 10 << 20}
	n := &notices{per: 10, window: time.Hour, notify: notify, log: boxText}
	asks := &publishAsks{}
	sweep := make(chan struct{}, 1)
	go sweepOnSignal(cfg, sweep, n, log)
	wait := watchBackoff[0]
	for {
		start := time.Now()
		err := watchOnce(cfg, log, boxText, n, asks, sweep)
		if time.Since(start) > time.Minute {
			wait = watchBackoff[0]
		}
		fmt.Fprintf(log, "%s: connection to %s ended (%v); again in %s\n", time.Now().Format(time.RFC3339), cfg.Host, err, wait)
		time.Sleep(wait)
		wait = min(2*wait, watchBackoff[1])
	}
}

// watchOnce is one connection. The box's sand is installed first, so the box speaks this
// version's protocol.
func watchOnce(cfg Config, log, boxText io.Writer, n *notices, asks *publishAsks, sweep chan<- struct{}) error {
	if _, err := installBoxBinary(cfg, log); err != nil {
		return err
	}
	if err := writeRoster(cfg); err != nil {
		fmt.Fprintf(log, "%v\n", err)
	}
	// A connection after the box rebooted is the event that finds what the reboot left: runs
	// with no end, and steps nobody dispatched.
	if err := kickDispatch(cfg); err != nil {
		fmt.Fprintf(log, "%v\n", err)
	}
	cmd := remoteSh(cfg.Host, `"$HOME"/`+boxBinaryPath+" box events --remote-dir "+remoteQuote(cfg.RemoteDir),
		"-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=3")
	cmd.Stderr = boxText
	acks, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	events, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Fprintf(log, "%s: watching %s\n", time.Now().Format(time.RFC3339), cfg.Host)
	signal(sweep)
	// Paced: every event can cost an ssh or a gh call, and any agent can spool a thousand.
	var last time.Time
	werr := watchBox(events, acks, boxText, func(e Event) error {
		time.Sleep(time.Until(last.Add(eventGap)))
		last = time.Now()
		signal(sweep)
		return handleEvent(cfg, e, n.show, asks)
	})
	acks.Close()
	if err := cmd.Wait(); err != nil {
		return err
	}
	return werr
}

// sweepEvery is how often watch asks GitHub for merges with no event to prompt it: GitHub cannot
// reach the Mac, so a clock is the only sensor there is. sweepGap is the least time between
// sweeps, so a burst of events, forged or not, costs GitHub one sweep a minute.
const (
	sweepEvery = 15 * time.Minute
	sweepGap   = time.Minute
	// eventGap is the least time between two events handled: a flood waits in the spool, and the
	// Mac never makes more than a few ssh or gh calls a second for it.
	eventGap = 250 * time.Millisecond
)

// sweepOnSignal sweeps when asked, and every sweepEvery regardless.
func sweepOnSignal(cfg Config, asked <-chan struct{}, n *notices, log io.Writer) {
	st := &sweepState{seen: map[string]bool{}}
	tick := time.NewTicker(sweepEvery)
	for {
		select {
		case <-asked:
		case <-tick.C:
		}
		sweep(cfg, st, n, log)
		time.Sleep(sweepGap)
	}
}

// signal asks for a sweep, unless one is already asked for.
func signal(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// watchBox reads events until r ends. It acks each event handle took, so the box forgets it;
// what fails the protocol or its handling is logged and left for the next connection.
func watchBox(r io.Reader, acks io.Writer, log io.Writer, handle func(Event) error) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, maxEventLine+1), maxEventLine+1)
	for lines.Scan() {
		e, err := ParseEvent(lines.Bytes())
		if err != nil {
			fmt.Fprintf(log, "refused %q: %v\n", lines.Text(), err)
			continue
		}
		if err := handle(e); err != nil {
			fmt.Fprintf(log, "event %s (%s): %v\n", e.ID, e.Type, err)
			continue
		}
		if _, err := fmt.Fprintf(acks, "ack %s\n", e.ID); err != nil {
			return err
		}
	}
	return lines.Err()
}

// boxWordRe is a word read back from the box for a notice: a run's kind or outcome.
var boxWordRe = regexp.MustCompile(`\A[a-z][a-z-]{0,19}\z`)

// boxReadTimeout bounds a read of a file the box made: a FIFO in place of one would block the
// read, and watch with it, forever.
var boxReadTimeout = 30 * time.Second

// readBox runs one line on the box that reads its files, bounded in time.
func readBox(cfg Config, line string) (string, error) {
	out, err := runBox(cfg, line, nil, false)
	return string(out), err
}

// writeBox runs one line on the box that writes body to its files, bounded in time as a read is:
// a FIFO planted where a file goes blocks the write's open, and watch with it. It returns what
// the line printed, stdout and stderr.
func writeBox(cfg Config, line, body string) ([]byte, error) {
	return runBox(cfg, line, strings.NewReader(body), true)
}

func runBox(cfg Config, line string, stdin io.Reader, combined bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), boxReadTimeout)
	defer cancel()
	cmd := boxShell(cfg.Host, line)
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	c.WaitDelay = time.Second // a child holding the pipe open does not hold the call
	c.Stdin = stdin
	if combined {
		return c.CombinedOutput()
	}
	return c.Output()
}

// handleEvent re-reads what the event names from the box and shows a notice when the operator
// has something to do. A run that finished is the normal case and says nothing, and nor does an
// event naming something the box does not have.
func handleEvent(cfg Config, e Event, show func(title, msg string) error, asks *publishAsks) error {
	dir := path.Join(cfg.RemoteDir, e.Repo)
	switch e.Type {
	case "run.ended":
		// Front matter is all that is read, so a few KB of each file is plenty.
		run := path.Join(dir, "runs", e.Run)
		const split = "\n@@ run.md @@\n"
		out, err := readBox(cfg, "head -c 4096 "+remoteQuote(run+"/end.md")+"; printf '"+split+"'; head -c 4096 "+remoteQuote(run+"/run.md"))
		if err != nil {
			return fmt.Errorf("reading run %s: %w", e.Run, err)
		}
		end, record, _ := strings.Cut(out, split)
		outcome, kind, ticket := frontMatterValue(end, "outcome"), frontMatterValue(record, "kind"), frontMatterValue(record, "ticket")
		if outcome == "finished" || outcome == "stopped" {
			return nil
		}
		// What the box wrote is shown only when it has the shape sand writes.
		if !ticketKeyRe.MatchString(ticket) {
			ticket = "run " + e.Run
		}
		if !boxWordRe.MatchString(kind) {
			kind = "agent"
		}
		if !boxWordRe.MatchString(outcome) {
			outcome = "failed"
		}
		return show(e.Repo, fmt.Sprintf("%s: %s run %s", ticket, kind, outcome))
	case "question.asked":
		help := path.Join(dir, "help", e.Help)
		if ok, err := boxHolds(cfg, "[ -f "+remoteQuote(help+"/request.md")+" ] && [ ! -e "+remoteQuote(help+"/response.md")+" ]"); !ok {
			return err
		}
	case "publish.requested":
		return publishTicket(cfg, e, show, asks)
	case "ticket.withdrawn":
		return closeWithdrawn(cfg, e, show, asks)
	case "inbox.waiting":
		return nil // every event starts a sweep, and the sweep takes uploads (ADR 0004)
	}
	return show(e.Repo, eventNotice(e))
}

// boxHolds reports whether a test on the box passes. A box that could not be asked is an error.
func boxHolds(cfg Config, test string) (bool, error) {
	out, err := readBox(cfg, "if "+test+"; then echo yes; else echo no; fi")
	if err != nil {
		return false, fmt.Errorf("asking %s: %w", cfg.Host, err)
	}
	return strings.TrimSpace(out) == "yes", nil
}

// notices rations what the operator is shown: per notices in any window, then one saying there
// were more, then only the log, until the window has room again.
type notices struct {
	per    int
	window time.Duration
	notify func(title, msg string) error
	log    io.Writer

	mu    sync.Mutex // events and the merge sweep both show notices
	shown []time.Time
	told  bool
}

// show notifies, or logs once the window is full.
func (n *notices) show(title, msg string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	for len(n.shown) > 0 && now.Sub(n.shown[0]) > n.window {
		n.shown = n.shown[1:]
	}
	if len(n.shown) < n.per {
		n.shown, n.told = append(n.shown, now), false
		return n.notify(title, msg)
	}
	fmt.Fprintf(n.log, "not shown, over %d notices in %s: %s: %s\n", n.per, n.window, title, msg)
	if n.told {
		return nil
	}
	n.told = true
	return n.notify("sand", "More events than shown; the rest are in ~/Library/Logs/sand-watch.log")
}

// capWriter passes on the first left bytes and drops the rest, saying so once.
type capWriter struct {
	w    io.Writer
	mu   sync.Mutex // the event loop and the merge sweep both write
	left int
}

func (c *capWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.left < 0:
	case len(p) <= c.left:
		c.left -= len(p)
		return c.w.Write(p)
	default:
		c.w.Write(p[:c.left])
		fmt.Fprintf(c.w, "\n(the box's output is over its cap; no more of it is logged)\n")
		c.left = -1
	}
	return len(p), nil
}

// eventNotice is what the operator reads for an event, made of its checked fields only.
func eventNotice(e Event) string {
	switch e.Type {
	case "question.asked":
		agent, _, _ := strings.Cut(e.Help, "-")
		return fmt.Sprintf("%s: %s has a question for you, on the run board", e.Ticket, agent)
	}
	return e.Type
}

// notify shows a macOS notification, or prints it anywhere else. The text goes to osascript as
// an argument, never inside the script.
var notify = func(title, msg string) error {
	if runtime.GOOS != "darwin" {
		_, err := fmt.Fprintf(os.Stderr, "%s: %s\n", title, msg)
		return err
	}
	return exec.Command("osascript", "-e", "on run argv", "-e",
		`display notification (item 2 of argv) with title "sand" subtitle (item 1 of argv)`, "-e", "end run", title, msg).Run()
}

// watchLabel names the launchd agent.
const watchLabel = "com.guygrigsby.sand.watch"

// installWatchAgent writes the launchd agent that runs sand watch at login and restarts it if it
// dies, then loads it in place of any older one.
func installWatchAgent(out io.Writer) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("sand watch install is for the Mac's launchd")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", watchLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(plist, []byte(watchPlist(self, os.Getenv("PATH"), filepath.Join(home, "Library", "Logs", "sand-watch.log"))), 0o644); err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	exec.Command("launchctl", "bootout", domain+"/"+watchLabel).Run() // none loaded yet is fine
	if msg, err := exec.Command("launchctl", "bootstrap", domain, plist).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap %s: %w (%s)", plist, err, strings.TrimSpace(string(msg)))
	}
	fmt.Fprintf(out, "sand watch runs at login: %s, logging to ~/Library/Logs/sand-watch.log\n", plist)
	return nil
}

// watchPlist is the launchd agent. PATH is the installing shell's, so launchd finds ssh and gh
// where the operator does.
func watchPlist(bin, pathEnv, logFile string) string {
	esc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + watchLabel + `</string>
	<key>ProgramArguments</key><array><string>` + esc(bin) + `</string><string>watch</string></array>
	<key>EnvironmentVariables</key><dict><key>PATH</key><string>` + esc(pathEnv) + `</string></dict>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>StandardOutPath</key><string>` + esc(logFile) + `</string>
	<key>StandardErrorPath</key><string>` + esc(logFile) + `</string>
</dict>
</plist>
`
}
