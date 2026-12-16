# TMT CLI and Go runtime (#6938)

The shipped CLI and its isolated development build share Go sources. The
[porting record](PORTING.md) maps historical Rust checks to their Go owners.

## Development build isolation

- The binary is `tmt-go`. Its data root is `TMT_GO_HOME`, else `~/.local/share/tmt-go`;
  it ignores `TMT_HOME`. `internal/home` refuses any root overlapping the native
  root (`TMT_HOME`, `$XDG_CONFIG_HOME/tmt`, `~/.config/tmt`) or holding `tmt.db`.
- No package writes provider directories or provider settings. Hooks, channel
  config and skills are injected per launch under the tmt-go root.
- Tests use fake providers (`test/fixtures`) and reach tmux only through
  `test/tmuxtest` (private socket, TMUX unset, host default refused).

## Layers and owners

See [the repository agreement](../AGENTS.md) for ownership and delivery.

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

## Schema

`internal/adapters/storage` owns the migration names and SQL. Its
`TestTrialSchemaPinsMatchNativeSources` checks them and the hook queue version
against the recorded migration history. Historical readers provide comparison
fixtures only. Returning to a Rust CLI after a Go write is unsupported.

## Parity target

Parity tests use the published Rust binaries and archive digests in
`test/parity/native-release.pins`. Follow the Go workflow to verify and extract
the archive for the host, then run
`env -u TMUX -u TMUX_PANE TMT_GO_PARITY_NATIVE=/absolute/path/to/tmt go test ./test/parity`.
`PORTING.md` records the source revisions and test mappings.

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
