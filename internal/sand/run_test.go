package sand

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testRun is an AgentRun in a fresh checkout under the harness, running argv.
func testRun(t *testing.T, argv ...string) AgentRun {
	t.Helper()
	base, _ := harness(t)
	co := t.TempDir()
	return AgentRun{
		Host: "box", Dir: co, Lock: filepath.Join(base, "locks", "r.lock"),
		Command: argv, Prompt: "the prompt", Kind: "review", Session: "11111111-2222-4333-8444-555555555555",
		Unit: "sand-r-" + runID(), RunDir: filepath.Join(base, "o", "r", "runs", runID()), Out: &lockedBuffer{},
	}
}

// lockedBuffer is a bytes.Buffer two goroutines can write: RunAgent's stream and ssh's stderr.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func waitFor(t *testing.T, path string) {
	t.Helper()
	for range 100 {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

func TestRunRecordsItsStartAndItsEnd(t *testing.T) {
	r := testRun(t, "sh", "-c", `echo "in $(pwd)"`)
	if err := RunAgent(r); err != nil {
		t.Fatalf("run: %v\n%s", err, r.Out)
	}
	rec := read(t, filepath.Join(r.RunDir, "run.md"))
	for _, want := range []string{"kind: review", "session: 11111111-2222-4333-8444-555555555555", "unit: " + r.Unit, "the prompt"} {
		if !strings.Contains(rec, want) {
			t.Errorf("run.md missing %q:\n%s", want, rec)
		}
	}
	if end := read(t, filepath.Join(r.RunDir, "end.md")); !strings.Contains(end, "outcome: finished") {
		t.Errorf("end.md:\n%s", end)
	}
	if out := r.Out.(*lockedBuffer).String(); !strings.Contains(out, "in "+r.Dir) {
		t.Errorf("the log was not streamed back:\n%s\nlog file:\n%s", out, read(t, filepath.Join(r.RunDir, "log")))
	}
}

// The point of a unit: losing the watcher loses nothing. The ssh that follows the log drops at
// once, and the agent still finishes and records its end.
func TestRunOutlivesItsWatcher(t *testing.T) {
	r := testRun(t, "sh", "-c", "sleep 0.5; echo done")
	ssh := filepath.Join(t.TempDir(), "ssh-drops-follow")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nshift\ncase \"$*\" in *follow*) exit 255 ;; esac\nexec $(command -v zsh || echo /bin/sh) -c \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	err := RunAgent(r)
	if err == nil || !strings.Contains(err.Error(), "keeps running as "+r.Unit) {
		t.Fatalf("want a lost-connection error naming the unit, got %v", err)
	}
	waitFor(t, filepath.Join(r.RunDir, "end.md"))
	if end := read(t, filepath.Join(r.RunDir, "end.md")); !strings.Contains(end, "outcome: finished") {
		t.Errorf("end.md:\n%s", end)
	}
	if log := read(t, filepath.Join(r.RunDir, "log")); !strings.Contains(log, "done") {
		t.Errorf("log:\n%s", log)
	}
}

func TestRunStoppedIsRecordedAsStopped(t *testing.T) {
	r := testRun(t, "sh", "-c", "sleep 30") // the prompt lands in $0
	go func() {
		waitFor(t, filepath.Join(os.Getenv("FAKE_SYSTEMD"), r.Unit, "child"))
		_ = exec.Command("systemctl", "--user", "stop", r.Unit).Run()
	}()
	err := RunAgent(r)
	if err == nil || !strings.Contains(err.Error(), "was stopped") {
		t.Fatalf("want a stopped error, got %v\n%s\nlog: %s", err, r.Out, read(t, filepath.Join(r.RunDir, "log")))
	}
	if end := read(t, filepath.Join(r.RunDir, "end.md")); !strings.Contains(end, "outcome: stopped") {
		t.Errorf("end.md:\n%s", end)
	}
}

func TestRunPassesTheHarnessStatusThrough(t *testing.T) {
	r := testRun(t, "sh", "-c", "exit 7")
	err := RunAgent(r)
	if exitCode(err) != 7 && (err == nil || !strings.Contains(err.Error(), "exit status 7")) {
		t.Fatalf("want exit status 7, got %v", err)
	}
	if end := read(t, filepath.Join(r.RunDir, "end.md")); !strings.Contains(end, "outcome: failed") || !strings.Contains(end, "exit_code: 7") {
		t.Errorf("end.md:\n%s", end)
	}
}

// The fakes stand in for systemd everywhere else, so this is the one test that the unit
// properties run.sh writes mean to systemd what the fakes take them to. It needs a user
// manager, which CI does not have.
func TestRunScriptUnderRealSystemd(t *testing.T) {
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("no systemd user manager here")
	}
	dir := t.TempDir()
	run := filepath.Join(dir, "run dir")
	unit := "sand-test-" + runID()
	script := func(args ...string) *exec.Cmd {
		c := exec.Command("sh", append([]string{"-s", "--"}, args...)...)
		c.Stdin = strings.NewReader(runScript)
		return c
	}
	if out, err := script("start", unit, dir, run, filepath.Join(dir, "lock"), "-", "sh", "-c", "echo real; exit 3").CombinedOutput(); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	out, err := script("follow", unit, run).Output()
	if exitCode(err) != 3 || !strings.Contains(string(out), "real") {
		t.Errorf("follow: status %d, output %q", exitCode(err), out)
	}
	if end := read(t, filepath.Join(run, "end.md")); !strings.Contains(end, "exit_code: 3") {
		t.Errorf("end.md:\n%s", end)
	}
}

// A connection lost before the unit started has started nothing, so saying the agent keeps
// running would send the operator looking for one.
func TestRunLostBeforeStartDoesNotClaimARun(t *testing.T) {
	r := testRun(t, "true")
	ssh := filepath.Join(t.TempDir(), "ssh-drops-start")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nshift\ncase \"$*\" in *start*) exit 255 ;; esac\nexec $(command -v zsh || echo /bin/sh) -c \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	err := RunAgent(r)
	if err == nil || strings.Contains(err.Error(), "keeps running") {
		t.Fatalf("want a not-started error, got %v", err)
	}
}

// Closing the ssh that follows a run kills `follow` on the box while the agent keeps going. It
// wrote `outcome: lost` for agents that were still working, and the run board showed them lost.
func TestFollowKilledWhileTheRunGoesOnRecordsNothing(t *testing.T) {
	r := testRun(t, "sh", "-c", "x")
	script := func(args ...string) *exec.Cmd {
		c := exec.Command("sh", append([]string{"-s", "--"}, args...)...)
		c.Stdin = strings.NewReader(runScript)
		return c
	}
	// An agent prints all the time, which is what makes tail write into the closed pipe and die.
	agent := "while :; do echo working; sleep 0.05; done"
	if out, err := script("start", r.Unit, r.Dir, r.RunDir, r.Lock, "-", "sh", "-c", agent).CombinedOutput(); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "stop", r.Unit).Run() })
	follow := script("follow", r.Unit, r.RunDir)
	stdout, err := follow.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := follow.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	stdout.Close() // the ssh connection is gone
	_ = follow.Wait()
	time.Sleep(500 * time.Millisecond)
	if end, err := os.ReadFile(filepath.Join(r.RunDir, "end.md")); err == nil {
		t.Errorf("follow recorded an end for a run still going:\n%s", end)
	}
}

// The run board finds an assignment's runs to stop them on a withdrawal. run.md is the agent's
// to rewrite, so the ticket is a property of the unit itself, which only systemd holds.
func TestRunUnitCarriesItsTicketInSystemd(t *testing.T) {
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("no systemd user manager here")
	}
	dir := t.TempDir()
	unit := "sand-test-" + runID()
	c := exec.Command("sh", "-s", "--", "start", unit, dir, filepath.Join(dir, "run"), filepath.Join(dir, "lock"), "PLAT-7", "sleep", "30")
	c.Stdin = strings.NewReader(runScript)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "stop", unit).Run() })
	env, err := exec.Command("systemctl", "--user", "show", "-p", "Environment", "--value", unit).Output()
	if err != nil || !strings.Contains(string(env), "SAND_TICKET=PLAT-7") {
		t.Errorf("the unit's environment does not name its ticket: %q %v", env, err)
	}
}

func TestRunUnitCarriesANumericTaskKey(t *testing.T) {
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("no systemd user manager here")
	}
	dir := t.TempDir()
	unit := "sand-test-" + runID()
	c := exec.Command("sh", "-s", "--", "start", unit, dir, filepath.Join(dir, "run"), filepath.Join(dir, "lock"), "10000", "sleep", "30")
	c.Stdin = strings.NewReader(runScript)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("start refused a numeric key: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "stop", unit).Run() })
	env, _ := exec.Command("systemctl", "--user", "show", "-p", "Environment", "--value", unit).Output()
	if !strings.Contains(string(env), "SAND_TICKET=10000") {
		t.Errorf("environment %q", env)
	}
}
