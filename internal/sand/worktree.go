package sand

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// worktree is a checkout and its current branch.
type worktree struct {
	dir, branch string
	head        string // the commit it has out
}

// boxCheckout is the box directory work on one branch happens in.
type boxCheckout struct {
	dir    string
	linked bool // a linked worktree, not the repo's primary checkout
}

// lock is the agent lock for the checkout. The primary checkout keeps the per-repo name it has
// always had, because every branch with no worktree of its own resolves to that one tree. A
// linked worktree is its own tree, so its agent runs alongside the others; git reports its path
// absolute, so one tree cannot get two names.
func (c boxCheckout) lock(remoteDir, repo string) string {
	if !c.linked {
		return agentLock(remoteDir, repo)
	}
	return path.Join(remoteDir, "locks", segment(repo)+"@"+segment(c.dir)+".lock")
}

// sshBackoff spaces the retries of a box lookup ssh could not connect for. A var so a test
// need not wait it out.
var sshBackoff = []time.Duration{time.Second, 3 * time.Second, 9 * time.Second}

// boxCheckouts lists every checkout of the repo at repoDir on the box, primary first and in the
// form the caller gave it. ssh exits 255 when it never reached the box, the one failure a
// retry can fix; anything else is the box answering, and it answers the same way twice.
func boxCheckouts(host, repoDir string) ([]worktree, error) {
	list := func() ([]byte, error) {
		return remoteSh(host, "cd -- "+remoteQuote(repoDir)+" && git worktree list --porcelain -z").Output()
	}
	out, err := list()
	for _, wait := range sshBackoff {
		if err == nil || exitCode(err) != 255 {
			break
		}
		time.Sleep(wait)
		out, err = list()
	}
	if exitCode(err) == 255 {
		return nil, fmt.Errorf("%s %w after %d tries, so there is no way to tell which branches are on it: "+
			"%v\n  ssh %s true    fails the same way; fix that (network, VPN, ~/.ssh/config) and run this again",
			host, errBoxUnreachable, len(sshBackoff)+1, err, host)
	}
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return nil, fmt.Errorf("no git checkout at %s:%s (%s)\n  clone the repo there on the box, or pass "+
			"--repo-dir <its path on the box>", host, repoDir, cmp.Or(stderr, err.Error()))
	}
	all := parseWorktrees(string(out))
	if len(all) > 0 {
		all[0].dir = repoDir
	}
	return all, nil
}

// errBoxUnreachable is ssh never reaching the box, as opposed to the box answering.
var errBoxUnreachable = errors.New("did not answer over ssh")

// boxWorktree returns the box checkout that work on branch happens in: the linked worktree of
// the checkout at repoDir that has branch checked out, else repoDir itself. Git allows a branch
// in one worktree at a time, so the branch alone names the directory and nobody has to type a
// box path. A box that answers without a usable list gets repoDir: whatever runs there next
// reports the failure with its own context. A box that never answered is an error, because
// repoDir has some other branch out, and an agent sent there would work on that one.
func boxWorktree(host, repoDir, branch string) (boxCheckout, error) {
	primary := boxCheckout{dir: repoDir}
	if host == "" || branch == "" {
		return primary, nil
	}
	all, err := boxCheckouts(host, repoDir)
	if errors.Is(err, errBoxUnreachable) {
		return primary, err
	}
	for i, wt := range all {
		if i > 0 && wt.branch == branch {
			return boxCheckout{dir: wt.dir, linked: true}, nil
		}
	}
	return primary, nil
}

// The NUL format preserves spaces, quotes and newlines in registered paths.
func parseWorktrees(raw string) []worktree {
	var all []worktree
	var wt worktree
	for field := range strings.SplitSeq(raw, "\x00") {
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
		case strings.HasPrefix(field, "HEAD "):
			wt.head = strings.TrimPrefix(field, "HEAD ")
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
