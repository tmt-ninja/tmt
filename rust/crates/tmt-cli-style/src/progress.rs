//! Observed step progress. Callers own clocks, effects and terminal eligibility.

use crate::{Terminal, Token, grid, mark::Mark, table::escape};
use std::{
    io::{self, Write},
    time::Duration,
};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Step {
    Download,
    Verify,
    Activate,
}

impl Step {
    fn index(self) -> usize {
        match self {
            Self::Download => 0,
            Self::Verify => 1,
            Self::Activate => 2,
        }
    }
    fn label(self) -> &'static str {
        match self {
            Self::Download => "Download",
            Self::Verify => "Verify",
            Self::Activate => "Activate",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum State {
    Waiting,
    Running,
    Done,
    Failed,
    Warning,
}

#[derive(Debug, Clone, Copy)]
pub struct Transfer {
    pub received_bytes: u64,
    pub total_bytes: Option<u64>,
    /// Observed by the caller, never sampled by the renderer.
    pub elapsed: Duration,
}

pub struct StepProgress<'a> {
    pub step: Step,
    pub state: State,
    pub transfer: Option<Transfer>,
    pub detail: &'a str,
}

struct Row {
    state: State,
    transfer: Option<Transfer>,
    detail: String,
}

/// The running mark's frames, stepped like the Ops board's loading spinner.
pub const SPINNER: [&str; 10] = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"];
/// How long each spinner frame shows.
pub const SPINNER_TICK: Duration = Duration::from_millis(80);

/// One product's four rows. It knows nothing about the screen: [`Live`] owns
/// where the rows go and how a later frame replaces them.
pub struct Progress {
    title: String,
    rows: [Row; 3],
}

impl Progress {
    pub fn new(title: &str) -> Self {
        Self {
            title: escape(title),
            rows: std::array::from_fn(|_| Row {
                state: State::Waiting,
                transfer: None,
                detail: String::new(),
            }),
        }
    }

    /// Whether a step is still running, so a spinner has something to turn for.
    pub fn running(&self) -> bool {
        self.rows.iter().any(|row| row.state == State::Running)
    }

    /// Whether this block is in its final form: it failed, or activation ended.
    pub fn finished(&self) -> bool {
        self.rows.iter().any(|row| row.state == State::Failed)
            || matches!(
                self.rows[Step::Activate.index()].state,
                State::Done | State::Warning
            )
    }

    pub fn title(&mut self, title: &str) {
        self.title = escape(title);
    }

    pub fn update(&mut self, update: StepProgress<'_>) {
        self.rows[update.step.index()] = Row {
            state: update.state,
            transfer: update.transfer,
            detail: escape(update.detail),
        };
    }

    /// Writes the four rows once, with no cursor movement: a still capture.
    pub fn write(&self, out: &mut impl Write, terminal: Terminal) -> io::Result<()> {
        let mut rows = Vec::new();
        self.render(&mut rows, terminal, None, false)?;
        out.write_all(&rows)?;
        out.flush()
    }

    fn render(
        &self,
        out: &mut Vec<u8>,
        terminal: Terminal,
        frame: Option<usize>,
        live: bool,
    ) -> io::Result<()> {
        line(out, terminal, live, &self.title, Token::Title)?;
        for step in [Step::Download, Step::Verify, Step::Activate] {
            let row = &self.rows[step.index()];
            let (mark, token) = match row.state {
                State::Waiting => ("·", Token::Dim),
                State::Running => (frame.map_or("⠹", |f| SPINNER[f]), Token::Accent),
                State::Done => (Mark::Done.symbol(), Mark::Done.token()),
                State::Failed => (Mark::Failed.symbol(), Mark::Failed.token()),
                State::Warning => (Mark::Warning.symbol(), Mark::Warning.token()),
            };
            let detail = if let Some(transfer) = row.transfer {
                let received = bytes(transfer.received_bytes);
                let size = match transfer.total_bytes {
                    Some(total) if total > 0 => {
                        let filled = ((u128::from(transfer.received_bytes.min(total)) * 24)
                            / u128::from(total)) as usize;
                        format!(
                            "{}{}  {received} of {}",
                            "━".repeat(filled),
                            "─".repeat(24 - filled),
                            bytes(total)
                        )
                    }
                    _ => format!("{received} downloaded"),
                };
                let rate = if row.state == State::Running && !transfer.elapsed.is_zero() {
                    format!(
                        " · {}/s",
                        bytes(
                            (transfer.received_bytes as f64 / transfer.elapsed.as_secs_f64())
                                as u64
                        )
                    )
                } else {
                    String::new()
                };
                format!("{size}{rate}")
            } else {
                row.detail.clone()
            };
            let text = format!("{mark} {:12} {detail}", step.label());
            line(out, terminal, live, &text, token)?;
        }
        Ok(())
    }
}

fn line(
    out: &mut Vec<u8>,
    terminal: Terminal,
    live: bool,
    text: &str,
    token: Token,
) -> io::Result<()> {
    if live {
        write!(out, "\r\x1b[2K")?;
    }
    let text = match terminal.width {
        Some(width) => grid::fit(
            text,
            usize::from(width).saturating_sub(2),
            grid::Align::Left,
            grid::Truncate::End,
        ),
        None => text.to_owned(),
    };
    let text = text.trim_end();
    write!(out, "  ")?;
    if token == Token::Title {
        write!(out, "{}", terminal.paint(token, text))?;
    } else if let Some((mark, rest)) = text.split_once(' ') {
        write!(out, "{} ", terminal.paint(token, mark))?;
        if let Some((label, detail)) = rest.split_once("  ") {
            write!(out, "{label}  ")?;
            // Only marks and completed transfer cells carry status color;
            // labels stay neutral and supporting details stay muted.
            let mut remaining = detail;
            while let Some(ch) = remaining
                .chars()
                .next()
                .filter(|ch| ch.is_whitespace() || matches!(ch, '━' | '─'))
            {
                let role = if ch == '━' {
                    Token::Accent
                } else {
                    Token::Dim
                };
                write!(out, "{}", terminal.paint(role, &ch.to_string()))?;
                remaining = &remaining[ch.len_utf8()..];
            }
            write!(out, "{}", terminal.paint(Token::Dim, remaining))?;
        } else {
            write!(out, "{rest}")?;
        }
    } else {
        write!(out, "{}", terminal.paint(token, text))?;
    }
    writeln!(out)
}

/// The rows of a live frame are one line each.
const BLOCK_LINES: usize = 4;
/// Synchronized output: a terminal that supports it shows each frame at once;
/// others ignore it.
const SYNC_START: &[u8] = b"\x1b[?2026h";
const SYNC_END: &[u8] = b"\x1b[?2026l";
/// Autowrap is off only while the rows draw, so later text wraps as usual.
const WRAP_OFF: &[u8] = b"\x1b[?7l";
const WRAP_ON: &[u8] = b"\x1b[?7h";

/// The one owner of a screen's progress blocks, drawn in the order they were added.
///
/// A live frame moves up exactly the lines this screen last drew and replaces
/// every block still in progress. Autowrap is off inside a frame, so a row the
/// terminal draws wider than measured (East Asian ambiguous-width glyphs, for
/// example) is clipped at the margin instead of wrapping onto another block's row.
/// A frame that would look the same is not written. Once the leading blocks are
/// final they leave the live region: they stay printed as they are and are never
/// redrawn.
///
/// Without `live` (pipes, dumb terminals, captures) each block is written whole,
/// with no escapes, whenever it changed.
pub struct Live {
    blocks: Vec<Progress>,
    live: bool,
    /// Blocks before this index are printed in their final form.
    settled: usize,
    /// Each live block's bytes as last written.
    written: Vec<Vec<u8>>,
    /// The caller's spinner frame; without one the running mark stays still.
    frame: Option<usize>,
}

impl Live {
    /// `live` permits replacing this screen's own lines. Pass false for pipes,
    /// dumb terminals and static captures, regardless of color.
    pub fn new(live: bool) -> Self {
        Self {
            blocks: Vec::new(),
            live,
            settled: 0,
            written: Vec::new(),
            frame: None,
        }
    }

    /// Adds a block below the others and returns its index.
    pub fn add(&mut self, title: &str) -> usize {
        self.blocks.push(Progress::new(title));
        self.blocks.len() - 1
    }

    pub fn block(&mut self, index: usize) -> &mut Progress {
        &mut self.blocks[index]
    }

    /// Selects the running mark's spinner frame. The caller owns the clock and decides
    /// whether this output may animate at all.
    pub fn frame(&mut self, frame: usize) {
        self.frame = Some(frame % SPINNER.len());
    }

    /// Whether any block that has not finished still runs a step.
    pub fn running(&self) -> bool {
        self.blocks
            .iter()
            .any(|block| block.running() && !block.finished())
    }

    /// Writes one block once as the next frame would show it, with no escapes:
    /// a still capture.
    pub fn capture(
        &self,
        index: usize,
        out: &mut impl Write,
        terminal: Terminal,
    ) -> io::Result<()> {
        let mut rows = Vec::new();
        self.blocks[index].render(&mut rows, terminal, self.frame, false)?;
        out.write_all(&rows)?;
        out.flush()
    }

    /// The lines the live region now holds on screen.
    fn drawn(&self) -> usize {
        self.written.len() * BLOCK_LINES
    }

    pub fn write(&mut self, out: &mut impl Write, terminal: Terminal) -> io::Result<()> {
        self.repaint(out, terminal, None)
    }

    /// Prints a line above the live region and redraws the region under it in the
    /// same frame, so output during progress never lands on a block's rows. The
    /// line keeps autowrap: a long one wraps and the region moves down with it.
    pub fn note(&mut self, out: &mut impl Write, terminal: Terminal, text: &str) -> io::Result<()> {
        self.repaint(out, terminal, Some(&escape(text)))
    }

    fn repaint(
        &mut self,
        out: &mut impl Write,
        terminal: Terminal,
        note: Option<&str>,
    ) -> io::Result<()> {
        let mut frames = Vec::with_capacity(self.blocks.len() - self.settled);
        for block in &self.blocks[self.settled..] {
            let mut rows = Vec::new();
            block.render(&mut rows, terminal, self.frame, self.live)?;
            frames.push(rows);
        }
        if self.live {
            if note.is_some() || frames != self.written {
                let mut bytes = SYNC_START.to_vec();
                if self.drawn() > 0 {
                    write!(bytes, "\x1b[{}A", self.drawn())?;
                }
                if let Some(note) = note {
                    // Clear the old region first: a wrapped note leaves no stale cells.
                    write!(bytes, "\r\x1b[J{note}\n")?;
                }
                bytes.extend_from_slice(WRAP_OFF);
                bytes.extend(frames.concat());
                bytes.extend_from_slice(WRAP_ON);
                bytes.extend_from_slice(SYNC_END);
                out.write_all(&bytes)?;
                self.written = frames;
            }
        } else {
            if let Some(note) = note {
                writeln!(out, "{note}")?;
            }
            for (index, rows) in frames.iter().enumerate() {
                if self.written.get(index) != Some(rows) {
                    out.write_all(rows)?;
                }
            }
            self.written = frames;
        }
        while self
            .blocks
            .get(self.settled)
            .is_some_and(Progress::finished)
        {
            self.settled += 1;
            self.written.remove(0);
        }
        out.flush()
    }
}

/// Hides the terminal cursor while a live animated progress block draws.
/// Callers must only emit this on a live colored TTY and always pair it with [`show_cursor`].
pub fn hide_cursor(out: &mut impl Write) -> io::Result<()> {
    out.write_all(b"\x1b[?25l")?;
    out.flush()
}

/// Restores the terminal cursor after a live animated progress block finishes or stops.
pub fn show_cursor(out: &mut impl Write) -> io::Result<()> {
    out.write_all(b"\x1b[?25h")?;
    out.flush()
}

pub fn bytes(bytes: u64) -> String {
    if bytes >= 1_000_000 {
        format!("{:.1} MB", bytes as f64 / 1_000_000.0)
    } else if bytes >= 1_000 {
        format!("{:.1} kB", bytes as f64 / 1_000.0)
    } else {
        format!("{bytes} B")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn complete_progress_matches_the_three_step_screen() {
        let mut progress = Progress::new("Installing example 0.1.0-alpha.2");
        progress.update(StepProgress {
            step: Step::Download,
            state: State::Done,
            transfer: Some(Transfer {
                received_bytes: 6_400_000,
                total_bytes: Some(6_400_000),
                elapsed: Duration::from_secs(2),
            }),
            detail: "",
        });
        progress.update(StepProgress {
            step: Step::Verify,
            state: State::Done,
            transfer: None,
            detail: "checksum matches the release record; archive checked",
        });
        progress.update(StepProgress {
            step: Step::Activate,
            state: State::Running,
            transfer: None,
            detail: "settling bundled agent skills",
        });
        let mut output = Vec::new();
        progress
            .write(
                &mut output,
                Terminal {
                    width: Some(96),
                    ..Terminal::PLAIN
                },
            )
            .unwrap();
        insta::assert_snapshot!(String::from_utf8(output).unwrap());
    }

    #[test]
    fn real_counts_unknown_totals_and_plain_output_remain_truthful() {
        let mut progress = Progress::new("Installing example");
        progress.update(StepProgress {
            step: Step::Download,
            state: State::Running,
            transfer: Some(Transfer {
                received_bytes: 4_000_000,
                total_bytes: Some(6_400_000),
                elapsed: Duration::from_secs(2),
            }),
            detail: "",
        });
        let mut output = Vec::new();
        progress.write(&mut output, Terminal::PLAIN).unwrap();
        let text = String::from_utf8(output).unwrap();
        assert!(text.contains("4.0 MB of 6.4 MB · 2.0 MB/s"));
        assert!(!text.contains('\x1b'));
        progress.update(StepProgress {
            step: Step::Download,
            state: State::Running,
            transfer: Some(Transfer {
                received_bytes: 42,
                total_bytes: None,
                elapsed: Duration::ZERO,
            }),
            detail: "",
        });
        let mut output = Vec::new();
        progress.write(&mut output, Terminal::PLAIN).unwrap();
        assert!(
            String::from_utf8(output)
                .unwrap()
                .contains("42 B downloaded")
        );
    }
    #[test]
    fn narrow_rows_fit_and_untrusted_details_cannot_control_the_terminal() {
        let mut progress = Progress::new("Installing\x1b[2J");
        progress.update(StepProgress {
            step: Step::Activate,
            state: State::Warning,
            transfer: None,
            detail: "skills warning\nretry",
        });
        let mut output = Vec::new();
        progress
            .write(
                &mut output,
                Terminal {
                    width: Some(26),
                    ..Terminal::PLAIN
                },
            )
            .unwrap();
        let text = String::from_utf8(output).unwrap();
        assert!(!text.contains('\x1b'));
        assert_eq!(text.lines().count(), 4);
        assert!(
            text.lines()
                .all(|line| unicode_width::UnicodeWidthStr::width(line) <= 26)
        );
    }
    fn running(live: &mut Live, index: usize) {
        live.block(index).update(StepProgress {
            step: Step::Verify,
            state: State::Running,
            transfer: None,
            detail: "checking",
        });
    }

    fn settle(live: &mut Live, index: usize) {
        live.block(index).update(StepProgress {
            step: Step::Activate,
            state: State::Done,
            transfer: None,
            detail: "ready",
        });
    }

    fn count(haystack: &[u8], needle: &[u8]) -> usize {
        haystack
            .windows(needle.len())
            .filter(|w| *w == needle)
            .count()
    }

    #[test]
    fn live_repaint_moves_up_exactly_the_lines_it_drew_even_without_color() {
        let mut live = Live::new(true);
        let first = live.add("Upgrading ops");
        running(&mut live, first);
        let mut output = Vec::new();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        // The first frame moves nowhere.
        assert!(
            output.starts_with(b"\x1b[?2026h\x1b[?7l\r\x1b[2K"),
            "{output:?}"
        );
        let second = live.add("Upgrading digest");
        running(&mut live, second);
        live.frame(1);
        let mark = output.len();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        // One frame for both blocks: up over the four lines drawn, then eight rows.
        let frame = &output[mark..];
        assert!(
            frame.starts_with(b"\x1b[?2026h\x1b[4A\x1b[?7l"),
            "{frame:?}"
        );
        assert!(frame.ends_with(b"\x1b[?7h\x1b[?2026l"));
        assert_eq!(count(frame, b"\r\x1b[2K"), 8);
        settle(&mut live, first);
        let mark = output.len();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        assert!(output[mark..].starts_with(b"\x1b[?2026h\x1b[8A"));
        // The settled block left the region: only the second one is replaced now.
        live.frame(2);
        let mark = output.len();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        assert!(output[mark..].starts_with(b"\x1b[?2026h\x1b[4A"));
        assert_eq!(count(&output[mark..], b"\r\x1b[2K"), 4);
        assert!(!String::from_utf8_lossy(&output[mark..]).contains("ops"));
    }

    #[test]
    fn an_unchanged_frame_writes_nothing_and_plain_output_writes_each_change_once() {
        let mut live = Live::new(true);
        let index = live.add("Upgrading ops");
        running(&mut live, index);
        let mut output = Vec::new();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        let mark = output.len();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        assert_eq!(output.len(), mark, "the same frame is not written again");

        let mut plain = Live::new(false);
        let first = plain.add("Upgrading ops");
        let second = plain.add("Upgrading digest");
        running(&mut plain, first);
        let mut output = Vec::new();
        plain.write(&mut output, Terminal::PLAIN).unwrap();
        running(&mut plain, second);
        plain.write(&mut output, Terminal::PLAIN).unwrap();
        plain.write(&mut output, Terminal::PLAIN).unwrap();
        let text = String::from_utf8(output).unwrap();
        assert!(!text.contains('\x1b'));
        assert_eq!(text.matches("Upgrading ops").count(), 1);
        assert_eq!(text.matches("Upgrading digest").count(), 2);
    }

    #[test]
    fn a_note_prints_above_the_region_and_redraws_it_in_one_frame() {
        let mut live = Live::new(true);
        let first = live.add("Upgrading ops");
        let second = live.add("Upgrading digest");
        running(&mut live, first);
        running(&mut live, second);
        let mut output = Vec::new();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        let mark = output.len();
        live.note(&mut output, Terminal::PLAIN, "warning: \x1b[2Jskills")
            .unwrap();
        let frame = &output[mark..];
        assert!(
            frame.starts_with(b"\x1b[?2026h\x1b[8A\r\x1b[Jwarning: "),
            "{frame:?}"
        );
        assert!(
            !frame.windows(4).any(|w| w == b"\x1b[2J"),
            "the note is escaped"
        );
        assert_eq!(count(frame, b"\x1b[?2026"), 2, "one synchronized frame");
        assert_eq!(count(frame, b"\r\x1b[2K"), 8);
        // The next repaint moves up over the region only, never over the note.
        live.frame(3);
        let mark = output.len();
        live.write(&mut output, Terminal::PLAIN).unwrap();
        assert!(output[mark..].starts_with(b"\x1b[?2026h\x1b[8A"));

        let mut plain = Live::new(false);
        plain.add("Upgrading ops");
        let mut output = Vec::new();
        plain.note(&mut output, Terminal::PLAIN, "warning").unwrap();
        assert!(String::from_utf8(output).unwrap().starts_with("warning\n"));
    }

    #[test]
    fn cursor_helpers_emit_exact_hide_and_show_sequences() {
        let mut hidden = Vec::new();
        hide_cursor(&mut hidden).unwrap();
        assert_eq!(hidden, b"\x1b[?25l");
        let mut shown = Vec::new();
        show_cursor(&mut shown).unwrap();
        assert_eq!(shown, b"\x1b[?25h");
    }
}
