# Focused Core checks

Use [the Go checks](development.md#go-checks) as the gate. These package
selections help locate focused tests. Choose exact test names with `-run` and
use hosted jobs when local host rules prohibit the fixture.

| Change                               | Go test packages                                                                                          | Evidence                                                                                                                        |
| ------------------------------------ | --------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Codex launch, enrollment and channel | `./internal/adapters/drivers/codex`, `./internal/adapters/channel`, `./internal/cli`                      | Loopback transport, lock-scoped records, exact launch arguments, receipt loss and absolute deadlines.                           |
| Reply notices and requests           | `./internal/adapters/delivery`, `./internal/adapters/storage`, `./internal/cli`                           | Body limits, quoting, timed claims, no replay after input and indexed ID-prefix selection on private SQLite.                    |
| Usage and consumption history        | `./internal/adapters/runtime`, `./internal/adapters/storage`, `./internal/adapters/api`, `./internal/cli` | Private provider fixtures, cursor and rollup behavior, advancing counters before Stop, no double counting or retention renewal. |
| Target resolution and setup          | `./internal/adapters/tmux`, `./internal/adapters/host`, `./internal/adapters/install`, `./internal/cli`   | Exact sockets and process evidence, isolated HOME and startup files, controlled deadlines and cleanup.                          |
| Style and command output             | `./internal/clistyle`, `./internal/output`, `./internal/cli`                                              | Human text, JSON, stream selection and status.                                                                                  |
| Local MCP                            | `./internal/adapters/mcp`, `./internal/cli`                                                               | Private stdio and owner-local scope per the [MCP contract](../../../../contracts/mcp-v1.md).                                    |

## Codex driver

The [Codex contract](../../../../contracts/codex-channel-v1.md#transport-and-qualification)
owns transport budgets and uncertainty. The Talk observer deadline begins
before a synchronous send and does not cancel transport. A refused-connect
fixture holds the bound, non-listening socket until the attempt ends.

## Consumption history

Use `contracts/consumption-history-v1.json` and the independent
[storage fixture](../../../../typescript/test/native/storage-fixture.ts).
`usage-hooks.e2e.test.ts` verifies admitted hooks, context usage and compaction.
Never sample a real account. Preserve child exit status and prove child cleanup.

## Targets, hosts and setup

A scratch tmux server runs only through `scripts/private-tmux.sh <scratch-dir> <tmux command>`: the socket is fixed at `<scratch-dir>/tmux.sock`, `TMUX` and `TMUX_PANE` are dropped, and a scratch directory inside a host socket directory is refused; stop the server with the same call. The rule, and what an agent may still do on the host server, is [Host tmux safety](../../../../AGENTS.md#host-tmux-safety). To run `tmt` against a scratch server, use `env -u TMUX -u TMUX_PANE TMUX_TMPDIR=<scratch-dir>`; a throwaway `TMT_HOME` alone does not isolate the server. Test fixtures start servers only through `privateTmux` (TypeScript), Go's `go/test/tmuxtest` or the e2e wrapper, which assert the socket private. The project hook in `.claude/settings.json` (`typescript/scripts/host-tmux-guard.mjs`) refuses a host-server `kill-*`, `set-option -g/-s` or `set-hook` in the Bash tool of Claude Code sessions only; Codex members never read it, so the rule above is what they follow. The hook fails open: a crash or an unreadable payload reports and lets the command run.

## Local MCP

Use the package selection above with private state and stdio. The fixtures need
no tmux or provider credentials.

## Executable fixtures and snapshots

**ETXTBSY.** A fixture that writes an executable and runs it can fail with
"Text file busy": another test thread's `fork` holds a copy of the write
descriptor until the child's `exec`. Production code never retries it. Pick the
rule by who writes and who runs:

- The test writes a script and controls how it runs: run `/bin/sh <script>`.
- The test writes a stand-in something else execs by path (a fake `tmt` or `tmux`
  on `PATH`): use the Go test harness for Core; Rust extension tests use the dev-only
  `tmt-test-support::write_executable(path, bytes, mode)` (short-lived `sh`
  writer, cleared environment, thirty-second bound, no retries; keep the 0700 or
  0755 mode).
- The product writes then execs (an installer and its verifier): wait out the
  window with a bounded retry of only that error in the fixture.

In `typescript/test`, publish every written executable or interpreted fixture
through `test/support/executable-fixture.mjs` (`writeExecutable`); synthetic
installers use its `--write FILE MODE` entry point. Never replace malformed
fixture bytes, add ETXTBSY retries or extend deadlines. Run the Go architecture tests for Core fixture boundary changes.

**Rust extension snapshots.** `insta` snapshots live beside their tests. After an intended change run
`INSTA_UPDATE=always cargo test -p <crate>`, delete leftover `*.snap.new` files and
review the diff. CI never updates snapshots.

## Architecture guard

`go/internal/archtest` checks imports, effect ownership, subprocess fixtures and
other source boundaries. Run it from `go/` with `go test ./internal/archtest`.
Review behavior and effects separately.
