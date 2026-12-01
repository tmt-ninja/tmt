//! Interactive terminal composition. The host admits a connection, adapters
//! relay bytes, and this invocation owns restoration before publishing a result.

use crate::{
    invocation::OutputMode,
    output::{Failure, after_cleanup, shell_word},
    target,
};
use crossterm::{
    cursor::Show,
    execute,
    style::{Attribute, ResetColor, SetAttribute},
    terminal::{EnterAlternateScreen, LeaveAlternateScreen, disable_raw_mode, enable_raw_mode},
};
use std::io::{self, Write};
use tmt_adapters::{
    config::ConfigPaths,
    host::Host,
    pty::{
        self, AttachEnd, AttachSignals, Connection,
        protocol::{Eviction, Exit, MAX_DIMENSION, Size},
    },
    storage::Storage,
};
use tmt_core::binding::{BindingEntry, PaneIdentity};

pub(crate) struct Prepared {
    connection: Connection,
    name: String,
}

pub(crate) fn ensure_interactive(mode: OutputMode) -> Result<(), Failure> {
    if mode.json {
        return Err(Failure::new(
            "JSON_UNSUPPORTED",
            "Attachment is interactive and does not support --json. No pane input occurred.",
            1,
        ));
    }
    if tmt_cli_style::Interaction::detect(false).view() != tmt_cli_style::Mode::Interactive {
        return Err(Failure::new(
            "INTERACTION_REQUIRED",
            "Attachment needs interactive terminal input and output. Run tmt attach <name> in a terminal. No pane input occurred.",
            1,
        ));
    }
    Ok(())
}

pub(crate) fn prepare_observed(observed: PaneIdentity) -> Result<Prepared, Failure> {
    let host = Host::for_server(&observed.server);
    if !host.has_terminal_stream() {
        return Err(Failure::new(
            "HOST_UNSUPPORTED",
            "This host does not provide a built-in terminal stream. Use tmt focus <name> in its host. No pane input occurred.",
            1,
        ));
    }
    let identity = observed.identity.ok_or_else(|| {
        Failure::new(
            "NAME_NOT_FOUND",
            "Attach to a bound identity name or UUID. No pane input occurred.",
            3,
        )
    })?;
    let name = identity.name.clone();
    let connection = host
        .terminal_connection(&BindingEntry {
            identity,
            binding: observed.binding,
        })
        .map_err(|error| {
            Failure::new(
                "RECONCILIATION_FAILED",
                "Could not verify the member for attachment. No pane input occurred.",
                1,
            )
            .caused_by(error)
        })?;
    Ok(Prepared { connection, name })
}

fn prepare(target: &str) -> Result<Prepared, Failure> {
    prepare_target(target, None)
}

/// A launch receipt pins the binding, not its mutable display name.
pub(crate) fn prepare_launched(identity: &str, binding: &str) -> Result<Prepared, Failure> {
    prepare_target(identity, Some(binding))
}

fn prepare_target(target: &str, expected_binding: Option<&str>) -> Result<Prepared, Failure> {
    let paths = ConfigPaths::discover().map_err(Failure::from)?;
    let mut storage = Storage::open(&paths.database).map_err(|error| {
        Failure::storage_access(
            error,
            &paths.global_dir,
            if expected_binding.is_some() {
                "The member started. No pane input occurred; inspect it before attaching again, and do not repeat the launch."
            } else {
                "No pane input occurred; retrying the identical command is safe."
            },
            "IDENTITY_ERROR",
            "Could not open identity storage.",
        )
    })?;
    let result = target::resolve_identity_target(&mut storage, target).and_then(|observed| {
        if let Some(expected) = expected_binding
            && observed.binding.as_ref().is_none_or(|binding| binding.id != expected)
        {
            return Err(Failure::new(
                "IDENTITY_CHANGED",
                "The launched member changed bindings before attachment. No pane input occurred; inspect it before attaching again.",
                5,
            ));
        }
        prepare_observed(observed)
    });
    after_cleanup(result, || storage.close())
}

/// Clamping happens in the client; oversized Resize frames remain malformed.
fn window(cols: u16, rows: u16) -> Size {
    Size {
        cols: cols.clamp(1, MAX_DIMENSION),
        rows: rows.clamp(1, MAX_DIMENSION),
    }
}

fn report_clamp(size: Size, raw: bool) -> io::Result<()> {
    let mut stderr = tmt_cli_style::stream::stderr();
    let terminal = stderr.terminal();
    // Raw mode disables newline translation. Keep this TMT notice on its own
    // line without parsing or modifying any program Output bytes.
    if raw {
        stderr.write_all(b"\r\n")?;
    }
    tmt_cli_style::message::warning(
        &mut stderr,
        terminal,
        &format!(
            "Attachment uses {} columns and {} rows (terminal size clamped)",
            size.cols, size.rows
        ),
        None,
    )?;
    if raw {
        stderr.write_all(b"\r")?;
    }
    stderr.flush()
}

struct Terminal<W: Write> {
    output: W,
    raw: bool,
    alternate: bool,
}

impl<W: Write> Terminal<W> {
    fn enter(output: W) -> io::Result<Self> {
        let mut terminal = Self {
            output,
            raw: false,
            alternate: false,
        };
        enable_raw_mode()?;
        terminal.raw = true;
        // Even a partial write must attempt to leave the alternate screen.
        terminal.alternate = true;
        if let Err(error) = execute!(terminal.output, EnterAlternateScreen) {
            return match terminal.restore() {
                Ok(()) => Err(error),
                Err(restore) => Err(io::Error::other(format!(
                    "terminal acquisition failed ({error}); restoration also failed ({restore})"
                ))),
            };
        }
        Ok(terminal)
    }

    /// The one restore path for every end: detach, exit, eviction, signal and unwinding.
    fn restore(&mut self) -> io::Result<()> {
        /// Input modes the member's snapshot or live output may turn on (terminal-stream-v1
        /// Snapshot), each turned off without enabling crossterm event polling: bracketed paste,
        /// focus events, the mouse protocols and encodings, application cursor keys and the
        /// application keypad.
        const MODE_RESETS: &[u8] = b"\x1b[?2004l\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1l\x1b>";
        let screen = if self.alternate {
            self.alternate = false;
            let modes = self.output.write_all(MODE_RESETS);
            let screen = execute!(
                self.output,
                ResetColor,
                SetAttribute(Attribute::Reset),
                Show,
                LeaveAlternateScreen
            );
            modes.and(screen)
        } else {
            Ok(())
        };
        // A broken output stream must never prevent restoring the terminal's
        // exact saved input modes.
        let raw = if self.raw {
            self.raw = false;
            disable_raw_mode()
        } else {
            Ok(())
        };
        screen.and(raw)
    }
}

impl<W: Write> Drop for Terminal<W> {
    fn drop(&mut self) {
        // Explicit completion reports errors; unwinding still restores what it can.
        let _ = self.restore();
    }
}

pub fn execute(target: String, detach_others: bool, mode: OutputMode) -> io::Result<u8> {
    let prepared = match ensure_interactive(mode).and_then(|()| prepare(&target)) {
        Ok(prepared) => prepared,
        Err(error) => return error.publish(mode),
    };
    execute_prepared(prepared, detach_others, mode)
}

pub(crate) fn execute_prepared(
    mut prepared: Prepared,
    detach_others: bool,
    mode: OutputMode,
) -> io::Result<u8> {
    if let Err(error) = ensure_interactive(mode) {
        return error.publish(mode);
    }
    let mut signals = match AttachSignals::install() {
        Ok(signals) => signals,
        Err(error) => {
            return Failure::new(
                "ATTACH_FAILED",
                "Could not install attachment signal handling. No pane input occurred.",
                1,
            )
            .caused_by(error)
            .publish(mode);
        }
    };
    let initial = match crossterm::terminal::size() {
        Ok(size) => size,
        Err(error) => {
            return Failure::new(
                "ATTACH_FAILED",
                "Could not read the terminal size. No pane input occurred.",
                1,
            )
            .caused_by(error)
            .publish(mode);
        }
    };
    let effective = window(initial.0, initial.1);
    if effective.cols != initial.0 || effective.rows != initial.1 {
        report_clamp(effective, false)?;
    }
    let mut terminal = match Terminal::enter(tmt_cli_style::stream::stdout(false)) {
        Ok(terminal) => terminal,
        Err(error) => {
            return Failure::new(
                "ATTACH_FAILED",
                "Could not acquire the terminal. No pane input occurred.",
                1,
            )
            .caused_by(error)
            .publish(mode);
        }
    };
    let mut last_dimensions = initial;
    let result = pty::attach(
        &mut prepared.connection,
        &io::stdin(),
        &mut terminal.output,
        &mut signals,
        detach_others,
        || {
            let dimensions = crossterm::terminal::size()?;
            let effective = window(dimensions.0, dimensions.1);
            if dimensions != last_dimensions
                && (effective.cols != dimensions.0 || effective.rows != dimensions.1)
            {
                report_clamp(effective, true)?;
            }
            last_dimensions = dimensions;
            Ok(effective)
        },
    );
    if let Err(error) = terminal.restore() {
        return Failure::new("TERMINAL_RESTORE_FAILED", "Attachment ended, but terminal restoration failed. The member was not stopped; restore this terminal with: stty sane", 1).caused_by(error).publish(mode);
    }
    // Drop the subscriber before any human output or storage work can keep the
    // program waiting on an unread output queue.
    drop(prepared.connection);
    let end = match result {
        Ok(end) => end,
        Err(error) => return Failure::new("ATTACH_FAILED", format!("Attachment lost its terminal connection. This does not prove the agent ended; inspect it before retrying: tmt attach -- {}", shell_word(&prepared.name)), 1).caused_by(error).publish(mode),
    };
    let out = &mut terminal.output;
    let style = out.terminal();
    let (message, code) = match end {
        AttachEnd::Detached => (format!("Detached from {}; the member keeps running", prepared.name), 0),
        AttachEnd::Exited(exit) => {
            let code = match exit { Exit::Code(code) => code.clamp(0, 255) as u8, Exit::Signal(signal) => (128 + signal).clamp(0, 255) as u8 };
            (format!("{} ended ({exit:?}); resume with: tmt resume -- {}", prepared.name, shell_word(&prepared.name)), code)
        }
        AttachEnd::Evicted(Eviction::TakenOver) => ("Another viewer took sole use; this attachment ended and the member keeps running".into(), 0),
        AttachEnd::Evicted(Eviction::TooSlow) => ("This attachment stopped reading output and was disconnected; the member was not stopped".into(), 1),
        AttachEnd::Signal(signal) => (format!("Attachment interrupted by signal {signal}; the member was not stopped"), (128 + signal).clamp(0, 255) as u8),
    };
    if code == 0 {
        tmt_cli_style::message::success(out, style, &message)?;
    } else {
        tmt_cli_style::message::warning(out, style, &message, None)?;
    }
    Ok(code)
}

#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "Attachment needs interactive terminal input and output. Run tmt attach <name> in a terminal. No pane input occurred.",
        &[" in a terminal."],
        &[("<name>", "worker")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "This host does not provide a built-in terminal stream. Use tmt focus <name> in its host. No pane input occurred.",
        &[" in its host."],
        &[("<name>", "worker")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Attachment lost its terminal connection. This does not prove the agent ended; inspect it before retrying: tmt attach -- {}",
        &[""],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "{} ended ({exit:?}); resume with: tmt resume -- {}",
        &[""],
        &[],
    ),
];

#[cfg(test)]
mod tests {
    use super::*;
    use std::num::NonZeroU16;
    #[test]
    fn restoration_turns_off_every_input_mode_a_member_can_turn_on() {
        let mut terminal = Terminal {
            output: Vec::new(),
            raw: false,
            alternate: true,
        };
        terminal.restore().unwrap();
        let mut outer = vt100::Parser::new(
            NonZeroU16::new(24).unwrap(),
            NonZeroU16::new(80).unwrap(),
            0,
        );
        // The CLI's own screen, then everything a member's snapshot can enable.
        outer.process(b"\x1b[?1049h\x1b[?1h\x1b=\x1b[?2004h\x1b[?1003h\x1b[?1006h\x1b[?25l");
        let before = outer.screen().clone();
        assert!(before.application_cursor() && before.application_keypad());
        outer.process(&terminal.output);
        let after = outer.screen();
        assert!(!after.application_cursor(), "application cursor keys off");
        assert!(!after.application_keypad(), "numeric keypad");
        assert!(!after.bracketed_paste());
        assert_eq!(after.mouse_protocol_mode(), vt100::MouseProtocolMode::None);
        assert_eq!(
            after.mouse_protocol_encoding(),
            vt100::MouseProtocolEncoding::Default
        );
        assert!(!after.hide_cursor());
        assert!(!after.alternate_screen(), "back on the user's own screen");
        // A second restore, as unwinding does after an explicit one, writes nothing.
        let written = terminal.output.len();
        terminal.restore().unwrap();
        assert_eq!(terminal.output.len(), written);
    }

    #[test]
    fn terminal_dimensions_are_clamped_before_encoding() {
        assert_eq!(window(1000, 1000), Size::new(1000, 1000).unwrap());
        assert_eq!(window(1001, u16::MAX), Size::new(1000, 1000).unwrap());
        assert_eq!(window(0, 0), Size::new(1, 1).unwrap());
    }
}
