# ADR 0001: Tickets run as supervised units on the box and publish as draft PRs

- **Status:** Proposed
- **Date:** 2026-11-30
- **Change size:** large (DDD applied)

## Context

The operator wants to hand sand a set of Jira tickets, as a CSV or one pasted at a time, and
have each one worked in parallel by a named agent in its own worktree, ending in a draft PR.
They manage the agents by talking to one Claude Code session on the box, and later through a
UI that shows every agent and its ticket.

Three things in sand today block that. `RunAgent` holds one ssh session open per agent and
Ctrl-C kills it, so nothing runs without a terminal on the Mac. `sand new` takes a GitHub issue
and switches the box's primary checkout, so only one ticket can be in progress. Nothing records
an agent's state anywhere a second reader can find it. See the [context map](../specs/language.md).

## Bounded contexts

One core context, Sand, spans both machines. Work on the box and Publishing on the Mac are
groupings inside it: they share every word. Jira, GitHub, the harnesses and systemd are
external, each behind one adapter.

## Ubiquitous language

Pinned by this change: ticket, assignment, agent, run, run end, session, PR description,
publication, withdrawal, orchestrator. "Draft" now means only GitHub's draft state; the title
and body files are the PR description. A Jira ticket is never called an issue. The assignment's
state is derived, never stored.

## Domain objects and invariants

See [tickets domain model](../specs/tickets.md) for every object and field.

| Aggregate root | Consistency boundary | Invariants that shaped this decision |
|---|---|---|
| Assignment | one ticket's directory on the box | at most one run without a run end; publish once, only after a finished run with a PR description and commits |

| Box-wide rule | Checked by | When |
|---|---|---|
| one live assignment per ticket key | the Mac | before it creates an assignment |
| one live assignment per agent name | the Mac | before it creates an assignment |

## Anti-corruption layer

- **Jira.** A ticket parser on the Mac reads a CSV by header name, or the `sand new` prompt.
  No Jira credential exists anywhere, and no Jira field name leaves the parser.
- **systemd.** A box script, `run.sh`, is the one implementation of starting, following and
  ending a run. It maps a run to a transient unit and the unit's exit to `end.md`. The Mac sends
  it on stdin with every call, so the box still runs no `sand`. The orchestrator will need it
  installed (phase 4), written by the Mac like the skill.
- **Harness.** The existing harness table gains each harness's session flag. Both take a
  session id given in advance (`claude --session-id`, `pi --session-id`), so sand assigns it and
  resume never depends on parsing output.

## Decision

1. `sand new` reads tickets from a Jira CSV or a prompt on the Mac. For each ticket it creates a
   linked worktree on the box at `~/projects/<repo>-worktrees/<ticket-key>`, on the branch
   `<branch_prefix>/<ticket-key>-<summary-slug>` from a fresh `origin/main`, writes `ticket.md`,
   names the agent and starts a `work` run. The GitHub-issue form of `sand new` goes.
2. Each run is a `systemd-run --user` transient unit, not an ssh session. The unit survives the
   Mac closing its terminal, the ssh connection dropping and, with linger on, the operator
   logging out. Its output goes to `runs/<n>/log`. Its exit writes `end.md` through
   `ExecStopPost`.
3. State lives in files under `tickets/<ticket-key>/`, one file per fact. The Mac, the
   orchestrator and the UI read the same files.
4. The Mac publishes on an event. A launchd agent keeps one ssh connection to the box, following
   the journal of the sand units. When a `work` run ends `finished` with a PR description, it
   runs the publish path for that assignment: sign, push, `gh pr create --draft`, then
   `published.md`. On every connect it reconciles from the files first, so a run that ended while
   the Mac slept still publishes when it wakes. A dropped connection reconnects with backoff.
5. The orchestrator is a Claude Code session on the box. A section of the sand skill tells it how
   to list assignments, read a run's log, start, resume and stop runs through `sand-run`, and
   withdraw an assignment. It cannot publish: that needs the key and `gh`, which are on the Mac.

Phasing:
- First, runs become units, with run ends, behind the existing pull commands. Built: runs live
  under `runs/<id>/` rather than inside a ticket's directory, because review and CI runs exist
  without an assignment. A run names its ticket instead.
- Then tickets and assignments through `sand new`. Built: names come from a fixed list of the
  creatures of Daevabad, the run board's theme, the first free one; there is no concurrency cap yet, so every ticket's agent
  starts at once.
- Then the Mac sensor and draft publication.
- Then the orchestrator skill.

The UI reads the files and comes after all four.

## Consequences

- Agents keep working with the Mac's terminal closed. Watching them moves from a held ssh session
  to reading `log`, which the pulls' streaming output also has to move to.
- One file layout serves the Mac, the orchestrator and the UI. Changing it is a change to all
  three, so it is part of the skill's contract like the thread files.
- Publication needs the Mac awake and online. A draft PR appears after the Mac wakes, not when
  the run ends.
- The box gains a script written by the Mac, the second thing after the skill. Revisit if a third
  appears: at that point a box-side binary would be one install instead of three files.
- Stacked tickets stay unsupported (ADR to come with the stacks work).

## Decided: unattended signing for ticket draft PRs

Guy decided on 2026-12-01: a ticket's PR opens as a draft, so `sand up` signs and opens it without
asking, with or without `--yes`. What still holds is the operator confirming the ticket at intake,
the GLM audit answered before the PR opens, the commit-author check, and the draft itself, which
asks nobody for review until the operator marks it ready. A box branch with no PR that is not a
ticket still asks, since nobody chose it. Under one box user an agent could dress a branch up as a
ticket. The draft and the operator's read before ready are what catch that. The options as they
were weighed:

Publishing a draft PR signs the agent's commits. Signing today asks the operator to vouch for the
diffstat first (`docs/signing.md`), and an event-driven publish has nobody to ask. Options:

1. Sign unattended for draft PRs only, behind a config key the operator sets once. The
   author-identity check still applies. Marking the PR ready (`sand ready`, new) shows the whole
   diffstat and asks.
2. Keep the prompt: the sensor sends a macOS notification and the publish waits for the operator
   to run `sand up`.
3. Push unsigned to a draft PR and sign when it goes ready. This needs the pre-push hook bypassed
   for GitHub, and the PR shows unverified commits until then.

Option 1 depends on where the branch came from. Today `--yes` skips nothing for a box branch with
no PR, because the box put it forward (`docs/workflow.md`). An assignment's branch is one the Mac
created from a ticket the operator gave it, so the sensor may sign only branches with an
assignment. A branch the box made by itself still asks.

Recommendation: 1. A draft PR requests no review, so nobody acts on it before the operator
looks. Option 2 gets the same signature a minute later, from an operator who has not read the
diff either. The prompt still gates `ready`, the step that asks for review.

## Alternatives considered

- tmux sessions for runs: there is no exit event to react to and no restart policy.
- Holding one ssh session per agent from the Mac: today's model, and it dies with the terminal.
- SQLite on the box for state: a second store that agents and the skill cannot read with `cat`,
  for data that is a handful of files per ticket.
- Polling from the Mac on a timer: it fires when nothing changed. The journal follow reacts to
  the unit's exit itself.
- The box opening PRs: it has no key and no `gh`, by design (`docs/ring.md`).
