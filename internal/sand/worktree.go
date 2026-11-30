package sand

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// worktree is a checkout and its current branch.
type worktree struct {
	dir, branch string
}

// boxWorktree returns the box directory that work on branch happens in: the linked worktree of
// the checkout at repoDir that has branch checked out, else repoDir itself. Git allows a branch
// in one worktree at a time, so the branch alone names the directory and nobody has to type a
// box path. A box that cannot answer gets repoDir: whatever runs there next talks to the same
// host and reports the failure with its own context.
func boxWorktree(host, repoDir, branch string) string {
	if host == "" || branch == "" {
		return repoDir
	}
	out, err := exec.Command(sshBin(), host, "cd -- "+remoteQuote(repoDir)+" && git worktree list --porcelain -z").Output()
	if err != nil {
		return repoDir
	}
	// The first entry is repoDir itself, kept in the form the caller gave it.
	for i, wt := range parseWorktrees(string(out)) {
		if i > 0 && wt.branch == branch {
			return wt.dir
		}
	}
	return repoDir
}

// The NUL format preserves spaces, quotes and newlines in registered paths.
func parseWorktrees(raw string) []worktree {
	var all []worktree
	var wt worktree
	for _, field := range strings.Split(raw, "\x00") {
		switch {
		case field == "":
			if wt.dir != "" {
				all = append(all, wt)
				wt = worktree{}
			}
		case strings.HasPrefix(field, "worktree "):
			wt.dir = strings.TrimPrefix(field, "worktree ")
		case strings.HasPrefix(field, "branch refs/heads/"):
			wt.branch = strings.TrimPrefix(field, "branch refs/heads/")
		}
	}
	return all
}

// signWorktree signs in the branch's local worktree or a temporary checkout, so signing
// never switches this checkout's branch or touches its uncommitted files. A branch that is
// unnamed or already checked out here is signed in place.
func signWorktree(o SignOpts) (SignResult, error) {
	if o.Branch == "" || o.Branch == currentBranch() {
		return Sign(o)
	}
	g := gitCmd{out: o.Out}
	raw, err := g.capture("worktree", "list", "--porcelain", "-z")
	if err != nil {
		return SignResult{}, err
	}
	local := ""
	for _, wt := range parseWorktrees(raw) {
		if wt.branch == o.Branch {
			local = wt.dir
			break
		}
	}
	if local == "" {
		tmp, err := os.MkdirTemp("", "sand-worktree-")
		if err != nil {
			return SignResult{}, err
		}
		local = filepath.Join(tmp, "checkout")
		if err := g.run("worktree", "add", "--quiet", "--detach", local, "HEAD"); err != nil {
			os.Remove(tmp)
			return SignResult{}, err
		}
		defer func() {
			if err := g.run("worktree", "remove", local); err != nil {
				warn(fmt.Sprintf("temporary signing worktree retained at %s: %v", local, err))
				return
			}
			os.Remove(tmp)
		}()
	}
	before, err := os.Getwd()
	if err != nil {
		return SignResult{}, err
	}
	if err := os.Chdir(local); err != nil {
		return SignResult{}, err
	}
	defer func() {
		if err := os.Chdir(before); err != nil {
			warn(fmt.Sprintf("could not return to %s: %v", before, err))
		}
	}()
	return Sign(o)
}
