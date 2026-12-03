# ADR 0008: A branch made by hand is adopted as a ticket, asked about once

- **Status:** Accepted; replaces the no-prompt opening of 1f13766
- **Date:** 2026-12-03
- **Change size:** small

## Context

Guy works with agents on the box directly, and the branches they make have no ticket, so `up`
stopped at "no PR draft". `1f13766` had `up` draft them and open them unasked. A GLM-5.3 review
then found that this let any agent plant a branch and have the Mac sign it with Guy's key and
push it, with no prompt anywhere. Before, this was the one path that always asked. And those
branches never got the audit or the peer review, which Guy wants on every branch.

## Decision

1. **`up` asks once per hand-made branch, in a dialog**: adopt it as a task?
2. **A yes makes it a ticket.** It gets a task number, taken under the run board's lock, and a
   `ticket.md` with `source: adopted`. The Mac records the adoption (`~/.local/state/sand/adopted/`)
   and the approval. The drafting agent writes the PR into the ticket's directory, and from there
   it is any ticket: the audit, the peer review, the findings answered, and the sweep opens the
   draft PR.
3. **A no is recorded too**, so the branch is not asked about again.
4. **The branch keeps its name.** sand maps a branch to its ticket by name or by the Mac's
   adoption record, never by `ticket.md`, which the box writes.
5. **Findings with no session to resume go to a fresh agent** for an adopted ticket. Before, the
   gate counted them answered, unread. A ticket worked in a session with the operator
   (`source: local`) still leaves them to that session.

## Consequences

- One click per hand-made branch, the same gate intake has.
- An agent that plants a branch gets a dialog, not a signed push.

## Alternatives considered

- No gate, as `1f13766` had: an agent's branch is signed and pushed under Guy's key unseen.
- Asking at every `up`: the gate becomes a key Guy presses without reading.
