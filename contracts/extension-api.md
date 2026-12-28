# Local extension API

Use the invoking executable supplied by extension dispatch:

```sh
printf '%s\n' '{"version":1,"operation":"capabilities","input":{}}' |
  "$TMT_EXECUTABLE" api
```

No extension installation is required. Capabilities list supported operations and
byte bounds without creating state. In the default one-request mode, close stdin
within five seconds. Exit 0 means the operation returned a resource; exit 1 returns
`{"error":{"code":"...","message":"..."}}`. This is a local same-user
interface, not remote authorization. The [extension surface reference](../.agents/skills/tmt-core-runtime/references/extension-surface.md#local-extension-api-v1)
owns compatibility, transport and persistence rules.

## Persistent session

`tmt api --session` accepts the same versioned requests as newline-delimited JSON
on redirected stdin and emits one compact resource or error JSON line per request
on stdout, in order, without a second wrapper. An explicitly opted-in
[standalone run](#standalone-command-results) can emit progress before that line.
`capabilities.session.framing` is
`"ndjson"` when this mode is available. There is no startup frame or implicit request ID.
Each input payload and output resource retains the advertised byte bound, excluding
the newline delimiter. A request cannot contain a literal newline; JSON string
newlines must be escaped. Ordinary request errors, including malformed JSON on a
complete line, produce their normal error resource and leave the session usable.

The process waits for idle input without a timer. Once a partial frame arrives it
has five seconds to finish. Bytes pipelined behind a complete request start those
five seconds when the process begins reading that next frame, so request handling
time never counts. Each response also has a five-second write bound.
Incomplete EOF, an oversized frame, terminal stdio or failed/timed-out transport
ends the process with a nonzero status and a stderr diagnostic. Earlier complete
response lines remain valid; a missing response does not authorize replaying a
mutation. Clean EOF closes storage and exits 0 even if individual requests failed.

The API resource connection opens lazily once and is reused. The one exception is
`workspace.capture`: its owner retains a bounded, zero-busy-timeout read-only
identity snapshot, preserving its no-create and current-schema admission behavior.
Constant capabilities, `storage.root`, `consumption.limits` and `drivers.models`
create no storage. Every operation still validates its own input and current
identity/role/retirement state; delivery settings reload per request. No database
transaction spans frames. Lifecycle observations drain and deliver after each
request, retaining the existing process-level consent snapshot.

After storage opens, a cheap schema-version check precedes each request, including
discovery. If another process migrates the database, the next request returns
`{"error":{"code":"API_SESSION_STALE","message":"..."}}` and the session
closes with exit 1 without executing that request or any following queued request.
Consumers reopen using the current executable; normal consent and operation-ID
recovery rules still apply. A session adds no listener, socket or daemon. A consumer admits the
mode through `capabilities`, opens it lazily, closes it after a failed exchange and never replays
a request whose reply is missing; the Ops UIs and the Digest tick are such consumers.

Official executable installation is a local CLI operation (`tmt extension
install|upgrade|rm`), separate from this process API and its `skills.install`
operation. Installer registration may precede a product's first published
archive: `tmt extension ls` reports registered products, while install requires a
verified release. Remote and Page use that shared installer; installation does
not start either extension, pair a device, grant remote operation authority or
access their private `<dataRoot>/remote/` and `<dataRoot>/colab/` state. Pages'
settled package contract embeds its app in the executable, with no separate
installer data tree; build-time embedding and publication remain separate owner
gates. The [native installation
contract](../.agents/skills/tmt-core-runtime/references/install-architecture.md#native-installation-ownership) owns archive,
receipt, consent and unavailable-release behavior.

### Installation guidance through the ordinary CLI

`tmt extension ls --json` adds `guidance: {actions: [...]}` beside its existing
`extensions` rows. This is the shared setup inventory projection for Core,
TUI, GUI and Remote consumers, not another API operation or installation store.
Absent `guidance` (an older CLI) and `actions: []` both mean no guidance, not an
error. Unknown `kind` values render as plain advice without execution.
Each action has:

| Field         | Meaning                                                                                                          |
| ------------- | ---------------------------------------------------------------------------------------------------------------- |
| `id`          | Stable action identifier, such as `install-ops` or `remote-pair`; consumers must tolerate new IDs.               |
| `kind`        | `use`, `install` or `repair`; rendering advice, never authorization.                                             |
| `argv`        | An argument array beginning with `tmt`; execute only through the ordinary command's consent and ownership rules. |
| `description` | Short English display text; not a machine-readable status.                                                       |

Actions are ordered: required recovery first, up to five feature-discovery
commands, then one install command per genuinely missing optional extension.
Missing is distinct from damaged, partially removed or unmanaged. Inventory
verification, command resolution, shadowing, CLI compatibility and Pages' Remote
dependency govern readiness; installed does not imply running, paired or deployed.
An entire `argv` element matching `<[a-z][a-z0-9-]*>` is a reserved, unfilled
input token, never a literal argument. The current tokens `<original-archive>`
and `<matching-manifest>` require the original archive path and its matching
manifest path. Consumers must recognize this token form, including unknown
future names, and keep an action with any unfilled token copy-only: never offer
or attempt execution until the user supplies every replacement. Other argument
bytes remain opaque; consumers must not infer inputs from descriptions or invent
replacement paths.

Install and repair actions can include `--yes`, suppressing the command's own
prompt. A consumer offering execution must display the complete argument array,
including filled inputs and `--yes`, and obtain explicit user confirmation before
running it; that confirmation supplies the command's consent. Agents never run
these actions unasked. Receiving `argv` with `--yes` grants no authority.
Optional inspection failure suppresses recommendations without changing an
operation's result. Existing diagnostics and failure/consent semantics remain authoritative.

The guidance read and bare-root `Start here` use local receipts/files only: no
network, SQLite/config initialization, extension execution, service start or
browser open. Ordinary listing retains its existing generic caller-session observation;
the projection adds no store or service effects. When the version is unknown or older, guidance offers `tmt upgrade`
and the installed extension's root `--help`. A named start command requires an
already available current-version fact (an explicit `ls --check` result or a
successful acquisition/upgrade result matching the freshly verified version).
There is no per-command version-floor table, capability probe or implicit fetch.
The same projection supplies setup/upgrade `guidance` JSON and human `Next:`;
post-apply reads preserve partial-success and no-op behavior. Required
retry/approval/reload notices remain uncapped and precede discovery in `Next:`.
Pairing and sharing/sending grants are user actions: agents display those commands
and never run them. Consumers do not probe extension stores or maintain their own
installed/missing lists.

Every request has `version`, `operation` and `input`. `input` is a JSON object for every
operation; an array or any other value is `API_INPUT_INVALID`. Writes (`dispatch.create`,
`rooms.write`, `rooms.retire`) additionally name exactly one originator: `identity`, an active
identity UUID or name, or `"originator":"anonymous"`, which stores no writer identity,
exactly like the CLI without `--identity`. Anonymous is not an authenticated owner and
grants nothing beyond what same-user CLI calls without an identity can already do; both
or neither is `API_INPUT_INVALID`. Operations without originator attribution, including
`identity.meta.apply`, `identity.rename`, `identity.stop`, `identity.remove` and `user.identity`, name neither. Their target is input `identityId`. Unknown request fields
are rejected. Responses reuse existing resource shapes, without a second wrapper.
Clients must tolerate additive response fields. Public `tmt api` storage opens,
including `notes.read`, return `STORAGE_NOT_WRITABLE` (exit 1) only for a confirmed
OS-denied or read-only data directory. The message names that directory; no API
operation was performed. Other storage-open failures retain `API_UNAVAILABLE`
or the resource's existing code. `capabilities`, `storage.root`, `consumption.limits` and `drivers.models`
remain independent of storage access.

| Operation                                                          | Input                                                                                                                                                                         | Result                                                                                                                                                                                                                                                                                 |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `capabilities`                                                     | `{}`                                                                                                                                                                          | Protocol range, operations, byte limits and ordinary commands                                                                                                                                                                                                                          |
| `orchestration.read`                                               | Tagged `view`: `overview`, `plans`, `preview`, `why`, `talks`, `routes`, `jobs` or `job`                                                                                      | [Orchestration v1](orchestration-v1.md): effective field sources, timeline, in-memory preview, retained decisions, talk pairs, route verdicts or canonical jobs; additive at API version 1                                                                                             |
| `orchestration.write`                                              | Tagged `phase`: `preview` or `apply`, with a typed plan, focus, leads, route, talks or job mutation; job mutations honor an envelope `identity`                               | [Orchestration v1](orchestration-v1.md#configuration-writes): shared effect preview, explicit consent and transactional stale-preview fence; additive at API version 1                                                                                                                 |
| `orchestration.job.run`                                            | `jobId`, `revision`, `slotMs`; optional `manualOperationId` with `consent:true`; the envelope names the originator                                                            | [Job execution](orchestration-v1.md#job-execution): current-policy admission, canonical dispatch/run receipt and one-shot wake; acceptance is not completion                                                                                                                           |
| `orchestration.job.hold`                                           | `jobId`, `revision`, `pausedBy`, optional `clearOwner`; names no caller                                                                                                       | [Who may change a job](orchestration-v1.md#who-may-change-a-job): holds a job only once its owner is retired or off its squad                                                                                                                                                          |
| `digest.receiving.sync`                                            | `expectedRevision`, `enabled`, `defaultReceiving`, `members`                                                                                                                  | [Orchestration v1](orchestration-v1.md#commands-and-api): typed configured Digest input, CAS publication and current resolved projection; additive at API version 1                                                                                                                    |
| `storage.root`                                                     | `{}`                                                                                                                                                                          | `dataRoot`: absolute selected TMT data directory; no directory creation or storage/config reads                                                                                                                                                                                        |
| `changes.cursor`                                                   | `{}`                                                                                                                                                                          | `cursor`: an opaque non-negative integer that changes whenever core's durable records change; `usage`: the same kind of integer for the usage sampler's records (see below)                                                                                                            |
| `board.flow`                                                       | Optional `window` and `cursor`                                                                                                                                                | [Board reads](#board-reads) with bucketed exchange counts and explicit kind coverage                                                                                                                                                                                                   |
| `board.members`                                                    | `{}`                                                                                                                                                                          | `identities` from the read-only member listing                                                                                                                                                                                                                                         |
| `board.config`                                                     | `{}`                                                                                                                                                                          | Global config path, resolved theme and user name, name source and theme diagnostic                                                                                                                                                                                                     |
| `board.rooms`                                                      | `{}`                                                                                                                                                                          | Active `rooms` in Core order, as in `room list --json`                                                                                                                                                                                                                                 |
| `board.inbox`                                                      | `identityId`, `originatorId?`, `limit?`                                                                                                                                       | `identity`, `items`, `more` as in `inbox --json` without acknowledgement                                                                                                                                                                                                               |
| `board.service`, `service.start`, `service.stop`, `service.ensure` | `{}`                                                                                                                                                                          | The background clock's [status document](orchestration-v1.md#background-clock)                                                                                                                                                                                                         |
| `service.duty`                                                     | `name` (`idle-scan`), `active`                                                                                                                                                | The same document                                                                                                                                                                                                                                                                      |
| `requests.list`                                                    | `recipientId` and/or `roomId` (`roomId` alone: `since`), or `originatorId` + `view:"results"`/`"answers"`, or `view:"conversation"` + `memberId` (`since`); `limit`, `before` | `items`, `nextBefore` (room and conversation: also `changePosition`, `changedSince`; conversation: `viewerId`, `member`)                                                                                                                                                               |
| `requests.show`                                                    | `requestId`                                                                                                                                                                   | Request detail including retained prompt/final state; a passthrough adds its turn-output capture ([Passthrough](request-response-v1.md#passthrough))                                                                                                                                   |
| `keptReplies.list`                                                 | Optional `memberId`, `limit`, `before`                                                                                                                                        | `items`, `nextBefore` ([Kept replies](#kept-replies))                                                                                                                                                                                                                                  |
| `keptReplies.show`                                                 | `key`                                                                                                                                                                         | The retained message ([Kept replies](#kept-replies))                                                                                                                                                                                                                                   |
| `keptReplies.remove`                                               | `key`                                                                                                                                                                         | `key`, `removed: true` ([Kept replies](#kept-replies))                                                                                                                                                                                                                                 |
| `keptReplies.add`                                                  | `key`                                                                                                                                                                         | The kept item: `key`, `memberId`, `source`, `atMs`, `excerpt` ([Kept replies](#kept-replies))                                                                                                                                                                                          |
| `requests.sendNow`                                                 | `requestId`; the envelope names the caller (originator or the user)                                                                                                           | `status` (`sent`/`already`), `requestId`, `state`; a refusal is a `SEND_NOW_*` or `DELIVERY_*` fault ([Send now](request-response-v1.md#send-now))                                                                                                                                     |
| `requests.ack`                                                     | `items`: 1–50 of `{requestId, revision}`; the envelope names the originator                                                                                                   | `items`: per request `{requestId, revision, status}`; `status` is `acknowledged`, `already`, `conflict` (with `current`) or `notFound`                                                                                                                                                 |
| `workspace.capture`                                                | Empty object                                                                                                                                                                  | Bounded `attempted`, `published`, `skipped` counts and, when a record did not publish, a closed-token `reasons` count object for recorded sockets only (see [Workspace recovery](workspace-v1.md#capture-triggers-and-public-backstop))                                                |
| `responses.recent`                                                 | `identityId` (canonical UUID), optional `limit` (1–50, default 10), optional `before` (cursor)                                                                                | `identityId`, `items`, `coverage`, `capture?`, `nextBefore?`: locally retained provider-final pane output (see below)                                                                                                                                                                  |
| `responses.timeline`                                               | `identityId`, optional `limit` (1–50, default 50), optional opaque `before`, optional `includeWaiting`                                                                        | Ordered captured inputs and replies, canonical final bodies, coverage and painted-answer acknowledgement keys (see below)                                                                                                                                                              |
| `pane.screen`                                                      | `identityId` (canonical UUID)                                                                                                                                                 | `identityId`, `host`, `format`, `text`: the identity's current visible pane screen, read-only (see below)                                                                                                                                                                              |
| `pane.glance`                                                      | `identityId`                                                                                                                                                                  | Bounded terminal status or menu for the selected member (see [Live terminal menus](#live-terminal-menus))                                                                                                                                                                              |
| `pane.choose`                                                      | `identityId`, `state`, either `option` and optional `text` or `cancel: true`                                                                                                  | Submit one explicit terminal action and return the next observed menu                                                                                                                                                                                                                  |
| `terminal.stream`                                                  | `identityId` (canonical UUID)                                                                                                                                                 | `identityId`, `host`, `socket`, `pane`, `paused`: where a built-in-host member's terminal stream is (see [below](#terminal-stream))                                                                                                                                                    |
| `terminal.resume`                                                  | `identityId` (canonical UUID)                                                                                                                                                 | `identityId`, `resumed`: continues a built-in-host member stopped by job control (see [below](#resume-a-paused-member))                                                                                                                                                                |
| `terminal.relaunch`                                                | `identityId` (canonical UUID), `kind`: `resume`, `new` or `shell`                                                                                                             | `identityId`, `relaunched`: starts a program on the kept terminal of a built-in-host member whose program ended, or a new terminal when its supervisor is gone (see [below](#relaunch-on-a-kept-terminal))                                                                             |
| `terminal.reset`                                                   | `identityId` (canonical UUID), `check?`, `silent?`: booleans; `seen?`: strings                                                                                                | `identityId`, `reset`, `silent`, `shell`, `running`: ends what runs in a built-in-host member's terminal and keeps the member (see [below](#reset-a-terminal))                                                                                                                         |
| `shell.run`                                                        | `identityId`, `command`                                                                                                                                                       | `identityId`, `cwd`, `stdout`, `stderr`, `exitCode`, `signal`, `timedOut`, `truncated` (see [Shell command](#shell-command))                                                                                                                                                           |
| `terminal.open`                                                    | `identityId` (canonical UUID)                                                                                                                                                 | `identityId`, `terminalId`, `socket`, `pane`, `directory`: opens an extra terminal under a member on any host (see [below](#terminals-under-a-member))                                                                                                                                 |
| `terminal.run`                                                     | `identityId`, `terminalId`, `command`                                                                                                                                         | `identityId`, `terminalId`, `submitted: true`; confirmed submission, never command completion                                                                                                                                                                                          |
| `terminal.list`                                                    | `identityId` (canonical UUID), or `identityIds` (1 to 256)                                                                                                                    | `identityId`, `terminals`: a member's extra terminals on any host, read-only; `lists` for `identityIds` (see [below](#terminals-under-a-member))                                                                                                                                       |
| `terminal.rename`                                                  | `terminalId`, `name` (string or null)                                                                                                                                         | `terminalId`, `name`: the live extra terminal's cleaned display name or null (see [below](#terminals-under-a-member))                                                                                                                                                                  |
| `terminal.read`                                                    | `terminalId`                                                                                                                                                                  | `terminalId`, `cols`, `rows`, `cursor`, `text`: one live extra terminal's visible screen as plain text, read-only (see [below](#terminals-under-a-member))                                                                                                                             |
| `terminal.close`                                                   | `terminalId`, optional `force` (bool)                                                                                                                                         | `terminalId`, `closed`: closes one extra terminal (see [below](#terminals-under-a-member))                                                                                                                                                                                             |
| `terminalSends.list`                                               | `{}`                                                                                                                                                                          | `sends`: the lines agents asked to type into another member's terminal that wait for the person or settled in the last 10 minutes, oldest first (see [below](#terminal-sends))                                                                                                         |
| `terminalSends.answer`                                             | `sendId`, `allow` (bool), optional `via` (string)                                                                                                                             | The person's Allow or Deny for one waiting line, once; the settled send, or a refusal (see [below](#terminal-sends))                                                                                                                                                                   |
| `forms.list`                                                       | optional `identityId` (canonical UUID)                                                                                                                                        | `forms`: the open provider forms, oldest first (see [below](#provider-forms))                                                                                                                                                                                                          |
| `forms.answer`                                                     | `formId`, `answer`                                                                                                                                                            | Sends a client's answer to an open form as the provider's captured keys, once; `{formId, delivered}` or a refusal (see [below](#provider-forms))                                                                                                                                       |
| `member.stream`                                                    | `identityId`, optional `after` (cursor), optional `waitMs` (0–20000)                                                                                                          | What a headless member does, and its open questions ([Headless agents](headless-agents-v1.md#reading-along))                                                                                                                                                                           |
| `member.interrupt`                                                 | `identityId`                                                                                                                                                                  | `identityId`, `interrupted`: ends the running turn of a headless member                                                                                                                                                                                                                |
| `member.headlessCheck`                                             | `identityId`                                                                                                                                                                  | `identityId`, `possible`, `approvalsReviewer` on success or `refusal` (`code`, `reason`, `nextStep`) on failure                                                                                                                                                                        |
| `dispatch.show`                                                    | `operationId`                                                                                                                                                                 | Immutable acceptance receipt                                                                                                                                                                                                                                                           |
| `dispatch.create`                                                  | `operationId`, `recipientIds`, `message`, optional `kind`, `origin`, `room`, `mode`, `parentRequestId`, `keepReply`, `remoteDevice`                                           | Acceptance receipt; optional independent `wake` on first direct request (see [Passthrough](#passthrough-dispatch)); a roster request wakes its recipients unreported                                                                                                                   |
| `rooms.write`                                                      | `roomId`, `room: {expectedRevision, name, memberIds}`                                                                                                                         | Room resource; a new `squad-` name that an active room has is `ROOM_NAME_TAKEN`, also for two writes at once                                                                                                                                                                           |
| `rooms.retire`                                                     | `roomId`, `expectedRevision` (positive)                                                                                                                                       | Room resource (same shape as `rooms.write`); a repeat at the pre- or post-retirement revision is idempotent, any other stale revision is `ROOM_REVISION_CONFLICT`                                                                                                                      |
| `rooms.roster`                                                     | `room` (UUID or unique exact name), optional `metadataPrefix`                                                                                                                 | `room` resource and `members` with metadata and status                                                                                                                                                                                                                                 |
| `notes.read`                                                       | `identityId`                                                                                                                                                                  | Saved identity's `identityId`, `name`, `content`                                                                                                                                                                                                                                       |
| `identityHooks.register`                                           | `consumer`, `identityId`, `reference`                                                                                                                                         | `state`: `registered`, `pending` or `delivered`                                                                                                                                                                                                                                        |
| `identityHooks.pending`                                            | `consumer`, `limit` (1–16)                                                                                                                                                    | This consumer's `hooks` (`identityId`, `reference`, `attemptCount`) and `pending` count                                                                                                                                                                                                |
| `identityHooks.attempt`                                            | `consumer`, `identityId`, `reference`                                                                                                                                         | `recorded`                                                                                                                                                                                                                                                                             |
| `identityHooks.ack`                                                | `consumer`, `identityId`, `reference`                                                                                                                                         | `acknowledged`                                                                                                                                                                                                                                                                         |
| `skills.install`                                                   | `owner`, `consent: true`, `skills`, optional `force`                                                                                                                          | `owner`, `published` targets                                                                                                                                                                                                                                                           |
| `skills.remove`                                                    | `owner`, `consent: true`, optional `skills` (names)                                                                                                                           | `owner`, `removed` and `kept` targets                                                                                                                                                                                                                                                  |
| `skills.list`                                                      | `identityId` (canonical UUID), optional `ifStamp`                                                                                                                             | The skills that member's agent can invoke: `syntax`, `driver`, `skills`, `truncated`, `rootsStamp`, `observedAtMs`; or `unchanged` (see [agent skills](#agent-skills))                                                                                                                 |
| `references.resolve`                                               | optional `identityIds`, `roomIds` (canonical UUIDs, at most 256 in total)                                                                                                     | `identities` (`id`, `found`, `name`, `lifetime`, `retired`) and `rooms` (`id`, `found`, `retired`)                                                                                                                                                                                     |
| `consumption.history`                                              | `identityIds` (1–32 UUIDs), `windowsMs` (1–3), optional `maxBuckets`, `includeRetired`, `throughMs`                                                                           | Closed timestamped deltas, coverage and included cumulative seed watermark; windows above an hour read the 32-day rollup (see below)                                                                                                                                                   |
| `consumption.changes`                                              | `since` (a `usage` cursor), optional `windowsMs` (0–3) and `maxBuckets`                                                                                                       | `usage`, `reset`, `identities`: the identities whose usage changed since `since` (see [below](#consumption-changes))                                                                                                                                                                   |
| `working.read`                                                     | `identityIds` (1–16 canonical UUIDs), optional `since` (UUID → opaque token)                                                                                                  | `identities`: per identity `available`, then `token`, `reset`, `items`, `dropped`, `tool`; session only (see [below](#working-state))                                                                                                                                                  |
| `consumption.retired`                                              | `fromMs`                                                                                                                                                                      | `fromMs`, `identityIds` (at most 256) and `truncated`: retired identities with rollup evidence after `fromMs` (see [below](#retired-consumption))                                                                                                                                      |
| `consumption.limits`                                               | `{}`                                                                                                                                                                          | `observedAtMs` and `accounts`: one entry per provider account Core can read without an agent, with the account's newest current limits or `null` and a reason (see [account limits](#account-limits))                                                                                  |
| `drivers.models`                                                   | `{}`                                                                                                                                                                          | `drivers`: one entry per AI tool TMT launches, with `source`, `models` and `efforts`, all best effort (see [launch choices](#launch-choices))                                                                                                                                          |
| `identity.meta.apply`                                              | `identityId` (active canonical UUID), `changes`                                                                                                                               | `identityId`, `changed`; atomic conditional metadata update (see below)                                                                                                                                                                                                                |
| `user.identity`                                                    | `{}`                                                                                                                                                                          | `identityId`, `name`, `created`, optional `renamedFrom`: the person's saved identity (see [below](#the-persons-identity))                                                                                                                                                              |
| `user.person`                                                      | `{}`                                                                                                                                                                          | `person`: `{identityId, name}` of the configured person, or `null`; never creates or marks (see [below](#the-persons-identity))                                                                                                                                                        |
| `identity.rename`                                                  | `identityId` (canonical UUID), `expectedName`, `name`                                                                                                                         | `outcome`: `applied`, `conflict` or `not-found`; atomic conditional rename (see below)                                                                                                                                                                                                 |
| `identity.stop`                                                    | `identityId` (canonical UUID), `expectedName`, `close` (bool), `now?`, `remove?`, `check?` (bool), `seen?` (list), `agent?`                                                   | `outcome`: `stopped`, `already-ended`, `not-running`, `conflict` or `not-found`; with `close`, `pane`: `closed`, `gone` or `kept` (see [below](#verified-stop-and-identity-remove))                                                                                                    |
| `identity.remove`                                                  | `identityId` (canonical UUID), `expectedName`, `anyway?`: `{bindingId, process?, processStart?, close?}`                                                                      | `outcome`: `removed`, `conflict` or `not-found`; refuses `AGENT_RUNNING` (see [below](#verified-stop-and-identity-remove))                                                                                                                                                             |
| `identities.status`                                                | `identityIds` (canonical UUIDs, at most 256)                                                                                                                                  | `identities`: `{id, found}` and, when found, `status`: the `tmt identity status` value or `null`, `canPassthrough` (see [below](#passthrough-dispatch)), `paused`, `ended` and `foreground` as for `terminal.stream`, and `session.activity` as in [lifecycle hooks](#lifecycle-hooks) |
| `extensions.uses`                                                  | `extension`, `feature`                                                                                                                                                        | `available`, `installed`, `reason`, `hint` for a declared optional use (see [Optional cross-extension uses](#optional-cross-extension-uses))                                                                                                                                           |

`storage.root` reports the data directory selected by the invoking core, including
its normal explicit-home/XDG/legacy selection. Extensions MUST use this operation
rather than infer configuration paths, and keep their files under
`<dataRoot>/<extension>/`. The extension owns creation and lifecycle of its
subtree, with 0700 directories and 0600 secret/state files; it MUST NOT open or
modify core's database/configuration or provider settings. Discovery does not
create the root or read its files. `capabilities` remains a constant document.

## Board reads

These v1 reads take no envelope identity or originator. Check `capabilities.operations`
before use. Each operation works on its own or in a persistent session.

### Flow

`board.flow` accepts an optional `window` from the table and an optional
`cursor`. Omit `window` for the same rows as `x flow --since 1h --bucket 30m --json`.
Explicit `1h` requests a rolling hour with minute resolution.

| Window                        | Bucket | Kinds                    |
| ----------------------------- | ------ | ------------------------ |
| omitted                       | 30m    | talk, reply, result, ack |
| `60s`                         | 1s     | talk, reply              |
| `5m`                          | 5s     | talk, reply              |
| `10m`                         | 10s    | talk, reply              |
| `30m`                         | 30s    | talk, reply              |
| `1h`                          | 60s    | talk, reply              |
| `3h`, `6h`, `1d`, `7d`, `30d` | 30m    | talk, reply, result, ack |

Every answer includes `cursor`, `unchanged`, `observedAtMs`, `sinceMs`,
`bucketMs` and `kinds` (the covered kinds as an array of strings).
`sinceMs` labels the first UTC bucket. Fine windows count preparations and
first accepted finals strictly after the rolling cutoff through `observedAtMs`,
including partial edge buckets. They use timestamps and byte lengths from
retained metadata. The 30-minute resolution uses the complete intersecting
[flow buckets](request-response-v1.md#content-free-exchange-flow).

A full answer has `unchanged: false` and a `rows` array with nullable
`senderIdentityId` and `recipientIdentityId`, `kind`, `bucketStartMs`,
`count` and `bytes`. An empty array clears the view. Return the last opaque
cursor (a nonblank string up to 256 bytes) in the same session and window
to reuse those rows. With `unchanged: true`, `rows` is absent. Keep the
previous rows and update the observation time. A new session, window
switch, stale cursor, bucket rollover or event expiry returns a full answer.
Other Core writes can also invalidate a cursor.

### Members and settings

- `board.members` returns the `ls --json` document: per identity the same
  host and session evidence (`presence`, `pane`, `location`, `session`,
  `resume`, `driverSupport`, `address`, host `driver` and optional
  `runningDriver` and `hue`) for tmux, built-in and approved external hosts,
  with the same [person mark](identity-status-v1.md#list-person-mark).
  Core observes hosts without touching or detaching bindings or retiring
  identities. The normal CLI remains responsible for reconciliation.
  `conflict` (`pane`, `nextStep`) is present, with `presence: unknown`, while the
  recorded process still runs in the recorded pane but the pane no longer carries
  the member's mark: another TMT data directory took it, or it was cleared. The
  binding stays until the pane is lost or a person ends it; `nextStep`, run in that
  pane, settles it. Meanwhile nothing is typed there, and a talk by name waits in the
  member's inbox.
  Only `ls --json` has `marked` (`pane`, `nextStep`), when a saved member has no pane in TMT, but one
  pane of a known tmux server still carries its exact mark; `nextStep` binds it there again.
- `board.config` reads the current `config show --json` fields `paths.global`,
  `resolved.theme`, `resolved.user.name`, `sources.user.name` and `themeError`
  (null or an object with `key` and `message`). Ops owns its separate settings.

### Rooms and inbox

- `board.rooms` takes `{}` and returns `rooms` in the same order as
  `room list --json`. Each active room has `id`, `name`, `revision`, `retired`
  and `memberIds`. Empty lists are arrays. Core does no squad filtering.
- `board.inbox` requires a canonical recipient UUID in `input.identityId`.
  The optional integer `limit` is 1 through 200, default 50. The optional
  `originatorId`, a canonical UUID, returns only what that identity sent, as
  `inbox --from` does; the filter runs before the limit. A missing or
  retired recipient returns `IDENTITY_NOT_FOUND`. Core does no caller lookup.
  The result matches `inbox --identity <id> --limit N --json`, including
  `identity`, `items` and `more`. Items retain `requestId`, nullable `from`,
  `preparedAtMs`, `delivery`, `messageState`, nullable `preview` and optional
  `roomId`. Reading does not acknowledge, claim or deliver requests.

## Recent agent responses

`responses.recent` reads one exact identity's locally retained provider-final
text, newest first. Input is `{identityId, limit?, before?}`: a required canonical
identity UUID, an optional integer `limit` from 1 through 50 (default 10) and an
optional `before` cursor, the `nextBefore` an earlier page returned (a non-negative
integer; JSON null is refused). Names, unknown fields and envelope originator
attribution are not accepted. Invalid input, including an explicit out-of-range
limit, is `API_INPUT_INVALID`.
The resource is `{identityId, items:[...], coverage, nextBefore?}`. `nextBefore` is
present exactly when an older retained answer exists; passing it as `before` reads
the next page, and a cursor past the oldest answer reads an empty page. A valid UUID
with no retained entries, including an unknown or retired UUID, returns an empty
`items` array; a same-name successor never inherits the previous UUID's entries.
`coverage` is `{olderDropped, droppedThroughMs?}` and is the same on every page:
`olderDropped` is true exactly when an answer of this identity was pruned (past the
age or the count below) or has expired and not yet been pruned, and `droppedThroughMs`
is then the newest `endedMs` among those dropped answers. A client that reaches the
last page with `olderDropped` true says that older answers were not kept. An identity
that was at the former cap of 10 when this field began reports `olderDropped` true
from that moment, with `droppedThroughMs` the oldest kept answer's `endedMs` (the
newest dropped one is not known).
`capture` is `{enabled}` and is present only when the identity's remembered driver
has hooks: `enabled` is whether that driver's turn-end hook is installed, so `false`
means its answers are not captured until the user runs `tmt setup`. An absent
`capture` says nothing (an agent that never ran a driver with hooks).

Each item is `{responseId, text, endedMs, provider, truncated, originalBytes, sessionId?, requestId?}`:

- `responseId` is an opaque string naming this retained final. Equal ids name the same final
  and nothing else may be inferred from one (order, count, format). Core never reuses an id, so
  the id of a pruned final resolves to nothing, never to another final. Every item has one,
  including answers captured before the field existed.
- `text` is the provider's final assistant text, preserving its text and line
  endings. It contains at most 16,384 UTF-8 bytes, cut on a Unicode scalar boundary.
  `truncated` is always a boolean and is true exactly when the byte cap omitted
  text. `originalBytes` is the length the provider gave, in UTF-8 bytes (the stored
  length for an answer captured before the field existed). Core appends no in-band
  marker and applies no display normalization.
- `endedMs` is Core's observed turn-end time in Unix milliseconds, not a provider
  timestamp or a delivery/completion proof. Newest means capture order; an
  internal committed sequence breaks equal timestamps and wall-clock rollback.
- `provider` is `agy`, `claude` or `codex`. `sessionId`, when available, is the admitted
  provider session identifier; otherwise the field is omitted, not null.
- `requestId` is present exactly when this final is the captured answer of a
  [passthrough](request-response-v1.md#passthrough) turn: the request whose text started or joined
  that turn. Core writes the link in the transaction that settles the capture and never infers it
  from time or text. When several typed texts joined one turn, `requestId` is the oldest of them
  and each of those requests carries the same `responseId` on its `answer`. A final that answered
  no request has no `requestId` (omitted, not null), and neither has one whose request has expired.

Capture uses only the turn-end hook TMT installs: Antigravity (`agy`) and Claude
`Stop`, or Codex `Stop`/notify. It requires the existing verified current binding/session admission
and that hook, which every consented `tmt setup` installs, `--no-usage` included.
Usage collection is separate: with `--no-usage` the hook keeps the agent's answers,
taking the final text from the hook payload alone, and reads no transcript, token
or consumption data. An install made with `--no-usage` before this was so has no
turn-end hook until the user runs `tmt setup` again, and captures no answers until
then. Previously captured entries retain their original expiry. A stale session,
subagent event, malformed payload or missing admissible final text creates no
entry, not an empty replacement. Hooks keep their existing finite budgets and
best-effort, non-veto behavior.

Claude and Codex take `last_assistant_message` from the admitted turn-end payload
when it is a non-empty string. Claude, whose transcript receives the final record
slightly after the Stop fires, otherwise extracts the final main-conversation
assistant text blocks, in their original order joined by a newline, from the Stop
handler's existing bounded transcript read; it performs no additional transcript
read for this feature. Antigravity takes the non-empty string `finalModelOutput`
from its main-conversation Stop; `USER_CANCELED` and subagent stops retain nothing.
The stored provider checks match the shipped full runtime registry. User text, tools
and thinking are excluded. No driver scrapes pane text or follows an unverified transcript path. This is bounded turn-end observation, not a
complete transcript backup or a guarantee that an identity has prior text.

Core's SQLite store retains each capture for 7 days after its turn ended, and at
most the newest 1,000 captures per identity; the writer prunes the oldest first, in
the capture's transaction, and records the newest answer it pruned for `coverage`.
These numbers belong to the conversation and do not follow `exchange.retentionDays`. Capture
occurs under the verified Stop authority in its capture transaction. A different final is
retained even if its prompt boundary was missed and activity already reads idle;
this does not reopen activity or settle a newer batch's inputs. An ordinary Stop
deduplicates only the same event ID or exact text in its recorded batch when neither final
was truncated. If either was truncated, equality is unprovable and the final is kept;
a different event ID can therefore retain an identical long retry. A Stop reported by Claude or Codex (`stop_hook_active`) or by Antigravity (`continuationActive`)
while the provider continues because a Stop hook kept it going (for example a Digest checklist)
ends that continuation: it is admitted after the earlier end, and its text is captured.
Two distinct committed turns with separate input batches retain identical text separately;
distinct continuations also retain their finals. The transaction appends the capture and removes overflow and expired
entries. A capture expires at `endedMs + 7 * 86,400,000`.
At equality it is expired: reads omit it even before opportunistic cleanup.
Reads and config changes never renew an existing entry's deadline.
Identity removal/retirement deletes these entries; retained exchanges are
unaffected. Insertions and removals advance `changes.cursor` in the same
transaction. No daemon or physical-deletion deadline is introduced.

This same-user process API is local-only, like `requests.list`; extensions use
`tmt api` and never open Core's database. Reads acquire one bounded observation
snapshot and never refresh provider state, acknowledge work, prune rows or
renew retention. Confirmed storage-access refusals retain `STORAGE_NOT_WRITABLE`;
other unavailable storage reads use `API_UNAVAILABLE`. Existing API input/output
bounds apply after JSON encoding.

These entries are pane output, never correlated to a request, never a final
submission or durable result, and never satisfy `talk` or release its waiter.
Captured text is stored only in this table; it is not copied into driver-state
JSON, logs, notices, Digest, exchange bodies or a network path. Consumer display
must distinguish pane output from a reply and treat the text as untrusted data.

Callers read `capabilities` first. If `responses.recent` is absent, they report
that recent responses cannot be read; they do not show an empty-success result.
An older Core's unknown-operation `API_INPUT_INVALID` is also unavailable,
without a scrape or private-storage fallback. Additive response fields remain
compatible. [Shared vectors](recent-responses-v1.json) pin bounds, ordering, expiry and error shapes.

## Ordered captured conversation

**Operation:** `responses.timeline`. Input `{identityId, limit?, before?, includeWaiting?}`; canonical identity UUID; limit 1–50, default 50; `before` is an opaque `nextBefore` cursor returned by this operation (not the numeric `responses.recent` cursor). Unknown fields and null cursors are invalid. Reads are storage-only and do not acknowledge requests, refresh hooks, probe providers, or perform retention writes.

```json
{
  "identityId": "<UUID>",
  "entries": [
    {
      "entryId": "<opaque committed entry key>",
      "inputBatchId": "<opaque batch id>",
      "kind": "input",
      "requestId": "<original request/item id>",
      "sender": { "identityId": "<UUID>", "name": "core-1" },
      "delivery": "delivered",
      "availability": "retained",
      "text": "the original input",
      "truncated": false,
      "originalBytes": 18
    },
    {
      "entryId": "<opaque committed entry key>",
      "inputBatchId": "<same batch>",
      "kind": "final",
      "availability": "retained",
      "responseId": "<immutable retained final id>"
    },
    {
      "entryId": "<opaque committed entry key>",
      "inputBatchId": "<same batch>",
      "kind": "failure",
      "failure": { "code": "budget_timeout", "nextStep": "See the agent's pane." }
    }
  ],
  "responses": [
    {
      "responseId": "<immutable retained final id>",
      "inputBatchId": "<same batch>",
      "text": "A",
      "endedMs": 1,
      "provider": "claude",
      "truncated": false,
      "originalBytes": 1
    }
  ],
  "coverage": { "olderDropped": false },
  "capture": { "enabled": true },
  "nextBefore": "<opaque cursor when an older entry exists>"
}
```

- `entries` are returned in **committed ascending order** within the selected newest page, across batches. To load history, prepend the next older page. Ops must not compare/sort opaque keys or timestamps. `entryId` is the stable identity of an input/reply/failure entry; a final's display identity is always `responseId`. Entries do not move after later inputs arrive.
- `inputBatchId` is optional for legacy/uncorrelated entries. Each admitted turn start opens a batch even when no prompt text is available; such a batch may contain a final without an input entry. It groups consecutive folded inputs even before any final exists. A batch can contain interleaved input groups and finals. Capture order, not batch creation time, owns global placement.
- Every input has its original `requestId`, a `sender` object (unknown attribution is `{}`, never guessed), and `delivery: "delivered" | "uncertain"`. A message that still waits is left out unless `includeWaiting` asks for it. An uncertain handoff is explicitly uncertain, not confirmed input. Input text comes from the existing retained request body; `availability` is `retained | unavailable`. Available text is capped at 16,384 UTF-8 bytes on a scalar boundary with `truncated` and `originalBytes`; unavailable text omits those three fields and gets a display caption. No second stored copy of a request body is introduced.
- An input that a job sent also has `job: {"displayId": "j4", "title": "Morning check"}`, for a scheduled run, a run by hand and the message of a check. The clock sends without an identity, so `sender` is then `{}`; a run by hand keeps the sender that asked for it. `title` is absent for a job without one, and it is the title that the job has at the time of the read: after a rename, older messages show the new one. Core takes the job from the recorded run whose dispatch receipt names this request, never from the text. The field is absent when the job was removed or its run is no longer recorded, and for every other message, including one that a person sends from a shell without an identity.
- A message to an agent gets its input entry in the transaction that stores the request, so it keeps the place where it was sent. What happens later changes that entry and never adds a second one: a turn that takes it sets `inputBatchId`, a hand-over sets `delivery`. A message that was proven unsent stays waiting, a message answered without a turn becomes `delivered` with its `reply` entry after it, and a message that still waits stays as long as its request is retained. The seven days of an input entry count from when the message was taken, not from when it was sent. An announcement, a result notice and a timeout notice have no place until they are handed over.
- `includeWaiting: true` also returns messages that still wait, with `delivery: "pending"`. That a request was acknowledged in the inbox does not end its wait. A message withdrawn before it was handed over also keeps `pending`, and its `messageState` has the reason `withdrawn`; `limit` and the cursor count them like every entry. Such an entry is never an answer: it has no acknowledgement keys and is not unread. With this input, every message whose request is retained also has `sentAtMs`, `messageState` as in [message state](request-response-v1.md#message-state), and `keepReply` (`pending`, `kept`, `notKept` or `removed`) when its sender asked to keep the reply. A Core without this input refuses it with `API_INPUT_INVALID`; a client then reads without it.
- `responses` contains the canonical recent-final items referenced by this page. Final entries have `availability: "retained" | "unavailable"`. An unavailable final has no body, and gets a coverage caption. Every retained final participates in this stream, including replies unassociated with a person's input. The existing `responses.recent` operation and numeric cursor keep their meanings; its items additionally gain optional `inputBatchId`.
- Explicit `tmt reply` has `kind: "reply"`, `requestId`, `availability`, and the same bounded `text/truncated/originalBytes` body fields. It is deduped by requestId, independently of any separately emitted provider final. No content comparison is performed. The original request relationship remains authoritative; no provider-final answer is substituted for a submitted reply.
- `failure` exists only for a capture failure Core actually recorded, not inferred from absence. Codes are bounded `worker_error | budget_timeout | storage_error`; the UI caption is the agreed `✕ reply not captured · see the agent's pane`. A total storage failure may prevent even this projection; the API then reports unavailable through its existing error path. Core initialization provisions a separate SQLite hook queue; hooks never create it or change its journal mode. With a compatible queue, Stop first durably appends there. A verified text-bearing end refused as `NoAdmittedStart` or `NotApplicable` writes this caption as `worker_error` in its recorded batch, unless exact replay of retained full text is proven; queued and direct capture share that disposition. The event-id receipt and failure commit atomically, so replaying one event adds nothing and two distinct misses in one batch have distinct entry IDs and both render. Failure placement never changes newer activity or passthrough state, and requires the recorded identity/binding fence. A verified text-bearing refused end without a recorded batch instead writes an unbatched `worker_error` entry, with no `inputBatchId`, after rechecking the active identity and exact running binding, provider/session and process incarnation under the capture writer. An unbatched failure claims no input or request association; Ops and other clients must not attach it to a nearby prompt. Event-ID replay is the only deduplication for these unassociated entries; text from another batch proves nothing. A newer prompt supplies no correlation and its activity, batch, requests and passthrough stay untouched; a replacement binding/session/process or retired identity cannot authorize this projection. A missing previously recorded batch never falls back to unbatched placement. Direct capture treats the absence of a batch at preparation as an exact coordinate too: it cannot adopt a batch opened by a newer prompt. Confirmed unpublished text reuses the corresponding recorded-batch or unbatched authority and event fence with `storage_error` or `budget_timeout`; an unpublished provisional locator never creates a batch for a diagnostic. An append error gets bounded exact-event queue/receipt readback; unavailable evidence stays unknown and never authorizes replay or a terminal failure receipt. Accepted queue work stays pending after worker startup failure, with retained bounded startup diagnostics and existing finite recovery; it is never a false failure caption. There is no new pending-chat projection. An otherwise compatible Core store with a missing or incompatible queue keeps the existing bounded direct-capture path and its diagnostics. A finite detached flusher commits capture plus an event-id receipt atomically, then acknowledges the queue entry. Replaying the same event id is a no-op; distinct continuations keep their finals. The final belongs to the input batch verified at enqueue, even after a newer prompt or rebind; delayed ingestion leaves newer activity and turn state untouched. Replaying the same event ID remains a no-op even after its body expires. A different event's ordinary Stop dedupes only exact text in that recorded batch when neither final was truncated and the candidate body is still readable at the capture transaction's clock. An expired-but-unpruned body cannot suppress a different event. A different final is retained there even if its prompt boundary was missed; if either side was truncated, equality is unprovable and the final is kept. For a turn already active before this rule, a Stop with no existing batch records a provisional id that ingestion creates; queued Stops for that turn share it. A retired identity or a missing previously recorded batch refuses with a durable ingestion failure receipt. Timeline reads never drain the queue.
- `coverage`/`capture` retain their existing explicit incomplete-history and capture-off meanings. The page contains at most 50 entries and at most 50 referenced final bodies; every inline body has the 16 KiB projection cap. Stored links follow existing request/response retention and scrubbing. No past timeline is manufactured from timestamps for legacy data; legacy finals remain readable as unbatched finals.
- Captured-send projections also gain optional `inputBatchId`; the existing `answer.responseId`, first-answer copy, and recent-final `requestId` are unchanged. The first final remains the initial input's answer. For example, committed order can be a person's input, its final, another sender's Digest input, then a continued final.

For painted-answer acknowledgement, every `kind: "final"` or `kind: "reply"` timeline entry gains:

```json
{
  "acknowledgements": [
    { "identityId": "<originator UUID>", "requestId": "<request id>", "revision": 7 }
  ],
  "acknowledgementsTruncated": false
}
```

- The array has **0–50** keys, in stable request-id order. `acknowledgementsTruncated` is true exactly when more retained keys exist. Capture never fails or drops a final because more than 50 inputs folded. A 51-input regression must keep the answer for all 51, project 50 keys and true. There is **no new acknowledgement-read operation**.
- `final` keys come from the originator attention revisions raised when that final settles its bound passthrough captures. `reply` keys come from the originator revisions raised by the explicit submitted reply. They are frozen in the same transaction that produces that body; reading the timeline never substitutes a request's later revision. Inputs and failure captions are not reply bodies and have no acknowledgement keys.
- Ops acknowledges only the viewer's keys for **painted reply bodies**, through the existing `requests.ack` batches of at most 50. A conflict stays unread. The existing explicit **Mark read** flow covers any extra keys when truncated; painting must not claim those unseen keys were acknowledged.
- Attribution prefers these explicit keys. When the array is empty, or is truncated without a key for the viewer, attribution is unknown and Ops may use the same-batch preceding input group as fallback; page-start without that context stays normal/unattributed. This is the agreed display rule, not a Core inference from time or content.
- Input `sender.identityId` equal to the viewer is normal; another identity, or a job, is muted `from <name>`; `{}` without a `job` means `sender not known` and stays normal, because it can be the person's own shell.
- A `reply` is headed with whoever sent the message that it settles, and is muted when that is not the viewer. A `final` with the same text as such a reply in its batch is the same answer and is treated like it. Any other `final` is text for the person and is normal, whoever started the turn: when only others did, its title says `after <names>` and no recipient. A viewer's filter may leave out messages between others with their replies, but never such a final: Ops shows it as one row that opens. It folds nothing whose askers are unknown.
- An input with `delivery: "uncertain"` renders `◌ delivery uncertain`. Local pending sends reconcile by requestId only once a timeline input exists.

## Working state

**Operation:** `working.read`, answered only inside [`tmt api --session`](#persistent-session).
A one-shot request with valid input gets `WORKING_SESSION_ONLY`. Remote and Pages never forward it.
Input: `{identityIds, since?}`. `identityIds` holds 1–16 canonical UUIDs; `since` maps an identity
UUID to the `token` an earlier answer gave it. Unknown fields are invalid.

The answer reports, for each identity, what its agent is doing now (#8040). Core derives it on
demand from the transcript that the usage sampler reads, through the same driver seam, locator and
usage consent. It holds the result only in the session process's memory. Nothing is written to
storage, logs, notices or Digest. Closing the session discards it, and the change cursors do not move.

```json
{
  "identities": [
    {
      "identityId": "<UUID>",
      "available": true,
      "token": "1.4",
      "reset": false,
      "items": [
        {
          "itemId": "<opaque>",
          "inputBatchId": "<batch>",
          "turnBatchIds": ["<batch>"],
          "atMs": 1797522820112,
          "text": "Checking the test first.",
          "truncated": false
        }
      ],
      "dropped": false,
      "tool": { "name": "Bash", "label": "go test ./internal/ops", "startedAtMs": 1797522821668 }
    }
  ]
}
```

- `available: false` carries `reason`: `no_binding` (no eligible running binding), `unsupported`
  (the driver has no working reader) or `unavailable` (no consent, or no readable transcript). It is
  an answer, never a fault.
- `items` are preamble: text the agent wrote before its final answer, oldest first, newer than `since`.
  With `reset: true` they are every held item, and the caller replaces what it held for that identity.
  An item has at most 2,048 UTF-8 bytes and is cut on a scalar boundary with `truncated`. An identity
  holds at most 64 items and 32 KiB; `dropped` says older items left. `inputBatchId` is the
  [timeline](#ordered-captured-conversation) batch that was current when the item was written, also for
  a turn that nobody read while it ran; without it, the item's turn is unknown. A message that joins a
  running turn begins its own batch: `turnBatchIds` are all batches that the turn had by then, oldest
  first. It is omitted when the turn began before what this session read of the transcript. `atMs` is when
  the provider wrote the item, omitted when its transcript does not say: a client places an item by it.
- `tool` is the main agent's running tool or `null`: `name` (at most 64 bytes), an optional `label`,
  and `startedAtMs` from the transcript. The label is the only text derived from tool arguments.
  For a shell it is up to three leading words, stopping before assignments, expansions, quotes,
  redirections and credential-flag values. For a file it is the base name, for a URL the host, and
  for MCP `server.tool`. There is none for other tools, and none when anything looks like a token.
  The label is at most 48 bytes.
- Not every item is preamble. A Codex reasoning summary is an item, and the item with the text
  `◇ Context compacted` marks where the provider compacted its context. A Codex message without a
  phase is an item only when a tool follows it; until then it is the `draft`.
- `draft`, omitted when empty, is the newest text that no tool has followed yet. It may still be the
  final answer, so it is never an item at the same time. It has the byte limit of an item, no
  truncation mark, and does not advance `token`: every answer carries the current one.
- `steps`, omitted at zero, counts the tools that the turn's main agent started, as far as the
  reader saw the turn.
- One call reads at most 256 KiB per transcript and 1 MiB in all, within 250 ms. A first read, or a
  replaced or shrunk transcript, looks back at most 256 KiB, so after a new session only preamble
  in that window returns.

## Live terminal menus

`pane.glance` reads the visible screen of a bound identity by canonical UUID.
It returns `identityId`, `answerable`, `phase` (empty, `working`, `compacting`
or `menu`), optional `status`, optional `mark` and optional `menu`. While an agent works,
`mark` is an opaque value that changes when the screen shows new output; its timers and
footer do not change it. `asks` is `sign-in` or `trust` while no conversation is recorded and the
screen asks the person to sign in or to trust the folder; it is absent when it asks neither or
cannot be told. A menu contains `id`,
`state`, `title`, optional `tabs`, `body`, `options` and `hint`. Each option has
a label and optional description, cursor, check state or text-input flag.
`cut` is true when `title`, `body` and the options may not be the whole
request: its start is not on the visible screen or cannot be told, or text
was dropped or shortened. It is absent otherwise. A client must not offer
to allow such a request; it names the terminal as the place to read it.
For scoped permissions, `scope` is `picker` for scope selection, `decision`
for the field and buttons, or `terminal` for manual review only.

Treat displayed text as untrusted. Only an explicit user action on a
reviewed menu may invoke `pane.choose`. Supply the same identity and
menu state, and a zero-based option with text only for a text option.
Alternatively, `cancel: true` sends Escape only when the menu offers it.
Scope selection and final approval require separate actions. Review
persistent permission and approval choices before confirming. Never
guess the controls of a partial or unfamiliar permission dialog.

Core checks the binding, menu state and cursor before submission on
tmux or the built-in PTY. A changed menu may return `FORM_CLOSED`.
Unsupported hosts and terminal-only menus return
`FORM_DELIVERY_UNSUPPORTED`. The result contains `delivered: true` and
the next glance when the screen changes. This observes a screen
transition only. It does not establish tool execution or record a
provider form answer. On uncertain delivery, inspect the terminal and
do not repeat a submission. The state token is for correlation only.
The recorded [provider forms](#provider-forms) API retains its own
version, host and permission restrictions.

## Pane screen

`pane.screen` reads one exact identity's current visible pane screen, for a
read-only live view. Input is `{identityId}`: a required canonical identity UUID.
Names, other fields and envelope originator attribution are not accepted and are
`API_INPUT_INVALID`. The resource is `{identityId, host, format, text}`:

- `host` is the pane's host token: `tmux`, or an external host's name.
- `format` is `ansi` for tmux, whose `text` keeps the screen's SGR attributes as
  escape sequences, and `plain` for an external host, whose driver answers plain
  text. Only the visible screen is read, with no scrollback, so the text has at
  most the pane's height in lines.
- `text` is at most 1,048,576 UTF-8 bytes. A larger screen fails whole; the
  operation never returns a clipped screen.

Core checks the identity's recorded binding against fresh host evidence before
the read, without requiring a live agent runtime: a pane whose agent has ended can
still be read. A read never refreshes session state, wakes the identity or sends
input to the pane. Each host read is bounded (tmux one second, an external driver
its capture deadline), and there is no daemon, stream or change notification:
`changes.cursor` does not move when a screen changes. A caller polls only while its
view is visible and keeps its last frame across a failed read.

Errors use the existing envelope with exit 1. `NAME_NOT_FOUND` is an unknown or
retired UUID. `PANE_NOT_FOUND` is an identity with no recorded pane, or whose
recorded pane is gone. `API_UNAVAILABLE` is host evidence that is unknown or does not
match the binding, a host or driver that cannot be read within its bound, or a
screen over the byte cap.

The screen is pane output, never correlated to a request, never a reply or a
completion or readiness signal, and never satisfies `talk` or releases its waiter.
It is not stored, logged or copied into notices, Digest or exchange bodies. A
consumer treats it as untrusted data and draws only its SGR attributes. Callers read `capabilities` first. If `pane.screen` is absent,
or an older Core answers the unknown operation with `API_INPUT_INVALID`, the view
is unavailable, with no `tmt check` or private-storage fallback.
[Shared vectors](pane-screen-v1.json) pin the request, both resource formats, the
errors and the byte cap.

## Terminal stream

`terminal.stream` answers where one built-in-host member's
[terminal stream](terminal-stream-v1.md) is, for a view such as the Ops member frame.
Input is `{identityId}`: a required canonical identity UUID; names, other fields and
envelope originator attribution are `API_INPUT_INVALID`. The resource is
`{identityId, host, socket, pane, paused}`: `host` is `pty`, `socket` the absolute path of
the member's Unix socket and `pane` its pane ID. The path layout is not part of the contract:
a client connects to the `socket` it is given. `paused` is `true` while the member is
stopped by job control (Ctrl-Z, `SIGSTOP`), as its supervisor last observed it (within
about 200 ms); a supervisor from before this field reports `false`. Ctrl-Z typed into the
stream is passed to the terminal like any key. Two keys are present only in their state.
`ended` is `{code}` or `{signal}`: the member's program ended and nothing runs on its kept
terminal. `foreground` is `"shell"` while a login shell runs there: a relaunched one, or the
shell that an agent started in it has left again.

Core checks the identity's recorded binding against fresh host evidence first, as
`pane.screen` does, and a read opens no connection, starts or wakes nothing and types
nothing. Access to the socket is unchanged: it is owner-only and local. Errors use the
existing envelope with exit 1. `NAME_NOT_FOUND` is an unknown or retired UUID.
`TERMINAL_STREAM_UNAVAILABLE` is an identity that has no binding, a binding on another
host, or a member whose supervisor is gone. `TERMINAL_SILENT` is a supervisor that is there
and does not answer in time. A member whose program ended keeps its
terminal and binding, so its stream stays available. `API_UNAVAILABLE` is host evidence that
could not be read. Callers read `capabilities` first; if `terminal.stream` is absent the
view is unavailable.

### Resume a paused member

`terminal.resume` takes the same `{identityId}` input and continues a built-in-host
member stopped by job control: its supervisor sends `SIGCONT` to the member's process
group and to the terminal's foreground group when that differs. It answers
`{identityId, resumed: true}`, also for a member that was not paused; `paused` clears
once the supervisor observes the member continue. Core first checks the binding as
`terminal.stream` does (`NAME_NOT_FOUND`, `TERMINAL_STREAM_UNAVAILABLE`). Core asks the supervisor's capabilities
before sending anything: a supervisor started by an older tmt cannot resume and is
`TERMINAL_RESUME_UNSUPPORTED` with the advice to restart the member. A supervisor that
cannot be reached or does not confirm is `API_UNAVAILABLE`; the member may still be paused.

A member on another host is `TERMINAL_RESUME_UNSUPPORTED`. There a shell owns the terminal, so only
`fg` typed by the person in that pane lets the agent go on; Core sends no signal and types nothing.

### Relaunch on a kept terminal

A built-in-host member's terminal belongs to the member, not to one run of its program:
when the program ends, its supervisor keeps the terminal, screen and binding until the
member is closed (`identity.stop` with `close`, `identity.remove`, `tmt rm`), and
`terminal.stream` reports `ended`. `terminal.relaunch` takes `{identityId, kind}` and
starts a program there, under the same binding:

- `resume` and `new` run, inside the terminal, the launcher that `tmt resume -- <id>` and
  `tmt resume --new -- <id>` run in a new supervisor, with the member's original launch
  environment. Its refusals, session selection and learning are `tmt resume`'s own. The
  answer `{identityId, relaunched}` comes once the launch is admitted.
- `shell` runs the user's login shell with `-l` in the member's launch directory: `$SHELL`
  when it names a runnable program, else the shell of the user's account, else `/bin/sh`. It
  is no agent: `foreground` is `"shell"`, the session stays ended, and delivery is refused
  with `MEMBER_ENDED`, as for an ended agent. A person can start the member's agent in that
  shell (`tmt resume`, `tmt run <name> <agent>`, or `tmt this <name>` around one started by
  hand), only for the member whose terminal it is. `foreground` is absent while that agent
  runs, and is `"shell"` again when it ended. A start that fails changes nothing.
  `TERMINAL_SHELL_OLDER` refuses these commands under a supervisor of an older tmt.

Core checks the binding as `terminal.stream` does (`NAME_NOT_FOUND`,
`TERMINAL_STREAM_UNAVAILABLE`), then the supervisor's capabilities before sending
anything. Another host, or a supervisor started by an older tmt (which ends with its
program as before), is `TERMINAL_RELAUNCH_UNSUPPORTED`. A program still running is
`TERMINAL_RELAUNCH_REFUSED` ("the program is still running; exit it first", or "the shell
is still running; exit it first"). A launcher that ends before admitting its launch, such
as a resume refusal or a missing session, is `TERMINAL_RELAUNCH_FAILED` with its exit and
its last lines; the terminal is kept. `TERMINAL_RELAUNCH_UNCONFIRMED` means the supervisor
did not confirm, and a program may have started.

### Reset a terminal

`terminal.reset` takes `{identityId, check?, silent?, seen?}` and ends whatever runs in a
built-in-host member's terminal, so that a start is possible again. The terminal, the
member and all that is recorded for it stay. `check: true` ends nothing. The answer is
`{identityId, reset, silent, shell, running, seen?}`: `running` names the programs that an
end ends, or ended, by their file names, and also what a shell started outside its
terminal, which no end reaches; `shell` says that a shell runs there; `silent` that the
supervisor does not answer. `reset` is `true` once nothing runs, also when nothing ran.
Only a person's own terminal, or the board there, may end something; an agent, or a caller
in doubt, gets `HUMAN_REQUIRED` with the command for the person.

A yes counts only for what the person saw. `check` answers `seen`, opaque names of the
supervisor, the program in the terminal and what that program started, and the end takes
them back. When one runs that is not in `seen`, nothing ends and the answer is
`TERMINAL_CHANGED`: check and ask again. Fewer is no change. An end without `seen` is
`API_INPUT_INVALID`.

Core sends signals only to the supervisor's own child and its terminal's jobs, each proven
by process number and start time: a hangup, then a kill for one that stays. When the
supervisor does not answer, nothing ends without `silent: true` (`TERMINAL_SILENT`); with
it Core ends the proven supervisor too, and the next start opens a new terminal. One that
answers after all keeps its terminal, and only what runs in it ends. A computer too busy
to tell which processes run there is not a silent supervisor: after 10 s the answer is
`TERMINAL_RESET_UNCONFIRMED`, and nothing was ended.

`check` and `silent` together are `API_INPUT_INVALID`. `TERMINAL_RESET_REFUSED` is another
start under way, or a caller inside that terminal. Otherwise `TERMINAL_RESET_UNCONFIRMED`
means that something may still run there. The binding is checked as for `terminal.stream`.

By command, `tmt restart <name>` and `tmt resume <name>` end an idle shell on that
terminal by themselves. Idle means: in the foreground and without any child, also none in
the background, paused or on another terminal. Otherwise the command names what runs and
asks a person on their own terminal, and asks again when something else runs there by the
time of the yes. An agent, a script and `--json` are refused, with `TERMINAL_BUSY` or, for
a silent supervisor, `TERMINAL_SILENT`, and with the command for the person; no option
says yes for them. When it cannot be read what runs there, everybody gets
`TERMINAL_UNREADABLE` and nothing ends. A suspended agent gets TERM, then goes on, and
gets TERM once more when it still runs after 1 s. The
[restart command](identity-status-v1.md#member-operation) answers a failure that it sees
before it returns; later progress is the member's `operation`.

### Relaunch after the terminal is gone

When fresh host evidence shows that a built-in-host member's supervisor is gone, as after
a reboot, `terminal.relaunch` opens a new built-in terminal for it instead. The first read
that reconciles after a reboot drops such a binding, so an identity with no binding takes
this path too. The built-in capture is then the record that it ran on the built-in host. A
mismatched or unknown answer stays `TERMINAL_STREAM_UNAVAILABLE`, so nothing starts beside
a member that may still run. A binding on another host stays
`TERMINAL_RELAUNCH_UNSUPPORTED`. An offline member that the capture lists comes back on the
built-in host, even if it last ran on another host, and a session still live elsewhere
makes the inner `tmt resume` refuse.

- `resume` and `new` start a new supervisor running what `tmt resume --host pty -- <id>`
  (with `--new` for `new`) runs, so its refusals, session selection and learning are that
  command's own. The answer `{identityId, relaunched}` comes once the launch is admitted.
- The program starts in the member's folder as the built-in
  [workspace capture](workspace-v1.md#built-in-host-snapshots) recorded it: the protected baseline's entry,
  else the newest generation that names the member with a folder. When capture is off,
  no entry names the member with a folder, or that folder no longer exists, the answer is
  `TERMINAL_RELAUNCH_REFUSED` and nothing starts. Core never picks another folder,
  because the provider finds its session by folder.
- The environment is the caller's, as when the caller runs `tmt resume` itself. The
  original launch environment ended with the old supervisor.
- `shell` is `TERMINAL_RELAUNCH_UNSUPPORTED`, since a shell needs the member's binding.
  Resume the member or start a new session first.

A launcher that ends before admitting its launch is `TERMINAL_RELAUNCH_FAILED` with its
exit and last lines, and no terminal is kept. A supervisor that could not start is also
`TERMINAL_RELAUNCH_FAILED`, and one that did not confirm is `TERMINAL_RELAUNCH_UNCONFIRMED`.
Two calls at once may both find the supervisor gone: the second launcher finds the first's
live binding and refuses, as `tmt resume` does, so the second call is
`TERMINAL_RELAUNCH_FAILED`.

### Shell command

`shell.run` executes a user-submitted command once on this machine, in the current
working directory of the exact live member. Input is `{identityId, command}`; the
canonical member UUID is required. The command uses the same script admission as
`terminal.run` and runs as the single `-c` argument, after CRLF becomes LF. The caller cannot supply a directory,
shell or argument vector. Core resolves the bound member and its current cwd from
fresh local host evidence; stale, unknown, remote or unavailable evidence refuses
before starting rather than falling back to another directory.

The user's absolute `$SHELL` is invoked as `$SHELL -c <command>`, falling back to
`/bin/sh` only if `SHELL` is unset or not absolute. The child inherits the board's
environment except `TMUX` and `TMUX_PANE`; stdin is `/dev/null` and no TTY is
attached. It runs in an owned process group with a 120-second deadline and a 64 KiB
combined stdout/stderr capture budget. On deadline or output overflow the owner
kills the group and reaps it. Output is decoded as lossy UTF-8 and returned as
`{identityId, cwd, stdout, stderr, exitCode, signal, timedOut, truncated}`; exit
code and signal are null when unavailable. A timeout or overflow is explicitly
marked and captured output is partial. A refusal before spawn is distinct from
`SHELL_RUN_UNCONFIRMED`, which means execution started but its result or cleanup
could not be confirmed. For a framed `tmt api --session` request, the caller keeps
the request pipe open for the duration of `shell.run`; hangup or EOF cancels it,
including when the caller exits, execs, or crashes. `SIGTERM` also asks the owner
to cancel: it kills and reaps the
shell group and returns `SHELL_RUN_CANCELLED`, with no output promise. An Ops caller
allows up to two seconds for clean cancellation before forcibly terminating the API
process; forced termination is unconfirmed because the shell is in a separate group
and may remain outside Core's reach. If a reload inherits the request pipe despite
these guards, Core still enforces its 120-second deadline and reaps the group.
An uncertain call is never retried automatically.
This is a local API operation; it grants no Remote scope or operation.

### Standalone command results

The capability-advertised `terminal.command.*` and `terminal.saved.*` operations run an
explicit local command and optionally retain its result. They grant no Remote scope,
create no member, binding, provider session or restore candidate, and never edit room
membership. A kept result owns its own terminal UUID.

| Operation                  | Input                                          | Result                                                                                                                              |
| -------------------------- | ---------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `terminal.command.target`  | `identityId`                                   | Fresh, local `cwd`, `bindingId` and `paneIncarnation`. See [Standalone command results](#standalone-command-results).               |
| `terminal.command.run`     | `target, command where applicable, stream?`    | Session-owned bounded result and `runId`. See [Standalone command results](#standalone-command-results).                            |
| `terminal.command.keep`    | `runId, replyTag?`                             | Keep that session’s result, returning saved metadata. See [Standalone command results](#standalone-command-results).                |
| `terminal.saved.list`      | `{}`                                           | Up to 64 results, metadata only. See [Standalone command results](#standalone-command-results).                                     |
| `terminal.saved.get`       | `terminalId`                                   | Saved metadata and the two output streams. See [Standalone command results](#standalone-command-results).                           |
| `terminal.saved.move`      | `terminalId, expectedRevision, placement`      | Revision-guarded saved metadata. See [Standalone command results](#standalone-command-results).                                     |
| `terminal.saved.openShell` | `terminalId, expectedRevision`                 | Exact saved shell `shellId`, `socket`, `cwd` and current `revision`. See [Standalone command results](#standalone-command-results). |
| `terminal.saved.remove`    | `terminalId, expectedRevision, optional force` | `{removed: true}` after proof the saved shell is closed. See [Standalone command results](#standalone-command-results).             |

- `terminal.command.target {identityId}` observes the exact bound local member. The
  result is `{cwd, bindingId, paneIncarnation}`. Unknown or remote targets refuse.
  `terminal.command.run` takes `target` and, for Local or member targets, the exact
  user-confirmed `command` script (the `terminal.run` admission; one `-c` argument). A local target is `{kind:"local", cwd}` with an
  absolute, existing cwd. A member target is
  `{kind:"member", identityId, roomId?, cwd, bindingId, paneIncarnation}`.
  Core re-observes all member launch evidence before spawn and refuses drift. A rerun target
  `{kind:"saved", terminalId, expectedRevision}` uses the saved command and cwd with no
  replacement command field. No target failure falls back to another directory.
- Run takes one dedicated framed session with stdin as its lifeline. It shares the
  [shell command](#shell-command) admission, execution and bounds. Successful cleanup on
  Stop or lifeline loss cancels the run without a keepable result. On Stop, the caller
  closes stdin and allows up to two seconds for the final frame and clean API exit.
  Cancellation is confirmed only by a `SHELL_RUN_CANCELLED` frame and a clean exit.
  Without that proof, a pending outcome stays unconfirmed. A completed result that
  races Stop remains complete, but cannot be kept once its staging session has closed.
  A confirmed timeout or truncated capture can return partial output with its bound flag and a null exit and
  signal. An unconfirmed result cannot be kept or automatically retried. The final response
  contains `runId`, command, cwd, start and end milliseconds, stdout, stderr, exit code,
  signal, timeout and truncation. A command attempt can use its session once.
- A caller may set `stream: true` only when `capabilities.session.terminalCommandOutput`
  is true. Omitted or false preserves one response. An opted-in run can send
  `{"commandOutput":{"sequence":0,"stream":"stdout","text":"…"}}` frames before the
  ordinary final response or fault. Sequence numbers start at zero and advance by one.
  Stream is `stdout` or `stderr`. Each pipe keeps byte order, with the two streams
  interleaved in capture order. Text is UTF-8 for display, with terminal sequences and
  control characters stripped across capture boundaries. Final and stored output retain
  their capture and encoding contract. Up to 4 KiB of text per frame and 256 KiB of progress text
  overall follow from the single 64 KiB raw capture cap and tab expansion.
- The dedicated session emits no unrelated frames during Run. The reader must
  consume frames to make progress. Back-pressure shares the original 120-second
  run deadline and stdin lifeline. Failed publication closes the session after
  process cleanup. Progress is ephemeral and cannot establish completion, enable
  Keep or confirm Stop. EOF without a valid final, a missing sequence number, an
  oversized frame or extra output observed at the final boundary is a failed
  exchange. A caller on an older Core can still request the single final response.
- `terminal.command.keep {runId}` on the same session writes Core's own staged result.
  Repeating Keep for that run returns the same receipt without another write or launch.
  After a streamed run, send an unsigned integer `replyTag` that is unique within the
  session. A framed Keep with this tag returns `{"keepReply":{"replyTag":1,"resource":…}}`
  around its usual resource or fault. Require that exact tag and shape before accepting
  the result. A delayed Run frame arriving after Keep was sent cannot count as its reply.
  Close an exchange that receives an unexpected frame. Reconcile the saved list before
  retrying an unconfirmed Keep. An untagged Keep retains the original response shape.
  Closing the session releases an unkept result. A rerun replaces the prior output only at
  its expected revision. Core retains up to 64 rows per data root with up to 64 KiB of
  combined raw output per row, enforced within the write. List returns metadata ordered
  by newest completion and terminal ID. Get returns just the named row's output with its
  metadata. Output text uses the same lossy UTF-8 projection as `shell.run`.
- List and Get report placement against current room and identity records. Move takes `placement` of
  `{kind:"local"}`, `{kind:"room", roomId}` or `{kind:"member", identityId, roomId?}`,
  with the row UUID and expected revision. Core checks current references before writing.
  On first Keep, a still-present confirmed member appearance may be the display parent.
  A retained live member keeps its display reference after a membership change. The board
  uses the first visible appearance when the recorded appearance no longer exists. A
  retired member falls back to its surviving room, or to Local if there is no room. A
  retired room projects to Local even if its former member remains live. Fallback neither
  writes the stored placement nor changes the command, directory or shell.
- `terminal.saved.openShell` opens or attaches to one independent login shell in the saved
  directory. Its reserved socket and verified supervisor incarnation are separate from the
  output. Use the returned revision for subsequent requests because reserving and
  confirming a shell can advance it. An uncertain start retains its exact reservation
  until Core verifies an attachment or proves that the supervisor is absent.
  A confirmed ended shell permits a fresh explicit open. `terminal.saved.remove` requires
  proof that an attached shell has closed. If its foreground program is busy, Core refuses
  unless the caller explicitly confirms with `force:true` at the same revision. Unknown
  cleanup retains the saved row. A close may finish before a concurrent revision change
  refuses the delete. Refresh then inspect the retained row.

### Terminals under a member

A member on any host (built-in, tmux or Herdr) may own up to 8 extra terminals, each a
login shell (chosen as for `terminal.relaunch`) in the member's launch directory with its own
TMT supervisor and stream. On every host the terminal is that supervisor, never a tmux or
Herdr pane: opening one creates or changes nothing on the host. The launch directory is the
current directory of the member's owner process (below), else `$HOME`; no directory is
stored. A terminal is not an identity, binding or pane of any member:
it never appears in `tmt ls`, discovery or delivery, and `talk` to its id is
`NAME_NOT_FOUND`. Its shell starts without tmux and built-in host locators, approved
hosts' caller variables and agent runtimes' session variables, so a `tmt` run there is
not the member. Nothing about it is stored: its supervisor is the one record of its
owner, so it is not restored after a host restart, and any later process finds it
again with `terminal.list`.

A `tmt run` or `tmt resume` typed there starts its member in a built-in terminal of its own,
and marks the start: the member's row in `tmt ls --json` and `board.members` carries
`startedBeside: {ownerId, atMs}` until an extension settles it. The mark is the identity metadata
entry `member.started-beside`, the compact JSON of that object. An extension that follows from
it (Ops puts the member in the owner's squad) first removes the entry with
`identity.meta.apply`, expecting the exact value it read, and acts only when that applied: one
start counts once, however many boards are open. The mark describes a start; it is no proof
and grants nothing.

- `terminal.open` `{identityId}` answers `{identityId, terminalId, socket, pane,
directory}` once the new supervisor names its owner. `terminalId` and `pane` are
  `term_` and 32 lowercase hex digits. The binding check is `terminal.stream`'s fresh
  presence check on any host (`NAME_NOT_FOUND`, `TERMINAL_STREAM_UNAVAILABLE`). A ninth terminal is
  `TERMINAL_LIMIT`; the count and the start are one step per member, so concurrent
  opens cannot pass 8. `TERMINAL_OPEN_FAILED` means nothing was started.
  `TERMINAL_OPEN_UNCONFIRMED` means the terminal may be running. Its error object
  includes a string `error.terminalId` in the same format when the ID is known.
  Callers use that field rather than the human message. A missing or invalid ID
  leaves the open unconfirmed. List the member's terminals or close a known ID,
  and never open again to retry.
- `terminal.run` `{identityId, terminalId, command}` submits one human-confirmed command
  to an existing extra terminal's shell. It answers `{identityId, terminalId, submitted: true}`
  after the supervisor queues the exact command as paste plus Enter. This confirms submission,
  not execution or exit. The command is a script: nonblank UTF-8, at most 4096 bytes after
  CRLF becomes LF, where LF and TAB are the only control characters and no bidi or hidden
  formatting characters appear; violations are `API_INPUT_INVALID`. Extensions show the entire
  script, every line, verbatim before offering Run; opening a mention is read-only and choosing
  Run is the person's confirmation. A command without LF or TAB is queued as typed. One with
  either runs as one unit: the supervisor writes it to an owner-only file beside its socket and
  queues one line that `eval`s the file's text after removing it, so no line or TAB reaches the
  prompt as typed input and no variable is left in the shell. Only a supervisor whose shell is
  POSIX-compatible offers this; any other, and an older supervisor, refuses such a script with
  `TERMINAL_RUN_UNSUPPORTED` before anything is queued.
  The operation uses the shell's current directory; no cwd, argv or new process is supplied.
  Core checks the member's current binding, then the terminal supervisor compares its recorded
  identity and owner process PID/start against that launch and checks the shell is in the
  foreground immediately before queuing input. The kernel executable path must also match
  the selected shell binary (including the macOS `/bin/sh` selector when known): an
  executable changed by `exec` refuses even if it kept its PID/group. Unknown foreground/image
  evidence or pending input refuses. These checks do not inspect or clear the shell's editable
  command line or distinguish a builtin/multi-call mode that keeps the same executable;
  Run is for a shell prompt with an empty input line.
  Refusals with no submitted input are `TERMINAL_STALE` (different owner/launch),
  `TERMINAL_BUSY` (not an idle foreground shell), `TERMINAL_ENDED`, `TERMINAL_NOT_FOUND`,
  or `TERMINAL_RUN_UNSUPPORTED` (older supervisor; there is no raw-input fallback), plus the
  ordinary member presence errors. `TERMINAL_RUN_UNCONFIRMED` means input may have been queued;
  never retry it automatically. Each explicit call is a new submission, with no replay or
  idempotency guarantee. Opening a new terminal and submitting are separate calls: on any
  unconfirmed open, stop; after a confirmed open, call run once and retain the terminal even
  if run refuses. This local same-user operation grants no Remote/browser execution scope.
- `terminal.list` `{identityId}` answers `{identityId, terminals: [{terminalId,
socket, pane, busy, createdMs, shell?, program?, name?}]}`, oldest first, with the same identity errors. It
  opens no stream and types nothing. All supervisors are asked at once within 500 ms;
  one that does not answer is left out. `busy` means a program other than the shell runs in
  the foreground.
  - The batch form `terminal.list` `{identityIds}` takes 1 to 256 canonical UUIDs; any
    other count or id is the usual input error. It answers `{lists: [{identityId,
terminals}]}` with the same terminal fields, one entry per requested identity that has
    a stored binding; an unknown or unbound id is left out of `lists`. It reads stored
    bindings only and probes no host, and the whole call shares the one 500 ms supervisor
    bound, so a board lists all its members in one call.
  - `shell` is the file name of the shell the terminal started, such as `zsh`.
  - `program` names the foreground job's process group leader, such as `cargo`. It is
    present only while `busy` and readable, and absent while the shell itself holds the
    terminal.
  - Both are untrusted display text that a process can set, never authority. Core drops
    control characters (escape sequences included) and bidirectional overrides and cuts each
    name to 64 bytes on a UTF-8 boundary. An unknown or empty name is left out, and so is
    each name from a terminal started by an earlier tmt that does not report them.
  - `name` is the optional display name assigned with `terminal.rename`. It is omitted
    when unset or when the supervisor predates rename.
- `terminal.rename` `{terminalId, name}` sets the display name of a live extra terminal
  and answers `{terminalId, name}` with the cleaned name. Pass `null` to clear it. The
  answer then contains `name: null`. The same display rules as `shell` and `program`
  apply, including the 64-byte UTF-8 bound. An empty string or a string that cleans
  to nothing is `TERMINAL_NAME_INVALID`. An unknown or ended terminal is
  `TERMINAL_NOT_FOUND`. An older supervisor is `TERMINAL_RENAME_UNSUPPORTED` and
  still lists normally. `API_UNAVAILABLE` means the name could not be confirmed.
  Set and clear are idempotent for the same value and live terminal ID. The name
  is held in supervisor memory for that terminal's lifetime. It survives a board
  restart, disappears on close, and is not stored. Rename sends no terminal input.
- `terminal.read` `{terminalId}` answers `{terminalId, cols, rows, cursor: {row, col},
text}`: the live extra terminal's visible screen, without scrollback, as plain text with
  one line per row and trailing spaces trimmed. If a program uses the alternate screen, that
  screen is read. Core asks the terminal's supervisor for one snapshot and applies it to an
  empty terminal of the snapshot's size, as a stream view does. The read sends `Hello`,
  `Snapshot` and `Detach` only. It never sends `Resize`, `Input` or `TakeSole`, so the
  size and input of anyone viewing the terminal are unchanged. Cell text is untrusted: Core
  drops control, bidirectional and hidden format characters. The snapshot is at most
  1,048,576 bytes, and a larger screen fails whole as `API_UNAVAILABLE`, never as a clipped
  screen. The whole read is bounded by 1 s. An unknown or ended terminal is
  `TERMINAL_NOT_FOUND`. A supervisor that does not answer in time, or drops the reader, is
  `API_UNAVAILABLE`. Any local caller of this API may read; a read needs no identity. A
  message refers to a terminal as `tmt/terminal/<terminalId>`.
- `terminal.close` `{terminalId, force?}` answers `{terminalId, closed: true}` once
  the supervisor hung up its shell and ended. A busy terminal without `force: true` is
  `TERMINAL_BUSY`, and nothing is sent; a caller confirms, then calls again with
  `force`. An unknown or already ended terminal is `TERMINAL_NOT_FOUND`.
  `API_UNAVAILABLE` means the close was not confirmed and the terminal may still run.

A terminal ends with its shell and with its member's owner process: the member
supervisor on the built-in host, and the bound pane's process on tmux or Herdr. That
process's start time is read when the terminal opens. On tmux or Herdr, a start that differs
from the one recorded at binding is `TERMINAL_STREAM_UNAVAILABLE`, and one that cannot be read
is `TERMINAL_OPEN_FAILED`. Its supervisor checks every second that the owner's PID still
exists, and compares its start time when it opens and every 30 s, so a reused PID is gone
too; it closes itself when the owner is gone. A check that cannot observe the owner keeps the
terminal. `identity.stop` with `close`, `identity.remove` and `tmt rm`
also close all of the member's terminals at once within one 5 s bound. A remove with `anyway`
stops nothing and leaves them running, unless `anyway.close` is true; `terminalsLeft` then names them. That close is
advisory: the member action stands, and its answer adds `terminalsLeft`, the ids still
running, only when some are. The stream on a terminal's `socket` is
[terminal stream v1](terminal-stream-v1.md) with the member stream's access rules.

### Terminal sends

`tmt terminal send <tmt/terminal/id> <line>` types one line, then Enter, into a member's extra
terminal (#7184). The sender is the identity bound to the pane the command runs from; there is no
option or envelope field that names it, and without a bound pane the command refuses with
`CALLER_IDENTITY_AMBIGUOUS`. The line is one nonblank line of the `terminal.run` script text with
no LF, CR or TAB (`TERMINAL_SEND_INVALID`); there are no raw keys. Core asks the terminal's
supervisor who owns it; an unknown or ended terminal is `TERMINAL_NOT_FOUND`.

- The owning member and the configured person type directly through the owner's
  `terminal.run` admission and its refusals: `{state: "typed", terminalId}`.
- Any other sender's line is a request from the sender to the configured person, with text
  naming the member, terminal and line. It answers
  `{state: "pending", sendId, terminalId, expiresAtMs}`; `sendId` is that request's id. One sender sends at most one line a second to one
  terminal (`TERMINAL_SEND_RATE`), and at most 3 lines wait on one terminal
  (`TERMINAL_SEND_QUEUE_FULL`); a refusal stores nothing. With no configured person it is
  `TERMINAL_SEND_NO_PERSON`.

Only the person's Allow or Deny answers such a request. An ordinary `tmt reply`, `tmt answer` or
response submission is refused with `TERMINAL_SEND_ANSWER_REQUIRED`. A line nobody answers within
10 minutes expires. Core records the request's final for each outcome, so the sender reads it as an
ordinary result: `Allowed: the line was typed into <member> › <terminal>.`, `Denied: nothing was
typed.`, `Expired: nobody answered within 10 minutes; nothing was typed.`, or `Allowed, but nothing
was typed into <member> › <terminal>: <CODE>.` when typing was refused.

`terminalSends.list` `{}` first settles expired lines, then answers `{sends: [...]}` for every line
still waiting and every line settled in the last 10 minutes, oldest first, so each open card can
show how it ended. Each has `sendId`, `terminalId`, `memberId`, `member`, `senderId`, `sender`,
`line`, `createdAtMs`, `expiresAtMs`, `state` (`pending`; `allowed` while it is typed; then
`typed`, `denied`, `expired` or `failed`), `failure`, `answeredVia` and `settledAtMs` when known,
and `terminal`, the terminal's name or `Terminal N` by its place among the member's live
terminals, when its supervisor still answers as that member.

`terminalSends.answer` `{sendId, allow, via?}` answers one pending, unexpired line once; any other
is `TERMINAL_SEND_NOT_OPEN`. `via` is a label of at most 64 bytes for where the person answered
(Remote sets its device name). Deny settles it at once. Allow rechecks that the terminal still runs
under the member that owned it when the line was sent, then types it through that member's
`terminal.run` admission; a refusal there (`TERMINAL_BUSY`, `TERMINAL_STALE`, `TERMINAL_NOT_FOUND`
and the rest) settles it as `failed` with that code, and nothing was typed. The answer is the
settled send, as in the list, with `state` `typed`, `denied` or `failed`, plus `failure`,
`answeredVia` and `settledAtMs` when known. Core cannot tell which client calls it, as with
`forms.answer`. Request history and `requests.show` carry the same line on the request as
`terminalSend: {terminalId, memberId, line, state, expiresAtMs, settledAtMs, failure?,
answeredVia?}`, where a pending line past its expiry reads `expired`. Changes advance
`changes.cursor`.

### Provider forms

A provider may stop on an interactive form in its terminal: a question, a permission
request or a plan approval. Core records the form from the same consented hooks that
report `session.activity` (#6424). It reads nothing from the screen and never decides
or answers a form.

- **Claude** reports all three. A question comes from `PreToolUse` for `AskUserQuestion`,
  a plan approval from `PreToolUse` for `ExitPlanMode`, and a permission from
  `PermissionRequest` for any other tool (Claude also sends it for its form tools; that
  is the same form, not a second one). Setup and `tmt run` install `PreToolUse` with the matcher
  `AskUserQuestion|ExitPlanMode`, so the hook runs for those tools only. It prints no
  decision, so Claude shows its own form as before. A subagent's form is not reported.
- **A [headless member](headless-agents-v1.md#questions)** has its open questions here as well. They
  come from its runner, not from a hook, and the rules there replace those below.
- **Codex** in a terminal reports no forms until its `PermissionRequest` semantics are settled (#3622).
  It has no hook for a question form.
- **agy** reports question forms only. Questions come from `PreToolUse` for
  `ask_question`, installed with the matcher `ask_question` beside `PostToolUse`. It
  prints `{}` (no decision), so agy shows its own form as before. Permission and plan
  approval are not reported, because agy has no hook for them. Subagent and
  battle-mode forms are not reported.
- **Other drivers** report no forms.

A form is open while the identity's `session.activity` is `waiting` for the same provider
session and the form opened in that waiting period. Any admitted event that ends waiting
closes it, including the provider's own answer, `Stop` and the next prompt. A form also
goes with its binding. Forms changes arrive through `changes.cursor`; re-read `forms.list`.
There is no separate form event.

`forms.list` `{identityId?}` answers `{forms: [...]}`. Each form has these fields:

- `formId` (UUID), `identityId`, `openedMs` and `kind`: `question`, `permission` or
  `planApproval`.
- `questions` for a question form: `text`, optional `header`, `choice` (`single` or
  `multiple`), `options` (`label`, optional `description`) and `freeText`. There are at
  most 4 questions with 8 options each.
- `tool` (`name`, `summary`) for a permission, or `plan` for a plan approval.
- `truncated`: content was cut to the bounds (2 KiB per text, 64 KiB per plan).
- `answerable`: whether a client may send an answer now, and `answerIn`: `client` when it
  may, otherwise `terminal`. A client shows a way to the member's terminal for a
  `terminal` form.

An unknown `identityId` is `NAME_NOT_FOUND`.

A form is `answerable` only when all of these hold:

- it is a question or plan-approval form, not `truncated`, and no answer was sent yet;
- the member's pane is on tmux. A form on the built-in `pty` host or on Herdr is always
  `answerIn: "terminal"`, so a client never offers to answer it there;
- the provider's driver captured the keys for the provider's version, read when its hook
  recorded the form from the provider process's own executable, never by running it. For
  Claude that is a native install's `…/claude/versions/<version>` path; another layout,
  such as an npm install, has no version. Claude Code `2.1.325` is captured today
  (#6424); other providers and versions are answered in the terminal.

`forms.answer` `{formId, answer}` sends the answer. The answer is
`{choices: [[index...], ...], other?: [text|null, ...]}` for a question form (one list per
question, in order, with the text typed as the question's "Other" answer or null), or
`{decision: "allow"|"deny"}` for a plan approval. A single choice takes exactly one
option or an other text; a multiple choice takes options, an other text or both. For
Claude, `allow` approves with edits approved manually (it never switches to auto mode),
and `deny` rejects the plan.

Core marks the form sent before its first key. It then waits up to 5 seconds for the
provider to close the form through an admitted event that ends waiting. It answers
`{formId, delivered: true}` when the form closed. It never reads the screen and never
sends again. The refusals, in order:

- `FORM_NOT_FOUND`: no form has this ID.
- `FORM_CLOSED`: the form was answered, its turn ended, or its pane is gone.
- `FORM_DELIVERY_UNSUPPORTED` for a permission form, which is answered in the terminal
  only.
- `FORM_ANSWER_INVALID`: the answer does not fit the form, or the question form is
  `truncated`.
- `FORM_ANSWER_SENT`: an answer was already sent; check the member's terminal.
- `FORM_DELIVERY_UNSUPPORTED`: the form is not `answerable` for its host or provider
  version; answer it in the terminal. Also when somebody scrolls in the member's tmux
  pane: nothing was typed and the form stays open, so answer again after they have left.
- `FORM_DELIVERY_UNCERTAIN`: the keys were sent, or may have been, but the provider did
  not close the form in time. Check the member's terminal and answer there. Do not resend.

Answering is the user's action from a client. Agents and extensions never call
`forms.answer` on their own. For a form in a terminal Core cannot tell who calls it, as with
receipts.

## Conditional identity rename

`identity.rename` renames one exact active UUID only while its display name equals
`expectedName` byte-for-byte. It accepts `{identityId, expectedName, name}`, with
no originator or unknown fields. `identityId` must be a canonical UUID. `expectedName` is literal, without trimming
or canonicalization; the destination uses existing Core name validation. Malformed fields
or UUIDs are `API_INPUT_INVALID`; an invalid destination is `INVALID_NAME`.

One IMMEDIATE binding transaction checks the active UUID, compares its current
name and applies the rename. It serializes with rename, bind and retirement. UUID,
lifetime, binding and all UUID-keyed state remain unchanged; a changed name consumes
auto-name provenance, as ordinary `identity mv` does. The CLI uses this same
transaction-local rename owner, retaining its name selector and output contract.

Results use exit 0 and one typed resource:

- `{outcome:"applied", identityId, name, changed}` contains the resulting display
  name; `changed:false` is a no-op, leaving timestamps and the change cursor intact.
- `{outcome:"conflict", identityId, name}` contains the current display name from
  the transaction's snapshot. No write occurs; refresh before submitting again.
- `{outcome:"not-found", identityId}` means unknown or retired. It never resolves
  a display name or a same-name successor, even if that name is UUID-shaped.

Renaming the identity that is marked as the user also changes `user.name`, so only
the user can do it, from their own terminal. An agent, or a caller Core cannot tell,
gets `HUMAN_REQUIRED` and nothing changes; `tmt mv` follows the same rule.

A destination held by another active identity returns `NAME_ALREADY_ACTIVE`
(exit 1, the ordinary API fault envelope), with no mutation. The CLI preserves its
existing exit 5 collision and exit 3 `NAME_NOT_FOUND` behavior. Unconfirmed storage
failures return `API_UNAVAILABLE`; inspect current state before retrying. Pane
markers are cosmetic UUID-bound records: their old display name grants no routing
or lifetime authority. The CLI retains its best-effort post-commit refresh; the
API rename needs no host process or endpoint observation.

## Verified stop and identity remove

`identity.stop` and `identity.remove` act on one exact active UUID only while its
display name equals `expectedName` byte-for-byte, with the same name guard as
[`identity.rename`](#conditional-identity-rename): no originator, no unknown fields,
and malformed input is `API_INPUT_INVALID`. A changed name is
`{outcome:"conflict", identityId, name}` with the current name; an unknown or retired
UUID is `{outcome:"not-found", identityId}`. Neither writes anything on those
outcomes. They are the operations behind `tmt stop` and `tmt rm` and share one
implementation with them.

**Stop.** `identity.stop` stops only a private main process proven by PID and
start under a verified pane binding. On tmux and the built-in host, the lifecycle
driver's graceful quit is sent one key at a time, each only after rechecking the
binding and the exact process. tmux then checks the agent leads the pane's
foreground; on the built-in host the member's supervisor makes that check and
types the key, and it types only Escape, Enter or a short slash command. Claude
uses Escape, `/exit`, then Enter. Codex uses `/quit` and Enter.
After up to 10 s to exit, Core rechecks ownership and sends one TERM if the
agent is still running. After another 10 s, it rechecks again before sending one
KILL to the same incarnation, then observes exit for up to 3 s. Before each action
Core compares what proves the agent: binding, terminal, process with its start and
launcher. Activity, usage, transitions and another conversation that the agent's own
hooks report meanwhile are no change. A suspended agent gets no keys: TERM comes with a continue,
TERM again after 1 s, then KILL. A program that TMT started and that recorded no conversation (a plain
program, or an agent still at its sign-in) is proven by its live launcher in the
member's terminal; it gets no keys, and a plain program gets a hangup before TERM.
`remove: true` removes the member right after the stop in the same call, as `identity.remove`
does and with its result; a caller that goes away in between leaves no half-done delete. When both
fail, the fault is the stop's, with the remove's `agent`. A shell in which programs run is refused with
their names in `programs`, also a shell that a person opened in the built-in terminal of an ended
member, a shell in the pane of [another host](driver-protocol-v1.md#close) that `close` would close, with
the agent ended or beside a running one, and also when only the remove would end them; then nothing is
stopped or removed. The refusal's `seen`, sent back, lets exactly those end (a
person only, like `now`); a program that started since is refused again.
`check: true` changes nothing and answers `running` with the recorded `agent`, or `not-running`.
With that `agent` in a later stop, another binding, process or start of the process is `conflict`.
`now` and `seen` need it: a yes is always about one agent.
`now: true` skips the keys and starts at TERM, with 3 s before KILL; only a person's own
terminal, or the board there, may ask for it, and anyone else gets `HUMAN_REQUIRED`.
Allow the whole call at least 60 s: a shorter limit can end Core between two actions. Without a safe
quit input path (third-party hosts, a built-in supervisor from before this
control, or a driver without quit), Core starts at TERM. Failed proof refuses the action without retry. The binding
and remembered session stay, so `tmt resume` works afterwards. A stopped
built-in member is no longer restored by default. Success,
`{outcome, identityId, name}`, means the agent is proven not running:

- `stopped`: it was running and its exit was confirmed.
- `already-ended`: the recorded process had already ended; nothing was signalled.
- `not-running`: the identity has no binding; nothing was signalled and `pane` is absent.

With `close: true`, after the agent is proven not running, Core asks the member's
host to close the pane only if TMT opened it: tmux reads its `openedByTmt` mark, the
built-in host ends the program, and another host goes through its driver's
lifecycle. `pane` is `closed`, `gone` (already closed), or `kept` with `paneReason`,
Core's sentence for why the pane stayed open (TMT did not open it, the host cannot
tell or cannot close panes, TMT cannot tell what runs in it, a program began in it while
the agent stopped, or the close failed). `kept` is still success: the agent
has stopped. `tmt stop --close` reports the same case as its `PANE_NOT_CLOSED` exit.
On every host, `close` also closes the member's
[extra terminals](#terminals-under-a-member); `terminalsLeft` lists any still running.

**Every `identity.stop` fault means the agent may still be running.** It uses the
ordinary fault envelope plus `signalled` (bool): whether a TERM or KILL was, or may have
been, sent. A stop fault never proves the agent ended, so a caller does not treat
it as permission to delete; it may still call `identity.remove`, whose own check
refuses `AGENT_RUNNING` while a recorded agent is alive or unproven (a hand-bound
pane with no recorded agent removes).

**Remove.** `identity.remove` deletes the identity exactly as `tmt rm` does (its
role and preamble go; exchanges are retained) and needs no Saved-identity force: the caller's own
confirmation is the consent. It refuses `AGENT_RUNNING`, changing and signalling
nothing, while the identity's recorded agent process is alive or not proven ended, or
none is recorded and its host does not answer. While programs run in a shell that it would close, it
refuses with `programs` like a stop; a person agrees to their end through `identity.stop` with `close`,
`remove` and `seen`. When the terminal of an ended member does not answer, a remove can neither end nor
keep such programs: it refuses with `AGENT_RUNNING`, `programs` and `agent`, and `anyway` leaves them running. A terminal
that no longer names the member is not closed: the result then has `pane: "kept"` with `paneReason`:

| Binding              | Recorded agent process (PID and start) | Removed             |
| -------------------- | -------------------------------------- | ------------------- |
| none                 | none                                   | yes                 |
| any state            | proven gone                            | yes                 |
| any state            | alive, suspended or unobservable       | no: `AGENT_RUNNING` |
| host answers         | none recorded (a hand-bound pane)      | yes                 |
| host does not answer | none recorded                          | no: `AGENT_RUNNING` |

That fault carries `agent`: `{bindingId, host, pane, process?, processStart?}`, what may still run and
where. A person can then decide: `anyway` with that `bindingId`, `process` and `processStart` removes
the member without the proof and signals no process. The result repeats `agent`, for it may still run,
and TMT no longer controls it. `anyway.close: true`, for a built-in member, first ends what runs in its
terminal through its own supervisor; nothing is removed unless that terminal closed.
Only a person's own terminal, or the board there, may use `anyway`; anyone else, or a caller in
doubt, gets `HUMAN_REQUIRED`. Another binding or process than the one named is
`IDENTITY_CONFLICT`, and a start or restart under way is `MEMBER_STARTING`; neither removes
anything. A removed member is off every restore list, and a start that comes late finds no
identity to run for. On a terminal, `tmt rm` asks a person the same question.

The delete rechecks the name and the captured binding in one IMMEDIATE binding
transaction. If the launcher recorded the exit of the same proven-gone child
during the check, removal accepts that exact end transition. The launch owner
and child must still match by PID and start. Any other binding change returns
`IDENTITY_CONFLICT`, even if a replacement has already exited.
`identity.stop` followed by `identity.remove` is two
calls, not one transaction: what keeps the guarantee is the remove's own recheck
(the liveness rule above plus that transaction), never the order of the calls.

| Operation    | Result                                                                                                                                              | `signalled`     | Agent afterwards  | Caller's next step                                                                                         |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------- | --------------- | ----------------- | ---------------------------------------------------------------------------------------------------------- |
| stop         | `stopped`, `pane` `closed` or `gone`                                                                                                                | —               | not running       | remove                                                                                                     |
| stop         | `stopped`, `pane: kept` with `paneReason`                                                                                                           | —               | not running       | remove; show the reason                                                                                    |
| stop         | `already-ended` or `not-running`                                                                                                                    | —               | not running       | remove                                                                                                     |
| stop, remove | `conflict` or `not-found`                                                                                                                           | —               | unchanged         | refresh; nothing was written                                                                               |
| stop         | `RUNTIME_CONFLICT`: shared server, nested runtime, the pane process, an unverifiable process, a program in the member's shell, or ownership changed | false or true   | may run           | the person quits it in its pane                                                                            |
| stop         | `IDENTITY_CONFLICT`: the member got another agent or terminal before a stop action                                                                  | false or true   | may run           | refresh                                                                                                    |
| stop         | `RESUME_UNAVAILABLE`: no recorded agent session and no TMT launcher                                                                                 | false           | unproven          | remove may follow (its own check decides: a hand-bound pane removes); else the person quits it in its pane |
| stop         | `RESUME_UNSUPPORTED`: driver not registered, or no private main foreground proof                                                                    | false           | may run           | the person quits it in its pane                                                                            |
| stop         | `PROCESS_ERROR`: a stop action or its exit observation failed                                                                                       | false or true   | may run           | the person quits it in its pane                                                                            |
| stop, remove | host or storage faults (`TMUX_PERMISSION_DENIED`, `RECONCILIATION_FAILED`, `API_UNAVAILABLE`)                                                       | false           | unknown           | inspect, then retry                                                                                        |
| remove       | `removed`, with `identityId` and `name`                                                                                                             | —               | —                 | done                                                                                                       |
| remove       | `AGENT_RUNNING`                                                                                                                                     | —               | alive or unproven | stop first; else a person may use `anyway`                                                                 |
| remove       | `RUNTIME_CONFLICT` with `programs`: they run in a shell that the remove would close                                                                 | —               | not running       | a person agrees with `seen` in a stop that also removes                                                    |
| remove       | `PROCESS_ERROR` with `agent`: what runs in the member's shell could not be read                                                                     | —               | not running       | a person may use `anyway`                                                                                  |
| remove       | `IDENTITY_CONFLICT`: the binding changed beyond the same launch’s exit                                                                              | —               | unknown           | refresh                                                                                                    |
| remove       | `MEMBER_STARTING`: `anyway` during a start or restart                                                                                               | —               | starting          | once the start has ended                                                                                   |
| stop, remove | `HUMAN_REQUIRED`: `now` or `anyway`, not from a person                                                                                              | false or absent | unchanged         | the person decides                                                                                         |

Results use exit 0; faults use exit 1 with the ordinary fault envelope.

## Conditional identity metadata

`identity.meta.apply` updates descriptive, untrusted metadata for one exact active
identity UUID. It grants no ownership, availability or prompt authority and does
not promote temporary identities. One key is reserved: `user` with the value `true`
marks an identity as a person, and Digest never holds that identity's messages or
replies ([policy and checklist](#digest-policy-and-checklist)). Any other value, or
a retired identity, marks no one. Only the user can set or remove `user`, from their
own terminal: any other caller gets `HUMAN_REQUIRED` and none of its changes are
applied. `tmt identity meta` and `tmt config set user.name` follow the same rule.
This prevents accidents; it is no boundary against code that already runs as the
user. An unknown or retired UUID is `NAME_NOT_FOUND`;
it never falls back to a display name or a same-name successor. No originator
fields are accepted for this operation.

```json
{
  "version": 1,
  "operation": "identity.meta.apply",
  "input": {
    "identityId": "11111111-1111-4111-8111-111111111111",
    "changes": [
      { "key": "pending", "expect": { "value": "review" }, "then": "remove" },
      { "key": "state", "expect": "absent", "then": { "set": "working" } }
    ]
  }
}
```

`changes` contains 1–64 entries with distinct keys and no unknown fields. Each
entry has exactly `key`, `expect` and `then`. Expectations are `{"value":"exact"}`
(exact string equality, including whitespace), `"absent"` (no row), or `"any"`
(present or absent). Actions are `{"set":"value"}` or `"remove"`; removing an
absent key is a no-op. Object forms keep literal values such as `"absent"`,
`"any"` and `"remove"` unambiguous. Keys use `[a-z][a-z0-9_.-]*`, 1–64 ASCII
bytes. Exact expectations and set values use the existing 1–1024 UTF-8 byte,
nonempty, no-control-character metadata validation. The changes JSON is bounded
by 815,104 bytes. Invalid API fields or changes return `API_INPUT_INVALID`.

One SQLite writer transaction rechecks active UUID membership, checks every
expectation against the same current rows, and only then applies all effects.
Any mismatch writes nothing and returns exit **5** with:

```json
{
  "error": {
    "code": "METADATA_CONFLICT",
    "message": "Metadata expectations did not match current values; no changes were applied.",
    "current": { "pending": null, "state": "blocked" }
  }
}
```

`current` contains every conflicting key, with its current string or `null` when
absent; matching keys are omitted. It is the transaction's conflict snapshot,
not a promise that another writer cannot subsequently change it. A client must
refresh its preview and obtain a fresh submit before overwriting intervening
values. Competing writers with the same exact expectations serialize: one
applies, the other conflicts. `"any"` deliberately permits unconditional writes.
The final metadata set must contain at most 64 entries; a removal and addition
can exchange an entry regardless of list order. An entry-limit refusal is
`IDENTITY_METADATA_INVALID` and writes nothing. A later storage failure rolls
back all effects. Success is `{identityId, changed}`, where `changed` is false
when every action is already satisfied. No-ops and conflicts leave the durable
change cursor unchanged. Existing metadata `set` and `rm` remain unconditional.

The CLI uses the identical changes schema on stdin:
`tmt identity meta apply --identity <name-or-uuid> --json < changes.json`.
Without `--identity`, it uses the existing verified-caller selector. UUID
selection is exact, without display-name fallback. Stdin must be non-terminal
and close within five seconds; invalid input is `IDENTITY_METADATA_INVALID`.
The CLI shares the success/conflict documents and conflict exit 5 with the API.
This mutation sends no notification; callers own any subsequent notification and
must not repeat a confirmed mutation to retry it.

## The person's identity

`user.identity` resolves the identity that stands for the person at this machine,
so a surface sends as the person without recording a name of its own. The name is
the global `user.name` setting, else the OS login name from the account database
(not `$USER`). Core reuses the saved identity with that name or creates it, then
writes the reserved `user` entry as `true` only when the entry is absent; an
existing value, including one that says the identity is not a person, is kept.
The result is `{identityId, name, created}`.

`user.person` is the read-only form for surfaces that only display or count for the
person: it returns `{person:{identityId, name}}` for the identity `user.identity` would
resolve, only when that identity already exists and is marked a person, else
`{person:null}`. It creates, marks and changes nothing, and an unreadable or invalid
name is `null`, not an error.

An identity that has a recorded pane binding and no `user=true` entry is an agent,
and the operation never takes it over. Instead it resolves `<name>-user` and
returns `renamedFrom` with the name that was wanted. When agents hold both names,
or the name cannot be read or is not a valid identity name, the operation returns
`USER_NAME_TAKEN`, `USER_NAME_UNAVAILABLE` or `USER_NAME_INVALID`; each message
names `tmt config set user.name <name>`. Changing `user.name` resolves a new
identity on the next call; the previous identity keeps its `user` entry, so
earlier messages keep their meaning.

The operation takes no sender fields. A caller that is the person's own session
passes the returned `identityId` as the `identity` originator of `dispatch.create`;
the identity is local attribution, not authentication, so a surface calls it only
for sessions already authenticated as the machine's owner.

## Consumption history

`consumption.history` v1 is a storage-only batch read. It accepts 1–32 distinct
canonical `identityIds`, 1–3 distinct `windowsMs` (multiples of 5,000 from 5,000
through 3,600,000, or multiples of 300,000 above that through 2,764,800,000, which
read the [32-day rollup](#five-minute-rollup)), `maxBuckets` (1–720, default 120) and
`includeRetired` (default false) and an optional pinned cut `throughMs`. Other values
or fields return `API_INPUT_INVALID`.
One response carries at most 23,040 buckets: per identity, each window contributes
`min(maxBuckets, windowMs / resolutionMs)` and the sum over identities and windows
is bounded (today's largest request, 32 x 3 x 120, is well inside it). Batch larger
rosters. A retired identity is `{id,found:false}` unless `includeRetired` is true,
which answers it as found with `retired:true` (its name is `references.resolve`'s). The normative shared vector is
[consumption-history-v1.json](consumption-history-v1.json); it includes an open
sample beyond the returned seed, so clients can verify the first live delta.

```json
{
  "version": 1,
  "operation": "consumption.history",
  "input": {
    "identityIds": ["11111111-1111-4111-8111-111111111111"],
    "windowsMs": [60000, 300000, 3600000],
    "maxBuckets": 120
  }
}
```

The result is one SQLite read snapshot. `asOfMs` is core's UTC Unix millisecond
clock at admission; `throughMs` is that time rounded down to 5 seconds, or the
pinned cut below.
`resolutionMs` is 5,000 and `retainedFromMs` is `throughMs - 7,200,000`, clamped
to zero. Only closed buckets in `[retainedFromMs, throughMs)` are included.
The open bucket is excluded. Counter `observedAtMs` records acceptance of new
provider evidence and does not advance on a reread; `lastSampleAtMs` records an
accepted source read, including an unchanged counter. Neither grants a heartbeat
or permission to send input. Clock rollback fails closed rather than inventing
an interval.

**Pinned cut.** A client that must read more than 32 identities in several batches
of one refresh reads the first batch unpinned and passes its `throughMs` back as the
input `throughMs` of the others, so every window of every batch ends at the same
instant instead of at each batch's own read time. The response always carries the cut
it used. Admission refuses with `API_INPUT_INVALID` a pin that is not a non-negative
multiple of 5,000, is later than the read time, or is more than 60 seconds before it:
a pin carries one refresh's cut, and is not a historical query. Everything derived
from the cut follows it, including `retainedFromMs`, the closed buckets and the
5-minute tier's last slot, so the answer equals an unpinned read taken at that
instant; `asOfMs` is still the real read time. The shared vector's `pinned` entry
pins the expectation.

`identities` preserves request order. Unknown or retired UUIDs return
`{id,found:false}`. A found identity additionally returns `reporting`,
`availableFromMs`, `lastSampleAtMs`, `latest` and `windows`, and, while `reporting`
is false, `cause`:

- `reporting` means retained closed history contains a successful normalized
  counter observation. False is unavailable evidence, not a measured zero.
- `cause` says why nothing is being sampled, read from the identity's binding in
  the same snapshot (no provider read). It is present only when `found` is true and
  `reporting` is false. `no_binding`: no active binding (offline or never bound).
  `no_agent`: a bound pane with no admitted agent session (a shell, a plain tmux or
  Herdr pane, or an agent whose start hook never admitted its session). `no_sampler`:
  an admitted running agent session with no foreground owner, so only its Stop hook
  collects (launched outside `tmt run`/`resume`). `idle`: admitted and owned, and the
  bound session's (the exact session and process) last recorded driver activity ended
  before the retained range, so there was no turn to sample. It is read from stored
  activity, never a process probe. `not_sampled`: admitted and owned, with recorded
  activity in the retained range or none recorded at all (absent activity proves
  nothing), but no accepted sample: the usage hook is not installed or consented, the
  foreground wrapper predates sampling (relaunch it through `tmt run`/`resume`), or
  the seat just started. A consumer must tolerate a `cause` it does not know: later
  hosts add values additively. The cause describes the state at the read; it is not
  a prediction and never turns missing evidence into a zero.
- `availableFromMs` is the earliest successful observation time in retained
  closed history, or null. It is not a promise of continuous coverage.
- `latest` is `{driver,session,consumption}` from the last accepted source read
  represented in retained closed history. `consumption` has the public
  `resume.consumption` shape: cumulative `inputTokens`, `outputTokens`,
  `cachedInputTokens`, `epoch`, `sequence`, `observedAtMs`, `complete`, `gap`.
  A failed last read makes `latest` and `lastSampleAtMs` null. This watermark
  excludes newer observations in the open bucket, even when ordinary `ls`
  already exposes them. It is never substituted with a newer live counter.
- Each window is `{windowMs,fromMs,toMs,bucketMs,buckets}` with
  `toMs=throughMs` and `fromMs=max(0,throughMs-windowMs)`. `bucketMs` is
  `ceil((windowMs/5000)/maxBuckets)*5000`; aggregation starts at `fromMs` and
  the final bucket may be shorter. Each window returns at most `maxBuckets`
  buckets, including uncovered intervals.
- Each bucket is `{fromMs,toMs,inputTokens,outputTokens,cachedInputTokens,
coveredMs,complete,gap,discontinuous}`. Token fields are normalized **deltas**,
  attributed to the accepted observation's base bucket, never counters or
  prorated estimates. Cached input is already part of input; total is input
  plus output. `coveredMs` is the union of verified contiguous successful read
  intervals in that bucket, bounded by its duration. Reads more than two sampling
  cadences apart do not establish coverage between them, except a continuous pair:
  two complete reads of the same driver, session and epoch whose counters only grew,
  both inside one 5-minute rollup slot. That pair covers its interval in both tiers,
  so a rollup bucket stays the sum of its 5-second buckets. Its token total is exact;
  only its placement among the slot's 5-second buckets is approximate (the later read's
  bucket holds the delta). A pair across a slot boundary stays a gap. An incomplete source
  may contribute a known lower-bound delta without establishing coverage.
  `complete` requires full duration coverage and complete evidence without a
  gap; `gap` marks missing evidence/coverage, and `discontinuous` marks an
  observed driver, session or epoch boundary. An unavailable read, decreasing
  counter or boundary never bridges unknown counters. A gap observation sets
  the new baseline; a later same-epoch gap-free read may contribute a known
  delta from it without claiming coverage across the gap. Zero tokens with full
  coverage is a measured zero; zero tokens without coverage is unknown.

Optional attribution extends these existing observations; it is not a separate
ledger. Missing (or null) new fields mean unknown, never a measured zero:

- `consumption.incompleteReason` says why an incomplete reading is incomplete, when
  the driver knows; absent on a complete reading. Codex values: `partial-line` (the
  session's newest line is still being written), `child-usage-unreadable` (a started
  session's new lines hold a usage event whose counters cannot be read),
  `child-unreadable` (its new lines cannot be read or are not provider records),
  `child-backlog` (it grew past one bounded read), `family-budget` (this tick's budget
  ended before every started session was read), `family-scan` (the session tree was
  not listed whole, or a header is pending), `family-members` (more started sessions
  than are followed), `family` (an earlier tick's incomplete family, not read
  since) and `attribution-budget` (the session grew by more than one bounded scan
  from the stored cursor, 512 MiB read or 8 MiB of metadata kept per sample, so
  the sample's delta has no per-model rows; its totals stay exact and nothing is
  attributed by guess). A delta within the bound keeps its per-model rows however
  large it is; the scan streams from the stored cursor and is not limited to the
  newest 1 MiB. A started session whose new whole lines are all provider records other
  than usage is idle, not incomplete. Agy value: `no-token-source` (the provider
  transcript and hook payloads expose no token counters, so totals of 0 are
  uncovered rather than measured zero).
- `consumption.startCredit` (input, output, cached; optional) is carried only by the
  first reading of a new provider session. It is what the runtime used before that
  sample: the counter minus the last cumulative total the log records at or before
  the runtime process start (`ps-v1` token, UTC seconds), so a new session credits
  from zero and a resumed one credits only usage after the restart. When
  `deltaByModel` is present it splits the credit. Storage credits it only the first
  time the seat's ledger meets that session (a remembered session list, never again
  after a switch away and back), places it at the sample time, and still leaves the time before the sample
  uncovered. Missing means nothing was credited, not zero. Codex reads the log from
  its start to find the pre-start total (512 MiB per sample); an unrecorded or
  unparseable start, or a log not read whole, credits nothing and makes the reading
  incomplete with `incompleteReason` `runtime-start`.
- `consumption.cacheWriteTokens` is a cumulative cache-write counter in the
  same token units and epoch as input. Cache-write and cache-read are subsets
  of the existing input count; neither is added to input or total again.
- `consumption.modelId` is the model on the last accepted completed request or
  turn, not the starting-hook `resume.model` used to relaunch a conversation.
  Claude reads `message.model`; Codex reads the preceding `turn_context.model`.
  Agy reads `PLANNER_RESPONSE.model`, or, when that field is omitted, the concrete
  model reported by an admitted hook in the current state. An explicit invalid
  or `auto` model stays unknown. The hook observation is separate from the kept
  resume setting: a start with no model clears it; Stop becoming idle does not.
  This fallback attributes only appended responses, never absorbed initial history.
  Supported Agy display labels normalize to concrete slugs, including effort suffixes.
  A new Codex turn marker requires its own matching or subsequent context;
  an older turn's model is never carried into a turn with missing evidence.
  Missing/changed provider shapes, a missing bounded turn context or a model
  alias in rate-limit metadata cannot establish a model.
- `consumption.deltaByModel` groups the increments accepted since the preceding
  sequence as `{modelId,inputTokens,outputTokens,cachedInputTokens,
cacheWriteTokens?,cacheWrite1hTokens?}`. `cacheWrite1hTokens` is the part of the
  row's known `cacheWriteTokens` the provider reported as written for one hour
  (Claude's `usage.cache_creation.ephemeral_1h_input_tokens`); absent means none was
  reported, never an unknown split. It preserves model changes within a single read; it is
  **not cumulative** and must not be applied twice on a repeated sequence.
  Historical requests are not attributed on initial baseline. At most four
  distinct model IDs are retained per increment; unavailable evidence or the
  existing opaque-state size bound omits attribution while retaining totals.
- `consumption.rateLimits` is `{provider,observedAtMs,windows,account?}` from the driver's
  allowance source, independently of its token counters. Codex reads the same newest
  accepted `token_count` line as the counters, unchanged; `observedAtMs` is that line's
  time. Claude reads only its existing `cachedUsageUtilization` in `~/.claude.json`,
  or `<CLAUDE_CONFIG_DIR>/.claude.json` when that nonempty variable selects a root.
  It admits the cache only when its nonempty `accountUuid` equals the same file's
  `oauthAccount.accountUuid`. Seats sharing a root share its cached windows; another
  root is never a fallback. This is best-effort, undocumented cached evidence, not
  proof of every seat's authenticated account. Core neither reads credentials, writes
  that cache file nor makes a network request to obtain either source. Only selected
  fields are parsed. The first-party `tmt-allowance` Claude mod may also push the
  windows it measured through the hidden `tmt __allowance claude` intake (one JSON
  document of at most 4 KiB on stdin; `five_hour` and `seven_day` only; nothing printed;
  exit 0 always). Core keeps a push only while usage is consented, in the private file
  `<data root>/claude/allowance.json` (at most 8 accounts and 8 KiB) keyed by the
  root's `oauthAccount.accountUuid`, and stamps `observedAtMs` with its own receive time,
  never the mod's. Pushes and cache are merged per account and window: the newest window's
  observation wins, and a cache observation wins a tie. Values and reset times stay together;
  windows are never summed. An absent or elapsed pushed window cannot erase a still-current
  observation. A version-1 store is read with each window's observation time set to its entry's `observedAtMs`; the next push writes version 2. Any other version is treated as nothing observed. Each
  pushed entry also records the account's `{key,label}` (the label is the
  root's name) for [account limits](#account-limits); the reader above strips it. Setup installs the mod only with usage consented, as a marked copy
  in Claude's skills root; `--no-usage`, `--remove` and uninstall remove it, and a
  directory that is not TMT's is never overwritten. A cache window's observation time is
  `fetchedAtMs`, never read time or file mtime; future fetch times are dropped. The enclosing
  `observedAtMs` is the newest retained window observation. `five_hour` and `seven_day` map to 300 and 10,080 minutes;
  `utilization` is a percentage (0–100, never rescaled), and ISO resets become UTC
  milliseconds. Missing/null windows are optional; a malformed or partial window
  rejects the snapshot. Windows at or past reset are dropped individually. Older
  current windows remain available without a one-hour cutoff; individual ages are exposed
  by the account-level limits view. No usable
  windows means no limits. A cache change advances the consumption sequence without
  adding tokens; an unchanged cache does not. `provider` is fixed by the source (`claude` or `codex`),
  never inferred from a seat's models; values stored before this field read as
  `codex`. `account` is `{key,label}` and present only when the source names its account
  (Claude; absent for Codex and agy, which have one implicit account, and for every value
  stored before the field, so absence reads as that one account). Core attaches it when a
  reading is sampled, because the remembered state is capped at 4096 bytes and never holds
  it: the history (`latest` and buckets) carries it, and `resume.consumption.rateLimits`
  shows the newest sample's account when that sample is of the same driver, session and
  provider, and none otherwise. `key` is the first 12
  lowercase hex digits of SHA-256 over the provider, a NUL and the provider's account id: stable
  per account, opaque, never the raw id, an email or an organization name. `label` is 1 to 32
  characters of `[A-Za-z0-9._-]` taken from the name of the seat's config root without its
  leading dots (`~/.claude` gives `claude`, `CLAUDE_CONFIG_DIR=~/.claude-work` gives
  `claude-work`); a root name that is empty or contains `@` gives the provider id. Consumers
  group windows by `(provider, account.key, windowMinutes, resetsAtMs)` and show the label only
  when a provider has more than one account; they never group by a model or plan tier.
  Codex's `limit_id` names a limit family and `plan_type` a shared plan tier;
  neither identifies an account.
  Member `windows` has one or two `{windowMinutes,usedPercent,resetsAtMs}` entries in
  strictly ascending `windowMinutes`: `usedPercent` (0–100) of the account's allowance used
  in that window and `resetsAtMs` its UTC Unix millisecond reset. Individual observation
  ages appear only in [account limits](#account-limits); a member sample has the enclosing
  observation time. A window at or past reset is absent until a new observation arrives.
  The contract names no window; consumers choose one by length. Limits describe the
  account, so seats on one account report the same windows: they are not a session
  counter and are never summed. They are the first optional evidence omitted under
  the existing opaque-state size bound. `latest.consumption` carries them; buckets
  never do.
- `consumption.credits` is `{observedAtMs,balance,hasCredits,unlimited}` from the
  `rate_limits.credits` object of the same newest accepted Codex source line as the
  counters. It is absent for Claude, when that line carries none and when any field is
  invalid (never partial). `balance` is the provider's decimal text in its credit unit
  (`[0-9]{1,15}` with an optional fraction of 1–12 digits). It stays text because it can
  exceed what a JavaScript number holds exactly, and Core does no arithmetic on it.
  `observedAtMs` is that line's own time; `hasCredits` and `unlimited` are the
  provider's booleans. Credits describe the account, so seats on one account repeat
  them: a consumer takes the newest `observedAtMs` and never sums them.
- `consumption.serviceTier` is the provider's tier id (Codex reports `default` or
  `priority`; lowercase letters and `_`, at most 24 bytes). Codex writes it in a
  `thread_settings_applied` event, not on the counter line, so Core reads the newest
  such event in the bounded tail it already reads for model attribution. It is the
  setting in force at the accepted read, not a per-token attribution: an earlier
  request may have run under another setting. It is absent for Claude, when the tail
  holds no settings event and when the newest value is not a plain id; **absent means
  unknown, never `default`**.
- `credits` and `serviceTier` are optional evidence omitted before `rateLimits` under
  the existing opaque-state size bound. `latest.consumption` and `resume.consumption`
  carry them; the 5-second history buckets never do, and a rollup bucket carries the
  [per-bucket](#five-minute-rollup) values.
- History buckets optionally add `cacheWriteTokens` and `byModel` with the same
  entry shape, containing **deltas for that bucket**, including all accepted
  model changes. The rows sum to **at most** the bucket's tokens: an unknown
  portion or a skipped sequence leaves its share unattributed, and an absent or
  empty `byModel` attributes nothing. Aggregating beyond four models drops the
  split built so far, so an aggregate may carry only a partial one. A bucket is
  never relabelled with its latest model. Unknown cache-write evidence omits that counter without altering legacy
  totals, coverage, gaps or retention. Existing stored rows are not backfilled.
- History buckets optionally add `byDriver`: `{driver,inputTokens,outputTokens,
cachedInputTokens}` rows in ascending `driver` order, holding **deltas for that
  bucket** counted between two reads of that driver. Core records the driver of the
  read, so a bucket keeps each share under its own driver across a restart, a gap or a
  driver switch, so a consumer need not infer it from `latest.driver`. The rows sum to **at
  most** the bucket's tokens, and the remainder (a row stored before this field, an
  uncovered interval) is unknown. A missing `byDriver` means unknown, never one driver.
  Aggregating beyond four drivers drops the split built so far, so an aggregate may
  carry only a partial one; the at-most rule always holds. Existing stored rows are
  not backfilled.
- A Codex session's consumption includes the sessions it started. Codex writes a
  subagent, and an auto-review (`source.subagent.other = "guardian"`), as a rollout of
  its own whose header names its parent. A started session counts toward the seat that
  owns the **root** of its parent chain, so a review of a subagent counts toward the same
  seat; one that is, or later becomes, another seat's bound session counts only toward
  that seat, with everything it started (what it already added here stays). To place a
  new rollout, Core reads its first line (the session header) and keeps only its id and
  parent; it reads token counters only of rollouts whose chain ends at a bound session,
  never the conversation, and no counters or conversation of a rollout whose root is not
  a seat's session. A started session nobody wrote to for 24 hours is folded into a closed
  sum and forgotten: if it wakes later, it and what it then starts are not counted (a
  bounded undercount; the seat's own session is unaffected). Counting starts when Core first scans a seat's started sessions: what
  they had already consumed is not counted, so the step is not new usage and a seat's
  history shows no spike when the rule ships; a session started later counts from its
  first token. While Core is still finding or following them, `complete` is false.
  `resume.consumption` and `latest` carry the sum; the split by model follows the
  at-most rule above, so a started session that cannot be attributed adds none. An
  unread family never turns into a zero: the seat's own counters carry the last sum
  unchanged until it is read again. A seat's session consumed before this rule is
  unchanged; a family that is lost starts a new baseline like any decreasing counter.

Core retains 5-second buckets for two hours: at most 1,440 closed buckets plus
one open bucket per identity; the [rollup](#five-minute-rollup) keeps coarser sums for 32 days. Expired history is excluded immediately on reads;
accepted writes prune the identity and opportunistically prune expired inactive
rows. Reads never renew history. Migration does not backfill history and core
never replays old transcript prefixes. Provider formats are unofficial; missing
records, bounded reads and source loss can leave partial history. Counter
arithmetic is checked against JavaScript's safe integer bound.

Closed buckets can gain coverage when a later accepted read verifies an interval;
responses are snapshots, not an append-only delta feed. Use the included
`latest` driver/session/epoch/sequence and cumulative counters as the live seed
watermark. `throughMs` alone cannot identify which counters were included. The
shared fixture demonstrates an open read completing a closed bucket's coverage
without changing that bucket's included cumulative counter.

A meter seeds its existing Rate owner from the **longest returned window once**;
shorter windows overlap and must not be added again. It uses the included
`latest` snapshot as its live `ls` baseline. For example, the shared fixture's
closed seed includes 14 input and 7 output tokens and `latest` is 114/57;
the newer live 120/60 counter adds exactly 6/3, not the full cumulative total.
An epoch/session/driver change, null seed, gap or decreasing counter requires a
new baseline. On reentry, rebuild the covered recent range and preserve older
observed intervals in that same owner. Do not add core deltas and live deltas
for overlapping intervals. If overlap or evidence cannot be resolved exactly,
retain the known total as partial; do not prorate or double count. A configured
window longer than the query/coverage cap can use older observations in that
owner and otherwise remains partial (`~`); it is unavailable only with no
coverage. Core does not promise 24-hour history.

Collection runs every five seconds in the `tmt run`/`resume` foreground child
wait, using a bounded supervised worker and the existing consented usage hooks.
There are no listing-time provider reads or detached sampling services. Old
wrappers and hook-only launches remain Stop-only until relaunched through the
new foreground owner. `--no-usage` suppresses sampling and usage collection on the Stop hook (which stays for
the agent's answers); legacy lifecycle-only installations remain disabled until
explicitly enabled.
Exactly-once accounting covers sampling/Stop races and supported contiguous
provider groups; Claude's existing noncontiguous repeated-message limitation
remains. No new per-request deduplication store is introduced. A cursor outside
the latest 1 MiB is rebaselined at EOF with a gap rather than scanning the old
prefix. Extensions never access private source locators, provider files or
opaque driver state.

### Five-minute rollup

A `windowsMs` above 3,600,000 (a multiple of 300,000 through 32 days) reads the
rollup instead of the 5-second buckets; shorter windows are unchanged byte for byte.
Core folds every accepted read into 5-minute buckets in the same transaction that
writes the 5-second bucket, with one rule for both, so a rollup bucket is the sum of
the fine buckets it covers: tokens, per-model and per-driver attribution, covered time and the
`gap`, `discontinuous` and incomplete flags. Retention is 32 days by time alone, so a window from the start of a 31-day month is still whole
(a write prunes its identity's expired rows and a few of anyone's, so a retired
identity ages out too); there is no row cap. Recording starts at the migration, with
no backfill, and a gap in sampling is a gap, never a measured zero.

A rollup window is `{windowMs,fromMs,toMs,bucketMs,buckets}` as above with these
differences. `toMs` is the last closed 5-minute boundary, so up to five minutes of
the newest activity is not yet in it. `bucketMs` is
`ceil((windowMs/300000)/maxBuckets)*300000`. The window adds `resolutionMs` (300,000),
`availableFromMs` (start of the identity's first rollup bucket with a successful read,
or null) and `retainedFromMs` (`max(toMs - 32 days, availableFromMs)`; earlier intervals
are uncovered). A bucket adds `rateLimits` (the public `resume.consumption` shape): the
newest limits **observed inside the bucket**, absent when no source timestamp falls
in it. Cached allowance fetched before every retained bucket is available only in
`latest.consumption`, preserving its original fetch time. Account windows repeat across seats on one
account and across buckets, so a reader dedupes by `(provider, account.key, windowMinutes, resetsAtMs)`
and never sums them. A bucket also adds the
Codex `credits` (the public `consumption.credits` shape), the newest **observed inside the
bucket** by the same rule as `rateLimits`, and `serviceTier`, the tier id of the newest
read **that moved tokens** in the bucket (an idle read claims none; a moving read whose
tier is unknown leaves the known one). Both are absent when the bucket saw none, never
carried forward from an earlier bucket, and an absent `serviceTier` is unknown, never
`default`. When `maxBuckets` merges several 5-minute rows into one bucket, `credits` is
the newest by `observedAtMs` and `serviceTier` the tier of the newest row that has one, so a tier change shows
at the bucket resolution. Credits repeat across seats on one account: a reader dedupes by
the newest `observedAtMs` and never sums them. Buckets from before schema 56 carry
neither. The identity-level `reporting`, `availableFromMs`, `lastSampleAtMs` and `latest`
still describe the 5-second tier.

### Consumption changes

`consumption.changes` answers which identities' usage changed since a `usage` cursor,
so a client can repaint only those when `changes.cursor` reports a new `usage` (#6364).
Its input is `{since, windowsMs?, maxBuckets?}`. `since` is a `usage` value from
`changes.cursor` or from an earlier answer. `windowsMs` (at most 3) and `maxBuckets` mean
what they mean for `consumption.history`, bounded for 32 identities. The answer is
`{usage, reset, identities: [...]}`:

- `usage` is the cursor the list is consistent with. Pass it as the next `since`.
- `identities` lists the non-retired identities whose sampler records changed after
  `since`, in change order, at most 32. Each item is `{identityId, consumption, usage?,
history?}`. `consumption` is exactly the `ls --json` `resume.consumption` projection,
  or `null`. `usage` is exactly `resume.usage`, and `history` is exactly that identity's
  `consumption.history` entry when `windowsMs` is given. The values are read after the
  list, so they may already be newer than `usage`; the next answer names that identity
  again.
- `reset: true`, with an empty list, means: do the full read. Core answers that when
  `since` is ahead of this store's `usage`, older than the changes it still tracks, or
  when more than 32 identities changed.

The read costs the changed identities, not the roster, and sampling is unchanged. A
cursor is never carried across data roots: one from another root that falls inside this
root's range cannot be told apart, so it is unsupported, as for `changes.cursor`. A core
without the operation returns `API_INPUT_INVALID`; keep the timed full read.

### Retired consumption

`consumption.retired` answers which retired identities hold rollup evidence after a
start, so a reader of a window from `fromMs` can read the members retired since then
with `includeRetired` (#4283): the roster lists only current identities. Its input is
`{fromMs}`, a non-negative integer no later than the read time. The answer is
`{fromMs, identityIds, truncated}`: the retired identities with a retained
[rollup](#five-minute-rollup) bucket that ends after `fromMs`, ascending by UUID, at
most 256; `truncated` is true when more exist. Expired buckets never count, and the
read renews nothing. A core without the operation returns `API_INPUT_INVALID`.

## Account limits

`consumption.limits` v1 is a storage-free read of the limits of every provider account Core
can see without an agent. The input is `{}`; any other input, an originator or an extra field
is `API_INPUT_INVALID`. The call opens no database and creates nothing: each driver reads its
own account sources, so it is cheap enough for a header refresh.

```json
{ "version": 1, "operation": "consumption.limits", "input": {} }
```

The result is `{observedAtMs, accounts}`; `observedAtMs` is the read time and `accounts` is
sorted by `driver`, then `account.key`. Each entry is:

```json
{
  "driver": "claude",
  "account": { "key": "a1b2c3d4e5f6", "label": "claude-work" },
  "rateLimits": {
    "provider": "claude",
    "observedAtMs": 1793000000000,
    "windows": [{ "windowMinutes": 300, "usedPercent": 8, "resetsAtMs": 1793018000000 }],
    "account": { "key": "a1b2c3d4e5f6", "label": "claude-work" }
  }
}
```

`rateLimits` is the public `consumption.rateLimits` shape that `resume.consumption` and the
history buckets carry, so a reader reuses its parser; it also names the account. An account
Core knows but that has no current window is returned, not omitted: `rateLimits` is `null`
and `reason` is `none_observed` (the account is known and no window was ever seen) or
`expired` (a window was seen and has elapsed). Accounts Core cannot see at all are absent, and
a source that cannot be read adds nothing and is never an error. `reason` is absent whenever
`rateLimits` is present. `account` is the opaque key and label of `rateLimits.account`; a raw
provider account id never appears.

Only Claude reports accounts today, behind a per-driver lifecycle slot that defaults to none;
every entry carries its `driver`, so other drivers join without changing the shape. For
Claude the sources are the store the first-party mod pushes into (`claude/allowance.json` in
the data directory, at most 8 accounts, each stamped with Core's receive time) and the usage
cache of the ambient Claude root, the one the invoking process's environment selects. Per
account each current window uses its newest observation; a tie prefers the cache. The
optional per-window `observedAtMs` carries its source age, and a reset window is omitted
until a new observation arrives. Caches of other Claude roots that no mod has pushed stay reachable
only through an agent's own environment, which is the per-identity path. The label is the
name of the account's config root, recorded with each push; an entry pushed before that was
recorded is labelled with the provider name until its next push. An older Core answers the
unknown operation with `API_INPUT_INVALID`, which a reader treats as unavailable and falls
back to the per-identity readings.

## Agent skills

`skills.list` v1 reports the skills one member's agent can invoke, for a composer's skill
menu (#5531). The input is `{identityId}` with an optional `ifStamp`; any other field, a
non-canonical UUID or a stamp that is not 64 hex digits is `API_INPUT_INVALID`.

```json
{ "version": 1, "operation": "skills.list", "input": { "identityId": "<uuid>" } }
```

The result is:

```json
{
  "syntax": { "kind": "prefix", "sigil": "/" },
  "driver": "claude",
  "skills": [
    { "name": "tmt", "description": "…", "source": { "group": "tmt" } },
    { "name": "kit:deploy", "description": "…", "source": { "group": "plugin", "plugin": "kit" } }
  ],
  "truncated": false,
  "rootsStamp": "<64 hex>",
  "observedAtMs": 1793000000000
}
```

- `syntax` is how the composer inserts a skill: `{kind:"prefix", sigil}` (Claude Code `/`,
  Codex `$`) or `{kind:"unsupported"}`.
- `driver` is the member's remembered harness id (for example `claude` or `codex`), or `null`
  for an unknown identity or one with no remembered driver. It comes only from Core's
  remembered harness, never from a path or a pane. The field was added within v1, so a reader
  that ignores unknown fields is unaffected.
- `name` is the exact token after the sigil. A name that is not one token (lowercase ASCII
  letters, digits and `-`, 1–64 bytes; a plugin skill is `plugin:name` with both parts so)
  is dropped.
- `description` is one line of at most 200 characters, with control characters removed.
- `source.group` is `tmt` (published by TMT), `user`, `plugin` (with `plugin`) or `project`.
- Skills are sorted by group in that order, then by name, and capped at 256. Beyond the cap,
  or when a directory holds more than 1024 entries, `truncated` is `true`.

All skill text is untrusted display data: a reader renders it and never runs it.

**Which member and which directories.** The member's remembered driver answers. An
identity that is unknown or has no remembered driver, and a driver without skill invocation,
answer `unsupported` and list only TMT's own skills (#5924); neither is an error. Those come
from this tmt's published skill set: its bundle directory under `skill-assets` and each
extension-owned skill's recorded source. They are read through the same bounded walk as the
other groups, with no provider directory and no link followed.

- The driver's provider roots come from the ambient environment of the process answering,
  the same rule as [account limits](#account-limits). A member launched under a different
  `CLAUDE_CONFIG_DIR` or `CODEX_HOME` is not distinguished.
- Project skills come from the bound pane's current directory as its host reports it (the
  built-in host reports the member process's live directory). When the host reports none,
  the project group is omitted.

| Driver | Directories                                                                                                                                                                |
| ------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude | `<config>/skills`; each plugin `installPath` from `<config>/plugins/installed_plugins.json` that resolves inside `<config>/plugins`, plus `skills`; `<cwd>/.claude/skills` |
| Codex  | `~/.agents/skills`; `$CODEX_HOME/skills`; `<cwd>/.agents/skills`                                                                                                           |

`<config>` is `CLAUDE_CONFIG_DIR`, or `~/.claude` without it.

**What is read.**

- A skill is a child directory holding `SKILL.md`. Only `name` and `description` are read,
  from front matter that must close within the first 64 KiB, and `name` defaults to the
  directory name.
- No link is followed, with one exception: a child that links into TMT's own
  `skill-assets` is followed, and it is a `tmt` skill.
- The plugin index is read bounded (1 MiB) and without following a link, and only its
  `installPath` fields are used.

**Caching.** Core keeps no cache. `rootsStamp` digests the walked directories and the stat
data (size, modification time, inode) of every skill directory and `SKILL.md`. Called with
the current stamp as `ifStamp`, the operation compares stat data only, reads no file, and
returns `{unchanged: true, rootsStamp, observedAtMs}`. A new, removed or edited skill, or a
changed pane directory, changes the stamp. A reader such as the Ops worker owns its cache per
member and directory, refreshes it off its paint path, and treats an older Core's
`API_INPUT_INVALID` as no skills.

## Launch choices

`drivers.models` v1 is a storage-free read of the model and effort values a launch UI can
offer for each AI tool TMT launches (#5539). The input is `{}`; any other input, an
originator or an extra field is `API_INPUT_INVALID`. It opens no database and starts no
provider process.

```json
{ "version": 1, "operation": "drivers.models", "input": {} }
```

The result is `{drivers}`, sorted by `driver`, with one entry for each driver that has a
runtime:

```json
{
  "driver": "codex",
  "source": "provider",
  "models": ["gpt-6.1-sol", "gpt-6-luna"],
  "efforts": ["low", "medium", "high", "xhigh", "max", "ultra"]
}
```

- `models` are raw ids exactly as the tool's own `--model` accepts them, never TMT display
  names, in the provider's order without duplicates.
- `efforts` are the values of the tool's own effort setting (`--effort`, or Codex
  `model_reasoning_effort`). They are a separate choice from the model, and an empty list
  means TMT passes no effort for that tool.
- `source` is `provider` when `models` was read from the tool's own files, else `fallback`
  for TMT's maintained list.

Every list is best effort and may be empty. Support can vary by model, so a launch UI keeps
free-form entry and never refuses a value that is missing from the list.

- **Codex:** reads `models_cache.json` under the ambient `CODEX_HOME`, or `~/.codex` without
  it. It takes only each entry's `slug` and `visibility`, keeping `visibility: "list"`, and
  never reads account or identity fields. The read is bounded (1 MiB) and does not follow
  symlinks. A missing, oversized, symlinked or malformed cache, or one that lists nothing,
  as on a first run, gives `source: "fallback"` with TMT's maintained Codex list.
- **Claude** keeps no readable list. Its fallback holds the aliases and full names its
  `--model` accepts, newest first.
- **agy** reports empty lists, because TMT passes it no effort.

Each driver supplies its own entry through the lifecycle slot `launch_choices`, whose default
is an empty fallback. An older Core answers the unknown operation with `API_INPUT_INVALID`, and
a reader then offers free-form entry only.

## Provider launch configuration

`providers.toml` is an optional global file that sets, for each provider, the command
that `tmt run` starts and extra environment variables. You create and edit it yourself;
TMT only reads it. Without the file, every provider keeps TMT's defaults.

### Where the file goes

TMT looks in one directory, its global directory. The first of these that applies selects it:

1. `$TMT_HOME/providers.toml`, when `TMT_HOME` is set and not empty.
2. `$XDG_CONFIG_HOME/tmt/providers.toml`, when `XDG_CONFIG_HOME` is set and not empty.
3. `~/.config/tmt/providers.toml`.

TMT does not try the next place when the selected directory has no file.
`tmt providers show` prints the exact path, also before the file exists.

### Complete example

Copy this into the file and change it. It covers one provider, `claude`:

```toml
# Launch settings for one provider. The table name is the provider ID.
[claude]
# The program to start, then its arguments, one string for each word.
# To start a wrapper script instead, put its absolute path first.
command = ["claude", "--model", "sonnet"]

# Environment variables for that provider's process. Every value is a string,
# so numbers need quotes too.
[claude.env]
CLAUDE_AUTOCOMPACT_PCT_OVERRIDE = "80"
```

With this file, `tmt run worker claude` starts `claude --model sonnet` with
`CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=80` in its environment. TMT can still add arguments of
its own, such as those for its hooks.

- **`[claude]`** selects the provider. The IDs are `agy`, `claude`, `codex`,
  `cursor-agent`, `gemini`, `muse`, `opencode` and `pi`. Add a table for each provider
  you want to change; the others keep their defaults.
- **`command`** is optional. It replaces the program and its arguments for a new
  `tmt run`.
- **`[claude.env]`** is optional. It adds variables to the provider's environment, or
  replaces those with the same name. Your shell and other providers do not change.

Run `tmt providers show` after an edit to check the file without starting anything.

### Rules of the file

- The file is regular UTF-8 TOML of at most 64 KiB. TMT refuses a symlink at the file path.
- A provider table accepts only `command` and `env`.
- `command` is a nonempty array of strings. The first is the program. It cannot be empty,
  start with `-` or contain control characters. Use an absolute path, or a name that TMT
  finds on its own `PATH`; a `PATH` set in `env` does not change that search.
- `env` is a table of strings. A name uses ASCII letters, digits and underscores and does
  not start with a digit. `TMUX`, `TMUX_PANE` and names that start with `TMT_` are
  reserved. An empty string sets the variable to an empty value.
- No string may contain a NUL character.
- No shell reads the file, so TMT passes `~`, `$HOME` and `*` on as they are written.

### How a launch uses the file

The provider is the last path component of the command given to `tmt run`, so
`tmt run worker claude` and `tmt run worker /opt/bin/claude` both use `[claude]`. Any other
command ignores the settings. The rules of that provider apply even when `command`
starts a wrapper.

What you type takes precedence over `command`:

- An executable typed with a path replaces the configured program. The configured
  arguments still apply.
- Arguments typed after the provider replace all configured arguments.
- For `agy` and `pi`, `tmt run --model` replaces a configured `--model <value>` pair. For
  `claude` and `codex`, TMT puts what `--model` and `--effort` add before the configured
  arguments and keeps both, so the provider decides which one counts.

`command` applies only to a new `tmt run`. `tmt resume`, a workspace restore and a driver
switch ignore it, but they do apply the provider's `env`. TMT stores no launch preset
for a run that used this file, so a later resume starts the provider by its own name
rather than through a configured wrapper.

A message channel does not support a changed environment. When `env` sets a variable to a
value that differs from TMT's own environment, a launch with `--channel` (which needs
`experimental.channel`) refuses with `CHANNEL_UNSUPPORTED` before the agent starts, and the
message names `providers.toml`. So does a resume that would reuse a remembered channel;
`tmt resume --no-channel` starts it without one. Launches without a channel, the default,
are not affected, and `command` alone does not cause this refusal.

A launch with `--isolated` or `--profile`, and a later resume of that agent, ignores the
settings in this file; see [Isolated provider profiles](#isolated-provider-profiles).

### Inspect the settings

`tmt providers show` prints the path of the file and the settings of every built-in
provider, in name order. It is a local, read-only command: it creates nothing, opens no
database and starts no provider. **It prints `env` values in full**, so keep that in mind
before you share its output. With `--json` and the example above:

```json
{
  "file": { "path": "/Users/ann/.config/tmt/providers.toml", "exists": true },
  "providers": [
    {
      "provider": "claude",
      "command": { "value": ["claude", "--model", "sonnet"], "source": "file" },
      "env": { "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": { "value": "80", "source": "file" } }
    }
  ]
}
```

The sample shows one entry of `providers`; the real list has one for each provider ID.

- `file.path` is the absolute path TMT reads. `file.exists` is `false` when there is no
  file, and `file.path` is then where to create it. An older TMT omits `file`.
- `command.source` is `file` when the file sets `command`, else `detected`. A `detected`
  command is the provider's own name; TMT has not checked that it is installed.
- `env` holds only the variables set in the file, each with the source `file`. It is empty
  without any, and never lists variables inherited from your shell.

The settings are those before anything you type on a `tmt run` command line.

### Errors

An invalid or unreadable file is `PROVIDER_CONFIG_INVALID`, exit code 1. Only `--json`
output shows the code; other output shows the message after `error:`. The message has
the file path and, for a problem in the content, the line and column, both counted from 1:

```text
/Users/ann/.config/tmt/providers.toml:2:11: command must be a nonempty array
```

A file that is too large, is not a regular file or cannot be opened gives the path without
a line. These messages never repeat a value from the file.

While the file is invalid, `tmt providers show` refuses. So does every `tmt run` or resume
that would start something, before it creates a member or starts a process. This includes
runs that ignore the settings, such as `--isolated` or a command that is not a provider.

## Settings catalog

`tmt config ls --json` lists every setting of `config.json` in the words a person
reads. It is a local, read-only command. The board and the browser draw this document
and keep no names, limits or texts of their own. `config show --json` is unchanged.

```json
{
  "version": 1,
  "paths": { "global": "/Users/ann/.config/tmt/config.json", "local": "/work/tmt.json" },
  "groups": [
    {
      "id": "messages",
      "title": "Messages",
      "advanced": false,
      "settings": [
        {
          "key": "exchange.retentionDays",
          "title": "Keep messages",
          "summary": "How long you can read a message and its reply.",
          "applies": "For new messages. Stored messages keep their date.",
          "kind": "number",
          "choices": [{ "value": 90, "label": "90 days" }],
          "unit": { "singular": "day", "plural": "days", "per": 1 },
          "minimum": 1,
          "maximum": 3650,
          "default": 90,
          "defaultLabel": "90 days",
          "value": 30,
          "valueLabel": "30 days",
          "set": true,
          "changed": true,
          "editable": true,
          "command": "tmt config set exchange.retentionDays 30 --global"
        }
      ]
    }
  ]
}
```

- Groups and settings come in display order. A client shows a group with `advanced: true`
  folded. New groups, settings and members may appear in version 1.
- `kind` is `switch`, `choice`, `number` or `text`. `choices` are the two values of a
  switch (on first), all values of a choice, and suggestions for a number.
- A number is stored in its own unit. A person types `unit`, and one typed unit is `per`
  stored ones. `minimum` and `maximum` are stored values.
- `value` holds in every folder: the global file's value, else `default`. `folder`
  (`{value, valueLabel}`) is present when the current folder's file has its own value,
  which applies there instead. A client without a folder ignores it.
- `set` says that the global file has the key; `changed`, that the value is not the default.
- `problem` is present when the global file has an invalid value. `value` is then the
  default, and the other settings are still listed. A file that is not a JSON object, or
  that has something else where an object of settings belongs (`"notifications": 5`), fails
  both commands with `CONFIG_ERROR`. The message names the file and the place to edit.
  `service` and `theme` are the exception: their settings are listed with a `problem`, and
  `config rm` of one of them removes the wrong value (`"theme": "dark"`) as a whole. Its
  answer shows what was removed: `{"ok":true,"removed":{"theme":"dark"}}`.
- `inactive` says why the setting has no effect now, and `caution` what a change cannot undo.
- `editable: false` comes with a `reason`; a client shows such a setting and does not offer
  to change it. `command` turns a switch over; for any other setting it sets the present
  value again, as an example to edit. A setting that no command can change has `filePath`
  instead, its path in the global file.

To change a value, run `tmt config set <key> <value> --global`; for the default, run
`tmt config rm <key> --global`. The second is a success without a write when the key is not
set, and works while this or another key is invalid. Both need the person for `user.name`
(`HUMAN_REQUIRED`). `editable` grants nothing: a client that lets a person change settings
decides by its own rules which keys it accepts. An older `tmt` refuses `config ls` with
`USAGE_ERROR`.

## Isolated provider profiles

`tmt run --isolated <name> <agent>` and `tmt run --profile <profile> <name> <agent>` start
`claude`, `codex` or `agy` with a provider root that TMT owns:
`<data root>/profiles/<profile>/<provider>`. `--isolated` uses the identity's canonical
name as the profile. A profile name has 1 to 64 lowercase ASCII letters, digits, `.`,
`_` or `-`, and starts with a letter or digit. Another provider refuses with
`PROFILE_UNSUPPORTED`, and an identity name that does not fit with
`PROFILE_NAME_INVALID`. `--channel` refuses with `CHANNEL_UNSUPPORTED`.

| Provider | Root selection                                | Also set for the child                                                                                                                     |
| -------- | --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `claude` | `CLAUDE_CONFIG_DIR`                           | auto memory and account MCP servers off; in the profile settings, `claudeMdExcludes` for `~/.claude` and account skill and plugin sync off |
| `codex`  | `CODEX_HOME` and `CODEX_SQLITE_HOME`          | `skills.config` entries that turn off each skill found in `~/.agents/skills` at that launch                                                |
| `agy`    | `--gemini_dir`, with a private server process | `ANTIGRAVITY_APP_DATA_DIR`                                                                                                                 |

TMT publishes its `tmt` and `tmt-inbox` skills into the root. Claude and Codex receive
TMT's hooks with each launch, and agy reads them from `config/hooks.json` in the root.
Codex runs them only after the person approves them in that profile. TMT does not read,
copy or write provider credentials; it runs the provider's own status command and
prints the sign-in command for the person. An agy version without `--gemini_dir`
refuses with `PROFILE_UNSUPPORTED` before anything is created.

Start a profile seat from a folder inside a Git repository that is not rooted at the
home directory. A launch refuses with `PROFILE_DIRECTORY_UNSUITABLE` where the provider would read the
person's own folders in the home directory as project folders: in the home directory
itself, in a repository rooted there and, for Claude, in a directory below it that is
outside a repository.

The profile name is stored in the launch preset, so exact resume, `resume --new` and a
driver switch stay in it. Identity removal keeps the profile. An older TMT rejects a launch
preset that has the `profile` field, so after a downgrade it resumes that seat in the
person's normal setup without a notice. A launch without a
profile drops provider roots inherited from one. Seats that share a profile share its
sign-in, settings, hook approvals and conversation history.

`--dry-run` starts nothing, creates no files in the data root and prints the report
that a launch prints. With `--json` it returns:

```json
{
  "profile": "reviewer",
  "provider": "codex",
  "root": "/Users/ann/.config/tmt/profiles/reviewer/codex",
  "exists": true,
  "skills": ["tmt", "tmt-inbox"],
  "hooks": ["SessionStart", "SessionEnd", "UserPromptSubmit", "Interrupt", "Stop"],
  "additions": [],
  "history": { "path": "/Users/ann/.config/tmt/profiles/reviewer/codex/sessions", "empty": true },
  "signIn": { "state": "none", "command": "CODEX_HOME='/Users/ann/…/codex' codex login" }
}
```

`signIn.state` comes from the provider's status command:

- `own`: stored for this profile.
- `shared`: the person's normal sign-in. Only agy reports it, when its status names the
  same account for the profile and for the normal root.
- `other`: a sign-in that is neither, so it may bill another account. `source` names its
  kind, such as `an Anthropic Console organization`, without account details.
- `none`: no sign-in.
- `unknown`: no clear answer, or the profile does not exist yet.

A launch refuses with `PROFILE_SIGN_IN_REQUIRED` before the provider starts unless the
state is `own` or `shared`, and prints `signIn.command`. No option overrides this.

`skills` lists the skills in the profile, without the
provider's built-in ones. `additions` names instruction files, hooks, plugins and MCP
servers that someone added to the profile.

## Dispatch readiness and input safety

This section describes shipped local dispatch behavior and its limits. It does not
add a readiness operation or authorize remote callers; Remote's proposed grants
and operation admission belong to the [remote channel contract](remote-channel-v1.md).
The [request contract](request-response-v1.md) owns request lifecycle and durable
replies. The native [Claude](claude-channel-v1.md) and [Codex](codex-channel-v1.md)
contracts own channel readiness, receipts and recovery.

IDs are canonical UUIDs, except request IDs, which use TMT's `req_...` format.
`dispatch.create.kind` defaults to `request`; `announcement` does not expect a
reply. Optional room scope is `{kind:"direct",roomId}` or
`{kind:"roster",roomId,revision}`. Roster dispatch sends to any non-empty subset of
the room's current members at that revision; a different revision or a recipient
outside the current roster is `ROOM_ROSTER_CHANGED` and nothing is enqueued. Persist a new operation UUID before sending; retries must retain that
UUID and the exact normalized intent and originator. Changed intent conflicts.
An acceptance receipt is not proof of delivery or processing. An absent `wake`
on replay is intentional; an offline request remains queued without automatic
re-wake. Recover with `dispatch.show` after uncertain process completion.

Only the serving Remote door may set `dispatch.create.remoteDevice` on a direct person-origin
send to one recipient in request mode, without room, parent or reply retention.
This nonblank device name (1–64 UTF-8 bytes, no control characters) is part of
the frozen intent. Core checks the inherited serve lease and exact journaled input and
originator. Only anonymous and configured person sends qualify. Other callers receive
`API_INPUT_INVALID`. The label supplies display attribution only and grants no authority.
The retained message contains only the submitted text.

`dispatch.create.origin` is optional and only `"automation"` is accepted; absent
means a person made the request, and any other value is `API_INPUT_INVALID`. An
extension that composes traffic no person typed, such as a scheduler or a notice,
declares it once per operation. It is recorded on every request the operation
creates, never changes, and is part of the intent, so replaying an operation id
with the other value conflicts while an absent value keeps every earlier digest.
`tmt talk`, `send`, `room send` and MCP always record a person. Like `sender`, the
declaration is local attribution, not authentication.

### Mark a reply to keep

`dispatch.create.keepReply` is an optional Boolean for a single-recipient local
request from the configured person, in request or passthrough mode. Sending
a marked announcement, automation request, roster dispatch or multi-recipient
request is invalid. An anonymous or other sender gets `KEEP_REPLY_NOT_ALLOWED`.
Absent and false have the historical intent digest. True changes the digest;
replaying the operation with a different mark conflicts. At the person's
64 kept-or-pending limit, a fresh marked dispatch gets `KEEP_REPLY_LIMIT` before
acceptance or wake. Removing a kept reply frees a slot. Ordinary dispatch is
unaffected.

### Thread replies

`dispatch.create.parentRequestId` (a request ID) posts a reply in a thread (#6407). Core
stores the thread **root** on each created request: the named request's own root when it
is itself a reply, so threads stay one level. The parent must be an available request in
the post's scope: for a room post, a request in that same room; for a post without a
room, a request with no room between the sender and each recipient, in either
direction. Otherwise the operation is `DISPATCH_PARENT_INVALID` and nothing is stored.
A thread reply may address any subset of the room roster. The parent is part of the
intent, so replaying an operation id with another parent conflicts, while an absent
parent keeps every earlier digest. The root ID survives the root's retention.

A reply's delivered text starts with one line Core owns,
`Thread: <root request ID> · "<preview>"`, where the preview is the root message's first
non-empty line, at most 160 characters with `…` when cut; once the root's text has
expired the line is `Thread: <root request ID>`. The stored message is the sender's
exact text, and no earlier transcript is pasted. `tmt x show --incoming` returns the
line as `exchange.thread.line` beside the exact `prompt.message`, and
`exchange.parentRequestId`.

Every history item (room, recipient, conversation, results and `requests.show`) carries
`parentRequestId`: the root, or null. Room, recipient, results and conversation items
also carry `replyCount`, the retained replies naming that item as their root, counted
at read; clients group a stream by `parentRequestId` and show a root's `replyCount`
without loading its thread.

### Passthrough dispatch

`dispatch.create.mode` is `request` (default) or `passthrough`; anything else is
`API_INPUT_INVALID`. A passthrough is the [typed message](request-response-v1.md#passthrough)
of `tmt talk --passthrough`: one recipient, `kind: request`, no `origin: automation`
and no room, or the input is `API_INPUT_INVALID`. Core must recognise the caller as a person and
the envelope `identity` must carry the `user` mark. The mode is part of the intent, so replaying
an operation id in the other mode conflicts while an absent mode keeps every earlier
digest. Two refusals are
returned before anything is stored, with the command's codes: `PASSTHROUGH_NOT_ALLOWED`
(the sender is not a person) and `PASSTHROUGH_UNAVAILABLE` (the recipient cannot take
typed input; the message names why). A replay returns the stored receipt without that
check and types nothing.

On acceptance the text is typed as written (only the protective `!` to `！` and, for a
bracketed-paste marker in it, that marker's ESC to `␛`), with no
wake line, and the first response's `wake` reports that typing with the table below.
Whether the agent answered is read from `requests.show` (`mode: "passthrough"` and its
capture). The agent gets no request, attention or reply receipt.

`identities.status` adds `canPassthrough: {available, reason?}` to every found identity,
from stored facts only (no probe), so a client can offer the action. `reason` is set when
`available` is false and is one of `no_pane` (no binding, or retired), `not_running` (its
agent ended) or `awaiting_approval` (it is waiting on its user, so the delivery would be
refused). The set is open: treat an unknown reason as unavailable. It is a hint, not a
lease: the send verifies the pane again. A built-in member stopped by job control also
carries `paused: true`, read fresh from its supervisor; the key is absent otherwise, and
delivery to it is refused with `MEMBER_PAUSED` until
[`terminal.resume`](#resume-a-paused-member) continues it. `ended` and `foreground` follow
[`terminal.stream`](#terminal-stream); delivery to a member with either is refused with
`MEMBER_ENDED`. Whether the answer can be captured is not part
of it; without the turn-end hook the answer reads `no_answer` and the send still works.

### Admission, wake and completion

`dispatch.create` commits immutable acceptance before attempting an advisory wake
for a newly created, queued, single-recipient request outside roster dispatch.
A roster request (a channel post to the lead or to mentioned members) is the
sender asking each of them directly, so each of its first 8 queued recipients
gets the same wake; the rest stay inbox work. A roster post reports no `wake`;
observe each recipient through `requests.show`.
The wake carries an optional bounded preview and a command to retrieve the
retained request. The notice grammar is owned by
[request-response-v1.md](request-response-v1.md); the full body is in the inbox.
Failure to wake does not undo acceptance. A queued request is durable inbox work;
it does not promise a live transport, a claimed wake or agent processing.

The optional `wake` is separate from the stored receipt. Its existing JSON shape
is `{status,paneAttempted,agentProcessed}`:

| `status`       | `paneAttempted` | Meaning                                                              |
| -------------- | --------------- | -------------------------------------------------------------------- |
| `notAttempted` | `false`         | No wake attempt reported.                                            |
| `unknown`      | `null`          | Claim or settlement could not be confirmed; input may have happened. |
| `sent`         | `true`          | Transport submission or native queue acceptance reported.            |
| `unavailable`  | `false`         | Wake could not obtain an accepted delivery.                          |
| `uncertain`    | `true`          | Delivery may have occurred without confirmed acceptance.             |

`agentProcessed` is always `null`: even `sent` proves no processing or reply.
`paneAttempted` is the existing coarse transport report; `true` does not imply
paste, and `false` is not permission to retry. Claude's successful one-way write
is unacknowledged and maps to `uncertain`; Codex's correlated queue acceptance
maps to `sent`. Neither completes the request.

Core claims a wake before input. A retained claim after an interrupted caller or
failed settlement is not an unattempted wake and MUST NOT be replayed. Neither
`dispatch.show` nor replaying `dispatch.create` attempts another wake or changes
the stored acceptance receipt; both omit `wake`. Observe request completion
through `requests.show` or the ordinary `tmt result --json` command.

A timeout is not a cancel. If process completion or output is uncertain, keep the
operation ID, normalized intent and returned request IDs; recover the original
acceptance with `dispatch.show`. A missing receipt while the original invocation
may still run is not proof that nothing was accepted. Stop/confirm cleanup of the
owned invocation before treating a definitive `DISPATCH_NOT_FOUND` as absence;
any retry retains the same operation ID and intent. Never manufacture a new ID,
resend a claimed wake or paste around uncertainty. Remote's durable journal and
authority revalidation remain the remote channel contract's responsibility.

### Readiness authority and observation races

No shipped public API operation grants a positive input-readiness lease or fences
a later dispatch. `tmt ls --json` presence, `session.activity`, self-reported
`identities.status`, elapsed time and `changes.cursor` are descriptive observations,
not permission to inject input. Diagnostic `tmt check --json` capture is not a
readiness test. Plain `check` may hand one retained Digest checklist to an idle
pane, so a tool that reads pane text only for display data, such as a provider
statusline, uses `tmt check --capture-only --json`, which captures with no
side effect and is still not a readiness test; a live view of one identity's
screen uses [`pane.screen`](#pane-screen). Extensions invoke the supplied
`TMT_EXECUTABLE` through documented API operations and ordinary JSON commands; they
do not import core host adapters, inspect private driver records or scrape pane
buffers to decide readiness.

Core owns fresh binding/runtime verification and native generation checks during
the send. A preceding observation can become stale before those checks or before
input; there is no atomic lease over a person's typing, prompt contents or provider
approval state. Native channel readiness establishes the owned transport and
foreground evidence in the channel contracts. It does not establish idle,
approval-free or processed input. Codex can accept queued input while busy or
awaiting user-owned attachment. Claude provides no provider processing receipt.

The shared driver outcomes remain uniform: completed submission, queue acceptance
and unacknowledged writes are terminal; denied, awaiting-approval and uncertain
outcomes are terminal too. Only unsupported or proven-not-sent outcomes can select
the ordinary fallback. Enrolled native drivers do not use that fallback for
not-ready, unreachable, refused or uncertain sends. Core checks pane-attributed
enrollment evidence before baseline input, including retained or unknown evidence
after rebinding. Native recovery is local; no remote call approves a provider
dialog or clears enrollment evidence. An unavailable channel is not proof of an
approval dialog.

### Current limits and deferred readiness work

For ordinary pane input, a recorded runtime that is ended or cannot be verified
blocks input unless core independently verifies a replacement runtime. Legacy
bindings without recorded runtime evidence can still use paste. Direct request
wake has no universal empty-prompt or person-typing gate; reply-notice activity
debouncing is not such a guarantee. Unknown native enrollment evidence blocks
paste, but this does not make every legacy unknown runtime fail closed.

Core types nothing into a terminal with [a shell in front](request-response-v1.md#talk-completion)
that it can see.

Not shipped: a positive public readiness fence, that is an operation that says beforehand
that input is safe, and, for an ordinary direct send, a refusal because a person is typing
or because an unknown approval dialog is open. Core publishes no delivery projection for
Remote either; one would be advisory, not a dispatch lease. This work does not
reinstate mandatory hold: the remote channel's newer direct-by-default grants and
opt-in hold govern [#1055](https://github.com/tmt-ninja/tmt/issues/1055), which owns the
remote operation implementation and integration tests. Remote application
operations currently remain deny-all; pairing or presence alone does not enable
them. The channel API supplies no readiness fence. A busy native channel's valid queue
acceptance is not itself an unsafe-input refusal.

## Other operation details

`skills.install` publishes an extension's agent skills into the user's provider
skill directories, so send `consent: true` only after obtaining user consent.
Native extension installation publishes its release skills after binary consent.
`owner` is the extension name; each skill is
`{name, files: [{path, content}]}` with UTF-8 `content`, a top-level
`SKILL.md`, canonical `/`-separated relative paths (no empty or
`.`-prefixed segments, no trailing `/`), at most 64 files of 1 MiB each and
16 skills per call. Core's `tmt` and `tmt-inbox` cannot be claimed; the
first recorded owner of any other name keeps it unless `force: true` transfers
the name claim and backs up unmanaged target entries outside discovery in the
sibling `.tmt-skill-backups` directory. API-supplied names refuse unmanaged targets
with `SKILL_CONFLICT`, even if a name or owner resembles an official product.
Only core bundled and verified official release skills replace catalog names
without a prompt, flag, backup or target ownership/content check. Other names and
symlink destinations remain untouched. Immutable sources are validated before
publication. Errors are `SKILL_INVALID`, `SKILL_OWNED_ELSEWHERE`, `SKILL_CONFLICT`
(unmanaged target, invalid source or retired migration path), `API_CONSENT_REQUIRED`
and `SKILL_INSTALL_FAILED`. Repeating identical content at current links
changes nothing. `skills.remove` removes only links that still point at the
owner's content and reports anything else at a recorded target as `kept`. By default it
removes all of the owner's skills; `skills` limits it to 1 to 16 distinct names, and a
name the owner does not hold (or another owner does) is nothing to remove, like a
repeat. An empty, repeated or non-canonical selection is `SKILL_INVALID` and changes
nothing.
Ownership is bookkeeping between cooperating installers of one user, not
authentication: this local API cannot prove which extension is calling.

`references.resolve` answers batch reference lookups in one call. Unknown IDs
return `{id, found:false}` entries rather than errors, so an absent ID is never
confused with a failed lookup; more than 256 IDs or a non-canonical UUID is
`API_INPUT_INVALID`. Retired identities and rooms are `found` with `retired:true`.

`identities.status` returns self-reported status for many identities in one call,
in input order. Core applies expiry: `status.stale` is computed at read time, and an
expired status is still returned (stale) so a client can show it as such. Unknown IDs
are `{id, found:false}` entries, not errors. Each found row also has `session.activity`, the
same runtime-evidence-based object as [the list activity projection](#lifecycle-hooks).
An unverified runtime remains unknown; a missing identity has no `session` member. It never reports presence; join it with
`tmt ls --json`, which verifies tmux endpoints.

`changes.cursor` tells a client cheaply whether board-relevant stored data has
changed, so it can reload only then. The cursor advances with every committed
insert, update or delete of core's board-relevant durable records in this data root:
identities and their bindings, metadata, status, profiles and session state;
requests, their
attempts, responses, attention and notifications; rooms and their members;
dispatch receipts; hooks; host servers; orchestration configuration. The
[orchestration decision journal](orchestration-v1.md#decision-journal-and-storage)
is read on demand by event ID and does not advance this cursor. It is opaque:
compare it with the value
you last saw for equality only, never for order or distance, and never persist
it across data roots. It is not a subscription and carries no description of
what changed. It does not cover what core does not store as records: a pane's
live presence (a binding's verification time is an observation, not a change,
and a write that leaves every value the same is not a change either),
notebook files, configuration files, and any extension's own storage. The usage
sampler's records (consumption sources, buckets, rollup and family rows) advance
`usage` instead and never `cursor`, because a sampler tick is telemetry no screen
reloads for; `usage` is compared the same way. To read only the identities whose usage changed
since a `usage` value, pass it to [`consumption.changes`](#consumption-changes). A core before schema 74 returns
`cursor` alone and counts those writes in it. A client
that reloads on a changed cursor must still reload on its own interval for
those, and must treat `API_INPUT_INVALID` for this operation (an older core) as
"no cursor" and keep its interval.

For room creation use a new UUID and `expectedRevision:0`; updates use the current
revision. Refresh rather than blindly retrying a stale write. The returned resource
matches the `room` member of `tmt room show <id> --json`.

Ordinary recipient/room history lists default to 20 items (maximum 50). Pass `nextBefore`
unchanged as the next request's `before`. Concurrent new requests above that cursor
will appear on a fresh first page; final-state changes can appear when detail is
reread. This is not a live change feed. Reads never mark incoming work as read.
Ordinary history and detail include `final:{status:"withdrawn",reason,withdrawnAtMs}`
after [originator withdrawal](request-response-v1.md#originator-withdrawal).
This terminal state is not a recipient final or approval; consumers waiting on
a person exclude it. Original prompt/history and delivery status remain intact.
Every history item carries `origin`: `"person"`, `"automation"`, or `"unknown"` for
a request created before origins were recorded. A consumer treats `unknown` as a
person's request. Core records the value at creation and derives it from nothing
else, so neither a sender's name nor the message text can change it.
For submitted replies across rooms and recipients, call `requests.list` with
`{"originatorId":"<canonical UUID>","view":"results"}`. Both fields are required
and the view cannot be combined with `roomId`. Adding `recipientId` lists only that
recipient's finals with the same order, cursor and limits, so one agent's older
replies stay reachable past the newest page; a page then walks the originator's
submitted finals newest first until it has `limit` + 1 matches, which in the worst
case reads every retained final of that originator, and an older core answers
`API_INPUT_INVALID` for this form. The default limit is 8;
`limit` accepts 1 through 50. This view includes acknowledged submitted finals,
newest first by `(submittedAtMs, requestId)` descending. `nextBefore` is null
at the end or `{submittedAtMs, requestId}`; pass it unchanged as `before` with the
same scope. A preparation-time history cursor is invalid for results and vice
versa. Refresh the first page to discover newly submitted replies, including
late finals on older requests; continuation does not include newer submissions.

Results retain the ordinary history item fields: `requestId`, `roomId`,
`recipientId`, `sender`, request `kind`, `origin`, `preparedAtMs`, `delivery`,
`messageState` ([Message state](request-response-v1.md#message-state)),
`recipientAcknowledged`, `final`, and the unchanged prompt `preview`. They add
`responsePreview` (string or null) and `previewTruncated` (boolean). A retained
response preview is its first line, at most 160 Unicode scalar values / 640 UTF-8
bytes, with no appended ellipsis. CRLF, CR, LF and Unicode line/paragraph separators
end the line; other controls use the shared
[display normalization policy](request-response-v1.md#display-normalization).
Leading spaces remain.
`previewTruncated` is true when a line ending or the cap omits any original
content. Storage reads at most 644 response bytes per row, without loading full
bodies. An expired or unavailable final retains its honest submission/expiry
header with null `responsePreview` and false `previewTruncated`; expired request
metadata is omitted. The view uses one observation snapshot without housekeeping,
acknowledgment, retention renewal or other durable row changes.

To count what has answered an originator's messages, call `requests.list` with
`{"originatorId":"<canonical UUID>","view":"answers"}`; `recipientId` and `roomId` are
refused. It lists the originator's requests that earned an answer, newest first: a
submitted final (`answer:"final"`, at its submission time) or a passthrough's captured
turn in state `answered` (`answer:"turn"`, at its settle time;
[Passthrough](request-response-v1.md#passthrough)). A request is one or the other. An
unanswered, refused, pending or `no_answer` request is absent. Items carry metadata
only, `{requestId, kind, sender, recipientId, answeredAtMs, answer, revision, acknowledged, responseId?}`,
never a prompt, reply or captured text; `requests.show` returns those. `responseId` is the same id as
the captured turn's `answer.responseId`; a submitted final has none. Limits, snapshot and housekeeping
follow the results view (default 8, `limit` 1 through 50). One cursor orders both kinds by
`(answeredAtMs, requestId)` descending: `nextBefore` is null at the end or
`{answeredAtMs, requestId}`, passed unchanged as `before`; any other cursor field is
invalid. An older core answers `API_INPUT_INVALID`. The `results` view and reply
collection are unchanged and never include captured turns.

The person's conversation with one member is `requests.list` with
`{"view":"conversation","memberId":"<canonical UUID>"}`, plus optional `limit` (1 through
50, default 20), `before` and `since`; `originatorId`, `recipientId` and `roomId` are refused.
The viewer is the configured person: the identity `user.identity` resolves, read-only and
only when it already exists and is marked a person. The read never creates, marks or renames
an identity; without a configured person it is `API_UNAVAILABLE`, never wider history. The
caller cannot choose the viewer. Scope is the requests whose originator is the viewer and
recipient the member, or the reverse, outside rooms; the filter runs before the limit, so a
room message, a name or a membership grants nothing.

The response is `{viewerId, member, items, nextBefore, changePosition, changedSince?}`.
`viewerId` is the person's canonical UUID; a consumer keys its seen state on it and forwards
it nowhere. `member` is `active`, `unknown` or `retired`; the last two return no items.
Items are newest first by `(preparedAtMs, requestId)` and copy the results item fields
unchanged (`requestId`, `recipientId`, `sender`, `kind`, `origin`, `preparedAtMs`, `delivery`,
`messageState`, `final`, `preview`, `responsePreview`, `previewTruncated`), plus `direction`
(`toMember` or `fromMember`), `changePosition`, and `responseId` when the request has one.
There is no `roomId`, receipt, pane, cwd or provider data. `nextBefore` is null at the end or
`{preparedAtMs, requestId}`, passed unchanged as `before`; any other cursor shape is
`API_INPUT_INVALID`.

`changePosition` (on the response and on each item) and `since` are opaque strings matching
`^[A-Za-z0-9_-]{1,64}$`; anything else is `API_INPUT_INVALID`. A consumer stores and returns
them unchanged and never compares them. The position comes from the viewer's and member's
attention counters, the durable source behind the X `--after` cursor; no new counter exists.
A new in-scope request or a first final (a submitted reply or an answered passthrough turn)
moves it past every earlier value, including on a request older than the loaded pages. A
withdrawal does not move it yet. With `since`, `changedSince` is
`{count, more}`: the exact number of in-scope requests moved past `since`, capped at 50 with
`more:true`. A position from another viewer or member, one ahead of the counters, or one from
before in-scope requests left retention gives `changedSince:"unknown"`, never 0. A final
that expires with time is a read-time state, not a change. The read uses one observation
snapshot and never acknowledges, renews retention or runs housekeeping.

A marked outbound conversation item has a `keepReply` state: `pending`,
`kept`, `notKept` or `removed`. The field is absent on unmarked items.
`notKept` means no final could be kept for that exchange. Exact
`requests.show` includes `keepReply: true` for a marked exchange.

A room's own history, `requests.list` with `roomId` alone, adds the conversation view's
change fields with the same meaning and bounds (#6375): `changePosition` on the response,
optional `since`, and with it `changedSince` (`{count, more}`, capped at 50, or
`"unknown"`). Room items also carry `responsePreview` and `previewTruncated` as in the
results view. A room position counts the room's retained requests created or changed
after it: a new request, a delivery change or a final. A request that leaves retention
is not counted. A position from another room, one ahead of the store, or one from
before this core recorded room changes is `"unknown"`, never 0; on `"unknown"` the client
does its full read. A position names one store and is never carried across data roots.
The page, its position and the count come from one observation snapshot without
housekeeping. Talk between room members that is not scoped to the room never appears.

A submitted final means a reply exists, not that the work succeeded. Core does
not classify historical replies as question or blocked, or infer those categories
from body text or delivery failures. Extensions own those labels from their inbox
and status, and may join recipient/room UUIDs to their roster for member/squad
names. `requests.show` and `tmt result` remain the full-text reads.

Use `tmt x` and its revision cursor for attention, and the ordinary JSON commands
for identity, presence, room ls/show/retire, reply and result. Notes accepts a
saved identity UUID, never a caller-selected path, and does not initialize a file.

Identity hooks are durable identity-retirement subscriptions. A consumer
(lowercase letters, digits, `-` or `_`, starting with a letter, at most 64 bytes)
registers an opaque `reference` for one identity UUID; registering after
retirement is pending at once, and repeating a registration returns the current
state. Every operation is scoped to the named consumer: pages, attempts and
acknowledgments never see another consumer's hooks, and an unknown hook returns
`HOOK_NOT_FOUND`. Record an attempt before acting, act idempotently, and
acknowledge only after the action is durable; a failure leaves the hook pending.
`HOOK_NOT_PENDING` means the identity has not retired. Delivered is terminal:
repeated attempts and acknowledgments return `false`. These operations are not
identity-attributed writes and take no `identity`. An unknown identity UUID on
registration returns `IDENTITY_NOT_FOUND`.

`rooms.roster` reads an active room's non-retired members in the room's member
order. Each member is the identity summary from `tmt identity show --json`, plus
`metadata` (only keys starting with `metadataPrefix`, a literal prefix using the
metadata key grammar) and `status` as in `tmt identity status show --json`
(`null` when absent; expired status is returned with `stale: true`). One response
comes from a single consistent snapshot. It does not include presence: join it
with `tmt ls --room <roomId> --json`. An unknown or retired room returns
`ROOM_NOT_FOUND`, and a shared name returns `ROOM_AMBIGUOUS`; select by UUID.

Example conditional room write (replace the UUIDs with actual identities):

```json
{
  "version": 1,
  "operation": "rooms.write",
  "identity": "Alice",
  "input": {
    "roomId": "00000000-0000-4000-8000-000000000001",
    "room": { "expectedRevision": 0, "name": "Review", "memberIds": [] }
  }
}
```

### Answers and acknowledgment

Each `answers` item also carries `revision`, the sender's attention revision for the request,
and `acknowledged`, whether the sender has acknowledged that revision (one request at a time
with `tmt x ack`, or through the `x ackall` watermark). `acknowledged: false` is unread, for a
final and a captured turn alike: both raise the revision when the answer arrives, so an answer
on a request the sender had already acknowledged reads unread again.

`requests.ack` is a write whose envelope `identity` names the originator (anonymous is
`API_INPUT_INVALID`). For each `{requestId, revision}` it makes the acknowledgment `tmt x ack`
makes, one request at its exact revision, and settles the items independently, in order:
`acknowledged`, `already` (nothing to change), `conflict` with the request's `current`
revision (a newer answer arrived, so it stays unread) or `notFound` (unknown, expired or not
the caller's request). A call names 1 to 50 distinct requests, each with a positive
safe-integer revision, and any other input is `API_INPUT_INVALID` before anything changes.
A failure part-way (`API_UNAVAILABLE`) keeps the earlier items; repeating the whole call
reports them `already`. There is no acknowledge-all or acknowledge-through operation:
`x ackall` stays the CLI's explicit user command.

## Optional cross-extension uses

An extension can depend on another one for a single feature and still work without it. Core does not
install such a dependency; the feature checks for it when it is used, and core only answers whether the
other extension is installed and recent enough.

**Declaration.** An extension release may carry `TMT-USES.json` at the archive root (added through the
package's cargo-dist `include`). It is optional: no file means no uses, and every release without it stays
valid. It is covered by the archive checksum like the other release files; a release that carries a
malformed one is rejected before publication, and an installed one is inspected with the rest of the
release. At most 4 KiB of UTF-8 JSON:

```json
{
  "version": 1,
  "uses": [
    {
      "feature": "browser-access",
      "label": "Browser access",
      "extension": "remote",
      "requires": ">=0.1.0-alpha.1"
    }
  ]
}
```

- `version` is `1`. `uses` has at most 8 entries. The only optional top-level keys are `requiresCli` and `messageProtocols` below; other unknown keys and duplicate `feature` values are rejected.
- `feature` matches `[a-z][a-z0-9-]{0,31}`. `label` is 1 to 48 printable characters: no control,
  bidirectional-override or line-separator characters, so it is safe on one terminal line (the same rule
  as notice display fields).
- `extension` names an installable official extension other than the declaring one.
- `requires` is an exact minimum, `>=X.Y.Z` or `>=X.Y.Z-pre`, at most 64 bytes, compared with semantic
  versioning precedence (a prerelease sorts below its release). No other operator or range exists.

Core never interprets a feature; `label` and `feature` are display and lookup data from the declarer.

**Minimum CLI.** Version 1 may additionally declare one optional `requiresCli` string using the same
grammar, bound and Semantic Versioning precedence as `requires`. For example,
`{"version":1,"requiresCli":">=5.0.0-alpha.255","uses":[]}`. No declaration means no CLI minimum.
The native installer freezes the minimum as optional `requires_cli` in the installed receipt;
older receipts without it remain valid. The receipt value must match its verified declaration.

Before publishing a candidate extension, install and upgrade compare that minimum with the running
CLI build. A too-old CLI refuses before prefix, release, activation, receipt, link or skill changes,
retaining the existing command error envelope and one suggestion: `tmt upgrade` (the CLI keeps
its own channel and consent flow). There is no start-time or network compatibility check and no
automatic CLI upgrade. This comparison uses ordinary SemVer precedence: `5.0.0-dev` is newer than
`5.0.0-alpha.N`; release tooling's preparation-version ordering is separate.
Damaged repair checks the acquired, verified release's minimum before republishing and preserves the
prefix on refusal; healthy repair remains a no-op.

**Message protocols.** Version 1 may also declare optional `messageProtocols`: one to eight ascending
integers from 1 to 255, the Core message-protocol versions the extension's `message` command speaks.
Core reads it only from the installed, verified release, never freezes it in the receipt and never runs
the extension to probe it. No declaration means none. As with `requiresCli`, an older installer rejects the unknown key, so the supporting CLI must publish first.

`extension ls` determines CLI compatibility from the verified installed receipt only. A declared minimum adds
`cli: {requires, running, compatible}` to that extension's JSON row. An incompatible minimum adds one
dim human warning alongside the existing optional-use lines, without marking the installation damaged.
No declaration adds no `cli` field or warning. The supporting CLI must publish before extensions carry
`requiresCli`: older installers reject the unknown declaration key rather than ignoring the requirement.

**`extensions.uses`** answers from the installed receipts of the calling and the named extension. It reads
no network, application storage or extension process, and never installs or changes anything. `extension`
is the caller's own name and `feature` one it declared. The result:

| Field                                       | Meaning                                                                                                                                                                                                                                                                                                                                |
| ------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `feature`, `label`, `extension`, `requires` | The declaration, as written.                                                                                                                                                                                                                                                                                                           |
| `available`                                 | `true` when the named extension is installed, verified and at least `requires`.                                                                                                                                                                                                                                                        |
| `installed`                                 | The installed version of the named extension, or `null`.                                                                                                                                                                                                                                                                               |
| `reason`                                    | `null` when available, else `missing`, `tooOld` or `damaged` (installed but failing verification).                                                                                                                                                                                                                                     |
| `hint`                                      | One actionable line, empty when available: `<label> needs the <Extension> extension: tmt extension install <extension> --yes`; for `tooOld`, `... tmt extension upgrade <extension> --yes`; for `damaged`, a pointer to `tmt extension ls`, which lists the damaged entry with its path and the exact repair (it does not fail on it). |

A caller shows `hint` as its failure and keeps the rest of its features working. Errors are
`API_INPUT_INVALID` (a non-canonical name) and `EXTENSION_USE_UNDECLARED` (the caller has no managed
installation, or declares no such feature); a caller treats an error as "cannot check" and fails closed
with its message. The operation resolves the default installation prefix, the one `tmt extension` uses
without `--prefix`; an installation under another prefix is not visible to it. Same-user bookkeeping like
`skills.install`: the API cannot prove which extension is calling.

**Older core.** A core without `extensions.uses` does not list it in `capabilities`, and an unknown
operation is an error. A caller reads `capabilities` first (or treats the error the same way): the use
counts as "cannot check", and its message is to update tmt (`tmt upgrade --channel alpha --yes`). A release
that carries `TMT-USES.json` also needs a CLI that accepts the file: an older installer rejects an unknown
archive path, so the CLI release that supports it must publish before any extension release that carries it
(the same rule as skills trees). A caller checks a use when the feature starts (for example once at server
start) rather than on every request.

**Visibility and removal.** `tmt extension ls` lists each installed extension's `uses` (`feature`, `label`,
`extension`, `requires`, `available`, `installed`, `reason`) and prints one dim line per use. `tmt extension rm`
and an exact `tmt extension upgrade --to` name the installed extensions whose declared features stop working
because of the change, in the consent question and as `affects` (`extension`, `feature`, `label`) in JSON.
This is a warning only: the consent gate is unchanged and nothing is blocked.

## Command-line style

An extension CLI looks like core TMT by depending on the
[clistyle package](../go/internal/clistyle) (its only permitted TMT dependency) and
following the [CLI style](../design/cli-style.md). `<cli> help <command>` prints what
`<command> -h` prints. Print help, lists, messages and tables through the renderers of
that package.

An action that only makes sense in a full-screen surface is not a command, and
a hidden subcommand needs an allowlist entry with a reason that the extension's own
tests check: see [Hidden commands](../design/cli-style.md#hidden-commands). Agents never call a
hidden or `__` command, including the `__tmt-hooks` entry below, which only core
invokes.

## Lifecycle hooks

An extension can receive best-effort observations after core commits, once the
user runs `tmt extension hooks enable <name>` ([who approved it](driver-protocol-v1.md#trust-boundary)). Core then invokes the resolved
`tmt-<name>` executable with `TMT_EXECUTABLE` and `TMT_HOOK_DELIVERY=1` set:

- `__tmt-hooks 1 capabilities`: print `TMT-HOOKS/1`, then one capability token per
  line (for example `lifecycle_observations_v1`), within one second and 1 KiB.
- `__tmt-hooks 1 observe`: read `{"version":1,"events":[...]}` from stdin. Events
  are `identity.created`, `identity.renamed` and `identity.retired`
  (`identityId`, `lifetime`, `retired`) and `room.created`, `room.updated` and
  `room.retired` (`roomId`, `revision`, `retired`). A rename carries no names;
  read the current name with `tmt identity show <identityId>`.

- `__tmt-hooks 1 context` (capability `context_v1`): read
  `{"version":1,"identityId":"<uuid>"}` and print `{"summary":"<text>"}` (at most
  240 characters) or `{"summary":null}` within the shared 300 ms deadline. It is
  asked only for a verified, bound identity. Do not mutate TMT state, migrate
  databases or start services. Bounded bookkeeping in the extension's own
  private cache is allowed within the same deadline.

The page extension answers `lifecycle_observations_v1` only: an `identity.*` or `room.*` observation
rewrites its owner-only marker `<dataRoot>/colab/agents-changed` and nothing else, and its
running serve then syncs agent pages from the public `ls --json` and `rooms.roster` reads
([Agent pages](../extensions/tmt-page/contracts/colab-v1.md#agent-pages-7522)). Without
hooks the serve still syncs at start and every 10 minutes.

The public `ls --json` identity rows optionally expose
[`runningDriver`](identity-status-v1.md#list-runtime-driver) for a freshly observed
Running runtime with a matching admitted session on the current active binding.
Use that projection for current driver evidence; the existing `driver` may name a
remembered harness. The linked contract owns presence and omission semantics.

The public `ls --json` identity rows expose `session.activity`:
`{"state":"unknown","sinceMs":null,"lastActivityMs":null,"providers":{}}`.
Working/idle are the last admitted main-turn start/end from TMT's synchronous
provider hooks, written by `tmt setup` or composed by a `tmt run` launch, while core
process evidence can establish ended and `paused`: the recorded agent process is
suspended by job control (Ctrl-Z, `SIGSTOP`), on any host. `paused` carries
`holdsTerminal: true` when the agent still has its pane's terminal, as after a signal to the
agent alone: no shell reads what is typed there, so `fg` does not help and `tmt restart` does.
The key is absent otherwise, and for built-in terminals. `waiting` records Claude's exact
`Notification` with `notification_type: "permission_prompt"`, observed through the
same consented hooks. Claude may delay that notification (normally about six
seconds); TMT does not infer a prompt from pane text. Claude's form hooks also set
waiting: `PreToolUse` for `AskUserQuestion` or `ExitPlanMode`, and `PermissionRequest`
for any other tool.
They record the form (see [Provider forms](#provider-forms)) and decide nothing.
`PostToolUse`, `PostToolUseFailure`, `UserPromptSubmit` and `Stop` clear waiting
through the existing admitted-event transition. A refused question ends the wait when
Claude reports `idle_prompt` and a fresh screen of that same session shows an
empty input line. An earlier observation, a draft, an open question or an
unrecognised screen cannot clear waiting. No timer ends the wait.
A tool completion cannot reopen an idle turn. A Stop that a Digest checklist blocked ends its
turn here, and the provider's continuation shows no activity of its own: the Digest idle
opportunity treats the seat as working until that continuation's own Stop, the next prompt or the
end of that provider run, without changing the recorded state. Duplicate phases do not renew
timestamps, except that a verified uncorrelated prompt admits a new turn even if the
preceding activity is still working. These events record the last admitted observation, not a count of
parallel pending approvals, and never decide or answer a permission request.
Claude reports waiting; Codex does not report it in this contract. Consumers show
waiting only when `state` says `waiting`; no per-session capability is exposed.
Missing proof gives unknown. Timestamps are local accepted observation times;
`lastActivityMs` is not a heartbeat and has no stalled threshold. Provider-only
extras are currently empty. The Stop hook included in consented `tmt setup`
supplies end events. For Codex, an interrupted turn ends through its turn-correlated
`Interrupt` hook, which is activity only and installed with the lifecycle hooks. It runs
as Codex's hook trust policy allows: an ordinary unmanaged definition runs only after the
user trusts it in `/hooks`, and TMT never grants or bypasses that trust. While Codex skips
it, the last admitted activity stays unchanged. `--no-usage` disables usage
collection (not this activity observer, nor the agent's answers) and preserves that choice;
`--usage` re-enables it. Legacy recorded lifecycle-only installs remain disabled
until explicitly enabled. `tmt setup [provider] --status` reports the installed
collection state without changing it. Absent end events never cause an inferred
idle transition. Extensions
must use this public projection rather than inspect core state.

Public `ls --json` also exposes the remembered driver's optional
`resume.consumption`: cumulative completed-request input/output, cached input as
a subset, optional cache-write and request/turn model attribution, optional Codex
`rateLimits`, `credits`, `serviceTier`, epoch/sequence, observation time and explicit
completeness/gap.
It is separate from `resume.usage` (context size). Consumers baseline on first,
epoch-change, gap or decreasing-counter observations; absent evidence is
unavailable. Counter times are not heartbeats. Foreground sampling can expose accepted
completed-request evidence before the main turn ends; it does not estimate
unreported in-flight usage. See [consumption history](#consumption-history) for
the bounded public seed and coverage contract.

A row's live context use is `resume.usage` (`{tokens, windowTokens?, observedAtMs}`) while
`runningDriver` is present; without `runningDriver` show none. An absent `windowTokens` (Claude)
means no window, and unknown is never 0. `observedAtMs` is the local time of the turn-end or start
observation that stored it, so a value seen mid-turn belongs to the previous turn; a later read of
the same tokens and window keeps the time it was first read. Stored usage
carries no process incarnation; `runningDriver` and the driver's start clearing it are the fence.

<a id="last-observed-model"></a>
`resume.observedModel` is `{model, observedAtMs}`: the **last observed** model, which an
admitted provider event reported, and its local accepted observation time. It is a recorded
fact, not the current model and not liveness evidence. A Codex `/model` change shows only at
the next turn event, with no time bound.

- Codex prompts, Stops and main-agent interrupts carry it; a subagent event never supplies it.
- A start of either provider sets it from the start's own reported model, or clears it.
- Claude turn events carry none, so a Claude session shows its start's model.
- A rejected or duplicate event never changes it. An admitted event without a valid model keeps
  the earlier observation and its time.
- The key is absent, never null, while nothing is recorded. It can also be lost when the
  bounded driver state evicts it, or when an older `tmt` replaces the state.
- It never changes `resume.model` (the starting-hook model that a resume launch replays) or
  `resume.consumption.modelId` (the model of the last accepted completed request or turn).

See [the identity and bindings reference](../.agents/skills/tmt-core-runtime/references/identity-bindings.md#consumption-and-context-usage) for exact fields, provider
normalization and bounded-source limitations. Extensions read these public
projections, never provider transcripts or private driver state.

An admitted Claude/Codex Compacted SessionStart adds a core-owned reminder to
re-read and update the saved identity's notes. Global boolean
`notes.compactionReminder` defaults to `true`; `false` suppresses it. Temporary,
unbound and stale sessions receive none. The reminder quotes an existing notebook
path as data, or supplies `tmt notes path --identity '<UUID>'` for a missing,
unsafe or excessively long path. Hooks never initialize or read/write notebook
content. The complete reminder shares SessionStart's 4096-byte aggregate limit;
optional extension summaries and role data are trimmed before it. This changes
core context only. Every SessionStart context, including after a compaction, also lists up to three of the
oldest unanswered requests that were already delivered, each with its sender, a one-line preview and its
receipt-bound reply command (or, while the running turn records the reply, a line that says so), then the total and the `tmt inbox` command. A request Digest still holds
is only counted, never previewed. The output limit drops the newest listed request first, after
extension summaries and role text, and always keeps the total. Extension
Compacted observations retain their existing contract.

Provider prompt submission also requests this context for an already verified
current session. `UserPromptSubmit.additionalContext` carries one line while requests
still wait for this identity's reply, by the [`tmt inbox` rule](request-response-v1.md#inbox-and-answer):
their count, the oldest one already shown with its sender, and the `tmt inbox` command. It is
omitted at zero, and a request whose reply the running turn already records is not counted. Reading, delivery and acknowledgment do not remove a request from it; only an
answer, withdrawal or expiry does. The hook neither retrieves nor acknowledges anything. Then come optional extension summaries,
which truncation removes first; startup identity context remains at SessionStart. Installing the prompt hook requires a consented `tmt setup` run.
Both paths share the aggregate 300 ms callback deadline inside the provider
hook's existing supervised deadline. Unknown, stale or unbound sessions receive
no extension context. Stop does not request context. Truncated prompt context
includes the same shortened-output notice as startup context.

A start admits its session before its identity context is ready. That write also records
that the session is owed the text, and the hook clears the record before it prints. A
start that runs out of its 2 s, fails or is killed before that leaves the record, and the next
prompt of the same session (for Agy, its next model call) carries the text once, before the
prompt's own context, with reason `budget_timeout` on the launch unless it already has one.
A text that would not fit whole waits for a later prompt, and a write that fails never holds
back the prompt or its own context. A start that reports before its launch is
admitted owes its text from that admission on. A record of another session is dropped, and an
unbind, a move or the launch of another session ends it. One gap stays: a hook killed between the clearing and the print
loses the text, because the other order could send it twice. Pi's hook answers in the
same way, but its extension does not read hook output, so no context reaches a Pi agent.

Summaries are untrusted informational text. TMT attributes them by extension name,
escapes them and labels them `(informational)` when they reach an agent's
context; never phrase a summary as an instruction.

Observations may be dropped, repeated or delivered after later changes; treat
them as a prompt to reconcile, not as a log. Output is ignored, and the exit
status never affects the command. All observers of one command share a 500 ms
deadline. Calls to `tmt` made while `TMT_HOOK_DELIVERY` is set emit no further
observations. Replacing or re-permissioning the executable suspends delivery
until it is enabled again.

## Digest policy and checklist

All operations below use version 1 and name neither envelope `identity` nor
`originator`. This is a trusted same-user process seam, not authentication.
Squad owns user/lead authorization and duration syntax; it passes the recorded
owner UUID. Provider adapters must admit their exact launch's turn boundary before
claiming. Core never reads Squad configuration or installs provider-global hooks.

| Operation                  | Input                                                                                                 | Result                                                                                                   |
| -------------------------- | ----------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `digest.policy.set`        | `identityId`, `ownerIdentityId`, `setterIdentityId`, `expectedRevision`, `untilMs`, `maxHoldMs`       | policy view                                                                                              |
| `digest.policy.clear`      | same UUID/revision fields, without `untilMs`                                                          | cleared policy view                                                                                      |
| `digest.policy.show`       | `identities`: 1–256 active UUIDs                                                                      | `policies`: views in input order                                                                         |
| `digest.wake.step`         | `budgetMs` (1–60,000), `limit` (1–256), whole integers                                                | `state`, nullable `identityId` / `nextAtMs`, `projection:"incoming_summary"`, frozen counts when claimed |
| `digest.checklist.dueNow`  | `identityId`                                                                                          | `identityId`, `heldCount`, `throughSequence`                                                             |
| `digest.checklist.flush`   | `identityId`, optional `whenBusy` (boolean)                                                           | `identityId`, `state`                                                                                    |
| `digest.stats.show`        | `identities`: 1–256 active UUIDs                                                                      | `stats`: views in input order                                                                            |
| `digest.checklist.read`    | `identityId`, optional `checklistId`, `limit` (default 32, 1–128), `after` (default 0)                | bounded ordered page                                                                                     |
| `digest.checklist.history` | `identityId`, optional `checklistId`, `limit` (default 32, 1–128), `after` (default 0)                | content-free settled checklist evidence                                                                  |
| `digest.checklist.claim`   | `identityId`, `opportunity`: `turn_boundary` or `idle`                                                | `claimed:false` or a sealed checklist, page and bounded `text`                                           |
| `digest.checklist.settle`  | `identityId`, `checklistId`, `attemptToken`, `outcome`: `delivered`, `definitely_unsent`, `uncertain` | `changed`, `state`                                                                                       |
| `digest.wakeTurns`         | `fromMs`, `throughMs`, optional `identityIds` (0–256), optional `limit` (1–1,000, default 1,000)      | ended wake-up turns with measured tokens; see [Digest wake-up turns](#digest-wake-up-turns)              |

UUIDs must be canonical and active; revision/expiry/cursors are nonnegative JS-safe
integers, a set expiry is strictly future, absent revision is 0. A clear advances
the revision and stores expiry 0. Unknown fields (including `everyMs`) are refused.
Views contain `identityId`, `revision`, `active`, `digestUntilMs`, `remainingMs`,
`heldCount`, pinned `ownerIdentityId` and `setterIdentityId`, `maxHoldMs` (null until
a set records one) and `activeChecklist` (null or an unsettled claim). `maxHoldMs` is
optional on a set: the rule owner's limit on how long the oldest held message waits
(1 through the JS-safe maximum; a clear cannot carry one). Core adds it to the oldest
held arrival to state a held message's latest send time
([Message state](request-response-v1.md#message-state)). Held count is the number of messages Core
will still deliver by itself, including the open ones of that active claim: incoming requests that
still accept an answer, unread announcements, and unread replies and timeout notices. An answered,
withdrawn, expired or acknowledged message leaves it at once. A
[quiet reply](request-response-v1.md#reply-and-result-commands) counts only when it answers a low
message, because only then it has a delivery time of its own, and for at most 24 hours after it
arrived. A person's held count is 0.
Current orchestration receiving replaces an old interval cap or removes a stale
auto cap while Focus/Sleep withholds the item; a prior lease cannot promise release
through a current hard receiving restriction.
Policy conflicts return `DIGEST_REVISION_CONFLICT`; refresh before another write.

A read without a checklist ID shows the unclaimed part of the held count. A sealed read includes
its retained membership regardless of settlement; later arrivals stay outside it.
Each item includes `sequence`, `requestId`, `kind`, `source`, `createdAtMs`, sender
UUID/name, `fromUser` (true when that sender is marked a person, which only an item
held before the mark can show), `urgent`, bounded `preview` of the message, optional
`remoteDevice` for Remote attribution, optional `replyCommand`/`inspectCommand`,
and a bounded `resultPreview` for finals. Optional `contextTokensAtArrival` and
`contextObservedAtMs` preserve the receiver's latest recorded, readable driver
usage when the reference first entered hold. They are absent when evidence is
unknown, stale, pending resume, unsupported or from a future observation. The
snapshot does not refresh the provider or change on retry. Page fields are `identityId`,
`checklistId`, `activeChecklist`, `items`, `total` (remaining from this cursor),
`remaining`, `nextAfter` (null at the end). Continue with the same scope and the
returned sequence cursor. Canonical retention still applies.

A successful claim returns `{claimed:true,checklist,page,text}`; the checklist
contains `checklistId`, `identityId`, `attemptToken`, `throughSequence`, `state`,
`createdAtMs`. `text` is the whole paste (every sealed item with its complete message
or reply body, at most 32 KiB; [request-response](request-response-v1.md#digest-delivery-windows)
owns the framing), and `page` lists exactly the sealed items. A claim seals only the
ordered prefix that fits that cap, so `throughSequence` can be below the newest held
item. If the idle prefix would exclude the first item eligible to start delivery,
fitting begins at that item and leaves the skipped items pending. A competing or empty claim returns no transport permission. The
`idle` path verifies actual live idle evidence. While Digest is active, ordinary items must be
in the range previously marked by `digest.checklist.dueNow`. That operation
captures the current retained, unclaimed range atomically without changing policy
revision/expiry. Later ordinary arrivals stay held on the idle path until another
due-now call or policy expiry/clear. Low incoming items can join a delivery
even outside that range. They cannot start idle delivery until their own
[deadline](request-response-v1.md#talk-priority), even if marked due. A recipient
turn can release them earlier. An empty call returns count/sequence 0. Duplicate calls
with no new arrivals keep the same range; definitely-unsent membership remains
eligible for a later independently admitted opportunity. `turn_boundary` retains
its broader ordinary eligibility and relies on the admitted provider adapter.
Both paths recheck [orchestration receiving](orchestration-v1.md#receiving): Sleep
admits no items and Focus seals only urgent Incoming membership. Direct receiving
restores ordinary eligibility even before an old lease is cleared. A due-now or
`whenBusy` flag never bypasses these gates. Due-now grants no transport permission and starts no worker. The [unified clock](orchestration-v1.md#unified-clock) runs Digest's timed work.

[`digest.wake.step`](orchestration-v1.md#incoming-summaries-and-wake-spacing)
admits at most one Incoming summary through the existing Digest claim/transport/
settlement owner. Pending summary flushes and provider hooks stay UUID-pinned,
share its persistent admission clock, and may defer. Summaries carry counts only,
never request bodies, member IDs, receipts or captured input, and terminal
notification evidence never authorizes reoffer. Ordinary checklists retain the
existing full projection.

`digest.checklist.flush` offers one existing idle-delivery opportunity for the exact
active identity UUID, without name or pane resolution. Core reuses its ordinary
live-session, readiness, claim, transport and settlement checks; it is not a
readiness grant. The one option, `whenBusy` (a boolean, false by default; any other
type or an unknown field is refused), replaces only the live-idle evidence with the
exact verified live binding and session, so an extension's cap can offer a held
backlog to an agent that is busy or never reports its activity. The approval and
host guards, the claim, the seal and settlement are unchanged, `nothing_due`
means no unclaimed range is eligible, and `not_idle` then means no live session. It delivers
what an ordinary message already delivers to a busy agent, never more.

Before the first turn of Claude or Codex, flush can use an admitted launch
of the exact process, with the matching conversation on resume, no activity
from that process and an empty input line on its screen. They are read again directly before
the send. A dialog, a draft, a running turn, or a screen that cannot be read or
is not known answers `not_idle`. A status row that a narrow window broke
counts as one row only when every break is where the window's width forces it. Its activity stays unknown for every other reader.
For a new agy or Pi launch without a conversation, the same launch and host
checks apply. Their screen reading holds delivery only for a recognised question.

The operation reads the configured paste-to-Enter delay, starts
no timer and returns no message or captured pane text. `state` is `nothing_due`
when no unclaimed range is mechanically eligible, `not_idle` when no idle claim
(or, with `whenBusy`, no live session) is admitted, `delivered` after successful settlement, `uncertain` after uncertain
transport, or `unavailable` after definitely-unsent settlement. Errors remain
ordinary API errors. A competing or uncertain sealed checklist is never replayed;
the result is not a retry lease.

For [stalled full idle claims](../extensions/tmt-digest/contracts/digest-tick-v1.md#stalled-idle-claims),
flush can settle the exact sealed attempt as `uncertain` without sending,
adding `reason: "stale_idle_claim"` to that response. The sealed membership
remains unavailable for automatic replay.

Stats contain `identityId`, `heldCount` (as in the policy view),
`oldestHeldAgeMs` (of the messages in that count, null with none), `deliveredDigests`, `dueCount`,
`nextEligibleAtMs` and `observedAtMs`. Ages use retained timestamps, never content.
With pending low incoming items or quiet answers to low messages and no active claim, stats also include
`lowCount`, `lowDeadlineMs` (earliest deadline), and `oldestNonLowAtMs`
(oldest other pending arrival, null if none). These fields are absent otherwise.
`dueCount` counts the unclaimed held messages that are mechanically eligible and is 0 during an
active claim, so it never exceeds `heldCount`. `nextEligibleAtMs` is observation time for a due range, the earlier
known priority deadline, receiving boundary or policy expiry for held future eligibility, or null with no pending work/an active claim; it is
neither a live-readiness guarantee nor the extension's configured send deadline.
The delivered counter increments once on the first successful `delivered`
settlement, never on claim, definitely-unsent or uncertain. It survives checklist
pruning/restart; migration seeds only successful retained historical checklists,
because already-pruned history cannot be reconstructed.
Settlement is exact-token and idempotent; an opposite terminal outcome returns
`DIGEST_STATE_INVALID`, a wrong scope/token `DIGEST_ATTEMPT_MISMATCH`.
Existing request housekeeping prunes empty delivered/definitely-unsent checklist
records after the metadata age floor; retained member links follow canonical
request retention. Settlement idempotency lasts while the record is retained.
Claimed and uncertain records remain discoverable even after members expire.
A crash after claim remains unknown until inspected; no elapsed time reopens it.
See the [delivery contract](request-response-v1.md#digest-delivery-windows).

### Digest checklist history

`digest.checklist.history` v1 is a content-free, storage-only observation over
existing retained checklist records, not a complete archive. It never claims,
delivers, acknowledges, refreshes provider evidence, prunes or renews retention.
The normative [history vectors](digest-checklist-history-v1.json) pin full rows.
Summary rows additionally carry optional
`projection:{kind:"incoming_summary",incomingCount:N,urgentCount:K}` metadata;
counts are frozen at claim and do not assert that member bodies were delivered.

A settled checklist can also carry optional `discipline` evidence for
[reminder thresholds](../extensions/tmt-digest/contracts/digest-v1.md#discipline-reminders).
`observed` and `skipped` are arrays of team-qualified rule IDs. `selected`
is the first eligible enforced ID. Its `result` is `attached`, `no_space`
or `unknown` when rendering evidence is unavailable. Empty fields are
omitted. Attachment describes the rendered attempt, never confirmed receipt.
No rule prompt or checklist text appears in this evidence.

Input is a canonical active `identityId`, optional canonical `checklistId`,
`after` (default 0, nonnegative JS-safe integer) and `limit` (default 32, 1–128).
Envelope identity/originator and unknown fields are refused. No name resolution
or transport authorization is performed.

Without `checklistId`, `after` is a **settlement sequence**. Each checklist receives
one sequence from Core's existing durable change cursor in its first terminal
transition transaction, independent of timestamps; retries preserve it. Only
settled records with a known sequence greater than `after` are listed, ordered
by that sequence. Claimed-but-unsettled records do not appear. Late settlement
receives a newer sequence even if its claim predates the collector's last read
or the wall clock moved backwards. Unrelated Core changes can leave sequence gaps.

The result contains `identityId`, `observedAtMs`, `throughSequence` (the snapshot's
durable change-cursor watermark), `retainedFromSequence` (oldest surviving known
settlement sequence, or null), `legacySettledCount` (surviving terminal records
without an assigned sequence), `deliveredDigests` (the existing cumulative counter),
`checklists` and `nextAfter` (last returned settlement sequence when more records
remain, otherwise null). At end of enumeration, collect through `throughSequence`;
future terminal transitions receive higher sequences. Finish any member-input
continuations before committing that collector watermark.

Each checklist has `checklistId`, `settlementSequence`, `claimedAtMs`,
`settledAtMs`, `outcome`, `opportunity`, `sealedCount`, `retainedCount`,
`membershipComplete`, `items` and `nextItemAfter`. `outcome` is `delivered`,
`definitely_unsent` or `uncertain`; `opportunity` is `idle`, `turn_boundary` or
null for unknown historical claims. Claim captures original `sealedCount` and
opportunity; the first terminal transition records settlement time/order atomically.
An identical settlement changes neither. Legacy facts remain null, and terminal
records predating sequence collection are counted as legacy rather than assigned
an invented historical order.

`retainedCount` counts the complete currently visible sealed membership, independent
of the returned input page. `membershipComplete` is true only when a known original
sealed count equals it. It does not imply complete context evidence or a complete
history window. Definitely-unsent settlement releases membership; its count remains
known but inputs are unavailable. Expired request metadata hides member inputs
immediately, even before physical cleanup. Existing checklist/request pruning stays
unchanged. The oldest surviving sequence is not a coverage guarantee, and absent
records cannot be reconstructed from the cumulative delivered count.

Each input is only `sequence`, `createdAtMs`, `contextTokensAtArrival`,
`contextObservedAtMs` and `phaseAtArrival`. Context fields are nullable immutable hold-time observations;
missing context is unknown, never zero. `phaseAtArrival` is the recipient's verified
driver activity phase when Core held the message (`working`, `waiting`, `idle`), or
null when unknown, including references held before schema 94. No body, preview, request ID, receipt,
reply/inspection command, attempt token or provider locator is returned.

An enumeration page returns at most `limit` checklists and **128 member inputs in
total**. Ordinary checklists stay inline: the page ends before a subsequent batch
would exceed the input budget. If the first batch itself has more than 128 visible
inputs, its first 128 are inline and `nextItemAfter` names the last input sequence.
Resume through the **same operation** with `checklistId` and `after` equal to that
input cursor; in this scope `limit` bounds inputs, `nextAfter` is null, and the
checklist's settlement sequence stays unchanged. A scope mismatch is refused;
unsettled or legacy terminal records without a sequence return no checklist.
`nextItemAfter` is null at input-page end. Both scopes read one SQLite snapshot;
membership may expire between pages and clients must check completeness on each.
The fixed numeric/UUID fields and these bounds keep encoded pages below 128 KiB,
within Digest's existing 1 MiB Core subprocess capture limit.

### Digest wake-up turns

`digest.wakeTurns` v1 is a read-only, storage-only page of measured wake-up turns
(#6453). A wake-up turn is the first main-session turn that began after one or more
requests were handed to their recipient (the turn `requests.show` reports as
`working`). The hook transaction that admits the turn's start and end records it;
nothing reads a transcript, prices tokens or renews retention.

Input is `fromMs` and `throughMs` (nonnegative JS-safe integers, `fromMs` ≤
`throughMs`), optional `identityIds` (0–256 canonical UUIDs; empty means every
identity) and optional `limit` (1–1,000, default 1,000). Unknown fields are refused.

The result is `fromMs`, `throughMs`, `more` and `turns`: ended turns whose
`endedAtMs` falls in the range, oldest end first, each with `identityId`,
`startedAtMs`, `endedAtMs`, `requestIds` (the handed-over requests the turn carried),
`measured`, `tokens` (`inputTokens`, `outputTokens`, `cachedInputTokens`, or null when
no sum was kept) and `byModel` (`modelId`, `inputTokens`, `outputTokens`,
`cachedInputTokens` rows, plus an optional `cacheWriteTokens` and `cacheWrite1hTokens`; or
null when the split is unknown). `cacheWriteTokens` is a subset of the row's input, present
only when every bucket of the turn reported it for that model and the start bucket's share
comes out without going negative; otherwise it is absent, never 0. `cacheWrite1hTokens`
comes out the same way within the turn's `cacheWriteTokens`, and is absent when it is 0. `more` means the next
page starts at the last `endedAtMs`; a turn ending at that instant can appear twice.

`tokens` is the sum of the identity's 5-second usage buckets over the turn, less what
its start bucket already held when the start read was taken. `measured` is true only
when both boundaries carried a usage read and continuous, complete reads cover the
whole span between them; otherwise the sum is partial and must not be shown as exact.
A turn whose end was never admitted is closed unmeasured by the next turn start.
Reasoning tokens are not in the usage record. Turns are kept 30 days after they end;
history before schema 94 has none.

## Kept replies

`keptReplies.list`, `keptReplies.show`, `keptReplies.remove` and `keptReplies.add` use the
configured-person admission of `requests.list` with `view:"conversation"`.
The envelope names neither an identity nor an anonymous originator.
A kept reply for a retired agent stays under that agent's UUID and remains
available to its owner. A new identity with that name inherits nothing.

List accepts an optional exact canonical `memberId`, `limit` from 1 through
64 (default 32), and `before` as the prior page's `nextBefore`.
Items are newest first by `(atMs,key)` and carry `key`, `memberId`, `source`
(`sent`, `request`, `passthrough` or `terminal`), `atMs`, and an excerpt of at most
160 Unicode scalars. `nextBefore` is null or `{atMs,key}`. The key for an
answer is the request ID or an opaque capture key for direct typing.

For a sent message, prefix the complete request ID with `msg_`, giving
`msg_req_<uuid>`. Add accepts the configured person's retained local one-to-one
input even before an answer arrives. The item has source `sent`, the recipient's
`memberId` and the original preparation time as `atMs`. Show returns the exact
input with `truncated: false`. The input and answer use separate keys and slots.
Removing either leaves the other unchanged.

Show reads the item by `key` and returns `key`, `memberId`, `source`, `atMs`,
`text`, and `truncated`. Remove by `key` drops only the keep and returns
`{key,removed:true}`. Both return `KEPT_REPLY_NOT_FOUND` when that key is
unavailable to the person.

Add returns the kept item as List shows it. A request ID keeps its answer when the
person sent the request. A capture key for the answer to a linked passthrough
keeps that request instead, and the item carries its request ID, so one
answer uses one slot. Any other capture key keeps the terminal final unless
it answers a message someone else sent. What is pinned, the retention and the
64 limit are those of a keep marked when sent. Adding an item already kept
returns it unchanged. After Remove, an explicit Add keeps the answer again
while it is still retained.

| Code                   | When                                                          |
| ---------------------- | ------------------------------------------------------------- |
| `KEPT_REPLY_NOT_FOUND` | Show, Remove, Add: the key is unknown or its text has expired |
| `KEPT_REPLY_NOT_YOURS` | Add: the request belongs to someone else                      |
| `KEPT_REPLY_NO_ANSWER` | Add: the request has no answer yet                            |
| `KEEP_REPLY_LIMIT`     | Add: the person has 64 kept or pending items                  |

An older Core answers `keptReplies.add` with `API_INPUT_INVALID`. None of
these operations acknowledges a message.
The [request lifecycle](request-response-v1.md#kept-replies) defines what
can be pinned and how long it stays.

## Digest rules and rhythm

Go Core exposes `digest.rules.list|show|history|set|revert|delete|evaluate|dry-run|effect`
(one operation per suffix) and `digest.rhythm` through the v1 envelope.
The rule actor comes from the verified caller, never an input identity.
See [rule definitions](../extensions/tmt-digest/contracts/digest-v1.md#team-rules)
and [rhythm counts](../extensions/tmt-digest/contracts/usage-v1.md#rhythm).

### Digest rule counts

`digest.rules.counts` is a local-only v1 read. Its input requires exactly
`team` (room name or UUID) and `teamId` (matching active room UUID). It uses
the verified rule-list reader with no binding reconciliation. A verified local
recorded user or a verified member of that room may read. No explicit identity,
seat, rule filter, caller time or window is accepted. No Remote grant, network
member or `ext.use` scope authorizes this operation.

The response contains `teamId`, `fromMs`, `throughMs` and `items`. Core sets
`throughMs` from its clock and `fromMs` to 24 hours earlier. Both bounds are
inclusive Unix milliseconds. The current list limit of 256 definitions applies.
Each current timer has one item with `id`, `revision`, `kind` (`timer`) and four
nullable integers, `run`, `queued`, `skipped` and `lastRunMs`. Join to the same team, ID, kind
and revision in `digest.rules.list`. No payload, individual seat, event or
polling timestamp is returned. Unknown, suppressed and inapplicable fields are
null. See [measurement rules](../extensions/tmt-digest/contracts/digest-v1.md#rule-counts).
