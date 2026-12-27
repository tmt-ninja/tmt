# Orchestration (v1)

Core owns one resolver for plans and personal focus. Plan/focus writes share an
effect preview and explicit consent. Receiving uses existing Digest admission,
claims and transport; sending rules and talk limits use existing request
admission. Canonical jobs use the same request acceptance and current policy.
No timer is installed automatically and no resident process is added. Existing readiness, approval,
person and delivery owners retain authority.

## Commands and API

```text
tmt orch [--range 1d|7d|30d] [--at TIME] [--plan NAME_OR_UUID] [--member TEXT] [--json]
tmt orch plan ls [--json]
tmt orch plan show NAME_OR_UUID [--json]
tmt orch plan add --file PLAN_JSON [--yes] [--json]
tmt orch plan set NAME_OR_UUID --file PLAN_JSON [--yes] [--json]
tmt orch plan rm NAME_OR_UUID [--yes] [--json]
tmt orch focus MEMBER DURATION|off [--yes] [--json]
tmt orch preview --file PLAN_JSON [--range 1d|7d|30d] [--at TIME] [--member TEXT] [--json]
tmt orch why SUBJECT [--before EVENT_ID] [--limit 1..100] [--json]
tmt orch leads [--json]
tmt orch leads set [NAME...] [--yes] [--json]
tmt orch route allow FROM TO [--until DURATION] [--yes] [--json]
tmt orch talks [--member TEXT] [--limit 1..256] [--after CURSOR] [--json]
tmt orch talks resume MEMBER OTHER [--yes] [--json]
tmt orch routes [--member TEXT] [--limit 1..256] [--after CURSOR] [--json]
```

The default range is one local day containing the selected instant. `TIME` is
an offset-bearing RFC3339 timestamp or local `YYYY-MM-DD HH:MM`; an omitted
instant uses one captured current time. Local ambiguous/nonexistent selections
are rejected: choose an explicit offset. `--member` matches a name prefix or
substring on canonical names, case-insensitively (prefix matches first). Plan names resolve exactly and uniquely; UUIDs are
authoritative. Reads use active canonical identity UUIDs, including offline seats.

The local API adds `orchestration.read` in the existing version-1 envelope:

```json
{
  "version": 1,
  "operation": "orchestration.read",
  "input": { "view": "overview", "rangeDays": 7, "atMs": 1793109600000, "memberQuery": "night" }
}
```

Input is a strict tagged object; unknown and duplicate fields fail admission:

| View       | Fields                                                                           |
| ---------- | -------------------------------------------------------------------------------- |
| `overview` | Optional `rangeDays` (1, 7 or 30), `atMs`, `plan`, `memberQuery`                 |
| `plans`    | Optional exact `plan` selector                                                   |
| `preview`  | Required `candidate` plan; optional overview fields                              |
| `why`      | Required `subject`; optional `before` positive event ID and `limit` (default 50) |

`subject` is `{"kind":"request"|"identity"|"job","id":"..."}`. The CLI
accepts `req_<uuid>`, a canonical identity UUID, or `job:<id>`. A journal cursor
is a committed event ID, never a timestamp or a delivery acknowledgment.

Overview returns `schemaVersion:1`, `configurationRevision`, `receivingRevision`, `observedAtMs`,
`atMs`, `timeZone`, `range:{startMs,endMs}`, current `plans`, `members`, and
`timeline`. Each member includes its canonical `identityId`, current `name`,
`effective` fields, `activePlans` and `nextChangeAtMs` (nullable). Each effective
field is `{value,source}`; a source has `kind` (`base`, `plan`, `member`, `focus`),
nullable `planId`/`identityId`, revision, nullable `slot` bounds, and `defaulted`.
Evaluation uses the current configuration at the requested instant; it does not
reconstruct past plan definitions. Historical explanations come from the journal.
Timeline intervals identify the actual active plans and boundaries rather than
fixed-duration sampling. A member's `jobs` is always `null` here, never an invented
count of existing Ops jobs; the [jobs read projection](#jobs-read-projection) lists jobs.

Receiving also reports `available`. Before the first configured Digest publication,
it is false, `value` is null, and `proposedValue` explains the resolver's proposed
receiving value. Plans and focus still save; they take effect with the first
publication. `orch focus` and `orch plan add|set` then start one detached
`tmt digest tick`, or say that Digest is not installed. A published member input identifies that
identity and publication revision in its Base source; the global master switch
uses the publication revision without a member identity.

API version 1 adds `digest.receiving.sync` with strict fields `expectedRevision`,
`enabled`, `defaultReceiving` and `members`. Receiving is `{mode:"direct"}`,
`{mode:"auto"}` or `{mode:"batch",intervalMs:N}` with positive safe integer
milliseconds. `members` contains at most 256 unique `{identityId,receiving}`
overrides. Absent identities inherit the published default, including identities
created later. CAS starts at revision zero; the first publication is revision
one, and an identical publication at the current revision stores nothing.
The result contains `revision` and a current overview `projection`, whose
`receivingRevision` identifies its observed input. Core stores this typed input;
Digest alone reads its TOML and the tick consumes Core's resolved receiving.

Plans view returns the same plan documents. Preview replaces/adds the candidate
UUID in an in-memory snapshot and returns `before`, `after` and per-member
changed fields. It uses the same resolver, stores nothing and appends no journal
entry. A candidate's name/priority collision is an error, not an automatic reorder.
Why returns `items`, `nextBefore` and `coverage`; no retained evidence produces an
empty page, explicitly described as no recorded decision. CLI JSON and API share
one encoder. There is no additional transport wrapper or caller attribution.

Limits: 128 plans, 256 selected identities, 4,096 timeline transitions, 32 KiB
candidate UTF-8, 100 journal entries/page, and 30-day query ranges. Inputs and
Unix millisecond values must be safe integers; overflow/ambiguity is rejected,
never silently truncated. Human output uses the shared CLI style. Invalid CLI input
is `ORCH_INPUT_INVALID`; invalid API envelopes/query documents are `API_INPUT_INVALID`. A refused
plan file also [names its field or position](#plan-file-errors). Missing
or ambiguous plans are `ORCH_PLAN_NOT_FOUND`/`ORCH_PLAN_AMBIGUOUS`, invalid/unavailable
zones are `ORCH_TIME_ZONE`, and exceeded expansion bounds are `ORCH_LIMIT`.
CLI not-found exits 3; other failures exit 1. The local API retains version-1
fault exit 1. Storage keeps its established typed
access/refusal contract.

A fresh store shows **Base only**, configuration revision 0, and no recorded decisions.
No settings row is created until an explicit configuration write. No missing plan
or job is fabricated. [Job execution](#job-execution) owns job dispatch, and the
[unified clock](#unified-clock) runs a missed job once.
`orchestration.read` is additive: the API envelope stays version 1.
`--plan` filters the displayed timeline; effective member policies still include
all competing plans, and `plans` retains their source definitions.

## Configuration writes

`plan add` consumes the same bounded full plan document as preview, with
`revision: 1`. Its CLI file may omit `id`, `revision` or both: Core generates the ID
and starts at revision 1, and the preview and the write it approves share that ID.
A separate later run generates another one. The API `plan.add` candidate stays
complete. `plan set` replaces the selected plan, requires its current revision
and keeps its UUID, so its file needs both; a refusal names the command that prints
them. `rm` selects that exact plan. Name/priority collisions refuse,
never reorder. Focus takes one canonical active identity (offline allowed), a
positive `ms`/`s`/`m`/`h`/`d` duration of at most 30 days in whole milliseconds, or
`off`. A duration needs its unit here, in `route allow --until` and in
`talk --max-wait`; a bare number is refused. The member itself, a lead of a squad that
has the member, every agent with a lead's rights (`tmt orch leads`, so that a PM can
work across squads) and the user may change its focus, the same rule as for `tmt digest`
and `tmt ops squad digest`; others get `ORCH_NOT_PERMITTED` and nothing is saved. The
normalized focus intent has
explicit start/end instants; approval does not silently extend the captured end.

### Plan file errors

`plan add`, `plan set` and `orch preview` say what they refused in a plan file:

```json
{
  "error": {
    "code": "ORCH_INPUT_INVALID",
    "message": "Invalid plan: schedule is missing.",
    "reason": "missing",
    "field": "schedule",
    "changed": false
  }
}
```

`field` is a path such as `targets[0].id`, or `--file` when the file itself cannot
be read. `position` is a one-based `{line,column}` in the text, with columns counted
in characters. An empty file or invalid JSON has only a position; a duplicate JSON
name has both. `changed` is always false. Human output prints the same message.

| `reason`       | Meaning                                                               |
| -------------- | --------------------------------------------------------------------- |
| `unreadable`   | The file is absent, a symbolic link or not a regular file             |
| `empty`        | The file has no JSON                                                  |
| `invalid-json` | The text is not exactly one JSON document                             |
| `unknown`      | The object has no such field                                          |
| `missing`      | A required field is absent                                            |
| `wrong-type`   | The value has another JSON type or does not fit the number type       |
| `invalid`      | The value breaks a rule, including schedule rules                     |
| `duplicate`    | A repeated JSON name or member, or a value another plan already holds |

An ID, name or priority another plan holds keeps `ORCH_CONFLICT` (exit 5) on a write
and adds `field` and `duplicate`. A conflict without `field` means the configuration
changed: preview again. An oversized file is `ORCH_LIMIT`. The local API keeps its
code and message alone.

### Consent

Each command prints an effect preview before saving. Interactive use requires
an explicit affirmative answer. Noninteractive/JSON without `--yes` returns a
preview with `requiresConsent:true` and saves nothing. With `--yes`, JSON emits
one result containing the preview and the committed configuration revision.
Running work is never interrupted and no agent is stopped.

`orchestration.write` is additive in API version 1. Input is strict at every
nested object; unknown/duplicate fields, unsafe integers, invalid schedules,
sub-millisecond durations and oversized candidates fail admission.

```json
{
  "version": 1,
  "operation": "orchestration.write",
  "input": {
    "phase": "preview",
    "mutation": {
      "kind": "focus.set",
      "identityId": "10000000-0000-4000-8000-000000000001",
      "startMs": 1793109600000,
      "endMs": 1793116800000
    }
  }
}
```

Mutation tags are `plan.add` (`candidate`), `plan.set` (`plan`, `candidate`),
`plan.rm` (`plan`), `focus.set` (`identityId`, `startMs`, `endMs`) and
`focus.clear` (`identityId`). Preview normalizes selectors to UUIDs and returns
`schemaVersion:1`, `configurationRevision`, `previewAtMs`, `timeZone`, `mutation`,
`before`, `after`, `changes`, nullable `validUntilMs`, `requiresConsent:true` and
`previewDigest`. Apply input copies the normalized mutation and requires
`phase:"apply"`, `expectedConfigurationRevision`, `previewAtMs`, `previewDigest`
and `consent:true`. The digest fences this preview; it authenticates no caller.
The envelope takes no `originator`. It may name `identity`, which only job
mutations read (see [Who may change a job](#who-may-change-a-job)).

Client forms use these existing mutations and add none: "+ plan" is `plan.add`;
editing one member field of a plan reads the plan, changes that field and sends
the whole candidate through `plan.set` with the read revision (a stale revision
is `ORCH_CONFLICT`); "+ Job" is `job.add` (see [Jobs](#jobs-read-projection)); and
"Focus now … until" is `focus.set` with `startMs` now. Each goes through the same
preview, consent and caller rule as above, so plan validation keeps one owner.

The writer acquires one IMMEDIATE transaction, reads the current snapshot and
revalidates the preview. Configuration, selected UUID, roster/name, zone or
relevant time-boundary changes refuse with `ORCH_CONFLICT` (CLI exit 5) and require
a new preview. Missing identities are `ORCH_MEMBER_NOT_FOUND` (CLI exit 3).
Successful actual changes increment configuration revision once plus the affected
row revision; exact no-ops increment neither. Declined/failed previews and rolled
back writes change no configuration or journal rows. A commit/close error may be
uncertain: inspect the current revision before retrying, never replay silently.
Apply returns `schemaVersion:1`, `changed`, `configurationRevision`,
`requiresConsent:false` and the frozen `preview`. CLI and API use one encoder.

## Plans and resolution

Plans contain `id` (UUID), `name`, positive `revision`, unique integer `priority`,
`enabled`, `targets`, `schedule`, `fields`, and optional `members` overrides.
Higher priority wins. Targets are `{"kind":"all"}`, `{"kind":"identity", "id":UUID}`
or `{"kind":"pattern","pattern":TEXT}`. Patterns support `*` and `?`, evaluated
against **current names** at evaluation time. They grant no identity or transport
authority; historical queries do not reconstruct historical names.

Policy fields are optional: `state` (`awake`, `low`, `focus`, `sleep`), `receiving`
(`{"mode":"direct"|"auto"|"urgent"|"hold"}` or
`{"mode":"batch","intervalMs":N}`), `sending` (`anyone`, `leads`, `paused`),
`routine` (`run`, `hold`), and `talkLimit` (positive hourly count or explicit
`null` for unlimited). Omission inherits; null is accepted only for unlimited.
Plan/member batch intervals are positive whole minutes, at most 24 hours.
Base retains existing Digest interval precision; it is not rounded to this plan-field bound.

`effective(snapshot, identityId, atMs, calendar)` is the sole rules owner. Base is
always present: Awake, configured Digest receiving (direct when absent), anyone
sending, routine run, unlimited. Digest publishes its typed configuration through
the public Core boundary; Core never reads the extension's TOML or guesses a
mode from an expiring hold deadline. Base receiving retains its published revision
in provenance. Plans, member overrides and focus override Base only here.
Apply enabled matching active plans in ascending priority. Each plan expands its
state defaults, then explicit fields, then that plan's member-specific fields;
a member state likewise expands before its explicit fields. A higher plan affects
only fields it supplies. No automatic audience-specificity or creation-time rank.

| State | Receiving default | Routine default | Sending   |
| ----- | ----------------- | --------------- | --------- |
| Awake | direct            | run             | inherited |
| Low   | batch 30m         | run             | inherited |
| Focus | urgent only       | hold            | inherited |
| Sleep | hold all          | hold            | inherited |

Thus a higher Awake state restores normal receiving/routine over a lower hold.
An active personal focus applies Focus/urgent-only/hold above every plan, without
changing sending. Focus does not exempt leads. Slots and focus are half-open;
expiry is evaluated without deleting rows. Sources preserve which explicit field
or state default won. Policy computation observes no host, provider or screen.

Digest's global-off master switch is above scheduled receiving; its false value
forces direct receiving while leaving state, sending and routine unchanged.
The existing `user` sender/recipient immunity remains an admission rule. Focus
has no lead/setter/owner-name exemption. Sleep holds urgent automatic agent
traffic too; urgency is preserved on the canonical request, never rewritten to
fake an ordinary hold.

## Receiving

Receiving admission asks the resolver at the transaction's captured instant; a
plan change does not wait for a cached tick decision. Ordinary direct, auto and
interval modes reuse Digest's current opportunities, caps and claims. Focus
withholds non-urgent automatic traffic at idle and provider turn-boundary
opportunities; Sleep withholds urgent traffic too. No cap or `whenBusy` flag
bypasses these restrictions, readiness, approval, membership or launch evidence.
The existing same-user person/passthrough authority remains separate.
Holding still requires the existing finite Digest window: if Digest is removed
and its tick stops, a stale settings publication creates no continuing hold.

### Incoming summaries and wake spacing

The transaction that actually holds Incoming under effective Urgent/Hold
creates or coalesces one pending class marker for the canonical identity UUID.
It stays pending while current receiving blocks those classes; release does not
reconstruct historical policy. Base Auto never creates a marker, and holds from
before the upgrade keep the ordinary Digest lifecycle. The marker keeps no range
history or second copy of held membership. Current policy and held items determine the
released classes; Sleep changing to Focus releases urgent Incoming separately
while ordinary Incoming remains held. Other simultaneous class releases coalesce.
An overlapping effective restriction still prevents an inadmissible wake.

The existing finite Digest tick calls additive API-1 `digest.wake.step` with
strict `{budgetMs,limit}` input: 1..60,000 whole milliseconds and 1..256
candidates. At most one attempt is admitted per step. Due identities are scanned
in canonical UUID order; offline, busy or approval-blocked members remain pending
without consuming a transport admission or blocking later ready recipients.
A singleton durable clock separates admitted attempts by at least 1,000 ms,
including across restart and wall-clock rollback. Budget exhaustion leaves work
pending. Per-identity flushes and provider hooks retain their pinned recipient;
they may defer but never deliver another identity's wake.

Only the claim freezes the exact cutoff, eligible Incoming membership and counts
in the existing checklist, tagged `incoming_summary`. N counts all eligible
Incoming still held for that released class; K is its stored urgent subset.
Canonical open-Inbox/first-final eligibility excludes expired, withdrawn,
answered and otherwise non-answerable requests. Results/timeouts keep their
ordinary Digest lifecycle. Later arrivals cannot join a claimed summary.
If no eligible Incoming remains, no notification is sent.

The existing Digest transport sends exactly
`you have N messages, K urgent: tmt inbox`. This projection carries no bodies,
member request IDs or receipts, reserves no captured input, and never enters
request-ID prompt confirmation or reoffer. Notification does not pull,
acknowledge, answer or complete its requests. Delivered or uncertain is terminal;
the claimed opportunity closes with settlement and sealed membership grants no
replay. Only other unsealed eligible work keeps the marker pending.
Only a proven-unsent preflight permits a later opportunity. Possible transport
is uncertainty, not automatic retry permission.

The step returns `schemaVersion:1`, a typed delivery outcome or
`nothing_due`/`unavailable`, nullable `identityId`,
`projection:"incoming_summary"`, frozen `incomingCount`/`urgentCount` when
claimed, and nullable `nextAtMs`. It uses the existing claim/transport/settlement
owner, also reached by `digest.checklist.flush`; there is no separate wake
delivery path. Digest selects the step from its existing once-per-run capability
read. Explicit absence retains an older Core's existing tick behavior; an
advertised-operation error never falls back after a possible effect.

Real wake admissions and outcomes use the existing transaction-local journal and
frozen claim provenance. Reads, config saves, marker scans, blocked/no-op
observations and rollback append no decisions. The step adds no
command, daemon or timer of its own. The [unified clock](#unified-clock) owns timed work.

## Sending and talk limits

Sending rules and talk limits apply only to a new request between two agents:
the originator and the recipient are both identities and neither is the `user`
person. Anonymous senders, a person's passthrough text, reply/answer finals,
result notices and Digest checklists are never refused, counted or held. Request
admission decides at its transaction's captured instant, inside that same
transaction, with the same resolver; there is no other entry point, counter or clock.

Leads are an explicit list of canonical identity UUIDs in the orchestration
configuration, replaced by `orchestration.write` mutation `leads.set`
(`identityIds`, at most 256, unique; optional `actorId`) or
`tmt orch leads set NAME...`. Only the user or a current lead may set it, as for
`route.allow` below, so an agent cannot make itself a lead. Ops changes a squad's lead
through this mutation, together with its own record or not at all. Squad
metadata never decides who is on this list. `tmt orch leads` prints the current leads and the squads that
name them (`{schemaVersion, configurationRevision, leads:[{identityId, name, squads}]}`).
`leads set` names on stderr each squad lead that the new list leaves out, before it saves;
without consent it saves nothing and exits 1. A retired identity stays stored and
is dropped from the effective list at read time.

The sender's effective `sending` decides the route: `anyone` allows every
recipient, `leads` only current leads, `paused` no agent. A restricted route is
refused before anything is stored: `ORCH_ROUTE_RESTRICTED` (CLI exit 5), no
request, no paste. The refusal is journaled (subject = sender, action `block`,
outcome `failed`, reason `route_restricted`, source = the sending field) in its
own transaction after the preparation rolls back; a `route_restricted` entry was
refused before sending and never attempted, so clients show it as blocked from
the reason, not the outcome. One ordered pair journals at most one refusal per
configuration revision every 10 minutes; later refusals in that window append
nothing. `--urgent` does not bypass it. A request that passes only through a
live route grant is journaled with the stored request (subject = request, action
`send`, outcome `allowed`, reason `route_grant`, source = the sending field).
`route.allow` (`fromId`, `toId`, `untilMs`, optional `actorId`) or
`tmt orch route allow FROM TO [--until DURATION]` lets that ordered pair pass its
rule until `untilMs`, at most 24 hours ahead; a later allow replaces it. The CLI
default ends with the sender's current slot (its next policy change), capped at
24 hours.

The pair limit is the smaller effective `talkLimit` of the two members; `null`
is unlimited, the default. The count is the new requests between them, both
directions, prepared in the last 60 minutes or since the pair's last resume,
whichever is later; requests from a current lead and held requests are not
counted, and a lead's own requests are never held. At the limit the request is
stored and held, never dropped: no wake and no Digest item. Talk returns
`status:"held"`, `waitingFor:"person"`; its `messageState` reason is
`held_at_talk_limit` ([request/response](request-response-v1.md)). The hold
is journaled (action `delay`, outcome `held`, reason `talk_limit`).
A held attempt's expiry becomes the earlier of the hold instant plus 7 days and
its prompt-retention horizon; it is never extended past the retained text.
`talks.resume` or `tmt orch talks resume A B` releases every live held request
of the pair through normal delivery, gives each a fresh normal expiry from the
release instant, and restarts the pair's window at that instant. A held request
left unresumed past its expiry expires unsent (never sent, never retried) with
one journal entry (action `delay`, outcome `failed`, reason `talk_hold_expired`);
`talks` shows it as `expired_unsent`, its `messageState` reason is
`talk_hold_expired`, and resume skips it.
`--urgent` does not bypass the limit.

`leads.set`, `route.allow` and `talks.resume` use the same preview, consent and CAS
as other writes. `talks.resume` (`aId`, `bId`, optional `actorId`) changes requests, not
the configuration: its preview lists the pair's `held` entries and the number of
`releases`, and its digest fences their IDs and the configuration revision. Apply
returns the `released` request IDs; a changed held set is `ORCH_CONFLICT` (exit 5).
A caller attributed as a verified agent (the CLI's `--identity` or verified pane
caller) that is not a current lead is refused with `ORCH_NOT_PERMITTED` (exit 1);
the user may always: a terminal with no agent caller, or, for the CLI and Ops, a caller
bound to the recorded user's own identity, which then sends no `actorId`. This is local attribution,
not authentication.

`orchestration.read` adds `talks` and `routes` views, both with optional
`memberQuery` and a page cursor (`limit` 1..256, opaque `after`). `talks` lists
pairs with counted or held requests in the window: members with their effective
`talkLimit`, `count`, `limit`, `lastAtMs`, `windowStartMs`, `state` (`open` or
`held`), `heldCount` and up to 20 `held` entries (`requestId`, `from`/`fromName`,
`to`/`toName`, `createdAtMs`, `expiresAtMs`, `state` `held` or `expired_unsent`;
no bodies or receipts), plus `leads` (with `retired`; a retired lead's `name` is
null) and live `routeGrants`. `routes` returns, for each ordered pair among at
most 256 selected members (more is `ORCH_LIMIT`), the verdict `allowed`, `blocked`
or `needs_person` and its `source` (`base`, `plan`, `member` or `grant` with
`grantUntilMs`). `routes` also takes optional `atMs` (a valid instant; CLI
`--at`, RFC3339 or local `YYYY-MM-DD HH:MM`) and evaluates each pair's sending
rule and route grant at that instant, echoing `atMs` beside `observedAtMs`.
`needs_person` is reported only for the present: at any other instant a pair the
rule allows is `allowed`. Both return `nextAfter`, the cursor of the next page or null. An
older Core refuses an unknown view as `ORCH_INPUT_INVALID`; a client reads that as
"not available", so it degrades cleanly. CLI: `tmt orch talks`, `tmt orch routes`
(`--member`, `--limit`, `--after`; `routes` also `--at`).

## Jobs read projection

`orchestration.read` with `view:"jobs"` accepts optional canonical `squadRoomId`,
`ownerIdentityId` and exact `jobId`, a limit of 1–128, and an opaque `cursor`.
The storage query applies selectors before paging in stable job-number order.
A squad filter matches only the job's explicit room UUID and excludes null-room
rows. An unfiltered read includes those rows so the All view is complete. No
room is inferred from the owner's current memberships.

Each row contains `jobId`, stable non-reused `displayId` (`jN`), nullable legacy
`{roomId,cronId}`, and `target:{squadRoomId,identityId,identityName}`. A non-squad
job has a null room. An explicitly unowned job, or a job whose owner retired,
has null recipient/name and a no-owner disposition; reusing a name never adopts
its jobs. Clients render these as “no squad” and “no owner”. Optional `title`
and a UTF-8 `messagePreview` of at most 256 bytes are display metadata. The
bounded exact-job show read returns the original body; dispatch never uses a
preview as its message.

`revision` is the exact job-definition CAS revision used by pause/resume.
Manual pause attribution is separate from the effective routine-policy hold and
its source. Each row exposes its schedule, held slot when present, effective
reason and nullable `nextRunAtMs`. That instant is the next scheduled due time,
not a promise of transport. It is null for a manual pause, missing owner or a
schedule with no next slot. Readiness and future policy changes are not guessed.

`lastRun` is null when there is no recorded run evidence. Otherwise it identifies
the committed run/journal entry, canonical dispatch operation and request when
present, immutable acceptance, and the actual recorded delivery/result outcome
and reference separately. Acceptance never means completion. Missed/skipped
dispositions appear only when recorded. Page-level
`historyCoverage:"recorded_only"` disclaims stopped-clock and pre-migration
history; no client reconstructs those runs. `recentRuns` lists up to the 5 newest
recorded runs, newest first, each `{id, slotMs, recordedAtMs, acceptance}` with the
same meaning as in `lastRun`; its first entry is `lastRun`'s run, and it is empty
when `lastRun` is null.

`lastFailure` is null or the latest scheduled start of a message job that failed
before Core accepted the message: `{slotMs, recordedAtMs, code, message, current}`.
`message` says the cause in the words of the refusal, up to 256 characters. The
failure is never a run, so `lastRun` and `recentRuns` do not include it. The clock
records it after the failed call. It claims no slot and causes no retry: the job is
tried again at `nextRunAtMs`, or in the next minute when the slot is its `heldSlot` and
the hold has ended. A slot that has a run is never recorded as failed, and a later run
of the same slot removes its failure. `current` is true until any later run of the job
is accepted. `TICK_CALL_UNCONFIRMED` means that the clock could not tell whether the
message was accepted. In the clock's report, `recorded` in an entry of `jobs.failures`
says whether the job read has it. It is false when the clock lost its lease, found
another schema or stopped before the call, when the slot ran after all, and when the
write failed. A check job has no `lastFailure`: its failures are runs.

Job pause/resume uses `orchestration.write` preview/apply with the canonical job
UUID and this revision. Ops reads and actions use its existing background lanes;
paint/input never calls Core. Legacy room/c-id selectors are a compatibility
projection of these same definitions, not a second mutable store.

Job mutations are `job.add` with `candidate`, `job.set` with `jobId`, `revision`
and `candidate`, `job.pause` with `jobId`, `revision` and the display attribution
`by`, and `job.resume` / `job.rm` with `jobId` and `revision`. A candidate contains
`ownerIdentityId`, nullable `squadRoomId` and `title`, exact `message`, and `schedule`.
The candidate also accepts `priority` (`urgent`, `normal` or `low`, default
`normal`) and optional `lowMaxWaitMs` (integer milliseconds for low only).
Both fields are siblings of `schedule`. Job rows and definitions expose the
stored priority and omit an unset wait. Existing jobs read as normal.
`job.set` replaces the candidate, so editors retain labels they did not change.
The message retains the canonical 1 MiB text bound; JSON escaping fits the API's
existing input bound. Plan mutations keep their smaller document bound.
A null owner creates a paused definition; reassignment does not clear a manual
pause. `by` is attribution, not authentication or a permission grant.

Preview reads one configuration/job snapshot and allocates no durable ID. Apply
requires the existing consent, preview instant/digest and configuration revision,
plus the job revision. The writer rechecks the complete observed job (including
its held slot) and configuration in one transaction before publication. A race
returns `ORCH_CONFLICT`; no-op pause changes neither revision nor attribution.
Configuration mutations create no run outcomes. Removal never reuses a j-id.
`job.addSquad` uses the same candidate with a required room and optional `pausedBy`.
Its preview reports `proposedLegacy:{roomId,cronId}` without reserving a number;
that proposal is covered by the snapshot, digest and writer fence. Ops registers
the exact retirement-hook reference before applying this preview, so a refused
registration publishes no job. A concurrent allocation refuses the stale preview;
retirement consumers still compare the current owner before acting on a reference.

### Who may change a job

One Core rule covers every job mutation, from the CLI and the API. The caller
may act when it is the recorded user, the lead of the job's squad, or the job's
owner acting on its own job; an owner of a squad job must still be a member. A
job without a squad admits the recorded user or its owner, and without either the
recorded user. The rule applies to the job as it is and to the job the write
would leave, so an owner cannot reassign its job to another member: only the recorded
user or the lead of the job's squad can, and the refusal names them.
A new owner of a squad's job must be in that squad; otherwise the write is refused
with `ORCH_JOB_OWNER_OUTSIDE` and the command that adds it.

Sending a job now (`orch job send`, `squad cron send` and a manual
`orchestration.job.run`) is narrower in a squad: the recorded user or the lead.
A job without a squad admits the recorded user or its owner. Scheduled runs need
no caller. A squad is an active `squad-<name>` room; its lead carries the Ops
`squad.<name>.lead.marker`, or `role = lead` when no marker is set.

The caller is the identity named by `--identity` (envelope `identity`), else the
verified bound identity, else the recorded user when a person is calling. An
unverified caller, or a person with no recorded user, is refused with
`ORCH_SENDER_UNKNOWN`; a refused caller gets `ORCH_JOB_NOT_PERMITTED`, naming who
may act. Refusals write nothing. Newly refused are: unbound callers that are not
a person, members acting on another member's job, and an owner who left the
job's squad. This guards against mistakes by cooperating agents; it is not
authentication.

`orchestration.job.hold` is the upkeep of a job whose owner is gone, and takes no
caller: `jobId`, `revision`, `pausedBy` and optional `clearOwner`. In one
transaction it pauses the job of an owner who is off the job's squad, or with
`clearOwner` clears a retired owner and pauses. For an owner still present it
refuses with `ORCH_JOB_OWNER_PRESENT`. No command flag reaches it.

### Job execution

`orchestration.job.run` takes `jobId`, exact definition `revision`, and the
observed `slotMs`, each within the safe integer bounds. It loads the stored exact
message, owner and priority labels. Callers cannot substitute them.
Dispatch passes the labels to the replyable request. [Talk priority](request-response-v1.md#talk-priority)
owns bounds, defaults, admission and delivery. An omitted low wait resolves
when the message is prepared. Replay preserves the original deadline.
The envelope names an
originator identity or `originator:"anonymous"`; the scheduler uses anonymous.
A scheduled slot must be produced by the stored calendar within the preceding
five-minute observation window, or equal the job's recorded held slot. Other
slots return `ORCH_INPUT_INVALID`. An older slot is accepted only as a missed run: it is the
job's newest calendar time, and later than the job's creation or last change
([Return](#background-clock)). Held catch-ups submit that recorded slot,
so another scheduler recovers the same receipt after the hold is cleared.
An explicit manual call supplies a frozen `manualOperationId` and `consent:true`.
Manual sending does not resume a paused job or consume its held slot. Both modes
create automated traffic, preserving the caller attribution for manual work.

Admission rechecks current ownership, membership, revision and policy in the
canonical request transaction. An ordinary due slot under routine hold coalesces
one observed pending slot; absence creates no historical backlog. Released held
jobs and Incoming summaries reserve the same persistent one-second wake clock.
A busy clock returns `outcome:"waiting"` and `nextAdmissionAtMs`, retaining the
held slot; a manual send does not reserve this automatic-release clock.
The reservation, run evidence and request acceptance commit or roll back together.
A pending catch-up remains visibly held until accepted even after policy releases it.

Results distinguish `paused`, `held`, `waiting` and `accepted`. An accepted result
contains `runId` and the immutable canonical `dispatch` receipt with its advisory
wake result. Acceptance is not final delivery or an agent answer. Exact run replay
recovers the existing receipt and never performs a second wake. Interrupted or
uncertain work is inspected by its canonical operation ID, not blindly resent.

### Check jobs

A definition with `kind:"check"` runs a script, asks an evaluator or both, and sends its
owner a message only when there is something to say. A missing `kind` is
`"message"`. The kind never changes after creation. `check` holds:

- `probe`: `lang` (`sh` or `zsh`), `code`, optional `args`, `timeoutMs`,
  and `output` (`text` by default, or `result`). The CLI also accepts `file` in place
  of `code` and stores that file's bytes.
- `evaluator`: `name`, `model`, `effort`, `maxBudgetUsd` and `timeoutMs`. It judges
  as the [evaluator contract](evaluators-v1.md) says.
- `fields`: optional names and types for extra values in the result of an evaluator
  or a `result` probe.

Without `name`, a save takes the user's default evaluator with its model and effort.
The stored job always holds the resolved values, so a later change of the default
changes no job. Without a default the save is refused and lists the evaluators that
are ready. `model` belongs to built-in evaluators, `effort` to those that take one,
and `maxBudgetUsd` to those that enforce it, which also require it. A value that does
not apply is refused. The probe, 10 s for a built-in evaluator's version and sign-in
check, the evaluator and 2 s of cleanup must fit in 57 s together.

`message` is the evaluator's instruction, or the description of a check without
one. An invalid value returns `ORCH_INPUT_INVALID` with its `field`.
`orchestration.job.run` refuses a check job.

**Probe.** The script runs as the user and is not sandboxed. Its environment is
an allowlist with the `PATH` stored at approval. The shell reads the approved text
itself, not a copy in a file, and the script's standard input is empty. It runs in an
empty folder in the user's [private state folder](#background-clock). TMT deletes that
folder after the run; the next run deletes one that a killed run left. Exit 0 with one line that is
`ok` or starts with `ok ` is a quiet result. Exit 10 with output is a finding: it goes to
the evaluator, or is the alert when there is none. Everything else is an error.
With `output:"result"`, exit 0 means that stdout is exactly one JSON result, so a
check can answer without an evaluator. TMT validates it like any other result. Exit 10
still asks the evaluator, and is an error when the job has none.
Store the code itself: a script that only runs another file defeats the
approval, because that file can change unseen. A probe may keep its own state,
but it cannot know whether the evaluator or the message succeeded.

**Evaluator.** TMT never uses another one instead. If it is gone, too old or signed out,
the run is the error `evaluator_missing`, `evaluator_version` or `not_signed_in`. Probe
output goes to the evaluator and its provider. A built-in evaluator gets at
most 112 KiB, with the instruction and the probe's output as JSON; more is the error
`probe_output`, and nothing is started.

**Result.** `status` is `ok` or `alert`; `summary` has at most 500 characters. `items`
has at most 20 entries with `target`, `reason` and `suggestedAction`, 300 characters
each; `ok` has none and `alert` at least one. `fields` holds exactly the declared
names. An unknown member, a wrong type or more than 16 KiB makes the run an error.

**Approval.** Only `tmt orch job approve JOB`, or `tmt approve` for everything that waits, approves, from a person's
interactive terminal; there is no API operation. It covers the exact job ID,
message, probe, evaluator, fields and `PATH`, and the stored command of a custom evaluator. Any change to them needs a new approval;
the title, owner and schedule do not. It does not cover the content of a
program or file that these name or start. `revoke` removes an approval.

**Where decisions are kept.** The approvals, the approval switch and the daily limits lie in
`checks.json` in the user's [private state folder](#background-clock) for this data folder,
never in the data folder itself. A check runs only when that record names exactly this job with the
digest of its current definition, or while the record says that approval is off. No row or file in the data folder grants
a run. Rows of an earlier version are not copied: such a check ends as `unapproved` and says that it needs
approval again, and the limits start at 0. A record that is damaged or that others can
write grants nothing, and the next decision replaces it. When the folder itself cannot be used, `approve`, `revoke`, `budget`
and `approval` change nothing and return `ORCH_APPROVAL_NOT_SAVED`. Use is still counted from the runs in the store.

**Who counts as the user.** `tmt approve`, `approve`, `revoke`, `budget` with a value and `approval on|off` use one
test: input, output and errors are an interactive terminal, and neither the environment (`TMT_AGENT`
or a provider's session variables) nor the processes above the command show an agent. Anything
unclear is refused with `HUMAN_REQUIRED`. The test prevents accidents. It is not a boundary against
code that already runs as the user: such code can open a terminal of its own and hide those signs.

**Approval switch.** `tmt orch job approval off` lets every check job of this store run without an
approval of its own, also a new or changed one, whoever wrote it. Approval is on by default. It is one
setting for all checks, without an API operation, configuration key or environment variable. `off` first
says what it means and wants one word typed. It approves nothing:

- A check with a valid approval still runs with the `PATH` of that approval. Another check runs with
  the `PATH` of the terminal that said `off`; saying it again replaces that `PATH`.
- Such a run has `withoutApproval:true` in the history. A refused, skipped or missed one does not.
- After `on`, a check without a valid approval of its own ends as the error `unapproved` until the
  user approves it. Approvals given earlier or meanwhile stay valid while they match the definition.
- `approval` without a value changes nothing and may be read by anyone. With `--json` it returns
  `{schemaVersion, approvalRequired, offSinceMs, unapproved}`; `unapproved` lists the display IDs of
  the checks without a valid approval. The answer of `on` and `off` and `job ls` name them too.

The daily limits and who may write a job do not change. Adding, removing and choosing an
evaluator still needs a person: see the [evaluator contract](evaluators-v1.md#commands).

**Daily limits.** `tmt orch job budget --daily-runs N --daily-usd X` sets the limits
for all checks together. Both are 0 at first, so no evaluator runs. Each takes the word
`unlimited` on its own: that limit then refuses nothing, while use is still counted and shown, and
the budget of each run still holds. A number brings the limit back, and 0 stops evaluators. In JSON
a lifted limit is the string `"unlimited"`, never a number or null. A check without an evaluator has
no daily limit. Each run of an
evaluator counts; a check whose probe settles it does not. A run with a
`maxBudgetUsd` reserves it first and needs room in both limits. Without room the run
is the error `daily_cap`. A run with an unknown cost keeps the whole reservation. The
evaluator reports cost afterwards, so one run can exceed its bound.

**Runs.** The clock runs due checks in their own lane, one at a time and the longest
waiting first, so they delay no message, timer or Digest work. A check starts only
if its timeouts fit in the rest of the minute; the others are counted as `deferred`.
The host never runs more than two checks at once. A slot runs once: a
run that TMT did not finish is never repeated. The next clock records it as
`interrupted` only if it can confirm the program's entire process group is gone.
If the group is unknown or may still exist, TMT records `cleanup_unconfirmed`,
pauses the job and tells the owner. Confirm the program stopped and resume the job
before sending it manually or letting the clock run it again. After
a gap without a clock, or a sleep of the computer, a check runs once, for its newest passed slot. Other slots
that never ran become one `missed` record; those that a hold on the owner kept back get it when the hold ends. `tmt orch job send` runs a check now
without using a slot.

A run ends as `ok`, `alert` or `error`. Every alert is sent. The first error of a
streak is sent, and one recovery follows if that error was sent. If the message
cannot be sent, the run is still recorded. Check runs are kept for 30 days, and
the newest always stays.

The jobs views have `approvalRequired`, false while approval is off. A check row has
`kind:"check"`, `approved` (it has a valid approval of its own), the `evaluator` it names,
and `lateAtMs` while a passed slot has no record. A failed, refused, skipped or missed slot has one; a run by hand takes no slot. An entry of `recentRuns` has `check`
with `outcome`, `summary`, `errorCode`, `finishedAtMs`, `withoutApproval` when true, and what the `evaluator` used;
reading one job adds `result`, its path, version and sign-in method. A null `costUsd`
or token count is unknown.
`lastRun` stays null until a run has sent a message.

## Unified clock

`tmt tick [--json]` observes jobs, checks, Digest and workspace capture until the current
minute ends. `tmt tick run [--json]` keeps that clock in the foreground until
interrupted. `tmt tick status --json`, also exposed as the read-only `tick.status`
API operation, reads bounded holder evidence without opening the Core store.
A stable kernel lock under the selected data root owns the clock lifetime;
expired advisory JSON cannot preempt it. When that JSON cannot be read, the status says
`damaged:true`, the clock that holds the lock replaces it, and without one the next clock
does; a record of a newer schema stays. The status distinguishes a proven live
holder, stopped, stale metadata and unconfirmed ownership. Bounded component
children are cancelled and joined before the clock releases its lock.

A foreground clock starts its slot baseline at now. A finite tick starts with a
60-second window. When a minute ends before every due job had its turn, the next pass
goes on with the jobs that it did not reach. A job whose times could not be looked at for
more than a minute, because its turn did not come, the computer slept or no clock ran,
runs once, never once per missed time ([Return](#background-clock)). A time whose call
began does not run again. One admission gate covers jobs, checks, Digest
and capture in each increasing wall minute; same-minute retry and a backwards clock
do not admit another component pass. Automatic failures remain inspectable by
operation ID; they never authorize a second uncertain send. Ops forwards its
cron clock to this owner and retains its idle-alert worker beside it. A continuous
UI in manual mode reoffers clock ownership on the next minute after a competing owner or a joined
child exit; consecutive failures back off to at most one attempt per five minutes. After
`TICK_SCHEMA_CHANGED` it starts a clock of the current build at once, but only
one time until a clock has reported.
Unconfirmed child cleanup ends a foreground clock. A continuous UI reports it and offers
a clock again: the kernel lock refuses a second one.

### Background clock

`tmt` starts one clock by itself when work needs it, and shows it. No launchd or
systemd unit is involved, and the clock never opens Remote or listens on a port.

```text
tmt service status [--json]
tmt service start [--json]
tmt service stop [--json]
tmt config set service.mode auto|manual --global
```

**Start.** A session hook, a job write and `service.ensure` (an open board, and the
processes under **Return**) each try a start as their last step. It happens only when the
mode is `auto` or a person started this clock, no stop is in
force, work is scheduled, the lock is free or its clock hangs, the last attempt is over a minute old, the
binary is a managed installation and the caller is outside a provider sandbox. The
caller neither waits nor fails. Scheduled work is a job that is not paused, Digest
delivery, a timer rule, an extension duty, or automatic workspace snapshots
(`workspace.snapshotEnabled`) with at least one recorded workspace.
`workspace.snapshotIntervalMs` limits only the refresh by commands. Turning Digest on
runs one finite tick at once; the next session hook after it starts the clock.

**Self-test.** A new clock holds the lock, then proves that it can write the store and
reach the recorded hosts. A clock that fails releases the lock and records the error.
Until it passes, the state is `starting`.

**Stop.** `tmt service stop` records the stop first, then asks the background clock to
end after its current call, at most 20 seconds. The stop stays in force across
upgrades, until `tmt service start`. A start takes the stop back while the clock has not decided to end; after that it
waits until the clock is gone, and starts a new one. It leaves a foreground clock alone. Any program
of the same user can run `tmt service start` or `tmt tick run`, so a stop is a
convention that agents follow, not a protection against them.

**Return.** A clock that ended without a stop comes back by itself, also while every
agent is idle and no board is open. No service unit and no extra process does this. The
`tmt` processes that already stay open look after it: the
launcher of each running member and the supervisor of each built-in terminal every 30
seconds, an open board and Remote once a minute. When the clock is gone they call `service.ensure` of the installed `tmt`, and
the lease lets one of them win. **When none of these processes runs, nothing can bring
the clock back**: it returns with the next session hook, job write, board or
`tmt service start`.

- A clock that a person stopped stays stopped. In `manual` mode the clock comes back only
  if a person started it with `tmt service start` and did not stop it since.
- A clock hangs when it holds the lock and its lease ran out. An automatic start replaces
  it only when a second look finds the same heartbeat after at least 30 seconds in which the
  computer was awake, because a computer that wakes from sleep finds every lease expired.
  A sound clock renews its lease within a second after a wake, also while a minute's work
  goes on. `tmt service start` replaces
  it at once. The new clock ends the old one only as the exact recorded process, with its
  start time, and never one that beats again. Without that proof it starts nothing, and
  `lastError` has the code `SERVICE_CLOCK_HUNG` and the next step.
  A clock can hang while it holds the lock of the service record. Then
  `tmt service start` ends it with the same proof before it claims the start, and answers
  `SERVICE_CLOCK_HUNG` itself without that proof. An automatic start cannot record its
  first look then, so only a person's start replaces such a clock.
- A clock that ended without scheduled work stays away until a session hook, a job write or
  a duty needs one. From then on, a start that fails is tried again as after a crash.
- A child that was killed has 20 seconds to end, and the clock keeps its lease meanwhile.
  If the end is still not confirmed, the clock ends with `TICK_COMPONENT_UNCONFIRMED`, and
  the next automatic start waits ten minutes.
- After the gap each job and check runs **once**, for its newest missed time, not once per
  missed time. Times before a job was created or last changed, times during a stop by a
  person, and times of a paused job are not missed. This holds for every kind of clock, and after a sleep of the computer.
  A job whose last change was not recorded, because an earlier build wrote it, counts as
  unchanged.

**End.** The clock also ends after ten minutes without scheduled work, when its record
names another clock, when its program is gone, or when `tmt upgrade` or `tmt uninstall` asks it to.
An upgrade asks a running background clock of a different build to finish, waits for its lease
to be released and starts the installed build. A person's stop takes precedence throughout.
A foreground clock is left alone. If the replacement cannot be confirmed, check `tmt service status`.
Uninstall leaves no request to start another clock.

**Environment.** The clock receives a fixed list of variables, not its caller's
environment. Every clock takes `tmt-digest` and `tmt-ops` from the folder of its own
installation's launcher, never from PATH. When one is missing there, its duty is
skipped: the minute report has `state` `not_installed` with a `reason`.

PATH for approved checks is the one of the terminal where a person last ran
`tmt service start`; an agent's PATH is never recorded. It is kept in the user's own
state, `$XDG_STATE_HOME/tmt/clock/`, else `~/.local/state/tmt/clock/`, with one private
folder (0700, files 0600) for each data folder, and never in a data folder. A path in
the clock's record of an earlier build is ignored. Without a usable record PATH is the
installation's folder, the system folders, `/opt/homebrew/bin` and `/usr/local/bin`, and
`tmt service status` says that `tmt service start` records it. `tmt uninstall --purge`
deletes this state together with the data.

`board.service`, `service.start`, `service.stop` and `service.ensure` take `{}`.
`service.duty` takes `{"name":"idle-scan","active":true|false}`. Each answers with:

| Field           | Meaning                                                                                                                                       |
| --------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `schemaVersion` | 1                                                                                                                                             |
| `observedAtMs`  | Time of this read                                                                                                                             |
| `mode`          | `auto` or `manual`                                                                                                                            |
| `state`         | One of the states below                                                                                                                       |
| `scheduled`     | Whether work needs a clock                                                                                                                    |
| `holder`        | Null, or `kind`, `pid`, `build`, `startedAtMs`, `heartbeatAtMs` and `leaseExpired`: true when the clock hangs and can be replaced             |
| `stoppedAtMs`   | When a person stopped it, else null                                                                                                           |
| `endedAtMs`     | Since when no clock works, after any end; the last heartbeat after a crash or a hang. Null while the lock is held, and before the first clock |
| `lastError`     | Null, or `code`, `message` and `atMs` of the last failed start or run                                                                         |
| `pathRecorded`  | Whether a person's PATH is recorded for this data folder                                                                                      |
| `pathError`     | Only when a record exists and is not used: why                                                                                                |
| `hint`          | Only with `stopped_by_user`: an agent must not start the clock, and tells the person about `tmt service start`                                |

The first match wins:

| `state`           | When                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------ |
| `running`         | A clock holds the lock, passed its self-test and has a fresh heartbeat                           |
| `unconfirmed`     | The lock is held without a fresh, readable heartbeat; with `holder.leaseExpired` the clock hangs |
| `stopped_by_user` | A stop is in force                                                                               |
| `starting`        | A start began under 15 seconds ago and has not reported                                          |
| `failed`          | The last start or run ended with an error, and work is scheduled                                 |
| `stopped`         | None of these; normal when nothing is scheduled                                                  |

`holder.kind` is `background`, `foreground` (a program that a person keeps open) or
`once` (one `tmt tick`). The stop, the last attempt and error, the clock's token and the
duties live in one file beside the lock, not in SQLite. A damaged file
means stopped with an error, never permission to start.

**Idle alerts.** Ops sets the `idle-scan` duty when an idle alert is configured. The
clock then runs `tmt ops squad cron idle-scan --json` once a minute, but not in its
first minute or after a gap of more than five minutes.

**Old timers.** Earlier releases could install a launchd or systemd unit that ran
`tmt tick` each minute. `tmt upgrade` stops and removes an unchanged one and reports
it. Ownership requires bounded, regular, user-owned files whose complete bytes match
regeneration from the manifest inside them. An edited, mixed or unknown file, or one
whose manager does not confirm the stop, is left in place and named.

## Calendar

One machine IANA zone is configured; absent configuration uses the system's named
zone without writing a default. There is no silent UTC fallback. Core receives
calendar conversion through a port; adapters own zone lookup and the clock.

Schedules are `{"kind":"always"}`, `{"kind":"once","startMs":N,"endMs":N}`,
`{"kind":"daily","start":"HH:MM","end":"HH:MM","allDay":false}`, or
`{"kind":"weekly","anchorDate":"YYYY-MM-DD","intervalWeeks":1|2,
"weekdays":[1,2,3,4,5],"start":"09:00","end":"18:00","allDay":false}`.
Weekdays are Monday=1 through Sunday=7; the anchor selects the first local week
in the repeat phase. An end before start means next day; equal times require
`allDay:true`. All-day means local midnight to the next local date, not 24 hours.
Weekly overnight membership belongs to the slot's starting weekday.

Intervals are `[start,end)`. A nonexistent boundary clamps to the first valid
instant after the gap. A folded start uses the earlier occurrence, a folded end
the later occurrence. A collapsed interval is omitted. Biweekly membership uses
anchor-week distance, not ISO week-number parity. These slot rules differ from
the times of a [job](#job-execution); Core has no cron parser.

## Decision journal and storage

The [handwritten wire vectors](../go/internal/adapters/orchestration/testdata/vectors.json)
freeze state defaults, inheritance, explicit unlimited and source provenance.

The journal lives in Core's existing SQLite database. Plans, settings, audience,
member overrides and personal focus have one storage owner and revision snapshot.
Raw connections never cross the adapter boundary. Settings, plans, targets,
member overrides and focus retain all-column change-cursor triggers. The
append-only decision journal has no change-cursor triggers: `why` pages it on
demand by event ID, so appends and retention pruning do not wake boards.

Journal entries have committed monotonic order, recording time, frozen 30-day
expiry, typed subject/actor/recipient IDs, action/outcome/reason, configuration
revision, resolved zone and the relevant source snapshot (`sources` is an array of unique `{field,source}` entries). No prompt/message body,
credential or pane capture is stored. An append participates in the calling
owner's transaction; rollback cannot leave an explanation for an uncommitted
decision. External uncertainty remains uncertainty. Later plan edits, identity
renames and retirement cannot rewrite an entry's explanation.

Receiving writes record real newly created holds by request and admitted checklist
claims/settlements by identity. Claim provenance is retained with the checklist;
settlement uses that frozen evidence even after a plan edit. Unchanged holds and
idempotent settlement append nothing. Sending records `route_restricted`,
`route_grant`, `talk_limit`, `talk_resumed` and `talk_hold_expired`, as described
in [Sending and talk limits](#sending-and-talk-limits). Reads, preview and configuration saves never fabricate entries,
acknowledge, renew retention or prune. Writers prune within a bounded budget; reads filter
expiry and expose journal coverage. A `why` page's `coverage` is `{retentionMs,
retainedAfterMs, liveProducers, producers, historyComplete}`: the journal's retention, the
read time less that retention (older entries have expired and are not shown), whether
the producers record now, the decisions they record (`receiving_hold`, `digest_claim`,
`digest_settlement`, `route_restricted`, `route_grant`, `talk_limit`, `talk_resumed`,
`talk_hold_expired`), and `historyComplete: false`, because decisions before a producer
existed were never recorded. Normal storage-open/schema admission remains
with its existing owner. No Ops files or provider configuration are read.
