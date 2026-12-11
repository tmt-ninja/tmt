# Runtime layers and shared packages

[ARCHITECTURE.md](../../../../ARCHITECTURE.md#runtime-layers) owns dependency
direction. [Architecture tests](../../../../go/internal/archtest) enforce the
package rules; [development procedures](../../tmt-dev/references/development.md#architecture-guard)
describe how to run them.

| Layer or boundary | Owner                  | Responsibility                                                                                                                                         |
| ----------------- | ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Pure domain       | `go/internal/core`     | Identity, bindings, profiles, settings, retention, requests and native install policy. It has no filesystem, process, SQLite, tmux or network effects. |
| Ports             | `go/internal/ports`    | Interfaces for storage, process execution and other application effects using domain types.                                                            |
| Effects           | `go/internal/adapters` | SQLite, files, processes, host evidence and input, acquisition, installer and managed skills.                                                          |
| Application       | `go/internal/cli`      | Typed invocation, grammar, preflight, completion and use-case composition.                                                                             |
| Executable        | `go/cmd/tmt`           | Entry point. The nativecompat flavor ships as `tmt`; the isolated flavor builds as `tmt-go` for development and tests.                                 |

[Orchestration](../../../../contracts/orchestration-v1.md) follows this split:
Core resolves policy, adapters own the calendar, SQLite and the tick clock, and
CLI/API expose the service. Digest receives delivery. Talk limits and sending
policy refuse or hold during request preparation; canonical jobs share acceptance.

## Shared packages and extension leaves

- `go/internal/output` owns typed command results and errors; `go/internal/clistyle`
  owns human presentation and help.
- `go/internal/home` owns root selection, `go/internal/invoke` owns subprocess
  discovery and invocation, and `go/internal/sys` owns low-level OS effects.
- Rust extension executables use their own `tmt-invoke` leaf for executable
  discovery, capture, stdio exchanges, child environment and browser launch.
  Extensions use public Core protocols.

- `tmt-tui-components` owns portable role-based cell grids and pure components; it depends on `tmt-cli-style` without default features and does no terminal I/O. `tmt-tui` adapts and re-exports those components.
- `tmt-tui-wasm` exposes the portable component renderer and its bounded, versioned cell-grid wire contract; the wasm leaf has no terminal or board dependencies.
- `tmt-tui` is an internal, unpublished, application-neutral presentation leaf for TMT
  terminal UIs, taking its tokens from `tmt-cli-style` roles. Core, adapters, CLI and extension behavior stay out of it. Ops is its one
  reviewed consumer, and a new consumer or dependency goes to tmt-lead. The
  [`tmt-tui` skill](../../tmt-tui/SKILL.md) owns the leaf itself.
- `tmt-invoke` owns executable discovery, bounded capture and ordered newline exchanges
  over one owned child, child-only environment overlays and browser launch. Callers own
  protocols, admission and presentation; it has no TMT dependencies.
