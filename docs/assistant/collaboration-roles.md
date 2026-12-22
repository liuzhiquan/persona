# Collaboration roles and turn checkpoints

Two Labs trials extend a task and a session without changing the defaults: **Collaboration roles** gives a task an
ordered, durable multi-role stage pipeline and an in-task role hot-swap; **Workspace checkpoint rewind** restores a
turn's working tree from its hidden Git ref after the conversation was rewound. Both are off until the owner turns them
on in Settings › Labs, and while off they make no request and change no screen or menu.

## Collaboration roles (Labs `collaboration_roles`)

### The document

One `todo_role_pipelines` row per to-do (`server/internal/db/migrations/manager`), a JSON document served by the
manager:

```json
{
  "todo_id": "todo_…",
  "stages": [
    {"id": "investigate", "kind": "investigate", "role": "@codeinsight", "readonly": true, "contract": {"artifact": true}},
    {"id": "implement", "kind": "implement", "role": "@dev", "worktree": true, "contract": {"commit": true}},
    {"id": "review", "kind": "review", "role": "@review", "contract": {"commit": true, "verdict": true}}
  ],
  "max_rework_rounds": 2,
  "state": "running",
  "current": 1,
  "rework_rounds": 0,
  "attempts": [],
  "reworks": [],
  "hot_swaps": []
}
```

The catalog (`GET /api/v1/assistant/collaboration-roles`) is a read-only projection of the live worker roles of
`GET /api/v1/model-roles` (Settings › Models › Collaboration roles). Those roles are the one source: each entry's
`@handle`, display name, description, delegation mode, read-only constraint, real launcher/runtime/channel/model/
effort and ordered candidate chain all come from it, and the system `@supervise` role is left out because it cannot
be dispatched. Nothing is hardcoded per handle. A stage's defaults follow its kind: investigate is read-only and
hands on an artifact; implement isolates the worktree and hands on a commit; verify hands on a verdict; review names
the exact commit and a `pass` or `changes` verdict.

A worker role may carry optional stage defaults of its own (all omitted by older clients, and omitted means "follow
the handle and kind"):

| Field | Meaning |
| --- | --- |
| `pipeline_kind` | The stage kind this role takes in a pipeline: investigate, design, implement, verify, review or custom. |
| `pipeline_worktree` | Run the stage in its own worktree. An implement stage takes one unless the role sets this to false; the server writes false when the role is read-only or the kind is review/verify. |
| `pipeline_contract` | The default contract: `artifact`, `commit`, `verdict` and/or `summary`. Empty follows the kind. |

Without them, a handle names its defaults: `codeinsight` investigates, `review` reviews, `qa`/`verify` verify,
`architect`/`design` design, another read-only role investigates, and another writable role implements in a worktree.
These defaults apply to the pipeline projection only; the role's stored `readonly` remains its hard dispatch
constraint everywhere.

The retired `PUT /api/v1/assistant/collaboration-roles` and the `collaboration_role_catalog` settings field stay for
N-1 clients. The PUT accepts the old body and answers the projection without storing a second catalog; the settings
field decodes and is written back untouched but is never read as a role source.

### Where it appears

A task with a pipeline shows one quiet stage line at the top of its chat (TaskPanel, the standalone Agent page and the
task detail). A task without a pipeline draws nothing at all: no banner, no empty state and, when the task list
already says it has none, no loading strip and no pipeline request. The plan card keeps the "single Agent / role
pipeline" choice, and `task_plan.role_pipeline` can start one directly.

Every surface reads the server-projected `role_pipeline.effective_state` instead of guessing from the stored
document's `state` alone. The summary fuses the stored pipeline document, the task's lifecycle and wait state, and the
bound current-stage session's live state:

| `effective_state` | Meaning |
| --- | --- |
| `ready`, `running`, `rework`, `pending_review`, `needs_user`, `completed`, `cancelled` | The pipeline document's own state, unchanged. `completed` requires a genuine final passing receipt; a legacy document that stored `completed` without one projects as `closed`, never green. |
| `blocked` | The stored pipeline is `needs_user` (for example a handoff could not start, a workspace is not a Git repository, or the rework budget is exhausted) but no real owner decision is open. `needs_user` is projected only while the task is open and either an unanswered decision card asks the owner or the supervision state is `needs_user`; without an open decision, a pipeline waiting on the owner projects as `blocked` (orange attention, showing `last_finding`) and is never counted as "Needs you". If a bound current-stage session is actively working, it projects as `rework` when the task is reworking and `running` otherwise. Owner-wait kinds (`owner_decision`, `owner_action`) are decision waits, not `task_waiting`; `blocked`, `needs_user` and `rework` keep the current-stage and `!` marker. |
| `receipt_missing` | The bound current-stage Agent stopped normally without delivering a structured receipt. |
| `interrupted`, `usage_limit`, `failed` | The bound current-stage Agent stopped with a turn error, is waiting on a provider usage limit, or the task failed to start. |
| `task_waiting` | The task moved to a temporary external wait the pipeline does not drive (for example waiting on a PR or a parked task). The pipeline document stays active and recoverable: when the wait ends or a watch wakes the task, its stages and receipts continue or can still receive a rework. |
| `closed` | The task was accepted, cancelled, closed or taken over while the pipeline was active. A task is only permanently closed by one of these terminal outcomes; a temporary park or wait never closes the pipeline. |

The stored document itself is never rewritten to fabricate completion: stages without an accepted done receipt in the
current round stay `done: false`, a `changes` verdict or a blocked receipt is never a pass, and a parallel verification
group is done only when every seat passed the same locked commit with accepting receipts. Accepting a `needs_user` or
otherwise unpassed pipeline closes it as `closed` (`closed_reason: task_accepted`) without setting `completed` or
`FinalPassed`; the UI never paints such a pipeline green. A pipeline whose final stage genuinely passed keeps its passed
stage `done: true` after it closes. Parallel seats of a closed, paused or superseded round never project as `running`.
The pipeline's own word returns when the Agent continues. A real startup failure stays `failed` and remains visible
in every Web pipeline entry point even when the failed task row also carries `done_at`. `effective_state` is an
optional additive field in the Task wire contract (N-1 compatible: an older manager omits it, and clients then fall
back to the task's own status for the same word and tone).

Each task summary carries the pipeline document `revision`; Web surfaces match a hydrated summary only to the same
revision (or every bounded field from an older manager that omits it) and normalize residual `running` parallel
seats outside an active current group. A parallel stage that already completed its locked group head and common round
stays `done` on historical rounds even after later rework rounds reset the current seats.

When a running collaboration pipeline receives `task_review(verdict="rework")` while its current stage is a read-only
review or verify stage, the server validates the pipeline transition before writing the review ledger, routes the
rework through the orchestration back to the nearest earlier writable producing stage (within `max_rework_rounds`),
preserves the full structured checks, handoff commit/artifact and note in the rework record, releases the prior
parallel verification seats, and dispatches the writable stage instead of sending the rework text to the read-only
reviewing session. A read-only stage with no writable producer, an exhausted pipeline rework budget, an unreadable
pipeline or an unfinished handoff is refused with an explicit error and no ledger, feed or pipeline side effects. A
committed reroute claims its durable delivery synchronously so startup reconciliation can recover a lost reply. The
review ledger write and the pipeline transition, including the prepared handoff claim, commit atomically through the
same database transaction when both stores exist; a conflict or state change between preflight and commit is retried
from a fresh pipeline snapshot and, if the pipeline changed or persistently conflicts, returns a retryable error
instead of falling back to an ordinary send. A failed claim, handoff or pipeline save is reported back to the caller
rather than swallowed, and a committed rework never reports success before its route is persisted. In a non-Git
workspace a writable stage stays in the task workspace without creating a worktree and reuses a compatible producer
session; if a handoff is truly blocked the projection is `blocked`, not a fake `needs_user` decision card. When
the task is accepted, cancelled, closed or taken over by a new agent, the server explicitly closes the active pipeline
(`closed_reason`/`closed_at`) while keeping every accepted attempt and incomplete stage record; parking only projects
`effective_state: task_waiting`. Owner feedback on a `user_check` task reopens it and synchronously applies the same
pipeline rework, returning the feedback to the writable producing stage instead of relaying it to the review session;
a persisted round marker and deterministic request key make a failed reopen, pipeline save or feed write retryable in
the same acceptance round without duplicating the rework round, feed item or Agent delivery. The rework's
`request_key` is a server-internal idempotency field persisted for that recovery; clients receive it only as optional
metadata alongside `checks` and never derive workflow state from it. An owner Pass completes
the pipeline as `task_review(accepted)` would, and a pipeline save failure returns an error instead of reporting the
Pass as successful. Structured checks preserve the full multiline note and each check's `artifacts`; an older manager
omitting `revision` or the `blocked` state still renders through the documented fallback without ever showing
"Needs you" for a non-decision block.

Upgrading an open single-Agent task by hand is a low-frequency secondary action: with the Labs switch on, its `⋯`
menu offers **Run as a role pipeline…**, which opens a dialog with the stage composer. If the task already has a
running Agent, the dialog explains that Stage 1 goes to that same Agent by default unless an Ensemble Agent is
selected. There is no permanent button in the chat header.

### Personal Agents in a pipeline

In the Web stage composer, choose a role, then reopen its menu and pick a new or existing writable
conversation under **Ensemble**. A paired owner can search longer lists by name. Choosing the same role
again restores its configured runtime without resetting the contract. The optional
`personal_agent` field identifies the account by `account_id` and optionally a `session_key`. It changes the
executor, not the role or its evidence requirements. Stages requiring an isolated local worktree, including
implementation, stay on terminal Agents. A read-only instruction in a personal conversation is not a local
filesystem sandbox. Only share material the chosen service should see.

The composer reads `GET /api/v1/assistant/collaboration-roles?personal_agents=1` separately so discovery cannot
hold up ordinary role selection. The manager checks availability against the live connector again before sending.
A paired owner's direct start can initiate the first turn. Later stages and plan starts wait for **Send to Agent**
unless the existing session has a background follow lease. This action posts the displayed `expected_revision`
to `POST /api/v1/todos/{id}/pipeline/dispatch`. The connector still makes the final authorization and confirmation
decision. Neither a saved device ID nor a fallback terminal can authorize a later turn.

Each turn hands over the task title, bounded notes, stage instructions and relevant previous evidence. The manager
stores the dispatch before sending, polls the chosen session and accepts only a complete assistant JSON receipt
with the matching turn ID. A normal chat reply, a stale turn or an idle status cannot pass a stage. The same
contract, commit check, rework budget and supervisor review apply. A role switch keeps the conversation but retires
the old turn; a cancellation stops tracking without deleting the conversation. If delivery is uncertain, check the
conversation before retrying. No receipt within 24 hours moves the pipeline to Needs you.

### Receipts and progression

An agent reports a stage with `report_to_supervisor`: `head` (a full 40- or 64-character commit SHA) for implement and
review, `artifact_ref` for investigate, and `verdict` (`pass` or `changes`) for review. A review must name the exact
commit the implementing stage reported. A receipt is accepted only when the stage's contract holds; an accepted
non-final stage advances the pipeline and the next stage's prompt is sent to the agent already working the task. The
final review's `pass` moves the pipeline to `pending_review`; nothing is inferred from an agent merely stopping.

A review's `changes` sends the work back to the previous stage, at most `max_rework_rounds` times, carrying the review's
findings, the commit and the summary. At the cap, or on a blocked report, the pipeline moves to `needs_user`.
`task_review(verdict="rework")` on an active read-only review or verify stage follows the same orchestration path: it
reopens the nearest earlier writable producing stage as a rework round and dispatches that stage, never the read-only
reviewer session. When no earlier writable stage exists, the rework is refused there instead of being sent to the
read-only session. A task accepted, cancelled, closed or taken over settles the active pipeline as `cancelled` with its `closed_reason`;
a temporary parked wait does not. Stage `done` remains true only for the current stage with a genuine accepted passing
done receipt in the current round (or an earlier stage whose accepted receipt was not reopened).

The same transitions are available over REST for apps and tests:

| Route | Meaning |
| --- | --- |
| `GET /api/v1/todos/{id}/pipeline` | the document, 404 when none |
| `POST /api/v1/todos/{id}/pipeline` | create it (the default Bug Fix template from the task screen uses this) |
| `POST /api/v1/todos/{id}/pipeline/receipt` | one stage receipt; answers the decision |
| `POST /api/v1/todos/{id}/pipeline/hot-swap` | switch the current stage's role in place |
| `POST /api/v1/todos/{id}/pipeline/cancel` | stop it |

Every write is compare-and-set on the row's revision, so a receipt based on a stale view is refused (`pipeline_conflict`)
and retried once. The document survives a Manager restart because the row is the state. Pipeline summaries include a `revision` field
additive to the Task wire contract (N-1 compatible: older managers omit it and clients fall back to `updated_at` and
field comparison); `effective_state` also includes the additive `blocked` value.

### Read-only parallel verification group (optional)

A `review` or `verify` stage may widen into a read-only fan-out: set `parallel_roles` to two to four unique
`@role` handles from the same `/model-roles` catalog. This is an opt-in primitive for high-risk changes; every other
stage, and every stage without `parallel_roles`, stays on the single-role path described above. Validation refuses
fewer or more than two to four roles, duplicates, unknown roles, a non-review/verify kind, a worktree, and a
parallel stage without an earlier commit-producing stage. Each seat is forced `readonly=true` and `worktree=false`,
even when its catalog role is writable, and the stage's contract requires the commit and verdict.

The stage persists one strongly typed `verify_seats` entry per seat:

| Field | Meaning |
| --- | --- |
| `role` | The seat's `@role` slug. |
| `state` | Closed set: `pending`, `running`, `passed`, `changes` or `failed`. |
| `session_id`, `machine_id` | The independent read-only session and computer the seat runs on. |
| `head` | The exact upstream commit SHA the stage locked when it entered; every seat must name this same full SHA. |
| `summary`, `findings` | The seat's conclusion and its blocking findings/evidence. |
| `started_at` | When the read-only session started, anchoring the bounded timeout across restarts. |

When the pipeline advances to the stage it locks the commit the preceding commit-producing stage accepted
(`last_produced_head`) on every seat, releases the previous stage's Agent, and starts one independent session per
seat concurrently through the unified `/model-roles` resolution: each seat uses its role's real launcher, runtime,
channel, model and effort, is forced into `capability=readonly` with `enforce_readonly=true` (wire `permission_mode=plan`
for older-node compatibility; on Claude the node launches in `default` (ask) mode under its fail-closed default-deny
`PreToolUse` `readonlyguard` while keeping `PermissionRequest` / hub capability rules as a second gate, and Codex keeps
its read-only sandbox). Local read-only Codex threads on macOS and Linux receive a scoped `persona_reports` MCP
channel with a session-lifetime reusable grant token, for both direct terminal starts (process-scoped: the token
reaches only the launched Codex process and its reporting helper, never argv or the shared daemon environment) and
prepared shared-daemon threads (thread-scoped: the token rides in that thread's `thread/start` config, not the TUI
or daemon process environment), so stage reports reach the supervisor without writing the sandboxed report outbox.
For a direct terminal start, `codex-start` injects `PERSONA_HOME` and the token into the launched Codex process
environment, `mcp_servers.persona_reports.env_vars` inherits those two variables into the helper only, and
`shell_environment_policy.set` clears the token for model shell commands. A prepared shared-daemon thread cannot
inherit the pane's process environment, so its `thread/start` config carries `PERSONA_HOME`, the token and the
reporting tool-set variables literally in `mcp_servers.persona_reports.env`. Both routes enable the same eight-tool
allowlist and use `mcp_servers.persona_reports.enabled_tools`; the Hub and helper filter the catalog to that
allowlist, skip generic scene folding/deferred loading, and keep session authentication, so the helper always sees
the whole permitted reporting catalog (including `todo_repositories_get`) rather than a folded subset. Prepared
threads are accepted only after `mcpServerStatus/list` verifies `persona_reports` is loaded, connected, has no
tool-discovery error, exposes the session-independent tools (`report_to_supervisor`, `todo_decisions`,
`todo_repositories_get`) and no unauthorized tool; before the grant is bound to a session, a production Hub omits
session-scoped `expand_event` (and possibly scope-gated A2A tools), which readiness accepts while execution still
enforces the eight-tool allowlist and grant session authentication. The node restricts the grant to the verified
local `personad mcp` helper (same user, exact `mcp` argument, and an OS file image matching either the issuance
binary image or the current node binary; a different file at the same path is rejected, while a deleted old issued
image path stays valid for its already-running helper) and the live session pane. Waiting-row promotion atomically
moves the pane binding, state and grant from the placeholder ID to the normalized public thread ID (including a
non-default Codex home), and a pane identified as a different Codex session revokes the old grant immediately;
only an unidentified startup window without an identified conflict is allowed. A stop or close revokes only after
exit/close is confirmed; a refused guard or terminal failure does not revoke early. Transport resume keeps the same
Node and grants, a same-process logical reconnect carries the shared registry across the new Node generation and
re-verifies live presence per terminal host (an unobserved host keeps its grants pending instead of revoking them),
and only Node process restart/exit ends all grants (old-process tokens are stale; after a restart a new-version
helper matching the current binary reaches the stale-grant response while an old-version helper that matches neither
image is refused at the peer boundary). Prepared first-message failure also revokes. Explicit `--remote`
app-servers keep no local channel, and an active `PERSONA_LAUNCH_EXEC_HOOK` disables local reporting and refuses
token-bearing launches. A task start with explicit
effort uses `codex_effort_fallback: notify`: if the shared daemon cannot prepare the effort, the node returns
`codex_effort_terminal` instead of silently switching to the terminal; after the hub records the fallback notice it
retries with `announced` and terminal fallback proceeds (`bypassPermissions` announces up front without a notice).
Each
seat receives the English single-source seat prompt naming its own `@role` and the exact commit SHA. Each seat is
persisted and linked to the to-do as soon as its own start returns, so an early report is supervised while sibling
starts are in flight. Before
the previous stage's Agent is released, its session is recorded in `stage_sessions`, so rework or a later stage can
hand off from it. The task's compact summary (`role_pipeline.stages[].verify_seats`) projects each seat's role and
live state for the rails.

Each seat reports through `report_to_supervisor` (routed to the seat by its session) or the REST receipt route
(optionally naming `seat_role`, or claiming the next outstanding seat when omitted). A receipt is accepted only for
an outstanding seat, with a verdict of `pass` or `changes` and the exact locked commit SHA; it is also checked
against the stage's `artifact` and `summary` contract fields, and the accepted attempt keeps `artifact_ref` and the
summary (so `last_artifact` projects it). A different or short SHA, a missing required artifact or summary evidence,
an invalid verdict, a duplicate report or a receipt from outside the group's sessions is refused. Receipts are applied
under compare-and-set retries, so concurrent seats never lose an update.

The group reduces deterministically:

- Every seat passed the same locked commit: the stage passes, advances (or moves the pipeline to `pending_review`
  when final), and every read-only seat session is released.
- Any seat requested `changes`: the group waits until every seat is terminal (or a seat times out after its bounded
  deadline or fails to start, which degrades that seat to `failed` instead of waiting forever). All non-passing
  seats' findings and evidence are merged into one deduplicated rework packet prefixed with `[@role]` (identical
  findings from several seats keep each role's prefix), sent back once to the upstream producing stage as a single
  rework round under `max_rework_rounds`, and all seat sessions are released. One round never creates one rework per
  seat, so heterogeneous reviewers cannot ping-pong the writer.
- No seat requested `changes` but a seat failed or timed out: the stage does not pass; the pipeline moves to
  `needs_user` with the bounded reason, and the seat sessions are released.

On a later rework round, entering the stage resets its seats to `pending` and locks the new upstream commit on every
seat. The persisted document is the state across Manager restarts: a seat that already has a session is not started
again, startup re-arms the remaining bounded timeout for persisted `pending`/`running` seats (expiring overdue seats
immediately), and a timeout degrades the seat to `failed`. When the `collaboration_roles` Labs switch is off, startup
recovery, list hydration and seat timer arming/expiry all return before reading or rewriting persisted pipelines, so no
timer, session release or Agent dispatch runs while the feature is switched off. Cancelling the pipeline or otherwise
leaving the runnable state refuses in-flight seat starts, releases their already-started sessions, and never writes
them into the terminal document. The stage composer offers the group only on `review`/`verify` stages as an optional
addition (default single role); changing the primary role keeps a unique legal seat list of two to four roles. The
full rail, compact rail and direction strip show compact seat state pills only when a stage carries several `verify_seats`, and disable
hot-swap while the current stage is a parallel group. Everything stays behind the `collaboration_roles` Labs switch.

### Worker replacement

An approved task keeps its selected permission mode and workspace when a writable stage takes over or resumes.
The manager checks the target again before dispatch. A changed target requires a new decision. Review and
verification remain read-only. Rework follows the latest producer on the same machine and checkout. A historical
stage cannot redirect a replacement to an older worktree. The conversation's full access alone does not grant
a stage full access.

### In-task role hot-swap

`hot-swap` changes the current stage's role (and optionally its runtime, model or launcher) without opening a session:
the workspace, the worktree and the permission ceiling stay. The server refuses to hot-swap a parallel verification
stage, and the rails disable the control while that stage is current. The agent already working the task receives a compact
handoff with the previous stage's last accepted conclusion and any open rework findings; `handoff_sent` records whether
the node confirmed the send. Side sessions keep working as before.

## Workspace checkpoint rewind (Labs `workspace_checkpoint_rewind`)

A finished turn's working tree is already captured in a hidden commit under
`refs/persona/checkpoints/<session>/<turn>` (`server/internal/node/checkpoint.go`). With this switch on, the message
Rewind menu loads the session's checkpoints (`GET /api/v1/sessions/{mid}/{sid}/checkpoints`) and offers **Code and
conversation (checkpoint)** beside **Conversation only**. Choosing it sends `checkpoint_turn` with
`restore: "code_and_conversation"`.

Opening a chat does not read them (#36533). The web asks once a message menu that can rewind opens, or when the optional
**Fork from checkpoint** shortcut shows on the message bar, and the open menu updates when they arrive. It reads once per
chat and again only after a new prompt; a failed read waits for the next prompt (`web/src/lib/rewind-checkpoints.ts`).

The node types its refusals (`server/internal/node/checkpointrewind`). A folder outside Git (`not_git`), and one that is
not there or that the node does not know for the session (`no_folder`), mean the session has no checkpoint: the list is
empty and a checkpoint rewind is 409 `checkpoint_not_found`. A Git command that could not read the checkpoints is 409
`checkpoints_unreadable`, with the reason as its message (#36558). The menu then keeps the plain code choice and says
**Couldn't read checkpoints** under it, and a rewind that met it says nothing was changed. An older node's untyped
failure is still a 502.

The hub makes the order safe:

1. The target turn is proved to exist on the node before anything moves.
2. The conversation is rewound first (the existing node `session.rewind`).
3. Only after that succeeds is the working tree restored from the checkpoint.

A conversation rewind that fails or is blocked leaves every file untouched. A restore writes a safety snapshot first,
`refs/persona/checkpoints/<session>/pre-restore-<unixnano>`, so the restore itself is reversible, then puts back the
files that differ and removes the untracked files created after the turn. It uses a private index throughout: HEAD,
branches, the real index, commit history and unrelated repositories are never modified. The answer carries the restored
files, their counts and the backup ref; the rewound prompt goes back into the composer.

### Checkpoint worktree forks

The same hidden checkpoint is also a generic fork primitive rather than a fixed Best-of-N flow. On the node,
`ForkToWorktree` proves the turn's `refs/persona/checkpoints/<session>/<turn>` commit exists, creates an isolated managed
worktree under the repository's worktrees directory (`forks/fork-<token>`) on its own branch, and materializes the
checkpoint snapshot through a private `GIT_INDEX_FILE`; the source worktree, HEAD, index and branches are never
touched. Fork directories are keyed by the repository's main worktree root and that common-root identity is
persisted as `root`, so a source session running in a linked worktree and a later discard resolve the same managed
directory. `DiscardWorktree` accepts only a path proved to be a Persona-managed fork worktree, removes it with
`git worktree remove` and deletes its temporary branch; it is idempotent and refuses the main worktree, unmanaged
directories and mismatched branches.

The manager component `server/internal/assistant/checkpointfork` records each candidate in `checkpoint_forks` with its
source session and turn, candidate session, worktree path, branch, optional parent to-do and closed state (`active`,
`adopted`, `discarded`), so candidates survive restarts. Each resolution atomically claims the candidate row before
any side effect, so concurrent adopt and discard requests cannot stop or remove an adopted candidate's work. All
routes require the `workspace_checkpoint_rewind` switch and a full-access device. A fork is the owner's own: a source
session in a private-chat visitor's tree, or one whose tree cannot be told yet, is refused before anything is asked of
its node (409 `visitor_session`, assistant.md "Guest conversations"):

| Route | Meaning |
| --- | --- |
| `POST /api/v1/sessions/{mid}/{sid}/checkpoints/fork` | Fork a turn (default: the latest checkpoint) into a managed worktree and start a candidate session. Optional `role` resolves through the unified `/model-roles` catalog when `collaboration_roles` is on, so its launcher, runtime, channel, model, effort and read-only boundary apply; optional `prompt`, `branch`, `title`, `parent_todo_id` and `idempotency_key` are accepted. The candidate receives a compact handoff naming the source, turn, checkpoint hash, worktree and branch. |
| `POST /api/v1/sessions/{mid}/{sid}/checkpoints/fork/resolve` | `action: "adopt"` marks the candidate adopted and links its parent task when present; `discard_siblings: true` stops and cleans the other active candidates of the same source checkpoint. `action: "discard"` stops the candidate and removes its managed worktree and branch. |
| `GET /api/v1/sessions/{mid}/{sid}/checkpoints/fork` | The candidate record when the session is a fork candidate. |

The SuperAgent tool `workspace_fork` exposes the same generic primitive (`fork`, `adopt`, `discard`) to Main and
Direction conversations. Its description and schema are injected only while `workspace_checkpoint_rewind` is on; with
the switch off the tool is absent and default prompt bytes are unchanged. The web client adds **Fork from checkpoint**
to the checkpoint action menu through the registered `core/message.rewind-fork` placement (hidden by default and
ordered with the rewind entries, so hiding every rewind placement hides the submenu), with an optional role selector
read from the enabled `/model-roles` catalog and an optional first instruction, and shows a minimal adopt / discard
bar at the top of a candidate session whose discard asks for confirmation. When the switch is off none of these
requests are made and the menu and bundle stay unchanged.

When the switch is off, no checkpoint read is made, the menu shows its existing two choices, and the first screen
bundle is unchanged: both the checkpoint loader and the role pipeline UI are loaded on demand.

## Rollout

Both switches are per-assistant, saved with the usual compare-and-set (`expected_collaboration_roles`,
`expected_workspace_checkpoint_rewind`). Turning one off hides its UI and stops its new work; stored pipelines and
checkpoint refs stay. The collaboration routes refuse with `collaboration_roles_off` while their switch is off.
