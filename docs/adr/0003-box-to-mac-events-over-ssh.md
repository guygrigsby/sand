# ADR 0003: The box tells the Mac what happened, over the Mac's ssh, and the Mac decides

- **Status:** Accepted; decision 4 replaced by ADR 0004
- **Date:** 2026-12-01
- **Change size:** medium

## Context

The box knows the moment something happens: a run ends, an agent asks the operator, an upload
lands, the operator presses Up on the run board. The Mac, which alone can sign, push and talk to
GitHub, found out only when Guy ran a command. Guy wants the box able to reach the Mac over one
connection the Mac opens, with the protocol so strict the box gets no room for autonomous work on
the Mac. The first use he named is cleaning up a worktree once its PR merges.

## Decision

1. **Transport: the Mac's ssh.** `sand watch` on the Mac runs `ssh <box> ~/.sand/bin/sand box events`
   and holds it. The box writes one JSON event per line to stdout; the Mac writes one `ack <id>`
   per line back. No listener on the box, no new credential: ssh is the authentication.
2. **Events are facts, never commands.** A closed set of types, each with identifiers only, every one
   checked against its pattern: `run.ended {repo, run}`, `question.asked {repo, ticket, help}`,
   `inbox.waiting {repo, file}`, `publish.requested {repo, ticket}`, and since then `ticket.withdrawn
   {repo, ticket}`. Version 1. A line with an unknown
   type, an unknown or missing field, a value off its pattern or over 1 KB is dropped and logged.
3. **The Mac re-derives everything.** On an event it re-reads the box and GitHub itself and acts only
   through its existing gated commands. Every agent on the box can write what the page writes, so an
   event can at most cause a needless check or a dialog to decline.
4. **Anything that publishes is approved on the Mac.** `publish.requested` opens a macOS dialog with
   the PR's title, and `sand up` for that ticket runs only on Approve. The dialog is where agents
   cannot reach; the run board's button is only a request.
5. **Durable.** Producers write events as files under `<remote_dir>/events/`, through a rename. `box
   events` sends every file, then waits on inotify for new ones, and removes a file when its ack
   arrives. An event the Mac never acked is sent again on the next connection. `sand watch` is a
   launchd agent that reconnects with backoff.
6. **Merged PRs are cleaned up from the Mac.** The box cannot see a merge: it has no `gh`, and a squash
   leaves no trace in git. So `sand watch` asks GitHub, on connect, on every event and every 15
   minutes (GitHub cannot reach the Mac, so a clock is the only sensor there is). For an assignment
   whose PR merged with the box's branch head as the PR's head, it removes the worktree and branch on
   the box and records `merged.md`, which frees the agent. Anything only the box has keeps it all and
   is reported.
7. **Repos map to Mac checkouts by config.** `checkouts: owner/repo=path,...`, because Guy's checkouts
   do not mirror the box's `~/projects/<repo>`.

## Consequences

- A forged event costs a check or a dialog, never an action.
- `sand watch` needs the Mac awake and logged in; events wait on the box until it is.
- The one clock is the merge check, and only because GitHub cannot reach the Mac.

## Alternatives considered

- A websocket server on the box: a listener and an auth of its own, reachable by every agent on the
  box. ssh already authenticates the one connection that matters.
- Trusting the run board's Up click: gives the box the autonomy on the Mac this exists to deny.
- The box polling GitHub for merges: the box holds no GitHub credential, by design.
