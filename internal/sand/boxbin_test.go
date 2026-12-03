package sand

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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
	if _, err := installBoxBinary(cfg, &out); err != nil {
		t.Fatal(err)
	}
	if got := read(t, installed); got != "#!/bin/sh\necho v1\n" {
		t.Fatalf("installed %q", got)
	}
	if fi, _ := os.Stat(installed); fi.Mode()&0o111 == 0 {
		t.Error("not executable")
	}
	out.Reset()
	if _, err := installBoxBinary(cfg, &out); err != nil || strings.Contains(out.String(), "installed") {
		t.Errorf("resent an unchanged binary: %v %q", err, out.String())
	}
	if err := os.WriteFile(local, []byte("#!/bin/sh\necho v2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installBoxBinary(cfg, &out); err != nil || read(t, installed) != "#!/bin/sh\necho v2\n" {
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
	if _, err := installBoxBinary(cfg, &out); err == nil || !strings.Contains(err.Error(), "make install") {
		t.Errorf("want an error naming the fix, got %v", err)
	}
}

// `sand dispatch` installs the box's sand and its audit model, then runs one dispatch there: the
// way to move tickets that finished before the dispatcher existed.
func TestDispatchCommandRunsTheBoxsDispatcher(t *testing.T) {
	base, _ := harness(t)
	calls := filepath.Join(t.TempDir(), "calls")
	local := filepath.Join(t.TempDir(), "sand-linux")
	if err := os.WriteFile(local, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > "+calls+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_BOX_BINARY", local)
	t.Setenv("SAND_AUDIT_MODEL", "some/glm")
	captureStdout(t)
	if err := runDispatch(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, calls); !strings.Contains(got, "box dispatch --remote-dir "+base) {
		t.Errorf("ran %q", got)
	}
	if got := read(t, filepath.Join(base, "audit-model")); got != "some/glm\n" {
		t.Errorf("audit-model %q", got)
	}
}

// fakeBoxSand is a box binary that records each dispatch it is started for.
func fakeBoxSand(t *testing.T) (calls string) {
	t.Helper()
	calls = filepath.Join(t.TempDir(), "calls")
	local := filepath.Join(t.TempDir(), "sand-linux")
	if err := os.WriteFile(local, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+calls+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_BOX_BINARY", local)
	return calls
}

// A dispatcher installed or replaced takes one dispatch at once, so work that finished while there
// was none, or an older one, moves without anyone running `sand dispatch`.
func TestInstallingTheBoxsSandDispatchesOnce(t *testing.T) {
	base, _ := harness(t)
	calls := fakeBoxSand(t)
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	captureStdout(t)
	if err := ensureRemoteSkill(cfg, os.Stdout); err != nil {
		t.Fatal(err)
	}
	waitFor(t, calls)
	if got := read(t, calls); !strings.Contains(got, "box dispatch --remote-dir "+base) {
		t.Errorf("dispatched with %q", got)
	}
	// Unchanged, it does not dispatch again: that is the runs' job.
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	if err := ensureRemoteSkill(cfg, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("dispatched again for an unchanged binary")
	}
}

// watch installs the box's sand before every connection, and the box can put a FIFO where the
// binary is. Asking its checksum is bounded, so that costs one failed connect, not watch.
func TestBoxBinaryChecksumIsBounded(t *testing.T) {
	harness(t)
	local := filepath.Join(t.TempDir(), "sand-linux")
	os.WriteFile(local, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("SAND_BOX_BINARY", local)
	installed := filepath.Join(os.Getenv("HOME"), ".sand", "bin", "sand")
	os.MkdirAll(filepath.Dir(installed), 0o755)
	if err := syscall.Mkfifo(installed, 0o600); err != nil {
		t.Skip(err)
	}
	saved := boxReadTimeout
	boxReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { boxReadTimeout = saved })
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	done := make(chan error, 1)
	go func() { _, err := installBoxBinary(cfg, &bytes.Buffer{}); done <- err }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a FIFO in place of the box's sand hung the install")
	}
}

// The roster goes to the box with the skill, so the run board reads the agents from sand rather
// than keeping a copy that drifts: one `name tier` a line, nahid last.
func TestTheRosterIsWrittenToTheBox(t *testing.T) {
	base, _ := harness(t)
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	if err := writeRoster(cfg); err != nil {
		t.Fatal(err)
	}
	got := read(t, filepath.Join(base, "roster"))
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != len(roster)+1 || lines[0] != "marid opus" || lines[len(lines)-1] != "nahid fable" || !strings.Contains(got, "sobek sonnet\n") {
		t.Errorf("roster:\n%s", got)
	}
}

// Writes to the box are bounded as reads are: a FIFO planted where a temp file goes blocks the
// write's open, and writeRoster runs on watch's path, so it would stop watch.
func TestABoxWriteIsBounded(t *testing.T) {
	base, _ := harness(t)
	os.MkdirAll(base, 0o755)
	if err := syscall.Mkfifo(filepath.Join(base, ".roster.tmp"), 0o600); err != nil {
		t.Skip(err)
	}
	saved := boxReadTimeout
	boxReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { boxReadTimeout = saved })
	cfg, _ := Resolve(flagHost, flagRemoteDir)
	done := make(chan error, 1)
	go func() { done <- writeRoster(cfg) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a write into a FIFO succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a FIFO in place of the roster's temp file hung the write")
	}
}
