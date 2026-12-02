# `sand`

Helper CLI for the PR review loop between a Mac and a sandbox dev box.

The box writes the code, merges, and can pull from GitHub but not push to it. The Mac has `gh`,
the ssh keys and the signing key, never edits code and never merges: it fast forwards, signs and
pushes. Git goes one way around the ring, `GitHub -> box -> Mac -> GitHub`, with one arrow back:
signing re-creates commits, so `sand sign` pushes the signed branch to the box after GitHub has
it, or the box would keep building on a chain that no longer exists. `sand` runs on the Mac and
moves work between them:

1. `sand comments pull` fetches the unresolved review threads for a PR, writes them to the
   box as markdown and starts an agent there to answer them.
2. The agent edits code, commits (unsigned, the box has no key) and drafts a reply per thread.
3. `sand up` signs those commits on the Mac, pushes, waits for GitHub to call them verified,
   then posts each reply to the review comment it answers.

Step 3 is one command because the order matters. Signing rewrites commits, so a reply that
quotes a hash has to be posted after the hash it quotes is final and on the remote.

## Requirements

On the Mac:

- `git` and `gh` (authenticated: `gh auth status`)
- a commit signing key configured in git, and the same key added to your GitHub account as a
  signing key. GitHub reports commits as unverified without it and `sand up` stops rather than
  post replies quoting them.
- ssh to the box, by whatever alias you give `sand init`

On the box: a checkout of each repo under `~/projects/<repo>`, and an agent CLI (`claude` or
`pi`), findable over ssh. No `sand` there and nothing to install: the skill that agent works
from is compiled into the Mac's binary and written over ssh by `sand new` and every `pull`, so
it is always the version of the tool that started the run. `ssh box '<cmd>'` gets none of an
interactive shell's PATH, so a harness that only `.zshrc` puts on PATH is not there when `pull`
looks for it; `~/.local/bin`, `~/bin` and `~/go/bin` are added for you, `~/.zshenv` covers the
rest. `pull` says which binary it could not find rather than starting nothing quietly.

## Install

Two commands, on the Mac only:

    curl -fsSL https://raw.githubusercontent.com/guygrigsby/sand/main/install.sh | bash
    sand init            # asks for the config, then checks everything above

`sand init` is the whole setup. It asks for each config key (Enter keeps what is there, or the
default), writes `~/.config/sand/config.yaml`, and then answers the Requirements list above
rather than leaving you to find out one command at a time: whether `gh` is authenticated,
whether this Mac has a signing key *and* whether GitHub has that same key (for a gpg key, also
whether GitHub has your commit address verified on it, without which it calls the commits
unverified however well they are signed),
whether the checkout has the remote signing pushes to, whether the box answers ssh and holds a
readable checkout, and whether it has the harness `pull` would start. It writes two things, the
config file and the skill on the box. Everything else it names, with the command that fixes it.
Re-running keeps every answer and re-checks the rest, so it is also the "why is this broken"
command.

The script picks the binary for the machine it is on, puts it in `~/.local/bin`, and runs it to
prove the download is not a truncated file. `BIN_DIR` moves where it lands and
`SAND_VERSION=v0.1.0` pins a release. `sand --version` says which one you have.

Nothing gets installed on the box but sand's own Linux build at `~/.sand/bin/sand`, for its
dispatcher and its events, which holds no credential. The skill its agent reads goes over ssh out of this binary,
written by `sand init`, `sand new` and both `pull` commands before they hand the box any work.
`sand skill install --remote` does it on demand, for a box being set up or before ssh'ing in to
work by hand.

Developing `sand` itself is a different thing and lives under [Development](#development): the
clone, `make sync` and the ring only matter if you are changing the tool. Using it on your own
repos needs neither.

## Use

From an agent conversation on the box, ask it to write an issue. It creates one draft at
`<remote_dir>/<owner>/<repo>/issue-draft/issue.md`, with the title in YAML front matter and the
Markdown body below it. No fix needs to exist and the current branch is not part of the issue.
Then publish it from the Mac:

    sand issue create

For a one-shot version, pass the brief from the Mac and sand starts the configured box agent to
write the same file first:

    sand issue create "add a command that reports stale sandbox branches"

Sand validates the title and body, opens the issue through authenticated `gh` on the Mac, and
consumes the draft after success. A missing or malformed draft stops without publishing.
`--dry-run` validates an existing draft without publishing or consuming it; with a brief it
previews the agent and repository without starting anything. Creating an issue does not create a
work branch.

Give Jira tickets to agents from the Mac:

    sand new tickets.csv          # every ticket in a Jira CSV export, each to its own agent
    sand new --inbox              # every repo's CSVs uploaded from the run board, from anywhere
    sand new                      # one ticket, typed or pasted at the prompt
    sand dispatch                 # run the box's dispatcher once: help requests and audits
    sand watch install            # at login: uploads, draft PRs, merged cleanup, notices
    sand up --ticket APER-108     # up for one ticket's branch, as the run board's Up does

Before you are asked, a quick Haiku pass proposes each ticket's model (`opus`, `sonnet` or
`haiku`) with a reason; answer `y <key>=<tier>` to change one. Each ticket gets a worktree on the box at `~/projects/<repo>-worktrees/<key>`, a branch
`<you>/<key>-<summary>`, a `tickets/<key>/ticket.md` and an agent named after one of the
creatures of Daevabad (marid, ifrit, sobek). A CSV lists its tickets and asks before
anything starts. Every agent starts at once and keeps going if you close the session. When one finishes
it writes a PR description, its audit and peer review run, and then, with `sand watch` running,
its draft PR opens on its own. Without watch, `sand up` opens it. A key already assigned is
skipped. The CSV needs `Issue key` and `Summary` columns, and reads `Description` when there is one.

The `<you>` is `branch_prefix`, which is required and asked for by `sand init` and `sand config init`. It is how `sand up` finds the ticket for a branch with no PR yet.

Everything else, with no PR named, works on every branch checked out on the box, in its main
checkout and its worktrees, which is what makes the commands safe to bind to a key. Your Mac's
current branch does not matter. One branch failing does not stop the others; the run ends with a
line per branch, and a failed one says what to fix before running it again. A number or a PR URL
works on that PR alone. `up` asks nothing for a branch that has a PR, since running it is your
yes; `--yes=false` brings the question back. A branch without a PR or a ticket, made on the box
by hand, gets its PR drafted by an agent that `up` starts, and the next `up` opens it as a draft
PR without asking. A ticket's draft PR opens without asking at all, since you
confirmed the ticket at intake and it opens as a draft. The one question left under any flag is
the offer to repair a branch whose commits duplicate ones already pushed.

    sand status                   # where the work is, on all three machines, and what to run next
    sand issue create             # open the issue an existing box agent drafted
    sand issue create "brief"     # or start an agent to draft it; then sand issue create opens it
    sand pr create                # an agent per branch without a PR drafts one; opens nothing
    sand pr review                # turn the box agent's findings into a pending review
    sand pull                     # threads and failing checks for every PR, one agent per PR on both
    sand comments pull            # threads to the box, agent starts as a unit; returns at once
    sand comments pull --no-agent # just write the files
    sand ci pull                  # the PR's failing checks and their logs, same trip
    sand up                       # sign, push, open PRs that have drafts, verify, post replies
    sand push                     # alias for sand up
    sand up --dry-run             # preview all four steps; still imports and fetches locally

Finer grained, if you want the steps apart:

    sand sign [branch]            # sign what is not signed yet, offer to push, realign the box
    sand cleanup                  # delete all recovery branches left by sign and import
    sand comments push            # post the drafted replies

Worktrees on the box need no flag. Sand asks the box which checkout has each branch. The agent
runs there, agents in different worktrees run at once, and signed history returns there. Signing
leaves your Mac checkout on its current branch.

And the one thing that goes the other way for a different reason:

    sand shot                     # crop the screen, send it to the box, path on the clipboard
    sand shot ~/Desktop/red.png   # send that file instead of capturing

The screen is on the Mac and the agent that needs to see it is not. `shot` runs the cmd-shift-4
selection, puts the image in `<remote_dir>/shots/` on the box and copies that path, so it pastes
straight into a prompt there. Cancelling the selection sends nothing.

Signing shows the branch diffstat before it asks, and refuses any commit whose author or
committer is not your git identity: your signature would be vouching for someone else's work.
`--allow-other-authors` overrides that, and `--yes` deliberately does not.

Signing then pushes the result to the box, after GitHub has taken it. It leases against the head
it just read there, and stops rather than force pushing when the box has commits of its own since
the import, printing the `git rebase --onto` that puts them on top. Two things about that push
are handled for you rather than left as setup. `receive.denyCurrentBranch=updateInstead` is set
in the box's checkout, because git otherwise refuses a push into the branch that is checked out;
with it the working tree updates too, and the push is refused while that tree is dirty, which is
the behaviour worth having. And it goes with `--no-verify`, because a Mac that signs has a
pre-push hook refusing commits it cannot verify, which is right for the push to GitHub and wrong
for this one: the branch it hands the box on the recovery path is unsigned by design, and the
range such a hook measures against a URL with no tracking ref is the whole history. Nothing
reaches GitHub unchecked either way, since the box has no credential that can push there. A branch that was built on a
lineage an earlier signing round replaced is refused outright, before anything is rewritten: its
commits are unsigned copies of commits already on the remote, and pushing a second copy is how
the two histories drift apart unnoticed.

One agent per checkout on the box, enforced with `flock` there. Comment pull, CI pull
and comment push hold the same lock while syncing files, so they refuse while an agent is
working. This includes `--no-agent`, which skips agent startup but still protects drafts.
Push uploads only the reply files it marked sent, preserving unrelated CI files.

`sand pr create` starts the configured agent in the box checkout of every branch that has commits and no PR, all at once, and has each inspect its branch diff and commit history. If the branch name identifies an issue, the agent reads that context too. The agent loads the voice skill's `pr-description` register, including `~/.claude/voice/rules.md`, `~/.claude/voice/voice.md` and matching corpus samples, then writes `pr-title.txt` and `pr-description.md` under `issue-<n>/` or `pr-draft/<branch>/` in the repo's sand directory. It opens nothing: read the drafts, delete any you do not want, and `sand up` signs, pushes and opens a PR for each draft left, byte for byte through `gh` on the Mac. Markdown stays Markdown, including code fences. A branch that already has a draft keeps it.

To review a branch rather than respond to an existing review, ask an agent on the box to review
the current branch. The sand skill has it write one Markdown file per inline finding under
`<remote_dir>/<owner>/<repo>/reviews/<branch>/`, with repository path, diff line and side in YAML
front matter, plus a `review.md` manifest recording the branch and exact commit. Then check out the
same branch on the Mac and run:

    sand pr review

Sand resolves that branch to its open PR, pulls and validates the draft, and refuses it if the
reviewed commit is no longer GitHub's PR head. It creates all comments together as one pending
review without an event, so nothing is submitted or visible as a completed review until you
inspect and submit it in GitHub's Files changed tab. A successful run consumes the draft to
prevent duplicate comments; `--dry-run` validates and previews it without creating or consuming
anything. A PR number or URL can be passed when the branch is not checked out on the Mac.

With no PR for the current `<you>/<issue>-...` branch, `up` still reads the box-authored `issue-<n>/pr-description.md` after signing and pushing, opens the PR, then verifies it. A `pr-title.txt` beside it overrides the issue title. Missing or empty prose is a stop.

`sand status` is the one to run when you do not know which of those you want. It reads this Mac,
the box and GitHub at once and prints one `next:` line: the branch and unsigned count here, the
box's branch, dirty count and whether an agent holds the lock there, how many replies are drafted
and how many checks are marked fixed, and what GitHub says is unresolved, failing or unverified. It
changes nothing anywhere. It does fetch, from the remote and from the box, because the thing it
is really looking for is commits on the box that are unsigned copies of commits already pushed,
and that is a question about trees rather than hashes. A branch with no PR is fine.

`comments pull` preserves drafted replies. A posted thread stays `status: sent` until a new
reviewer follow-up reopens it with an empty reply slot. Earlier replies stay in the conversation.

The files land in `<remote_dir>/<owner>/<repo>/pr-<n>/` on the box: `index.md` plus one
`c-<comment-id>.md` per thread. An agent on the box reads them through the skill, which the
same pull writes there first, so it is never a version behind the tool that started the agent.

`sand ci pull` is the same trip for a red PR: what `gh pr checks` calls failed, plus the tail of
each Actions run's failed steps, into `pr-<n>/ci/` as one file per check, then an agent on the
box under the same lock. `--log-lines` (300) bounds the log and the file says how many lines were
cut; a check that is not an Actions run (Buildkite and friends) gets its link and no log, because
the Mac has no client for it.

There is no `ci push`. A red check is answered by a commit, not a comment, so the fix leaves the
box through `sand up` like everything else and CI running again is the verdict. The agent writes
what it did under `## notes` in the check's file, which is for the next round to read, not for
GitHub.

CI notes survive re-pulls, but notes alone do not mark a check fixed. A new failing run resets
the previous run's fixed status so an unsuccessful fix gets another attempt. Check files
distinguish workflows and names, including names that would sanitize to the same filename.

## Config

`~/.config/sand/config.yaml`. Flags beat `SAND_<KEY>` in the environment, which beats the file,
which beats the defaults.

| key | default | what it is |
|---|---|---|
| `host` | none, required | ssh alias or `user@host` for the box |
| `remote_dir` | `~/.sand` | base dir on the box for the thread files |
| `harness` | `claude` | agent CLI `pull` starts on the box: `claude` or `pi` |
| `model` | the harness's own | model to pass it, in that harness's spelling |
| `branch_prefix` | none, required | what `sand new` puts before `<key>-<summary>` |
| `push_main` | none | `owner/repo` list whose box `main` `sand up` signs and fast-forwards straight to GitHub, no PR |
| `jira_url` | none, required by `sand new` | the Jira site, as in `https://<site>.atlassian.net`; a ticket's PR ends with `Fixes <jira_url>/browse/<key>` |

`host` and `branch_prefix` have no defaults: one names one specific machine on your own network, and the other names your branches. If ssh refuses your Mac's local username, put the login user in the Mac's `~/.ssh/config` or in the host itself: `sand config set host ubuntu@<box>`.

    sand config                   # print the file
    sand config init              # create it, or bring an existing one up to date
    sand config get host          # one effective value, for scripts
    sand config set harness pi    # set any key

`init` is safe to run again. It keeps every value the file already holds, adds any key added
since the file was written and refreshes the comments, so running it twice writes the same
bytes. It writes no defaulted value, only the keys with their defaults named in comments, so a
later change to a default still reaches a config that never set it.

## What it will not do

The point of the loop is that a reply on GitHub is evidence: it names a commit, and the commit
carries a signature. So `sand` fails closed wherever it cannot keep that true.

- No GitHub token ever enters the program. `gh` holds the auth, on the Mac only.
- The box gets no signing key and never talks to GitHub. The Mac signs and posts, and never
  edits code. Neither half can do the other's job by accident.
- `push` refuses to post while GitHub reports any commit of the PR as unverified. It re-points a
  signed commit, drops a link to a commit known to be gone and holds back an ambiguous match.
- `push` asks GitHub what it has already said on each thread before posting, so an interrupted
  run re-marks instead of posting twice. If that check cannot be made, it posts nothing.
- `sign` refuses commits whose author or committer is not your git identity, and shows you the
  diffstat before it asks.
- `sign` will not force push onto the box over commits only the box has, and will not sign a
  branch whose commits are unsigned copies of commits already on the remote.
- One agent per checkout on the box, under `flock`.
- Everything that writes anywhere but this Mac takes `--dry-run`: `comments pull`,
  `comments push`, `ci pull`, `sign`, `up`, `skill install --remote`.
- `ci pull` only ever reads from GitHub. Nothing it produces is posted anywhere.

## Development

Edit in this repo, on the box. Not on the Mac, not over ssh into a deploy target. Go 1.26+ is a
requirement here and nowhere else.

    make check   # the gate: go vet, gofmt, tests, linux build, darwin/arm64 build

`make check` is what CI calls and what to run before every commit. The darwin build is part of it
because the Mac is the real target.

The Mac keeps a clone of this repo for one reason, to sign and push what the box wrote:

    make sync            # fetch the current branch from the box, fast forward, install

`make sync` takes no argument: it reads the box from `sand config get host`, the same host the
tool itself uses, so `sand config set host <alias>` moves both. `BOX=<alias>` overrides. It fast
forwards only, so it stops rather than discarding a branch the Mac has signed; `sand sign` is what
puts that branch on the box. Or push from the box, when the Mac accepts ssh: `make ship
MAC=user@mac`, an rsync with `--delete` into `src/sand`, a build copy rather than a checkout.

The box is the canonical source, so never edit the Mac's copy: `sync` refuses to overwrite the
edit, and nothing downstream of it will accept an uncommitted change anyway. None of this applies
to using `sand` on any other repo, where the fetch inside `sand sign` is what brings the box's
branch over.

Releases are a signed tag, cut from the Mac:

    make release VERSION=v0.1.0   # make check, git tag -s, push the tag

Pushing the tag is what starts the build: `.github/workflows/release.yml` runs `make check`, then
`make dist` for both Macs and both linuxes, and attaches the four binaries to the release that
`install.sh` downloads. The build happens there rather than here so that what ships is the tag as
GitHub sees it, and the box cannot cut one because it has no credential that can push.

The box has no `gh` and no GitHub API token, so the tests fake both ends: a
`gh` stub on `PATH` and `SAND_SSH` pointed at a shim that runs the "remote" command locally
(`internal/sand/e2e_test.go`). That covers the GraphQL decode, the file format, tar in both
directions, the merge on re-pull, the reply POST and the sent marking. It cannot cover GitHub
itself, so any claim about real API behaviour needs a run on the Mac against a real PR.

Two rules that are easy to miss:

- Every change updates `internal/sand/skill.md` in the same commit, or says in the commit
  message why the box side is untouched. The skill is the only thing telling an agent on the
  box how this loop works and that agent cannot read the source of a tool it never runs.
- The design decisions and the reasons behind them live in `docs/`, one file per area, with
  `CLAUDE.md` as the index over them. Read the file for what you are touching before changing
  behaviour, and keep it current when you do.
