# Run the door, discovery and settings

The exact public documents, remembered-port and busy-port behavior, route-prefix
format, `stop` semantics and the browser-opening rules belong to the
[channel contract](../../../../contracts/remote-channel-v1.md#local-cli-discovery);
This page covers the loopback door and its implementation checks.

## Run the door

Build the Go CLI and Remote, put `go/bin` on `PATH`, then `tmt remote serve`. Human startup
returns after background handoff and links to the browser entry at `/`, not the protocol base. Use `tmt remote status --json` and `tmt remote stop` to inspect
and end that same owner. `serve --foreground` keeps terminal ownership; exact bare `serve --json`
also remains foreground for existing supervisors. Explicit `--background --json` detaches with
the unchanged protocol descriptor. Direct invocation needs an absolute `TMT_EXECUTABLE` and never
searches for another core. Stop preserves pairings/grants and cancels pending pairing/held work;
launcher departure after accepted handoff does not stop it.

`go/internal/remotecmd` owns CLI dispatch. Its `serve.go` validates the input
and output limits advertised by Core against the door and operations bounds.
`go/internal/adapters/remote/door/http.go` bounds connections, headers and bodies.
The shared `go/internal/adapters/extserve` package owns the native self-exec worker,
private handoff (Ready -> Accept -> Accepted, the no-kill cutoff, bounded cleanup
and reap, lost acknowledgment) and failure-record writer. The
[extension-serve contract](../../../../contracts/extension-serve-v1.md) owns those semantics for
Remote and Colab, so read it there. Remote supplies the Ready shape
and validation, its error codes and hints, the limits and the serve-error phase mapping.

Only the background worker clears/writes fixed `remote/serve-error.json`, admitted under Serving.
It is a bounded sanitized terminal failure record, not a log or health inventory. Duplicate starts
cannot clear it; writes/close precede lease release. Empty/missing/unwritable records are not proof
of healthy exit. Inspect the local file alongside `status`; use `serve --foreground` for terminal
troubleshooting. Do not reset state or automatically restart after uncertain startup.

Serve owns the lease-bound `objecthub.Service`; [object-backends.md](object-backends.md#modules)
owns startup/demand setup, degradation, single-flight budgets and shutdown. Only an admitted
Colab Local declaration enables it; ordinary door discovery promises no object readiness.

## Open a local page

Run `tmt remote open /remote/` or `tmt remote open /remote/settings` to open the running local door.
The native opener connects a new browser with read-only access, without terminal word comparison,
except for the [manual-offer plain-open rule](../../../../contracts/remote-channel-v1.md#native-automatic-opens).
Printed/shared links stay short and code-free. `--json` alone prints only the short result and creates no pairing offer. Explicit
`--open --json` opens and reports the actual outcome; `--no-open` wins over both. Manual `tmt remote pair` remains the advanced path, including explicit
sending policy. Inspect people with `tmt remote members --json` and their machine IDs/policy with
`members machines <member-id> --json`;
serve also logs each automatic enrollment without its code. If the browser refuses a used or
expired open, reopen the page from the machine for a new link; `tmt remote pair` remains the
fallback if connection still fails. The
[pairing contract](../../../../contracts/remote-channel-v1.md#native-automatic-opens) owns the
60 s first-use/local-argv boundary and the versioned extension `launch` seam; Colab caller adoption
is tracked separately in #3868.

## Discovery and restart implementation

Serve remembers the bound port since Remote schema 5 (`door_port`). Schema 6
(`short_route_prefix`) regenerates an existing machine's non-credential route prefix
once, preserving its ID, key, origin-bound grants and port. The shared canonical
validator admits that format in store, routing and live status. The schema-5 fixture
proves migration persistence and rollback; stopped status still reads the schema-5 port
without migrating. Browser reopen adopts the current path.

Status resolves core's public `storage.root` once, then uses the running control
socket. With an absent or stale socket, it admits an existing private layout and takes
an existing serve lease before opening SQLite read-only. It never calls
`remotestore.OpenServing`, creates files, migrates old schemas or reads the machine key.
Pre-schema-5 state reports no remembered port. Unsafe files, malformed/silent
control replies and a held lease without reachable serve return errors. A serve
that answers the operation as unknown (alpha.1's `REMOTE_INPUT_INVALID` or the
current `REMOTE_CONTROL_UNSUPPORTED`) maps to `REMOTE_SERVE_OUTDATED` for both
ordinary status and stop, in `control.Client.operation`. The optional
`status --machine --json` projection instead preserves the original unsupported code/message
without that restart advice, using the same control request/framing owner. Its exact four-key
live reply adds `Pairing.MachineID`, already captured by serve; it never opens Store or an offer.
The existing canonical UUIDv4 validator and origin/prefix rules validate that projection. Ordinary
live status keeps its three keys and may add `origins` and `sharing`; both projections keep the same two-key stopped result.
`status --objects --json` is a separate optional four-key running projection of Local channel
state, from a read-only view of the same service slots. It never triggers setup; stopped output
is unchanged. Door readiness is independent of channel readiness.
The optional projections
preserve unsupported peer errors. No HTTP descriptor or second status acquisition supplies a replacement hint; the
[owning contract](../../../../contracts/remote-channel-v1.md#local-cli-discovery) defines its
best-effort observation and use-time authority limits.

The private pairing offer carries `ownerPolicyVersion:2`. Auto-upgrade can replace the CLI
while an older serve keeps running, so every pairing flow requires that marker before exposing
an offer or confirming. A mismatch returns the existing `REMOTE_SERVE_OUTDATED` restart hint;
version 1 cannot honor owner name/expiry narrowing.

Stop sends one control request to set serve's SIGTERM shutdown flag, then waits for
the lifecycle lease and verifies socket cleanup while holding that lease. It never
looks up or signals a PID.

`restart --json --no-open` uses a read-only candidate check and the current owner's private
snapshot to prove background mode and window identity; home, lease, route and port reuse their
existing records. The snapshot also carries the binding of an open network entry, and only a
restart passes it on. `restart-stop` checks the existing offer -> live -> Store owners and object
channel/transfer accounting, then sets the ordinary stop flag while the serve lease is held. Busy work
defers untouched; approval cancellation is unchanged. No new admission guard closes the narrow
check-to-stop race: newly arriving work may be interrupted as by ordinary stop. The
[channel contract](../../../../contracts/remote-channel-v1.md#local-cli-discovery) owns outcomes,
exact-endpoint cutover, bounds and uncertainty. Foreground/legacy owners stay running. The
replacement gets one start after lease/socket cleanup, with no port fallback or successor stop.

Verify on disposable roots with task-owned children:

```bash
(cd go && go test -tags nativecompat ./internal/remotecmd ./internal/adapters/remote/control ./internal/adapters/storage/remotestore)
```

CLI cases assert exact status shapes, unchanged stopped-state bytes/mtimes/files,
same-origin restarts, occupied-port refusal and recovery, explicit port choices,
standalone human URLs, control stop and repeated idle stop, real paired-grant
survival across stop/serve, and listener/socket/child cleanup. State cases cover
non-creating reads, legacy schema without migration, damaged remembered ports,
and bounded lease-release confirmation. Optional machine cases compare the owned readiness
machine across isolated roots, preserve stopped bytes/mtimes/inventory, reject partial/invalid
IDs and distinguish original unsupported refusals from ordinary outdated-serve advice.
Readiness is the serve output event; no real account, model or core database is used.

## Browser opening and settings

`go/internal/remotecmd` passes the local setting and CLI flags to `control.OpenPage`. The
[contract](../../../../contracts/remote-channel-v1.md) owns which conditions suppress
an open. `settings` owns the private `settings.json` / `settings.lock` under Remote's
existing layout, independent of the database/serve lease. Missing settings use the default;
malformed settings use it with a human warning, and a file that cannot be read turns Remote off.
`remotestore/access.go` owns that decision and `door/admission.go` applies it: `Admit` is the only
way to a listener (guarded in `go/internal/archtest`) and `WhileOn` rechecks it. The
[contract](../../../../contracts/remote-channel-v1.md#remote-on-and-off) owns the rules. Setters serialize through the bounded lock.
`settings remote-name <name>` sets the local Remote presentation name; settings JSON reports
`remoteName` or null. An unchanged name does not write. After an unconfirmed write, read
settings before deciding what to do next.

The [settings/device page authority](../../../../contracts/remote-channel-v1.md#remote-settings-browser-authority)
is separate from paired channel trust. Its native/SDK implementation reuses this settings owner and existing
device/session mutation owners; shared presentation supplies no authority. The contract owns settings
semantics and the explicit talk-scope toggle.

## Management implementation

Local pairing survives session end and restart. Opening the pairing page with a valid stored
pairing reopens it without adding a device. The owner reads `tmt remote members --json`, then
`tmt remote members machines <member-id> --json` for exact machine IDs and last use.
`members rename <member-id|unique-name> <name>` changes the person name;
`members rename-machine <client-id> <name>` changes only the machine name.
`members sending <member-id|unique-name> on|off` changes the person's sending choice;
`members revoke <member-id|unique-name>` revokes their machines, while
`members remove-machine <client-id>` targets just one. Add `--member-revision` and, for
machine actions, `--grant-revision` to require the values just read. All support `--json`.
`members designate <client-id>` / `members undesignate` preserve local browser recovery,
including while stopped. The [contract](../../../../contracts/remote-channel-v1.md#local-members-commands)
owns revision fences, no-change results and interrupted-answer recovery: re-read, then explicitly
rerun; no terminal journal or automatic resend. Route removal may remain pending after local
revocation; offline activity/cleanup is unknown. The legacy `devices` command is not accepted.
Settings-browser authority and bulk confirmation follow the [management contract](../../../../contracts/remote-channel-v1.md#remote-management-protocol).

The [fixed management protocol](../../../../contracts/remote-channel-v1.md#remote-management-protocol)
owns exact wire shapes, immutable outcome/deadline, first-touch uncertainty and recovery policy.
`management` composes the existing JSON settings writer and Store transaction-local device helpers.
Store owns local designation and bounded immutable management receipts. Device effects and receipts
commit in one SQLite transaction; `Devices` owns Session cleanup and events after releasing live/Store
locks. JSON settings and SQLite receipts are separate durability boundaries: uncertain writes are
never reapplied by receipt lookup. Live grant admission is required for all reads. Self-rename
preserves its Session, cookie and held work, then reads the original operation. Lost self-revoke
acknowledgment gets one fresh read-only admission attempt; refusal shows access loss plus unknown
outcome and
`tmt remote members`, never a resend or a committed-revoke inference. No old-key exception exists.
The shared-presentation `/remote/settings` page uses the served SDK and this management owner;
[browser-pages.md](browser-pages.md#settings-page) owns controls and captures. The
[management contract](../../../../contracts/remote-channel-v1.md#remote-management-protocol) owns retained-identity
caps, expiry, capacity recovery and original-outcome rules; no automatic retry or storage reset.

Focused native evidence includes `(cd go && go test -tags nativecompat ./internal/remotecmd ./internal/adapters/remote/... ./internal/adapters/storage/remotestore)` (management storage,
signed admission, settings fault, deterministic management process interruption, CLI/state and existing lifecycle), plus SDK package check/test/build
and regenerated-byte equality. Use the existing isolated roots and the worktree-owned target.

The management interruption test runs the same effect owner in an owned child, which exits at
the named adoption/writer/transaction boundary without unwinding; the parent joins it before
reopening the root. Production passes no observer; there is no runtime fault flag. Pending identity,
file uncertainty and device transaction rollback/commit are verified independently. The browser
fixture also kills/restarts its disposable serve after a signed management commit but before
acknowledgment, then verifies a fresh live Session's original receipt and designation. These are
process-interruption tests, not power-loss or complete product/release acceptance.

New pairings are read only. After the word-match confirmation, the terminal asks separately whether
to allow sending, defaulting to no. Owner-side `--talk` preselects sending and skips that second
prompt; bare JSON confirmation remains read only. `--agents <uuid,...>` and `--hold` require `--talk`
and narrow the issued policy, not enrollment. Owner flags `--name <text>` and
`--expires <duration|never>` choose the final device name and lifetime without another prompt.
Durations use positive `s`, `m`, `h` or `d` units, such as `1h` or `7d`; omitted expiry is `never`.
Terminal confirmation shows the name/lifetime; JSON candidate/paired events echo final `name`
and absolute `expiresAtMs`. The deadline is fixed when the candidate is shown and rechecked
at issuance; the existing grant checks refuse later reads/sends at expiry. Existing grants are
unchanged; no migration ships.
`tmt remote members sending <member-id|unique-name> on|off` changes the person sending choice
through the current serve or under the stopped serve lease, with its member revision rechecked
at the effect. Narrower per-machine grants remain unchanged; designated settings browsers use the existing immutable
management receipt/effect owner. Changed revisions end previous Sessions; revoked grants stay revoked.
A fresh signed open under the retained valid device key can prove revoked or expired authority;
unknown, deleted/corrupt keys and opaque replies remain unconfirmed. The SDK's bounded reopen
ends only on verified proof and offers re-pair, never resending an uncertain original effect.
Restart requires a new current-window open; it does not revive sessions or grant authority.

## Behind a tailnet proxy

`go/test/serveproxy` stands in for `tailscale serve`; no Tailscale code, account or network
takes part. `TestDoorBehindTailnetProxy` (`go/internal/remotecmd`) and `tailnet-proxy.spec.ts`
(remote client, Chromium) prove the door's Host, Origin, header, cookie, tunnel, revocation and
restart rules behind it. Keep its request rewrite equal to Tailscale's `serve.go` when that changes.
The mounted tunnel is reachable only in that Go test. A shipped network door refuses every mount.
