package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dispatchBox lays out one assignment, PLAT-1 worked by shedu, whose work run has ended, and a
// stand-in harness that records its arguments and answers with a result event.
func dispatchBox(t *testing.T) (base, worktree, calls string) {
	t.Helper()
	base, _ = harness(t)
	worktree = t.TempDir()
	repo := filepath.Join(base, "o", "r")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, "tickets", "PLAT-1", "ticket.md"),
		"---\nkey: PLAT-1\nagent: shedu\ntier: sonnet\nworktree: "+worktree+"\n---\n")
	write(filepath.Join(repo, "runs", "20261201-100000-aaaaaa", "run.md"),
		"---\nkind: work\nsession: 11111111-1111-4111-8111-111111111111\nticket: PLAT-1\n---\n")
	write(filepath.Join(repo, "runs", "20261201-100000-aaaaaa", "end.md"), "---\noutcome: finished\nexit_code: 0\n---\n")
	calls = filepath.Join(t.TempDir(), "calls")
	fake := filepath.Join(t.TempDir(), "harness")
	write(fake, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+calls+"\n"+
		`printf '{"type":"result","result":"Use the existing dialer, it already refuses."}\n'`+"\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	saved := dispatchHarness
	dispatchHarness = []string{fake}
	t.Cleanup(func() { dispatchHarness = saved })
	return base, worktree, calls
}

func helpRequest(t *testing.T, base, id, body string) string {
	t.Helper()
	d := filepath.Join(base, "o", "r", "help", id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "request.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// waitForEnd waits for the run that a marker file names to record its end.
func waitForEnd(t *testing.T, base, marker string) {
	t.Helper()
	id := strings.TrimSpace(strings.TrimPrefix(frontMatterValue(read(t, marker), "run"), ""))
	waitFor(t, filepath.Join(base, "o", "r", "runs", id, "end.md"))
}

// A help request gets an agent of the asked tier, read-only in the requester's worktree. Its
// answer becomes response.md and the requester's own session resumes with it.
func TestDispatchAnswersAHelpRequestAndResumesTheRequester(t *testing.T) {
	base, _, calls := dispatchBox(t)
	req := helpRequest(t, base, "shedu-1", "---\nfrom: shedu\nto: opus\nticket: PLAT-1\n---\n\nHow do I refuse outbound calls?\n")

	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	helper := read(t, filepath.Join(req, "helper.md"))
	if !strings.Contains(helper, "helper: marid") {
		t.Errorf("the first opus agent should help:\n%s", helper)
	}
	waitForEnd(t, base, filepath.Join(req, "helper.md"))
	first := read(t, calls)
	for _, want := range []string{"--model opus", "--allowedTools", "--disallowedTools Edit,Write,NotebookEdit", "How do I refuse outbound calls?"} {
		if !strings.Contains(first, want) {
			t.Errorf("the helper was not started with %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "bypassPermissions") {
		t.Errorf("a helper must not bypass permissions:\n%s", first)
	}

	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatalf("second dispatch: %v", err)
	}
	if resp := read(t, filepath.Join(req, "response.md")); !strings.Contains(resp, "Use the existing dialer") {
		t.Errorf("response.md:\n%s", resp)
	}
	waitForEnd(t, base, filepath.Join(req, "resumed.md"))
	all := read(t, calls)
	if !strings.Contains(all, "--resume 11111111-1111-4111-8111-111111111111") || !strings.Contains(all, "--model sonnet") {
		t.Errorf("the requester's session was not resumed at its tier:\n%s", all)
	}
	// A third dispatch has nothing left to do for this request.
	before := all
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if read(t, calls) != before {
		t.Error("dispatch repeated a step it had already taken")
	}
}

// A request naming an agent that is not on the roster, or asking itself, gets an answer saying
// so, and the requester resumes with that.
func TestDispatchAnswersABadRequestWithWhy(t *testing.T) {
	base, _, _ := dispatchBox(t)
	req := helpRequest(t, base, "shedu-2", "---\nfrom: shedu\nto: gandalf\nticket: PLAT-1\n---\n\nHelp?\n")
	if err := Dispatch(base, os.Stdout); err != nil {
		t.Fatal(err)
	}
	if resp := read(t, filepath.Join(req, "response.md")); !strings.Contains(resp, "gandalf") {
		t.Errorf("response.md:\n%s", resp)
	}
}

// Any run ending starts a dispatch, so nothing waits on a clock or on the Mac.
func TestARunEndingStartsADispatch(t *testing.T) {
	r := testRun(t, "sh", "-c", "true")
	bin := filepath.Join(os.Getenv("HOME"), ".sand", "bin", "sand")
	marker := filepath.Join(t.TempDir(), "dispatched")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RunAgent(r); err != nil {
		t.Fatal(err)
	}
	waitFor(t, marker)
	if got := read(t, marker); !strings.Contains(got, "box dispatch --remote-dir "+filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(r.RunDir))))) {
		t.Errorf("dispatch started with %q", got)
	}
}
