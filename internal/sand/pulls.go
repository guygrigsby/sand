package sand

// A pull's replies go out on their own once its agent finishes: the Mac records every pull it
// starts, and the sweep runs up for the PR when that run has finished. Only pulls the Mac
// started count, because any agent can write thread files for any PR.

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// recordPull notes on the Mac that it started run for repo's PR.
func recordPull(repo string, pr int, run string) error {
	p, err := statePath("pulls", repo, strconv.Itoa(pr))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(run+"\n"), 0o600)
}

// pullRun is the run the Mac last started for repo's PR, if it is waiting to be posted.
func pullRun(repo string, pr int) (string, bool) {
	p, err := statePath("pulls", repo, strconv.Itoa(pr))
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(p)
	return strings.TrimSpace(string(b)), err == nil
}

// postPulls runs up once for each recorded pull of repo whose run has finished, which posts the
// replies its agent drafted. A run still going waits; one that failed is dropped, since a failed
// run is already a notice and its replies may be half written.
func postPulls(cfg Config, slug string, show func(title, msg string) error, log io.Writer) {
	dir, err := statePath("pulls", slug, "0")
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range entries {
		pr, err := strconv.Atoi(e.Name())
		if err != nil || pr <= 0 {
			continue
		}
		run, _ := pullRun(slug, pr)
		if !runIDRe.MatchString(run) {
			os.Remove(filepath.Join(filepath.Dir(dir), e.Name()))
			continue
		}
		end := path.Join(cfg.RemoteDir, slug, "runs", run, "end.md")
		out, err := readBox(cfg, "sed -n '2,/^---$/s/^outcome: //p' "+remoteQuote(end)+" 2>/dev/null; true")
		if err != nil {
			fmt.Fprintf(log, "%s#%d: reading its run: %v\n", slug, pr, err)
			continue
		}
		switch strings.TrimSpace(out) {
		case "":
			continue // still working; its end starts a sweep
		case "finished":
			checkout, err := checkoutFor(cfg, slug)
			if err != nil {
				fmt.Fprintf(log, "%s#%d: %v\n", slug, pr, err)
				continue
			}
			if err := upPR(checkout, pr); err != nil {
				show(slug, fmt.Sprintf("#%d: its agent finished, but posting its replies failed; `sand up %d` says why", pr, pr))
			} else {
				show(slug, fmt.Sprintf("#%d: its agent finished and its replies are posted", pr))
			}
		}
		os.Remove(filepath.Join(filepath.Dir(dir), e.Name()))
	}
}

// upPR is up for one PR in its checkout: sign, push, verify, then post the drafted replies.
var upPR = func(dir string, pr int) error {
	_, err := runSand(dir, "up", strconv.Itoa(pr), "--yes")
	return err
}
