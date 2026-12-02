package sand

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var branchWord = regexp.MustCompile(`[^a-z0-9]+`)

func (t Target) issuePath(base string) string {
	return path.Join(base, segment(t.Owner), segment(t.Repo), fmt.Sprintf("issue-%d", t.Number))
}

func (t Target) prDraftPath(base string) string {
	if t.Ticket != "" {
		return t.ticketPath(base, t.Ticket)
	}
	if t.Number > 0 {
		return t.issuePath(base)
	}
	return path.Join(base, segment(t.Owner), segment(t.Repo), "pr-draft", branchPath(t.Branch))
}

// branchSlug is a title as the tail of a branch name: lowercase words joined by dashes, or
// fallback when nothing is left.
func branchSlug(title, fallback string) string {
	return cmp.Or(strings.Trim(branchWord.ReplaceAllString(strings.ToLower(title), "-"), "-"), fallback)
}

// issueNumberFromBranch takes the issue number out of `<prefix>/<n>-<title>`, a branch made by
// hand for a GitHub issue. The prefix is config rather than the `guy/` it was compiled with,
// because a compiled-in one names a coworker's branch after somebody else.
func issueNumberFromBranch(prefix, branch string) (int, bool) {
	rest, ok := strings.CutPrefix(branch, branchPrefix(prefix))
	if !ok {
		return 0, false
	}
	n, title, ok := strings.Cut(rest, "-")
	if !ok || title == "" {
		return 0, false
	}
	number, err := strconv.Atoi(n)
	return number, err == nil && number > 0
}

// branchPrefix is the prefix as it appears in a branch name: with its slash. Empty is not a
// branch shape anymore; requireBranchPrefix is where unset config is refused.
func branchPrefix(prefix string) string {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return ""
	}
	return prefix + "/"
}

func requireBranchPrefix(cfg Config) error {
	if branchPrefix(cfg.BranchPrefix) == "" {
		return fmt.Errorf("no branch_prefix: run `sand config init`, or set it with `sand config set branch_prefix <yours>`")
	}
	return nil
}

// draftTarget is the PR a branch with none would open. A branch named for an issue takes its
// number, which is where its draft lives and what its title falls back to. Without a prefix
// configured no branch is an issue's, which costs a branch named for one only that fallback.
func draftTarget(cfg Config, b boxBranch) (Target, error) {
	t := b.target
	if cfg.BranchPrefix == "" {
		return t, nil
	}
	if key, ok := ticketFromBranch(cfg.BranchPrefix, t.Branch); ok {
		t.Ticket = key
		return t, nil
	}
	number, ok := issueNumberFromBranch(cfg.BranchPrefix, t.Branch)
	if !ok {
		return t, nil
	}
	is, err := fetchIssue(number)
	if err != nil {
		return Target{}, err
	}
	t.Number, t.Title, t.URL = number, is.Title, is.URL
	return t, nil
}

type prDraft struct {
	Title string
	Body  []byte
}

func clearPRDraft(cfg Config, target Target) error {
	dir := target.prDraftPath(cfg.RemoteDir)
	remote := fmt.Sprintf("rm -f -- %s %s",
		remoteQuote(path.Join(dir, "pr-title.txt")),
		remoteQuote(path.Join(dir, "pr-description.md")))
	if out, err := remoteSh(cfg.Host, remote).CombinedOutput(); err != nil {
		return fmt.Errorf("clearing the old PR draft on %s: %w: %s", cfg.Host, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func loadPRDraft(cfg Config, target Target, requireTitle bool) (prDraft, error) {
	remote := target.prDraftPath(cfg.RemoteDir)
	dir, err := fetchDir(cfg.Host, remote)
	if err != nil {
		return prDraft{}, err
	}
	defer os.RemoveAll(dir)
	body, err := os.ReadFile(filepath.Join(dir, "pr-description.md"))
	if err != nil || strings.TrimSpace(string(body)) == "" {
		return prDraft{}, fmt.Errorf("%w: no PR draft at %s:%s; `sand pr create` drafts one", errNoDraft, cfg.Host, remote)
	}
	title := target.Title
	if b, titleErr := os.ReadFile(filepath.Join(dir, "pr-title.txt")); titleErr == nil {
		title = strings.TrimSpace(string(b))
	} else if requireTitle || !os.IsNotExist(titleErr) {
		return prDraft{}, fmt.Errorf("reading %s:%s/pr-title.txt: %w", cfg.Host, remote, titleErr)
	}
	if title == "" || strings.ContainsAny(title, "\r\n") {
		return prDraft{}, fmt.Errorf("%s:%s/pr-title.txt must contain one non-empty line", cfg.Host, remote)
	}
	return prDraft{Title: title, Body: body}, nil
}

func createPullRequest(target Target, description []byte) (Target, error) {
	f, err := os.CreateTemp("", "sand-pr-description-*.md")
	if err != nil {
		return Target{}, err
	}
	body := f.Name()
	defer os.Remove(body)
	if _, err := f.Write(description); err != nil {
		f.Close()
		return Target{}, err
	}
	if err := f.Close(); err != nil {
		return Target{}, err
	}
	args := []string{"pr", "create", "--repo", target.Slug(), "--head", target.Branch, "--base", flagBase,
		"--title", target.Title, "--body-file", body}
	// Every PR sand opens is a draft, which asks nobody for review until the operator has read it.
	args = append(args, "--draft")
	url, err := gh(args...)
	if err != nil {
		return Target{}, err
	}
	created, err := ResolveTarget(strings.TrimSpace(url))
	if err != nil {
		return Target{}, err
	}
	if err := created.LoadURL(); err != nil {
		return Target{}, err
	}
	return created, nil
}

// errNoDraft is a branch with no PR draft written yet: nothing to open, and for a branch with no
// ticket, something up can start an agent to write.
var errNoDraft = fmt.Errorf("%w", errNothingToDo)
