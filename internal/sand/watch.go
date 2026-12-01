package sand

// sand watch is the Mac's half of ADR 0003: it holds `ssh <box> sand box events` open, takes each
// event the protocol allows, re-derives what it means from the box itself, and tells the operator.
// Nothing an event says is acted on as an instruction.

import (
	"bufio"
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
// runs. A connection that lasted a minute counts as healthy and resets the backoff.
func runWatch(cfg Config, log io.Writer) error {
	wait := watchBackoff[0]
	for {
		start := time.Now()
		err := watchOnce(cfg, log)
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
func watchOnce(cfg Config, log io.Writer) error {
	if _, err := installBoxBinary(cfg, log); err != nil {
		return err
	}
	cmd := exec.Command(sshBin(), "-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=3", cfg.Host,
		`"$HOME"/`+boxBinaryPath+" box events --remote-dir "+remoteQuote(cfg.RemoteDir))
	cmd.Stderr = log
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
	werr := watchBox(events, acks, log, func(e Event) error { return handleEvent(cfg, e) })
	acks.Close()
	if err := cmd.Wait(); err != nil {
		return err
	}
	return werr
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

// handleEvent re-reads what the event names from the box and notifies when the operator has
// something to do. A run that finished is the normal case and says nothing.
func handleEvent(cfg Config, e Event) error {
	if e.Type == "run.ended" {
		dir := path.Join(cfg.RemoteDir, e.Repo, "runs", e.Run)
		const split = "\n@@ run.md @@\n"
		out, err := boxShell(cfg.Host, "cat "+remoteQuote(dir+"/end.md")+"; printf '"+split+"'; cat "+remoteQuote(dir+"/run.md")).Output()
		if err != nil {
			return fmt.Errorf("reading run %s: %w", e.Run, err)
		}
		end, run, _ := strings.Cut(string(out), split)
		outcome, kind, ticket := frontMatterValue(end, "outcome"), frontMatterValue(run, "kind"), frontMatterValue(run, "ticket")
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
		return notify(e.Repo, fmt.Sprintf("%s: %s run %s", ticket, kind, outcome))
	}
	return notify(e.Repo, eventNotice(e))
}

// eventNotice is what the operator reads for an event, made of its checked fields only.
func eventNotice(e Event) string {
	switch e.Type {
	case "question.asked":
		agent, _, _ := strings.Cut(e.Help, "-")
		return fmt.Sprintf("%s: %s has a question for you, on the run board", e.Ticket, agent)
	case "inbox.waiting":
		return fmt.Sprintf("%s is waiting: sand new --inbox", e.File)
	case "publish.requested":
		return fmt.Sprintf("%s: the run board asks for its PR: sand up", e.Ticket)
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
