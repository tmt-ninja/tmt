//! Agents' Digest hold preview. The label reader owns the counts; the action
//! lane reads the selected recipient's unclaimed checklist and offers delivery.
use crate::{
    action::Action,
    board::{
        app::{App, Effect, Request},
        notes::single_line,
        workspace::{OpsTarget, OpsTreeRow},
    },
    core::Core,
    labels::{
        DigestLabelRead,
        digest::{Member, Mode, SettingSource},
    },
};
use ratatui::{
    Frame,
    buffer::Buffer,
    crossterm::event::{Event, KeyCode, KeyModifiers, MouseButton, MouseEventKind},
    layout::{Position, Rect},
    style::Modifier,
    text::Line,
};
use serde_json::json;
use std::{
    cell::{Cell, RefCell},
    time::{Duration, Instant},
};
use tmt_cli_style::{Role, grid::Align, value::relative_time};
use tmt_tui::components::{Outline, strip};

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) enum Operation {
    Read,
    Send(String),
    Flush,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Want {
    generation: u64,
    recipient: String,
    name: String,
    pub operation: Operation,
}

#[derive(Clone, Debug, PartialEq, Eq)]
struct Item {
    request: String,
    at: u64,
    sender: String,
    preview: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
struct Page {
    items: Vec<Item>,
    more: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
struct Receiving {
    mode: String,
    source: String,
    next_change: Option<u64>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Done {
    want: Want,
    page: Result<Page, String>,
    receiving: Option<Receiving>,
    notice: Option<Result<String, String>>,
}

fn read(core: &Core, recipient: &str) -> Result<Page, String> {
    let deadline = Instant::now() + Duration::from_secs(4);
    let mut items = Vec::new();
    let mut after = 0;
    for _ in 0..8 {
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return Err("Timed out reading held messages.".into());
        }
        let doc = core
            .api_within(
                "digest.checklist.read",
                json!({"identityId":recipient,"limit":32,"after":after}),
                remaining,
            )
            .map_err(|error| error.message)?;
        let invalid = || "Core returned an incomplete Digest checklist.".to_owned();
        if doc["identityId"].as_str() != Some(recipient) || !doc["checklistId"].is_null() {
            return Err(invalid());
        }
        for row in doc["items"].as_array().ok_or_else(invalid)? {
            if row["source"] == "incoming" {
                items.push(Item {
                    request: row["requestId"]
                        .as_str()
                        .filter(|id| id.starts_with("req_"))
                        .ok_or_else(invalid)?
                        .into(),
                    at: row["createdAtMs"].as_u64().ok_or_else(invalid)?,
                    sender: single_line(row["sender"]["name"].as_str().unwrap_or("Unknown sender")),
                    preview: single_line(row["preview"].as_str().unwrap_or("Preview unavailable")),
                });
            }
        }
        if doc.get("nextAfter").is_some_and(serde_json::Value::is_null) {
            return Ok(Page { items, more: false });
        }
        after = doc["nextAfter"]
            .as_u64()
            .filter(|next| *next > after)
            .ok_or_else(invalid)?;
    }
    Ok(Page { items, more: true })
}

pub(in crate::board) fn run(core: &Core, want: Want) -> Done {
    let notice = (want.operation != Operation::Read).then(|| send(core, &want));
    let page = read(core, &want.recipient);
    let receiving = (want.operation == Operation::Read && page.is_ok())
        .then(|| read_receiving(core, &want))
        .flatten();
    Done {
        want,
        page,
        receiving,
        notice,
    }
}

fn read_receiving(core: &Core, want: &Want) -> Option<Receiving> {
    let overview = super::super::orchestration::Overview::decode(
        core.api_within(
            "orchestration.read",
            json!({"view":"overview","rangeDays":1,"memberQuery":want.name}),
            Duration::from_secs(1),
        )
        .ok()?,
    )
    .ok()?;
    let member = overview
        .members
        .iter()
        .find(|member| member.identity_id == want.recipient)?;
    let receiving = &member.effective.receiving;
    let source = &receiving.source;
    let plan = source.plan_id.as_deref().and_then(|id| {
        overview
            .plans
            .iter()
            .find(|plan| plan["id"].as_str() == Some(id))?["name"]
            .as_str()
    });
    Some(Receiving {
        mode: receiving.value.as_ref()?.label(),
        source: single_line(plan.unwrap_or(&source.kind)),
        next_change: member.next_change_at_ms,
    })
}

fn send(core: &Core, want: &Want) -> Result<String, String> {
    let person = crate::me::person(core)
        .map_err(|error| error.message)?
        .ok_or_else(|| "Configure user.name before sending held messages.".to_owned())?;
    match &want.operation {
        Operation::Send(request) => crate::send::send_now(core, &person.id, request, &want.name)
            .map_err(|error| error.message),
        Operation::Flush => {
            let input = json!({"identityId":want.recipient});
            let due = core
                .api("digest.checklist.dueNow", input.clone())
                .map_err(|error| error.message)?;
            if due["identityId"].as_str() != Some(&want.recipient) {
                return Err("Core did not confirm the recipient's held batch.".into());
            }
            match due["heldCount"].as_u64() {
                Some(0) => return Ok(format!("No unclaimed batch remains for {}.", want.name)),
                Some(_) => {}
                None => return Err("Core did not confirm the held batch count.".into()),
            }
            let result = core
                .api("digest.checklist.flush", input)
                .map_err(|error| error.message)?;
            if result["identityId"].as_str() != Some(&want.recipient) {
                return Err("Core did not confirm the recipient's batch outcome.".into());
            }
            match result["state"].as_str() {
                Some("delivered") => Ok(format!("Delivered a Digest batch to {}.", want.name)),
                Some("not_idle" | "nothing_due") => Err(format!(
                    "{} cannot receive this batch yet. It remains due.",
                    want.name
                )),
                Some("uncertain") => {
                    Err("Batch delivery is uncertain. It was not offered again.".into())
                }
                Some("unavailable") => {
                    Err("The batch could not be delivered. It remains due.".into())
                }
                _ => Err("Core did not confirm the batch outcome.".into()),
            }
        }
        Operation::Read => unreachable!("a read has no delivery action"),
    }
}

#[derive(Clone, Debug)]
struct Hit {
    area: Rect,
    target: OpsTarget,
    name: String,
    actionable: bool,
}

#[derive(Clone, Copy)]
enum Control {
    Talk,
    Send,
    Flush,
    Close,
}

#[derive(Default)]
pub(in crate::board) struct State {
    hits: RefCell<Vec<Hit>>,
    hover: Option<OpsTarget>,
    generation: u64,
    pub(in crate::board) panel: Option<Panel>,
}

pub(in crate::board) struct Panel {
    target: OpsTarget,
    want: Want,
    page: Option<Result<Page, String>>,
    receiving: Option<Receiving>,
    busy: bool,
    selected: usize,
    offset: Cell<usize>,
    outer: Cell<Rect>,
    rows: RefCell<Vec<(Rect, usize)>>,
    controls: RefCell<Vec<(Rect, Control)>>,
}

impl State {
    pub(in crate::board) fn clear_hits(&self) {
        self.hits.borrow_mut().clear();
        if let Some(panel) = &self.panel {
            panel.outer.set(Rect::default());
            panel.rows.borrow_mut().clear();
            panel.controls.borrow_mut().clear();
        }
    }
}

fn member<'a>(app: &'a App, target: &OpsTarget) -> Option<(&'a Member, bool)> {
    let OpsTarget::Member { identity_id, .. } = target else {
        return None;
    };
    let (status, stale) = app.labels.digest()?;
    Some((status.members.get(identity_id)?, stale))
}

fn age(member: &Member, now: u64) -> Option<u64> {
    Some(
        member
            .oldest_held_age_ms?
            .saturating_add(now.saturating_sub(member.stats_observed_at_ms?)),
    )
}

fn status(app: &App, target: &OpsTarget) -> (Option<u64>, bool) {
    member(app, target).map_or((None, false), |(member, stale)| {
        (member.held_count, !stale && member.held_count.is_some())
    })
}

pub(in crate::board) fn paint_cell(
    buffer: &mut Buffer,
    app: &App,
    area: Rect,
    row: &OpsTreeRow,
    now: u64,
) {
    if area.width != 5
        || app.labels.digest_source == DigestLabelRead::Absent
        || !matches!(row.target, OpsTarget::Member { .. })
    {
        return;
    }
    let (count, fresh) = status(app, &row.target);
    let loading = app.labels.digest_source == DigestLabelRead::Loading;
    let actionable = !loading && !(fresh && count == Some(0));
    app.held.hits.borrow_mut().push(Hit {
        area,
        target: row.target.clone(),
        name: row.title.clone(),
        actionable,
    });
    let display = match (fresh, count) {
        (true, Some(0)) => return,
        (true, Some(100..)) => "99+".into(),
        (true, Some(count)) => count.to_string(),
        _ if loading => "…".into(),
        _ => "?".into(),
    };
    let look = app.look();
    let over = fresh
        && member(app, &row.target)
            .and_then(|(member, _)| age(member, now))
            .is_some_and(|age| age > 30 * 60_000);
    let role = if over {
        Role::Blocked
    } else if fresh {
        Role::Waiting
    } else {
        Role::Muted
    };
    let style = look.role(role);
    let hover = actionable && app.held.hover.as_ref() == Some(&row.target) && !app.modal_open();
    let style = if hover {
        style
            .patch(look.role(Role::Track))
            .add_modifier(Modifier::BOLD)
    } else {
        let cell = &buffer[(area.x, area.y)];
        style
            .bg(cell.bg)
            .add_modifier(cell.modifier & Modifier::REVERSED)
    };
    let clock = if matches!(
        app.cron_glyphs,
        super::super::overview::cron_counts::GlyphSet::Ascii
    ) {
        "@"
    } else {
        "◷"
    };
    strip::paint_left(
        buffer,
        area,
        Line::styled(format!("{clock} {display:>3}"), style),
    );
}

fn time(app: &App, ms: Option<u64>) -> Option<String> {
    let at = jiff::Timestamp::from_millisecond(i64::try_from(ms?).ok()?).ok()?;
    Some(
        at.to_zoned(app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC))
            .strftime("%H:%M")
            .to_string(),
    )
}

pub(in crate::board) fn hover_hint(app: &App) -> Option<String> {
    if app.modal_open() || app.input.is_some() || app.is_searching() {
        return None;
    }
    let hit = app
        .held
        .hits
        .borrow()
        .iter()
        .find(|hit| hit.actionable && Some(&hit.target) == app.held.hover.as_ref())?
        .clone();
    let Some((member, false)) = member(app, &hit.target) else {
        return Some(format!(
            "Click to view {}'s held messages · Digest status unavailable",
            hit.name
        ));
    };
    let Some(count) = member.held_count else {
        return Some(format!(
            "Click to view {}'s held messages · Count unavailable",
            hit.name
        ));
    };
    let oldest = age(member, crate::status::now_ms())
        .map(|age| format!(" · oldest {}", relative_time(age)))
        .unwrap_or_default();
    let next = time(app, member.next_send_at_ms)
        .map(|time| format!(" · batch due {time}"))
        .unwrap_or_default();
    Some(format!(
        "Click to view {count} held for {}{oldest}{next}",
        hit.name
    ))
}

pub(in crate::board) fn selected(app: &App) -> bool {
    app.held
        .hits
        .borrow()
        .iter()
        .any(|hit| hit.actionable && Some(&hit.target) == app.workspace.selected.as_ref())
}

impl App {
    pub(in crate::board) fn held_hover(&mut self, point: Position) -> bool {
        let target = if self.modal_open() || self.input.is_some() || self.is_searching() {
            None
        } else {
            self.held
                .hits
                .borrow()
                .iter()
                .find(|hit| hit.actionable && hit.area.contains(point))
                .map(|hit| hit.target.clone())
        };
        let changed = self.held.hover != target;
        self.held.hover = target;
        changed
    }

    pub(in crate::board) fn held_click(&mut self, point: Position) -> Option<Effect> {
        if self.modal_open() || self.input.is_some() || self.is_searching() {
            return None;
        }
        let hit = self
            .held
            .hits
            .borrow()
            .iter()
            .find(|hit| hit.actionable && hit.area.contains(point))
            .cloned()?;
        Some(self.open_held(hit))
    }

    pub(in crate::board) fn held_key(&mut self) -> Effect {
        let hit = self
            .held
            .hits
            .borrow()
            .iter()
            .find(|hit| hit.actionable && Some(&hit.target) == self.workspace.selected.as_ref())
            .cloned();
        hit.map_or(Effect::None, |hit| self.open_held(hit))
    }

    fn open_held(&mut self, hit: Hit) -> Effect {
        let OpsTarget::Member { identity_id, .. } = &hit.target else {
            return Effect::None;
        };
        if !self
            .workspace_snapshot()
            .is_some_and(|snapshot| snapshot.roster.contains(&hit.target))
        {
            return Effect::None;
        }
        self.held.generation = self.held.generation.wrapping_add(1);
        let want = Want {
            generation: self.held.generation,
            recipient: identity_id.clone(),
            name: hit.name,
            operation: Operation::Read,
        };
        self.held.panel = Some(Panel {
            target: hit.target,
            want: want.clone(),
            page: None,
            receiving: None,
            busy: true,
            selected: 0,
            offset: Cell::default(),
            outer: Cell::default(),
            rows: RefCell::default(),
            controls: RefCell::default(),
        });
        self.set_notice(None, false);
        Effect::Act(Request::Held(want))
    }

    pub(in crate::board) fn finished_held(&mut self, done: Done) {
        if let Some(panel) = &mut self.held.panel
            && panel.want.generation == done.want.generation
        {
            panel.busy = false;
            if let Ok(page) = &done.page {
                panel.selected = panel.selected.min(page.items.len().saturating_sub(1));
            }
            panel.page = Some(done.page);
            if done.want.operation == Operation::Read {
                panel.receiving = done.receiving;
            }
        }
        if let Some(notice) = done.notice {
            self.finished(notice);
        }
    }

    pub(in crate::board) fn held_event(&mut self, event: &Event) -> Effect {
        let Some(panel) = self.held.panel.as_mut() else {
            return Effect::None;
        };
        let list_len = panel
            .page
            .as_ref()
            .and_then(|page| page.as_ref().ok())
            .map_or(0, |page| page.items.len());
        let control = match event {
            Event::Key(key) if key.modifiers.is_empty() => match key.code {
                KeyCode::Esc => Some(Control::Close),
                KeyCode::Enter => Some(Control::Talk),
                KeyCode::Char('s') => Some(Control::Send),
                KeyCode::Char('S') => Some(Control::Flush),
                KeyCode::Up => {
                    panel.selected = panel.selected.saturating_sub(1);
                    None
                }
                KeyCode::Down => {
                    panel.selected = (panel.selected + 1).min(list_len.saturating_sub(1));
                    None
                }
                _ => None,
            },
            Event::Key(key)
                if key.code == KeyCode::Char('S') && key.modifiers == KeyModifiers::SHIFT =>
            {
                Some(Control::Flush)
            }
            Event::Mouse(mouse) => {
                let point = (mouse.column, mouse.row).into();
                match mouse.kind {
                    MouseEventKind::Down(MouseButton::Left)
                        if !panel.outer.get().contains(point) =>
                    {
                        Some(Control::Close)
                    }
                    MouseEventKind::Down(MouseButton::Left) => {
                        if let Some((_, index)) = panel
                            .rows
                            .borrow()
                            .iter()
                            .find(|(area, _)| area.contains(point))
                        {
                            panel.selected = *index;
                        }
                        panel
                            .controls
                            .borrow()
                            .iter()
                            .find(|(area, _)| area.contains(point))
                            .map(|(_, control)| *control)
                    }
                    MouseEventKind::ScrollUp if panel.outer.get().contains(point) => {
                        panel.selected = panel.selected.saturating_sub(1);
                        None
                    }
                    MouseEventKind::ScrollDown if panel.outer.get().contains(point) => {
                        panel.selected = (panel.selected + 1).min(list_len.saturating_sub(1));
                        None
                    }
                    _ => None,
                }
            }
            _ => None,
        };
        let target = panel.target.clone();
        let current = self
            .workspace_snapshot()
            .is_some_and(|snapshot| snapshot.roster.contains(&target));
        let can_send =
            status(self, &target).1 && self.view.as_ref().is_some_and(|view| view.me_id.is_some());
        let Some(panel) = self.held.panel.as_mut() else {
            return Effect::None;
        };
        match control {
            Some(Control::Close) => {
                self.held.panel = None;
                Effect::None
            }
            Some(Control::Talk) if current => {
                self.held.panel = None;
                self.workspace.selected = Some(target);
                self.workspace_reconcile();
                self.select_right_tab(super::super::shell::RightTab::Talk);
                self.perform(&Action::parse("talk").expect("factory Talk action"))
            }
            Some(Control::Send | Control::Flush) if current && can_send && !panel.busy => {
                let Some(Ok(page)) = panel.page.as_ref() else {
                    return Effect::None;
                };
                let operation = match control {
                    Some(Control::Flush) if page.more || !page.items.is_empty() => Operation::Flush,
                    Some(Control::Send) => {
                        let Some(item) = page.items.get(panel.selected) else {
                            return Effect::None;
                        };
                        Operation::Send(item.request.clone())
                    }
                    _ => return Effect::None,
                };
                panel.busy = true;
                let mut want = panel.want.clone();
                want.operation = operation;
                Effect::Act(Request::Held(want))
            }
            _ => Effect::None,
        }
    }
}

pub(in crate::board) fn render(frame: &mut Frame, app: &App, screen: Rect) {
    let Some(panel) = &app.held.panel else { return };
    let page = panel.page.as_ref().and_then(|result| result.as_ref().ok());
    let items = page.map_or(&[][..], |page| page.items.as_slice());
    let desired = items.len().clamp(2, 12) as u16 + 5;
    let anchor = app
        .held
        .hits
        .borrow()
        .iter()
        .find(|hit| hit.target == panel.target)
        .map(|hit| hit.area);
    let area = if frame.area().width >= 100 {
        let Some((anchor, rows)) = anchor.zip(app.scrolls.area(crate::config::Pane::Rows)) else {
            return;
        };
        let bounds = Rect {
            x: rows.x,
            width: rows.width,
            ..screen
        }
        .intersection(screen);
        let Some(mut area) = super::super::member_links::menu_area(bounds, anchor, desired) else {
            return;
        };
        area.x = anchor
            .x
            .saturating_sub(15)
            .clamp(bounds.x, bounds.right() - area.width);
        area
    } else {
        screen
    };
    if area.height < 5 || area.width < 4 {
        return;
    }
    panel.outer.set(area);
    app.peek_areas
        .set(super::super::app::Overlay::Held, Some(area));
    let look = app.look();
    let title = page.map_or_else(
        || format!(" Held · {} ", panel.want.name),
        |page| {
            format!(
                " {}{} held · {} ",
                page.items.len(),
                if page.more { "+" } else { "" },
                panel.want.name
            )
        },
    );
    for y in area.y..area.bottom() {
        strip::paint_left(
            frame.buffer_mut(),
            Rect {
                y,
                height: 1,
                ..area
            },
            Line::styled(" ".repeat(usize::from(area.width)), look.role(Role::Text)),
        );
    }
    let outline = Outline {
        title: Line::raw(""),
        border: look.role(Role::Dim),
        title_style: look.role(Role::Text),
    };
    outline.paint(area, frame.buffer_mut());
    let inner = outline.inner(area);
    let header = Rect {
        y: area.y,
        height: 1,
        ..inner
    };
    let pointer = anchor
        .filter(|anchor| {
            frame.area().width >= 100 && (area.y == anchor.bottom() || area.bottom() == anchor.y)
        })
        .map(|anchor| (anchor.x + anchor.width / 2).clamp(inner.x, inner.right() - 1));
    let title_x = pointer
        .filter(|_| anchor.is_some_and(|anchor| area.y == anchor.bottom()))
        .map_or(inner.x, |x| x + 1);
    strip::paint_left(
        frame.buffer_mut(),
        Rect {
            x: title_x,
            width: header.right().saturating_sub(title_x),
            ..header
        },
        Line::styled(title, look.role(Role::Text)),
    );
    if let Some(x) = pointer {
        let below = anchor.is_some_and(|anchor| area.y == anchor.bottom());
        strip::paint_left(
            frame.buffer_mut(),
            Rect::new(x, if below { area.y } else { area.bottom() - 1 }, 1, 1),
            Line::styled(if below { "┴" } else { "┬" }, look.role(Role::Dim)),
        );
    }
    let (count, fresh) = status(app, &panel.target);
    let policy = if let Some(receiving) = &panel.receiving {
        let date = member(app, &panel.target)
            .and_then(|(member, _)| member.next_eligible_at_ms.or(member.next_send_at_ms));
        let detail = if receiving.mode == "hold all" || receiving.mode == "urgent only" {
            time(app, receiving.next_change).map(|at| format!(" · changes {at}"))
        } else {
            time(app, date).map(|at| format!(" · eligible {at}"))
        }
        .unwrap_or_default();
        format!(" ◷ {} ← {}{detail}", receiving.mode, receiving.source)
    } else if let Some((member, _)) = member(app, &panel.target) {
        let source = match member.setting_source {
            SettingSource::Default => "default",
            SettingSource::Member => "member setting",
        };
        let mode = match member.mode {
            Mode::Auto => "auto".to_owned(),
            Mode::Interval => format!(
                "batch {}",
                super::super::digest_dashboard::model::human_duration(
                    member.interval_ms.unwrap_or_default()
                ),
            ),
            Mode::Off => "off".to_owned(),
        };
        let next = time(app, member.next_send_at_ms)
            .map(|at| format!(" · due {at}"))
            .unwrap_or_default();
        format!(" ◷ {mode} ← {source}{next}")
    } else {
        " Digest status unavailable".to_owned()
    };
    strip::paint_left(
        frame.buffer_mut(),
        Rect { height: 1, ..inner },
        Line::styled(policy, look.role(Role::Muted)),
    );
    let state = if panel.busy && panel.page.is_some() {
        Some(" Offering delivery…".into())
    } else if !fresh && app.labels.digest_source != DigestLabelRead::Loading {
        let when = time(
            app,
            member(app, &panel.target).and_then(|(member, _)| member.stats_observed_at_ms),
        );
        Some(match (count, when) {
            (Some(count), Some(when)) => format!(" Digest unreadable · {count} held at {when}"),
            _ => " Digest status unavailable".to_owned(),
        })
    } else if app
        .labels
        .digest()
        .is_some_and(|(status, _)| status.global.as_ref().is_some_and(|global| !global.enabled))
    {
        Some(" Digest off · existing holds remain".into())
    } else {
        None
    };
    let first = inner.y + 1 + u16::from(state.is_some());
    if let Some(state) = state {
        strip::paint_left(
            frame.buffer_mut(),
            Rect {
                y: inner.y + 1,
                height: 1,
                ..inner
            },
            Line::styled(state, look.role(Role::Muted)),
        );
    }
    let footer = inner.bottom() - 1;
    let row_count = usize::from(footer.saturating_sub(first));
    let visible_count = items.len().min(row_count);
    let offset = panel
        .offset
        .get()
        .min(panel.selected)
        .max((panel.selected + 1).saturating_sub(visible_count))
        .min(items.len().saturating_sub(visible_count));
    panel.offset.set(offset);
    let mut rows = panel.rows.borrow_mut();
    for (visible, item) in items.iter().skip(offset).take(visible_count).enumerate() {
        let index = offset + visible;
        let rect = Rect {
            y: first + visible as u16,
            height: 1,
            ..inner
        };
        let style = if panel.selected == index {
            look.selection()
        } else {
            look.role(Role::Text)
        };
        let time = time(app, Some(item.at)).unwrap_or_else(|| "—".into());
        let text = format!(" {time}  {}  {}", item.sender, item.preview);
        strip::paint_left(
            frame.buffer_mut(),
            rect,
            Line::styled(
                crate::board::view::fit(&text, usize::from(rect.width)),
                style,
            ),
        );
        rows.push((rect, index));
    }
    if items.is_empty() && first < footer {
        let text = match panel.page.as_ref() {
            None => " Reading held messages…".into(),
            Some(Err(error)) => format!(" Cannot read held messages: {}", single_line(error)),
            Some(Ok(page)) if page.more => {
                " More checklist entries exist beyond this preview.".into()
            }
            Some(Ok(_)) => " No unclaimed held messages remain.".into(),
        };
        strip::paint_left(
            frame.buffer_mut(),
            Rect {
                y: first,
                height: 1,
                ..inner
            },
            Line::styled(text, look.role(Role::Muted)),
        );
    }
    let mut keys = vec![("⏎ Talk", Control::Talk), ("Esc", Control::Close)];
    if fresh && !panel.busy && app.view.as_ref().is_some_and(|view| view.me_id.is_some()) {
        if !items.is_empty() {
            keys.insert(1, ("s Send", Control::Send));
        }
        if !items.is_empty() || page.is_some_and(|page| page.more) {
            keys.insert(keys.len() - 1, ("S Send all", Control::Flush));
        }
    }
    let chips: Vec<_> = keys
        .iter()
        .map(|(label, _)| (*label, look.role(Role::Muted)))
        .collect();
    let hits = strip::paint_chips(
        frame.buffer_mut(),
        Rect {
            y: footer,
            height: 1,
            ..inner
        },
        &chips,
        Align::Left,
    );
    panel.controls.borrow_mut().extend(
        hits.into_iter()
            .zip(keys)
            .filter_map(|(area, (_, key))| Some((area?, key))),
    );
    let hidden = items.len().saturating_sub(offset + visible_count);
    if offset > 0 || hidden > 0 || page.is_some_and(|page| page.more) {
        let hint = format!(
            " {}↑ {}↓{} ",
            offset,
            hidden,
            if page.is_some_and(|page| page.more) {
                "+"
            } else {
                ""
            }
        );
        let used = panel
            .controls
            .borrow()
            .last()
            .map_or(inner.x, |(area, _)| area.right());
        let room = Rect {
            x: used,
            y: footer,
            width: inner.right().saturating_sub(used),
            height: 1,
        };
        strip::paint_right(
            frame.buffer_mut(),
            room,
            Line::styled(hint, look.role(Role::Dim)),
        );
    }
}

#[cfg(test)]
pub(in crate::board) mod tests {
    use super::*;
    use crate::board::app::workspace::tests::{MEMBER, board};
    use ratatui::{
        Terminal,
        backend::TestBackend,
        crossterm::event::{KeyEvent, MouseEvent},
    };

    pub(in crate::board) const SCENES: &[&str] = &[
        "held-loading",
        "held-count",
        "held-hover",
        "held-open",
        "held-unavailable",
        "held-empty",
        "held-sent",
        "held-off",
    ];

    fn fixture(look: crate::look::Look, now: u64, count: u64, stale: bool, off: bool) -> App {
        let mut app = board();
        app.local_zone = Some(jiff::tz::TimeZone::UTC);
        let view = app.view.as_mut().unwrap();
        view.look = look;
        view.home.as_mut().unwrap().workspace.squad_looks.clear();
        app.labels = crate::labels::Supplied::from_document(
            "digest",
            &json!({
                "version":1,"observedAtMs":now,
                "global":{"enabled":!off,"text":if off {"Off"} else {"On"}},
                "members":[{
                    "identityId":MEMBER,"name":"worker",
                    "mode":"interval","intervalMs":300000,"settingSource":"member","settingValue":"5m",
                    "heldCount":count,"statsObservedAtMs":now,"oldestHeldAgeMs":2460000,
                    "nextSendAtMs":if off {None} else {Some(now + 300000)},
                    "timeToSendMs":if off {None} else {Some(300000)},
                    "labels":[]
                }]
            }),
            stale,
        );
        app
    }

    fn paint(app: &App, width: u16) -> Terminal<TestBackend> {
        let mut terminal = Terminal::new(TestBackend::new(width, 36)).unwrap();
        terminal
            .draw(|frame| crate::board::view::render(frame, app))
            .unwrap();
        terminal
    }

    fn seed(app: &mut App, now: u64, count: usize) {
        let want = app.held.panel.as_ref().unwrap().want.clone();
        app.finished_held(Done {
            want,
            page: Ok(Page {
                items: (0..count)
                    .map(|index| Item {
                        request: format!("req_{index}"),
                        at: now.saturating_sub((count - index) as u64 * 60_000),
                        sender: if index == 1 { "gui-1" } else { "lead" }.into(),
                        preview: [
                            "The store interface is ready to rebase.",
                            "I will wait for the header merge.",
                            "Send the CI head when green.",
                        ][index % 3]
                            .into(),
                    })
                    .collect(),
                more: false,
            }),
            notice: None,
            receiving: None,
        });
    }

    pub(in crate::board) fn scene(
        scene: &str,
        look: crate::look::Look,
        now: u64,
        width: u16,
    ) -> App {
        let mut app = fixture(
            look,
            now,
            if scene == "held-count" { 142 } else { 3 },
            scene == "held-unavailable",
            scene == "held-off",
        );
        if scene == "held-loading" {
            app.labels = Default::default();
            app.labels.digest_source = DigestLabelRead::Loading;
            return app;
        }
        paint(&app, width);
        if scene == "held-hover" {
            let area = app.held.hits.borrow().first().unwrap().area;
            app.held_hover((area.x, area.y).into());
        } else if scene != "held-count" {
            let hit = app.held.hits.borrow().first().unwrap().clone();
            assert!(matches!(app.open_held(hit), Effect::Act(Request::Held(_))));
            seed(
                &mut app,
                now,
                match scene {
                    "held-empty" => 0,
                    "held-sent" => 2,
                    _ => 3,
                },
            );
            if scene == "held-sent" {
                app.labels = fixture(look, now, 2, false, false).labels;
                app.finished(Ok("Sent now to worker.".into()));
            }
        }
        app
    }

    #[test]
    fn the_held_panel_follows_the_close_rule() {
        let mut app = scene("held-open", Default::default(), 1_791_600_000_000, 160);
        for close in [
            Event::Key(KeyEvent::new(KeyCode::Esc, KeyModifiers::NONE)),
            Event::Mouse(MouseEvent {
                kind: MouseEventKind::Down(MouseButton::Left),
                column: 0,
                row: 0,
                modifiers: KeyModifiers::NONE,
            }),
        ] {
            let painted = paint(&app, 160);
            let area = app.held.panel.as_ref().unwrap().outer.get();
            let list = app.scrolls.area(crate::config::Pane::Rows).unwrap();
            let held = app.held.hits.borrow().first().unwrap().area;
            let buffer = painted.backend().buffer();
            assert!(!area.is_empty() && area.right() <= list.right());
            assert_eq!(
                buffer[(held.x + held.width / 2, held.bottom())].symbol(),
                "┴"
            );
            assert_eq!(buffer[(list.right() - 1, held.y)].symbol(), " ");
            app.held_event(&Event::Mouse(MouseEvent {
                kind: MouseEventKind::Moved,
                column: 0,
                row: 0,
                modifiers: KeyModifiers::NONE,
            }));
            assert!(app.held.panel.is_some());
            match close {
                Event::Key(key) => {
                    app.key(key);
                }
                Event::Mouse(mouse) => {
                    app.mouse(mouse, Instant::now());
                }
                _ => unreachable!(),
            }
            assert!(app.held.panel.is_none());
            paint(&app, 160);
            let area = app.held.hits.borrow().first().unwrap().area;
            let effect = app.mouse(
                MouseEvent {
                    kind: MouseEventKind::Down(MouseButton::Left),
                    column: area.x,
                    row: area.y,
                    modifiers: KeyModifiers::NONE,
                },
                Instant::now(),
            );
            assert!(matches!(
                effect,
                Effect::Act(Request::Held(Want {
                    operation: Operation::Read,
                    ..
                }))
            ));
            seed(&mut app, 1_791_600_000_000, 3);
        }
    }

    #[test]
    fn only_a_current_readable_panel_can_offer_the_selected_request_or_batch() {
        let now = 1_791_600_000_000;
        let mut app = scene("held-open", Default::default(), now, 88);
        let down = KeyEvent::new(KeyCode::Down, KeyModifiers::NONE);
        let send = KeyEvent::new(KeyCode::Char('s'), KeyModifiers::NONE);
        let flush = KeyEvent::new(KeyCode::Char('S'), KeyModifiers::SHIFT);
        app.key(down);
        assert!(
            matches!(app.key(send), Effect::Act(Request::Held(Want { operation: Operation::Send(id), .. })) if id == "req_1")
        );
        assert_eq!(app.key(flush), Effect::None);
        seed(&mut app, now, 1);
        assert!(matches!(
            app.key(flush),
            Effect::Act(Request::Held(Want {
                operation: Operation::Flush,
                ..
            }))
        ));
        let mut stale = scene("held-unavailable", Default::default(), now, 88);
        assert_eq!(stale.key(send), Effect::None);
        assert_eq!(stale.key(flush), Effect::None);
    }

    #[test]
    fn held_is_blank_and_inert_without_a_digest_source() {
        let mut app = board();
        app.labels.digest_source = DigestLabelRead::initial(&["other".into()]);
        let terminal = paint(&app, 160);
        let buffer = terminal.backend().buffer();
        let (x, _) = (0..buffer.area.height)
            .find_map(|y| {
                (0..buffer.area.width - 4)
                    .find(|&x| {
                        (0..4)
                            .map(|col| buffer[(x + col, y)].symbol())
                            .eq(["H", "E", "L", "D"])
                    })
                    .map(|x| (x, y))
            })
            .expect("the HELD heading is painted");
        let member_y = app
            .hits
            .borrow()
            .iter()
            .find(|hit| {
                hit.row().is_some_and(|index| {
                    Some(&app.workspace_rows()[index].target) == app.workspace.selected.as_ref()
                })
            })
            .unwrap()
            .y;
        assert!((x..x + 5).all(|col| buffer[(col, member_y)].symbol() == " "));
        assert!(app.held.hits.borrow().is_empty());
        assert!(!selected(&app));
        assert!(!app.held_hover((x, member_y).into()));
        assert!(hover_hint(&app).is_none());
        assert!(app.held_click((x, member_y).into()).is_none());
        assert_eq!(
            app.key(KeyEvent::new(KeyCode::Char('h'), KeyModifiers::NONE)),
            Effect::None
        );
        assert!(app.held.panel.is_none());
    }
}
