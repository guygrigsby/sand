# Tickets domain model

Every object here is stored as files on the box: an assignment under
`~/.sand/<owner>/<repo>/tickets/<ticket-key>/`, a run under `~/.sand/<owner>/<repo>/runs/<id>/`.
A later fact is its own file, and the file's absence is the state. The Mac, the orchestrator and
a future UI all read the same files.

## Contexts

```mermaid
flowchart TB
    subgraph SAND["Sand (core)"]
        subgraph WORK["Work, on the box"]
            Assignment; Run; RunEnd; PRDescription; Withdrawal
        end
        subgraph PUB["Publishing, on the Mac"]
            Publication
        end
    end
    JIRA[["Jira (external)"]] -.->|CSV or paste| Ticket
    Ticket --- Assignment
    HARNESS[["Harness: claude, pi (external)"]] -.-> Run
    SYSTEMD[["systemd --user (external)"]] -.-> RunEnd
    GITHUB[["GitHub via gh (external)"]] -.-> Publication
```

Only files cross between the machines: the Mac writes the ticket and the assignment over ssh,
and reads run ends and PR descriptions back. Nothing on the box reaches Jira or GitHub.

## Assignment

Entity, aggregate root. One ticket that one agent works, in its own worktree on its own branch.

### Fields

`ticket.md` holds the ticket and these fields as front matter.

| Field | Type | Meaning |
|---|---|---|
| `ticket` | `Ticket` | The ticket as received. Owned, immutable |
| `agent` | string | The roster agent working it (`marid`). The first free agent of the assignment's tier |
| `tier` | `Tier` | The model tier, from triage or the operator's override |
| `tier_reason` | string | Triage's one-line reason, `operator` for an override, or why triage fell back to `sonnet` |
| `branch` | string | `<branch_prefix>/<ticket-key>-<summary-slug>`, fixed at creation. Stored because the summary can change in Jira |
| `worktree` | string | Absolute path of the assignment's linked worktree on the box |
| `base` | string | The base ref the branch started from, `origin/main` |
| `baseCommit` | string | Full hash of `base` when the branch was created |
| `createdAt` | Timestamp | When the Mac created it |

The state is not a field. It derives from the runs, their ends, the publication and the
withdrawal (see States).

### Behaviors

- `Start(kind)` adds a run of that kind and starts its unit.
- `Resume()` adds a run that continues the last run's session with a new prompt.
- `Stop()` stops the running unit. Its run ends `stopped`.
- `Reconcile()` gives a run whose unit is gone and that has no run end a run end of `lost`.
- `Publish()` (Mac) signs, pushes and opens the draft PR, then records the publication.
- `Withdraw(reason)` stops any run and records the withdrawal.

### Invariants

- At most one run without a run end. Two harness processes in one worktree corrupt it. The
  worktree's agent lock enforces it: the unit holds the lock for its whole life.
- `Start` and `Resume` are refused while a run has no run end, and after a withdrawal.
- `Publish` is refused unless the last run ended `finished`, a PR description exists, and the
  branch has commits over `baseCommit`.
- `Publish` happens once. Later runs push to the published branch through `sand up`.
- `branch` and `worktree` never change.

Box-wide rules, outside any one assignment: one assignment per ticket key among assignments not
withdrawn, and one assignment per agent name among assignments not merged. A withdrawn one keeps
its name because it stays on the run board and can be reinstated: freeing it put two djinns on
the board, APER-124 withdrawn and APT-549 live. The Mac checks both before it creates one.

### States

```mermaid
stateDiagram-v2
    [*] --> queued: created by the Mac
    queued --> running: Start(work)
    running --> idle: run ends finished
    running --> failed: run ends failed or lost
    running --> idle: run ends stopped
    idle --> running: Start(review | ci | description) or Resume()
    failed --> running: Resume() or Start(work)
    queued --> withdrawn: Withdraw()
    idle --> withdrawn: Withdraw()
    failed --> withdrawn: Withdraw()
    running --> withdrawn: Withdraw(), after its run ends stopped
    withdrawn --> [*]
```

Anything not drawn is refused. Publication is separate from this machine: an `idle` assignment
with a publication is published and idle, and review and CI runs go on after it.

### Relationships

| With | Kind | Cardinality |
|---|---|---|
| `Ticket` | has-a (owned) | 1 to 1 |
| `Run` | referenced by | 1 to 0..n |
| `PRDescription` | has-a (owned) | 1 to 0..1 |
| `Publication` | has-a (owned) | 1 to 0..1 |
| `Withdrawal` | has-a (owned) | 1 to 0..1 |

## Agent

Value object, one of the roster's twelve. It is fixed in sand, so it has no file. Its identity
is its name.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | A creature of Daevabad, lowercase letters only |
| `tier` | `Tier` | The model it runs, for every run of every assignment it works |

An agent works at most one live assignment. It is free when no live assignment names it.

## Tier

Enumeration. A Claude model alias, resolved by the harness to that model's latest release.

| Value | Means |
|---|---|
| `opus` | The strongest model, for tickets that need design judgement or broad changes |
| `sonnet` | The default, for scoped changes with clear tests |
| `haiku` | The cheapest, for small mechanical tickets |

## Ticket

Value object, owned by `Assignment`. A Jira issue as sand received it.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `key` | string | The Jira key, `[A-Z][A-Z0-9]+-[0-9]+`, or a task's number, `[0-9]+`. Names the directory and the branch |
| `summary` | string | One line, not empty |
| `description` | string | The body, Jira markup kept verbatim. Can be empty, which means Jira had none |
| `source` | `TicketSource` | How it arrived |

### Invariants

- The constructor refuses a key outside the pattern and an empty or multi-line summary.

## TicketSource

Enumeration.

| Value | Means |
|---|---|
| `csv` | A row of a Jira CSV export |
| `paste` | Typed or pasted at the `sand new` prompt |

## Run

Entity, aggregate root. One harness process the box supervises as a `systemd --user` unit. A run
need not belong to an assignment: review, CI, description and issue runs start on any branch.
Built (`internal/sand/run.sh`, `RunAgent`).

### Fields

`runs/<id>/run.md` holds these as front matter, and the prompt as its body.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | `<yyyymmdd-hhmmss>-<6 hex>`, start time in UTC then random. Sorts in start order |
| `kind` | `RunKind` | What it was started for |
| `command` | string | The harness argv without the prompt, as started: harness, flags, model, session flag |
| `session` | string | The session id sand gave the harness. Empty means the run came from an `--agent` command, which sand cannot resume |
| `unit` | string | The systemd unit, `sand-<repo>-<id>` |
| `checkout` | string | The box checkout the run works in |
| `ticket` | string | The assignment's ticket key; a run with none belongs to no assignment. A copy for reading: the agent can rewrite run.md, so the unit's own `Environment=SAND_TICKET=<key>`, held by systemd, is what says which assignment a running unit works |
| `startedAt` | Timestamp | |
| `prompt` | string | The prompt, verbatim, as the body |

The harness output goes to `runs/<id>/log`, append only.

### Relationships

| With | Kind | Cardinality |
|---|---|---|
| `Assignment` | references (by ticket key) | 0..n to 0..1 |
| `RunEnd` | has-a (owned) | 1 to 0..1 |

## RunKind

Enumeration.

| Value | Means |
|---|---|
| `work` | Do the ticket: change code, test, commit, write the PR description |
| `review` | Work the review threads `sand comments pull` put on the box |
| `ci` | Fix the failing checks `sand ci pull` put on the box |
| `description` | Only write the PR description |
| `issue` | Only draft a GitHub issue (`sand issue create <brief>`) |
| `resume` | Continue the last run's session with a new prompt |

## RunEnd

Value object, owned by `Run`, stored as `runs/<id>/end.md`. Exists exactly when the run stopped.
The unit's `ExecStopPost` writes it, or `run.sh follow` writes `lost` when the unit is gone
without one.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `outcome` | `RunOutcome` | |
| `exitCode` | int | The harness's exit status. `-1` for `lost`, which has none |
| `endedAt` | Timestamp | For `lost`, when reconciliation found the unit gone |
| `evidence` | string | The unit's result line from systemd, verbatim |

### Relationships

| With | Kind | Cardinality |
|---|---|---|
| `Run` | owned by | 0..1 to 1 |

## RunOutcome

Enumeration.

| Value | Means |
|---|---|
| `finished` | The harness exited 0 |
| `failed` | The harness exited non-zero |
| `stopped` | The operator or the orchestrator stopped the unit |
| `lost` | The unit is gone and nothing recorded an end: a reboot or a crash of the unit itself |

## PRDescription

Value object, owned by `Assignment`, stored as `pr-title.txt` and `pr-description.md`. The agent
writes it at the end of a `work` or `description` run.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `title` | string | One line, not empty |
| `body` | bytes | GitHub Markdown, byte for byte as the agent wrote it |

## Publication

Value object, owned by `Assignment`, stored as `published.md`. Exists exactly when the Mac
has seen the PR open: `up` writes it once a ticket's PR is open and verified, whether it just
opened it or found it open, so a PR opened before this was written gets one on its next `up`.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `pr` | int | The PR number |
| `url` | string | The PR URL as `gh` reported it |
| `head` | string | Full hash of the signed head the PR opened at |
| `publishedAt` | Timestamp | |

## Withdrawal

Value object, owned by `Assignment`, stored as `withdrawn.md`. Exists exactly when the operator
ended the assignment.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `reason` | string | The operator's words. Not empty |
| `withdrawnAt` | Timestamp | |

A withdrawal is final until the operator reinstates the assignment, a separate act from Retry.
The run board's Reinstate sets `withdrawn.md` aside as `withdrawn.reinstated-<yyyymmdd-hhmmss>.md`,
through a link and a remove so nothing is overwritten, then starts one dispatch. Sand reads only
the name `withdrawn.md`, so a set-aside one is history, not state. The assignment then carries on
from the steps its markers say are left.

## RetryRequest

Value object, stored as `retry.md` in a ticket's directory or a help request's directory. Exists
exactly when the operator asked for a failed step to run again and no dispatch has taken it yet.
The run board writes it, then starts one dispatch. A withdrawal ends an assignment for good, and
Guy withdrew four whose only failure was a resume that sand broke, intending to start them over.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `requestedAt` | Timestamp | When the operator pressed Retry |
| `by` | string | `operator` |

### Behaviors

The dispatcher, not the page, works out what to redo, so the reset lives in one place. For a
ticket, in order, it redoes the first step that applies:

| Failed step | Evidence | What dispatch does |
|---|---|---|
| Stuck | `dispatch-error.md` | Removes it and takes the step it names again |
| A check, the audit then the peer review | `<check>.md` with `outcome: failed` | Sets `<check>-run.md` and `<check>.md` aside, and runs the check again |
| The answer to a check | `<check>-resumed.md` naming a run that did not finish | Sets it aside, and resumes the agent with the findings again |
| Work | The ticket's newest work or resume run ended `failed` or `lost`, with no PR description | Resumes the agent's session: "your last run ended <outcome>; carry on with the ticket" |

For a help request, the failed step is a stuck dispatch or its requester's resume, and dispatch
sets that marker aside and takes the step again. A helper run that failed is not one: its
failure is already the answer the requester resumed with.

"Sets aside" renames a marker to `<name>.failed-<run>.md`, so the record of what failed stays
beside it. When dispatch has taken the step, `retry.md` becomes `retried-<yyyymmdd-hhmmss>.md`.
A `retry.md` with nothing failed to redo becomes `retried-…` too, with `outcome: nothing to retry`.

### Invariants

- A retry redoes one failed step, never a step that is running or finished. A running unit's
  lock refuses it anyway.
- A withdrawn ticket is not retried: withdrawing is the operator saying stop. Reinstate, below
  under Withdrawal, is how an operator takes that back.
- A retry is the operator's or nahid's (ADR 0007): dispatch itself never retries on its own,
  because each resume reloads the agent's whole session. nahid writes `retry.md` with
  `by: nahid` after fixing what made the step fail, and comes at most twice a ticket.

## Everything at once

```mermaid
erDiagram
    ASSIGNMENT ||--|| TICKET : "works"
    ASSIGNMENT ||--o{ RUN : "starts"
    RUN ||--o| RUN_END : "ended by"
    ASSIGNMENT ||--o| PR_DESCRIPTION : "describes"
    ASSIGNMENT ||--o| PUBLICATION : "published as"
    ASSIGNMENT ||--o| WITHDRAWAL : "ended by"
```

```mermaid
classDiagram
    class Assignment {
        Ticket ticket
        string agent
        string branch
        string worktree
        string base
        string baseCommit
        Timestamp createdAt
        Start(kind)
        Resume()
        Stop()
        Reconcile()
        Publish()
        Withdraw(reason)
    }
    class Ticket {
        string key
        string summary
        string description
        TicketSource source
    }
    class Run {
        int n
        RunKind kind
        string harness
        string model
        string session
        string unit
        string prompt
        Timestamp startedAt
    }
    class RunEnd {
        RunOutcome outcome
        int exitCode
        Timestamp endedAt
        string evidence
    }
    class PRDescription {
        string title
        bytes body
    }
    class Publication {
        int pr
        string url
        string head
        Timestamp publishedAt
    }
    class Withdrawal {
        string reason
        Timestamp withdrawnAt
    }
    Assignment *-- Ticket
    Run --> "0..1" Assignment : ticket
    Run *-- "0..1" RunEnd
    Assignment *-- "0..1" PRDescription
    Assignment *-- "0..1" Publication
    Assignment *-- "0..1" Withdrawal
```

## Inbox

Not an object: the drop point where a ticket CSV waits for the Mac. The run board (sand-ui, on the
box) writes an uploaded Jira CSV to `~/.sand/<owner>/<repo>/inbox/`, byte for byte: the whole
upload, or its header and the rows the operator picked, each exactly as uploaded. It is named
`<yyyymmdd-hhmmss>-<name>.csv` in UTC; call that file name F, as in `20261130-213401-tickets.csv`.
It writes `F.tmp` first and renames it to F, so a reader never sees half a file and never reads a
`.tmp`. The Mac consumes it with `sand new`, through the phase 3 sensor.
- The Mac claims a file before it reads it, by renaming F to `inbox/F.taking`. The page's
  `inbox/*.csv` glob skips that, and the page shows it as being taken and refuses to edit it. So
  what the operator is asked about is what ends up in done/.
- A run that dies holding a claim leaves `F.taking` behind. The next `sand new --inbox` takes it
  again: it asks again, and skips keys already assigned. It is never renamed back to F.
- A consumed CSV moves to `inbox/done/F`.
- A CSV that does not parse moves to `inbox/rejected/F`, with `inbox/rejected/F.error` beside it,
  as in `20261130-213401-tickets.csv.error`. The error file holds sand's error, which names the
  bad row.

It sits outside `tickets/` because that directory holds only assignments, one per key. The Mac
consumes it with `sand new --inbox`, by hand or from a shortcut, from any directory: it reads
every repo's inbox on the box. The phase 3 sensor will call the
same code.

An inbox CSV proves nothing about who wrote it. Agents run on the box as the same user and can
write `inbox/` directly, so a prompt-injected agent could queue tickets that become prompts for new
agents. The Mac's consumer therefore assigns nothing on its own:
- It shows the operator every ticket in each inbox CSV and starts no agent until they confirm.
  This is the same rule `up` already applies to a box branch with no PR. Both `sand new --inbox`
  and `sand new <csv>` do it.
- It reads only real `<owner>/<repo>` directories and skips a symlinked owner, repo or inbox with
  a warning, so one CSV cannot start agents in two repos.

A CSV the operator declines moves to `inbox/rejected/F`, with `declined by the operator` in
`F.error`.

## Open, not assumed


- What should withdrawal do to the worktree and the branch? Today both stay, since they may hold
  work worth keeping. So `sand new` refuses a withdrawn key and prints the three commands that
  clear it. The run board writes `withdrawn.md` after stopping the unit.
- What ends an assignment after its PR merges: a withdrawal, or a new fact of its own?
- The concurrency cap on the box, and whether a queued assignment starts when a run ends.
- Which Jira CSV columns are required. Assumed `Issue key`, `Summary`, `Description`, matched by
  header name.
