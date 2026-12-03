package sand

// Transport is ssh plus tar: one round trip per direction, no daemon on the box, and
// nothing to install there. Both ends have tar (bsdtar on the Mac, GNU tar on the box)
// and both accept `-C dir` and `-` for the archive itself.

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"
)

// remoteLock keeps the agent's flock held over a dedicated SSH connection while
// a pull or push reads and updates its files. Closing stdin releases it; losing
// the connection also releases it, so an interrupted command leaves no stale lock.
type remoteLock struct {
	input  io.WriteCloser
	done   chan struct{}
	err    error // read only after done closes
	closed bool
}

func lockRemote(cfg Config, co boxCheckout, repo string) (*remoteLock, error) {
	lock := co.lock(cfg.RemoteDir, repo)
	remote := fmt.Sprintf("command -v flock >/dev/null 2>&1 || exit %d; mkdir -p %s && exec flock -n -E %d %s sh -c %s",
		exitNoFlock, remoteQuote(path.Dir(lock)), exitLocked, remoteQuote(lock),
		shellQuote("printf 'locked\\n'; cat >/dev/null"))
	cmd := remoteSh(cfg.Host, remote)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		input.Close()
		return nil, err
	}
	line, readErr := bufio.NewReader(output).ReadString('\n')
	if readErr != nil || line != "locked\n" {
		input.Close()
		err := cmd.Wait()
		switch exitCode(err) {
		case exitLocked:
			return nil, fmt.Errorf("an agent or another sand command is already working in %s:%s; let it finish, then run this again", cfg.Host, co.dir)
		case exitNoFlock:
			return nil, fmt.Errorf("cannot lock %s:%s: install util-linux on the box for flock", cfg.Host, repo)
		}
		return nil, fmt.Errorf("acquiring lock on %s:%s: %v (%s)", cfg.Host, repo, err, strings.TrimSpace(stderr.String()))
	}
	l := &remoteLock{input: input, done: make(chan struct{})}
	go func() {
		l.err = cmd.Wait()
		close(l.done)
	}()
	return l, nil
}

func (l *remoteLock) check() error {
	if l == nil {
		return nil // dry runs acquire no lock and write nothing
	}
	select {
	case <-l.done:
		return fmt.Errorf("lost the sandbox synchronization lock: %v", l.err)
	default:
		return nil
	}
}

func (l *remoteLock) Close() error {
	if l == nil || l.closed {
		return nil
	}
	l.closed = true
	err := l.check()
	l.input.Close()
	<-l.done
	if err != nil {
		return err
	}
	if l.err != nil {
		return fmt.Errorf("releasing sandbox synchronization lock: %w", l.err)
	}
	return nil
}

// sshBin is the ssh command to use. SAND_SSH overrides it, which is how the transport
// gets exercised in tests without a second machine.
func sshBin() string {
	if v := os.Getenv("SAND_SSH"); v != "" {
		return v
	}
	return "ssh"
}

// boxShell runs one shell line on the box: over ssh from the Mac, or here when host is empty,
// which is sand box dispatch running on the box itself. The same lines work both ways.
func boxShell(host, line string) *exec.Cmd {
	if host == "" {
		return exec.Command("sh", "-c", line)
	}
	return remoteSh(host, line)
}

// remoteSh runs one shell line on host over ssh, in sh. ssh hands a line to the login shell,
// which on the box is zsh, and zsh fails a glob that matches nothing where sh passes it on:
// `sand new --inbox` died on an inbox with no claimed files. Every line sand writes is sh.
// sshOpts go to ssh itself, before the host.
func remoteSh(host, line string, sshOpts ...string) *exec.Cmd {
	return exec.Command(sshBin(), append(sshOpts, host, "sh -c "+shellQuote(line))...)
}

// boxDirty is the probe line that answers whether a push can land in the box's checkout:
// tracked files with uncommitted changes, which is what receive.denyCurrentBranch=updateInstead
// refuses rather than overwrite. Untracked files are left out on purpose, a stray build artifact
// is not a reason to stop a round. Both probes share the line because `status` saying the round
// cannot finish and `sign` refusing to start one have to be the same answer.
const boxDirty = `echo "dirty=$(git status --porcelain --untracked-files=no 2>/dev/null | grep -c '')"`

// RemotePath is where a PR's files live on the box: <base>/<owner>/<repo>/pr-<n>.
func (t Target) RemotePath(base string) string {
	return path.Join(base, segment(t.Owner), segment(t.Repo), fmt.Sprintf("pr-%d", t.Number))
}

// CIPath is where a PR's failing checks live: a subdirectory of the PR's own directory, so
// one place on the box holds everything about a PR. A sibling of it would have the two halves
// of a review sharing a parent with `sendDir`, which adds and never deletes, and no way to
// tell a thread file from a check file when clearing one out.
func (t Target) CIPath(base string) string { return path.Join(t.RemotePath(base), "ci") }

var unsafeSegment = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// segment keeps repo and owner names to something that cannot mean anything to a shell.
func segment(s string) string {
	s = unsafeSegment.ReplaceAllString(s, "-")
	if s == "" || strings.HasPrefix(s, ".") {
		s = "_" + s
	}
	return s
}

// sendDir copies the contents of localDir into remoteDir on the box, creating it if
// needed. Existing remote files not present locally are left alone.
func sendDir(host, localDir, remoteDir string) error {
	q := remoteQuote(remoteDir)
	tar := exec.Command("tar", "czf", "-", "-C", localDir, ".")
	// bsdtar on the Mac archives an AppleDouble ._name sidecar beside every file unless this is
	// set, so a pull left the box holding `._index.md` next to `index.md`: junk the agent reads
	// and `*.md` globs match. The delete is for the boxes that already collected a pile of them;
	// nothing sand writes starts with "._", and it must not fail a transfer that succeeded.
	tar.Env = append(os.Environ(), "COPYFILE_DISABLE=1")
	ssh := boxShell(host, fmt.Sprintf("mkdir -p %s && tar xzf - -C %s && { find %s -name '._*' -type f -delete || true; }", q, q, q))

	pipe, err := tar.StdoutPipe()
	if err != nil {
		return err
	}
	ssh.Stdin = pipe
	var sshErr, tarErr bytes.Buffer
	ssh.Stderr = &sshErr
	tar.Stderr = &tarErr

	if err := ssh.Start(); err != nil {
		return fmt.Errorf("ssh %s: %w", host, err)
	}
	if err := tar.Run(); err != nil {
		return fmt.Errorf("tar %s: %w (%s)", localDir, err, strings.TrimSpace(tarErr.String()))
	}
	pipe.Close()
	if err := ssh.Wait(); err != nil {
		return fmt.Errorf("ssh %s: %w (%s)", host, err, strings.TrimSpace(sshErr.String()))
	}
	return nil
}

// fetchDir copies remoteDir's contents into a fresh local temp dir. A missing remote dir
// is not an error: the answer is simply an empty directory, which is what a first pull
// wants to see.
func fetchDir(host, remoteDir string) (string, error) {
	localDir, err := os.MkdirTemp("", "sand-fetch-")
	if err != nil {
		return "", err
	}

	q := remoteQuote(remoteDir)
	ssh := remoteSh(host, fmt.Sprintf("cd %s 2>/dev/null && tar czf - . || true", q))
	var archive, stderr bytes.Buffer
	ssh.Stdout = &archive
	ssh.Stderr = &stderr
	if err := ssh.Run(); err != nil {
		os.RemoveAll(localDir)
		return "", fmt.Errorf("ssh %s: %w (%s)", host, err, strings.TrimSpace(stderr.String()))
	}
	if archive.Len() == 0 {
		return localDir, nil // nothing there yet
	}

	untar := exec.Command("tar", "xzf", "-", "-C", localDir)
	untar.Stdin = &archive
	untar.Stderr = &stderr
	if err := untar.Run(); err != nil {
		os.RemoveAll(localDir)
		return "", fmt.Errorf("unpacking %s from %s: %w (%s)", remoteDir, host, err, strings.TrimSpace(stderr.String()))
	}
	return localDir, nil
}

// remoteQuote makes a path safe for the remote shell while still letting a leading ~
// expand, which is the whole point of writing remote_dir as ~/.sand.
func remoteQuote(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return "~/" + shellQuote(rest)
	}
	return shellQuote(p)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
