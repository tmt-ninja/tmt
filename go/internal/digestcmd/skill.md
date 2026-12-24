---
name: tmt-digest
description: Configure a member's digest mode and run the minute tick that applies it through Core.
---

# Digest

Digest holds a member's automatic messages and delivers them together. Core still decides when the member can receive them.

## Set a member's mode

```bash
tmt digest worker 5m
tmt digest worker auto
tmt digest worker off
tmt digest worker default
```

MEMBER is a saved identity name or UUID. A duration such as `30s`, `5m` or `1h` saves an interval. `auto` holds messages while the member is busy and delivers them as one digest ([below](#run-the-minute-tick)); `off` delivers messages normally. `default` removes the member setting and inherits the global default; explicit `auto` remains a member override. A time needs its unit; `5` is refused.

These can change a member's digest: the member itself, a lead of a squad that has it, every agent with a lead's rights (`tmt orch leads`) and the user. The same rule holds for `tmt ops squad digest` and `tmt orch focus`. Add `--json` to a change to get one document with `identityId`, `name`, `setting`, `effective`, `enabled` and `message`.

`tmt digest status` and `tmt digest decisions` print a short table for a person. Agents use `--json`.

The global default is `auto`. Set it with `tmt digest global auto` (or a duration); it records who set it and turns Digest on. That person's messages pass the ordinary Base hold of every member that inherits the default.

One switch turns Digest off for everyone and back on. `tmt digest global off` sends every message one by one and leaves all member settings and the default stored; `tmt digest global on` restores them. The minute tick keeps running while it is off, and a tick starts at once, so the change needs no wait. The switch is `enabled = false` in `digest.toml`.

Ops Activity (`2`) shows the switch in its Digest line as `● on` or `○ off`. The `all` row there is read-only; change the switch with `tmt digest global`. While Digest is on, Activity also shows `! No tick for N min` when the minute tick has stopped for more than three minutes, or `! No tick yet` when no tick is recorded.

A person never has to run it to be reachable. An identity marked with `tmt identity meta set user true --identity <name>` passes every hold of every member, is never merged into a checklist and is shown as `(user)` if it was held before the mark.

`tmt digest status --json` marks a row `ownerBypass: false` when no setter is recorded for it, which describes ordinary Base holds; orchestration Focus/Sleep can override receiving.

`flushCount` is configured in `digest.toml` beside the global configuration file shown by `tmt config show --json`. The shipped flush count is 10; it must be a positive integer and applies only to interval mode.

```toml
default = "auto"
flushCount = 10
```

Member commands save configured Base input. The tick publishes it through Core and consumes Core's resolved orchestration receiving; it does not choose plan/focus precedence. No timer is installed. Use `tmt orch --json` for current receiving overrides; Digest status shows configured settings.

## Batch updates for a lead

Use a cadence agreed for the work: for example, `5m` for short routine batches or `20m` while a lead reviews a larger change. `tmt digest lead 20m` saves a recurring interval; it does not end a focus session after twenty minutes. Run the minute tick as described below. When the work ends, `tmt digest lead off` clears the interval at the next tick. `default` restores the global default, which may itself be an interval. `tmt focus lead` shows the lead's pane.

Use normal for the recipient's usual pacing. Use urgent for immediate delivery, subject to rate limits. Low can still ask for a reply. With Digest, it joins the recipient's next delivery or turn, or becomes due at its max wait. Without Digest, it is delivered like normal. The default is 60 minutes. Set `lowInterval` globally or per member in `digest.toml` (30 seconds to 60 minutes). A message can override it.

Ordinary automatic sends held by Digest return queued with remaining time. Preserve the request ID and wait for the recipient's reply. Remaining time describes the current hold window, not a delivery promise; a turn boundary or the flush threshold can offer delivery sooner, while readiness and approval can delay it. The recorded owner and `--urgent` bypass ordinary Digest Base holds. Orchestration Focus admits urgent traffic without an owner/lead exemption; Sleep holds urgent automatic agent traffic too. A person marked `user` and the global-off master switch retain their immunity. Keep routine updates in the batch; use urgency for a time-sensitive intervention that cannot wait for the batch. No urgency flag bypasses channel, readiness or approval checks.

The recipient receives one paste with every batched message in full, each framed like a single live message: the original text with its own original reply command and receipt for each eligible request, and the complete reply body with its result command for each completed reply. The closing guidance is stated once, after the last item. Answer each item as an ordinary message; no extra read is needed, and receiving the paste does not acknowledge X. An item that arrives two hours late or more shows its age, for example `3 d old`; check that it still holds before acting on it. A quiet reply older than 24 hours is not delivered; `tmt result` still shows it. A paste is capped at 32 KiB, split only between items; the remaining items arrive in the next one, in order. After an uncertain handoff, inspect Core's state and retain the original request IDs; Core owns settlement and the checklist must not be replayed.

## Run the minute tick

```bash
tmt digest tick
```

When the Ops board clock is running, it runs the tick for you. Without Ops, run `tmt digest tick` once a minute from cron or launchd (child timeout 90 s). Each invocation stays until the next minute boundary; another invocation exits quietly while the first holds the lock. A Core call already in progress may finish within its existing bound before tick exits.

In interval mode, tick offers delivery when the oldest ordinary message reaches the interval or the ordinary message count reaches the flush threshold. Low messages do not advance the interval or auto caps. A due message still needs Core's live readiness checks; a busy or approval-blocked member can wait longer. Core may still deliver at the end of the member's turn.

For `auto`, tick holds automatic messages while the member is busy. An ordinary message that arrives while the member is idle is offered at once; otherwise the provider's turn end delivers everything held as one digest. At the latest, once `maxCount` messages are held (default 5) or the oldest has waited `maxWait` (default 5 minutes), tick offers the digest without waiting for idle (Core still needs the live session and clears approval), so a member that never reports idle is not held for ever. Set them with `--max-wait 30s..1h` and `--max-count 1..100` on `tmt digest global auto` or `tmt digest <member> auto`; a member's own caps win over the global ones, and Ops shows `Latest in m:ss` for the time left.

Ticks renew resolved interval and auto holds; Focus/Sleep use the existing two-minute window without an auto cap. Sleep offers no delivery; Focus offers only eligible urgent traffic. Ordinary full-checklist handling resumes when the restriction ends. If ticks stop, an interval hold lapses after the greater of the configured interval and two minutes, an auto hold after two minutes, and normal delivery resumes at the next admitted opportunity. Resolved direct receiving clears the hold when a tick applies it.

Successful ticks are silent unless Core needs an upgrade for orchestration receiving; that diagnostic preserves existing delivery. Invalid settings, unavailable Core and delivery errors produce a nonzero exit. Do not replay a delivery after an uncertain outcome; Core retains its claim and settlement state.

## Read status

Decision rows record changes, so gaps alone do not imply missed ticks.
Check `tmt tick status --json` for clock ownership.

With Go Digest enabled, status warns on standard error if the last recorded
tick is over three minutes old or a backlog that old has no tick record.
When Go Core finds a full idle claim stranded for two minutes during flush,
it settles the claim as `uncertain`. The decision records the reason
`stale_idle_claim`. Inspect the input in `tmt x`. The sealed items stay out
of later batches. Independent arrivals can proceed on a later tick.

`tmt digest status --json` returns one read-only document for all saved identities, with resolved modes, held-message counts and ready-made labels. Use `--window 24h|7d|30d|lifetime` (default 24h) for estimated context-input tokens avoided; `savings.series` splits a recent window into the same buckets as `usage report` (hourly for 24h, daily beyond); `--max-buckets N` (1-720, recent windows only) cuts it on Core's `consumption.history` grid for the same `maxBuckets` instead, so 7d with 168 is hourly. Each row also carries Core's `nextEligibleAtMs` and `lastDelivery` (the latest delivery turn: `messages` in `batches`). Lifetime starts when Digest begins collecting; unavailable or incomplete evidence is never zero. This is a gross estimate, not billed tokens or turns saved. Additive `cost` quotes the latest evidenced model at standard base uncached input list price; label it as an estimate at list price, never money saved. Missing prices, models or coverage remain null. History is bounded: `decisions` and its report carry `coverage`, so read `complete` before comparing a long window. It does not tick, deliver messages or change settings. Prices come from one public file that `status` refetches anonymously from the repository (2 s deadline, at most every 30 s, no token) and falls back to a private cache and then the built-in table; `pricing.origin` says which. Set `TMT_DIGEST_PRICING_URL=off` to turn that request off.

## Read usage

`heldCount` is what still waits for the member; answered, withdrawn and read messages leave it, and quiet confirmations are not in it. Read `dueCount` for the number currently deliverable. A positive `heldCount` alone does not imply delay. `delivery.state` is `none` when off, `unknown` when data or tick evidence is missing, `late` after more than two intervals (auto uses max wait) of failed due attempts, and `ok` otherwise. Check `delivery.reason` and `failingSinceMs`. Turn-end deliveries clear on the next tick. A failure before a hold can briefly show as late when the hold ends.

`tmt digest decisions --json [--since 24h|7d|30d]` lists the decisions each tick recorded: for every member holding messages, the rule that decided it (`interval_deadline`, `flush_count`, `auto_hold`, `auto_cap`, `auto_idle_point` (rows recorded before auto held messages), `off`, `urgent` or `not_due`), the held count and oldest held age it saw, and Core's answer to the delivery opportunity (`outcome`, null for `not_due`). Rows hold counts and times only, never message text, and one is written when a member's rule, answer or oldest held message changes or the previous record predates the last delivery. It holds until that member's next row. It reads only Digest's own history and does not tick or deliver. `tmt digest decisions --report --json` reports the turns the delivered digests saved: messages, the baseline of one delivery per message, actual deliveries, `turnsSaved` (an upper bound: a busy agent may combine queued messages anyway) and the delay from arrival to delivery, per member and in total, with what could not be measured counted in `excluded`. Read the measured figures first: `measuredSaved` counts only messages that arrived while their member was idle (one that arrived while it worked would have joined that turn), `wakeUps` gives Core's measured tokens and median API-equivalent cost per wake-up (null with `no_price` for a model the price file does not list, never a guess), and `avoidedCost` is the only figure labelled an estimate: a member's only when every measured wake-up had a price, and the total the sum of those members' costs, with `covered` and `unpriced` (saved wake-ups and the models without a price, never a cost) saying whom it covers; `wakeMethod` states the rules and the price table used (`pricing.origin`: `cached` or `built-in`). The report never fetches prices; `status` is the only command that refreshes them. `--recompute 20m` adds the same figures for another interval, estimated from arrival times only (Core's readiness wait is not modelled, so its delay is a lower bound; it compares rules and does not predict them). `auto` and `off` cannot be recomputed. Each member row also has `setting` (its stored mode, whether it is inherited, and its own auto caps) and `commands.restore`, the command that puts that setting back; with `--recompute`, `commands.set` tries the interval. Copy both before changing a setting: the report writes nothing, and its restore reflects the setting when it was read. A member woken only by messages Digest never held still has a row, ranked by `wakeUps.delivered`.

`tmt digest usage report [--since 24h|7d|30d] --json` reads token usage per member and model, account limits with their pace, and who messaged whom. `--csv usage`, `--csv credits` or `--csv exchange` prints the same rows as one table. `--explain-price` prints the price row used for each model (start date, source, check date and table version) or why it has no price (`no_price`, `class_price_missing`); with `--json` it adds that as `priceExplanation`. For Codex, `credits` is the account credit balance per bucket with the service tier seats used (hourly for 24h, daily for 7d and 30d); an absent tier is unknown, not `default`. Everything comes from Core and nothing is stored. Unavailable evidence is listed as unavailable, never as zero, with Core's `cause` when it knows why nothing is sampled (`no_binding`, `no_agent`, `no_sampler`, `not_sampled`: an offline identity, a pane with no agent session, an agent launched outside `tmt run`/`resume`, or one launched there but not sampled, for which relaunching through `tmt run`/`resume` or installing the usage hook helps); a partial seat says so in `coverage`, whose `startsAtMs` is where its evidence begins (Core records from the first read and never backfills earlier time). Account limits prefer Core's account-level `consumption.limits` whole, per account; an older Core falls back to each seat's readings. Seat-derived Claude limits are best-effort cached evidence from the seat’s own Claude config root; `observedAtMs` is the original fetch time, which can be old even while a window remains current. Missing or unusable cached windows are unavailable (`not_observed`), never zero; reporting never refreshes them. Windows end at the last completed five-minute boundary (`window.toMs`). Treat names in CSV as untrusted text: a leading `=`, `+`, `-` or `@` is already escaped with `'`. `tmt digest usage report --from <RFC3339> --json` (a start within the last 32 days, such as a billing period's) adds `spend`: list-price spend per billing vendor (`anthropic`, `google`, `openai`) since that start and over the last 3, 6 and 24 hours, each value with `complete`, `lowerBound` and its reasons; it is an estimate from recorded tokens, never a bill, and an incomplete value is not an exact balance.

## Inspect help and the skill

Use `tmt digest --help`, `tmt digest tick --help`, `tmt digest status --help`, `tmt digest decisions --help`, `tmt digest usage report --help` and `tmt digest skill`. The skill command prints the bundled instructions without Core discovery or storage access.

Install the official extension through `tmt extension install digest --skills`. Ask the user before installing. Use the managed extension upgrade path, `tmt extension upgrade digest`; do not overwrite a command managed by another installer.

## Team rules

Use `tmt digest rules list --team core --json` and `show ID --team core --seat NAME --json`
to inspect current scope and revision. `--team` takes a room name or ID, or a squad
name as `tmt ops squad ls` shows it. A bound agent must be a room member and
orchestration lead to edit. The recorded local human may manage team rules in
any room from a personal terminal without selecting an identity or seat.
Use `delete ID --team core --if-revision N --reason TEXT` to permanently retire
a rule. List and show accept `--all` to include retired IDs. History keeps the
deletion. Create a new ID to reuse the name.

For a reminder after compaction, use enforce mode, a discipline trigger with
mode `compact` and an output prompt. Claude and Codex receive it
after notes when space permits. It never wakes the agent.
Never put credentials or private content in a rule or change reason.

Use `tmt digest rules try report --team core --seat NAME --json` to simulate
one timer occurrence without sending or changing history. Only enforced timers
send. Rules run no script or model: use a check job (`tmt orch job`) for a condition.

```sh
tmt digest rules dry-run ci --team core --file rules.toml --since 1h --json
tmt digest rules set ci --team core --file rules.toml --if-revision 0 --reason "Measure repeated checks" --json
tmt digest rules history ci --team core --json
tmt digest rules effect ci --team core --revision 1 --window 1h --json
tmt digest usage report --since 1h --json
```

Use `trigger = { kind = "discipline", mode = "passive", n = 5 }` with
a short, single-line `output.prompt` for
a reminder on every fifth settled checklist message. Observe records the
crossing. Enforce adds one line only when it fits. Direct typing does not
count. Summaries count but keep their exact text. Read `settledMessages`
with `tmt digest rules show ID --team core --seat NAME --json`.
For a scheduled reminder use `mode = "active"` with cron and zone instead
of n. It uses the timer runner.

Use the returned revision for every edit. New rules observe by default.
Review would-be actions before setting `--mode enforce`. Revert a seat to team
settings with `revert ID --seat NAME` or disable the team rule with `revert ID`.
Both require `--team`, `--if-revision` and `--reason`. Replay only uses recorded
evidence. Missing evidence is unknown. Defining a rule does not install a driver.
