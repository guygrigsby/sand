# Moving work: `status`, `issue create`, `new`, `up`, `shot`

## No PR named: every branch on the box

With no PR or branch named, `status`, `sign`, `up`, `comments pull`/`push`, `ci pull`, `pr review`
and `pr create` work on every branch checked out on the box: the primary checkout's and each
linked worktree's, skipping a detached HEAD and the protected branches. One ssh call lists the
checkouts (`git worktree list`) and one `gh pr list --repo` call matches each branch to its open
PR, so the cost does not grow with the number of worktrees. A command that needs a PR skips a
branch without one.

- **The box decides, not the Mac's current branch.** The commands are bound to keys in Rex, which
  cannot type a PR number, so the default has to be right with no input. The Mac's branch was the
  default before, and it is only where the Mac happens to be. Following the box by switching the
  Mac's branch was the obvious fix and was rejected: it reintroduces the `git switch` that failed
  on any uncommitted file there, which is what the section below removed, and nothing downstream
  needs the Mac on the branch.
- **The pending work picks what each branch gets.** A branch is pulled for only if it has a PR, an
  agent starts only for pending threads or failing checks, `push` posts only drafted replies, `up`
  opens a PR only from a finished draft. So acting on every branch never does work nobody queued,
  and a branch with nothing to do is listed as `nothing` with the reason.
- **One branch failing never stops the others.** Each runs in turn, and the run ends with a line per
  branch: `ok`, `nothing` and why, or `FAILED` with the whole error. That error is the instruction,
  what to fix, then run the same command again, and the rerun redoes only what is left, because
  signed commits stay put and posted replies are recognised. The exit status is a failure if any
  branch failed, so a shortcut does not read as a clean run.
- **`up` adopts a branch made by hand as a ticket, asked once** (ADR 0008). A box branch with no
  PR, ticket, issue or draft gets one dialog: adopt it as a task? On a yes it is numbered under
  the run board's lock, gets `ticket.md` with `source: adopted`, and is adopted and approved on
  the Mac. Then the drafting agent writes its PR, and it is any ticket from there: audit, peer
  review, findings answered by a fresh agent, and the sweep opens the draft PR. A no is
  remembered. Every PR sand opens is a draft.
- **`up` skips a PR's branch with nothing to do.** When the box's head is the PR's head on GitHub
  there is nothing to sign, push or verify, and with no reply drafted nothing to post, so the
  branch is a `nothing` line in the summary without an import, a fetch or a GitHub query. Which
  PRs have a reply drafted is one ssh for the repo. If that read fails nothing is skipped: doing
  the work is the safe way to be wrong.
- **Agents run at once; the rest runs in turn.** Pulls and `pr create` ready every branch first, then
  start all their agents together, each in its own checkout under its own lock, and return with
  one line per branch naming its unit. Signing stays one branch at a time: every
  run writes refs in one Mac repo and goes through one gpg agent and one pinentry, so in parallel
  they would fight over both. Replies go out one at a time for GitHub's rate limits (`betweenPosts`).
- **A ticket's draft PR opens without asking.** The operator confirmed the ticket at intake, its
  audit was answered, and a draft asks nobody for review, so `up` signs and opens it with no
  prompt, `--yes` or not (ADR 0001). Every other box branch with no PR still asks, below.
- **`--yes` answers only for branches with an open PR.** Those are work the operator is already in
  a loop with. A branch without one is something the box put forward, and the box is where an
  agent with its own git config runs. So `sign` shows its diffstat and asks, and `up` shows the
  PR's title and the start of its body and asks before signing it, whatever `--yes` says. Before
  this, the default branch was the Mac's own and the operator had chosen it; a security review
  of the fan-out found that `--yes --push` would sign and publish a branch nobody had looked at.
- **Box-reported names are checked where they enter.** A branch name from the box reaches git argv
  on the Mac, and a box can create `refs/heads/--tags`: as a fetch argument it imported every
  box tag. A name `git check-ref-format --branch` refuses is skipped with a warning. A branch that
  heads two open PRs fails and names both, since acting on either would post one's replies on the
  other. A PR list as long as its limit fails too, because a branch whose PR fell off the end
  would look like one with no PR, and `up` would open a second.
- **Each branch keeps its own "Proceed?" prompt.** It is an attestation over that branch's
  diffstat (`docs/signing.md`), so one prompt for the whole run would ask the operator to vouch for
  diffs it did not show. One reader of stdin is shared across them, because a reader per prompt
  reads ahead and swallows the next answer.
- **A box that does not answer stops the run.** ssh exiting 255 (it never reached the box) is
  retried three times with backoff, then stops with the `ssh <host> true` that reproduces it. The
  named-PR lookup below falls back to the primary checkout instead, but here a silent fallback
  would quietly drop every worktree's branch from the run.
- **Stacked branches are not handled.** Signing a branch rewrites commits another box branch may
  be built on, and that one would then carry unsigned copies the lineage check does not look for.
  Until that is built, keep branches independent of each other.

## Which box checkout: the branch picks it

Box commands find the box checkout from the branch. The branch comes from the PR, the named
branch or the box's checkout list above. One ssh call runs `git worktree list` in the box's repo
checkout (`--repo-dir`, default `~/projects/<repo>`). A linked worktree on that branch supplies the
agent directory, import URL, receive checks and return push. Otherwise the primary checkout does.

`--worktree <sandbox-path>` came first and was removed. The user typed a box path, sand read the
branch from it, then checked that branch against the PR. Git allows a branch in one worktree at a
time, so the branch already names the directory. Two flags with one meaning (`--repo-dir` and
`--worktree`) also had to be mutually exclusive. Revisit this if a box ever needs one branch in two
checkouts, which git refuses without `--force`.

A box that answers without a usable list gets the primary checkout, and the next step reports the
failure with more context than the lookup has. A box that never answered (ssh exits 255) is a stop
for every command that starts an agent or takes a lock: the primary checkout has some other branch
out, and an agent sent there would work on that one. Signing still falls back, because its import
over the same host stops before anything is rewritten.

Signing never switches the Mac's branch. A named branch that differs from the current one is signed
in its existing local worktree or in a temporary checkout. Unrelated local branches and uncommitted
files stay intact. Sand removes temporary checkouts after the run. A dirty one stays, with a
warning, so recovery cannot discard files. Before this, `sand up` from another branch switched the
Mac checkout and failed on any uncommitted file there.

Each linked worktree has its own agent lock and the primary checkout keeps the repo's, so agents in
different worktrees run at once (`docs/review.md` has why that is still safe).

## Where the work is: `sand status [pr]`

One read-only pass over all three machines, ending in one `next:` line. It decides nothing and
moves nothing.

The reason it exists is the ring's own failure mode: the box building on a lineage signing
already replaced is invisible in either machine's `git log`, because the two copies differ only
by hash. Before this, the first thing that said so was a rejected push three commands later, or
`sand sign` refusing after the operator had already committed to a round. `status` asks the same
question with nothing at stake.

- **The lineage check needs the box's commits, so it fetches them.** Whether a commit is a copy
  of a pushed one is a question about trees, and a hash on its own cannot answer it. `git fetch
  <box> <branch>` writes FETCH_HEAD and nothing else, so no ref this checkout sits on moves. It
  is the same `duplicatedOnRemote` the signing refusal uses, asked from the other side: two
  implementations of "is this commit already on the remote" would eventually disagree, and the
  one in `sand sign` is a hard stop.
- **One `git fetch <remote>` first, before the three groups.** Every count is measured against
  the remote-tracking refs, and two git fetches in one repository fight over the same lock for
  nothing. The three groups after it are three independent round trips and run at once. A failed
  fetch is a warning line, not a stop: a status that will not print because the network is down
  is a status nobody can use.
- **The box's counts come from the real parsers, not from grep over ssh.** `fetchDir` pulls the
  PR directory back (`ci/` rides along, being a subdirectory of it) and `loadThreadFiles` /
  `loadCIFiles` read it. A second implementation of "is this reply pending" is a second answer
  to it.
- **"New on GitHub" is decided by re-rendering, not by counting.** For each unresolved thread,
  merge the box's copy forward and render it the way `pull` would; different bytes mean a
  comment arrived since the pull. Comparing counts would miss a reply added to a thread that
  already has a file, which is the common case in a review loop.
- **The dirty count on the box excludes untracked files.** What blocks the realigning push at
  the end of signing is a modified tracked file. Counting a stray build artifact as a reason to
  stop would be a false alarm on every run.
- **A branch with no open PR is a normal thing to ask about**, unlike every other command here,
  so `status` uses `currentBranchPR` and skips the GitHub half rather than failing.
- **The `next:` order is the design.** The two states that stop everything (a duplicated
  lineage, an agent holding the lock) come before the work that is ready to publish, which comes
  before the work to bring over. Everything below the line it prints is still true and is what
  the next run will say; a list of five suggestions is what this command exists not to be.

## Creating an issue: `sand issue create [brief]`

`issue create` is the outbound half that `new` did not have. From an agent conversation on the
box, ask it to write an issue. The sand skill tells it to write
`<remote_dir>/<owner>/<repo>/issue-draft/issue.md`; YAML front matter holds a one-line `title`,
and everything after it is the GitHub Markdown body. Back on the Mac, bare `sand issue create`
reads and validates that file under the repo lock, opens the issue through `gh issue create`, and
consumes the draft so a repeated command cannot create a duplicate. The body goes through
`--body-file`, so Markdown and code fences are not re-encoded by a shell argument.

No fix needs to exist, and the current branch is not an input to the issue. The agent consults
existing code and docs only when that helps clarify or verify what the user asked it to write.
The file path comes from the current repository, not its branch.

For a one-shot version, `sand issue create <brief>` starts the configured box agent under the same
repo lock and gives it the brief and exact output path before publishing. The old draft is removed
first, so an agent that exits without writing a valid `issue.md` cannot publish stale prose. More
than one argument is joined with spaces, so quoted paragraphs and ordinary words both work.
With no brief, `--dry-run` fetches and validates the existing draft but neither publishes nor
consumes it. With a brief it only previews the agent and publication steps.

The box still gets no GitHub credential. Its agent only writes the draft file; authenticated
publication stays on the Mac with every other GitHub write. Creating the issue does not start
work on it or create branches. `sand new` is the move that starts work, from Jira tickets.

## Starting tickets: `sand new [tickets.csv]`

`new` reads Jira tickets from a CSV export, or one ticket at the prompt: the key, the summary,
then the description until Ctrl-D. For each ticket it adds a worktree on the box at
`~/projects/<repo>-worktrees/<key>` on the branch `<branch_prefix>/<key>-<summary>`, from a fresh
fetch of the base. It writes `<remote_dir>/<owner>/<repo>/tickets/<key>/ticket.md`, the ticket
plus its assignment, and names an agent after a creature of Daevabad, the first name free. Then
every work agent starts at once, each a unit in its own worktree (`docs/review.md`). An agent
that finishes writes `pr-title.txt` and `pr-description.md` beside `ticket.md`, and `sand up`
opens each as a draft PR. The model and its decisions: `docs/specs/tickets.md`, `docs/adr/0001`.

- **The CSV is read by header name**, `Issue key`, `Summary` and `Description`, so column order
  and every other column stay Jira's business. Jira repeats some headers; the first wins. One bad
  row fails the whole file and names the row: a batch half imported is harder to reason about
  than fixing one line and running it again.
- **`sand new --inbox` takes the CSVs the run board left on the box, for every repo, from
  anywhere.** It reads every `<remote_dir>/<owner>/<repo>/inbox/`, and the repo comes from that
  path, not from the checkout it runs in. It used to read only the current checkout's inbox, so an
  aperture upload sat unseen while it ran in sand's checkout. That happened twice, and each time
  the message said only "nothing waiting". The run board writes one inbox per repo, so its consumer
  reads all of them, one file at a time. It first claims every waiting file by renaming it
  `F.taking`, which the page will not edit, so `done/` records exactly what was asked about. Then
  it lists the tickets, asks, assigns, and moves the file to `done/`. A declined file, or one that does not parse, moves to
  `rejected/` with `F.error` saying why. The file moves only after its tickets are assigned, so a
  run that dies leaves it waiting, and the rerun skips keys already assigned. A symlinked owner,
  repo or inbox directory is skipped with a warning, so one upload cannot start agents in another
  repo's checkout, and one bad directory does not stop the other repos.
  `docs/specs/tickets.md` has the layout the page writes.
- **Triage proposes each ticket's model before you are asked.** A Haiku pass per ticket, all at
  once and with every tool off, answers `opus`, `sonnet` or `haiku` and a reason. The
  confirmation shows them, and `y <key>=<tier>` overrides one. The intake dialog takes the same
  `<key>=<tier>` words in a text field, because a full tier otherwise left the dialog path with no
  way to send a ticket elsewhere short of a terminal. A ticket goes to the first free
  agent of its tier. The roster is twelve agents, four per tier, each bound to its tier for every
  run (`roster.go`, ADR 0002), so a full tier fails that ticket and says so. Triage that fails
  falls back to `sonnet` rather than refusing the ticket. The ticket goes to the
  harness on stdin, because claude's `--tools` takes every argument after it: a prompt passed as
  an argument left `--print` with no input, so every triage failed and every ticket went to sonnet. A typed ticket's description ends at a
  line holding only a dot, so the confirmation can still be read after it.
- **A CSV's tickets are listed and asked about before anything is assigned.** A CSV can come
  from the box's inbox, which any agent there can write, and every ticket becomes an agent's
  prompt. A ticket typed at the prompt is not asked about: the operator just wrote it.
- **A withdrawn key is refused, not reassigned.** Its worktree, branch and `tickets/<key>/` stay on
  the box after the withdrawal, and may hold work worth keeping. Assigning over them would fail at
  the worktree, or leave the new `ticket.md` beside the old `withdrawn.md`, a fresh assignment that
  reads as withdrawn. The refusal prints the commands that clear all three, which deletes that
  agent's work.
- **Work done in a session with the operator is a ticket too.** The skill tells a box agent the
  operator works with directly to set it up as `sand new` would: a Jira key or the next task
  number (the run board's rule, and it bumps `task-number`), the worktree and branch, and a
  `ticket.md` with `agent: local`. Then the run board shows it, dispatch audits and reviews it,
  and merged cleanup takes it. Two differences, both on purpose: no session is resumed with the
  checks' findings, so the agent reads `audit.md` and `peer-review.md` itself; and the Mac never
  approved it, so its PR waits for Up or `sand up`, the right gate for work done by hand.
- **A merged ticket's worktree and branch are removed, from the Mac.** The box cannot see a merge:
  it has no `gh`, and a squash leaves nothing in its git. So `cleanMerged` asks GitHub for each
  live assignment's merged PR, by its branch, and removes the worktree and branch only when the
  PR's head is the box's branch head and git finds the tree clean, all in one box line under the
  worktree's lock, so no agent is in it. That line also re-checks that the tree still holds the
  branch, rather than trusting the listing made a moment before it. Then `merged.md` records the PR, the head and when, and
  the agent is free. Anything only the box has, uncommitted changes or commits after the PR's
  head, keeps everything and is reported instead: the operator decides what that work is. A
  merged key is refused by `new` until its directory is removed, as a withdrawn one is.
- **A ticket's PR ends with `Fixes <jira_url>/browse/<key>`**, added by `up` when it opens the PR
  rather than by the agent (`docs/config.md`).
- **A task's key is a bare number**, for one-off work written on the run board with no Jira issue.
  Its branch is `<prefix>/task-<n>-<summary>`, because `<prefix>/<n>-<title>` is already a
  hand-made GitHub-issue branch, and `up` would read a bare number both ways. Its PR gets no
  Fixes line, and `jira_url` is only needed once a batch holds a Jira key.
- **A key already assigned is skipped**, and so is its agent's name. A ticket is assigned while
  `tickets/<key>/ticket.md` exists without a `withdrawn.md` beside it. Running the same CSV twice
  starts nothing twice.
- **The worktree path is absolute** (`$HOME/projects/...`), because git records the path as it
  was given and a linked worktree's agent lock is named from that record. A `~` form would name
  one tree's lock two ways.
- **Nothing happens on the Mac.** `new` used to create the branch on the Mac too, and switch the
  box's primary checkout, which allowed one issue at a time and failed on any uncommitted file.
  Every command now finds branches from the box, so the Mac needs none of it.
- **It replaced `sand new <issue-number>`**, the GitHub-issue form. A branch made by hand as
  `<prefix>/<n>-<title>` still opens from `issue-<n>/`.

- **The prefix is config, and it is required.** It was `guy/`, written into both the branch `new` made and `issueNumberFromBranch`, which is the one thing in here that could not work for a second person: their `sand new` named a branch after somebody else, and then their `sand up` could not find the issue number in a branch they had named themselves. Defaulting it to `$USER` made the same break quieter: one Mac branched as `guygrigsby/...` while the branches were actually `guy/...`, and `up` could not read its own handoff. So `init` asks, `new` refuses an unset prefix, `up` treats no branch as an issue's without one, and one implementation reads and writes it (`branchPrefix`), so the name `new` creates is by construction the name `up` parses.

## Help between agents: `sand box dispatch`

An agent stuck on a question writes `help/<id>/request.md` under its repo's sand directory: from,
to (an agent's name or a tier) and its ticket, then the question. Then it ends its turn. Every run
ending starts `sand box dispatch` on the box through the run's ExecStopPost, so the next step needs
no clock and no Mac. Dispatch takes one lock and moves each request one step, leaving a marker for
each step, so a second dispatch over the same files does nothing:

1. No `helper.md`: it checks that `from` is the ticket's agent, picks the helper, and starts it.
   The helper is the named agent, or the first agent of the asked tier other than the requester.
   It runs in the requester's worktree under that worktree's lock, at its own tier, with only read
   tools enabled: `--allowedTools=` the read tools, `--disallowedTools=` the editors and the shell, and no
   bypassed permissions. A request it cannot serve gets a `response.md` saying why, so the
   requester always hears back.
2. The helper's run has ended: its last result event becomes `response.md`.
3. Then it resumes the requester's own session with the answer: `--resume`, the requester's tier,
   its worktree. `resumed.md` records that run.

- **The operator answers on the run board.** A request `to: operator` starts no helper and waits.
  The run board lists it, writes the operator's answer to `response.md` through a rename, then
  runs `~/.sand/bin/sand box dispatch` once, and the requester resumes with the answer as with any
  helper's. Agents ended turns with a question in prose before this, as APER-124 did, and nobody
  read it. The skill now tells them to ask the operator instead.
- **Tool lists go in the one-value form, `--allowedTools=<list>`.** claude's tool flags take
  every argument after them, so the spaced form read the prompt as one more tool, and every peer
  review failed three seconds in with "Input must be provided". Helpers had the same argv.
- **A helper changes nothing.** Otherwise two agents would commit over each other in one tree, which
  is what the lock exists to stop. A manipulated agent could also ask a stronger one to make its
  changes. The harness enforces it, not the prompt: `Read`, `Grep`, `Glob` and `LS`, and no shell.
  A security review found the first version allowed `git diff`, `show`, `log` and `status`, which
  all take `--output=<file>`, and git runs any diff driver the requester's `.git/config` names.
- **Agents are not isolated from each other, and nothing here pretends they are.** Every agent,
  helper, auditor and the dispatcher runs as the box's one user. So an agent can write another's
  help request or response, or edit its own `ticket.md` and `run.md`, which dispatch reads to find
  the worktree and the session to resume. Dispatch checks what it can: keys and run ids against
  their shapes, the requester against the ticket's agent, and each tree's lock by git's own
  record of the path. Those checks stop mistakes and lazy misuse. Real separation would take a
  user per agent, and nothing in sand's threat model needs one yet. The boundary that holds is
  the ring's: no credential on the box, signing and publishing on the Mac.
- **Retry on the run board redoes one failed step.** The page writes `retry.md`, then starts a
  dispatch, which sets the failed step's markers aside as `<name>.failed-<run>.md` and takes the
  step again in the same pass; `retry.md` becomes `retried-<ts>.md` saying what it redid. The
  table is in `docs/specs/tickets.md`. Guy withdrew four tickets whose only failure was a resume
  sand broke, because withdrawing was the only button there was, and a withdrawal is final.
  Nothing retries on its own: each resume reloads the agent's whole session, which costs.
- **nahid also clears a box tree that up refused.** When signing is refused because the box's
  checkout has uncommitted tracked files, `up` writes a fix request under `fixes/<id>/`, starts a
  dispatch and says nahid has it, at most once an hour a branch. The dispatcher starts nahid in
  the tree git records for the branch only when no process has its working directory inside it
  and no tracked change is under ten minutes old, since an interactive session holds no lock and
  an editor can work from anywhere. A tree gets two such runs a day at most, counted from the
  runs, because any agent can write a request. nahid stashes
  the changes, never commits or discards them, and writes `fix.md` with how to restore them; the
  next `up` signs. Guy chose stash over commit: a commit would sign work nobody meant to commit,
  past the audit and the peer review.
- **nahid comes when a step fails** (ADR 0007). Dispatch starts it, on Fable with every tool, in
  the ticket's worktree, once for each failure and at most twice a ticket. It fixes the box and
  writes `retry.md`, writes up a sand bug in `fix.md` without touching it, or asks the operator.
  Agents can ask it too, with `to: nahid`.
- **A step that keeps failing says so.** Its error goes to `dispatch-error.md` in the help or ticket
  directory, which `up` shows, rather than repeating unseen on every dispatch.
- **The requester ends its turn rather than waiting.** A headless agent polling for a file burns
  tokens and holds the worktree's lock, which the helper needs. Resuming the session by the id sand
  gave it costs nothing while the helper works.
- **A request that arrives while the requester still runs waits.** The helper cannot take the lock,
  so the step is left for the dispatch that the requester's own end starts.

## Events: what the box tells the Mac, `sand box events`

The box knows the moment a run ends; the Mac, which alone can push, used to find out when Guy ran
a command. ADR 0003 has the design. Producers write one JSON file per fact under
`<remote_dir>/events/`, through a rename: `end.sh` writes `run.ended` for every run, and dispatch
writes `question.asked` for a question to the operator, once, with `asked.md` beside the request
to say so. `sand box
events`, run by the Mac over its own ssh, sends every file as a line, waits on inotify for the
next, and deletes a file when the Mac answers `ack <id>`, so nothing is lost while the Mac sleeps.

`sand watch` is the Mac's end: one ssh, re-opened with backoff from a second up to five minutes
when it drops, with keepalives so a dead link is noticed. It installs the box's sand first, so both
ends speak one version. `sand watch install` makes it a launchd agent that starts at login and
restarts when it dies, logging to `~/Library/Logs/sand-watch.log`. Per event:

- `question.asked`: the ticket and the agent, so the operator opens the run board, once the box
  shows the request is there and unanswered.
- `run.ended`: re-read from the run's `end.md` and `run.md`, and shown only when the run did not
  finish. Five runs a ticket would make every success noise.
- `inbox.waiting`: nothing of its own. It starts a sweep, and the sweep takes the upload.
- `publish.requested`, the run board's Up: see below.
- `ticket.withdrawn`, written by the run board after `withdrawn.md`: once the box shows the
  withdrawal, and once Guy says yes in a dialog, since closing is an action and both are box
  text, the PR this Mac recorded opening for the ticket (`~/.local/state/sand/opened/`,
  written when `up` sees it open) is closed with "Withdrawn on the run board.", and `publish.md`
  says `outcome: closed`. Nothing else: a GLM-5.3 review found the first version closed any open
  PR on a branch named for the key, in any repo gh could reach, on `withdrawn.md` that any agent
  can write. A PR the Mac never recorded, as APT-549's #3445, is closed by hand.

It also sweeps for merged tickets (above, under tickets) in the repos the `checkouts` config
names, never every repo the box has a tickets directory for, since any agent can make one and
each ticket costs a gh call. It sweeps on connecting, after every event and every 15 minutes, since GitHub cannot reach the Mac and a clock is the only sensor for a merge.
A minute at least passes between sweeps, so a burst of events costs GitHub one sweep a minute.
A ticket it had to leave is reported once per watch process.

**From the drop to the draft PR, the operator clicks once** (ADR 0004). The sweep does three things:

1. **It cleans merged tickets** (above).
2. **It takes uploads.** When a repo in `checkouts` has an upload waiting, the sweep runs `sand new
   --inbox --dialog`: triage, then one macOS dialog per CSV, naming the repo and the file and
   listing the tickets and their tiers, Decline the default, and a decline after ten minutes
   unanswered. Approve assigns them all. It reads only the inboxes of repos in `checkouts`, runs
   at most every ten minutes, and refuses a CSV of more than 12 tickets, which the dialog cannot
   show: that goes through `sand new --inbox` in a terminal. A GLM-5.3 review found the first
   version scanned every inbox on the box, named no repo or file, approved tickets past the
   twelve it showed, and could be made to ask every minute.
3. **It publishes.** For each approved, live ticket with a PR description and no `publish.md`,
   once `checkAudit` passes and GitHub has no open PR for its branch, it runs `sand up --ticket
   KEY --yes` in the repo's Mac checkout and writes `tickets/<key>/publish.md`: `opened` with the
   PR, or `failed` with the end of up's output.
4. **It merges conflicts** (ADR 0005). For an approved ticket whose open PR GitHub calls
   `CONFLICTING`, it starts a `merge` agent in the worktree, once per PR head (`merge-run.md`).
   When that run finishes with `origin/<base>` in the branch, it runs `sand sign <branch> --yes
   --push`, which signs and pushes and posts nothing. A merge that fails is reported once.
5. **It posts pulls** (ADR 0006). Every `review`, `ci` or `pull` agent the Mac starts is recorded
   under `~/.local/state/sand/pulls/`. Once its run finishes, the sweep runs `sand up <n> --yes`,
   which posts the replies, then drops the record. Before this, `up` refused the branch while the
   agent held its worktree, and the replies waited for a run of up that nothing prompted.

- **The gate is at intake, and it is recorded on the Mac.** Every ticket `sand new` assigns, from
  the prompt or the dialog, gets a file under `~/.local/state/sand/approved/<owner>/<repo>/<KEY>`.
  Only those publish on their own. Every agent on the box can write the inbox and the events, so
  with no gate anywhere an agent's CSV would end as code signed with the operator's key on
  GitHub. A ticket an agent invents is not in the ledger and never publishes.
- **What the operator approves is the ticket, not the code.** The audit and the peer review read
  the code before it publishes, and the PR is a draft. A dialog at publish was tried first: a
  GLM-5.3 review found Approve did more than it said. On a ticket with an open PR it also posted
  box-drafted replies, and the title it showed could change before the PR opened.
- **A withdrawn ticket, or a PR closed by hand, opens nothing.** `up` checks both before signing
  and again just before `gh pr create`, so the sweep, Up and a hand-run `up` over every branch all
  obey it. APT-549 got #3444 nine seconds after its withdrawal, from a sweep that had read the box
  just before, and #3445 five minutes later from `up` over every box branch. A closed, unmerged PR
  on the branch is the operator saying no; reopening it on GitHub takes that back. The sweep
  writes `publish.md` with `outcome: closed` and stops asking.
- **The automatic path only opens PRs.** A branch with an open PR is left to `sand up` by hand,
  the command that posts replies. The sweep checks GitHub first, and its `up` runs with
  `--open-only`, which refuses a branch that has a PR by the time `up` looks: a PR opened between
  the two would otherwise have its replies posted. An `up` that names no PR it opened is a
  failure, not `opened`.
- **Up on an approved ticket sets aside any `publish.md`**, so a forged `opened` cannot pin a
  ticket. The sweep then asks GitHub, which is where an open PR is known.
- **Events are paced**, a quarter second apart at least: each can cost an ssh or a gh call, and
  any agent can spool a thousand. A flood waits in the spool.
- **A publish that failed is not retried on its own.** A missing `jira_url` would otherwise fail
  every minute. Up on the run board sets the `publish.md` aside, and the next sweep tries again.
- **Up approves what intake did not.** For a ticket assigned before the ledger, or from another
  Mac, Up asks in a dialog whether to approve that ticket, by key and summary. Approve records it, and the
  sweep publishes it. Dialogs are rationed, one per ticket in ten minutes and six an hour, since
  any agent can write the request. While one is open, watch reads no other events; they wait in
  the spool.

An event is acked after it is handled, and not when handling fails, so an ssh blip while
re-reading a run means it comes again on the next connection rather than never.

- **Facts, never commands.** `ParseEvent` is the protocol: four types, identifiers only, each on
  its pattern, 1 KB at most. The box checks before sending and drops what fails, because nothing
  would ever ack it; the Mac checks again, because the box is not trusted.
- **Every agent can write there.** The box has one user, so a forged event is possible, and it is
  why an event can only make the Mac look: the Mac re-reads the box and GitHub before it acts.
  A GLM-5.3 review of the first version found what else a forger could do, all now bounded:
  - A FIFO where a run's `end.md` should be blocked watch's read forever. Each read of the box
    for an event now has 30 seconds, and fails the event, unacked, rather than stopping watch.
  - A huge `end.md` was read whole into the Mac's memory. Only the first 4 KB of each is read.
  - A file whose name was not its id had the Mac's ack delete another event, and was never
    acked itself. The box drops it.
  - Forged events could flood notifications and the launchd log, which nothing rotates. Ten
    notices an hour, then one saying there were more, then the log; and the box's text in the
    log stops at 10 MB per watch process.

## The checks: GLM-5.3's audit, then an Opus peer review

Every finished branch gets two read-only passes before its PR opens, one after the other: GLM-5.3
audits it for bugs and security, then an Opus peer reviewer reads it the way a teammate reads a
PR, for scope, design, naming, tests and anything missing. Each pass's findings resume the
branch's agent, which fixes or answers them, and the next pass starts only once that answer has
finished, so the peer review reads the branch the audit changed. Both read the diff the
dispatcher prepared. The peer reviewer has the helper's read tools and no shell, and both are one
`branchCheck` table entry in `dispatch.go`. Guy asked for a regular review on top of GLM's. Its
files are `peer-review-run.md`, `peer-review.md` and `peer-review-resumed.md`, and `up` waits for
both. No pass asks for `go fix`: run over a whole repo it rewrote files the ticket never touched, and every PR carried a diff nobody asked for.

### The audit

A ticket's branch is finished when its agent writes a PR description. The next dispatch starts an
audit: `pi` at `audit_model` (GLM-5.3 by default), in the worktree under its lock, reading
`git diff <base_commit>..HEAD`, told to change nothing. When it ends, its report becomes
`tickets/<key>/audit.md`, and the agent's own session resumes with the findings to fix with a test
or to answer. `sand up` opens the ticket's PR only once that run has ended, and until then lists it
as waiting.

- **The auditor has no shell.** The dispatcher writes the branch's diff and commits to
  `diff.patch` and `commits.txt` in the audit's run directory. It runs git with external diffs,
  textconv and fsmonitor off, because the audited agent can set those in its `.git/config`. The
  auditor gets `read`, `grep`, `find` and `ls`.
- **The gate checks the runs, not only the markers.** `up` wants an audit run on record for the
  ticket whose log holds a report, and an ended resume run for it, besides `audit.md` and
  `audit-resumed.md`. A review showed the audited agent could write those two markers itself and
  open its PR unaudited. Under one box user the runs can be forged too, so this stops careless
  forgery, not a determined agent: the operator still reads every PR before it leaves draft.
- **A report must begin with `AUDIT REPORT`.** `pi` exits 0 when it never reached a model and prints
  its error as the output. That once read as a finished audit. Without the line, audit.md records
  `outcome: failed` with the output, the agent is not resumed with an error message as findings,
  and `up` shows why.
- **The model id is config.** `pi` resolved the short `zai/glm-5.3` to a provider with no login, and
  only the full `vercel-ent-zdr/zai/glm-5.3` reached it. Which ids work depends on each person's
  providers, so it is `audit_model`, which the Mac writes to the box as `<remote_dir>/audit-model`.
- **A failed resume shuts the gate and is not retried by itself.** `up` wants the resume run to
  have finished, not just ended: four aperture resumes failed, and the gate read them as answered.
  It names the run and says to delete `audit-resumed.md` once the cause is fixed. Retrying on its
  own would reload the agent's whole session on every dispatch, about $9 for one of them.
- **An assignment with no tier resumes on the model it ran on.** Tickets assigned before the roster
  have no `tier` in `ticket.md`, and passing an empty `--model` made the API refuse every resume.
- **Nothing waits for `sand dispatch`.** Runs dispatch when they end. What that misses is work left
  waiting with no run to end: runs that ended before the box had a dispatcher, or under an older
  one. So installing or updating the box's sand starts one dispatch, and `up` starts one for a
  ticket it finds with no audit, then lists it as "started its audit". Five aperture tickets sat
  unaudited because their runs all ended before the dispatcher existed, and `up` only said they
  waited.
- **`sand dispatch` runs one dispatch from the Mac.** Runs dispatch on their own when they end. This
  is for work that finished before the box had its dispatcher, or a step whose cause was fixed.

## Creating a PR: `sand pr create`

`pr create` closes the gap between finished code on the box and prose GitHub can open. It starts one agent for every box branch with no open PR and commits over the base, all at once, each in its branch's checkout under that checkout's lock. Each reads the full branch diff and commit history and uses the voice skill's `pr-description` register: `~/.claude/voice/rules.md`, `~/.claude/voice/voice.md` and matching corpus samples. A branch named for an issue also gets its existing `issue.md`; other branches need no issue. The agent writes a one-line `pr-title.txt` and byte-preserved GitHub Markdown to `pr-description.md` under `issue-<n>/` for an issue's branch, else `pr-draft/<branch>/`. That second directory used to be one `pr-draft/` per repo, which two branches without issues would have overwritten for each other. Code fences need no transport encoding or parsing because the body stays a file through `gh pr create --body-file`.

It publishes nothing. It used to sign, push and open the PR straight after the agent wrote, which was fine for one branch the operator was looking at and is wrong for every branch at once: opening a PR is public and notifies reviewers, and a stray worktree with commits would get one. The draft is the intent instead. The operator reads the drafts, deletes any branch's that should not open, and `sand up` opens a PR for each one left. A branch that already has a draft keeps it, since it may have been edited; deleting it is how to draft again. A branch with no commits over the base is skipped, because `up` would open a PR with nothing in it. An agent that exits without writing a draft is a failure for that branch. `--dry-run` starts no agent and changes nothing.

## Starting a review: `sand pr review [pr]`

This is the outbound counterpart to `comments pull`: it creates new inline review comments,
never replies to existing ones. An agent asked to review the current branch on the box inspects
the merge-base diff and writes `review.md` plus one Markdown file per finding under
`<remote_dir>/<owner>/<repo>/reviews/<branch>/`. Each finding records a repository-relative path,
line and `RIGHT` or `LEFT` diff side. The manifest records the full reviewed commit so line
positions cannot silently be attached to a branch that moved after the review.

On the Mac, `sand pr review` defaults to the open PR for the checked-out branch; a PR number or URL
selects another one. It takes the repo lock, fetches and strictly validates every draft file, and
requires the manifest branch and commit to match GitHub's current PR head. It sends one
`POST /pulls/<n>/reviews` payload containing every comment and deliberately omits `event`.
GitHub therefore creates a single `PENDING` review: the comments can be inspected and edited in
the Files changed tab, and only the user submits them. The box still receives no credential.

GitHub permits only one pending review per account and PR. If one already exists, the API refuses
the new draft; submit or discard the existing pending review and run the command again. A failed
request keeps the files. A successful request consumes them to prevent a repeated command from
duplicating comments. `--dry-run` validates and lists the comments but neither creates the review
nor consumes the draft.

## The whole Mac side: `sand up [pr]`

For a repo in `push_main`, a box checkout on `main` is one more branch to `up`. Its commits past
`origin/main` are signed and fast-forwarded, with no PR, no audit and no replies. That is for a
personal repo that takes no PRs; `docs/signing.md` has why `main` is safe to sign only that way.

One command for everything the Mac owes a review round, in the only order that is safe, each
step verified before the next runs and printed so a watching human can check it:

1. `sign` the branch the PR comes from (whatever is not signed yet), which also puts the rewrite
   back on the box once it is on the remote. A rewrite that reached GitHub and not the box gets
   its own warning line: it is the one outcome here that breaks the *next* round rather than this
   one, so it must not be left in the signing output for someone to notice.
2. `push` any remaining fast-forward, then re-read the remote ref to prove it moved. Signing pushes
   what it rewrote and a fully-signed branch the remote is behind, so on most runs this step
   reads "already at" and is the proof rather than the push. Only signing may force a rewrite,
   leased against the remote hash it checked. Remote-only commits stop the run.
3. `verify` that GitHub reports every commit of the PR as verified. A failure here is almost
   always the signing key missing from the GitHub account, so the error says that.
4. `replies`: `comments push`.

A box branch with no open PR is opened only from a draft, before anything is signed: `issue-<n>/`
when the branch is `<branch_prefix>/<issue>-...` (the title falls back to the issue's), else
`pr-draft/<branch>/`. After steps 1 and 2 it opens the PR and runs the same GitHub signature
verification. A branch with no draft is listed as `nothing`, not a failure: a worktree mid-work is
normal. Step 4 with no review pulled says so rather than failing, because a round of CI fixes alone
has no threads. `push`
is an alias for `up` so both entry points have the same ordering and checks.

Flags: `--pr`, `--remote`, `--base`, `-y/--yes`, `--allow-other-authors`, `--dry-run`. The dry run covers all four steps
at once: it imports the box branch and fetches locally, but signs, pushes and posts nothing.
Declining the rewrite at step 1 stops the run rather than
posting replies about commits that were never signed.

The order is the whole point: a reply quotes a commit hash, signing changes commit hashes, so
signing has to be finished and pushed and confirmed by GitHub before one reply goes out.

## Screenshots: `sand shot [file]`

The one thing that travels for a reason none of the others share: the screen is on the Mac and
whatever needs to look at it is not. `shot` runs `screencapture -i`, the cmd-shift-4 crop, sends
the image to `<remote_dir>/shots/` on the box and puts that path on the Mac's clipboard, which is
what makes it a command rather than an scp someone types.

- **The path on the clipboard is the box's, not the Mac's.** What it is for is pasting into a
  prompt for an agent running there, so it is the form that agent can open. `skill.md` tells the
  box side that `~/.sand/shots/...` is a real file it should read.
- **A cancelled selection sends nothing.** `screencapture` exits 0 and writes no file when the
  crop is escaped, so the file is what decides, not the status. Otherwise the box would collect
  empty images and the clipboard would hold a path to one.
- **A file argument skips the capture and sends that file.** It is the same trip, it is how the
  command works on a machine with no window server, and it is what the test drives: everything
  after "the image exists" is the part that can be wrong.
- **The name carries milliseconds, and the extension comes from the file.** `sendDir` writes by
  name, so two shots in one second would be one shot; a `.png` that is a jpeg is a worse answer
  than a `.jpg`, since what reads these goes by name.
- **Nothing expires them.** They sit outside every PR directory because a screenshot is context
  for a question, not part of a thread, and nothing here knows when a question is over.
