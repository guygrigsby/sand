package sand

// A branch made on the box by hand, with no ticket, PR or draft, is adopted as a ticket once the
// operator says yes, so it gets what every ticket gets: the GLM audit, the peer review, its
// findings answered, and its draft PR opened by the sweep. The yes is asked once per branch, in
// a dialog, because a branch is the one thing any agent on the box can put forward, and without
// asking `up` would sign and push whatever one planted (a GLM-5.3 review, after 1f13766).

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// declinedAdoption is what the Mac records for a branch the operator said no to.
const declinedAdoption = "declined"

// adoptionRecord is what the Mac recorded for a hand-made branch: its ticket key, or declined.
// The record is filed under a name made safe for a file, which two branches can share (guy/foo,
// guy-foo), so it holds the branch it was for and answers for that branch only.
func adoptionRecord(repo, branch string) (string, bool) {
	p, err := statePath("adopted", repo, segment(branch))
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(p)
	what, recorded, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	if err != nil || recorded != branch {
		return "", false
	}
	return what, true
}

func recordAdoption(repo, branch, what string) error {
	p, err := statePath("adopted", repo, segment(branch))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(what+" "+branch+"\n"), 0o600)
}

// branchTicket is the ticket a branch works: the key its name carries, or the one the Mac
// adopted it as. The Mac's record, not anything on the box, says which branch an adoption is.
func branchTicket(cfg Config, repo, branch string) (string, bool) {
	if k, ok := ticketFromBranch(cfg.BranchPrefix, branch); ok {
		return k, true
	}
	if k, ok := adoptionRecord(repo, branch); ok && ticketKeyRe.MatchString(k) {
		return k, true
	}
	return "", false
}

// adoptBranch asks once whether to adopt a hand-made branch, and on a yes makes it a ticket: a
// task number under the run board's lock, ticket.md, the Mac's adoption and approval, and the
// agent that drafts its PR. A no is remembered, so the branch is not asked about again.
func adoptBranch(cfg Config, b boxBranch) error {
	slug, branch := b.target.Slug(), b.target.Branch
	if rec, ok := adoptionRecord(slug, branch); ok && rec == declinedAdoption {
		p, _ := statePath("adopted", slug, segment(branch))
		return fmt.Errorf("%w: you declined adopting it; to be asked again, rm %s", errNothingToDo, p)
	}
	co, err := targetCheckout(cfg, b.target)
	if err != nil {
		return err
	}
	base := flagRemote + "/" + flagBase
	out, err := remoteSh(cfg.Host, "cd -- "+remoteQuote(co.dir)+" && git rev-list --count "+remoteQuote(base)+"..HEAD").Output()
	if err != nil || strings.TrimSpace(string(out)) == "0" {
		return fmt.Errorf("%w: no commits over %s yet", errNothingToDo, base)
	}
	ok, err := askOperator(fmt.Sprintf("Adopt %s in %s as a task? It gets the GLM audit and the peer review, "+
		"its findings answered, and its draft PR opens on its own.", plainLine(branch), slug))
	if err != nil {
		return fmt.Errorf("%w: could not ask whether to adopt it: %v", errNothingToDo, err)
	}
	if !ok {
		if err := recordAdoption(slug, branch, declinedAdoption); err != nil {
			return err
		}
		return fmt.Errorf("%w: not adopted, as you said", errNothingToDo)
	}
	// Only now, on a yes: the drafting agent needs the skill on the box, and a branch declined
	// should cost nothing.
	if err := ensureRemoteSkill(cfg, io.Discard); err != nil {
		return err
	}
	key, err := nextTaskNumber(cfg, b.target)
	if err != nil {
		return err
	}
	baseCommit, err := remoteSh(cfg.Host, "cd -- "+remoteQuote(co.dir)+" && git merge-base "+remoteQuote(base)+" HEAD").Output()
	if err != nil {
		return fmt.Errorf("finding where %s left %s: %w", branch, base, err)
	}
	fm, err := yaml.Marshal(assignmentRecord{
		Key: key, Summary: branch, Source: "adopted", Agent: "local", Tier: tierSonnet,
		TierReason: "adopted from a branch made by hand", Branch: branch, Worktree: co.dir, Base: base,
		BaseCommit: strings.TrimSpace(string(baseCommit)), CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	local, err := os.MkdirTemp("", "sand-adopt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(local)
	body := "---\n" + string(fm) + "---\n\nAdopted from " + branch + ", a branch made on the box by hand. Its commits are the work.\n"
	if err := os.WriteFile(filepath.Join(local, "ticket.md"), []byte(body), 0o644); err != nil {
		return err
	}
	if err := sendDir(cfg.Host, local, b.target.ticketPath(cfg.RemoteDir, key)); err != nil {
		return err
	}
	if err := recordAdoption(slug, branch, key); err != nil {
		return err
	}
	if err := approve(slug, key); err != nil {
		return err
	}
	job, err := draftPR(cfg, b)
	if err != nil || job == nil {
		return fmt.Errorf("adopted as task %s, but its PR's draft did not start: %v", key, err)
	}
	job.run.Ticket = key
	if err := startAgent(job.run); !errors.Is(err, errStarted) {
		return err
	}
	return fmt.Errorf("%w adopted as task %s; drafting its PR, then the audit and the peer review", errStarted, key)
}

// nextTaskNumber takes the next task number on the box by the run board's rule and under its
// lock (~/.sand/task-number.lock): above ~/.sand/task-number and every numeric key in use in any
// repo, its tickets/<n>/ made before the lock is let go.
func nextTaskNumber(cfg Config, repo Target) (string, error) {
	line := "cd " + remoteQuote(cfg.RemoteDir) + " || exit 1; i=0; " +
		`until ( set -C; : > task-number.lock ) 2>/dev/null; do ` +
		`[ -n "$(find task-number.lock -mmin +1 2>/dev/null)" ] && rm -f task-number.lock; ` +
		`i=$((i+1)); [ $i -gt 300 ] && { echo "task-number.lock held for 30s" >&2; exit 1; }; sleep 0.1; done; ` +
		`n=10000; t=$(cat task-number 2>/dev/null); case $t in ''|*[!0-9]*) ;; *) [ "$t" -gt "$n" ] && n=$t ;; esac; ` +
		`for d in */*/tickets/*; do k=${d##*/}; case $k in ''|*[!0-9]*) continue ;; esac; [ "$k" -ge "$n" ] && n=$((k+1)); done; ` +
		`for k in $(cat */*/inbox/*.csv */*/inbox/*.csv.taking */*/inbox/done/*.csv */*/inbox/rejected/*.csv 2>/dev/null | sed -n 's/^\([0-9][0-9]*\),.*/\1/p'); do ` +
		`[ "$k" -ge "$n" ] && n=$((k+1)); done; ` +
		`mkdir -p ` + shellQuote(path.Join(segment(repo.Owner), segment(repo.Repo), "tickets")) + `/"$n" && ` +
		`echo $((n+1)) > task-number.tmp && mv task-number.tmp task-number; rm -f task-number.lock; echo $n`
	out, err := boxShell(cfg.Host, line).Output()
	if err != nil {
		return "", fmt.Errorf("taking a task number on %s: %w", cfg.Host, err)
	}
	n := strings.TrimSpace(string(out))
	if _, err := strconv.Atoi(n); err != nil || !ticketKeyRe.MatchString(n) {
		return "", fmt.Errorf("taking a task number on %s: got %q", cfg.Host, n)
	}
	return n, nil
}

// adoptedKey reports whether the Mac adopted some branch of repo as ticket key.
func adoptedKey(repo, key string) bool {
	p, err := statePath("adopted", repo, "x")
	if err != nil {
		return false
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(p), e.Name()))
		if what, _, _ := strings.Cut(strings.TrimSpace(string(b)), " "); what == key {
			return true
		}
	}
	return false
}
