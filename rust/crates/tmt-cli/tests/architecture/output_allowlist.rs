//! The output guard's two lists. Both only shrink, and the guard fails on a
//! stale entry in either.

use super::output::Exact;

/// Functions whose output is an exact byte stream or a terminal protocol,
/// not styled text. Only the named function is exempt.
pub const EXACT_BODIES: &[Exact] = &[
    Exact {
        package: "tmt-cli",
        file: "attach_command.rs",
        function: "restore",
        reason: "attachment terminal-protocol cleanup after unchanged live provider output",
    },
    Exact {
        package: "tmt-cli",
        file: "api_command.rs",
        function: "execute",
        reason: "the versioned `tmt api` JSON response body",
    },
    Exact {
        package: "tmt-cli",
        file: "guidance_command.rs",
        function: "execute",
        reason: "`tmt learn` prints guidance and skill text byte for byte",
    },
    Exact {
        package: "tmt-cli",
        file: "main.rs",
        function: "write_exact",
        reason: "the version, completion candidates and completion scripts are read by shells and scripts",
    },
    Exact {
        package: "tmt-cli",
        file: "request_observer_command.rs",
        function: "announce_pid",
        reason: "the detached observer log's `observer_pid=<pid>` line, which diagnostics and tests read",
    },
    Exact {
        package: "tmt-cli",
        file: "provider_hook_command.rs",
        function: "execute",
        reason: "provider hook protocol: context on stdout, one fixed line on stderr",
    },
];

/// Files still migrating to the shared output owner.
pub const MIGRATING: &[(&str, &str)] = &[];
