# ADR 0002: A fixed pool of agents bound to models, with triage, help and audit

- **Status:** Accepted
- **Date:** 2026-12-01
- **Change size:** large (DDD applied)

## Context

Every agent ran the same model, the configured one, and Guy wants the model to fit the ticket.
Opus should not get every ticket. He also wants agents able to ask each other for help. Every
finished branch should also get the GLM-5.3 review sand's own changes get, before its PR opens.
ADR 0001 left open whether an agent outlives its assignment. This answers yes. See the
[context map](../specs/language.md) and [tickets model](../specs/tickets.md).

## Ubiquitous language

New: roster, tier, triage, help request, helper, audit. "Review" keeps meaning a GitHub review
and its threads. The GLM pass over a branch is an audit, and picking a ticket's model is triage.

## Decision

1. **The roster is twelve agents, four per tier.** A tier is a Claude model alias: `opus`,
   `sonnet` or `haiku`, always that alias's latest model. Each agent is bound to one tier. It is a
   fixed list in sand, because a roster that changes per Mac breaks "ask an Opus". Twelve agents
   also caps concurrent assignments at twelve, and four per tier.
2. **Triage proposes each ticket's tier at intake.** Before the operator is asked anything,
   `sand new` runs a Haiku pass per ticket, all at once and with every tool off. Each pass answers
   with one tier and a one-line reason. The confirmation shows `<key>  <summary>  → <tier>:
   <reason>`, and the operator can answer `y <key>=<tier> ...` to override. A ticket goes to the
   first free agent of its tier. A tier with no free agent fails that ticket, saying so. Triage
   that fails falls back to `sonnet` and says why. `ticket.md` records the tier and the reason.
3. **Help requests are answered read-only.** An agent writes `help/<id>/request.md`, naming an
   agent or a tier and asking its question, then ends its turn. A helper runs in the requester's
   worktree under its lock, with only read tools enabled by the harness. Its final answer becomes
   `response.md`, and the requester's session resumes with it. A helper changes nothing.
   Otherwise two agents would commit over each other in one tree, and a manipulated agent could
   use a stronger one to make its changes.
4. **Every finished branch is audited by GLM-5.3 through `pi`.** The audit writes
   `tickets/<key>/audit.md`, and the work agent resumes to fix or answer each finding. `sand up`
   opens the PR after that.
5. **An Opus peer review follows the audit** (added 2026-12-01). It reads the branch after the
   audit's findings are answered, as a teammate reviews a PR, read-only, and its findings resume
   the agent the same way. `sand up` waits for both.
6. **Every step is triggered by a run ending.** A help request, an answer, a finished branch and
   an audit each end a run. So the unit's ExecStopPost starts the dispatcher on the box, with no
   watcher and no clock. It works while the Mac sleeps, which is why the dispatcher is on the box.

## The dispatcher's form (decided: 2)

It starts runs and resumes sessions on the box with nobody on the Mac, so real logic lives there:
reading the harness's JSON and deciding the next step.

1. A shell script the Mac sends like the skill. This keeps "the box runs no sand", but it needs
   `jq` or `python3` on every box, and its logic is untestable in Go.
2. A Linux build of sand from the same version, installed by the Mac, used only for a credential-
   free `sand box dispatch`. Same code, same tests. It ends the "no sand on the box" rule. ADR
   0001 named the third box-side file as the point to revisit that rule.

Guy chose 2. `make install` and `install.sh` put Linux builds beside the Mac's binary, and the Mac
copies the box's to `~/.sand/bin/sand` when its checksum differs (`boxbin.go`).

## Consequences

- The model is chosen per ticket, so most tickets stop costing Opus.
- Agent names are now identities with a tier. The run board can show which tier is busy.
- Twelve assignments at most. A thirteenth ticket waits for a withdrawal, or goes to another tier.
- The box now runs one sand subcommand. Revisit if it ever needs a credential: that would be the
  ring broken, not extended.

## Alternatives considered

- Model per ticket with any free name: "ask an Opus" would then name no one.
- The operator picks every model: Guy asked for an audit to pick it.
- A helper that can edit: two agents in one tree is what the agent lock exists to prevent.
