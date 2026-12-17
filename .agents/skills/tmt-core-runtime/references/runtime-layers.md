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
- `go/internal/edsig` is the one strict Ed25519 verifier. It requires canonical,
  non-small-order key and R encodings. Remote pairing and release-index
  authentication use it.
- Rust extension executables use their own `tmt-invoke` leaf for executable
  discovery, capture, stdio exchanges, child environment and browser launch.
  Extensions use public Core protocols.
- `go/internal/tuicomponents` measures and renders role-based cell grids without terminal I/O.
  `go/internal/tui` paints those grids and owns terminal layout and interaction.
  Applications own acquisition and effects. See the [TUI skill](../../tmt-tui/SKILL.md)
  for the component boundary and Colab parity checks.
- `tmt-invoke` owns executable discovery, bounded capture and ordered newline exchanges
  over one owned child, child-only environment overlays and browser launch. Callers own
  protocols, admission and presentation; it has no TMT dependencies.
