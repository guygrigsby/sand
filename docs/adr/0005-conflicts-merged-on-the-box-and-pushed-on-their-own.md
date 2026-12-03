# ADR 0005: A conflicting PR is merged on the box, then signed and pushed on its own

- **Status:** Accepted
- **Date:** 2026-12-01
- **Change size:** small

## Context

A ticket's draft PR goes stale when its base moves, and a conflict left Guy to merge by hand,
the one step between dropping tickets and reviewing PRs that ADR 0004 left manual. Only GitHub
knows a PR conflicts, the box has no gh, and only the box merges and edits code (docs/ring.md).

## Decision

1. **The Mac's sweep asks GitHub.** For each approved, live ticket in a repo in `checkouts`
   whose open PR GitHub calls `CONFLICTING`, it starts a `merge` agent in the ticket's worktree.
   The agent merges `origin/<base>`, resolves the conflicts, runs the tests and commits, without
   pushing. `merge-run.md` beside the ticket records the run and the PR head it was for, so one
   head gets one merge.
2. **The Mac signs and pushes when the merge holds the base.** Once that run has finished and the
   branch contains `origin/<base>`, the sweep runs `sand sign <branch> --yes --push`. That is
   signing and pushing only, never `up`, so no drafted reply is posted with it.
3. **What authorizes the push is the Mac's, not the box's.** A GLM-5.3 review found every input to
   the first version's push was box-writable: `merge-run.md`, the run's `end.md`, and the "has the
   base" probe, which ran in the box's own git. So an agent could stack any commits on an
   approved PR and have them signed and pushed in a loop. Now the Mac records the merge run it
   starts, keyed by ticket and PR head, under `~/.local/state/sand/merges/`. Each head gets one
   attempt. The push goes through `sand sign --merge-of <PR head>`, which refuses unless the tip is
   one merge commit whose first parent is that head and whose second holds the Mac's own fetch of
   the base. `merge-run.md` is for the run board only.
4. **A merge that fails is reported once.** The operator decides, and a new PR head after that
   gets a merge of its own.

## Consequences

- The conflict resolution is agent-written code that the audit and the peer review never read.
  It is signed under the ticket's approval, like the rest of the branch, on a draft PR.
- One click per upload still covers everything up to a mergeable draft PR.

## Alternatives considered

- Rebasing: rewrites published commits, which signing refuses for good reason (docs/signing.md).
- Re-running both checks after every merge: two more model passes per base move, for a diff that
  is mostly the base's own reviewed commits. Revisit if a merge ever ships a bad resolution.
