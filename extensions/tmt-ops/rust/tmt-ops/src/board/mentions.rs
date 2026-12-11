//! Plain-text reference completion over acquired board data. No lookup performs
//! IO and choosing a candidate never changes the composer's recipient.
use super::app::{App, Compose, Effect, MESSAGE_LIMIT};
use ratatui::{
    Frame,
    crossterm::event::{KeyCode, KeyEvent, MouseButton, MouseEvent, MouseEventKind},
    layout::Rect,
    text::{Line, Span},
};
use std::cell::RefCell;
use tmt_cli_style::Role;
use tmt_tui::components::{Candidate, Completion, Editor, strip};

/// Chosen mentions use this prefix: `@name` reads as a file reference to Claude Code.
pub(super) const TRIGGER: &str = "tmt/";
pub(super) const PRIMARY_TRIGGER: &str = "@";
pub(super) const TRIGGER_HINT: &str = "@ / tmt/";
/// A chosen mention is an expanded fold over its `tmt/<name>` text whose label holds the
/// agent's identity, so a rename never retargets it; editing the text drops the fold.
const IDENTITY: &str = "tmt-mention:";
const WORK_ID: &str = "work:";
/// A member terminal candidate's id prefix; its fold is labelled with `member > name`.
const TERMINAL_ID: &str = "terminal:";
/// How a message names one member terminal (#7184): the id alone selects it.
pub(super) const TERMINAL_REFERENCE: &str = "tmt/terminal/";

/// The identity a chosen mention's fold stands for.
pub(super) fn mentioned(fold: &tmt_tui::components::Fold) -> Option<&str> {
    fold.label.strip_prefix(IDENTITY)
}

#[derive(Default)]
pub(super) struct State {
    pub completion: Completion,
    pub(super) hash: bool,
    pub(super) work: bool,
    todo: bool,
    hits: RefCell<Vec<(Rect, usize)>>,
}

impl State {
    pub(super) fn invalidate(&self) {
        self.hits.borrow_mut().clear();
    }
}

impl App {
    pub(super) fn reference_editor(&self) -> Option<&Editor> {
        if matches!(self.input.as_ref()?.compose, Compose::Status) {
            self.status_draft
                .as_ref()
                .filter(|draft| draft.editable_reason())
                .map(|draft| &draft.reason)
        } else {
            Some(&self.input.as_ref()?.text)
        }
    }
    pub(super) fn reference_editor_mut(&mut self) -> Option<&mut Editor> {
        if matches!(self.input.as_ref()?.compose, Compose::Status) {
            self.status_draft
                .as_mut()
                .filter(|draft| draft.editable_reason())
                .map(|draft| &mut draft.reason)
        } else {
            Some(&mut self.input.as_mut()?.text)
        }
    }
    fn accept_reference(&mut self) -> bool {
        let mut completion = std::mem::take(&mut self.mentions.completion);
        let status_reason = self
            .input
            .as_ref()
            .is_some_and(|input| matches!(input.compose, Compose::Status));
        let limit = if self.message_field() && !status_reason {
            MESSAGE_LIMIT
        } else {
            super::app::INPUT_LIMIT
        };
        let hash = self.mentions.hash;
        let accepted = completion.chosen().is_some_and(|(range, candidate)| {
            if let Some(number) = candidate.id.strip_prefix(WORK_ID) {
                let Some(reference) = self.work.references().and_then(|index| index.get(number))
                else {
                    return false;
                };
                let text = format!("{} ", reference.token());
                self.reference_editor_mut()
                    .is_some_and(|editor| editor.replace_range(range, &text, limit))
            } else if hash {
                let Some((key, item)) = self.checklist_item_reference(&candidate.id) else {
                    return false;
                };
                if self.checklist_reference_key().as_ref() != Some(&key) {
                    return false;
                }
                let current = &self
                    .notes
                    .preview(&key)
                    .expect("item came from this preview")
                    .current;
                let text = super::conversation_checklist::reference_text(current, item);
                self.reference_editor_mut()
                    .is_some_and(|editor| insert_checklist_reference(editor, range, text, limit))
            } else {
                self.reference_editor_mut()
                    .is_some_and(|editor| insert_mention(editor, range, &candidate, limit))
            }
        });
        if accepted {
            completion.close();
        }
        self.mentions.completion = completion;
        accepted
    }
    pub(super) fn message_field(&self) -> bool {
        self.input
            .as_ref()
            .is_some_and(|input| match input.compose {
                Compose::Talk { .. } | Compose::Annotate { .. } | Compose::AskLead { .. } => true,
                Compose::Status => self.reference_editor().is_some(),
                Compose::Cron => self
                    .cron_draft
                    .as_ref()
                    .is_some_and(|draft| draft.message_field()),
                _ => false,
            })
    }
    pub(super) fn update_mentions(&mut self) {
        self.update_skills();
        if !self.message_field() && !self.workspace_reference_field() {
            self.mentions = State::default();
            return;
        }
        let mut completion = std::mem::take(&mut self.mentions.completion);
        let mut hash = false;
        let mut work = false;
        let mut todo = false;
        if let Some(editor) = self.reference_editor() {
            // Completion owns token boundaries, folds and dismissal.
            let token = editor.as_str()[..editor.cursor()]
                .rsplit(char::is_whitespace)
                .next()
                .unwrap_or_default();
            let key = self.checklist_reference_key();
            let talk = self
                .input
                .as_ref()
                .is_some_and(|input| matches!(input.compose, Compose::Talk { .. }));
            if let Some(query) = token.strip_prefix('#')
                && !token.starts_with(super::member_links::LEGACY_TRIGGER)
                && (talk || key.is_some())
            {
                hash = true;
                work = talk;
                let (trigger, query) = query
                    .strip_prefix('#')
                    .map_or(("#", query), |query| ("##", query));
                todo = trigger == "##";
                let mut candidates = key
                    .as_ref()
                    .filter(|_| !talk && trigger == "#")
                    .and_then(|key| self.notes.preview(key))
                    .map_or_else(Vec::new, |preview| {
                        let current = &preview.current;
                        current
                            .items
                            .iter()
                            .filter(|view| !view.item.archived)
                            .map(|view| Candidate {
                                id: view.item.id.as_str().into(),
                                kind: "Checklist".into(),
                                label: super::notes::single_line(&view.item.content.title),
                                insertion: String::new(),
                            })
                            .collect()
                    });
                if talk && let Some(index) = self.work.references() {
                    // An exact number uses the completion engine's exact-label rank.
                    candidates.extend(
                        index
                            .iter()
                            .filter(|reference| reference.todo == (trigger == "##"))
                            .map(|reference| Candidate {
                                id: format!("{WORK_ID}{}", reference.number),
                                kind: if reference.todo {
                                    "To-do"
                                } else if reference.target.block.is_some() {
                                    "Section"
                                } else {
                                    "Page"
                                }
                                .into(),
                                label: if reference.number.starts_with("colab://") {
                                    reference.title.clone()
                                } else if reference.number.eq_ignore_ascii_case(query) {
                                    reference.number.clone()
                                } else {
                                    format!(
                                        "{} {} {}",
                                        reference.number,
                                        reference.title,
                                        reference.status.label()
                                    )
                                },
                                insertion: String::new(),
                            }),
                    );
                }
                completion.update(editor, &candidates, trigger);
            } else {
                let trigger = if token.starts_with(PRIMARY_TRIGGER) {
                    PRIMARY_TRIGGER
                } else {
                    TRIGGER
                };
                // Only message fields name terminals: a cron body or status reason never does.
                let terminals = self.terminal_candidates();
                if terminals.is_empty() {
                    completion.update(editor, &self.references.candidates, trigger);
                } else {
                    let mut candidates = self.references.candidates.clone();
                    candidates.extend(terminals);
                    completion.update(editor, &candidates, trigger);
                }
            }
        }
        self.mentions.hash = hash;
        self.mentions.work = work;
        self.mentions.todo = todo;
        self.mentions.completion = completion;
        self.mentions.hits.borrow_mut().clear();
    }
    /// `member > name` for a terminal the board lists and that has not ended: the member's
    /// display name, then the #7174 name or `Terminal N`.
    pub(super) fn terminal_label(&self, terminal: &str) -> Option<String> {
        let (identity, row) = self.terminals.find(terminal)?;
        if row.ended {
            return None;
        }
        let member = self.references.agents.get(identity)?;
        Some(format!(
            "{} > {}",
            super::notes::sanitize(&member.name),
            super::notes::sanitize(&row.title())
        ))
    }

    /// Copies live terminal labels into the held inventory, so a transcript names each
    /// `tmt/terminal/<id>`. A change replaces the inventory generation, which re-renders the
    /// transcripts that resolved against the old labels.
    pub(in crate::board) fn sync_terminal_links(&mut self) {
        let links: std::collections::BTreeMap<_, _> = self
            .terminals
            .all()
            .filter_map(|(identity, row)| {
                Some((
                    row.id.clone(),
                    super::inventory::TerminalLink {
                        identity: identity.to_owned(),
                        label: self.terminal_label(&row.id)?,
                    },
                ))
            })
            .collect();
        let ended: std::collections::BTreeSet<_> =
            self.terminals.ended().map(str::to_owned).collect();
        if links != self.references.terminals || ended != self.references.ended_terminals {
            self.references.terminals = links;
            self.references.ended_terminals = ended;
            self.references.generation = Default::default();
        }
    }

    /// One candidate per live member terminal, in Talk, Annotate and AskLead only.
    fn terminal_candidates(&self) -> Vec<Candidate> {
        let message = self.input.as_ref().is_some_and(|input| {
            matches!(
                input.compose,
                Compose::Talk { .. } | Compose::Annotate { .. } | Compose::AskLead { .. }
            )
        });
        if !message {
            return Vec::new();
        }
        self.terminals
            .all()
            .filter_map(|(_, row)| {
                Some(Candidate {
                    id: format!("{TERMINAL_ID}{}", row.id),
                    kind: "terminal".into(),
                    label: self.terminal_label(&row.id)?,
                    insertion: format!("{TERMINAL_REFERENCE}{}", row.id),
                })
            })
            .collect()
    }

    /// A mentioned agent's current name, from the held identity inventory.
    pub(super) fn mention_name(&self, identity: &str) -> Option<String> {
        self.references
            .agents
            .get(identity)
            .map(|agent| agent.mention().to_owned())
    }

    /// A picker row's squad (`· lead` for its lead) and STATE cell, from the snapshot.
    fn mention_detail(&self, candidate: &str) -> (String, Option<super::activity::Label>) {
        // A terminal's detail column is what runs in it; its state cell is painted apart.
        if let Some(terminal) = candidate.strip_prefix(TERMINAL_ID) {
            let running = self.terminals.find(terminal).and_then(|(_, row)| {
                if row.busy {
                    row.program.as_deref()
                } else {
                    row.shell.as_deref()
                }
            });
            return (
                running.map(super::notes::sanitize).unwrap_or_default(),
                None,
            );
        }
        let (Some(id), Some(snapshot)) =
            (candidate.strip_prefix("agent:"), self.workspace_snapshot())
        else {
            return (String::new(), None);
        };
        let squad = snapshot
            .roster
            .squads
            .iter()
            .find(|squad| squad.members.iter().any(|member| member == id));
        let label = snapshot.roster.members.get(id).map(|member| {
            let state = squad.and_then(|squad| squad.member_states.get(id));
            super::activity::Member {
                activity: member.activity,
                waiting: state.map_or(member.waiting, |state| state.waiting),
                idle_over: state.is_some_and(|state| state.idle_over),
                task: None,
            }
            .label(
                self.activity_stale(std::time::Instant::now()),
                crate::status::now_ms(),
            )
        });
        // The age ticks with the frame clock, like the Agents STATE cell.
        if let Some(label) = &label {
            self.admit_activity_clock(label.at);
        }
        let squad = squad.map_or_else(String::new, |squad| {
            let name = super::notes::single_line(&squad.name);
            if squad.lead.as_deref() == Some(id) {
                format!("{name} · lead")
            } else {
                name
            }
        });
        (squad, label)
    }

    pub(super) fn mention_key(&mut self, key: KeyEvent) -> Option<Effect> {
        if let Some(effect) = self.skill_key(key) {
            return Some(effect);
        }
        if !self.mentions.completion.open() {
            return None;
        }
        match key.code {
            KeyCode::Up => self.mentions.completion.move_by(-1),
            KeyCode::Down => self.mentions.completion.move_by(1),
            KeyCode::PageUp => self.mentions.completion.move_by(-6),
            KeyCode::PageDown => self.mentions.completion.move_by(6),
            KeyCode::Enter if self.mentions.work && self.mentions.completion.matches.is_empty() => {
                self.mentions.completion.close();
                return None;
            }
            KeyCode::Enter | KeyCode::Tab => {
                self.accept_reference();
            }
            KeyCode::Esc => {
                let mut completion = std::mem::take(&mut self.mentions.completion);
                if let Some(editor) = self.reference_editor() {
                    completion.dismiss(editor);
                }
                self.mentions.completion = completion;
            }
            _ => return None,
        }
        Some(Effect::None)
    }
    pub(super) fn mention_mouse(&mut self, event: MouseEvent) -> bool {
        if self.skill_mouse(event) {
            return true;
        }
        if !self.mentions.completion.open() {
            return false;
        }
        let hit = self
            .mentions
            .hits
            .borrow()
            .iter()
            .find(|(rect, _)| rect.contains((event.column, event.row).into()))
            .map(|(_, index)| *index);
        let Some(index) = hit else {
            return false;
        };
        match event.kind {
            MouseEventKind::Down(MouseButton::Left) => {
                self.mentions.completion.selected = index;
                self.accept_reference();
            }
            MouseEventKind::ScrollUp => self.mentions.completion.move_by(-1),
            MouseEventKind::ScrollDown => self.mentions.completion.move_by(1),
            _ => {}
        }
        true
    }
}

/// Insert the source and its identical collapsed caption as a single edit.
fn insert_checklist_reference(
    editor: &mut Editor,
    range: std::ops::Range<usize>,
    text: String,
    limit: usize,
) -> bool {
    let mut next = editor.clone();
    if !next.replace_range(range, "", limit)
        || !next.insert_folded(&text, text.clone(), limit)
        || !next.insert(" ", limit)
    {
        return false;
    }
    *editor = next;
    true
}

/// Replace the typed token with the candidate's `tmt/<name>` as a mention fold, then a
/// space, all or nothing.
fn insert_mention(
    editor: &mut Editor,
    range: std::ops::Range<usize>,
    candidate: &tmt_tui::components::Candidate,
    limit: usize,
) -> bool {
    if candidate.id.starts_with(TERMINAL_ID) {
        // A folded terminal reads as `member > name` in the draft; the message carries the
        // reference itself, which editing inside turns back into plain text.
        let mut next = editor.clone();
        if !next.replace_range(range, "", limit)
            || !next.insert_folded(&candidate.insertion, candidate.label.clone(), limit)
            || !next.insert(" ", limit)
        {
            return false;
        }
        *editor = next;
        return true;
    }
    let Some(identity) = candidate.id.strip_prefix("agent:") else {
        return false;
    };
    let mut next = editor.clone();
    let start = range.start;
    if !next.replace_range(range, "", limit)
        || !next.insert_folded(&candidate.insertion, format!("{IDENTITY}{identity}"), limit)
    {
        return false;
    }
    let Some(id) = next
        .folds()
        .iter()
        .find(|fold| fold.source.start == start && mentioned(fold).is_some())
        .map(|fold| fold.id)
    else {
        return false;
    };
    if !next.set_expanded(id, true) || !next.insert(" ", limit) {
        return false;
    }
    *editor = next;
    true
}

pub(super) fn render(frame: &mut Frame, app: &App) {
    app.mentions.hits.borrow_mut().clear();
    let completion = &app.mentions.completion;
    if !completion.open() {
        return;
    }
    let Some((editor, _)) = app.input_viewport.get() else {
        return;
    };
    let screen = frame.area();
    let count = completion.matches.len().clamp(1, 6);
    let height = (count as u16 + 1).min(screen.height);
    let anchor = app.input_band.get().unwrap_or(editor).intersection(screen);
    let y = if screen.bottom().saturating_sub(anchor.bottom()) >= height {
        anchor.bottom()
    } else if anchor.y.saturating_sub(screen.y) >= height {
        anchor.y - height
    } else {
        editor.bottom().min(screen.bottom().saturating_sub(height))
    };
    let width = anchor.width.min(68);
    let x = anchor.x.min(screen.right().saturating_sub(width));
    let look = app.look();
    let start = completion.selected.saturating_sub(count - 1);
    let name_cells = completion
        .matches
        .iter()
        .map(|candidate| unicode_width::UnicodeWidthStr::width(candidate.label.as_str()))
        .max()
        .unwrap_or(0)
        .min(24);
    let checklist = app
        .checklist_reference_key()
        .filter(|_| app.mentions.hash)
        .and_then(|key| app.notes.preview(&key))
        .map(|preview| &preview.current);
    let squad_cells = 20;
    for row in 0..height {
        let rect = Rect::new(x, y + row, width, 1);
        let line = if row == height - 1 && app.mentions.hash {
            Line::styled(
                if app.mentions.work && app.mentions.todo {
                    "Colab · ## to-dos · ↑↓ choose · ⏎ insert"
                } else if app.mentions.work {
                    "Colab · # pages and sections · ↑↓ choose · ⏎ insert"
                } else {
                    "Checklist · # · ↑↓ choose · Tab insert"
                },
                look.role(Role::Muted),
            )
        } else if row == height - 1 {
            let recipient = app.input.as_ref().and_then(|input| match &input.compose {
                Compose::Talk { to }
                | Compose::AskLead { to, .. }
                | Compose::Annotate { to, .. } => Some(to.as_str()),
                _ => None,
            });
            let sent = recipient.map_or_else(String::new, |to| format!(", sent to {to}"));
            // A narrow picker drops the key hints before it cuts the recipient.
            let info = [
                format!("Agents · {TRIGGER_HINT} · ↑↓ choose · Tab insert · text only{sent}"),
                format!("Agents · {TRIGGER_HINT} · Tab insert · text only{sent}"),
                format!("{TRIGGER_HINT}  Tab insert  text only{sent}"),
                format!("text only{sent}"),
            ]
            .into_iter()
            .find(|info| unicode_width::UnicodeWidthStr::width(info.as_str()) <= usize::from(width))
            .unwrap_or_else(|| format!("text only{sent}"));
            Line::styled(info, look.role(Role::Muted))
        } else if let Some(candidate) = completion.matches.get(start + usize::from(row)) {
            let selected = start + usize::from(row) == completion.selected;
            let style = if selected {
                look.role(Role::Text).patch(look.role(Role::Track))
            } else {
                look.role(Role::Text)
            };
            app.mentions
                .hits
                .borrow_mut()
                .push((rect, start + usize::from(row)));
            let cursor = if selected { "› " } else { "  " };
            let mut spans = vec![Span::styled(cursor, style)];
            if let Some(reference) = candidate
                .id
                .strip_prefix(WORK_ID)
                .and_then(|number| app.work.references()?.get(number))
            {
                let state = reference.status.marked_label();
                let lead = if reference.number.starts_with("colab://") {
                    format!("{} · ", candidate.kind)
                } else {
                    format!("{} ", reference.number)
                };
                let title_cells = usize::from(width).saturating_sub(
                    2 + lead.len() + 2 + unicode_width::UnicodeWidthStr::width(state.as_str()),
                );
                let title = super::view::fit(&reference.title, title_cells);
                spans.push(Span::styled(format!("{lead}{title}"), style));
                spans.push(Span::styled(
                    format!("  {state}"),
                    style.patch(look.role(Role::Muted)),
                ));
            } else {
                // A terminal is not a tmt/ name: its row keeps the column without the prefix.
                let prefix = if app.mentions.hash {
                    "#"
                } else if candidate.id.starts_with(TERMINAL_ID) {
                    "    "
                } else {
                    TRIGGER
                };
                spans.push(Span::styled(prefix, style));
                let mut at = 0;
                for matched in completion.matched_ranges(start + usize::from(row)) {
                    spans.push(Span::styled(&candidate.label[at..matched.start], style));
                    spans.push(Span::styled(
                        &candidate.label[matched.clone()],
                        style.add_modifier(ratatui::style::Modifier::BOLD),
                    ));
                    at = matched.end;
                }
                spans.push(Span::styled(&candidate.label[at..], style));
                if app.mentions.hash {
                    if let Some(current) = checklist
                        && let Some(item) = current
                            .items
                            .iter()
                            .find(|view| view.item.id.as_str() == candidate.id)
                    {
                        let id = super::conversation_checklist::short_reference_id(current, item);
                        spans.push(Span::styled(
                            format!(" ({id})"),
                            style.patch(look.role(Role::Muted)),
                        ));
                    }
                } else {
                    // The name column, then the agent's squad and its STATE cell, as in Agents.
                    let shown = unicode_width::UnicodeWidthStr::width(candidate.label.as_str());
                    spans.push(Span::styled(
                        " ".repeat(name_cells.saturating_sub(shown) + 2),
                        style,
                    ));
                    let (squad, state) = app.mention_detail(&candidate.id);
                    spans.push(Span::styled(
                        format!("{squad:<squad_cells$}  "),
                        style.patch(look.role(Role::Dim)),
                    ));
                    if let Some(terminal) = candidate.id.strip_prefix(TERMINAL_ID)
                        && let Some((_, row)) = app.terminals.find(terminal)
                    {
                        // The board's terminal-row words, with the shared marks.
                        let (mark, word) = if row.busy {
                            (tmt_cli_style::mark::Mark::Running, "running")
                        } else {
                            (tmt_cli_style::mark::Mark::Idle, "idle")
                        };
                        spans.push(Span::styled(
                            mark.glyph(app.glyphs),
                            style.patch(look.role(Role::Muted)),
                        ));
                        spans.push(Span::styled(
                            format!(" {word}"),
                            style.patch(look.role(Role::Muted)),
                        ));
                    } else if let Some(label) = state {
                        let mut mark =
                            crate::board::state_cell::mark(Some(label.state), look, app.glyphs);
                        mark.style = style.patch(mark.style);
                        spans.push(mark);
                        spans.push(Span::styled(
                            format!(
                                " {}{}",
                                label.state,
                                label.age.map(|age| format!(" {age}")).unwrap_or_default()
                            ),
                            style.patch(look.role(Role::Muted)),
                        ));
                    }
                }
            }
            Line::from(spans)
        } else {
            Line::styled(
                if app.mentions.work {
                    "No matching work or checklist item"
                } else if app.mentions.hash {
                    "No matching checklist item"
                } else if app.references.error.is_some() {
                    "Agent inventory unavailable"
                } else {
                    "No matching agent"
                },
                look.role(Role::Muted),
            )
        };
        // Explicit opaque cell fill prevents underlying pane text leaking into
        // short candidates; strip owns escaping and cell clipping.
        for col in rect.x..rect.right() {
            let cell = &mut frame.buffer_mut()[(col, rect.y)];
            cell.reset();
            if row != height - 1
                && start + usize::from(row) == completion.selected
                && !completion.matches.is_empty()
            {
                cell.set_style(look.role(Role::Text).patch(look.role(Role::Track)));
            }
        }
        strip::paint_left(frame.buffer_mut(), rect, line);
    }
}

#[cfg(test)]
pub(in crate::board) mod tests;
