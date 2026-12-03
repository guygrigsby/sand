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

// postTries is how many sweeps try to post one pull before it is left to `sand up`.
const postTries = 3

// recordPull notes on the Mac that it started run for repo's PR.
func recordPull(repo string, pr int, run string) error { return writePull(repo, pr, run, 0) }

func writePull(repo string, pr int, run string, tries int) error {
	p, err := statePath("pulls", repo, strconv.Itoa(pr))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, fmt.Appendf(nil, "%s %d\n", run, tries), 0o600)
}

// pullRun is the run the Mac last started for repo's PR, if it is waiting to be posted.
func pullRun(repo string, pr int) (string, bool) {
	run, _, ok := pullRecord(repo, pr)
	return run, ok
}

// pullRecord is a pull's run and how many posts of it have failed.
func pullRecord(repo string, pr int) (string, int, bool) {
	p, err := statePath("pulls", repo, strconv.Itoa(pr))
	if err != nil {
		return "", 0, false
	}
	b, err := os.ReadFile(p)
	f := strings.Fields(string(b))
	if err != nil || len(f) == 0 {
		return "", 0, false
	}
	tries := 0
	if len(f) > 1 {
		tries, _ = strconv.Atoi(f[1])
	}
	return f[0], tries, true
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
		run, tries, _ := pullRecord(slug, pr)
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
				if tries+1 < postTries {
					writePull(slug, pr, run, tries+1) // the next sweep tries again
					continue
				}
				show(slug, fmt.Sprintf("#%d: its agent finished, but posting its replies failed %d times; `sand up %d` says why", pr, postTries, pr))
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
