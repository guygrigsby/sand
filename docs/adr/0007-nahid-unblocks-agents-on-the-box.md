# ADR 0007: nahid, a fixer on the box that unblocks agents

- **Status:** Accepted
- **Date:** 2026-12-01
- **Change size:** small

## Context

Every failed step today waited for Guy. A run log showing a missing tool, a Retry sent to the
wrong directory, a helper's question about the environment: each was something an agent on the
box could have seen and dealt with. The bugs that really needed fixing were in sand itself, and
no agent on the box should patch around those.

## Decision

1. **One agent outside the roster's tiers, `nahid`, on Fable** (`claude-fable-5-1`), named for
   Daevabad's healers.
2. **Started by events.** Dispatch starts it when a ticket's step fails: the same failures Retry
   reads (`ticketFailure`). It comes once for each failure (`fix-run.md` records which) and at
   most twice a ticket. Agents can also ask it, with `to: nahid`.
3. **It starts strict.** It may fix the box's environment and write `retry.md` (`by: nahid`), and
   answer what does not need the operator. A sand bug it writes up in `fix.md` and leaves alone.
   A decision about a ticket goes to the operator as a help request. It never touches a ticket's
   code, the check markers, `merge-run.md`, `publish.md` or `withdrawn.md`. Loosen this as it
   earns it.

## Consequences

- It runs as the box's one user with every tool, so its rules are the prompt's and the skill's,
  as agent separation is. What holds is the Mac side: it cannot approve, publish or post,
  because the approvals and pull records live on the Mac.
- The cap is counted from the ticket's `fix` runs, so resetting `fix-run.md` does not lift it.
  Help requests to nahid count too: four runs a ticket at most. The box writes the runs as well,
  so this stops a loop, not an attacker; a GLM-5.3 review found the first cap lived in a file any
  agent could reset, and the help path had none.
- nahid runs only in the ticket's own worktree, as git records it, with the branch that names
  the ticket out. Its prompt fences the box text that brought it, as a helper's does.

## Alternatives considered

- A clock that reviews every agent's state: runs when nothing failed, and costs every time.
- Letting it fix sand's code on the box: the fix belongs in this repo and on the Mac, and a box
  patch hides the bug from both.
