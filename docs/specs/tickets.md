# Tickets domain model

Every object here is stored as files on the box under
`~/.sand/<owner>/<repo>/tickets/<ticket-key>/`. A later fact is its own file, and the file's
absence is the state. The Mac, the orchestrator and a future UI all read the same files.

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
| `agent` | string | The agent's name, lowercase letters only. Addresses the assignment for the operator and the orchestrator |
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

- At most one run without a run end. Two harness processes in one worktree corrupt it.
- `Start` and `Resume` are refused while a run has no run end, and after a withdrawal.
- `Publish` is refused unless the last run ended `finished`, a PR description exists, and the
  branch has commits over `baseCommit`.
- `Publish` happens once. Later runs push to the published branch through `sand up`.
- `branch` and `worktree` never change.

Box-wide rules, outside any one assignment: one assignment per ticket key, and one assignment
per agent name, among assignments not withdrawn. The Mac checks both before it creates one.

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
| `Run` | has-a (owned) | 1 to 0..n |
| `PRDescription` | has-a (owned) | 1 to 0..1 |
| `Publication` | has-a (owned) | 1 to 0..1 |
| `Withdrawal` | has-a (owned) | 1 to 0..1 |

## Ticket

Value object, owned by `Assignment`. A Jira issue as sand received it.

### Fields

| Field | Type | Meaning |
|---|---|---|
| `key` | string | The Jira key, `[A-Z][A-Z0-9]+-[0-9]+`. Names the directory and the branch |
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

Entity, owned by `Assignment`. One harness process the box supervises.

### Fields

`runs/<n>/run.md` holds these as front matter, and the prompt as its body.

| Field | Type | Meaning |
|---|---|---|
| `n` | int | 1, 2, 3 in start order. Identity within the assignment |
| `kind` | `RunKind` | What it was started for |
| `harness` | string | A name from the harness table |
| `model` | string | The model the harness was given. Empty means the harness default, as in config |
| `session` | string | The session id sand gave the harness. A resumed run carries the session it continues |
| `unit` | string | The systemd unit, `sand-<repo>-<ticket-key>-<n>` |
| `prompt` | string | The prompt, verbatim |
| `startedAt` | Timestamp | |

The harness output goes to `runs/<n>/log`, append only.

### Relationships

| With | Kind | Cardinality |
|---|---|---|
| `Assignment` | owned by | 0..n to 1 |
| `RunEnd` | has-a (owned) | 1 to 0..1 |

## RunKind

Enumeration.

| Value | Means |
|---|---|
| `work` | Do the ticket: change code, test, commit, write the PR description |
| `review` | Work the review threads `sand comments pull` put on the box |
| `ci` | Fix the failing checks `sand ci pull` put on the box |
| `description` | Only write the PR description |
| `resume` | Continue the last run's session with a new prompt |

## RunEnd

Value object, owned by `Run`, stored as `runs/<n>/end.md`. Exists exactly when the run stopped.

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
opened the PR.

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
    Assignment *-- "0..n" Run
    Run *-- "0..1" RunEnd
    Assignment *-- "0..1" PRDescription
    Assignment *-- "0..1" Publication
    Assignment *-- "0..1" Withdrawal
```

## Open, not assumed

- Does an agent outlive its assignment? The model keeps the name on the assignment. An agent with
  its own history would be a second aggregate.
- Where do agent names come from?
- What does withdrawal do to the worktree and the branch: remove both, keep both, or ask?
- What ends an assignment after its PR merges: a withdrawal, or a new fact of its own?
- The concurrency cap on the box, and whether a queued assignment starts when a run ends.
- Which Jira CSV columns are required. Assumed `Issue key`, `Summary`, `Description`, matched by
  header name.
