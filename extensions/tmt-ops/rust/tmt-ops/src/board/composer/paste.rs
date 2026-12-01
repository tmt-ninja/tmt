//! Paste chips project Editor folds; the editor remains the only source of send bytes.
use super::{App, DraftKey, Projection};
use crate::board::app::Effect;
use ratatui::{
    Frame,
    crossterm::event::{Event, KeyCode, KeyEventKind, MouseButton, MouseEvent, MouseEventKind},
    layout::Rect,
    style::Modifier,
    text::Line,
};
use std::{
    cell::{Ref, RefCell},
    ops::Range,
};
use tmt_cli_style::{Depth, Role};
use tmt_tui::components::{Editor, Modal, Outline, Placement, ScrollState, strip};
use unicode_width::UnicodeWidthStr;

/// Both limits are exclusive. Source bytes are never normalized for counting.
const PASTE_THRESHOLD: (usize, usize) = (500, 10);

fn counts(text: &str) -> (usize, usize) {
    let mut lines = usize::from(!text.is_empty());
    let mut chars = text.chars().peekable();
    while let Some(ch) = chars.next() {
        if ch == '\r' {
            lines += 1;
            if chars.peek() == Some(&'\n') {
                chars.next();
            }
        } else if ch == '\n' {
            lines += 1;
        }
    }
    if text.ends_with('\n') || text.ends_with('\r') {
        lines -= 1;
    }
    (text.chars().count(), lines)
}

fn number(value: usize) -> String {
    let raw = value.to_string();
    let mut result = String::new();
    for (index, ch) in raw.chars().enumerate() {
        if index > 0 && (raw.len() - index).is_multiple_of(3) {
            result.push(',');
        }
        result.push(ch);
    }
    result
}

fn fold_count(text: &str) -> Option<(usize, &'static str)> {
    let (chars, lines) = counts(text);
    if lines > PASTE_THRESHOLD.1 {
        Some((lines, "lines"))
    } else {
        (chars > PASTE_THRESHOLD.0).then_some((chars, "chars"))
    }
}

pub(in crate::board) fn should_fold(text: &str) -> bool {
    fold_count(text).is_some()
}

pub(in crate::board) fn label(text: &str) -> Option<String> {
    let (count, unit) = fold_count(text)?;
    Some(format!("⧉ Pasted · {} {unit}", number(count)))
}

#[derive(Clone)]
pub(in crate::board) struct Hit {
    pub(in crate::board) area: Rect,
    pub(in crate::board) remove: Rect,
    key: DraftKey,
    id: u64,
    source: Range<usize>,
    pub(in crate::board) label: String,
}

pub(in crate::board) struct Preview {
    key: DraftKey,
    id: u64,
    text: Editor,
    /// The fold's source when the preview opened; a changed source closes it.
    source: String,
    /// A dropped file: the popup is built from the file's facts, not from the source.
    file: bool,
    quote: bool,
    scroll: RefCell<ScrollState>,
}

impl Preview {
    pub(super) fn invalidate(&self) {
        let count = self.scroll.borrow().content();
        self.scroll
            .borrow_mut()
            .update(Rect::default(), count, None);
    }
}

/// Keep the editor's admitted cell width, including when ASCII needs fewer glyphs.
fn display(label: &str, width: usize, ascii: bool) -> (String, usize) {
    if width == 0 {
        return (String::new(), 0);
    }
    let content = label.strip_suffix(" ×").unwrap_or(label);
    let content = if ascii {
        content
            .strip_prefix("⧉ ")
            .unwrap_or(content)
            .replace(" · ", " ")
    } else {
        content.to_owned()
    };
    fit_chip(&content, width, ascii)
}

/// The chip's cells for its text: the remove mark at the end, `[… x]` in ASCII.
fn fit_chip(content: &str, width: usize, ascii: bool) -> (String, usize) {
    let content = if ascii {
        format!("[{content}")
    } else {
        content.to_owned()
    };
    let suffix = if ascii { " x]" } else { " ×" };
    if width < suffix.width() {
        return (
            format!("{}{}", if ascii { "x" } else { "×" }, " ".repeat(width - 1)),
            0,
        );
    }
    let mut visible = if content.width() + suffix.width() <= width {
        content.clone() + suffix
    } else {
        let head = crate::board::view::fit(&content, width - suffix.width());
        head + suffix
    };
    let remove = visible.width() - if ascii { 2 } else { 1 };
    if ascii {
        visible = visible.replace('…', ".");
    }
    visible.push_str(&" ".repeat(width.saturating_sub(visible.width())));
    (visible, remove)
}

fn preview_area(bounds: Rect, anchor: Rect, lines: usize) -> Option<Rect> {
    let width = bounds.right().saturating_sub(anchor.x).min(64);
    if width < 5 || bounds.height < 4 || !bounds.contains((anchor.x, anchor.y).into()) {
        return None;
    }
    let wanted =
        (lines.saturating_add(3).min(usize::from(u16::MAX)) as u16).min((bounds.height / 2).max(4));
    let above = anchor.y.saturating_sub(bounds.y);
    let below = bounds.bottom().saturating_sub(anchor.bottom());
    let (y, height) = if above >= wanted {
        (anchor.y - wanted, wanted)
    } else if below >= 4 {
        (anchor.bottom(), wanted.min(below))
    } else if above >= 4 {
        (bounds.y, wanted.min(above))
    } else {
        return None;
    };
    Some(Rect::new(anchor.x, y, width, height))
}

impl App {
    pub(in crate::board) fn paint_paste_chips(
        &self,
        frame: &mut Frame,
        projection: &Projection<'_>,
        area: Rect,
    ) {
        let (Some(text), Some(key)) = (projection.text, projection.key.as_ref()) else {
            return;
        };
        if area.is_empty() || text.folds().is_empty() {
            return;
        }
        let layout = text.layout(area.width);
        let skip = self.input_viewport.get().map_or(0, |(_, skip)| skip);
        let look = self.look();
        let ascii = look.depth == Depth::None
            || matches!(
                self.cron_glyphs,
                crate::board::overview::cron_counts::GlyphSet::Ascii
            );
        let base = look
            .role(Role::AttachmentInk)
            .patch(look.role(Role::Attachment));
        let selected = text.selection();
        for (row, line) in layout
            .lines
            .iter()
            .skip(skip)
            .take(usize::from(area.height))
            .enumerate()
        {
            for cell in &line.cells {
                let Some(fold) = text
                    .folds()
                    .iter()
                    .find(|fold| !fold.expanded && fold.source == cell.source)
                else {
                    continue;
                };
                let rect = Rect::new(
                    area.x + cell.column as u16,
                    area.y + row as u16,
                    cell.width as u16,
                    1,
                )
                .intersection(area);
                if rect.is_empty() {
                    continue;
                }
                let file = text
                    .as_str()
                    .get(fold.source.clone())
                    .filter(|_| {
                        !projection.inline_quotes.contains_key(&fold.id)
                            && !fold.label.starts_with('⧉')
                    })
                    .and_then(super::files::path_of)
                    .and_then(|path| {
                        let table = self.composer.files.borrow();
                        table
                            .get(&path)
                            .map(|info| super::files::content(&path, info, ascii))
                    });
                let (label, remove) = match file {
                    Some(content) => fit_chip(&content, usize::from(rect.width), ascii),
                    None => display(&fold.label, usize::from(rect.width), ascii),
                };
                let style = if fold.source.start < selected.end && fold.source.end > selected.start
                {
                    base.add_modifier(Modifier::REVERSED)
                } else {
                    base
                };
                strip::paint_left(frame.buffer_mut(), rect, Line::styled(label, style));
                self.composer.paste_hits.borrow_mut().push(Hit {
                    area: rect,
                    remove: Rect::new(rect.x + remove as u16, rect.y, 1, 1),
                    key: key.clone(),
                    id: fold.id,
                    source: fold.source.clone(),
                    label: fold.label.clone(),
                });
            }
        }
    }

    fn paste_hit_is_current(&self, hit: &Hit) -> bool {
        self.composer_projection().is_some_and(|projection| {
            projection.key.as_ref() == Some(&hit.key)
                && projection.text.is_some_and(|text| {
                    text.folds().iter().any(|fold| {
                        fold.id == hit.id
                            && fold.source == hit.source
                            && fold.label == hit.label
                            && !fold.expanded
                    })
                })
        })
    }

    fn open_paste_preview(&mut self, hit: Hit) -> Effect {
        if !self.paste_hit_is_current(&hit) {
            return Effect::None;
        }
        let fits = self
            .conversation
            .borrow()
            .pane
            .is_some_and(|bounds| preview_area(bounds, hit.area, 1).is_some());
        if !fits {
            return self.say("Not enough room for paste preview; enlarge the conversation pane.");
        }
        if self.input.is_none() {
            self.focus_composer();
        }
        self.request_paste_preview(hit.key, hit.id, hit.source)
    }

    fn request_paste_preview(&mut self, key: DraftKey, id: u64, source: Range<usize>) -> Effect {
        let Some(input) = self
            .input
            .as_ref()
            .filter(|input| input.draft_key.as_ref() == Some(&key))
        else {
            return Effect::None;
        };
        let Some(source) = input.text.as_str().get(source) else {
            return Effect::None;
        };
        let quote = input.inline_quotes.contains_key(&id);
        let file = !quote
            && !source.contains('\n')
            && super::files::path_of(source)
                .is_some_and(|path| self.composer.files.borrow().get(&path).is_some());
        *self.composer.paste_preview.get_mut() = Some(Preview {
            key,
            id,
            text: source.into(),
            source: source.to_owned(),
            file,
            quote,
            scroll: RefCell::default(),
        });
        Effect::None
    }

    pub(in crate::board) fn preview_paste_at_cursor(&mut self) -> Effect {
        let Some((key, id, source)) = self.input.as_ref().and_then(|input| {
            let cursor = input.text.cursor();
            let fold = input.text.folds().iter().rev().find(|fold| {
                !fold.expanded && (fold.source.contains(&cursor) || fold.source.end == cursor)
            })?;
            Some((input.draft_key.clone()?, fold.id, fold.source.clone()))
        }) else {
            return Effect::None;
        };
        let hit = self
            .composer
            .paste_hits
            .borrow()
            .iter()
            .find(|hit| hit.key == key && hit.id == id)
            .cloned();
        if let Some(hit) = hit {
            return self.open_paste_preview(hit);
        }
        // Keyboard selection belongs to Editor, even between paints. The next
        // paint publishes the fresh anchor or closes this UI request if it cannot fit.
        if !self
            .conversation
            .borrow()
            .pane
            .is_some_and(|bounds| bounds.width >= 5 && bounds.height >= 5)
        {
            return self.say("Not enough room for paste preview; enlarge the conversation pane.");
        }
        self.request_paste_preview(key, id, source)
    }

    pub(in crate::board) fn paste_chip_mouse(&mut self, event: MouseEvent) -> Option<Effect> {
        if event.kind != MouseEventKind::Down(MouseButton::Left) {
            return None;
        }
        let hit = self
            .composer
            .paste_hits
            .borrow()
            .iter()
            .find(|hit| hit.area.contains((event.column, event.row).into()))
            .cloned()?;
        if !self.paste_hit_is_current(&hit) {
            return Some(Effect::None);
        }
        if !hit.remove.contains((event.column, event.row).into()) {
            return Some(self.open_paste_preview(hit));
        }
        if self.input.is_none() {
            self.focus_composer();
        }
        if let Some(input) = &mut self.input
            && input.draft_key.as_ref() == Some(&hit.key)
        {
            input.remove_fold(hit.id, hit.source);
            self.remember_draft();
            self.update_mentions();
            self.invalidate_frame_geometry();
        }
        Some(Effect::None)
    }

    fn current_paste_preview(&self) -> Option<Ref<'_, Preview>> {
        let preview = Ref::filter_map(self.composer.paste_preview.borrow(), |preview| {
            preview.as_ref()
        })
        .ok()?;
        let projection = self.composer_projection()?;
        (projection.key.as_ref() == Some(&preview.key)
            && projection.text.is_some_and(|text| {
                text.folds().iter().any(|fold| {
                    fold.id == preview.id
                        && text.as_str().get(fold.source.clone()) == Some(preview.source.as_str())
                })
            }))
        .then_some(preview)
    }

    pub(in crate::board) fn paste_preview_shown(&self) -> bool {
        self.current_paste_preview().is_some()
    }

    pub(in crate::board) fn paste_preview_event(&mut self, event: &Event) -> Effect {
        if matches!(event, Event::Key(key) if key.kind != KeyEventKind::Release && matches!(key.code, KeyCode::Esc | KeyCode::Char('q')))
        {
            self.composer.paste_preview.get_mut().take();
        } else if let Some(preview) = self.current_paste_preview() {
            preview.scroll.borrow_mut().input(event);
        }
        Effect::None
    }

    pub(in crate::board) fn render_paste_preview(&self, frame: &mut Frame, body: Rect) {
        let Some(preview) = self.current_paste_preview() else {
            return;
        };
        let anchor = self
            .composer
            .paste_hits
            .borrow()
            .iter()
            .find(|hit| hit.key == preview.key && hit.id == preview.id)
            .map(|hit| hit.area);
        let Some(anchor) = anchor else {
            drop(preview);
            self.composer.paste_preview.borrow_mut().take();
            return;
        };
        let bounds = self
            .conversation
            .borrow()
            .pane
            .unwrap_or(body)
            .intersection(body);
        let width = bounds
            .right()
            .saturating_sub(anchor.x)
            .min(64)
            .saturating_sub(4);
        let file_path = super::files::path_of(&preview.source).filter(|_| preview.file);
        let (shown, title): (Editor, String) = match file_path.as_deref().and_then(|path| {
            let table = self.composer.files.borrow();
            table
                .get(path)
                .map(|info| (path.to_owned(), super::files::popup(path, info)))
        }) {
            Some((path, popup)) => (
                popup.as_str().into(),
                format!("File · {}", super::files::name(&path)),
            ),
            None => {
                let text = preview.text.as_str();
                let (chars, lines) = if preview.quote {
                    // Admission already removed the terminal break. Any final
                    // empty line here is meaningful quoted content.
                    (text.chars().count(), text.split('\n').count())
                } else {
                    counts(text)
                };
                let line_unit = if lines == 1 { "line" } else { "lines" };
                // A terminal break ends the last content line; further blank
                // lines remain visible. Retained source and send bytes stay exact.
                let shown = if preview.quote {
                    text
                } else {
                    text.strip_suffix("\r\n")
                        .or_else(|| text.strip_suffix('\n'))
                        .or_else(|| text.strip_suffix('\r'))
                        .unwrap_or(text)
                };
                (
                    shown.into(),
                    format!(
                        "{} · {} chars · {} {line_unit}",
                        if preview.quote { "Quote" } else { "Pasted" },
                        number(chars),
                        number(lines)
                    ),
                )
            }
        };
        let layout = shown.layout(width);
        let Some(outer) = preview_area(bounds, anchor, layout.lines.len()) else {
            drop(preview);
            self.composer.paste_preview.borrow_mut().take();
            return;
        };
        let modal = Modal {
            title: String::new(),
            placement: Placement::Body,
        };
        let areas = modal.areas(outer, [outer.width, outer.height], false, false);
        let look = self.look();
        let base = look.role(Role::Text).patch(look.role(Role::Attachment));
        let border = look
            .role(Role::AttachmentInk)
            .patch(look.role(Role::Attachment));
        // Modal owns the opaque clearing; Outline applies this attachment's
        // named chrome without introducing another drawing primitive.
        modal.paint(areas, frame.buffer_mut(), &look.theme, look.depth);
        frame.buffer_mut().set_style(outer, base);
        Outline {
            title: Line::from(format!(" {title} ")),
            border,
            title_style: border,
        }
        .paint(outer, frame.buffer_mut());
        let mut scroll = preview.scroll.borrow_mut();
        scroll.update(areas.content, layout.lines.len(), None);
        layout.paint(
            frame.buffer_mut(),
            areas.content,
            scroll.offset(),
            0..0,
            base,
            base,
        );
        let detailed = format!("{} · ↑↓ scroll · Esc close", scroll.position());
        let hint = if detailed.width() <= usize::from(areas.position.width) {
            detailed.as_str()
        } else if areas.position.width >= 23 {
            "↑↓ scroll · Esc close"
        } else {
            "Esc close"
        };
        strip::paint_left(
            frame.buffer_mut(),
            areas.position,
            Line::styled(hint, border),
        );
        self.peek_areas
            .set(crate::board::app::Overlay::PastePreview, Some(outer));
    }
}

/// Gives every collapsed file chip over `path` the label its facts now call for.
pub(super) fn relabel(
    editor: &mut Editor,
    quotes: &std::collections::BTreeMap<u64, super::QuoteSource>,
    path: &str,
    label: &str,
) -> bool {
    let sent = super::files::send_text(path);
    let ranges: Vec<_> = editor
        .folds()
        .iter()
        .filter(|fold| {
            !quotes.contains_key(&fold.id)
                && !fold.label.starts_with('⧉')
                && editor.as_str().get(fold.source.clone()) == Some(sent.as_str())
        })
        .map(|fold| fold.source.clone())
        .collect();
    let mut changed = false;
    for range in ranges {
        changed |= editor.relabel_fold(range, label.to_owned());
    }
    changed
}

impl App {
    /// A paste that is only existing files becomes one chip per file in the message composer,
    /// opened for the selected member when it is not already. None for any other paste.
    pub(in crate::board) fn drop_files(&mut self, text: &str) -> Option<Effect> {
        let files = super::files::parse(text)?;
        self.insert_dropped(files)
    }

    /// Opens the composer for the selected member when needed and inserts the chips; None when
    /// the open input is not a message composer, so the paste stays ordinary text.
    pub(in crate::board) fn insert_dropped(
        &mut self,
        files: Vec<super::files::Dropped>,
    ) -> Option<Effect> {
        use crate::board::app::{Compose, MESSAGE_LIMIT};
        match &self.input {
            Some(input)
                if input.draft_key.is_none() || matches!(input.compose, Compose::Status) =>
            {
                return None;
            }
            Some(_) => {}
            None => {
                let effect = self.focus_composer();
                if !self
                    .input
                    .as_ref()
                    .is_some_and(|input| input.draft_key.is_some())
                {
                    return Some(match effect {
                        Effect::None => self.say("Select an agent to send files"),
                        effect => effect,
                    });
                }
            }
        }
        let input = self.input.as_mut()?;
        let extra: usize = files
            .iter()
            .map(|file| super::files::send_text(&file.path).len() + 2)
            .sum();
        if input.text.as_str().len() + extra > MESSAGE_LIMIT {
            return Some(self.say(format!(
                "Files exceed {MESSAGE_LIMIT} bytes; draft unchanged."
            )));
        }
        let mut probes = Vec::new();
        for file in &files {
            let before = input.text.as_str()[..input.text.selection().start]
                .chars()
                .next_back();
            if before.is_some_and(|ch| !ch.is_whitespace()) {
                input.text.insert(" ", MESSAGE_LIMIT);
            }
            let mut table = self.composer.files.borrow_mut();
            if table.note(file) {
                probes.push(file.path.clone());
            }
            let label = table
                .get(&file.path)
                .map(|info| super::files::label(&file.path, info))
                .unwrap_or_default();
            drop(table);
            input
                .text
                .insert_folded(&super::files::send_text(&file.path), label, MESSAGE_LIMIT);
            input.text.insert(" ", MESSAGE_LIMIT);
        }
        if let Some(probe) = &self.composer.probe {
            for path in probes {
                probe.request(&path);
            }
        }
        self.remember_draft();
        self.update_mentions();
        self.composer.invalidate();
        self.invalidate_frame_geometry();
        Some(Effect::None)
    }

    /// A finished probe: the facts replace what the chip knew, in the open draft and the kept ones.
    pub(in crate::board) fn apply_file_info(&mut self, delivery: super::files::Delivery) -> bool {
        let path = delivery.path.clone();
        let Some(info) = self.composer.files.borrow_mut().apply(delivery).cloned() else {
            return false;
        };
        let label = super::files::label(&path, &info);
        let mut changed = self.composer.relabel_drafts(&path, &label);
        if let Some(input) = self.input.as_mut() {
            changed |= relabel(&mut input.text, &input.inline_quotes, &path, &label);
        }
        self.composer.invalidate();
        self.invalidate_frame_geometry();
        changed
    }
}

#[cfg(test)]
pub(in crate::board) mod tests;
