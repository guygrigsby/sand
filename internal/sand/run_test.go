package sand

import (
	"bytes"
	"errors"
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

// lockedBuffer is a bytes.Buffer two goroutines can write: ssh's stdout and its stderr.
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

// runToEnd starts r and waits for its end, which end.sh records: nothing follows a run any more.
func runToEnd(t *testing.T, r AgentRun) string {
	t.Helper()
	if err := startAgent(r); !errors.Is(err, errStarted) {
		t.Fatalf("start: %v\n%s", err, r.Out)
	}
	waitFor(t, filepath.Join(r.RunDir, "end.md"))
	return read(t, filepath.Join(r.RunDir, "end.md"))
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
	end := runToEnd(t, r)
	rec := read(t, filepath.Join(r.RunDir, "run.md"))
	for _, want := range []string{"kind: review", "session: 11111111-2222-4333-8444-555555555555", "unit: " + r.Unit, "the prompt"} {
		if !strings.Contains(rec, want) {
			t.Errorf("run.md missing %q:\n%s", want, rec)
		}
	}
	if !strings.Contains(end, "outcome: finished") {
		t.Errorf("end.md:\n%s", end)
	}
	if log := read(t, filepath.Join(r.RunDir, "log")); !strings.Contains(log, "in "+r.Dir) {
		t.Errorf("log:\n%s", log)
	}
}

func TestRunStoppedIsRecordedAsStopped(t *testing.T) {
	r := testRun(t, "sh", "-c", "sleep 30") // the prompt lands in $0
	go func() {
		waitFor(t, filepath.Join(os.Getenv("FAKE_SYSTEMD"), r.Unit, "child"))
		_ = exec.Command("systemctl", "--user", "stop", r.Unit).Run()
	}()
	if end := runToEnd(t, r); !strings.Contains(end, "outcome: stopped") {
		t.Errorf("end.md:\n%s", end)
	}
}

func TestRunRecordsTheHarnessStatus(t *testing.T) {
	r := testRun(t, "sh", "-c", "exit 7")
	if end := runToEnd(t, r); !strings.Contains(end, "outcome: failed") || !strings.Contains(end, "exit_code: 7") {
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
	waitFor(t, filepath.Join(run, "end.md"))
	if log := read(t, filepath.Join(run, "log")); !strings.Contains(log, "real") {
		t.Errorf("log: %q", log)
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
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nshift\ncase \"$*\" in *start*) exit 255 ;; esac\nexec $(command -v zsh >/dev/null && echo zsh -f || echo /bin/sh) -c \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	err := startAgent(r)
	if err == nil || errors.Is(err, errStarted) || strings.Contains(err.Error(), "keeps running") {
		t.Fatalf("want a not-started error, got %v", err)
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

// A command that starts agents returns once they are started: the run board and watch follow
// them, and the operator's terminal is not held for an hour of agent work.
func TestStartingAgentsDoesNotWaitForThem(t *testing.T) {
	r := testRun(t, "sh", "-c", `while [ ! -e "$0" ]; do sleep 0.1; done`, filepath.Join(t.TempDir(), "release"))
	release := r.Command[3]
	t.Cleanup(func() { os.WriteFile(release, nil, 0o644) })
	job := &agentJob{label: "o/r#1", run: r}
	done := make(chan []error, 1)
	go func() { done <- runAgents(Config{Host: "box"}, []*agentJob{job}) }()
	select {
	case errs := <-done:
		if len(errs) != 1 || errs[0] != nil && !errors.Is(errs[0], errStarted) {
			t.Errorf("errs %v", errs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runAgents waited for the agent to finish")
	}
	if _, err := os.Stat(filepath.Join(r.RunDir, "end.md")); err == nil {
		t.Error("the agent ended before it was released")
	}
}

// waitForRuns waits until every run started under base has ended: a command returns as soon as
// its agents are started, and a test that reads what they wrote has to wait for them.
func waitForRuns(t *testing.T, base string) {
	t.Helper()
	for range 200 {
		runs, _ := filepath.Glob(filepath.Join(base, "*", "*", "runs", "*", "run.md"))
		ended, _ := filepath.Glob(filepath.Join(base, "*", "*", "runs", "*", "end.md"))
		if len(runs) > 0 && len(ended) == len(runs) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("runs under %s never all ended", base)
}
