package sand

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var (
	flagHost        string
	flagRemoteDir   string
	flagPR          string
	flagTicket      string
	flagMergeOf     string
	flagOpenOnly    bool
	flagDryRun      bool
	flagAll         bool
	flagRemote      string
	flagBase        string
	flagYes         bool
	flagOtherAuth   bool
	flagPush        bool
	flagAgent       string
	flagNoAgent     bool
	flagRepoDir     string
	flagLogLines    int
	flagSkillRemote bool
	flagInbox       bool
	flagDialog      bool
)

// betweenPosts is a base courtesy delay between reply POSTs. The replies endpoint sends
// notifications and is the documented way to trip GitHub's secondary rate limits, so
// replies go out one at a time, slowly, whatever else the tool parallelises.
var betweenPosts = time.Second

func Execute() {
	if err := root().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "sand:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	c := &cobra.Command{
		Use:   "sand",
		Short: "Development helper for the sandbox box",
		Long: "sand runs on the Mac and ferries work to and from the sandbox.\n\n" +
			"`sand issue create` publishes an agent-drafted issue, and `sand new` starts one on the box.\n" +
			"`sand comments pull` puts PR review\n" +
			"threads there for an agent, and `sand up` signs and publishes its work.",
		Version: Version(),
		// Execute prints the error itself, prefixed; cobra printing it too says it twice.
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	c.PersistentFlags().StringVar(&flagHost, "host", "", "sandbox ssh alias or user@host (overrides config)")
	c.PersistentFlags().StringVar(&flagRemoteDir, "remote-dir", "", "base dir on the sandbox (overrides config)")
	c.AddCommand(boxCmd(), watchCmd(), ciCmd(), cleanupCmd(), dispatchCmd(), pullCmd(), commentsCmd(), configCmd(), initCmd(), issueCmd(), newCmd(), prCmd(), shotCmd(),
		signCmd(), skillCmd(), statusCmd(), upCmd())
	return c
}

// initCmd is the whole setup, and the only command a new Mac needs to be told about. `sand
// config init` is still there and still writes only the file, which is what a script wants;
// this is what a person wants.
func initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Set this Mac up: ask for the config, then check and fix what is left",
		Long: "Asks for every config key, showing what an empty answer keeps, writes the file,\n" +
			"then checks everything else the loop needs and says what is missing with the\n" +
			"command that fixes it:\n\n" +
			"  gh        installed and authenticated, since it holds the only GitHub credential\n" +
			"  signing   a key configured here, and the same key on your GitHub account\n" +
			"  repo      this checkout has the remote signing pushes to\n" +
			"  box       ssh answers, its checkout is readable, and the skill is installed there\n\n" +
			"It writes two things: this Mac's config file, and the skill on the box. Everything\n" +
			"else it reports. Re-running keeps every answer and re-checks the rest.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return Init(InitOpts{Host: flagHost, In: cmd.InOrStdin(), Out: cmd.OutOrStdout()})
		},
	}
}

func shotCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "shot [file]",
		Aliases: []string{"screenshot"},
		Short:   "Grab a screenshot and put it on the sandbox",
		Long: "Runs the interactive crop (screencapture -i, the cmd-shift-4 selection), sends the\n" +
			"image to <remote-dir>/" + shotDir + "/ on the box and copies that path to the clipboard,\n" +
			"so it can be pasted straight into a prompt for an agent running there.\n\n" +
			"With a file argument it sends that file instead of capturing, which is also how it\n" +
			"works anywhere there is no screen to grab.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := Resolve(flagHost, flagRemoteDir)
			if err != nil {
				return err
			}
			file := ""
			if len(args) > 0 {
				file = args[0]
			}
			return Shot(cfg, file, flagDryRun, cmd.OutOrStdout())
		},
	}
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "say what would be sent, send nothing")
	return c
}

func newCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "new [tickets.csv]",
		Short: "Give Jira tickets and one-off tasks to named agents on the box, all at once",
		Long: "Reads tickets from a Jira CSV export (Issue key, Summary, Description, by header\n" +
			"name), or asks for one at the prompt. Each gets a worktree on the box at\n" +
			"~/projects/<repo>-worktrees/<key>, a branch <prefix>/<key>-<summary>, a\n" +
			"tickets/<key>/ticket.md and an agent named after a creature of Daevabad. Then every\n" +
			"agent starts at once, each as a unit on the box, writing a PR description when it\n" +
			"is done. `sand up` opens those as draft PRs. A key already assigned is skipped.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runNew(args, cmd.InOrStdin())
		},
	}
	c.Flags().StringVar(&flagRemote, "remote", "origin", "remote to branch from")
	c.Flags().StringVar(&flagBase, "base", "main", "base branch")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be created, change nothing")
	c.Flags().StringVar(&flagAgent, "agent", "", "run this command on the box instead of the configured harness")
	c.Flags().StringVar(&flagRepoDir, "repo-dir", "", "repo checkout on the box (default ~/projects/<repo>)")
	c.Flags().BoolVar(&flagInbox, "inbox", false, "take the CSVs waiting in every repo's inbox on the box, asking about each")
	c.Flags().BoolVar(&flagDialog, "dialog", false, "ask in a macOS dialog, not the terminal: how sand watch runs it")
	return c
}

func issueCmd() *cobra.Command {
	c := &cobra.Command{Use: "issue", Short: "Work with issues"}
	c.AddCommand(issueCreateCmd())
	return c
}

func issueCreateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "create [brief]",
		Short: "Open an issue drafted by a sandbox agent",
		Long: "Reads issue.md written by an agent on the sandbox and opens it through gh on this\n" +
			"Mac. With a brief, starts the configured agent to write that draft first. Without one,\n" +
			"publishes the draft from an existing agent conversation.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIssueCreate(strings.Join(args, " "))
		},
	}
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "validate or preview the draft, create nothing")
	c.Flags().StringVar(&flagAgent, "agent", "", "agent command to run on the sandbox for this draft")
	c.Flags().StringVar(&flagRepoDir, "repo-dir", "", "repo checkout on the sandbox (default ~/projects/<repo>)")
	return c
}

func prCmd() *cobra.Command {
	c := &cobra.Command{Use: "pr", Short: "Work with pull requests"}
	c.AddCommand(prCreateCmd(), prReviewCmd())
	return c
}

func prReviewCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "review [pr-number|pr-url]",
		Short: "Start a pending review from comments drafted on the sandbox",
		Long: "Reads branch-scoped review comment files written by an agent on the sandbox,\n" +
			"validates them against the PR head, and creates one pending GitHub review. The\n" +
			"review is left unsubmitted so its comments can be checked and edited on GitHub.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runPRReview(args, cmd.OutOrStdout()) },
	}
	c.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "validate and print the comments, create no review")
	return c
}

func prCreateCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "create",
		Short: "Have a sandbox agent draft a PR for every box branch without one",
		Long: "Starts an agent in the box checkout of every branch that has commits over the base\n" +
			"and no open PR, all at once, each writing pr-title.txt and pr-description.md. It\n" +
			"opens nothing: read the drafts, delete any branch's you do not want opened, then\n" +
			"`sand up` opens a PR for each draft left. A branch that already has a draft keeps it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPRCreate(cmd)
		},
	}
	c.Flags().StringVar(&flagRemote, "remote", "origin", "remote to compare against and push to")
	c.Flags().StringVar(&flagBase, "base", "main", "base branch on that remote")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would run, change nothing anywhere")
	c.Flags().StringVar(&flagAgent, "agent", "", "agent command to run on the sandbox for this draft")
	c.Flags().StringVar(&flagRepoDir, "repo-dir", "", "repo checkout on the sandbox (default ~/projects/<repo>)")
	return c
}

func runPRCreate(cmd *cobra.Command) error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	branches, err := boxBranches(cfg)
	if err != nil {
		return err
	}
	var without []boxBranch
	for _, b := range branches {
		if !b.hasPR && !b.main {
			without = append(without, b)
		}
	}
	return runAgentsFor(cfg, without, draftPR)
}

// draftPR readies the agent that writes the branch's PR title and description. It leaves an
// existing draft alone, since it may have been edited, and skips a branch with nothing to
// describe yet, since `up` would then open a PR with no commits.
func draftPR(cfg Config, b boxBranch) (*agentJob, error) {
	target, err := draftTarget(cfg, b)
	if err != nil {
		return nil, err
	}
	draftDir := target.prDraftPath(cfg.RemoteDir)
	// Only a missing draft is redrafted. One that cannot be read may be one the operator edited,
	// and redrafting starts by clearing it.
	switch _, err := loadPRDraft(cfg, target, true); {
	case err == nil:
		return nil, fmt.Errorf("%w: a draft is already at %s:%s; `sand up` opens it, or delete it there to draft again",
			errNothingToDo, cfg.Host, draftDir)
	case !errors.Is(err, errNothingToDo):
		return nil, fmt.Errorf("%w\n  fix the draft there, or delete it to draft again", err)
	}
	co, err := targetCheckout(cfg, target)
	if err != nil {
		return nil, err
	}
	base := flagRemote + "/" + flagBase
	out, err := remoteSh(cfg.Host, "cd -- "+remoteQuote(co.dir)+" && git rev-list --count "+
		remoteQuote(base)+"..HEAD").Output()
	if err != nil {
		return nil, fmt.Errorf("cannot count the commits %s:%s has over %s, so no draft was started: %v\n"+
			"  on the box: git -C %s fetch %s", cfg.Host, co.dir, base, err, co.dir, flagRemote)
	}
	if strings.TrimSpace(string(out)) == "0" {
		return nil, fmt.Errorf("%w: no commits over %s yet", errNothingToDo, base)
	}
	run, err := agentRun(cfg, target, co, "description", prPrompt(target, draftDir, flagRemote, flagBase))
	if err != nil {
		return nil, err
	}
	if flagDryRun {
		fmt.Printf("dry run: would run the agent in %s:%s to write %s/pr-title.txt and pr-description.md\n",
			cfg.Host, run.Dir, draftDir)
		return nil, nil
	}
	if err := clearPRDraft(cfg, target); err != nil {
		return nil, err
	}
	return &agentJob{run: run}, nil
}

func upCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "up [pr-number|pr-url]",
		Aliases: []string{"push"},
		Short:   "Sign, push and post the replies: the whole Mac side in one command",
		Long: "Everything the Mac owes the loop once an agent on the box has answered the\n" +
			"threads, in order, with each step verified before the next one runs:\n\n" +
			"  1 sign      the commits on the PR's branch that are not signed yet\n" +
			"  2 push      publish any remaining fast-forward and check the remote really moved\n" +
			"  3 verify    GitHub itself reports every commit of the PR as verified\n" +
			"  4 replies   post the drafted replies, which quote those commits\n\n" +
			"A step that fails stops the ones after it: a reply that quotes a hash nobody\n" +
			"has is the damage this order exists to prevent.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runUp(cmd, args) },
	}
	c.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	c.Flags().StringVar(&flagRemote, "remote", "origin", "remote to compare against and push to")
	c.Flags().StringVar(&flagBase, "base", "main", "base branch on that remote")
	c.Flags().StringVar(&flagTicket, "ticket", "", "only the box branch for this ticket key")
	c.Flags().BoolVar(&flagOpenOnly, "open-only", false, "only open a PR: refuse a branch that already has one (how sand watch publishes)")
	// On by default: running up is the operator's yes. --yes=false brings the prompt back.
	c.Flags().BoolVarP(&flagYes, "yes", "y", true, "sign without asking first (default; --yes=false to be asked)")
	c.Flags().BoolVar(&flagOtherAuth, "allow-other-authors", false,
		"sign commits made by someone other than this machine's git identity")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "preview each step; imports and fetches locally, but never signs, pushes or posts")
	return c
}

// runUp is the second half of the review loop in one command. It is the order that matters:
// signing rewrites hashes, the replies quote them, so signing has to be finished and pushed
// and confirmed by GitHub before a single reply goes out.
func runUp(cmd *cobra.Command, args []string) error {
	if len(args) > 0 || flagPR != "" {
		return runUpTarget(cmd, args, nil)
	}
	lazyHeaders = true
	defer func() { lazyHeaders = false }()
	var drafted map[int]bool
	draftedRead := false
	return eachBoxBranch(cmd, func(b boxBranch) error {
		// A PR's branch whose box head is its head on GitHub has nothing to sign, push or verify,
		// and with no reply drafted nothing to post either.
		if b.hasPR && !flagDryRun && b.head != "" && b.head == b.target.HeadSHA {
			if !draftedRead {
				cfg, err := Resolve(flagHost, flagRemoteDir)
				if err == nil {
					drafted, err = draftedReplies(cfg, b.target)
				}
				if err != nil {
					drafted = nil // not known, so nothing is skipped
				}
				draftedRead = true
			}
			if drafted != nil && !drafted[b.target.Number] {
				return fmt.Errorf("%w: nothing new on the box since #%d's head, and no reply drafted", errNothingToDo, b.target.Number)
			}
		}
		if b.main {
			printHeader()
			// A repo that takes no PRs: sign what is past the remote and fast-forward it.
			if err := signBranch(cmd, b.target.Branch, flagYes, true, !flagDryRun); err != nil {
				return err
			}
			if err := ensurePushed(b.target.Branch); err != nil || flagDryRun {
				return err
			}
			return verifiedOnGitHub(b.target, b.target.Branch)
		}
		if b.hasPR {
			if flagOpenOnly {
				return fmt.Errorf("%s already has a PR, and --open-only opens one or does nothing", b.target.Branch)
			}
			return handToFixer(b, runUpTarget(cmd, b.prArgs(), nil))
		}
		cfg, err := Resolve(flagHost, flagRemoteDir)
		if err != nil {
			return err
		}
		target, err := draftTarget(cfg, b)
		if err != nil {
			return err
		}
		err = handToFixer(b, runUpTarget(cmd, nil, &target))
		// A branch made by hand, with no ticket and no draft: start the agent that drafts its PR,
		// and the next up opens it. A ticket's missing draft is its agent not being done yet.
		if errors.Is(err, errNoDraft) && target.Ticket == "" && !flagDryRun {
			job, derr := draftPR(cfg, b)
			if derr != nil || job == nil {
				return cmp.Or(derr, err)
			}
			if err := ensureRemoteSkill(cfg, io.Discard); err != nil {
				return err
			}
			if serr := startAgent(job.run); !errors.Is(serr, errStarted) {
				return serr
			}
			return fmt.Errorf("%w drafting its PR; the next up opens it", errStarted)
		}
		return err
	})
}

// handToFixer passes a refusal caused by the box's own state to nahid, and says so: an up refused
// for a dirty box tree asks nahid to clear it, rather than leaving the operator to ssh in. Any other
// error is returned as it was.
func handToFixer(b boxBranch, err error) error {
	var dirty *boxDirtyError
	if !errors.As(err, &dirty) {
		return err
	}
	cfg, cerr := Resolve(flagHost, flagRemoteDir)
	if cerr != nil {
		return err
	}
	msg, ferr := requestFix(cfg, b.target, b.target.Branch, dirty.dir, "dirty", err.Error())
	if ferr != nil {
		return fmt.Errorf("%w\n(could not hand it to %s: %v)", err, fixerName, ferr)
	}
	return fmt.Errorf("%w %s", errStarted, msg)
}

func runUpTarget(cmd *cobra.Command, args []string, preset *Target) error {
	var cfg Config
	var target Target
	var create bool
	var err error
	if preset == nil {
		if cfg, target, err = setup(args); err == nil {
			err = target.LoadURL()
		}
	} else {
		cfg, err = Resolve(flagHost, flagRemoteDir)
		target, create = *preset, true
	}
	if err != nil {
		return err
	}
	branch := target.Branch
	if branch == "" {
		return fmt.Errorf("gh did not say which branch %s#%d comes from", target.Slug(), target.Number)
	}

	var description []byte
	if create {
		draft, err := loadPRDraft(cfg, target, cmd.Name() == "create")
		if err != nil {
			return err
		}
		target.Title, description = draft.Title, draft.Body
		// The Mac adds the ticket's link, the last thing to touch the body before GitHub, so an
		// agent cannot leave it out or get it wrong. Before signing: a PR that cannot link its
		// ticket does not open.
		if target.Ticket != "" {
			link, err := ticketLink(cfg, target.Ticket)
			if err != nil {
				return err
			}
			description = withFixes(description, link)
			if err := checkPublishable(cfg, target, branch); err != nil {
				return err
			}
			if err := checkAudit(cfg, target); err != nil {
				return err
			}
		}
		printHeader()
		fmt.Printf("Title:   %q\n", target.Title)
		// The body is shown when the operator is about to be asked to open it, not otherwise.
		if target.Ticket == "" {
			fmt.Printf("Body:\n%s\n", indent(firstLines(string(description), 12), "  | "))
		}
	} else {
		printHeader()
		fmt.Printf("PR:      %s#%d %q\n", target.Slug(), target.Number, target.Title)
	}
	fmt.Printf("Branch:  %s → %s/%s\n", branch, flagRemote, flagBase)
	if create {
		fmt.Printf("PR body: %s:%s/pr-description.md\n", cfg.Host, target.prDraftPath(cfg.RemoteDir))
	} else {
		fmt.Printf("Replies: %s:%s\n", cfg.Host, target.RemotePath(cfg.RemoteDir))
	}
	if flagDryRun {
		fmt.Println("dry run: nothing gets rewritten, pushed or posted")
	}
	// A branch with no PR opens as a draft, which asks nobody for review until the operator marks
	// it ready, so running up is enough of a yes for it, as it is for a ticket's (ADR 0001). It
	// used to ask whatever --yes said, and a branch made on the box by hand sat there until asked.
	unattended := create
	if create && !unattended && !flagDryRun && !confirm(bufio.NewReader(cmd.InOrStdin()), os.Stdout,
		fmt.Sprintf("\nSign and push %s and open it as a PR with the title and body above?", branch)) {
		return fmt.Errorf("%w: not opened", errNothingToDo)
	}

	fmt.Println("\n1/4 sign")
	boxURL, boxHost, boxCo := thisRepoOnBox(branch)
	// With nobody to answer a prompt, signing's narration is not printed: what up says after it
	// is the news, and a failure says what went wrong in its own error, git's last lines included.
	// A prompt needs the narration, so then it streams.
	var signOut io.Writer = os.Stdout
	if flagYes || unattended {
		signOut = io.Discard
	}
	res, err := signWorktree(SignOpts{
		Branch:            branch,
		Remote:            flagRemote,
		Base:              flagBase,
		Yes:               flagYes || unattended,
		AllowOtherAuthors: flagOtherAuth,
		Box:               boxURL,
		BoxHost:           boxHost,
		BoxDir:            boxCo.dir,
		// sign pushes what it rewrote, and a fully-signed branch the remote is behind; step 2
		// is what proves the remote agrees, and pushes only if something declined to.
		Push:   !flagDryRun,
		DryRun: flagDryRun,
		In:     cmd.InOrStdin(),
		Out:    signOut,
	})
	if err != nil {
		return err
	}
	if res.Cancelled {
		fmt.Println("\nstopped at step 1: nothing signed, so nothing posted")
		return nil
	}
	fmt.Printf("  %s: %d commit(s), %d signed now, %d already signed and unmoved\n",
		branch, res.Total, res.Rewritten, res.Kept)
	// A rewrite that reached GitHub but not the box is the state that ends in two lineages,
	// so it gets a line of its own rather than being left in the signing output above.
	if res.Rewritten > 0 && res.Pushed && !res.BoxAligned {
		warn("the box is still on the pre-signing branch; the reasons are above and the next round " +
			"will refuse to sign until it is realigned")
	}

	fmt.Println("\n2/4 push")
	if err := ensurePushed(branch); err != nil {
		return err
	}

	if create {
		fmt.Println("\n3/4 open and verify on GitHub")
		if flagDryRun {
			fmt.Printf("  dry run: would open a PR for %s from %s\n", target.Title, branch)
			return nil
		}
		// Asked again: signing takes minutes, and a withdrawal in them is still a withdrawal.
		if target.Ticket != "" {
			if err := checkPublishable(cfg, target, branch); err != nil {
				return err
			}
		}
		if target, err = createPullRequest(target, description); err != nil {
			return err
		}
		fmt.Printf("  opened %s\n", target.URL)
	} else {
		fmt.Println("\n3/4 verify on GitHub")
	}
	unverified, err := UnverifiedCommits(target)
	if err != nil {
		return fmt.Errorf("asking GitHub about the signatures: %w", err)
	}
	switch {
	case len(unverified) == 0:
		fmt.Printf("  GitHub reports every commit of %s#%d as verified\n", target.Slug(), target.Number)
	case flagDryRun:
		warn(fmt.Sprintf("GitHub currently reports %d commit(s) as unverified; step 1 is what fixes that",
			len(unverified)))
	default:
		for _, c := range unverified {
			fmt.Printf("  %s %q — %s\n", short(c.SHA), c.Subject, c.Reason)
		}
		return fmt.Errorf("%d commit(s) are signed here but not verified by GitHub, so no reply was posted: "+
			"the signing key is probably not on the GitHub account (Settings → SSH and GPG keys, as a signing key)",
			len(unverified))
	}

	if !flagDryRun {
		recordPublication(cfg, target, branch)
	}
	if create {
		fmt.Println("\n4/4 replies\n  no review replies yet")
		return nil
	}
	fmt.Println("\n4/4 replies")
	// A round can be CI fixes alone, with no review pulled at all.
	if err := pushReplies(args); !errors.Is(err, errNothingToDo) {
		return err
	}
	fmt.Println("  no review threads pulled")
	return nil
}

// verifiedOnGitHub asks GitHub whether the branch's pushed head carries a signature it verified.
// A key signs fine on the Mac and lands unverified when it is not on the GitHub account, which only
// GitHub can say; the PR path asks the same of every commit in the PR.
func verifiedOnGitHub(repo Target, branch string) error {
	sha, err := gitCmd{out: os.Stdout}.capture("rev-parse", flagRemote+"/"+branch)
	if err != nil {
		return err
	}
	var c struct {
		Commit struct {
			Verification struct {
				Verified bool   `json:"verified"`
				Reason   string `json:"reason"`
			} `json:"verification"`
		} `json:"commit"`
	}
	if err := ghJSON(&c, "api", "repos/"+repo.Slug()+"/commits/"+sha); err != nil {
		return fmt.Errorf("asking GitHub about %s's signature: %w", short(sha), err)
	}
	if v := c.Commit.Verification; !v.Verified {
		return fmt.Errorf("%s is pushed, and GitHub reports %s not verified (%s): the signing key is probably "+
			"not on the GitHub account (Settings → SSH and GPG keys, as a signing key)", branch, short(sha), v.Reason)
	}
	fmt.Printf("  GitHub reports %s verified\n", short(sha))
	return nil
}

// ensurePushed gets the branch to the remote and proves it landed, rather than trusting that
// a push that printed nothing did anything. A branch the remote does not have yet is pushed
// without a lease: there is nothing there to overwrite.
func ensurePushed(branch string) error {
	g := gitCmd{out: os.Stdout}
	local, err := g.capture("rev-parse", branch)
	if err != nil {
		return err
	}
	ref := flagRemote + "/" + branch
	remote, _ := g.capture("rev-parse", "--verify", "--quiet", ref)

	if remote == local {
		fmt.Printf("  %s is already at %s\n", ref, short(local))
		return nil
	}
	if flagDryRun {
		switch remote {
		case "":
			fmt.Printf("  dry run: would push %s to %s as a new branch\n", short(local), flagRemote)
		default:
			fmt.Printf("  dry run: would push %s over %s at %s\n", short(local), ref, short(remote))
		}
		return nil
	}

	// Sign already performed any authorized rewrite. This fallback may only
	// fast-forward; it must never turn a skipped signing push into a rewind.
	args := []string{"push", flagRemote, branch}
	if remote == "" {
		args = []string{"push", "--set-upstream", flagRemote, branch}
	}
	if err := g.run(args...); err != nil {
		return fmt.Errorf("pushing %s to %s failed, so nothing was posted: %w", branch, flagRemote, err)
	}
	after, err := g.capture("rev-parse", "--verify", "--quiet", ref)
	if err != nil || after != local {
		return fmt.Errorf("push reported success but %s is at %q, not %s", ref, after, short(local))
	}
	fmt.Printf("  %s → %s (was %s)\n", ref, short(local), cmp.Or(short(remote), "absent"))
	return nil
}

func dispatchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "dispatch",
		Short: "Run the box's dispatcher once: help requests and audits for work that is waiting",
		Long: "Every run ending starts the dispatcher on the box by itself. This installs the box's\n" +
			"sand and runs it once, which moves tickets that finished before the dispatcher was\n" +
			"installed, or a step whose cause has been fixed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runDispatch() },
	}
}

func cleanupCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "cleanup",
		Short: "Delete recovery branches left by signing and importing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cleanup(cleanupOpts{Yes: yes, In: cmd.InOrStdin(), Out: cmd.OutOrStdout()})
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "delete without confirmation")
	return c
}

func signCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "sign [branch]",
		Short: "Sign the commits a sandbox branch adds, on the Mac",
		Long: "Fetches the branch from the box, then re-creates every commit unique to it with a\n" +
			"signature, preserving the commit graph including merges. Verifies that every\n" +
			"rewritten commit is signed and that none went missing before offering to push.\n" +
			"Leaves a recovery branch behind either way.\n\n" +
			"With no branch, signs every branch checked out on the box in turn. A named branch\n" +
			"is refused if it is main, master, develop, trunk or release/*.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				main := false
				if args[0] == flagBase {
					// An error here leaves main refused, which is the safe answer, but says why rather
					// than letting the refusal name the wrong cause.
					cfg, err := Resolve(flagHost, flagRemoteDir)
					var repo Target
					if err == nil {
						repo, err = currentRepo()
					}
					if err != nil {
						warn(fmt.Sprintf("cannot tell whether %s is in push_main: %v", args[0], err))
					} else {
						main = pushesMain(cfg, repo)
					}
				}
				return signBranch(cmd, args[0], flagYes, main, flagPush)
			}
			// --yes answers for branches the operator has a PR for, or opted into with push_main.
			// Any other is one the box put forward, so its diffstat is asked about whatever it says.
			return eachBoxBranch(cmd, func(b boxBranch) error {
				return signBranch(cmd, b.target.Branch, flagYes && (b.hasPR || b.main), b.main, flagPush)
			})
		},
	}
	c.Flags().StringVar(&flagRemote, "remote", "origin", "remote to compare against and push to")
	c.Flags().StringVar(&flagBase, "base", "main", "base branch on that remote")
	c.Flags().BoolVarP(&flagYes, "yes", "y", false, "skip the confirmation before rewriting")
	c.Flags().BoolVar(&flagOtherAuth, "allow-other-authors", false,
		"sign commits made by someone other than this machine's git identity")
	c.Flags().BoolVar(&flagPush, "push", false, "push with --force-with-lease once verified, without asking")
	c.Flags().StringVar(&flagMergeOf, "merge-of", "", "sign only if the tip is one merge of the base into this PR head (how sand watch signs a conflict merge)")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be signed, rewrite nothing and push nothing")
	return c
}

// signBranch signs one named branch, in the local checkout that has it or a temporary one.
func signBranch(cmd *cobra.Command, branch string, yes, main, push bool) error {
	boxURL, boxHost, co := thisRepoOnBox(branch)
	_, err := signWorktree(SignOpts{
		Branch:            branch,
		Remote:            flagRemote,
		Base:              flagBase,
		Yes:               yes,
		Push:              push,
		Main:              main,
		DryRun:            flagDryRun,
		In:                cmd.InOrStdin(),
		Out:               cmd.OutOrStdout(),
		AllowOtherAuthors: flagOtherAuth,
		Box:               boxURL,
		BoxHost:           boxHost,
		BoxDir:            co.dir,
		MergeOf:           flagMergeOf,
	})
	return err
}

func statusCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "status [pr-number|pr-url]",
		Short: "Where the work is, on all three machines, and what to run next",
		Long: "Reads this Mac, the box and GitHub at once and prints one `next:` line.\n\n" +
			"Changes nothing anywhere. It does fetch: from the remote, so every count is\n" +
			"measured against current refs, and from the box into FETCH_HEAD, because\n" +
			"whether its commits are copies of pushed ones is a question about trees.\n\n" +
			"With no PR named it reports every branch checked out on the box. A branch with no\n" +
			"open PR is fine; the GitHub half is simply skipped.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && flagPR == "" {
				return eachBoxBranch(cmd, func(b boxBranch) error { return statusOf(cmd, b.target, b.hasPR) })
			}
			_, target, err := setup(args)
			if err == nil {
				err = target.LoadURL()
			}
			if err != nil {
				return err
			}
			return statusOf(cmd, target, true)
		},
	}
	c.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	c.Flags().StringVar(&flagRemote, "remote", "origin", "remote to measure against")
	c.Flags().StringVar(&flagBase, "base", "main", "base branch on that remote")
	c.Flags().StringVar(&flagRepoDir, "repo-dir", "", "the repo checkout on the box (default ~/projects/<repo>)")
	return c
}

// statusOf reports one branch, its PR's half skipped when it has none.
func statusOf(cmd *cobra.Command, target Target, hasPR bool) error {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return err
	}
	boxURL, _, co := thisRepoOnBox(target.Branch)
	return Status(StatusOpts{
		Cfg: cfg, Target: target, HasPR: hasPR,
		Remote: flagRemote, Base: flagBase,
		Box: boxURL, RepoDir: co.dir, Lock: co.lock(cfg.RemoteDir, target.Repo),
		Out: cmd.OutOrStdout(),
	})
}

func skillCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "skill",
		Short: "Install the box-side agent skill",
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Write the skill and link the agent harnesses at it",
		Long: "Writes the skill this binary carries to ~/" + canonicalSkillPath + " and links\n" +
			"every agent harness installed there at it, so one file serves all of them and a\n" +
			"re-install after an upgrade updates all of them. No checkout needed.\n\n" +
			"--remote does the same on the box over ssh, which is the way the box gets it:\n" +
			"there is no sand there to run. Naming --host implies it, because a host on the\n" +
			"command line is never about this machine. Every `comments pull` and `ci pull` does\n" +
			"this before it starts an agent, so running it by hand is for a box you are setting up\n" +
			"or a skill you want current before ssh'ing in yourself.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Only a --host typed on this command line implies the box: a host in the config
			// file or SAND_HOST is there for every other command, and must not turn a plain
			// `sand skill install` on a machine with the binary into a remote one.
			return runSkillInstall(cmd.OutOrStdout(), flagSkillRemote || cmd.Flags().Changed("host"))
		},
	}
	install.Flags().BoolVar(&flagSkillRemote, "remote", false, "install on the box over ssh instead of here")
	install.Flags().BoolVar(&flagDryRun, "dry-run", false, "say what would be installed, write nothing")
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the skill this binary carries",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := cmd.OutOrStdout().Write(skillDoc)
			return err
		},
	}
	c.AddCommand(install, show)
	return c
}

func runSkillInstall(out io.Writer, remote bool) error {
	if remote {
		cfg, err := Resolve(flagHost, flagRemoteDir)
		if err != nil {
			return err
		}
		if flagDryRun {
			fmt.Fprintf(out, "dry run: would write %s:~/%s and link the harnesses installed there\n",
				cfg.Host, canonicalSkillPath)
			return nil
		}
		got, err := InstallSkillRemote(cfg.Host)
		if err != nil {
			return err
		}
		reportSkill(out, cfg.Host, got)
		return nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if flagDryRun {
		fmt.Fprintf(out, "dry run: would write %s and link the harnesses installed here\n", filepath.Join(home, canonicalSkillPath))
		return nil
	}
	got, err := InstallSkill(home)
	if got.Path != "" {
		state := "unchanged"
		if got.Updated {
			state = "written"
		}
		// The version, because the skill is text out of one particular binary: when the box
		// side and the tool disagree, this line is what says which `sand` wrote the file.
		fmt.Fprintf(out, "%s (%s, from sand %s)\n", got.Path, state, Version())
	}
	for _, l := range got.Links {
		fmt.Fprintln(out, l, "->", got.Path)
	}
	for _, h := range got.Absent {
		fmt.Fprintf(out, "%s not installed here (no ~/%s), not linked\n", h.Name, h.marker)
	}
	return err
}

// reportSkill prints a remote install the way the local one prints, with the host in front of
// every path: the paths are the box's, and a line that does not say so reads as this Mac's.
func reportSkill(out io.Writer, host string, got RemoteSkill) {
	state := "unchanged"
	if got.Updated {
		state = "written"
	}
	fmt.Fprintf(out, "%s:%s (%s, from sand %s)\n", host, got.Path, state, Version())
	for _, l := range got.Linked {
		fmt.Fprintf(out, "%s:%s -> %s\n", host, l, got.Path)
	}
	for _, l := range got.Current {
		fmt.Fprintf(out, "%s:%s (already linked)\n", host, l)
	}
	for _, name := range got.Absent {
		fmt.Fprintf(out, "%s not installed on %s, not linked\n", name, host)
	}
}

// ensureRemoteSkill puts the current skill on the box before an agent there is told to use it.
// Every pull does it, and it is why the box needs no sand: the skill cannot install itself
// there, nothing there can notice the text has moved on, and the alternative is an agent
// working a review with instructions from whichever release someone last downloaded. The
// binary that writes the prompt writes the skill, in the same command, so they are one version.
//
// Quiet unless something changed, which is every run after the first. Fatal when it fails,
// because the prompt's first sentence is "use the sand skill" and an agent that cannot is one
// that edits a checkout it has not been told the rules of.
func ensureRemoteSkill(cfg Config, out io.Writer) error {
	got, err := InstallSkillRemote(cfg.Host)
	if err != nil {
		return err
	}
	if got.Changed() {
		reportSkill(out, cfg.Host, got)
	}
	// The dispatcher's binary travels with the skill. Without it agents still run; what is lost
	// is the help and audit steps between runs, so it warns rather than stops.
	changed, err := installBoxBinary(cfg, out)
	switch {
	case err != nil:
		warn(err.Error())
	case writeAuditModel(cfg) != nil:
		warn("could not write the audit model on " + cfg.Host)
	case changed:
		// A new dispatcher catches up on what waited while there was none, or an older one.
		if err := kickDispatch(cfg); err != nil {
			warn(err.Error())
		}
	}
	if err := writeRoster(cfg); err != nil {
		warn(err.Error())
	}
	if len(got.Absent) == len(harnesses) {
		// The file is there and nothing reads it. The agent still starts, since it may be
		// reachable over a PATH this check knows nothing about, but it starts uninstructed.
		warn(fmt.Sprintf("no agent harness on %s has a skills directory (%s), so the skill is "+
			"installed but nothing there will load it", cfg.Host, strings.Join(harnessNames(), ", ")))
	}
	return nil
}

func commentsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "comments",
		Aliases: []string{"comment"},
		Short:   "Move PR review comments between GitHub and the sandbox",
	}

	pull := &cobra.Command{
		Use:   "pull [pr-number|pr-url]",
		Short: "Fetch review comments for a PR and put them on the sandbox",
		Long: "Fetches the unresolved inline review threads (plus review summary bodies as\n" +
			"context) for a PR and writes them to <remote-dir>/<owner>/<repo>/pr-<n>/ on the\n" +
			"sandbox, one markdown file per thread. Safe to re-run: replies already drafted on\n" +
			"the box are preserved.\n\n" +
			"Then starts an agent on the box in that repo's checkout to work the threads, as a\n" +
			"systemd --user unit, and streams its log. Ctrl-C stops watching; the agent keeps\n" +
			"going on the box. --no-agent leaves the files for a human or an agent already\n" +
			"sitting on the box.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runPull(args) },
	}
	pull.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	pull.Flags().BoolVar(&flagAll, "all", false, "include threads already resolved on GitHub")
	pull.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be written, send nothing")
	pull.Flags().BoolVar(&flagNoAgent, "no-agent", false, "write the files and stop, starting nothing on the box")
	pull.Flags().StringVar(&flagAgent, "agent", "", "run this command on the box instead of the configured harness")
	pull.Flags().StringVar(&flagRepoDir, "repo-dir", "", "checkout on the box to run it in (default ~/projects/<repo>)")

	push := &cobra.Command{
		Use:   "push [pr-number|pr-url]",
		Short: "Post drafted replies from the sandbox back to GitHub",
		Long: "Reads the thread files back off the sandbox and posts every non-empty reply as a\n" +
			"threaded reply to the review comment it answers, then marks it sent so a second\n" +
			"push is a no-op.\n\n" +
			"The box had no key when it committed, so each reply's `commit:` hash is checked\n" +
			"against the pushed branch first and re-pointed at the signed commit that replaced\n" +
			"it. Refuses to post at all while GitHub reports any commit of the PR unverified.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runPush(args) },
	}
	push.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	push.Flags().StringVar(&flagRemote, "remote", "origin", "remote whose copy of the branch the commit hashes must match")
	push.Flags().BoolVar(&flagDryRun, "dry-run", false, "print the replies that would be posted, post nothing")

	c.AddCommand(pull, push)
	return c
}

func ciCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "ci",
		Short: "Move failing CI checks to the sandbox",
	}

	pull := &cobra.Command{
		Use:   "pull [pr-number|pr-url]",
		Short: "Fetch a PR's failing checks and put them on the sandbox",
		Long: "Asks GitHub which of the PR's checks failed, fetches the failed steps of each\n" +
			"Actions run and writes one markdown file per failing check to\n" +
			"<remote-dir>/<owner>/<repo>/pr-<n>/ci/ on the sandbox. Safe to re-run: notes\n" +
			"already written on the box are preserved, and a check that has gone green keeps\n" +
			"its file, updated to say so.\n\n" +
			"Then starts an agent on the box in that repo's checkout, under the same lock as\n" +
			"`comments pull`, and streams what it does. There is no `ci push`: a red check is\n" +
			"answered by a commit, not by a comment, so `sand up` publishes the fix and the\n" +
			"next CI run is the verdict.\n\n" +
			"A check that is not a GitHub Actions run (Buildkite and anything else posting a\n" +
			"commit status) gets a file with its state and link and no log: this machine has\n" +
			"no client for it.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runCIPull(args) },
	}
	pull.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	pull.Flags().BoolVar(&flagAll, "all", false, "list the passing and pending checks in index.md too")
	pull.Flags().IntVar(&flagLogLines, "log-lines", defaultLogLines, "lines of each failed log to keep, from the end")
	pull.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be written, send nothing")
	pull.Flags().BoolVar(&flagNoAgent, "no-agent", false, "write the files and stop, starting nothing on the box")
	pull.Flags().StringVar(&flagAgent, "agent", "", "run this command on the box instead of the configured harness")
	pull.Flags().StringVar(&flagRepoDir, "repo-dir", "", "checkout on the box to run it in (default ~/projects/<repo>)")

	c.AddCommand(pull)
	return c
}

func runCIPull(args []string) error { return runAgentCommand(args, ciTarget) }

// ciTarget writes the PR's failing checks to the box and readies the agent that fixes them.
func ciTarget(cfg Config, target Target) (*agentJob, error) {
	if err := target.LoadURL(); err != nil {
		return nil, err
	}

	checks, err := FetchChecks(target)
	if err != nil {
		return nil, err
	}
	failing := map[string]Check{}
	var others []Check
	for _, c := range checks {
		if c.Failed() {
			failing[checkKey(c.Workflow, c.Name)] = c
			continue
		}
		others = append(others, c)
	}

	ciPath := target.CIPath(cfg.RemoteDir)
	co, err := targetCheckout(cfg, target)
	if err != nil {
		return nil, err
	}
	var lock *remoteLock
	if !flagDryRun {
		lock, err = lockRemote(cfg, co, target.Repo)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
	}

	// Read what is on the box first, so notes written there survive a re-pull.
	existingDir, err := fetchDir(cfg.Host, ciPath)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(existingDir)
	onBox, err := loadCIFiles(existingDir)
	if err != nil {
		return nil, err
	}

	files := make([]CIFailure, 0, len(failing)+len(onBox))
	for _, c := range checks {
		if c.Failed() {
			files = append(files, ciFile(target, c, flagLogLines))
		}
	}
	// A file already on the box whose check is no longer failing is refreshed rather than
	// left alone: the transport adds and never deletes, so leaving it would have the agent
	// reading `bucket: fail` about a check that is green, with a log from a run that has
	// been superseded. The merge below gives it its notes and its commit back.
	current := byCheckKey(checks)
	for _, old := range onBox {
		key := checkKey(old.Meta.Workflow, old.Meta.Check)
		if _, still := failing[key]; still {
			continue
		}
		files = append(files, greenAgain(old, current[key]))
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Meta.Check < files[j].Meta.Check })

	outDir, err := os.MkdirTemp("", "sand-ci-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)

	byCheck := map[string]CIFailure{}
	for _, f := range onBox {
		byCheck[checkKey(f.Meta.Workflow, f.Meta.Check)] = f
	}
	var pending, noted int
	names := map[string]bool{}
	for i := range files {
		f := &files[i]
		if old, ok := byCheck[checkKey(f.Meta.Workflow, f.Meta.Check)]; ok {
			f.Merge(old)
		}
		if f.Meta.Bucket == bucketFail {
			if f.Fixed() {
				noted++
			} else {
				pending++
			}
		}
		body, err := f.Render()
		if err != nil {
			return nil, err
		}
		if names[f.Filename()] {
			return nil, fmt.Errorf("checks share file %s; refusing to overwrite a failure report", f.Filename())
		}
		names[f.Filename()] = true
		if err := os.WriteFile(filepath.Join(outDir, f.Filename()), []byte(body), 0o644); err != nil {
			return nil, err
		}
	}
	listed := others
	if !flagAll {
		listed = nil
	}
	index := RenderCIIndex(target, files, listed, time.Now().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(outDir, "index.md"), []byte(index), 0o644); err != nil {
		return nil, err
	}

	fmt.Printf("%s#%d %q: %d failing check(s) of %d — %d to fix, %d already worked on\n",
		target.Slug(), target.Number, target.Title, len(failing), len(checks), pending, noted)
	for _, f := range files {
		fmt.Printf("  %-28s %-10s %-8s %s\n", f.Filename(), f.Meta.Bucket, f.Meta.Status, f.Meta.Check)
	}
	if len(failing) == 0 {
		fmt.Println("nothing failing" + hintAll(others))
	}

	start := !flagNoAgent && pending > 0
	var run AgentRun
	if start {
		if run, err = agentRun(cfg, target, co, "ci", ciPrompt(target, ciPath, pending)); err != nil {
			return nil, err
		}
	}

	if flagDryRun {
		fmt.Printf("dry run: would write the above to %s:%s\n", cfg.Host, ciPath)
		if start {
			fmt.Printf("dry run: would run in %s:%s\n  %s <prompt>\n",
				cfg.Host, run.Dir, strings.Join(run.Command, " "))
		}
		return nil, nil
	}
	if err := lock.check(); err != nil {
		return nil, err
	}
	if err := sendDir(cfg.Host, outDir, ciPath); err != nil {
		return nil, err
	}
	if err := lock.Close(); err != nil {
		return nil, err
	}
	fmt.Printf("→ %s:%s (start at index.md)\n", cfg.Host, ciPath)
	if !start {
		if !flagNoAgent && pending == 0 {
			fmt.Println("nothing to fix, so no agent started")
		}
		return nil, nil
	}
	// Either way: an agent that died halfway may still have fixed most of them, and which
	// ones is the difference between re-running and reading the files by hand.
	return &agentJob{run: run}, nil
}

// hintAll is the difference between "the PR is green" and "gh answered with nothing", which
// look the same from a table with no rows in it.
func hintAll(others []Check) string {
	switch {
	case len(others) == 0:
		return ": gh reported no checks at all for this PR"
	case flagAll:
		return fmt.Sprintf(": %d other check(s), listed in index.md", len(others))
	}
	return fmt.Sprintf(": %d other check(s), --all lists them", len(others))
}

// ciFile is one failing check as a file, log fetched when there is one to fetch. A log that
// cannot be read is a note in the file rather than an error: the other checks still have
// theirs, and the link is in the front matter either way.
func ciFile(t Target, c Check, logLines int) CIFailure {
	f := CIFailure{Meta: CIMeta{
		Check: c.Name, Workflow: c.Workflow, Bucket: c.Bucket, State: c.State,
		Link: c.Link, RunID: c.RunID,
		CompletedAt: c.CompletedAt,
		PulledAt:    time.Now().Format(time.RFC3339), Status: StatusPending,
	}}
	if c.RunID == "" {
		f.LogNote = "This check is not a GitHub Actions run, so the Mac has no way to fetch its " +
			"log. Open the link above."
		return f
	}
	log, dropped, err := FailedLog(t, c.RunID, logLines)
	if err != nil {
		warn(fmt.Sprintf("no log for %q: %v", c.Name, err))
		f.LogNote = fmt.Sprintf("The log could not be fetched (%v). Open the link above.", err)
		return f
	}
	f.Log, f.Dropped = log, dropped
	return f
}

// greenAgain refreshes a file whose check has stopped failing. c is the zero Check when the
// check is not in the list at all any more, which happens when a workflow is renamed or
// removed: the file says that rather than quietly keeping the old verdict.
func greenAgain(old CIFailure, c Check) CIFailure {
	f := CIFailure{Meta: old.Meta} // the notes come back through Merge, like every other file's
	f.Meta.Bucket, f.Meta.State = c.Bucket, c.State
	f.Meta.PulledAt = time.Now().Format(time.RFC3339)
	f.Meta.CompletedAt = c.CompletedAt
	if c.Name == "" {
		f.LogNote = "GitHub no longer reports this check on the PR at all."
		return f
	}
	if c.Link != "" {
		f.Meta.Link, f.Meta.RunID = c.Link, c.RunID
	}
	f.LogNote = fmt.Sprintf("This check is not failing any more (%s). Nothing to do.", c.Bucket)
	return f
}

func byCheckKey(checks []Check) map[string]Check {
	out := make(map[string]Check, len(checks))
	for _, c := range checks {
		out[checkKey(c.Workflow, c.Name)] = c
	}
	return out
}

// loadCIFiles reads the CI files in dir, warning about and skipping any it cannot parse. One
// mangled file is not worth losing the notes in the others over.
func loadCIFiles(dir string) ([]CIFailure, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "ci-*.md"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []CIFailure
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		f, err := ParseCIFailure(string(raw))
		if err != nil {
			warn(fmt.Sprintf("%s: %v (skipped)", filepath.Base(p), err))
			continue
		}
		f.filename = filepath.Base(p)
		out = append(out, f)
	}
	return out, nil
}

func configCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Show the config file",
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := os.ReadFile(ConfigPath())
			if os.IsNotExist(err) {
				return fmt.Errorf("%s does not exist yet (try `sand config init`)", ConfigPath())
			} else if err != nil {
				return err
			}
			fmt.Printf("# %s\n%s", ConfigPath(), b)
			return nil
		},
	}
	init := &cobra.Command{
		Use:   "init",
		Short: "Create the config file, or bring an existing one up to date",
		Long: "Writes every key this version knows, with its comment, keeping every value the\n" +
			"file already holds, so running it twice writes the same file twice and a config\n" +
			"written by an older sand gains the keys added since.\n\n" +
			"Asks for the sandbox host when neither --host nor the file already names one.\n" +
			"There is no default for it: it names one specific machine on your own network.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			p, err := InitConfig(flagHost, cmd.InOrStdin(), out)
			if err != nil {
				return err
			}
			fmt.Fprintln(out, "wrote", p)
			// An unattended run answers no prompt, so say what is still missing rather
			// than let the next command be the one to discover it.
			if v, _ := Get("host"); v == "" {
				warn("no host yet: `sand config set host <alias>` before anything that talks to the box")
			}
			return nil
		},
	}
	get := &cobra.Command{
		Use:   "get <key>",
		Short: "Print one effective config value",
		Long: "Prints the value this tool would use for a key — the file, with env and the\n" +
			"built-in defaults applied — and nothing else, so a script can read it. Keys: " +
			strings.Join(ConfigKeys(), ", ") + ".",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := Get(args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), v)
			return nil
		},
	}
	set := &cobra.Command{
		Use:   "set <key> <value> [<key> <value>...]",
		Short: "Set config values, creating the file if needed",
		Long: "Sets any of: " + strings.Join(ConfigKeys(), ", ") + ".\n\n" +
			"Rewrites the whole file from the values it holds, so the comments stay and every\n" +
			"key it does not mention keeps what it had. An unknown key is an error.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 || len(args)%2 != 0 {
				return fmt.Errorf("want key/value pairs, got %d argument(s)", len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var pairs [][2]string
			for i := 0; i < len(args); i += 2 {
				pairs = append(pairs, [2]string{args[i], args[i+1]})
			}
			p, err := Set(pairs)
			if err != nil {
				return err
			}
			for _, kv := range pairs {
				fmt.Printf("%s: %s\n", kv[0], kv[1])
			}
			fmt.Println("wrote", p)
			return nil
		},
	}
	c.AddCommand(init, get, set)
	return c
}

// prArg takes the PR from either the positional argument or --pr; they mean the same
// thing and only one can win.
func prArg(args []string) (string, error) {
	if len(args) > 0 && flagPR != "" && args[0] != flagPR {
		return "", fmt.Errorf("PR given twice, as %q and --pr %q", args[0], flagPR)
	}
	if len(args) > 0 {
		return args[0], nil
	}
	return flagPR, nil
}

func setup(args []string) (Config, Target, error) {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return cfg, Target{}, err
	}
	arg, err := prArg(args)
	if err != nil {
		return cfg, Target{}, err
	}
	target, err := ResolveTarget(arg)
	return cfg, target, err
}

func warn(msg string) { fmt.Fprintln(os.Stderr, "sand: warning:", msg) }

// thisRepoOnBox is the box's checkout of this repo, twice over: as the git URL signing pushes the
// history it rewrote to, and as the ssh host and path the pre-flight asks questions over. Both,
// because a push URL cannot carry a question and splitting one back apart guesses at where the
// host ends. The box keeps every repo at ~/projects/<repo> (checkoutDir), and both forms are
// relative to the login home, so they land in the same place.
//
// The repo name comes from this checkout's directory rather than from `gh`: signing is the one
// command in here that needs nothing from GitHub, and asking it for a name this machine already
// knows would make a missing token break history rewriting. All three are empty when there is no
// configured host or this is not a checkout, which alignBox reports rather than guessing at a box.
func thisRepoOnBox(branch string) (url, host string, co boxCheckout) {
	cfg, err := Resolve(flagHost, flagRemoteDir)
	if err != nil {
		return "", "", co
	}
	dir := flagRepoDir
	if dir == "" {
		top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return "", "", co
		}
		dir = "projects/" + segment(filepath.Base(strings.TrimSpace(string(top))))
	}
	// An unreachable box gets the primary checkout: the import over the same host stops next,
	// with its own message, before anything is signed.
	co, _ = boxWorktree(cfg.Host, dir, branch)
	return cfg.Host + ":" + co.dir, cfg.Host, co
}

// targetCheckout is the box checkout an agent for target works in, and so the lock every
// command touching that target's files takes.
func targetCheckout(cfg Config, target Target) (boxCheckout, error) {
	return boxWorktree(cfg.Host, cmp.Or(flagRepoDir, checkoutDir(target)), target.Branch)
}

// agentRun is the agent both pulls start: same box, same checkout, same lock, only the prompt
// differs. One place, because the lock is the part that must not vary — two pulls that named
// it differently would each think they were the only agent in the tree.
func agentRun(cfg Config, target Target, co boxCheckout, kind, prompt string) (AgentRun, error) {
	id := runID()
	argv, session := strings.Fields(flagAgent), ""
	if len(argv) == 0 {
		session = newSessionID()
		var err error
		if argv, err = agentCommand(cfg, session); err != nil {
			return AgentRun{}, err
		}
	}
	return AgentRun{
		Host:    cfg.Host,
		Dir:     co.dir,
		Lock:    co.lock(cfg.RemoteDir, target.Repo),
		Command: argv,
		Prompt:  prompt,
		Kind:    kind,
		Session: session,
		Repo:    target.Slug(),
		PR:      target.Number,
		Unit:    "sand-" + segment(target.Repo) + "-" + id,
		RunDir:  path.Join(cfg.RemoteDir, segment(target.Owner), segment(target.Repo), "runs", id),
		Out:     os.Stdout,
	}, nil
}

// runID names a run: when it started, then random hex, because several runs start in the same
// second when every branch's agent starts at once. It sorts in start order.
func runID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// newSessionID is a random UUID, the form both harnesses take for a session id.
func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func runPull(args []string) error { return runAgentCommand(args, pullTarget) }

// runPullAll is `sand pull`: a PR's review threads and its failing checks together.
func runPullAll(args []string) error { return runAgentCommand(args, pullAllTarget) }

// pullAllTarget writes the PR's threads and failing checks to the box, then readies one agent for
// both. A PR's round of work is one checkout, so two agents would collide on its lock; one prompt
// that covers both is what lets a single shortcut take the whole round.
func pullAllTarget(cfg Config, target Target) (*agentJob, error) {
	threads, err := pullTarget(cfg, target)
	if err != nil {
		return nil, err
	}
	checks, err := ciTarget(cfg, target)
	if err != nil {
		return nil, err
	}
	switch {
	case threads == nil:
		return checks, nil
	case checks == nil:
		return threads, nil
	}
	job := threads
	job.run.Kind = "pull"
	job.run.Prompt += "\n\nThe same PR also has failing CI checks, in this same checkout. Once the " +
		"review threads are done, work those too:\n\n" + checks.run.Prompt
	return job, nil
}

func pullCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "pull [pr-number|pr-url]",
		Short: "Pull a PR's review threads and failing checks to the box, and start one agent on both",
		Long: "`comments pull` and `ci pull` in one: the threads and the failing checks land on the box,\n" +
			"then one agent per PR works both, fixing or answering each thread and fixing each check.\n" +
			"With no PR named it does every box branch with a PR, all their agents at once.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runPullAll(args) },
	}
	c.Flags().StringVar(&flagPR, "pr", "", "PR number or URL (default: every box branch with a PR)")
	c.Flags().BoolVar(&flagAll, "all", false, "include resolved threads, and list passing checks in the CI index")
	c.Flags().IntVar(&flagLogLines, "log-lines", defaultLogLines, "lines of each failed log to keep, from the end")
	c.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be written, send nothing")
	c.Flags().BoolVar(&flagNoAgent, "no-agent", false, "write the files and stop, starting nothing on the box")
	c.Flags().StringVar(&flagAgent, "agent", "", "run this command on the box instead of the configured harness")
	c.Flags().StringVar(&flagRepoDir, "repo-dir", "", "checkout on the box to run it in (default ~/projects/<repo>)")
	return c
}

// pullTarget writes the PR's review threads to the box and readies the agent that works them.
func pullTarget(cfg Config, target Target) (*agentJob, error) {
	threads, reviews, err := Fetch(&target, warn)
	if err != nil {
		return nil, err
	}
	if !flagAll {
		kept := threads[:0]
		skipped := 0
		for _, t := range threads {
			if t.Meta.Resolved {
				skipped++
				continue
			}
			kept = append(kept, t)
		}
		threads = kept
		if skipped > 0 {
			fmt.Printf("skipped %d resolved thread(s); --all includes them\n", skipped)
		}
	}
	sort.SliceStable(threads, func(i, j int) bool {
		if threads[i].Meta.Path != threads[j].Meta.Path {
			return threads[i].Meta.Path < threads[j].Meta.Path
		}
		return threads[i].Meta.Line < threads[j].Meta.Line
	})

	remotePath := target.RemotePath(cfg.RemoteDir)
	co, err := targetCheckout(cfg, target)
	if err != nil {
		return nil, err
	}

	// Read what is already on the box so drafts survive a re-pull.
	var lock *remoteLock
	if !flagDryRun {
		lock, err = lockRemote(cfg, co, target.Repo)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
	}
	existingDir, err := fetchDir(cfg.Host, remotePath)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(existingDir)
	onBox, _, err := loadThreadFiles(existingDir)
	if err != nil {
		return nil, err
	}
	existing := byCommentID(onBox)
	unseen := unseenReviews(reviews, existingDir)

	outDir, err := os.MkdirTemp("", "sand-pull-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)

	var news, updated, replied int
	for i := range threads {
		t := &threads[i]
		if old, ok := existing[t.Meta.CommentID]; ok {
			t.Merge(old)
			if t.Sent() {
				replied++
			} else {
				updated++
			}
		} else {
			news++
		}
		body, err := t.Render()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(outDir, t.Filename()), []byte(body), 0o644); err != nil {
			return nil, err
		}
	}
	index := RenderIndex(target, threads, reviews, time.Now().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(outDir, "index.md"), []byte(index), 0o644); err != nil {
		return nil, err
	}

	// Review summaries are counted out loud because they are the only feedback a PR can carry
	// with no thread behind it: a reviewer whose findings were all outside the diff produces
	// zero threads, and a line that said only "0 thread(s)" read as "nothing came back" while
	// index.md held the review.
	summary := fmt.Sprintf("%s#%d %q: %d thread(s) — %d new, %d updated, %d already replied",
		target.Slug(), target.Number, target.Title, len(threads), news, updated, replied)
	if len(reviews) > 0 {
		summary += fmt.Sprintf("; %s in index.md (%d new)", countOf(len(reviews), "review summary", "review summaries"), unseen)
	}
	fmt.Println(summary)
	for _, t := range threads {
		fmt.Printf("  %-14s %-28s @%-16s %s\n", t.Filename(), t.Location(), t.Meta.Author, t.Meta.Status)
	}

	// An agent with nothing pending would read the files, find them all answered and
	// spend a turn saying so. An unseen review summary is pending work even with no thread
	// under it, and is the only pending work on a review that landed entirely outside the diff.
	pending := len(threads) - replied
	start := !flagNoAgent && (pending > 0 || unseen > 0)
	var run AgentRun
	if start {
		if run, err = agentRun(cfg, target, co, "review", agentPrompt(target, remotePath, pending, unseen)); err != nil {
			return nil, err
		}
	}

	if flagDryRun {
		fmt.Printf("dry run: would write the above to %s:%s\n", cfg.Host, remotePath)
		if start {
			fmt.Printf("dry run: would run in %s:%s\n  %s <prompt>\n",
				cfg.Host, run.Dir, strings.Join(run.Command, " "))
		}
		return nil, nil
	}
	if err := lock.check(); err != nil {
		return nil, err
	}
	if err := sendDir(cfg.Host, outDir, remotePath); err != nil {
		return nil, err
	}
	if err := lock.Close(); err != nil {
		return nil, err
	}
	fmt.Printf("→ %s:%s (start at index.md)\n", cfg.Host, remotePath)
	if !start {
		if !flagNoAgent {
			fmt.Println("nothing pending, so no agent started")
		}
		return nil, nil
	}
	// Report whatever the agent's outcome: it may have answered most of the threads before it
	// died, and knowing which is the difference between re-running and reading them by hand.
	return &agentJob{run: run}, nil
}

func runPush(args []string) error {
	if len(args) > 0 || flagPR != "" {
		return pushReplies(args)
	}
	return eachBoxPR(pushReplies)
}

// pushReplies posts one PR's drafted replies.
func pushReplies(args []string) error {
	cfg, target, err := setup(args)
	if err != nil {
		return err
	}
	if err := target.LoadURL(); err != nil {
		return err
	}
	remotePath := target.RemotePath(cfg.RemoteDir)
	co, err := targetCheckout(cfg, target)
	if err != nil {
		return err
	}
	var lock *remoteLock
	if !flagDryRun {
		lock, err = lockRemote(cfg, co, target.Repo)
		if err != nil {
			return err
		}
		defer lock.Close()
	}

	dir, err := fetchDir(cfg.Host, remotePath)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Only sent markings travel back. The fetched snapshot also contains index.md,
	// other replies and the CI directory, none of which this command owns.
	markedDir, err := os.MkdirTemp("", "sand-sent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(markedDir)

	files, failed, err := loadThreadFiles(dir)
	if err != nil {
		return err
	}
	if len(files)+failed == 0 {
		return fmt.Errorf("%w: no threads at %s:%s; `sand comments pull` pulls them first", errNothingToDo, cfg.Host, remotePath)
	}

	// Every reply quotes the commit that fixed the thread, and signing the branch rewrites
	// those hashes, so posting first publishes hashes that are about to stop existing.
	// Only worth checking when there is something to post.
	g := gitCmd{out: os.Stdout}
	branchRef := ""
	var branch *branchIndex
	// What this account has already posted, per thread. The box's `status: sent` is a
	// cache of this and can be lost (see the posted map below), so GitHub is asked.
	posted := map[int64][]string{}
	if pendingReplies(files) > 0 {
		if err := requireSignedCommits(target); err != nil {
			if !flagDryRun {
				return err
			}
			warn(err.Error())
		}
		if p, err := alreadyPosted(target); err != nil {
			// Fail closed. Posting without knowing what is already there is how the same
			// reply goes out twice, and every subscriber gets notified twice.
			if !flagDryRun {
				return fmt.Errorf("cannot tell which replies are already on %s#%d, so nothing was posted: %w",
					target.Slug(), target.Number, err)
			}
			warn(fmt.Sprintf("cannot check for replies already posted: %v", err))
		} else {
			posted = p
		}
		if target.Branch != "" {
			branchRef = flagRemote + "/" + target.Branch
			// The hashes are checked against the pushed branch, so a stale tracking ref
			// would condemn perfectly good commits. Offline, this fails and the checks
			// below degrade to "cannot say".
			_, _ = g.capture("fetch", "--quiet", flagRemote)
			// Read once, here, rather than once per reply: every recorded hash is matched
			// against the same branch, and a round answers several threads.
			branch = newBranchIndex(g, branchRef)
		}
	}

	var sent, skipped, already, recovered int
	for _, tf := range files {
		f, raw, t := filepath.Join(markedDir, filepath.Base(tf.path)), tf.raw, tf.thread
		switch {
		case t.Sent():
			already++
			continue
		case t.Reply == "":
			skipped++
			continue
		}

		name := filepath.Base(f)

		// Posted last time, but the box never found out: the marking write is the step
		// after the POST, and anything from a dropped ssh to a Ctrl-C lands in between.
		// Re-marking it is the whole recovery; posting it again is what we are avoiding.
		if alreadySaid(posted[t.Meta.CommentID], t.Reply) {
			fmt.Printf("%s: this reply is already on the thread, marking it sent\n", name)
			if err := markSent(f, raw, &t, ""); err != nil {
				warn(fmt.Sprintf("%s: %v", name, err))
			}
			recovered++
			continue
		}
		if t.Meta.Commit == "" {
			warn(fmt.Sprintf("%s: no commit recorded, posting the reply without one", name))
		} else if branchRef != "" {
			// The box had no key, so what the agent wrote down is the hash of an unsigned
			// commit that signing has since replaced.
			switch h, state := commitOnBranch(g, t.Meta.Commit, branch); state {
			case commitMoved:
				fmt.Printf("%s: signing moved %s to %s\n", name, t.Meta.Commit, h)
				t.Meta.Commit = h
			case commitGone:
				warn(fmt.Sprintf("%s: commit %s is not on %s and nothing there matches it; "+
					"posting the reply without a dead link", name, t.Meta.Commit, branchRef))
				t.Meta.Commit = ""
			case commitAmbiguous:
				warn(fmt.Sprintf("%s: %s matches more than one commit on %s (%s); left pending rather "+
					"than quoting a guess (say which in `commit:` and re-run)",
					name, t.Meta.Commit, branchRef, h))
				failed++
				continue
			case commitUnknown:
				warn(fmt.Sprintf("%s: cannot check %s against %s from this checkout, posting it as recorded",
					name, t.Meta.Commit, branchRef))
			}
		}
		body := composeReply(target, t)
		if flagDryRun {
			fmt.Printf("--- %s → comment %d (%s)\n%s\n", name, t.Meta.CommentID, t.Location(), body)
			sent++
			continue
		}

		if sent > 0 {
			time.Sleep(betweenPosts)
		}
		if err := lock.check(); err != nil {
			return err
		}
		url, err := Reply(target, t.Meta.CommentID, body)
		if err != nil {
			// One bad comment id or one throttle must not cost the rest of the batch.
			warn(fmt.Sprintf("%s: %v (left pending, safe to re-run)", name, err))
			failed++
			continue
		}
		sent++
		fmt.Printf("posted %s (%s) → %s\n", name, t.Location(), url)

		if err := markSent(f, raw, &t, url); err != nil {
			// The reply is out. Losing this write is survivable now: the next run reads
			// the thread off GitHub and marks it rather than posting it again.
			warn(fmt.Sprintf("%s: posted, but could not mark it sent locally: %v", name, err))
		}
	}

	if flagDryRun {
		fmt.Printf("dry run: %d reply(ies) would be posted, %d skipped\n", sent, skipped)
		return nil
	}
	// "Already posted" apart from "no reply": a round whose replies went out earlier, from the
	// sweep or another up, read as "10 skipped" and looked like nothing was posted.
	fmt.Printf("%d posted, %d already posted, %d with no reply, %d failed", sent, already, skipped, failed)
	if recovered > 0 {
		fmt.Printf(", %d already posted and re-marked", recovered)
	}
	fmt.Println()
	if sent+recovered > 0 {
		// Carry the markings back, so the usual case costs no GitHub calls next time. This
		// failing is no longer a double-post: it is a slower next run.
		if err := lock.check(); err != nil {
			return err
		}
		if err := sendDir(cfg.Host, markedDir, remotePath); err != nil {
			warn(fmt.Sprintf("could not mark replies sent on %s (%v); nothing was posted twice, "+
				"the next run reads the thread from GitHub and re-marks them", cfg.Host, err))
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d reply(ies) failed", failed)
	}
	return lock.Close()
}

// alreadyPosted asks GitHub what this account has already replied on each thread of the PR.
//
// The box's `status: sent` is only a cache of this. It is written after the POST, so every
// way of dying in between (dropped ssh, rebooted box, full disk, Ctrl-C in a batch that
// sleeps a second between replies) leaves a reply posted and recorded as pending, and the
// message telling the operator to re-run then posts it again. GitHub is the copy that
// cannot be lost, so it is the one that decides.
func alreadyPosted(t Target) (map[int64][]string, error) {
	viewer, err := ViewerLogin()
	if err != nil {
		return nil, err
	}
	threads, _, err := Fetch(&t, func(string) {}) // warnings belong to pull, not here
	if err != nil {
		return nil, err
	}
	return PostedReplies(threads, viewer), nil
}

// markSent records the reply in the thread file's front matter, leaving the body untouched.
// An empty url means the reply was found already on GitHub rather than posted just now, so
// there is no new comment to link.
func markSent(path, raw string, t *Thread, url string) error {
	t.Meta.Status = StatusSent
	if t.Meta.RepliedAt == "" {
		t.Meta.RepliedAt = time.Now().Format(time.RFC3339)
	}
	if url != "" {
		t.Meta.ReplyURL = url
	}
	out, err := ReplaceFrontMatter(raw, t.Meta)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

func pendingReplies(files []threadFile) int {
	n := 0
	for _, tf := range files {
		if tf.thread.Reply != "" && !tf.thread.Sent() {
			n++
		}
	}
	return n
}

// requireSignedCommits fails when GitHub does not report every commit of the PR as
// verified, naming the offenders and the command that fixes them.
func requireSignedCommits(t Target) error {
	unverified, err := UnverifiedCommits(t)
	if err != nil {
		return fmt.Errorf("checking commit signatures: %w", err)
	}
	if len(unverified) == 0 {
		return nil
	}
	branch := t.Branch
	if branch == "" {
		branch = "<branch>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d commit(s) on %s are not signed:", len(unverified), branch)
	const show = 5
	for i, c := range unverified {
		if i == show {
			fmt.Fprintf(&b, "\n  ... and %d more", len(unverified)-show)
			break
		}
		fmt.Fprintf(&b, "\n  %s %q — %s", short(c.SHA), c.Subject, c.Reason)
	}
	fmt.Fprintf(&b, "\nsign them first, then push the replies:\n  sand sign %s", branch)
	return fmt.Errorf("%s", b.String())
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// composeReply is what actually lands on GitHub: the agent's words, then the commit
// that fixed it. A reply with no commit reference is half an answer, so the link is
// part of the format rather than something to remember.
func composeReply(t Target, th Thread) string {
	body := strings.TrimSpace(th.Reply)
	if c := strings.TrimSpace(th.Meta.Commit); c != "" {
		body += fmt.Sprintf("\n\nFixed in [`%s`](%s)", c, t.CommitURL(c))
	}
	return body
}

// threadFile is a thread as it exists on the box: where it is, what it says, and what
// parsed out of it. push needs the raw text to rewrite only the front matter.
type threadFile struct {
	path   string
	raw    string
	thread Thread
}

// loadThreadFiles reads the thread files in dir, in name order, warning about and
// skipping any it cannot parse — bad reports the number skipped. Neither caller should
// die over one mangled file, but push counts them: a file it cannot read may be holding
// a reply that will now never go out.
func loadThreadFiles(dir string) (files []threadFile, bad int, err error) {
	paths, err := filepath.Glob(filepath.Join(dir, "c-*.md"))
	if err != nil {
		return nil, 0, err
	}
	sort.Strings(paths)
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, bad, err
		}
		t, err := Parse(string(raw))
		if err != nil {
			warn(fmt.Sprintf("%s: %v (skipped)", filepath.Base(p), err))
			bad++
			continue
		}
		files = append(files, threadFile{path: p, raw: string(raw), thread: t})
	}
	return files, bad, nil
}

// unseenReviews counts the review summaries that were not in the copy of index.md already on
// the box. A summary has no reply to persist and so no file of its own, which leaves the last
// index.md as the only record of what the box has already been shown; a review URL carries its
// id and is stable, so its presence in that file is the whole test. A missing or unreadable
// index.md (the first pull) makes every review unseen, which starts an agent that has nothing
// new to do rather than silently skipping one that does.
func unseenReviews(reviews []Review, existingDir string) int {
	old, err := os.ReadFile(filepath.Join(existingDir, "index.md"))
	if err != nil {
		return len(reviews)
	}
	n := 0
	for _, r := range reviews {
		if !bytes.Contains(old, []byte(r.URL)) {
			n++
		}
	}
	return n
}

// countOf is "1 thing" / "2 things", for counts a person reads rather than scans. The rest of
// the output says "thread(s)" because it is a fixed-width list; a sentence cannot.
func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// byCommentID keys thread files by the comment they reply to, for the merge on re-pull.
func byCommentID(files []threadFile) map[int64]Thread {
	out := make(map[int64]Thread, len(files))
	for _, f := range files {
		out[f.thread.Meta.CommentID] = f.thread
	}
	return out
}

// recordPublication writes a ticket's published.md once its PR is open and verified: the PR, its
// URL and the signed head, the record the run board reads as "its PR is open". It is written for
// a PR up opened and for one already open, so a PR opened before this existed gets one on its next
// up. A branch that is not a ticket's has none. Failing to write it is a warning: the PR is open.
func recordPublication(cfg Config, target Target, branch string) {
	key := target.Ticket
	if key == "" {
		var ok bool
		if key, ok = ticketFromBranch(cfg.BranchPrefix, branch); !ok {
			return
		}
	}
	if err := recordOpened(target.Slug(), key, target.Number); err != nil {
		warn(fmt.Sprintf("%s's PR is open, but this Mac could not record it, so a withdrawal will not close it: %v", key, err))
	}
	head, err := gitCmd{out: io.Discard}.capture("rev-parse", flagRemote+"/"+branch)
	if err != nil {
		warn(fmt.Sprintf("%s's PR is open, but its published.md was not written: %v", key, err))
		return
	}
	td := remoteQuote(target.ticketPath(cfg.RemoteDir, key))
	cmd := boxShell(cfg.Host, "[ -d "+td+" ] || exit 0; cat > "+td+"/.published.md.tmp && mv "+td+"/.published.md.tmp "+td+"/published.md")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("---\npr: %d\nurl: %s\nhead: %s\npublished_at: %s\n---\n",
		target.Number, target.URL, strings.TrimSpace(head), time.Now().UTC().Format(time.RFC3339)))
	if out, err := cmd.CombinedOutput(); err != nil {
		warn(fmt.Sprintf("%s's PR is open, but its published.md was not written on %s: %v (%s)", key, cfg.Host, err, strings.TrimSpace(string(out))))
	}
}

// checkPublishable refuses to open a ticket's PR when the ticket is withdrawn or merged, or when
// its branch has a PR the operator closed without merging. Closing one is the operator saying
// no, and reopening it on GitHub is how they take that back.
func checkPublishable(cfg Config, target Target, branch string) error {
	td := remoteQuote(target.ticketPath(cfg.RemoteDir, target.Ticket))
	out, err := boxShell(cfg.Host, "for f in withdrawn merged; do [ -e "+td+"/$f.md ] && echo $f; done; true").Output()
	if err != nil {
		return fmt.Errorf("reading %s on %s: %w", target.Ticket, cfg.Host, err)
	}
	if state := strings.TrimSpace(string(out)); state != "" {
		return fmt.Errorf("%w: %s is %s", errNothingToDo, target.Ticket, strings.Fields(state)[0])
	}
	var closed []struct {
		Number      int    `json:"number"`
		HeadRefName string `json:"headRefName"`
		MergedAt    string `json:"mergedAt"`
	}
	if err := ghJSON(&closed, "pr", "list", "-R", target.Slug(), "--head", branch, "--state", "closed",
		"--json", "number,headRefName,mergedAt"); err != nil {
		return fmt.Errorf("asking GitHub for %s's closed PRs: %w", branch, err)
	}
	for _, pr := range closed {
		if pr.HeadRefName == branch && pr.MergedAt == "" {
			return fmt.Errorf("%w: #%d on %s was closed without merging; reopen it on GitHub to publish again",
				errNothingToDo, pr.Number, branch)
		}
	}
	return nil
}
