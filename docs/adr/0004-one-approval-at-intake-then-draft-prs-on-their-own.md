# ADR 0004: One approval at intake, then each ticket's draft PR opens on its own

- **Status:** Accepted; replaces decision 4 of ADR 0003
- **Date:** 2026-12-01
- **Change size:** medium

## Context

Guy wants nothing to do between dropping tickets on the run board and reading their draft PRs.
Two steps still waited for him: `sand new --inbox` asked about each upload, and each PR waited for
Up and its dialog. Everything between already ran itself.

Every agent on the box can write the inbox and the events, and the run board cannot prove an
upload came from Guy. Wiring both steps to run on their own, with no approval anywhere, would let
any agent get code signed with Guy's key and pushed as a draft PR, with nobody seeing it. A
GLM-5.3 review of the Up dialog also found that Approve did more than it said: for a ticket with
an open PR it posted box-drafted replies, and the title shown could change before the PR opened.

## Decision

1. **The one human step is a dialog at intake.** An upload makes `sand watch` run `sand new --inbox
   --dialog`: triage as before, then one macOS dialog listing the tickets and their tiers. Approve
   assigns them all.
2. **The Mac records what it approved, on the Mac.** Every ticket `sand new` assigns, from the
   prompt or the dialog, gets a file under `$XDG_STATE_HOME/sand/approved/<owner>/<repo>/<KEY>`
   (`~/.local/state` by default). No agent can write there.
3. **Approved tickets publish on their own.** On every sweep (on connecting, after every event,
   every 15 minutes) `sand watch` takes each approved, live ticket of each repo in `checkouts`
   that has a PR description and no PR yet. When `checkAudit` passes, it runs `sand up --ticket
   KEY --yes` in the Mac checkout and writes `publish.md`.
4. **It only opens.** A ticket whose branch already has an open PR is left to `sand up` by hand,
   so the automatic path never posts replies.
5. **Up approves what intake did not.** For an approved ticket Up only wakes the sweep. For one
   assigned before the ledger existed, it asks in a dialog whether to approve that ticket.

## Consequences

- From the drop to the draft PR, Guy clicks once per upload.
- A ticket an agent invents never reaches GitHub: it is not in the ledger.
- What Guy approves is the ticket, not the code. The audit and the peer review read the code
  before it publishes, and the PR is a draft. That reading is evidence against a careless agent,
  not a gate against a hostile one: `checkAudit` checks files the box writes, and the box's own
  dispatcher starts those runs, so the Mac has no record of its own to check them against. A
  GLM-5.3 review said so. The intake dialog is the one gate.
- The ledger lives on one Mac: tickets assigned from another Mac need Up once.

## Alternatives considered

- No gate at all: hands-off, and any agent can publish under Guy's key.
- A dialog at publish, per ticket: one click per ticket instead of per upload. Approve also did
  more than it said.
