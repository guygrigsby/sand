# Signing: `sand sign [branch]`

The box has no keys, so commits land unsigned and get signed on the Mac. `sand sign` fetches the
branch from the box, then re-creates the commits the branch adds over `<remote>/<base>` that are
not signed already, with `git commit-tree -S` under `git filter-branch`, verifies the result,
offers to push with `--force-with-lease` and, once that push is on the remote, puts the same
history on the box. Flags: `--remote` (origin), `--base` (main), `--yes`, `--push`, `--dry-run`,
`--allow-other-authors`.

The branch picks the box checkout: its linked worktree on the box, else the primary checkout
(`docs/workflow.md`). The import, receive checks and return push all use it, so the box's primary
checkout can stay on another branch. On the Mac, a named branch other than the current one is signed
in its local worktree or a temporary checkout, so the Mac checkout keeps its branch and files.

- **Nothing to sign is not nothing to do.** A branch can arrive here fully signed with the remote
  still behind it: `git rebase` on a Mac with `commit.gpgsign` signs what it replays, so the
  recovery from a duplicated lineage produces signed commits before signing ever sees them.
  Returning at "nothing to sign" left another repo's branch five commits behind GitHub with `--push`
  on the command line, and it was pushed by hand, which is the one step of the ring that has to
  be a signed push from this machine. Both endings go through `publish`, which pushes when the
  remote is behind, realigns the box either way, and pushes nothing when the remote is already at
  this head or holds commits the branch does not: a lease would let that second case rewind the
  remote, and a remote ahead of a fully-signed branch is something this run cannot account for.
- **The box gets the rewrite, from this command, right after the remote does.** Not a separate
  step someone remembers, because the cost of forgetting is not visible until the round after
  next (see `docs/ring.md`). `alignBox` runs only after the push to GitHub returned, so the box
  is never moved to a history the remote rejected, and it never force pushes on faith:
  `git ls-remote` reads the box's head first, the push leases against exactly that hash, and the
  box's ref is only overwritten when it is either what the run imported (the rewrite is the sole
  difference) or an ancestor of the signed head. Anything else means the box committed while
  signing ran, those commits exist nowhere else, and a force push would destroy the work this
  tool exists to carry: it stops, says so, and prints the `git fetch` + `git rebase --onto` that
  puts them back on top. `SignResult.BoxAligned` carries the outcome, which is what lets `up`
  say "GitHub has it, the box does not" in a line of its own instead of burying it.
- **The box is made able to receive the rewrite before the rewrite exists.** `alignBox` has to
  run after the push to the remote, so the two things that stop it were both discovered when
  GitHub already held the signed history, which is the two-lineage state itself.
  `checkBoxCanReceive` asks the box the same two questions in one ssh call, before the rewrite,
  and answers them differently on purpose. `receive.denyCurrentBranch` is set: git defaults it to
  `refuse`, `warn` and `ignore` take the push and leave the working tree behind, and the setting
  exists only so this tool's own push can land, which makes it sand's business and not the box's
  source. A modified tracked file is refused instead, because what becomes of the box's
  uncommitted work is not this machine's call, and it is the stop `sand status` already prints. An
  unreachable box or a missing checkout is neither: neither says anything about whether the branch
  should be signed, and `alignBox` reports both after the push with nothing lost. It runs before
  the lineage check because the recovery that check prints ends in a push to the box, so a box
  that cannot take one makes that advice useless too.
- **Every push to the box is `--no-verify`; the push to the remote is not.** A Mac that signs has
  a `pre-push` hook refusing commits it cannot verify a signature on, and git runs a hook per
  push, not per remote. That is the right gate for GitHub and wrong for the box twice over: on
  the recovery path the branch handed over is unsigned by construction, that being the point of
  handing it over, and the range the hook measures is the whole history, because there is no
  remote-tracking ref for the box to bound it against. In another repo it counted 53 commits from
  before that repo signed anything, none of them the branch's, and blocked the push. Nothing
  reaches GitHub unchecked as a result: the box has no credential that can push there, and the
  one push that does go to GitHub keeps the hook. This was the second reason no realigning push
  had ever landed for that other repo, independent of `receive.denyCurrentBranch`, and it also made the
  printed recovery unrunnable, which is why that line carries the flag too.
- **A branch built on the replaced lineage is refused, before anything is rewritten.**
  `checkPreSigningLineage` keys every commit about to be signed by tree plus subject and looks
  for the same key on `<remote>/<branch>`. A hit says this commit's signed twin is already
  pushed, so signing would put a second copy of the same work on the remote. That is the state
  the realignment exists to prevent, and this is the tripwire for the runs that got past it (a
  box realigned by hand, a `--no-push` round, a branch someone rebased). It refuses by name and
  pair, before the recovery branch is made and before any push. Not a warning: the operator
  cannot see this from either machine's `git log`.
- **It checks `<remote>/<base>` as well as `<remote>/<branch>`, and the base is the worse of the
  two.** A twin on the branch stops existing when the branch is replaced. A twin on `main` is
  merged: permanent, already signed, and nothing can take it back. This repo grew seven such
  pairs, identical trees, both copies signed, one set on `main` and one on the branch, from two
  rounds signing the same box originals; nothing said a word until the two refused to merge and
  `git` called it a divergence of 7 against 13. So a duplicate of merged work is refused with a
  different fix: `git rebase <remote>/<base> <branch>`, which drops what is already upstream by
  patch id, rather than the replay that only moves it.
- **The recovery runs on the Mac and ends with a push to the box**, in that order, and the
  order is not a style choice. The import resets this checkout to the box's branch at the top of
  every run, so a rebase done here and not pushed to the box is undone by the next `sand sign`
  before it looks at anything. The rebase itself can only happen here: `<remote>/<branch>` is a
  ref the box has never seen. So the refusal offers to do it: answer y and the run rebases,
  pushes the result to the box leased against the head it imported, and keeps signing from the
  repaired history. Declining (or a non-interactive run, or `--dry-run`) prints the three lines
  to run by hand: `git rebase --onto <remote>/<branch> <boundary> <branch>`, a leased push of
  the result to the box, and `sand sign --push`. The boundary is computed, not left as
  `<old-head>`: `dirty` is oldest first, so the last commit with a twin is the last one already
  on the remote, and everything above it is the work that exists nowhere else. The repair needs
  no recovery branch of its own: the pre-rebase history is the box's, and the box still has it
  until the push replaces it. Afterwards the run recomputes what to sign from the new history
  and re-checks for twins, because a rebase that kept both sides of a conflict is a refusal
  again, not a signature.
- **A matching prefix does not make every later commit safe to replay.** The box can replace
  published commits with changed content while its first commit still matches the signed copy.
  A new Mac branch does not imply a new remote branch. Rebase over the published tip can then
  conflict or combine both versions. Before any repair offer, sand checks for published commits
  outside the imported history, base and matching twins. It refuses the repair and lists those
  commits. The operator must preserve the published history and add the intended changes on top.
  Safe repair offers show the duplicate pairs and recovery commands before the prompt.
- **Only what is unsigned, and what sits on top of it.** Review is a loop, so most runs meet a
  branch that is already partly signed, and re-signing a commit moves its hash, which kills
  every reply already posted quoting it. The already-signed commits go to filter-branch as
  negative revs, so it never sees them. A commit is rewritten when it has no signature or when
  anything below it in the branch does: its parent hash changes, so its own bytes do.
  Everything unique to the branch already signed means the run is a no-op, with no recovery
  branch made. `SignResult` reports total, rewritten and kept, which is what `up` prints.
- **A signature is the `gpgsig` header, not `%G?`.** `%G?` answers "can this machine verify
  it", which needs a keyring and a trust config; what decides re-signing is whether the header
  is there at all.
- **Verification includes the kept hashes.** After the rewrite, every already-signed commit
  must still be on the branch, on top of the existing "all signed, count unchanged" checks.
- **The recovery branch name gets a `-2`, `-3` suffix if taken.** Two runs in the same second
  are normal in a review loop and the second one must not fail on the first one's name.
- **`sand cleanup` deletes recovery branches in one pass.** It matches only local branches ending
  in `-before-signing-<timestamp>` or `-before-import-<timestamp>`, including the numeric collision
  suffix, lists them and asks once. `--yes` makes the same cleanup non-interactive. Recovery
  branches are deliberately retained until this explicit command: signing cannot know when the
  operator is done needing the restore point.

- **A branch is read in one process, not one per commit.** `branchCommits` needs each commit's
  parents, both identities and whether it already carries a signature, and all four are in the
  raw header, so it asks `git rev-list --reverse --header` once instead of running `git cat-file
  commit` per commit. That was 64 forks on a 63-commit branch, and a signing run reads the
  branch twice, before the rewrite and after: 114ms of fork became 3ms. Same story for the
  duplicate check, where `identitiesOf` batches what was a `git show` per commit (127ms → 13ms),
  and for `push`, where the branch's identity index is built once per run rather than per reply.
  The benchmarks are in `bench_test.go`; `go test` does not run them.
- **filter-branch, not rebase.** It replays the original trees with rewritten parents, so merge
  commits survive and no content conflict is possible. A rebase would flatten or stall.
- **No branch named means every branch the box has out, each named.** A bare `sand sign` used to
  sign the Mac's current branch, guarded by a stop when the box's checkout was on another: a Mac on
  one branch and a box on another is how a branch nobody was working on got signed, force pushed
  and realigned in one command. With the branches coming from the box's own checkout list
  (`docs/workflow.md`), every run names its branch and there is nothing left to disagree about,
  so the guard went with the guess it guarded. Each branch still gets its own prompt and its own
  refusals; `--yes` and `--push` apply to each.
- **The import is a `git fetch` of the box's URL, and used to be a separate binary.** That one
  reached the box through a git remote named `ai`, so every checkout without such a remote
  refused to sign, naming a remote nothing in this tool has ever used, and a fresh clone of this
  repo is exactly such a checkout. Nothing about it was needed: `sand` already addresses the box
  as a git URL (`<host>:projects/<repo>`, from `thisRepoOnBox`) for the realigning push, and the
  same URL fetches. `git fetch <box> <branch>` then `git switch -C <branch> FETCH_HEAD`, which is
  one fewer install on a new Mac, one fewer remote to keep pointed at the box, and one fewer tool
  that can read a branch name as a subcommand of its own.
- **`-C`, not a merge or a pull.** The box is the authority on what the branch is. Anything on the
  Mac's copy that the box does not have is either the rewrite from a round whose realignment never
  landed, or a branch someone moved by hand, and both belong to `checkPreSigningLineage` to refuse
  with the recovery spelled out. Merging them quietly is how the two lineages start.
- **What the import takes off the branch is kept under a name.** `-C` moving the ref backwards is
  the one thing this command does to history before the operator has been asked anything, so a
  commit only this checkout had goes to `<branch>-before-import-<timestamp>` (`keepAt`, the same
  naming as the signing recovery branch) and the run prints the branch and the `git log` that
  lists it. The reflog would technically hold it, but the reflog is not something to have to think
  of at the moment you notice a commit missing. Failing to keep it stops the run instead: nothing
  has moved at that point.
- **The run says what the import did, in every case:** already at this hash, new to this checkout,
  so many commits ahead, or moved backwards and here is what was kept. Every hash the rest of the
  run prints is downstream of that one line.
- **No box configured imports nothing and says so.** That is a machine that has never run
  `sand config init`, the state `alignBox` and `onBox` already tolerate, and the branch in front
  of the run is then the only copy there is. A box that *is* configured and does not answer, or
  does not have the branch, is a stop: a stale local copy signed as if it were the box's is the
  two-lineage state, arrived at by a different road.
- **The two ways the import fails are told apart, because the next move differs.** git answers
  `exit status 128` to both, so on the way out `importFailed` asks the box one more question
  (`boxBranchHead`, the one implementation of "what is the box's head for this branch", shared
  with `onBox` and `alignBox`). A box that does not answer is the network or the alias, and the
  error says which host it used and the `ssh <host> true` that fails the same way. A box that
  answers without the branch is the branch, and the error points at `sand status` and
  `sand new`. A fetch that fails while the box has the branch is neither, and says so
  rather than guessing.
- **A branch argument is checked before the fetch sees it.** `sand sign push`, a slip for
  `--push`, once reached that binary as a branch name and it read the word as its own push
  subcommand,
  sending the Mac's HEAD to the box before git ever said "invalid reference: push". The check
  outlived the tool that needed it, because naming the branch and the three places it is not
  beats a failed fetch of a typo. The name has to resolve locally, on `<remote>`, or on the box,
  and an unreachable box does not count as evidence against it.
- **`main` is signed only for a repo in `push_main`, and only past the remote.** For a personal
  repo that takes no PRs (this one), the box commits on `main` and `sand up` publishes it. The
  commits signed are those not yet on `origin/main`, which nobody has, so rewriting them moves no
  published hash. The push is a plain one, so git refuses anything but a fast forward. If GitHub's
  `main` has moved, the run stops and says to merge on the box; the lease-guarded force push that
  feature branches get is never used on `main`, and declining the push prints a plain one to run by
  hand. After the push, `up` asks GitHub whether `main`'s head is verified, as the PR path does,
  since a key missing from the GitHub account signs fine here. The branch is the `--base` one, `main`
  by default. Every other repo's base is still refused, as are the other protected branches.
- **Refusals come before the rewrite:** protected branch (`main`, `master`, `develop`, `trunk`,
  `release/*`), a rebase/merge/cherry-pick in progress, a dirty tree, a branch the box cannot
  hand over, a missing base ref, no common history.
- **Verification comes after it:** every branch-unique commit must carry a `gpgsig` header and the
  commit count must be unchanged, or nothing is pushed. A recovery branch
  (`<branch>-before-signing-<timestamp>`) is made before the rewrite and kept afterwards.
- **Refuses commits this machine did not make.** A signature says the signer vouches for the
  commit, and the import takes whatever the box's branch holds: a merge of another branch, a
  cherry-pick, an agent with a different git config all put someone else's commits in front of
  the key. filter-branch keeps their author and committer, so the result would read "written by
  them, vouched for by you". Every commit being rewritten must have `user.email` as both author
  and committer, or the run stops before the recovery branch, naming them.
  `--allow-other-authors` is the way to say you do vouch for them. Deliberately not covered by
  `--yes`: that flag skips a question about work the operator already knows about, it does not
  widen what their key attests to. Only the commits being rewritten are checked, since the kept
  ones keep whatever signature they arrived with. skill.md tells the box agent to commit as
  itself for this reason.
- **The prompt shows the diffstat, not just the subjects.** The operator is being asked to
  attest to work another machine did, and hashes plus subject lines are a summary written by the
  thing being vouched for. `git diff --stat <base>..HEAD` is the cheapest answer to "what am I
  putting my name on", and it prints in the dry run too. Only when there is a prompt: under
  `--yes` nobody is reading it, and it was most of what `up` printed.
- **`up` signs without asking by default.** Guy runs it from a Rex key, often over every box
  branch, and answered "Proceed?" for each PR's branch every time; the run is the yes. `sign`
  still asks, and `up --yes=false` does. The duplicate-commit repair asks regardless, because it
  rewrites history in a way the operator did not ask for.
- **git's own output is shown only when git fails.** Fetches, switches, pushes and the rewrite
  used to stream everything git said, which buried what sand was doing. `gitCmd.run` keeps it
  and puts its last lines in the error. Under `--yes`, or a ticket's unattended run, `up` does not
  print signing's narration at all, even when signing fails: the error says what went wrong, and prints a branch's header only
  when that branch does something; the summary at the end names every branch.
- **Both prompts read one stdin through one reader.** A `bufio.Reader` per question swallows the
  next answer, which silently turned a "yes, push" into "not pushed" (`sign_test.go` covers it).
- **Signing changes hashes.** A hash already quoted in a posted reply stops existing upstream, so
  sign before `comments push`, not after. `comments push` enforces that order (`docs/review.md`).
- **Tree plus subject is commit identity across a rewrite**, and there is one implementation of
  it (`identity`, `identities`). Signing changes a commit's hash and nothing else about it, so
  that pair is what survives. `push` already used it to re-point a reply's `commit:` at the
  replacement; the lineage check asks the same question in the other direction, and two copies
  of the key would eventually disagree about which one is right.
- **`--dry-run` stops before the rewrite**, so no history moves, no recovery branch is made and
  nothing is pushed, to the remote or to the box. It still imports the branch and fetches the
  base: what would be signed is not knowable without them. So the import's ref moves and its
  `-before-import-` branch happen in a dry run too, which is the honest answer either way, since
  the alternative is a preview of a branch the box does not have.

- **Publishing checks the imported history as well as the signed result.** A published unsigned
  commit is the same commit, not a duplicate of itself. Its signed replacement may be pushed
  when the remote head is an ancestor of what was imported or of the result. A remote-only
  commit is a refusal returned to `sand up`, whose fallback push can only fast-forward.
  The push leases against the remote hash captured before signing and names the verified
  result SHA explicitly. A background fetch cannot authorize overwriting newer work.
- **That hash comes from `git ls-remote`, not from `refs/remotes/<remote>/<branch>`.** The
  tracking ref is a cache of the remote, and it can be wrong in both directions. What happened:
  the branch was deleted on GitHub after a round, `git fetch <remote>` does not prune, so the
  tracking ref still said `702ce20`, the lease demanded that hash on a ref GitHub no longer had,
  and a freshly signed branch could not be pushed by `sand sign --push` or by hand, both ending
  in `! [rejected] (stale info)`. The other direction is a clone whose `remote.origin.fetch`
  covers the default branch only: the tracking ref is never created and the lease claims a branch
  GitHub does have is absent. Neither message mentions refspecs or pruning. Signing asks the
  remote for the hash, fetches `+refs/heads/<branch>:refs/remotes/<remote>/<branch>` so the
  lineage check, the repair rebase and `sand status` see the same thing, and when the remote has
  no such branch, says so and drops the stale tracking ref rather than leasing against a hash
  that is nowhere. Same treatment the box already got: `branchHeadOn` is one helper for both.
- **The publish path checks `--dry-run` too.** An already signed branch skips the rewrite but
  can still need publishing. A preview cannot push it or realign the box, even with `--push`.
