package sand

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The dispatcher on the box is sand itself, a Linux build of the same version. It is copied
// there only when its bytes differ, so every agent start does not resend ten megabytes.
func TestBoxBinaryInstallsOnceAndAgainWhenItChanges(t *testing.T) {
	harness(t)
	local := filepath.Join(t.TempDir(), "sand-linux")
	if err := os.WriteFile(local, []byte("#!/bin/sh\necho v1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_BOX_BINARY", local)
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	installed := filepath.Join(os.Getenv("HOME"), ".sand", "bin", "sand")

	var out bytes.Buffer
	if err := installBoxBinary(cfg, &out); err != nil {
		t.Fatal(err)
	}
	if got := read(t, installed); got != "#!/bin/sh\necho v1\n" {
		t.Fatalf("installed %q", got)
	}
	if fi, _ := os.Stat(installed); fi.Mode()&0o111 == 0 {
		t.Error("not executable")
	}
	out.Reset()
	if err := installBoxBinary(cfg, &out); err != nil || strings.Contains(out.String(), "installed") {
		t.Errorf("resent an unchanged binary: %v %q", err, out.String())
	}
	if err := os.WriteFile(local, []byte("#!/bin/sh\necho v2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installBoxBinary(cfg, &out); err != nil || read(t, installed) != "#!/bin/sh\necho v2\n" {
		t.Errorf("did not replace a changed binary: %v", err)
	}
}

// A Mac with no Linux build cannot run the dispatcher, which costs help and audits, not the
// agents, so it is a warning and the agents still start.
func TestBoxBinaryMissingIsAWarning(t *testing.T) {
	harness(t)
	t.Setenv("SAND_BOX_BINARY", filepath.Join(t.TempDir(), "absent"))
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	var out bytes.Buffer
	if err := installBoxBinary(cfg, &out); err == nil || !strings.Contains(err.Error(), "make install") {
		t.Errorf("want an error naming the fix, got %v", err)
	}
}
