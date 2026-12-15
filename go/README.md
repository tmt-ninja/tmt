# tmt-go (experiment #6938)

Go port of the native `tmt` executable (`rust/crates`), built on the long-lived
branch `poc/go`. It is never merged into `main` without a separate owner decision.
The plan, ownership and open questions are on #6938.
Phase 2 (area review, alignment and fixes by the TUI, GUI and Core squads) starts from
[PHASE2.md](PHASE2.md).

## Isolation

- The binary is `tmt-go`. Its data root is `TMT_GO_HOME`, else `~/.local/share/tmt-go`;
  it ignores `TMT_HOME`. `internal/home` refuses any root overlapping the native
  root (`TMT_HOME`, `$XDG_CONFIG_HOME/tmt`, `~/.config/tmt`) or holding `tmt.db`.
- No package writes provider directories or provider settings. Hooks, channel
  config and skills are injected per launch under the tmt-go root.
- Tests use fake providers (`test/fixtures`) and reach tmux only through
  `test/tmuxtest` (private socket, TMUX unset, host default refused).

## Layers and owners

| Path | Owner |
| --- | --- |
| `go.mod`, `cmd/tmt`, `internal/ports` (go-1 mandate: provider form ports including ProviderFormStore.RecordProviderForm and ProviderFormObservation, DispatchCreator, OrchTalkResumer, OrchConfigWriter, BindingRepo.BindingExists, the RuntimeUsageTarget/RuntimeUsageObservation Codex family fields for GO1-11, ProcessSpec.MaxStderr and ObserveStderr for CLI-48, DigestLearningStore.RecordDigestOutcome for CLI-49d, and BindingRepo.ReadAgyHookTarget, ReadAgyRememberedStart, ObserveAgyStartup, ContinueAgySession with AgySessionContinuation, RecordAgyStartRefusal with AgyStartRefusalObservation and AgyStartRefusalReason, ObserveAgyPreInvocation and ObserveAgyToolActivity with AgyHookTarget (including CaptureSelectionFingerprint), AgyStartupObservation (including optional Owner and RuntimeIncumbentEvidence with unchanged Pi aliases for independent child replacement, FirstPreInvocation for managed admission or exact current remembered independent resume, and InitialAdoption for independent PreInvocation or non-interrupted Stop), AgyPreInvocationObservation (including optional Owner for first and later invocations on the exact current owner, runtime and session) and AgyToolActivityObservation (including optional Owner for the exact current managed session) for CLI-29), `internal/home`, `internal/flavor`, `internal/archtest`, `test/tmuxtest`, `test/parity`, `.github/workflows/go.yml` | tmt-go-lead |
| Everything under `go/` not listed for the lead (core, storage, adapters, cli, output, tests and fixtures). go-2, go-3 and go-4 retired 2026-11-30; their open items and backup branches are in PORTING. | go-1 |
| night seat (Opus): CLI-15/18/14 talk Remote and non-tmux; owns `internal/adapters/remotemsg`; mandate `adapters/pty/pane_direct*.go` (ObservePane, DeliverPane for unbound pty panes, CLI-14); GO1-04 peer final acceptance and forwarding for Remote (storage request finals for remote attempts, 11-30); CLI-02 Pi channel `adapters/channel/pi*.go`, Pi enrollment and delivery wiring in `cli/run.go`, `cli/run_foreground.go` (Pi lease block only); Pi cluster GO1-46..49 and GO2-21 (Pi launch readiness, incumbent replacement, activity writes, final capture, `__hook` lifecycle: `drivers/pi`, `cli/hook_pi.go`, Pi launch paths, and the Pi case only in `cli/resume.go` plus the Pi driver and mode admission in `adapters/storage/resume.go` and the Pi resume intent in `adapters/storage/launch_intent.go` and the resume branch of `adapters/storage/pi_launch.go` admitPlainPi, and the pi case of `adapters/runtime/session_presence.go`) from 12-01; native hook budget margins in the hook paths; GO1-17 and GO1-15 resume (cli resume and switch-driver paths, storage resume preference fences) from 12-01 03:xx; GO1-15 step 4 (12-02): `runPlan.launchFailure` in `cli/run.go` and the single `refuse()` routing in `cli/run_foreground.go` launchForeground; GO1-15 step 3a (12-02): `adapters/storage/launch_preset.go` and the write side of `resume_preset.go`, one association call each in AdmitLaunch, admitPlainPi, adoptLateLaunchSession, ObserveCodexHook and ObservePiHook (not Agy), `BindingRepo.RecordLaunchPreset(identity, preset, clear)` and `RetainLaunchPreset(identity)` plus `LaunchPresetCapture` in ports, `cli/launch_preset.go`, `runPlan.launcher` (set once in prepareRun) and `runPlan.rebound`, the preset record after child.Start in launchForeground and the retain and rebound in launchSwitch, and the run.rs:312-319 warning in `prepareExactResume`/`preparePiResume`; GO1-15 step 5a (12-02): `cli/resume_move.go`, the --move dispatch in `cli/resume.go`, and in `cli/binding_mutation.go` only the moving selection (bind and reserveBinding accept the verified-stopped old binding, clear its marker after activation); GO1-15 step 5b (12-02): the handoff recheck in `cli/talk.go` (expectedBinding, deadline), `requestHandoff` in `cli/switch_driver.go`, the move from another pane in `cli/resume_switch.go`, and the opt-in reply step in `test/fixtures/fakeclaude` (lead grant); GO2-23/GO2-25 (12-02, lead grants): resume launch fingerprint in `adapters/storage/resume.go`, `selectLaunchChannel` and `AdmitLaunch` in `launch_intent.go`, `adoptLateLaunchSession` in `launch_activity.go`, the pending-thread branch in `codex_hook.go`, `flavor.EnvLaunchObservation`, the HookLaunch wire in `cli/hook_callback.go`, and opt-in `TMT_FAKE_CLAUDE_SESSION`/`TMT_FAKE_CLAUDE_HOOK_EXECUTABLE` in fakeclaude; the Claude path-too-long preflight in `adapters/channel/plan.go` and its CLI message; ports.ResumeLaunchExit.Channel and the exited-resume record in SettleResumeLaunch (GO1-17b); hook caller snapshot polling (native `observe_pane_snapshot_with`) in cli hook paths plus an exported retryable-error predicate in `adapters/tmux`; GO2-22 SessionStart context output for every provider (native `runtime/hook_protocol.rs::encode_context`, `drivers/agy.rs::encode_context`, `provider_hook_command.rs` bound and unbound paths) in the shared hook-output path; new `cli/run_pi_channel.go`, `cli/send_now.go`, `cli/talk_live.go`, the lease-directory parameter in `adapters/channel/claude.go` and Pi inspection in `adapters/channel/recovery.go` (11-30); storage mandate (11-30) for the Remote route only in `adapters/storage/request_rows.go` (remote columns), the remote rules in validatePrepared, and BeginSend/Settle on remote attempts; finals and forwarding stay GO1-04 (go-1) | go-2 |
| `internal/jobcalendar`, `internal/hostgrammar`, `internal/driverprotocol`, `internal/ptyprotocol`, `internal/tuicomponents`, `internal/tui` | lead (ported by core-agy, returned to Core) |

`internal/archtest` enforces: core imports only the standard library and `golang.org/x/text`, with no I/O;
ports imports only core; adapters never import cli; only `internal/sys` uses
`syscall` or `x/sys`. Only `internal/sys` and the shared `internal/sqliteopen` package
use `unsafe`, and only `adapters/storage` and `extstate` import `internal/sqliteopen`. Only
adapters and extstate import `internal/sys`. Production code
never imports `go/test`; modules outside the standard library are on an approved list.

## Shipped build and development build

The shipped `tmt` is `go build -tags nativecompat ./cmd/tmt`, packed by
`go/scripts/go-native-artifact.sh` into the native `tmt-cli-<target>` archive (Ben, 2026-12-11).
The default build is the isolated `tmt-go`, for development only; it is never shipped.
`go/scripts/install-local.sh` (go-4) builds that `tmt-go` and places it at `~/.local/bin/tmt-go`,
beside the native `tmt`, never replacing or aliasing it.

## Branch flow

Each seat works in its own worktree on a local branch tracking `poc/go`, commits
only in the paths it owns, then `git pull --rebase origin poc/go` and pushes.
Nobody force-pushes `poc/go`. A change to `internal/ports`, exported `internal/core`
types used by ports, `go.mod` dependencies or `archtest` goes through the lead.
Before every push: `gofmt -l .` empty, `go vet ./...`, `env -u TMUX -u TMUX_PANE go test ./...`.

## Schema

`internal/adapters/storage` owns the migration names and SQL. Its
`TestTrialSchemaPinsMatchNativeSources` checks them and the hook queue version
against the frozen Rust rollback baseline.

## Parity target

Parity tests (`go/test/parity`, opt-in) compare tmt-go with a native `tmt` built
from this branch's own `rust/`, which tracks `main`: the lead merges `main` into
`poc/go` at each milestone. Build it with
`CARGO_TARGET_DIR=<private dir> cargo build -p tmt-cli --bin tmt` and run
`TMT_GO_PARITY_NATIVE=<private dir>/debug/tmt go test ./test/parity`. An
installed release is only a fallback. When a Rust or TypeScript test pins a
command's output or behaviour, its assertion is ported 1:1 or run against tmt-go,
and the mapping is listed in that owner's section of `PORTING.md`.

### Herdr companion

`cmd/tmt-driver-herdr` builds the managed CLI archive's `tmt-driver-herdr`
companion. The Herdr adapter uses `internal/driverprotocol` and
`internal/hostgrammar` for the same public wire and pane grammar. It dispatches
the same Herdr CLI operations and local focus request. Markers remain under
Herdr's existing `tmt` token source. The companion owns no database and does not
migrate approval receipts, host bindings or Herdr state.

Run the private executable pair from `go/` with
`TMT_GO_HERDR_ORACLE` set to the absolute Rust companion from the pinned
native release. The Go workflow's native pairs supply that oracle. Its checks
compare stdout, stderr, exit status, Herdr argv, focus request and final
private-fixture state. Its `existing_marker_round_trip` row publishes a
multibyte marker with the Rust companion, reads it with Go and checks that
the stored bytes remain unchanged. Go-only runs use a Go publisher and
still assert the expected wire and effects.

The Go CLI archive keeps the executable and notices in their existing slots.
If the cutover needs to roll back, reinstall the preceding verified CLI
archive with its original Rust companion through the supported installer. Keep
the data root and live Herdr state in place.

### Mixed SQLite check

`TestMixedNativeSQLiteProcess` verifies Go and native SQLite locking, WAL
visibility and the opted-in last close on one temporary database. Build
`internal/sqliteopen/testdata/native_peer.rs` with
the same Rust toolchain and bundled SQLite artifacts as the native parity
target. Use the exact `librusqlite-*.rlib` and the directory containing the
matching `libsqlite3.a` from that build. Run from `go/`:

```sh
rustc --edition 2024 \
  -L "dependency=$TMT_NATIVE_DEBUG/deps" \
  -L "native=$TMT_NATIVE_SQLITE_LIB_DIR" \
  --extern "rusqlite=$TMT_NATIVE_RUSQLITE_RLIB" \
  internal/sqliteopen/testdata/native_peer.rs \
  -o "$TMT_GO_SQLITE_RUST_PEER"
TMT_GO_SQLITE_RUST_PEER="$TMT_GO_SQLITE_RUST_PEER" GOMAXPROCS=3 GOFLAGS=-p=3 \
  go test -tags nativecompat -count=1 -v ./internal/sqliteopen \
  -run '^TestMixedNativeSQLiteProcess$'
```

Set the peer path to an absolute executable path under a private directory.
Without that path the `nativecompat` test reports the mixed check as skipped.
