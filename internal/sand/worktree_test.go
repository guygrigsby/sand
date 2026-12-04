package sand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// boxWithTopicWorktree is a box whose primary checkout is on feature with topic in a linked
// worktree, reachable at both ~/projects/r (the GitHub name) and ~/projects/repo (this
// checkout's name) through an ssh that starts in the login home the way the real one does.
func boxWithTopicWorktree(t *testing.T, dir string) (box, worktree string) {
	t.Helper()
	box = boxWorkingCheckout(t, dir, "feature")
	worktree = filepath.Join(t.TempDir(), "topic's worktree")
	mustRun(t, box, "git", "worktree", "add", "-b", "topic", worktree)
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"r", "repo"} {
		if err := os.Symlink(box, filepath.Join(home, "projects", name)); err != nil {
			t.Fatal(err)
		}
	}
	ssh := filepath.Join(t.TempDir(), "ssh-login-home")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nshift\ncd \"$HOME\" || exit 1\nexec $(command -v zsh >/dev/null && echo zsh -f || echo /bin/sh) -c \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAND_SSH", ssh)
	mustRun(t, dir, "git", "config", "url."+worktree+".insteadOf", "box:"+worktree)
	return box, worktree
}

func TestBoxWorktreeFindsTheBranch(t *testing.T) {
	dir, _ := signRepo(t)
	harness(t)
	_, worktree := boxWithTopicWorktree(t, dir)
	for branch, want := range map[string]string{
		"topic":   worktree,
		"feature": "projects/repo", // on the primary checkout
		"nowhere": "projects/repo",
		"":        "projects/repo",
	} {
		if got, _ := boxWorktree("box", "projects/repo", branch); got.dir != want {
			t.Errorf("boxWorktree(%q) = %q, want %q", branch, got.dir, want)
		}
	}
	t.Setenv("SAND_SSH", "false")
	if got, _ := boxWorktree("box", "projects/repo", "topic"); got.dir != "projects/repo" {
		t.Errorf("unanswering box gave %q, want the primary checkout", got.dir)
	}
}

func TestPullRunsAgentInTheBranchWorktree(t *testing.T) {
	for _, command := range []string{"comments", "ci"} {
		t.Run(command, func(t *testing.T) {
			dir, _ := signRepo(t)
			base, _ := harness(t)
			box, worktree := boxWithTopicWorktree(t, dir)
			agent := filepath.Join(t.TempDir(), "agent")
			cwd := filepath.Join(t.TempDir(), "cwd")
			t.Setenv("WORKTREE_CWD", cwd)
			if err := os.WriteFile(agent, []byte("#!/bin/sh\npwd > \"$WORKTREE_CWD\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			c := root()
			c.SetArgs([]string{command, "pull", "42", "--host", "box", "--remote-dir", base, "--agent", agent})
			if err := c.Execute(); err != nil {
				t.Fatal(err)
			}
			waitForRuns(t, base)
			if got := strings.TrimSpace(read(t, cwd)); got != worktree {
				t.Fatalf("agent ran in %q, want %q", got, worktree)
			}
			if currentBranch() != "feature" || mustRun(t, box, "git", "branch", "--show-current") != "feature" {
				t.Fatal("pull switched a primary checkout")
			}
		})
	}
}

func TestSignReturnsHistoryToTheBranchWorktree(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{false: "temporary local worktree", true: "existing local worktree"}[local], func(t *testing.T) {
			testWorktreeSign(t, local)
		})
	}
}

func testWorktreeSign(t *testing.T, local bool) {
	t.Helper()
	dir, remote := signRepo(t)
	harness(t)
	box, worktree := boxWithTopicWorktree(t, dir)
	localWorktree := ""
	if local {
		localWorktree = filepath.Join(t.TempDir(), "local topic")
		mustRun(t, dir, "git", "worktree", "add", "-b", "topic", localWorktree)
	}
	localBefore := mustRun(t, dir, "git", "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("local edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"user.name", "Box Agent"}, {"user.email", "sand@example.invalid"}} {
		mustRun(t, box, "git", "config", kv[0], kv[1])
	}
	commit(t, worktree, "box.txt", "from box\n", "topic: from box")
	before := mustRun(t, box, "git", "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(box, "a.txt"), []byte("box edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := root()
	c.SetArgs([]string{"sign", "topic", "--host", "box", "--yes", "--push"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	head := mustRun(t, dir, "git", "rev-parse", "topic")
	if got := mustRun(t, remote, "git", "rev-parse", "topic"); got != head {
		t.Fatal("remote did not receive worktree branch")
	}
	if got := mustRun(t, worktree, "git", "rev-parse", "HEAD"); got != head {
		t.Fatal("sandbox worktree did not receive signed HEAD")
	}
	if got := mustRun(t, worktree, "git", "status", "--porcelain"); got != "" {
		t.Fatalf("sandbox worktree index was left behind: %s", got)
	}
	if mustRun(t, box, "git", "rev-parse", "HEAD") != before || read(t, filepath.Join(box, "a.txt")) != "box edits\n" {
		t.Fatal("sandbox primary checkout changed")
	}
	if currentBranch() != "feature" || mustRun(t, dir, "git", "rev-parse", "HEAD") != localBefore || read(t, filepath.Join(dir, "a.txt")) != "local edits\n" {
		t.Fatal("local primary checkout changed")
	}
	if local && (mustRun(t, localWorktree, "git", "rev-parse", "HEAD") != head || read(t, filepath.Join(localWorktree, "box.txt")) != "from box\n") {
		t.Fatal("existing local worktree did not receive the imported and signed commits")
	}
	wantWorktrees := 1
	if local {
		wantWorktrees++
	}
	if got := strings.Count(mustRun(t, dir, "git", "worktree", "list", "--porcelain"), "worktree "); got != wantWorktrees {
		t.Fatalf("temporary worktree was not removed: %d worktrees remain", got)
	}
	if got := mustRun(t, worktree, "git", "cat-file", "commit", "HEAD"); !strings.Contains(got, "gpgsig ") {
		t.Fatal("worktree HEAD was not signed")
	}
}

func TestUpPublishesTheBranchWorktree(t *testing.T) {
	for _, args := range [][]string{{"up", "--yes"}, {"push", "--yes"}, {"comments", "push"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir, remote := signRepo(t)
			base, log := harness(t)
			_, worktree := boxWithTopicWorktree(t, dir)
			common := []string{"42", "--host", "box", "--remote-dir", base}
			pull := root()
			pull.SetArgs(append([]string{"comments", "pull", "--no-agent"}, common...))
			if err := pull.Execute(); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(base, "o", "r", "pr-42", "c-2043881.md")
			if err := os.WriteFile(file, []byte(read(t, file)+"\nFixed in the topic worktree.\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			c := root()
			c.SetArgs(append(args, common...))
			if err := c.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := read(t, log); !strings.Contains(got, "repos/o/r/pulls/42/comments/2043881/replies") {
				t.Fatalf("wrong PR for reply:\n%s", got)
			}
			if !strings.Contains(read(t, file), "status: sent") {
				t.Fatal("reply was not marked sent")
			}
			if args[0] != "comments" && mustRun(t, remote, "git", "rev-parse", "topic") != mustRun(t, worktree, "git", "rev-parse", "HEAD") {
				t.Fatal("push did not publish and realign the topic worktree")
			}
			if currentBranch() != "feature" {
				t.Fatal("push switched the primary checkout")
			}
		})
	}
}
