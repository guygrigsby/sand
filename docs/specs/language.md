# Context map: sand

## Ubiquitous language

| Term | Means | Lives in |
|------|-------|----------|
| Ticket | A Jira issue as sand received it: its key, summary and description. Sand never changes it. | Sand |
| Ticket key | The Jira key, `PLAT-123`, or a bare number for a one-off task from the run board, `10000`. Names the ticket's directory and its branch. | Sand |
| Task | A ticket with no Jira issue, written on the run board and keyed by a number from its counter. Its branch is `<prefix>/task-<n>-<summary>`, and its PR has no Fixes line. | Sand |
| Assignment | One ticket that one agent works, in one worktree on one branch, until it is withdrawn. | Sand |
| Agent | A named worker from the roster, a creature of Daevabad (`marid`, `sobek`, `rukh`), bound to one tier. It outlives its assignments. The name is how the operator, the orchestrator and other agents address it. | Sand |
| Roster | The twelve agents, four per tier. A fixed list in sand. No agent is called djinn: in Daevabad every marid, ifrit and daeva is a djinn, so the name read as a category, and the river marid sobek took its place. | Sand |
| Tier | The Claude model an agent runs: `opus`, `sonnet` or `haiku`, each an alias for that model's latest release. | Sand |
| Triage | The Haiku pass at intake that proposes a ticket's tier, with a one-line reason. | Sand |
| Help request | One agent's question to another agent, or to a tier, as `help/<id>/request.md`. | Sand |
| Helper | The agent answering a help request, read-only, in the requester's worktree. | Sand |
| Audit | The GLM-5.3 pass over a finished branch for bugs and security, written to `tickets/<key>/audit.md`. | Sand |
| Peer review | The Opus pass over a finished branch after its audit is answered, the way a teammate reads a PR, written to `tickets/<key>/peer-review.md`. | Sand |
| Branch check | An audit or a peer review: a read-only pass whose findings the branch's agent answers before the PR opens. | Sand |
| Fixer | nahid, the one agent outside the roster's tiers, on Fable: started by dispatch when a ticket's step fails, or asked by an agent with `to: nahid`. It fixes the box and retries; it never edits a ticket's code. | Sand |
| Adoption | A branch made on the box by hand that the operator, asked once by `up`, took on as a task: its key recorded on the Mac under `~/.local/state/sand/adopted/`, its ticket.md `source: adopted`. | Sand |
| Approval | The operator's yes to a ticket running to its draft PR, given at intake or from Up, recorded on the Mac under `~/.local/state/sand/approved/`. Only approved tickets publish on their own. | Sand |
| Event | A fact the box tells the Mac (`run.ended`, `question.asked`, `inbox.waiting`, `publish.requested`, `ticket.withdrawn`), spooled under `events/` until the Mac acks it. Never a command. | Sand |
| Run | One harness process the box supervises for an assignment: the first work, a review round, a CI round or a description. | Sand |
| Run end | The fact that a run stopped, and how: finished, failed, stopped or lost. | Sand |
| Harness | The agent CLI a run starts: `claude` or `pi`. | Sand |
| Session | The harness's conversation for a run, by the id sand gives it. Resuming a run continues its session. | Sand |
| Worktree | A Git checkout with its own directory, index and checked-out branch. On the box, each assignment has its own linked worktree. | Sand |
| Primary checkout | `~/projects/<repo>` on the box, the repo's first worktree. Assignments do not run there. | Sand |
| PR description | The title and body files an agent writes for its branch's pull request. | Sand |
| Publication | The fact that the Mac signed and pushed the branch and opened its draft PR. | Sand |
| Withdrawal | The fact that the operator ended an assignment before or after publication. | Sand |
| Orchestrator | The Claude Code session on the box that the operator talks to about every assignment. An actor, not an object. | Sand |
| Box | The sandbox host: worktrees, runs, the orchestrator. No key, no `gh`, no token. | Sand |
| Mac | The operator's machine: Jira input, signing, pushing, opening PRs. | Sand |

## Contexts

| Context | Subdomain | About |
|---------|-----------|-------|
| Sand | core | Tickets worked by agents on the box into signed draft PRs from the Mac |
| Jira | generic, external | Where tickets are written. Reached only through a CSV export or a paste |
| GitHub | generic, external | Pull requests, reviews, checks. Reached only through `gh` on the Mac |
| Harness | generic, external | `claude` and `pi`, started headless on the box |
| systemd | generic, external | Supervises runs on the box as `--user` units |

Inside Sand, groupings, one language throughout:

| Grouping | Owns |
|----------|------|
| Work, on the box | Assignment, Run, Run end, PR description, Withdrawal |
| Publishing, on the Mac | Publication; the existing sign, push and review loop (`docs/ring.md`) |

## Relationships

| Upstream | Downstream | Pattern | Notes |
|----------|-----------|---------|-------|
| Jira | Sand | ACL | The ticket parser on the Mac maps CSV columns or a paste to Ticket. No Jira credential exists anywhere. |
| GitHub | Sand | ACL | `gh.go`. `gh` types never leave it. |
| Harness | Sand | ACL | The harness table (`skill.go`) maps a run to argv, its session flag and its output stream. |
| systemd | Sand | ACL | The box run script maps a run to a transient unit and a unit's exit to a run end. |

## Ambiguous terms

| Term | Meaning A | Meaning B | Resolution |
|------|-----------|-----------|------------|
| "draft" | GitHub: a PR in draft state | Code today: the title and body files (`prDraft`, `pr-draft/`) | The files are the PR description. "Draft" means only the GitHub state. Code renames when this lands. |
| "issue" | GitHub issue (`sand new <n>`, `issue-<n>/`) | Jira ticket | A Jira one is a ticket. "Issue" keeps meaning GitHub's. |
| "agent" | Code today: one harness process (`AgentRun`) | The named worker | The process is a run. The agent is the name on the assignment. |
| "review" | A GitHub review and its threads (`comments pull`, `pr review`) | The GLM pass over a branch | The GLM pass is an audit. "Review" keeps meaning GitHub's. |

## Stored and derived

- Stored: the ticket as received, verbatim. The assignment's agent name, branch, worktree and base commit. Each run and each run end. The PR description. The publication and the withdrawal.
- Stored deliberately: the branch name. It derives from the ticket's summary, which can change in Jira, and the branch must not.
- Derived, never stored: the assignment's state (from its runs, run ends, publication and withdrawal). Whether a run is still going (a run with no run end, checked against its unit). The agent's current activity (the tail of the run's log).

## Still open

- How many runs may go at once on the box before the rest queue?
