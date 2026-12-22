# Digest extension contract v1

Digest owns individual member settings. It uses public Core commands for identity
and configuration-path discovery; it never reads Core storage or configuration files.

## Settings

`tmt digest <member> <duration>|auto|off|default` resolves a saved identity name or
exact UUID. Values are positional. Digest imposes no squad or lead restriction.
`default` removes the override and its current attribution; the member then inherits
the global default. Explicit `auto` remains an override even when the global default
is a duration. `off` disables the member's configured digest mode.

### Global switch

`tmt digest global off` turns Digest off for everyone and `tmt digest global on` turns
it back on, by writing `enabled = false` (absent means on, and a fresh install is on).
While it is off every member is handled as `off`: nothing is held or merged, held
messages are offered for delivery one by one, and no stored member setting or default is
changed; they apply again when it is on, so a non-auto default survives off and
on. The tick keeps running while it is off, so turning it on needs no restart. Both
commands then start one `tmt digest tick` now, detached, so the change lands without
waiting for the next minute (a tick that is already running re-reads the settings within
a second). A legacy `default = "off"` also counts as off; `global on` rewrites it to
`auto`. `enabled` must be a boolean, and a malformed file is refused without a change.

The file is `digest.toml` beside the global configuration file reported by public
`tmt config show --json` (normally `~/.config/tmt/digest.toml`). Missing files inherit
the shipped defaults. `tmt digest global <duration>|auto` saves the global
`default`, records who set it and turns Digest on; `flushCount` is TOML-only, with no CLI flag:

```toml
default = "auto"
# enabled = false        # the global switch; absent means on
defaultSetByIdentityId = "20000000-0000-4000-8000-000000000001"
defaultSetAtMs = 1791629000000
flushCount = 10

[members.10000000-0000-4000-8000-000000000001]
mode = "20s"
setByIdentityId = "20000000-0000-4000-8000-000000000001"
setAtMs = 1791629000000
```

### Auto caps

`auto` ends a hold at its latest after `maxWait` since the oldest held message, or once
`maxCount` messages are held, whichever comes first. `maxWait` is a duration from 30s to
1h (default 5m) and `maxCount` a whole number from 1 to 100 (default 5). They are set
with `--max-wait` and `--max-count` on `tmt digest global auto` (every auto member without
its own) and on `tmt digest <member> auto` (that member); a value left out keeps the stored
one, then the global one, then the default. Out-of-range values exit 2 before anything is
written. The keys are top-level `maxWait` / `maxCount` for the global caps and the same
keys inside a member row whose `mode` is `auto`; a cap beside any other mode is refused,
choosing another mode for a member drops its caps, and a new global default keeps the
global ones.

`default` and member `mode` accept `auto`, `off` or a positive duration. Durations
use ms/s/m/h/d, or bare seconds; decimals have at most nine fractional digits and
must resolve exactly to at least one
millisecond and at most 9,007,199,254,740,991 milliseconds. `flushCount` is a positive
integer (zero is invalid), defaults to 10, and applies only to interval mode.
Member keys and setter IDs are canonical identity UUIDs.

`defaultSetByIdentityId` and `defaultSetAtMs` follow the same rules as a member's
attribution: the setter is absent when Core cannot identify it, and a write with no
identifiable setter removes a previous one rather than keeping a stale owner. A member
that inherits the default has the default's setter as its recorded setter; a member
override has only its own. The recorded setter is an owner whose messages pass the
member's [hold](digest-tick-v1.md#settings-and-deadlines); with none recorded the
member owns it and only an urgent send passes. A person, an identity marked with
Core's reserved `user` metadata entry, always passes every hold and needs no setter.

`setByIdentityId` is absent when Core cannot identify the setter. `setAtMs` is the
current override write timestamp, a nonnegative JS-safe integer; it is neither
delivery eligibility nor telemetry freshness. Inherited settings have no member
attribution and never borrow a removed setter or invent global attribution.

Writes validate the whole existing document, preserve comments and unknown fields,
serialize extension writers, and atomically replace the file with private permissions.
Invalid input, invalid files and failed Core discovery leave settings unchanged.

The official Digest extension is installed through `tmt extension install digest --skills`.
Member writes save configuration; the [minute tick](digest-tick-v1.md) applies it
and offers Core delivery opportunities. `tmt digest skill` prints its bundled
usage guidance; settings writes do not install or start it.

## Status document

`tmt digest status --json` produces this reader contract. The frozen
[status vectors](vectors/status-v1.json) pin its ready-made labels and actions.
Ops and insight call the extension once for all agents; they do not read Digest
TOML/history or Core storage. Digest reads public Core identities once and stats
in batches of at most 256, never one subprocess per member. Core calls share a
15-second command deadline; unavailable stats retain known rows with null evidence.

A successful document has `version: 1`, `observedAtMs` (snapshot assembly time),
and `members`, with one row per identity from public Core identity listing,
including members without overrides. Rows are sorted by canonical `identityId`;
an empty inventory is `members: []`. Names are display text, never action selectors.
Each row contains:

| Field                        | Definition                                                                                                                                         |
| ---------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `identityId`, `name`         | Core canonical identity UUID and current display name.                                                                                             |
| `mode`                       | Resolved `auto`, `interval` or `off`, following [Settings](#settings).                                                                             |
| `intervalMs`                 | Resolved positive duration in milliseconds for interval mode; null otherwise.                                                                      |
| `settingSource`              | `default` for inheritance, `member` for a current override.                                                                                        |
| `settingValue`               | `default` for inheritance; otherwise `auto`, `off` or the current duration, normalized for display/action selection.                               |
| `setByIdentityId`, `setAtMs` | Current override attribution as defined by Settings; both omitted for inheritance, setter ID omitted when unknown.                                 |
| `heldCount`                  | Core held count, or null when unavailable; missing evidence is never zero.                                                                         |
| `statsObservedAtMs`          | Core observation timestamp for the held snapshot, or null when unavailable.                                                                        |
| `nextSendAtMs`               | Deadline of the oldest held message: the interval, or for `auto` its `maxWait`; null without a known deadline.                                     |
| `timeToSendMs`               | Zero when the interval flushCount or the auto `maxCount` threshold is reached; otherwise `max(0, nextSendAtMs - observedAtMs)`. Null when unknown. |
| `savings`                    | Null without usable history; otherwise the [savings projection](#savings). Unavailable estimates are never zero.                                   |
| `labels`                     | Ordered ready-made labels defined below.                                                                                                           |

`autoCaps` (`{maxWaitMs, maxCount}`, the caps in force) is an additive field on `auto` rows only.

`dueCount` is the nullable number of held messages Core can currently offer. Answered messages, policy holds and ineligible priorities can leave this at zero even with a nonempty queue. Quiet replies alone give zero. They count when they can join a batch opened by another eligible item.

`delivery` adds `{state, reason, failingSinceMs, limitMs}`. The limit is `intervalMs` for interval mode, `autoCaps.maxWaitMs` for auto and null for off. Read the first matching condition below. An empty reason is `""`.

1. Global or member off gives `none` with `off`.
2. Missing stats, a missing due count, a missing history file or an error reading delivery or decision history gives `unknown` with `no_data`. This includes a nonempty queue without a valid arrival time for the oldest held message.
3. An empty queue gives `ok`.
4. A missing tick or one older than three minutes gives `unknown` with `no_tick`.
5. Zero due gives `ok` with `not_deliverable`.
6. Otherwise `failingSinceMs` is the earliest recorded failed try strictly after the newest of the last delivery, the latest `delivered` or `nothing_due` decision and the arrival of the oldest held message (`statsObservedAtMs - oldestHeldAgeMs`). It is null without such evidence and in the preceding cases. More than twice the limit since that try gives `late` with the latest failed outcome. Otherwise the state is `ok`.

Only `interval_deadline`, `flush_count` and `auto_cap` tries with outcomes `not_idle`, `unavailable`, `uncertain` or `error` count. Stale idle claims count as `uncertain`. Turn-end deliveries clear failures when collected on the next tick. A failure predating a hold can briefly appear late after the hold ends because history does not record hold periods. Consumers of older documents may lack both fields and must not infer lateness from held age.

`oldestHeldAgeMs` and `deliveredDigests` are additive nullable row fields from the same Core stats observation. The counter is cumulative Core evidence, not a selected-window total.

`nextEligibleAtMs` is an additive nullable row field copied from the same Core stats observation: Core's next mechanical eligibility, never the extension deadline `nextSendAtMs` and never proof that the agent is ready.

`lastDelivery` is an additive nullable row field from [history](#history): the latest delivery turn, `{settledAtMs, messages, batches}`. A turn is the newest delivered checklist plus the delivered checklists handed off back to back before it, each settled within two minutes of the next one's claim. `settledAtMs` is the newest settle time, `messages` the sum of their sealed references and `batches` the number of checklists. It is null without collected history or a delivered checklist.

`ownerBypass` is an additive row field from settings alone: `true` when the member's recorded setter (its override's, or the global default's for an inheriting member) is someone else, whose messages then pass its hold; `false` when none is recorded, so the member owns its own hold and, besides a person marked `user` in Core, only an urgent send passes it; null for `off`, which holds nothing. It is a flag for a setting that needs attention, never delivery eligibility.

Timestamps and numeric counts are nonnegative JS-safe integers. Deadline arithmetic
that cannot be represented safely is unknown. `nextSendAtMs` is an extension
deadline, never Core's `nextEligibleAtMs`. It is null for off, zero held
messages, or unavailable oldest-held timing. For auto it is the latest delivery (the [cap](digest-tick-v1.md#auto-delivery)); the member is usually served earlier, when it is idle or its turn ends. A deadline or “Due now” label never proves the agent is idle
or authorizes delivery past Core's admission/approval guards. `flushCount` can make
an interval batch due earlier: keep the scheduled `nextSendAtMs`, but report
`timeToSendMs: 0` and “Due now” when its known threshold is reached. Neither
condition establishes Core eligibility. This matches tick scheduling; the renderer
does not infer a threshold from the held count.

Status is read-only: it does not tick, claim/deliver messages, refresh provider
transcripts, collect history or change settings. Its one outside effect is the
anonymous price-file fetch and the private cache it writes ([Pricing file](#pricing-file)).
Failure of identity/settings
discovery fails the command rather than emitting an empty successful inventory.
Unavailable stats keep the known identity/settings row and use null evidence.
Consumers acquire status off their paint path; an absent/slow extension or failed
command leaves its presentation unavailable and never blocks a frame or tab.
Unknown additive JSON fields may be ignored; unsupported versions or malformed
required fields are unavailable, not guessed defaults.

## Decision list

`tmt digest decisions --json [--since 24h|7d|30d]` (default 24h) lists the
[decision records](digest-tick-v1.md#decision-records) the tick wrote in the
window ending now, oldest first, as one document and keeps no state of its own:

```json
{
  "version": 1,
  "since": "24h",
  "fromMs": 0,
  "throughMs": 0,
  "decisions": [
    {
      "atMs": 0,
      "identityId": "<uuid>",
      "name": "worker",
      "mode": "interval",
      "intervalMs": 20000,
      "flushCount": 10,
      "rule": "interval_deadline",
      "heldCount": 3,
      "oldestHeldAgeMs": 21000,
      "outcome": "delivered"
    }
  ]
}
```

`mode` is `auto`, `off`, `interval` or Core-resolved `urgent`; `intervalMs` is null unless `interval`. `rule`
is one of `interval_deadline`, `flush_count`, `auto_hold`, `auto_cap`, `auto_idle_point`
(stored rows from before `auto` held messages), `off`, `urgent` or `not_due`;
`outcome` is Core's answer to the delivery opportunity (`delivered`, `not_idle`,
`nothing_due`, `unavailable`, `uncertain` or `error`) and is null exactly for
`not_due`. A [stalled idle claim](digest-tick-v1.md#stalled-idle-claims)
has outcome `uncertain` and the additional field `reason: "stale_idle_claim"`.
`name` is null when the roster cannot name the member (retired or Core
unreadable). A store without records, or no store, lists an empty array. An
error prints `{"version":1,"error":{"code","message"}}` and exits 1. Consumers ignore
unknown additive fields.

### Delivery report

`tmt digest decisions --report --json [--since 24h|7d|30d] [--recompute INTERVAL
[--flush-count N]]` replaces the list with the savings the delivered digests made, from
the settlements the [history](#history) already keeps (every delivered message's arrival,
the claim and settle times) and, for the rule that fired, the decision records. It
delivers nothing and changes no store. `--recompute` needs `--report`, takes an interval
(not `auto` or `off`, which would need idle times Digest does not keep) and `--flush-count`
defaults to the configured `flushCount`.

```json
{
  "version": 1,
  "since": "24h",
  "fromMs": 0,
  "throughMs": 0,
  "baseline": "each message delivered on its own; turnsSaved is an upper bound, because a busy agent may combine queued messages anyway",
  "delayBasis": "settled minus arrival",
  "members": [
    {
      "id": "<uuid>",
      "name": "worker",
      "messages": 6,
      "baseline": { "deliveries": 6 },
      "actual": {
        "deliveries": 3,
        "delayMs": { "median": 15000, "p90": 40000, "max": 40000 },
        "byRule": { "interval_deadline": 2, "unrecorded": 1 }
      },
      "measuredSaved": 1,
      "measuredSavedBasis": { "deliveries": 2, "idleArrivals": 3 },
      "arrivals": { "idle": 3, "working": 2, "waiting": 0, "unknown": 1 },
      "turnsSaved": 3,
      "wakeUps": {
        "delivered": 3,
        "measured": 2,
        "partial": 1,
        "tokensPerWake": {
          "measured": { "count": 2, "mean": 2150, "median": 1200 },
          "partial": { "count": 1, "mean": 55, "median": 55 }
        },
        "costPerWake": { "medianUsdMicros": 4000, "priced": 1, "reason": null }
      },
      "avoidedCost": { "usdMicros": 4000, "estimate": true },
      "excluded": { "notDelivered": 0, "incomplete": 0, "clock": 0 },
      "coverage": { "startsAtMs": 0, "collectedThroughMs": 0, "complete": true, "gap": null },
      "setting": { "mode": "auto", "inherited": false, "maxWaitMs": 90000, "maxCount": 3 },
      "commands": { "restore": "tmt digest worker auto --max-wait 90s --max-count 3" }
    }
  ],
  "total": {
    "messages": 6,
    "baseline": { "deliveries": 6 },
    "actual": {},
    "measuredSaved": 1,
    "turnsSaved": 3,
    "wakeUps": {},
    "avoidedCost": {},
    "excluded": {},
    "setting": { "mode": "auto", "enabled": true }
  },
  "wakeMethod": {}
}
```

Every output, with or without `--recompute`, carries the baseline (one delivery per
message, so `baseline.deliveries` equals `messages`), `turnsSaved` (`messages` minus
`actual.deliveries`) and the actual delay beside them, per member and in `total`.
`turnsSaved` is an upper bound: without a digest a busy agent may already combine
messages that queue up into one turn, so the real saving can be smaller.

The measured figures come first (#6453). `measuredSaved` uses the phase Core recorded
when it held each message (`phaseAtArrival` in the [history](#history)): over delivered
checklists whose every message has a known phase, the messages that arrived while their
member was `idle` (each would have woken it) minus those checklists' deliveries
(`measuredSavedBasis`). Messages that arrived while it was `working` or `waiting` would
have joined that turn and save nothing; a negative value means Digest added wake-ups.
`arrivals` counts every delivered message by phase; `unknown` covers members whose driver
reports no activity and history kept before the phase was recorded, and such checklists
have no `measuredSaved` (null when none qualifies).

`wakeUps` reads Core's measured wake-up turns ([`digest.wakeTurns`](../../../contracts/extension-api.md#digest-wake-up-turns))
that ended in the window: `delivered` turns, of which `measured` are complete samples and
`partial` carried some tokens without both boundary reads (`delivered` minus both is the turns
with no tokens at all); `tokensPerWake` gives the
count, rounded mean and nearest-rank median of input plus output tokens, separately for
measured and partial turns. `costPerWake` is the median API-equivalent cost of the measured
turns that could be priced: each model's tokens [quoted](#quotes) over every class at
the [pricing file](#pricing-file)'s rates in effect on the turn's end day. A model without
a price row is `no_price`, a class with tokens and no rate is `class_price_missing`, and a
share no model claims is `unattributed`; none is ever given a cost, and `medianUsdMicros`
is null with that `reason` when nothing could be priced (`no_measured_turn` with no
measured turn). `costPerWake.lowerBound` is true when any priced turn was a floor.
`avoidedCost` is the one figure labelled `estimate: true`. A member's is `measuredSaved`
(avoided wake-ups) times that median full per-wake cost, so it follows all four classes,
only when every measured wake-up had a price; otherwise it is null with
its reason and `unpricedModels`, the models without a price row, so a median of some turns
is never stretched over the rest. The total's is not a median over everyone: `usdMicros` is
the sum of those members' own costs, `covered` lists each of them (`id`, `name`,
`measuredSaved`, `usdMicros`, `lowerBound`), and `unpriced` lists every other member with a non-zero
`measuredSaved` (`id`, `name`, `measuredSaved`, `models`, `reason`) and no cost. With
members to list but none priced, `usdMicros` is null (`no_price` when any lacks a price);
with no member's saving known it is null with `no_known_arrivals`. When Core cannot answer
`digest.wakeTurns`, `wakeUps` is null and `avoidedCost.reason` is `wake_turns_unavailable`;
nothing is shown as zero. The
report is a read: it prices from a valid [cached](#pricing-file) table, else the built-in
one, and never fetches or writes the cache; `tmt digest status` is the only refresher. The
document's `wakeMethod` states each rule; the price table in use as `pricing` (`version`,
`asOf`, `basis`, `origin` `cached` or `built-in`, and `fetchedAtMs` for a cached table, else
null); and the limits: 5-second bucket edges, no reasoning tokens, unknown phases and no
measured turns before the feature.
`messages` and `deliveries` count only delivered checklists whose membership is
complete, so each message's arrival is known; the rest are counted in `excluded`
(`notDelivered`, `incomplete`, `clock` for a message that arrived after its settle time),
never dropped silently. `delayMs` is the nearest-rank median, 90th percentile and maximum
of settled minus arrival over those messages, or null. `byRule` counts the actual
deliveries by the decision record that matched each (a delivered record from the same
member written between its claim and two minutes after its settle, each used once);
`unrecorded` is a delivery with none (made before recording began, or by Core itself).
`coverage` shows where the member's evidence begins in the window (`startsAtMs`, the later
of the window start, collection start and the oldest retained settlement), the collection
watermark and a recorded gap; `complete` is false for a late start or a gap. A member with
no coverage row has `coverage` null. A figure is zero or null only when measured so.

A member has a row when it has a settlement in the window or, when Core answered
`digest.wakeTurns`, a wake-up turn that ended in it. A member woken only by hand-overs Digest
never held has zero `messages` and `deliveries`, null delays and `measuredSaved`, and its own
`wakeUps`; `total` is unchanged by such rows, since it already counts every turn. Rows are
ordered by UUID; a client that ranks members sorts them by `wakeUps.delivered`.

The idle-arrival share is defined here once and computed by the client from `arrivals`:
`idle / (idle + working + waiting)`. `waiting` (an approval or question pending) and `unknown`
are shown beside it, never folded into it, and a zero denominator shows no share. A client
shows a null figure blank, never as zero; a `lowerBound` cost with `≥`; a negative
`measuredSaved` or `avoidedCost.usdMicros` as added wake-ups or cost; and a member with no
`wakeUps.measured` as having no complete sample.

`setting` is the member's stored setting when the report was read: `mode` (`auto`, `off` or
an interval as stored), `inherited` (true when it has no setting of its own and follows the
global default) and, only on its own `auto` setting, the caps it stores itself (`maxWaitMs`,
`maxCount`). `total.setting` is the global `{mode, enabled}`. `commands.restore` is the command
that puts that setting back: `tmt digest <member> default` when inherited, otherwise
`tmt digest <member> <mode>` with `--max-wait` and `--max-count` for each cap the member
stores, which a change to an interval removes. With `--recompute`, `commands.set` is
`tmt digest <member> <interval>`. `<member>` is the roster name when it has only ASCII
letters, digits, `.`, `_` and `-` and does not start with `-`, otherwise the UUID. The
commands are text; the report writes nothing, and `restore` reflects the setting at read time,
not a setting changed since; it does not restore `setAtMs` or the recorded setter. When the
settings cannot be read, `setting`, `commands` and `total.setting` are null.

With `--recompute`, each member and `total` also carry `recomputed` (`deliveries`,
`delayMs`, `turnsSaved`), and the document carries `recompute` `{method:"arrival-batching-v1",
intervalMs, flushCount, estimate:true, notes}`. The method batches each member's arrivals:
a batch starts at the first unsent arrival and is delivered when that message has waited
the interval, or at the arrival that reaches the flush count, taking every message that
arrived by then; delay is delivery minus arrival. It is an estimate from arrival times
only: Core's readiness wait is not modelled, so a recomputed delay is a lower bound and
the figures compare rules, they do not predict them. It is never billed tokens. A smart
`auto` against idle-point `auto` cannot be recomputed; it is measured actual against
actual from these reports before and after the switch.

## Usage report

`tmt digest usage report` joins Core's consumption, account limits and exchange
flow for all members; [usage-v1.md](usage-v1.md) owns it. It keeps no Digest state. Its series points carry Core's
coverage, and when a point is no data rather than a measured zero is stated once in
[usage-v1.md](usage-v1.md#document).

### Price explanation

`--explain-price` says which price row each model's figures used. With `--json` the usage
document gains one last member, `priceExplanation`; without the flag the output is
unchanged. It conflicts with `--csv`.

`priceExplanation[]` has one entry per quoted model, ascending by `modelId`:
`{modelId, rows, missing}`.

- `rows[]`: each row a [quote](#quotes) of this report selected, as
  `{modelId, effectiveFrom, source, asOf, tableVersion}`, ascending by `effectiveFrom`
  (null first). A `--from` report has two rows for a model whose
  [spend](usage-v1.md#spend-from-a-start) and model costs fall on both sides of a dated
  rate. A row that then refused a quote for a class is listed too.
- `missing[]`: the sorted reasons any of the model's quotes was refused: `no_price` (no row;
  `rows` is empty, and no other row's rate is used), `class_price_missing` (the row has no
  rate for a class with tokens) or `unsafe_cost`. Empty when all were priced.

The entries are what the report's own quotes returned, never a second lookup. The list
covers the models behind `usage.models[]` and `spend`; tokens without a model id have no
entry. A [usage read that failed](usage-v1.md#document) leaves its models out.

Without `--json`, `--explain-price` prints only this list as text: the table's version and
origin, then per model one line per missing reason and one per row (`modelId`,
`effectiveFrom` or `none`, `asOf`, table version, `source`), and one `Incomplete:` line per
`usage`, `spend` or `retired` warning.

## Labels

Each label is `{text, colorClass, action}`. Text is plain display text (no markup,
ANSI or shell syntax); `colorClass` is a semantic role from the shared
[design tokens](../../../design/tokens/tokens.json), not a raw color or CSS.
This version uses only `text`, `dim`, `muted` and `waiting`. Consumers render the
supplied text and role; they do not recalculate Digest rules. `action` is null
for a display-only label. There are at most three labels, in this order:

1. Mode/interval: `Auto`, `Every 20s`, `Every 5m`, or `Off`. Auto/interval use
   `text`; off uses `dim`. This chip alone has a choose action.
2. Held count: `N held` with `muted`, only for known N greater than zero.
3. Timing: omit for off or a known zero held count; otherwise
   `Unknown` (`dim`) for unavailable timing/count, `Latest in 4:58` (`muted`; `h:mm:ss`
   past an hour) for auto with held messages, `In 20s` (`muted`) for a future interval
   deadline, or `Due now` (`waiting`) when effective `timeToSendMs` is zero. Positive
   countdowns round upward to whole seconds before formatting; numeric fields retain milliseconds.

Interval display uses the largest exact unit among d/h/m/s/ms, so 300000 ms is
`5m` and 1500 ms is `1500ms`. Choices are ordered Default, Auto, Every 1m, Every 5m, Every 10m,
Every 30m, Every 1h, saved custom duration, Off. The default label exposes its resolved value:
`Default (Auto)`, `Default (Every 5m)` or `Default (Off)`; its value is always `default`.
A non-preset current custom duration is included as, for example, `Every 20s (custom)`.
Saved custom values, when available, follow the preset choices without duplicates.
The current choice is `default` for inheritance, including inherited auto; an
explicit auto override selects `auto`. There is no flushCount choice or CLI flag.

The Ops UI owns authorization, mouse/keyboard controls and its final `Custom…` entry with
Set/Cancel input (#2152). That entry is UI, not a synthetic `custom` CLI value.
It submits a duration through the same action; clearing submits `default`.
Ops applies squad defaults per member; Digest has no squad concept or UI lead rule.

## Actions

The supplying extension namespace is `digest`, known by the consumer from the
command it invoked, not trusted from a response field. Two tagged shapes exist:

- Choose: `{kind:"choose", options:[{label,value}], current, argv}`. Option
  labels are plain text, values are strings and `current` names an offered value.
  Settings values/durations follow Settings; no TOML parsing or parallel grammar.
- Run: `{kind:"run", argv}`. This executes a fixed action after explicit user
  activation. Run is supported by the seam, but adds no fourth Digest chip.

`argv` is a nonempty array of strings without NUL, never a shell command. Before execution,
consumers require `argv[0]` to equal the supplying namespace exactly; `tmt`,
`ops`, another extension, an executable path or an unknown action kind is refused.
No fallback execution is permitted. Run has no substitutions. Choose replaces
one whole argv element equal to `{value}` with the selected value; embedded,
missing or repeated placeholders are refused. Other placeholders are unsupported.
Member UUIDs are already literal argv elements, never a `{member}` substitution.

The member setting action is
`["digest","10000000-0000-4000-8000-000000000001","{value}"]`.
The consumer spawns `TMT_EXECUTABLE` directly with the resulting array, preserving
each value as one argument; it never joins the array, invokes a shell, looks up a
response-supplied executable or interprets selected text as syntax. A custom
duration from explicit UI input uses this same substitution and Settings validation.
Failures are shown to the user without claiming that a setting was saved or
automatically repeating a possibly effected command.

The vectors include inherited/explicit auto, inherited interval, custom interval,
off, empty and unavailable held evidence, unknown setter, a due deadline and early flush.
Action vectors freeze literal argv expansion, run, and namespace/shape refusals;
they are consumer examples, never commands to run during fixture verification.

## Savings

`status --json --window 24h|7d|30d|lifetime` selects one window (default `24h`).
The additive `savings` object is `{method, window, fromMs, throughMs,
estimatedInputTokensAvoided, avoidedSeparateDeliveries, complete, gap}`.
It also contains additive nullable `cost` and `percent` fields defined under
[Valuation](#valuation). `method` is `context-input-avoided-v1`.
It also contains additive `series`: null for `lifetime`; otherwise the window as
`usage report` buckets it (24 hourly buckets for `24h`, 7 or 30 daily for `7d` and
`30d`), ending at the last completed five-minute boundary at status time, as Core's
rollup ends those windows, so saved and used bars line up bucket for bucket.
`--max-buckets N` (1–720, only with a recent window; otherwise a usage error) cuts
`series` on Core's rollup grid for `consumption.history` `maxBuckets` N instead:
`bucketMs = ceil((windowMs/300000)/N)*300000`, buckets back to back from the window
start, the last one possibly shorter. Without it the grid above is unchanged, and it
equals N of 24, 7 or 30. A caller that asks Core and Digest for the same N gets the
same bucket bounds. Every member carries up to N buckets, so readers pass it only for
the chart that needs that grid, not for routine label reads. Each bucket
is `{fromMs, toMs, estimatedInputTokensAvoided, avoidedSeparateDeliveries, complete, gap}`
for deliveries settled in `(fromMs, toMs]`, with the window's gap rules; a bucket that
ends after `throughMs` is `uncollected_deliveries`. A bucket with a gap has a null token
figure, never zero.
The [normative vectors](vectors/savings-v1.json) fix the event formula.

For a confirmed delivered sealed batch of N original hold references, the
counterfactual is N separate deliveries instead of one checklist. The estimate
sums `contextTokensAtArrival` for references 2..N, in original sequence order;
`avoidedSeparateDeliveries` is N-1. A known singleton is zero even without
context samples. Definitely-unsent and uncertain settlements contribute no
confirmed savings. Missing required member inputs, context or sealed count makes the token
estimate null. Values and sums must be JS-safe; overflow stays unknown.

This estimates gross context rereads, not billed tokens, cost or model turns.
Ordinary delivery can already coalesce notices. It excludes output, checklist
and prompt overhead, caching, compaction, overflow reads and subsequent work.
It is neither causal savings nor a guaranteed lower bound.

`throughMs` is the latest successfully reconciled Core observation, not status
assembly time. Recent windows cover `(throughMs - duration, throughMs]` (clamped
to zero); lifetime covers collection start through that watermark. Lifetime means
**since this identity's Digest collection began**, never all historical TMT use.
Compatible consumer sums require matching method/window and explicit coverage;
missing members cannot silently contribute zero. Ops owns aggregation/rendering.

`complete` is true only for fully known covered evidence. One `gap` reason
explains unavailable/incomplete coverage: `before_collection`, `missing_context`,
`incomplete_membership`, `missing_deliveries`, `uncollected_deliveries`,
`history_evicted`, `clock_discontinuity`, `clock_or_store_discontinuity`, or
`unsafe_arithmetic`. A gap nulls the token estimate; the avoided-delivery count
can remain known for missing context/membership with a known original sealed
count. Gap precedence is coverage/counter/clock before event arithmetic/context.
A covered empty window is zero. Off mode preserves history. Missing, unreadable,
unsupported or invalid stores produce `savings: null`; status never repairs them.

## Valuation

The [normative valuation vectors](vectors/valuation-v1.json) fix quotes and ratios.
Valuation never changes the parent token figure, checkpoint or completeness. Each
valuation is independently null when its required evidence is unavailable; older
producers may omit these additive fields. Consumers must label cost as an estimate
**at list price**, never as money saved or a historical bill.

`cost` is null or a [quote](#quotes). It prices the parent `estimatedInputTokensAvoided`
as **uncached input** (`tokens.uncachedInput`, every other class 0): those are input
tokens a wake-up would have read, so that is the cost avoided, and it is never a floor.
The model is the latest evidenced completed-request model, from public
`consumption.history`'s `latest.consumption`, never the starting/resume model or a
provider transcript, and the rates are those in effect on that evidence's UTC day. Its
timestamp records model evidence, not the savings event's model. It may postdate the
parent savings checkpoint. Missing/unsupported models, prices or tokens, future model
evidence, and unsafe arithmetic produce null; known zero tokens produce zero only with a
supported evidenced model.

### Quotes

A quote is `{usdMicros, modelId, modelObservedAtMs, pricingVersion, effectiveFrom,
tokens:{uncachedInput, cachedInput, cacheWrite, cacheWrite1h, output},
usdMicrosPerMillion:{input, cachedInput, cacheWrite, cacheWrite1h, output}, lowerBound,
lowerBoundReason}`. Core's input count
includes cached input and cache writes, so `uncachedInput` is input less both, and a
negative remainder is unsafe (null). Each class is priced at its own rate and the sum is
rounded once to the nearest micro-dollar, half upward, using checked wide intermediates.
The row is the model's row in effect on the UTC day of `modelObservedAtMs`
(`effectiveFrom` names it, null for a row with no start); a day before every row's start
has no price. A class with tokens and a null rate makes the quote null
(`class_price_missing`); a class with no tokens needs no rate.

`cacheWrite` is null when the source reported no cache-write count. Claude reports
writes, and they are priced with no floor. `cacheWrite1h` is the part of `cacheWrite`
Core reported as written for one hour (its `cacheWrite1hTokens`, 0 when absent). An
Anthropic model prices those at twice its `input` rate, Anthropic's one-hour write rate, and
the quote's `usdMicrosPerMillion.cacheWrite1h` states that derived rate (null for other
vendors, whose `cacheWrite1h` is always 0). Every other write, including writes reported
without a retention split, is priced at `cacheWrite`. Codex reports none while
OpenAI bills them, so where the model's `cacheWrite` rate differs from its `input` rate and
some input is uncached, the unreported writes are priced at the input rate and the quote
is a floor: `lowerBound: true`, `lowerBoundReason: "cache_write_unreported"`. That floor
understates by at most 0.25x input on written tokens (writes are listed at 1.25x input).
Where the rates are equal (Gemini bills no separate write) nothing is missing and there
is no floor. Every total that includes a floor carries `lowerBound: true`, so a consumer can
label it.

A successful status document also contains additive root `pricing: {version, asOf,
basis, origin, fetchedAtMs?, models:[{modelId, effectiveFrom, usdMicrosPerMillion,
source, asOf}]}`, acquired with the same status call. It names the one table every quote of
that document used ([Pricing file](#pricing-file)); the root `asOf` is the newest row's.
`basis` is `standard-list`: the provider's Standard tier list rates for short-context
requests (OpenAI up to 272K input, Gemini 3.1 Pro up to 200K), with `cacheWrite` the
shortest-retention write rate (Anthropic 5-minute, OpenAI 30-minute). It excludes
long-context, fast, priority, regional and batch modifiers, explicit-cache storage fees,
negotiated discounts, subscription allowances and historical price reconstruction.

Each row was verified on its `source` page on the row's `asOf`. Version `2026-12-18` adds
`gpt-6.3-astra` and Gemini 4 Neon; its other rows keep their 2026-11-27 check. The table prices the
Claude Opus/Sonnet 5.5 rows, GPT-6/6.1/6.2 Sol, GPT-6.1 Terra and GPT-6/6.2/6.3 Astra from
OpenAI's model pages, and these exact Gemini IDs
from Google's paid Standard text pricing: `gemini-3-flash-preview`,
`gemini-3.1-flash-lite`, `gemini-3.1-pro-preview`, `gemini-3.5-flash-lite`,
`gemini-3.6-flash`, `gemini-3.8-flash`, `gemini-4-argon`, `gemini-4-hydrogen` and `gemini-4-neon`. Agy's
normalized `gemini-3.8-flash-{low,medium,high}`, `gemini-4-argon-{low,medium,high}`,
`gemini-4-hydrogen-{low,medium,high}` and `gemini-4-neon-{low,medium,high}` labels have explicit rows at their family's rates;
effort is not a separate provider price tier. Other aliases and unverified slugs remain
unpriced. Google's page states dated rates, which are dated rows: `gemini-4-argon` and its
labels move from $2/M input ($0.10 cached, $10 output) to $4/M ($0.20, $20) on
2026-12-01, and `gemini-3.6-flash`, `gemini-3.8-flash` and its labels from $0.75/M
($0.075, $3.75) to $1.50/M ($0.15, $7.50) on 2027-01-01. **Announced future rates are as
published on the row's `asOf`**, with that page as its `source`; a later reverify that
finds a changed announcement cuts a new version.

A successful status document also contains additive root `global: {enabled, default,
text}`: the [global switch](#global-switch), the default it would restore and the label
(`Digest: on (auto)` or `Digest: off`) the Ops board shows. Member rows show the mode
that is applied, so every row reads `off` while the switch is off. Ops reads this field
and flips the switch with `tmt digest global on|off`; only the recorded user may from
the board.

A successful status document also contains additive root `tick: {lastAtMs}`, the
start time of the last tick that was admitted ([liveness record](digest-tick-v1.md#tick-liveness)),
or null when none is recorded or the record is unsafe. It is liveness evidence only:
status never infers a hold, a delivery or an owner from it.
While Digest is enabled, status warns on standard error if the last tick
is over three minutes old or if there is no tick record and messages have
waited over three minutes. The JSON document remains available.

`percent` is null or `{basisPoints, estimatedInputTokensAvoided,
observedInputTokens, fromMs, throughMs}`. It is available for `24h`, `7d` and `30d`;
**lifetime percent is always null**. Its interval uses whole closed minutes inside
the parent window: `fromMs = ceil(parent.fromMs / 60000) * 60000`,
`throughMs = floor(parent.throughMs / 60000) * 60000`. Empty intervals are null.
The numerator includes confirmed events in `(fromMs, throughMs]`, separately
from the parent's potentially larger token interval. The denominator is observed
input in minute buckets `[fromMs, throughMs)` plus that numerator. Output is
excluded; cache read/write counts are already subsets of input and are not added.
Every minute must have complete, continuous source coverage with no gaps, and the
parent token evidence must be complete. Missing, expired or evicted minutes are
unknown, never zero. Source totals are snapshots, never cumulative seeds or
guessed deltas. A positive denominator and known zero numerator produce zero;
a zero denominator or unsafe sum produces null. Basis points round
`10000 * avoided / (observedInput + avoided)` to nearest integer, half upward.

Consumers aggregate only compatible method/window and exact interval pairs by
summing their numerators and observed inputs, then calculating the ratio. They
never sum or average percentages, and must expose partial member coverage.
Cost quotes combine only when every member quote has the same `pricingVersion`:
each quote already used its own member's evidenced model, so the total is the sum
of their `usdMicros` list-price quotes. Quotes under different `pricingVersion`s
are never summed, converted or reconciled; the total is unavailable and the
consumer says the prices differ. A sum above 9007199254740991 micro-dollars is
unavailable too. Ops implements this in `summarizeSavings`
(`go/internal/ops/board_labels.go`).
Ops owns the separate display/toggle consumer; this producer adds no UI.

### Unbilled models

`codex-auto-review` is not billed per token on the owner's plan (owner decision,
2026-11-05), so it has no list price to verify. Digest values it at zero: a quote
for it has every rate 0 and is never a floor, and the status `pricing.models` list
adds a zero row whose `source` is this section. A table that prices the model takes
precedence. The rule names exactly this ID; any other model missing from the table
still has no quote, so a seat that used it has no price.

### Pricing file

The price table is one public file in the repository,
[`pricing/pricing-v2.json`](../pricing/pricing-v2.json), with the shape of the
status `pricing` object less `origin`, `fetchedAtMs` and the root `asOf`, plus `schema`:

```json
{
  "schema": "tmt-digest-pricing-v2",
  "version": "2026-11-27",
  "basis": "standard-list",
  "models": [
    {
      "modelId": "claude-opus-5-5",
      "effectiveFrom": null,
      "usdMicrosPerMillion": {
        "input": 4000000,
        "cachedInput": 200000,
        "cacheWrite": 5000000,
        "output": 20000000
      },
      "source": "https://platform.claude.com/docs/en/about-claude/pricing",
      "asOf": "2026-11-27"
    }
  ]
}
```

- **Built-in table.** Digest embeds these exact bytes; they are the built-in table
  and keep no second copy in code. Each Digest release attaches the same file as
  release asset `tmt-digest-pricing-v2.json`, and the release check proves it equals
  the file at the tagged commit. It replaced `pricing-v1.json` (input rates only) before
  launch: released alpha builds fetch the v1 path, get no file and keep their cache or
  built-in table.
- **Validation.** A file is used only if all of this holds, else it is dropped: at
  most 32 KiB of UTF-8 JSON with exactly the keys above (none missing, extra or
  repeated; a null class or `effectiveFrom` is written, never left out); `schema` equals
  `tmt-digest-pricing-v2`; `version`, each `asOf` and each non-null `effectiveFrom` are
  real `YYYY-MM-DD` dates, and no `asOf` is after `version`; `basis` equals
  `standard-list`; 1–64 rows, `modelId` `[A-Za-z0-9._-]` of at most 64 bytes; a model's
  rows are listed with strictly ascending `effectiveFrom` (null first), so no two claim
  one day; `input` is an integer and each other class an integer or null, in
  `0..=9007199254740991`; and `source` is an `https://` address of at most 256 printable
  bytes.
- **One version, one table.** Quotes with equal `pricingVersion` are summed, so a
  version never changes its prices. A fetched or cached file whose `version` is
  already known (the built-in table's, or the cache's) is used only if it equals
  that table after parsing; a file with an older `version` than the built-in
  table's or the cache's is dropped, so a table never rolls back and `main` going back
  changes nothing. A price change always takes a
  new `version`.
- **Fetch.** `tmt digest status` makes one anonymous HTTPS GET of
  `https://raw.githubusercontent.com/pj-tmt/tmt/main/extensions/tmt-digest/pricing/pricing-v2.json`:
  no token, cookie, authorization header, redirect, retry or GitHub API call, and
  only `User-Agent: tmt-digest/<version>` as identification. The Ops board reads
  status when it opens or reloads, so those are the fetch moments; the tick, the
  usage report and every other command make no request.
  The request runs while Core is read, has a 2-second deadline from DNS to the last
  byte, accepts only a 200 answer of at most 32 KiB; status waits at most 2.5 seconds
  for it. Attempts are at least 30 seconds apart, and a failed one counts, so a
  dead network costs one wait per half minute.
- **Fallback order.** The fetched file, then the cache, then the built-in table;
  each is used only if it validates and follows the previous rule. A failed fetch
  leaves the cache unchanged.
- **Cache.** `digest/pricing/fetched-v1.json` under Core's data root: a private
  directory and file (owner-only, no symlinks, at most 64 KiB), replaced atomically.
  It holds the last valid fetched file, `fetchedAtMs` and the last `attemptedAtMs`, under
  its own shape `version` 2; a version-1 cache (a v1 table) is no cache and is replaced.
  It is untrusted on read: the file is validated again, and any doubt means no cache.
  A write first removes leftover `.fetched-v1.json.<pid>` temporary files older than one
  minute, which a process that ended before its fetch can leave behind.
- **Output.** `pricing.origin` is `fetched`, `cached` or `built-in`, and
  `fetchedAtMs` (the fetch that produced the file) is present unless `built-in`.
  Every quote of a document uses that document's table and says its version.
- **Privacy and opt-out.** Only the machine's address, the fixed URL and the
  User-Agent reach GitHub; no identity, model or usage data. Setting
  `TMT_DIGEST_PRICING_URL=off` turns the fetch off (the cache and the built-in table
  still serve). The variable may instead hold another `https://` address, or `http://`
  to this machine, which tests use; any other value also turns the fetch off. There
  is no `digest.toml` key for it.

## History

The existing [tick](digest-tick-v1.md) owns collection through public
`digest.checklist.history` and `consumption.history`; it never opens Core storage
or provider files.
Each identity's first successful collection atomically records the observed
sequence/counter as its baseline and start time; prior settlements are excluded.
This avoids presenting pre-collection activity as lifetime savings.

Incoming summary history carries optional projection/count metadata. Its token,
context and avoided separate-delivery savings are unavailable (`incoming_summary`),
while observed successful-delivery counts remain recorded. Full checklist
estimation is unchanged.

Subsequent terminal events and their cursor/lifetime totals commit in one
transaction, deduplicated by checklist ID and monotonic settlement sequence.
Counter reconciliation at the end of enumeration detects missing delivered
history; counter deltas never reconstruct missing inputs or settlement times.
Interrupted reads/writes resume from the durable cursor. Collection failure
never offers delivery or changes Core's uncertainty/admission rules.

Private evidence lives at `<dataRoot>/digest/history/history.sqlite` (public
`storage.root` discovery), schema version 3. Read-only status accepts schemas 1 and 2 (usage
valuations are null before 2, decision records absent before 3) and never migrates
them; the next writer atomically adds the missing tables and advances the version
while preserving settlement cursors and lifetime totals. Digest admits
its private file/schema and DELETE/FULL policy, then transfers the writer
connection to the shared [Store](../../../go/internal/extstate/store.go).
Every mutation, including initialization, uses one BEGIN IMMEDIATE with at most
five seconds of admission; callbacks run once. Rollback-journal COMMIT uses only
the remainder of that same window. A timeout keeps the existing
`DIGEST_HISTORY_IO` envelope and states whether the change was not started or may
not be saved, with `tmt digest tick` as the retry. Read-only status and reports keep their own
read-only connection and never adopt a writable Store. Directories are 0700, files 0600;
nonprivate paths, symlinks and unsupported schema versions are refused. Events
retain content-free IDs, settlement/claim/collection timestamps, original arrival
inputs, outcome/opportunity, formula version, nullable estimate and nullable
`decision` evidence for the later decision work. No bodies, previews, receipts,
transport tokens or provider locators. Current collection does not invent a
Digest decision for a Core settlement.

Each history opportunity also reads one ten-minute public usage window per member,
with at most 120 five-second buckets. Only complete whole minutes are retained;
partial edge minutes wait for a later read. Overlapping/restarted reads replace
minute snapshots rather than add them, allowing coverage to improve without
double-counting. Missing more than ten minutes of tick collection leaves gaps;
there is no catch-up reconstruction from cumulative totals. Minute rows and the
source watermark/latest model commit atomically. They store only identity,
minute/collection timestamps, nullable input totals and model provenance.

Tick maintenance expires raw events 30 days after collection and usage minutes
after 30 days of event time, including when no members remain. A shared 24 MiB
raw-input budget accounts for event input bytes, 128 bytes per usage minute and 160 bytes
per [decision record](digest-tick-v1.md#decision-records), which are also capped at 30,000 rows;
it evicts oldest evidence with explicit recent-window coverage loss while
preserving compact lifetime settlement totals. SQLite uses at most 32 MiB, reserving another 32 MiB of the 64 MiB store
budget for its rollback journal. Compact totals/cursors remain within that bound;
capacity exhaustion fails atomically rather than resetting them. One raw event
is bounded to 1 MiB; oversized member histories retain explicit incomplete evidence.
At most four enumeration pages and 32 continuation pages per event are collected
in one opportunity, within the tick deadline. There is no background collector
or off-machine export. Status opens only a read-only snapshot and never collects,
prunes or checkpoints history.

## Team rules

`tmt digest rules` selects one ID from a versioned TOML file. Team is an active
meeting room. Replace the example UUID with the selected room ID.

```toml
version = 1
teamId = "30000000-0000-4000-8000-000000000001"

[rules.ci]
mode = "observe"
enabled = true
trigger = { kind = "hook", event = "PreToolUse", tool = "shell", pattern = '^[ \t]*gh[ \t]+(run[ \t]+watch|pr[ \t]+checks([ \t]+[a-zA-Z0-9_./:=+-]+)*[ \t]+--watch)([ \t]|$)' }
check = { kind = "none" }
output = { action = "block", message = "Use the existing CI notification." }
scope = { seats = ["*"], skipAgentIds = [] }

[rules.poll]
enabled = true
trigger = { kind = "hook", tool = "shell", matcher = "polling" }

[rules.report]
trigger = { kind = "timer", cron = "0 * * * *", zone = "UTC" }
check = { kind = "script", body = "check-report", timeoutMs = 5000 }
output = { prompt = "Review changed issues." }

[rules.handoff]
name = "Review handoff"
mode = "enforce"
trigger = { kind = "discipline", mode = "compact" }
output = { prompt = "Check the shared review queue." }

[rules.remind]
trigger = { kind = "discipline", mode = "passive", n = 5 }
check = { kind = "nl", body = "Has the issue changed?", model = "configured-model", fields = ["issueRevision", "lastSeenRevision"] }
output = { prompt = "Bundle related changes." }

[seats.30000000-0000-4000-8000-000000000002.rules.remind]
trigger.n = 10
```

The ci example observes calls that would block. It matches a direct
`gh run watch` or `gh pr checks --watch`, including a PR number before
`--watch`. It does not parse shell syntax. Wrappers such as
`cd x && gh run watch 123` and quoted arguments can be missed.

Managed Claude and embedded Codex launches add a separate `__rule-hook`
when an active team has a `check = "none"` hook rule. The callback observes
only, even for a definition set to enforce. It never prints a permission
decision, executes a check, changes provider trust or replaces the Codex
wait guard. The provider may require approval of a new hook. Shared Codex
app-server callbacks lack seat-specific proof and are unsupported.

The callback normalizes Bash to `shell`. Claude background calls and Monitor
are excluded. Codex `write_stdin` polls do not trigger a new callback.
Matches require a verified managed process and its recorded session ID.
Calls with `agent_id` or `agent_type` are excluded, including Claude main
sessions that supply `agent_type` through `--agent`. Codex subagents can
share the parent session ID. Without a distinguishing field, their calls
can count toward the parent seat.

A session-scoped tool-use ID deduplicates retries. Without an ID, observations
are independent. Misses, invalid input and unproved callers produce no event.
A failed write loses the observation. The call proceeds and session-learning
diagnostics stay unchanged.
Edits apply on the next call once the hook is installed.

For these rules, `show` adds `observedActions` across retained revisions,
filtered by the optional seat. Null means no recorded actions.
`relaunchSeats` identifies applicable running managed seats launched before
the team's first eligible rule. An empty list cannot confirm installation or
provider trust. Membership records have no join time, so the list can miss
seats that joined after launch. Relaunch those seats to pick up the hook.
`unsupportedSeats` maps shared Codex seat IDs to
`shared_codex_app_server`. Relaunching in shared mode cannot enable the hook.

Active discipline uses `mode = "active"` with cron and zone instead of n.
Defaults are observe, enabled except NL, all team seats, no skips, UTC, passive
n of 5, no check, 5000 ms for checks and warn for hooks. Skips win.
Seats may disable, change passive n or override the check timeout.
NL fields allow kind, issueRevision and lastSeenRevision.

API input uses team, id (except list), optional seat and the selected rule as
`rule`. Members read through their verified seat. Agent edits require both
membership and orchestration lead authority. A verified local human may list,
show, inspect history, set, revert and delete team rules in any active room
without membership. Core resolves the already recorded user, who appears as
the actor. This exemption cannot select a seat or evaluate a rule. Unknown
callers, explicit identity selection, agent panes, Remote network members and
Remote devices receive no exemption.
Local verification checks process ancestry without authenticating the
caller, so a process running as the same OS user in an unbound terminal
counts as the local human.

Set, revert and delete require a nonblank reason and ifRevision (0 creates a
new ID). Supply teamId to pin room identity. The optional display name is
at most 128 bytes. The board derives a label for unnamed rules and keeps
the ID in the details. Delete accepts the whole rule only. It appends a permanent tombstone and removes the rule
from eligibility in one transaction. No subsequent edit can reuse that ID.
A new ID may reuse the name. List and show hide tombstones unless the caller
sets `all: true` (CLI `--all`). History retains every revision including deletion.

Set can patch enabled or mode. dryRun previews a set. Revert removes a seat
patch or disables the team rule. Show returns effective fields, sources, actor,
changedAtMs, reason and revision. List and history return items. History returns
up to 50 revisions with previous values. Stale writes return DIGEST_RULE_CONFLICT.

An authorized driver calls evaluate as its own seat with ifRevision and event
{id, kind, tool?, command?, count?, match?, checkError?, action?}. Use a stable
event ID and successful delivery count. Cron uses Core's current minute.
The driver checks scope and enabled before collecting evidence and owns any
approved script or model execution. Core never executes a definition. Evaluate
returns action (allow, warn, block or digest) and message. Observe returns allow
with wouldAct. Enforced reminders return deliver, prompt and includeStdout so
the caller can prepend script output. Repeated events do not dispatch again.

Dry-run takes rule and sinceMs (up to 30 days). It compares at most 10,000
recent observations using fingerprints. Changed checks without retained evidence
are unknown. Effect takes revision and windowMs (up to 15 days) and compares
adjacent before and after windows for affected members. Partial data has no
delta. Other changes may overlap. These are observed differences.

### Polling observations

The optional `polling` matcher in `rules.poll` defaults to disabled. It requires
a shell PreToolUse hook, observe mode and check kind `none`. Omit the pattern
and output. Enforcement, public evaluate, replay and effect are unavailable.
A seat cannot enable polling while the team rule is disabled. Such a set
returns `DIGEST_RULE_INVALID`. Once enabled for the team, a seat can opt out
and later resume the team setting.
A disabled or out-of-scope polling rule alone installs no hook. A later enable
may require relaunch. Existing pattern rules keep their own behavior.

Managed Claude and embedded Codex can contribute one observation per rule
and foreground call. The matcher accepts literal `gh run watch` and
`gh pr checks --watch` calls. It also recognizes `gh run view`, `gh run list`,
`gh pr checks` and `gh pr view` in a simple `while true` or `while :` loop
with optional sleep, or twice identically with a sleep in between. A fresh
keyed fingerprint compares those two reads within one command. Separate calls,
complex shell syntax, quoted arguments, background jobs and script contents
are outside this comparison. No check, wake or permission response is possible.

After Core rechecks the binding, membership and revision, Digest records only
the team-qualified rule ID, matcher ID, seat, driver, `would_block` decision
and timestamp in private history. It stores no command, arguments, path, URL
or output. Session-scoped retries use a keyed local row identifier. Keys and
fingerprints stay on the machine. ID-less calls count independently. The
30-day raw history and size limits apply. A busy store, crash or failed proof
can lose an observation without affecting the call.

`tmt digest rules show poll --team core --json` returns `wouldBlock` across
retained polling revisions, optionally filtered by seat. `observedActions`
is null. Zero means no recorded matches and cannot establish coverage.
`unsupportedDrivers` lists `agy`. Shared Codex remains unsupported.
`relaunchSeats` conservatively flags applicable launches before the current
polling revision, even when a previous rule already installed the hook.

### Rule counts

The local [team counts read](../../../contracts/extension-api.md#digest-rule-counts)
uses retained evidence across revisions of each team-qualified rule ID. The
revision identifies the current definition, not the source of every observation.
Disabled rules keep their observations. Deleted rules, pattern hooks and
discipline reminders are excluded. Reads never create or upgrade history.

- Polling hooks count recorded `would_block` matches and distinct matching seats
  in the server's last 24 hours. Fewer than two matching seats suppresses both
  values. Misses are not recorded, so last run is unknown. A match is an
  observation, never proof of a block or of hook coverage.
- Timers count settled evaluations per seat and scheduled UTC minute in that
  window. `queued` counts `sent=true` with queued acceptance. It establishes
  no wake. `skipped` counts only `observe`, `script_unapproved` and
  `empty_stdout`. Settled failures contribute to `run` alone. Interrupted
  claims and malformed results contribute to no measurement. `lastRunMs` is
  the latest settled scheduled minute within the retained 30 days, even when
  outside the count window.

Absent evidence gives null, including a missing history or optional table.
With settled runs, zero queued or skipped is meaningful. The board uses a dash
for null and offers refresh on unavailable reads.

### After compaction

An enforced discipline rule with trigger mode `compact` takes a prompt and
no check, count, cron expression or zone. A verified Claude or Codex
`SessionStart` with source `compact` appends complete reminders after notes
in room and rule ID order. They use only the remaining context bytes and
never wake a seat. Storage failure leaves the normal context intact.
A later startup cannot reuse a previous compact transition.

Core records `injected` or `no_space` once per rule revision, seat, driver,
provider session and compaction boundary. After verification, the driver
can use the end offset of the latest complete Claude `compact_boundary`
or Codex `compacted` record in the bounded tail of the named session's
transcript. This uses the existing usage consent and path restrictions.
Only the position enters the evidence. Unrelated trailing records do not
advance the boundary. A new hook process seeing the same boundary cannot
inject again or replace the first outcome.

Without a visible boundary, the key uses the last verified provider
activity preserved across compact starts, or the initial session state
when no activity exists. Compactions with indistinguishable evidence
coalesce until that evidence advances. Show lists agy, Gemini and Pi in
`unsupportedDrivers`. Their hooks do no reminder reads or writes.
Evaluate and replay cannot substitute for a verified compact start.

### Discipline reminders

Active discipline uses the [timer runner](#timer-rules), including its
minute claim, scope checks, simulation, default-deny script approval and
delivery gates. It adds no scheduler. Example trigger for a daily reminder
at 09:00 UTC: `{ kind = "discipline", mode = "active", cron = "0 9 * * *", zone = "UTC" }`.

For passive reminders set `trigger = { kind = "discipline", mode = "passive", n = 5 }`,
`check = { kind = "none" }` and `output = { prompt = "Check the issue before acting." }`.
Other checks remain inactive for passive delivery. The seat-wide counter
starts at zero on migration, with no backfill or reset on edits. It counts
sealed messages across teams, including incoming summaries. Only the first
delivered or uncertain settlement advances it, including stale recovery.
Definitely unsent attempts, reads and direct typing add nothing.
`rules show` reports `countScope="seat_checklist_messages"`,
`countsDirectTyping=false` and, with a seat, `settledMessages`.

After fitting the original batch, claim compares the count before and after
adding its sealed size. Crossing one or more multiples of the effective n
qualifies once. For example, 4 plus 3 crosses 5. Selection considers up to
256 passive no-check definitions in active teams in team ID then rule ID
order, honoring membership, scope and seat overrides. Observe records the
crossing. The first qualifying enforced rule gets the only reminder slot.
The remaining qualifying enforced rules are skipped.

The renderer appends a single `Reminder:` line only if the complete checklist
still fits in 32 KiB. The prompt must fit in 512 UTF-8 bytes without control
characters or line separators. Counts-only summaries and exact wake tokens
have no spare line. The original delivery always takes priority. A reminder
never splits a batch, starts another wake, extends a deadline or carries over.
[Checklist history](../../../contracts/extension-api.md#digest-checklist-history)
alone reports `no_space` and `skipped`. A missing result cannot prove delivery.

### Timer rules

With Digest installed and enabled, the leased Core clock checks the current
minute against each timer's five-field cron and zone (UTC by default). There
is no catch-up. The clock reads current active team membership, seat overrides,
enabled state and scope. It skips model checks. This internal caller uses the
same calendar as evaluate and does not grant a seat to the public caller.

An enforced `none` check queues the configured prompt through Core's normal
automation delivery. Observe never sends. No runtime approval source exists,
so a script always returns `script_unapproved` without starting a process.
An approved check requires a successful exit and nonempty stdout within
`timeoutMs` and the minute deadline. Empty stdout gives `empty_stdout`,
timeout gives `timeout` and failed or truncated output gives `script_failed`.
Output is bounded to 8 KiB and never stored in history.

Digest history stores one JSON result per seat, team-qualified rule ID and
scheduled UTC minute. Before dispatch, a unique claim commits `interrupted`
with `sent=false`. A restart never resends that slot, even after a revision
change. An interrupted result cannot establish whether delivery occurred.
The final result replaces that value. `sent=true` means Core queued the request,
without promising a new turn. Timer rows follow the 30-day history window and
share its byte budget (result and qualified ID bytes plus 96 per row).
The current minute stays protected from size eviction.

`tmt digest rules try ID --team TEAM --seat SEAT --json` simulates one occurrence
regardless of schedule through `digest.rules.show` with `dryRun=true`. This
verifies the caller without reconciling the pane binding. It prints
one line, for example
`{"ruleId":"report","triggerId":"simulation","check":"none","sent":false,"reason":"would_send"}`.
An excluded or disabled seat gives `inactive`. A matching observe rule gives
`observe`. Simulation never claims a slot, writes evidence or sends. Live results
use the scheduled minute's Unix milliseconds as a decimal string for `triggerId`.
Historical `dry-run` remains an evidence replay.

Core migration 108 owns Digest priorities, rule revisions and rule events.
The migration creates the three tables, their index and nine change-cursor
triggers together or adopts an exact earlier installation without rewriting
rows. Partial or divergent definitions stop the upgrade. Reads, previews and
writes never provision or repair these objects. Migration 104 adds storage for
kept sent messages. Go refuses to open a database whose schema version exceeds
the version the binary supports.
