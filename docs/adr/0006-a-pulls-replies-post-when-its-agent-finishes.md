# ADR 0006: A pull's replies are posted when its agent finishes

- **Status:** Accepted; amends decision 4 of ADR 0004 for pulls the Mac started
- **Date:** 2026-12-01
- **Change size:** small

## Context

Since Mac commands stopped waiting for agents, `sand pull` returns at once and its agent works
for half an hour more. Guy ran `sand up` in that time and saw no replies on #3433 and #3434: up
refuses a branch whose worktree an agent still holds, so the replies waited for a run of up that
nothing prompted.

## Decision

1. **The Mac records each pull it starts**, under `$XDG_STATE_HOME/sand/pulls/<owner>/<repo>/<n>`:
   the run of every `review`, `ci` or `pull` agent.
2. **The sweep posts it once the run has finished.** It runs `sand up <n> --yes` in the repo's
   checkout, which signs, pushes, checks GitHub and posts the drafted replies, and then drops the
   record. A run that failed is dropped without posting.
3. **Only recorded pulls.** Any agent can write thread files for any PR, so a reply nobody pulled
   is never posted on its own.

## Consequences

- Replies an agent drafts go out under Guy's name without his reading them first, with the
  commits the agent made. The skill tells agents so: a reply is final when written.
- "Finished" is read from the run's `end.md`, a box file. A GLM-5.3 review pointed out an agent
  can forge it, stop its unit and have its commits and replies go out early. That buys the agent
  nothing it lacked: the pull agent already writes the commits and the replies that post. The
  trust is in the agent, given when Guy said yes to this; the record only keeps a reply nobody
  pulled from going out.
- A post that fails is tried on the next two sweeps before it is left to `sand up`, so one blip
  does not lose the replies.
- A pull started before this, or from another Mac, still waits for `sand up`.

## Alternatives considered

- Posting replies for every pending thread file on the box: any agent could then post anything
  on any PR in a checked-out repo.
