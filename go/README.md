# tmt-go (experiment #6938)

Go port of the native `tmt` executable (`rust/crates`), built on the long-lived
branch `poc/go`. It is never merged into `main` without a separate owner decision.
The plan, ownership and open questions are on #6938.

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
| `go.mod`, `cmd/tmt-go`, `internal/ports`, `internal/home`, `internal/flavor`, `internal/archtest`, `test/tmuxtest`, `test/parity`, `.github/workflows/go.yml` | tmt-go-lead |
| `internal/core`, `internal/adapters/storage`, `test/storagetest`; mandates `cli/hook_flush*.go` (GO1-42) | go-1 |
| `internal/sys`, `internal/invoke`, `internal/clistyle`, `internal/vt100`, `internal/adapters/{process,tmux,host,pty,delivery,runtime,interrupt,verifiedstop,drivers,channel}`, `test/fixtures`; mandates `cli/run_claude_channel*.go`, `tui/comp_terminal*.go` | go-2 |
| `internal/cli`, `internal/output`; mandates `adapters/host/external_focus_select*.go` (CLI-03) | go-3 |
| `internal/adapters/{install,skills,release,config,api,mcp,framedstdio,exthooks,extcmd,tick,digest,orchestration,workspace}`, `test/e2e`; CLI mandates `cli/{api,extcmd,orch,workspace,tick,setup,uninstall,mcp,install,upgrade,extension_hooks}_*.go` (plus the one `mcp`, `install` and `upgrade` dispatch case each, and in `cli/parse.go` only the `upgrade` grammar line and its command-specific `--channel` value case, and in `cli/cli.go` only the per-invocation lifecycle hook collector after `home.Resolve`); mandates `adapters/tmux/workspace_{sessions,capture,restore}*.go`, `adapters/pty/workspace_member*.go` (read-only), `adapters/runtime/usage/consent{,_test}.go` (setup record), `adapters/pty/relaunch_arguments*.go` plus the resume/new argv lines in `adapters/api/ops_terminal_relaunch.go`, `adapters/drivers/claude/account_limits*.go` (read-only) | go-4 |
| `internal/adapters/api/ops_*.go` (new Ops board operations, GO2-20; registry entries in `protocol.go` coordinated with go-4) | go-2 |
| `internal/jobcalendar`, `internal/hostgrammar`, `internal/driverprotocol`, `internal/ptyprotocol`, `internal/tuicomponents`, `internal/tui` | lead (ported by core-agy, returned to Core) |

`internal/archtest` enforces: core imports only the standard library and `golang.org/x/text`, with no I/O;
ports imports only core; adapters never import cli; only `internal/sys` uses
`syscall` or `x/sys`. Only `internal/sys` and the storage-owned `sqliteopen` package
use `unsafe`. Only adapters import `internal/sys`. Production code
never imports `go/test`; modules outside the standard library are on an approved list.

## Install for daily use

`go/scripts/install-local.sh` (go-4) builds `tmt-go` and places it at `~/.local/bin/tmt-go`,
beside the native `tmt`, never replacing or aliasing it.

## Branch flow

Each seat works in its own worktree on a local branch tracking `poc/go`, commits
only in the paths it owns, then `git pull --rebase origin poc/go` and pushes.
Nobody force-pushes `poc/go`. A change to `internal/ports`, exported `internal/core`
types used by ports, `go.mod` dependencies or `archtest` goes through the lead.
Before every push: `gofmt -l .` empty, `go vet ./...`, `env -u TMUX -u TMUX_PANE go test ./...`.

## Schema

`internal/adapters/storage/schema/*.sql` are byte copies of
`rust/crates/tmt-adapters/src/storage/schema`; `scripts/check-schema-copy.sh` fails on drift.

## Parity target

Parity tests (`go/test/parity`, opt-in) compare tmt-go with a native `tmt` built
from this branch's own `rust/`, which tracks `main`: the lead merges `main` into
`poc/go` at each milestone. Build it with
`CARGO_TARGET_DIR=<private dir> cargo build -p tmt-cli --bin tmt` and run
`TMT_GO_PARITY_NATIVE=<private dir>/debug/tmt go test ./test/parity`. An
installed release is only a fallback. When a Rust or TypeScript test pins a
command's output or behaviour, its assertion is ported 1:1 or run against tmt-go,
and the mapping is listed in that owner's section of `PORTING.md`.

### Mixed SQLite check

`TestMixedNativeSQLiteProcess` verifies Go and native SQLite locking, WAL
visibility and the opted-in last close on one temporary database. Build
`internal/adapters/storage/internal/sqliteopen/testdata/native_peer.rs` with
the same Rust toolchain and bundled SQLite artifacts as the native parity
target. Use the exact `librusqlite-*.rlib` and the directory containing the
matching `libsqlite3.a` from that build. Run from `go/`:

```sh
rustc --edition 2024 \
  -L "dependency=$TMT_NATIVE_DEBUG/deps" \
  -L "native=$TMT_NATIVE_SQLITE_LIB_DIR" \
  --extern "rusqlite=$TMT_NATIVE_RUSQLITE_RLIB" \
  internal/adapters/storage/internal/sqliteopen/testdata/native_peer.rs \
  -o "$TMT_GO_SQLITE_RUST_PEER"
TMT_GO_SQLITE_RUST_PEER="$TMT_GO_SQLITE_RUST_PEER" GOMAXPROCS=3 GOFLAGS=-p=3 \
  go test -tags nativecompat -count=1 -v ./internal/adapters/storage/internal/sqliteopen \
  -run '^TestMixedNativeSQLiteProcess$'
```

Set the peer path to an absolute executable path under a private directory.
Without that path the `nativecompat` test reports the mixed check as skipped.
