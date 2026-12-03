package sand

// The box runs sand for one job: `sand box dispatch`, which starts the next run when one ends
// (ADR 0002). It holds no credential and talks to no GitHub. It is a Linux build of the same
// version as the Mac's, which the Mac copies to the box like the skill, so the two cannot be
// different releases.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// boxBinaryPath is where the box's sand lives, under the login home.
const boxBinaryPath = ".sand/bin/sand"

// localBoxBinary is the Linux build for the box's architecture: beside this binary, as
// `make install` and install.sh put it, or SAND_BOX_BINARY.
func localBoxBinary(arch string) (string, error) {
	if p := os.Getenv("SAND_BOX_BINARY"); p != "" {
		return p, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(self), "sand-linux-"+arch), nil
}

// boxArch is the box's architecture in Go's spelling.
func boxArch(host string) (string, error) {
	out, err := remoteSh(host, "uname -m").Output()
	if err != nil {
		return "", fmt.Errorf("asking %s its architecture: %w", host, err)
	}
	switch m := strings.TrimSpace(string(out)); m {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("%s is %s, which sand has no build for", host, m)
	}
}

// runDispatch is `sand dispatch`: the box's sand and audit model installed, then one dispatch
// there. Runs end and dispatch on their own; this moves what finished before the dispatcher was
// installed, or retries a step after its cause is fixed.
func runDispatch() error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	if _, err := installBoxBinary(cfg, os.Stdout); err != nil {
		return err
	}
	if err := writeAuditModel(cfg); err != nil {
		return err
	}
	cmd := boxShell(cfg.Host, `"$HOME"/`+boxBinaryPath+" box dispatch --remote-dir "+remoteQuote(cfg.RemoteDir))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("dispatching on %s: %w", cfg.Host, err)
	}
	return nil
}

// writeAuditModel puts the configured audit model where the box's dispatcher reads it, since the
// box holds no config of its own.
func writeAuditModel(cfg Config) error {
	cmd := boxShell(cfg.Host, "mkdir -p "+remoteQuote(cfg.RemoteDir)+" && cat > "+remoteQuote(cfg.RemoteDir+"/audit-model"))
	cmd.Stdin = strings.NewReader(cfg.AuditModel + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("writing the audit model on %s: %w (%s)", cfg.Host, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// installBoxBinary puts this version's Linux build at ~/.sand/bin/sand on the box when the bytes
// there differ. The byte count is checked on arrival for the reason the skill's is: a dropped
// connection reaches `cat` as an ordinary end of input, and half a binary would install clean.
// It reports whether it installed anything.
func installBoxBinary(cfg Config, out io.Writer) (bool, error) {
	arch, err := boxArch(cfg.Host)
	if err != nil {
		return false, err
	}
	local, err := localBoxBinary(arch)
	if err != nil {
		return false, err
	}
	body, err := os.ReadFile(local)
	if err != nil {
		return false, fmt.Errorf("no Linux build of sand at %s for the box's dispatcher, so help and audits "+
			"will not run: `make install` builds it, or reinstall with install.sh", local)
	}
	sum := sha256.Sum256(body)
	want := hex.EncodeToString(sum[:])
	have, _ := readBox(cfg, `sha256sum "$HOME"/`+boxBinaryPath+` 2>/dev/null`)
	if f := strings.Fields(have); len(f) > 0 && f[0] == want {
		return false, nil
	}
	remote := fmt.Sprintf(`set -e; b="$HOME"/%s; mkdir -p "$(dirname "$b")"; cat > "$b.new"; `+
		`n=$(wc -c < "$b.new" | tr -d ' '); [ "$n" -eq %d ] || { rm -f "$b.new"; echo "arrived as $n bytes of %d" >&2; exit 1; }; `+
		`chmod +x "$b.new"; mv "$b.new" "$b"`, boxBinaryPath, len(body), len(body))
	cmd := remoteSh(cfg.Host, remote)
	cmd.Stdin = bytes.NewReader(body)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("installing sand on %s: %w (%s)", cfg.Host, err, strings.TrimSpace(string(msg)))
	}
	fmt.Fprintf(out, "%s:~/%s installed (%s, %s)\n", cfg.Host, boxBinaryPath, arch, want[:12])
	return true, nil
}

// kickDispatch starts one dispatch on the box as its own unit and returns at once. Runs dispatch
// when they end; this is for work that is waiting with no run left to end: it finished before
// the box had a dispatcher, or under an older one.
func kickDispatch(cfg Config) error {
	line := `export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; ` +
		`systemd-run --user --quiet --collect --unit="sand-dispatch-$(date +%s%N)" -- "$HOME"/` + boxBinaryPath +
		" box dispatch --remote-dir " + remoteQuote(cfg.RemoteDir)
	if out, err := boxShell(cfg.Host, line).CombinedOutput(); err != nil {
		return fmt.Errorf("starting a dispatch on %s: %w (%s)", cfg.Host, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// writeRoster puts the agents where the run board reads them, ~/.sand/roster, one `name tier` a
// line and nahid last, so the page keeps no copy of its own to drift from roster.go.
func writeRoster(cfg Config) error {
	var b strings.Builder
	for _, a := range roster {
		fmt.Fprintf(&b, "%s %s\n", a.Name, a.Tier)
	}
	fmt.Fprintf(&b, "%s fable\n", fixerName)
	q := remoteQuote(cfg.RemoteDir)
	cmd := boxShell(cfg.Host, "mkdir -p "+q+" && cat > "+q+"/.roster.tmp && mv "+q+"/.roster.tmp "+q+"/roster")
	cmd.Stdin = strings.NewReader(b.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("writing the roster on %s: %w (%s)", cfg.Host, err, strings.TrimSpace(string(out)))
	}
	return nil
}
