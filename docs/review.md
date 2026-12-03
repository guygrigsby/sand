# PR review comments: `sand pr review`, `sand comments pull` / `push`

Pull starts its agent in the box worktree for the PR's branch, else the primary checkout
(`docs/workflow.md`). PR files keep their paths; the lock is the checkout's, below.

## New comments: `sand pr review`

New findings travel separately from replies. An agent reviewing a local box branch writes
`review.md` and one `comment-NNN.md` per finding beneath
`<remote_dir>/<owner>/<repo>/reviews/<branch>/`. The manifest pins the branch and full head commit;
each comment's YAML front matter carries `path`, `line` and diff `side`, and its Markdown body is
sent unchanged.

On the Mac, `sand pr review [pr]` resolves the PR (the checked-out branch by default), rejects a
draft for any other branch or commit, and creates all comments atomically through the create-review
endpoint. It omits the review event so GitHub leaves the result pending for a human to inspect and
submit. Success consumes the branch draft, failure preserves it, and `--dry-run` only validates
and previews. This path never calls the threaded reply endpoint.

No draft for the branch is the common case, not a fetch failure: a missing remote directory
fetches as an empty one, so the unguarded read reported a local temp path
(`/var/folders/.../sand-fetch-901660121/review.md: no such file or directory`) that says nothing
about which box path was looked at or what to do. `sand pr review` names the box path it wanted
and says to have the agent review the branch first.

- `sand comments pull [pr]`: unresolved inline review threads plus review summary bodies for
  the PR, written to `<remote_dir>/<owner>/<repo>/pr-<n>/` on the box: `index.md` plus one
  `c-<comment-id>.md` per thread. Re-running is safe; drafts on the box survive.
- `sand comments push [pr]`: reads those files back, posts each non-empty `## reply` as a
  threaded reply to the review comment it answers, marks it `status: sent`.

`pull` then starts an agent on the box on what it just wrote, in the repo checkout
(`~/projects/<repo>`, or `--repo-dir`), and returns: it prints the unit and the log's path, and
waits for nothing. The files are useless until something reads them and making a human ssh in
to type the same prompt is the step that gets skipped, so this is the default rather than a
flag. Nothing pending means no agent. `--no-agent` skips it, `--agent '<cmd>'` replaces the
command for one run.

- **`pull` reads merge conflicts with the threads.** The query it already makes asks for the PR's
  `mergeable` and base too. A PR GitHub calls `CONFLICTING` is work: `pull` says "conflicts with
  <base>", starts the agent even with no thread or review pending, and its prompt asks it to merge
  `origin/<base>`, resolve each conflict on its merits, test and commit, never rebasing. The next
  `up`, or watch once the agent finishes, signs and pushes the merge with the replies. This
  covers every pulled PR; watch's own conflict merges (ADR 0005) cover only approved tickets.
- **No Mac command waits for an agent.** `pull` used to stream the agent's log and read the
  threads back when it ended, which held the operator's terminal, and a Rex shortcut with it,
  for as long as the agent worked. Now every command that starts agents (`new`, `pull`,
  `comments pull`, `ci pull`, `pr create`, `issue create "<brief>"`) starts their units and
  returns. What it printed afterwards is on the run board, a failed run is a `sand watch`
  notification, and `sand status` counts the drafted replies. `issue create "<brief>"` cannot
  publish in the same command any more: it starts the drafting agent, and `sand issue create`
  opens the draft once it is written.

The prompt names only the PR, the directory and the counts, and points at the skill for
everything else. Two copies of the rules is two versions of the rules.

## A review body with no thread under it is still work

A reviewer whose findings all fall outside the diff cannot leave an inline comment: GitHub
rejects a comment on a line the diff does not contain, so a tool like CodeRabbit puts the whole
finding in the review body and the PR ends up with real feedback and zero threads. That case
went missing twice over. The summary line counted only threads, so a pull that fetched a review
printed `0 thread(s)` and read as "nothing came back"; and the agent started on
`threads - replied > 0`, so nobody worked it. Both now count unseen review summaries too.

"Unseen" is decided against the copy of `index.md` already on the box, by looking for the
review's URL in it. A summary has no reply to persist and so, unlike a thread, no file of its
own to hold a `status:` — the last `index.md` is the only record of what the box has been
shown, and a review URL carries its id and never changes. A first pull, or an `index.md` that
cannot be read, counts every review as unseen: starting an agent that finds nothing new costs a
turn, and skipping one that had work costs the review. The prompt tells the agent these are
read-only, because there is no `## reply` slot to write into and nothing of its answer goes
back to GitHub; what it did with them comes out in its final report instead.

The agent runs as a `systemd --user` unit on the box (`internal/sand/run.sh`, below), under
`flock -n` on `<remote_dir>/locks/<repo>.lock`, held for the whole run.
Two agents in one checkout is not a race to lose, it is a corrupted working tree: they edit the
same files, commit over each other and answer the same thread twice. It is also easy to cause,
since `pull` is one command per PR, two PRs share a repo, and an operator who thinks a run has
stalled re-runs it. A missing `flock` on the box is a stop, not a fallback to running unlocked.
The primary checkout's lock is keyed by repo rather than by its path, so two `--repo-dir` runs of
one repo wait on each other: over-locking costs a wait, under-locking costs the tree. A linked
worktree gets `<repo>@<path>.lock`, from the absolute path git reports for it, so one tree cannot
be named two ways. It used to share the repo lock, and that made running every PR's agent at once
impossible: the second agent found the lock taken while working in a different tree. Every PR's
files are in their own `pr-<n>/`, and a branch is in one worktree, so the per-tree lock still
covers the same drafts the shared one did. Every branch with no linked worktree resolves to the
primary checkout, and they still share its one lock. `flock -n` is
silent on failure, so `run.sh` uses exit codes (111 taken, 112 no checkout, 113 no flock,
114 no harness, 115 no systemd user manager) and `runError` turns them into the message.

**Runs are units, not ssh sessions.** The agent used to live inside the ssh command the Mac held
open, so Ctrl-C, a closed Rex session or a dropped connection killed it mid-edit. That stopped
mattering little once several agents run at once from one shortcut and the work takes an hour.
`run.sh start` checks the checkout, flock, the harness and the lock, then hands the harness to
`systemd-run --user` and returns. Nothing follows the run after that. The script travels on stdin with every call, so the box has nothing installed and nothing to go
stale, the same reason the skill comes from the Mac's binary.

- **Each run has a directory**, `<remote_dir>/<owner>/<repo>/runs/<id>/`: `run.md` (kind,
  command, session id, unit, checkout, start time and the prompt), `log` (everything the
  harness printed) and `end.md` (outcome, exit code, time, systemd's own result). The Mac writes
  `run.md` before the unit starts, so no run exists without its record. `ExecStopPost` writes
  `end.md`, because the agent can end long after the ssh that started it is gone.
- **The outcome is finished, failed, stopped or lost.** `systemctl stop` is told apart from a
  crash by systemd's own variables (`EXIT_CODE=killed`, `EXIT_STATUS=TERM`, `SERVICE_RESULT=success`).
  A unit gone with no end recorded is lost, which is a reboot. `run.sh follow` used to write
  `lost` for one, and went with following. Now every dispatch asks systemd about each run with no
  `end.md` and writes `outcome: lost` for one whose unit systemd no longer knows, two minutes or
  more after it started, so Retry and nahid see it fail. After a reboot nothing ends to start a
  dispatch, so `sand watch` starts one each time it connects.
- **A ticket's run carries its key in systemd**, `Environment=SAND_TICKET=<key>`, set when the unit
  is created, and read with `systemctl --user show -p Environment`. The run board finds an
  assignment's running units this way to stop them on a withdrawal. `run.md` says the same thing,
  but the agent can rewrite it and slip out of a withdrawal, while a unit's properties are
  systemd's. `run.sh` checks the key's shape too, because systemd splits that value on spaces.
- **sand gives the harness its session id** (`--session-id`, both harnesses take one), so a run can
  be resumed by what `run.md` says, whatever the harness printed. An `--agent` command has none.
- **The unit's environment is the user manager's plus `PATH`.** The ssh command used to get
  whatever zsh sourced from `~/.zshenv`. A variable a harness needs goes in
  `~/.config/environment.d/*.conf` on the box.
- **A unit needs a user manager that outlives the login**: `loginctl enable-linger` on the box.
  Without one, `start` stops with that command.

Pull and push acquire that same lock before reading the box's files and hold it through the
upload. A dedicated SSH connection holds the lock until its stdin closes; a lost connection
aborts further writes. Pull releases it before starting the agent, which takes its own lock.
This applies to `--no-agent` too: it controls agent startup, not whether overwriting an active
agent's drafts is allowed. Dry runs acquire no lock and write nothing. Push sends back only
the thread files it marked sent, never the fetched index or CI directory. Uploading the whole
snapshot used to replace unrelated CI notes written while replies were being posted.

- **The codes are outside 64-78 on purpose.** They were sysexits values, and flock reports its
  own failures in that range: it exits 69, `EX_UNAVAILABLE`, when it cannot exec the command.
  That was this tool's code for "no flock", so a harness missing from the box's PATH printed
  `cannot lock <box>:<dir>, so no agent was started`, a lock that was never the problem, and no
  mention of the binary that was. 111 and up collides with neither sysexits nor the shell's
  126/127 nor an agent's own status.
- **The remote line prepends `$HOME/.local/bin:$HOME/bin:$HOME/go/bin` to PATH, then checks the
  harness is there.** `ssh box '<cmd>'` is a non-interactive, non-login shell: on a zsh box
  `.zshrc` is never sourced, so PATH is the shell's compiled-in default and every agent CLI,
  which installs under `$HOME`, is invisible over ssh however well it works in a terminal on the
  same box. The three dirs are a guess at the usual layout rather than a fix for every one, so
  the check comes before the lock and the error says what the operator can do about it: put the
  binary somewhere `~/.zshenv` exports, link it into `~/.local/bin`, or point `harness` at one
  that is installed. Guessing more paths (a node version directory, a pyenv shim) is guessing at
  another machine's install, which is what the message is for.

`sand pull` is `comments pull` and `ci pull` in one. It writes a PR's threads and its failing
checks, then starts one agent whose prompt covers both. Run separately, the second pull's agent
found the checkout locked by the first's, so taking a whole review round from one shortcut needed
the two in one prompt.

With no PR named, pull and push work on every box branch with an open PR (`docs/workflow.md`);
pulls start all their agents at once. A number or a PR URL works on that PR alone.

**Which PR a branch has is asked by repo, never guessed from the remotes.** `gh pr view` with no
argument works the head repo out of the local remotes, and the box is one of them: in another
repo it read `box:projects/other` as owner `projects`, looked for a head of `projects:<branch>`,
and reported no open PR for a branch whose PR was open. The one list of open PRs passes `--repo`.

## Things that are the way they are on purpose

- **`gh` is the GitHub client.** No token ever enters this program. Threads come from one
  GraphQL query (`isResolved` exists nowhere else); replies go through
  `POST /repos/{o}/{r}/pulls/{n}/comments/{id}/replies`.
- **Replies target the first comment of a thread.** The API rejects replies to replies, which is
  why files are named after that comment id.
- **Replies post one at a time, with a delay and `Retry-After`-aware backoff.** That endpoint
  sends notifications and is the documented way to trip secondary rate limits. Do not
  parallelise it.
- **`## reply`, `commit:` and `status:` belong to the box.** Everything above the reply heading is
  regenerated by every pull; those three are merged forward. Breaking that loses an agent's work
  mid-review.
  A sent reply is the exception when a reviewer follows up: pull finds the posted reply by URL
  (or its body for legacy and recovered markings), checks later messages and reopens the thread
  with an empty draft and commit. The earlier reply remains in the conversation. Our own later
  messages do not reopen it, and an unsent draft always survives a re-pull. If the posted reply
  was deleted, `replied_at` supplies the boundary when available.
- **Review summary bodies are read-only context.** GitHub has no threaded reply for them.
- **The transfer sets `COPYFILE_DISABLE=1` and sweeps `._*` off the box.** bsdtar on the Mac
  archives an AppleDouble sidecar per file, so every pull left `._index.md` beside `index.md` on
  the box: files the agent lists and reads, and files a `*.md` glob matches (`c-*.md` and
  `ci-*.md` did not, `sand pr review`'s did). `sendDir` deletes them after unpacking because
  boxes already hold a pile of them and nothing sand writes starts with `._`; the review draft
  loader skips hidden names for the dirs `sendDir` never touches.
- **The diff fence outruns the hunk.** Nothing in a thread file can be written with a fixed
  three-backtick fence: review a markdown file and the hunk arrives with fences in it. An added
  line is safe, `+` cannot start a fence, but an unchanged line is prefixed with one space and
  CommonMark allows three, so a context ``` closes the block and the rest of the hunk renders as
  prose. `fence()` picks a run longer than the longest one inside. Comment bodies are safe for a
  different reason, `quote()` blockquotes every line of them, which is also why a comment cannot
  forge a bare `## reply`.
- **`push` refuses to post while any commit on the PR is unverified**, listing the offenders and
  the `sand sign <branch>` that fixes them. GitHub's own `commit.verification` is the authority
  (`repos/{o}/{r}/pulls/{n}/commits`, paged by hand), not the Mac's checkout: what a reply quotes
  is the pushed history. Only checked when there is actually a reply to post, so a re-run with
  everything sent stays a no-op, and `--dry-run` warns instead of failing so the preview works.
- **Every command that writes anywhere but this Mac takes `--dry-run`:** `comments pull`,
  `comments push`, `ci pull`, `sign`, and `skill install --remote`, which writes the skill on
  the box. Plain `skill install` and `config init` write only local files.
- **`push` re-points a `commit:` that signing moved.** The agent on the box commits without a
  key and records that hash; signing then re-creates the commit, so the recorded hash stops
  existing exactly when the branch becomes postable, and every earlier round's replies would
  link to nothing. Before posting, each recorded commit is looked up on `<remote>/<branch>`:
  on it already, quote it as is; missing but matched by tree and subject, quote the replacement
  and say so; missing with no match, warn and post the reply without a dead link; unknowable
  here (no such ref, no such object), warn and post anyway, because a hash this checkout cannot
  reason about is not evidence that it is wrong; matched by more than one commit, hold that reply
  too, because tree plus subject is an identity claim and a duplicate on the branch (a
  cherry-pick, a merge that brought a copy back) makes it false, so quoting either is a coin
  flip. The corrected hash is written back to the box
  by the front matter rewrite that marks it sent. This is why `push` takes `--remote`.
- **A 422 on every reply is a pending review on the PR, not a bad thread.** The replies
  endpoint attaches each reply to a fresh pending review, GitHub allows one pending review
  per user per PR, and a review draft left unsubmitted in the web UI therefore rejects every
  reply with `user_id can only have one pending review per pull request`. The draft is
  visible only to its owner: `gh api repos/{o}/{r}/pulls/{n}/reviews`, check its comments
  are nothing worth keeping, `DELETE` it, re-run. The sub-error used to be dropped with the
  rest of the `errors` array; `httpError` now prints it.
- **`push` rewrites only the front matter** of a file it has posted, so the conversation text
  stays byte-identical to what pull wrote.
- **"Already posted" is answered by GitHub, not by `status:` on the box.** The POST goes out and
  then the box is told, and everything in between is a way to lose the telling: a dropped ssh, a
  rebooted box, a read-only disk, Ctrl-C during the second between two replies. The operator then
  re-runs, which is what every message here tells them to do, and the reply used to go out again
  and notify every subscriber again. So before posting anything, `push` reads the threads once
  more and collects what the authenticated account (`gh api user`) has already said on each of
  them; a draft contained in one of those is marked sent and skipped, counted as "already posted
  and re-marked". Containment rather than equality, because what gets posted is the draft plus a
  commit link and re-pointing can change that hash between runs. No second file, no local ledger:
  the state that decides is the state that cannot be lost. `e2e_test.go` proves it by making the
  box dir unwritable at the moment of the POST.
  - **That check failing is a stop, not a warning.** Not knowing what is on a thread is exactly
    the state where posting duplicates, so a fetch error refuses the whole run and says nothing
    was posted. `--dry-run` warns instead, because a preview that cannot reach GitHub is still a
    useful preview.
  - **Losing the marking is a warning, not an error.** By then the replies are on GitHub and
    exiting non-zero says the opposite. The message names what happens next: nothing was posted
    twice, the next run re-marks them.
