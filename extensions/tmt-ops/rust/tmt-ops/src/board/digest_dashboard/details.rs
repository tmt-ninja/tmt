//! Selected-agent totals and delivery, with full provenance behind Estimate basis.
use super::{metrics, model};
use crate::board::app::{App, Effect, Request};
use ratatui::{Frame, crossterm::event::Event, layout::Rect};
use serde_json::{Value, json};
use std::{collections::BTreeMap, sync::OnceLock};
use tmt_tui::{
    binding::{Schema, Schemas, Scopes, Sources},
    components::{
        ScrollState,
        surface::{self, ModalSurface, RenderStyle},
    },
};

pub(super) const METHOD: &str =
    "Method: saved = context each message would have reread if delivered alone";

/// The selected row and the identities it stands for.
struct Selection<'a> {
    ids: Vec<&'a str>,
    id: Option<&'a str>,
}

fn selection<'a>(
    rows: &'a [crate::board::workspace::OpsTreeRow],
    app: &App,
    row: Option<&'a Value>,
) -> Selection<'a> {
    let selected = rows
        .iter()
        .find(|row| Some(&row.target) == app.workspace.selected.as_ref());
    Selection {
        ids: selected.map_or_else(Vec::new, |row| metrics::identities(row, rows)),
        id: row.and_then(|row| row["id"].as_str()),
    }
}

fn zone(app: &App) -> jiff::tz::TimeZone {
    app.local_zone.clone().unwrap_or(jiff::tz::TimeZone::UTC)
}

pub(super) fn evidence(app: &App, now_ms: u64, row: Option<&Value>) -> Vec<String> {
    let rows = app.workspace_rows();
    let selected = selection(&rows, app, row);
    let report = metrics::report(app);
    let zone = zone(app);
    let mut text = Vec::new();
    if let Some(price) = metrics::input_price(app, report, &selected.ids) {
        text.push(format!(
            "Observed input at list price: {} · not a bill",
            crate::board::savings::usd_text(price)
        ));
    }
    if let Some((_, covered, total)) =
        crate::board::usage_report::valuation::partial_input_price(app, report, &selected.ids)
        && covered < total
    {
        text.push(format!(
            "Price estimate coverage: {covered} of {total} member-hours"
        ));
    }
    if let Some(id) = selected.id {
        if let Some(member) = app
            .labels
            .digest()
            .and_then(|(status, _)| status.members.get(id))
        {
            text.extend(model::evidence(member));
        }
        if let Some(seat) = report.and_then(|report| report.seat(id)) {
            text.push(format!(
                "Usage coverage: {}% of {}{}",
                seat.covered_ms.saturating_mul(100) / seat.window_ms.max(1),
                app.digest_range().argument(),
                if seat.complete {
                    " · complete"
                } else {
                    " · partial"
                }
            ));
            let timestamp = |ms: u64, format: &str| {
                i64::try_from(ms)
                    .ok()
                    .and_then(|ms| jiff::Timestamp::from_millisecond(ms).ok())
                    .map_or("unknown".into(), |at| {
                        at.to_zoned(zone.clone()).strftime(format).to_string()
                    })
            };
            text.push(format!(
                "Usage window: {}–{}",
                timestamp(seat.from_ms, "%m-%d %H:%M"),
                timestamp(seat.to_ms, "%m-%d %H:%M")
            ));
            text.push(format!(
                "Usage observed: {}",
                model::observation_time(Some(seat.observed_at_ms), now_ms, &zone)
            ));
            if seat.series.iter().any(|point| !point.complete) {
                text.push("Hourly activity is partial; fills show observed lower bounds".into());
            }
            if let Some(point) = report.and_then(|report| metrics::busiest(report, id)) {
                text.push(format!(
                    "Busiest hour: {}–{} · {}{} TOK",
                    timestamp(point.from_ms, "%H:%M"),
                    timestamp(point.to_ms, "%H:%M"),
                    if point.complete { "" } else { "≥" },
                    crate::source::tokens(u128::from(point.tokens))
                ));
            }
        } else if let Some(unavailable) = report.and_then(|report| {
            report
                .unavailable
                .iter()
                .find(|row| row.who.id.as_deref() == Some(id))
        }) {
            text.push(format!("Usage unavailable: {}", unavailable.reason));
        }
    }
    if let Some(report) = report {
        if selected.id.is_none() {
            text.push(format!(
                "Latest usage observed: {}",
                model::observation_time(Some(report.observed_at_ms), now_ms, &zone)
            ));
            text.push("Totals combine matching source windows only".into());
        }
        text.extend(
            report
                .warnings
                .iter()
                .map(|warning| format!("{}: {}", warning.section, warning.message)),
        );
    }
    if let Some((status, _)) = app.labels.digest() {
        text.push(format!(
            "Status observed: {}",
            model::observation_time(Some(status.observed_at_ms), now_ms, &zone)
        ));
        text.extend(model::pricing_details(status, now_ms));
    }
    text.extend(super::allowance::budget_details(app, now_ms));
    text.push(METHOD.into());
    text
}

/// The distinct price-table source addresses, in table order: what `y` copies.
pub(super) fn links(app: &App) -> Vec<String> {
    let mut links: Vec<String> = Vec::new();
    for model in app
        .labels
        .digest()
        .and_then(|(status, _)| status.pricing.as_ref())
        .into_iter()
        .flat_map(|pricing| &pricing.models)
    {
        if !links.contains(&model.source) {
            links.push(model.source.clone());
        }
    }
    for source in super::allowance::budget_sources(app, crate::status::now_ms()) {
        if !links.contains(&source) {
            links.push(source);
        }
    }
    links
}

const FILE: &str = "digest.estimate-basis.xml";
const MARKUP: &str = r#"<tmt-view version="1"><tmt-modal id="estimate-basis" title="Estimate basis · Evidence" placement="body"><tmt-scroll id="estimate-basis-body"><tmt-repeat each="$.lines" as="line"><tmt-text bind="line.text" token="text" wrap="true"/></tmt-repeat></tmt-scroll><tmt-text slot="footer" token="muted" bind="$.footer"/></tmt-modal></tmt-view>"#;
const FOOTER: &str = "↑↓ scroll · y copy links · Esc close";
struct Data;
impl Sources for Data {
    type Source = ();
    fn compile(&self, _: &str, _: &str, _: &Schemas<'_>) -> Result<(), String> {
        Err("the estimate basis has no field sources".into())
    }
    fn resolve(&self, _: &(), _: &Scopes<'_>) -> Result<Option<String>, String> {
        Err("the estimate basis has no field sources".into())
    }
}
fn template() -> &'static surface::Template<()> {
    static TEMPLATE: OnceLock<surface::Template<()>> = OnceLock::new();
    TEMPLATE.get_or_init(|| {
        let parsed = tmt_tui::parse(FILE, MARKUP).expect("embedded estimate basis markup");
        let schema = Schema::Object(BTreeMap::from([
            (
                "lines".into(),
                Schema::Collection(Box::new(Schema::Object(BTreeMap::from([(
                    "text".into(),
                    Schema::Scalar,
                )])))),
            ),
            ("footer".into(), Schema::Scalar),
        ]));
        surface::compile(FILE, &parsed, &schema, &Data).expect("embedded estimate basis schema")
    })
}

/// The read-only Estimate basis modal over the held Evidence lines of the selected row.
#[derive(Default)]
pub(in crate::board) struct Basis {
    scroll: ScrollState,
    scene: Option<(Value, ModalSurface)>,
}

impl Basis {
    pub fn input(&mut self, event: &Event) {
        if self.scroll.viewport().height > 0 {
            self.scroll.input(event);
        }
    }

    pub fn invalidate(&mut self) {
        self.scroll
            .update(Rect::default(), self.scroll.content(), None);
    }

    /// The wrapped text admitted to the last modal viewport, for clock-only repaints.
    pub fn clock_mark(&self, app: &App, now: u64) -> String {
        let area = self.scroll.viewport();
        if area.height == 0 {
            return String::new();
        }
        evidence(app, now, app.selected_row())
            .into_iter()
            .flat_map(|line| crate::board::notes::wrap(&line, usize::from(area.width)))
            .skip(self.scroll.offset())
            .take(usize::from(area.height))
            .collect::<Vec<_>>()
            .join("\n")
    }

    pub fn render(&mut self, frame: &mut Frame, app: &App, body: Rect) {
        let lines = evidence(app, crate::status::now_ms(), app.selected_row());
        let value = json!({
            "lines": lines.into_iter().map(|text| json!({"text": text})).collect::<Vec<_>>(),
            "footer": FOOTER,
        });
        if self.scene.as_ref().is_none_or(|(old, _)| old != &value) {
            self.scene = Some((
                value.clone(),
                template()
                    .materialize(FILE, &value, &Data)
                    .expect("typed estimate basis"),
            ));
        }
        let look = app.look();
        let outer = surface::render(
            &self.scene.as_ref().unwrap().1,
            &mut self.scroll,
            body,
            frame.buffer_mut(),
            RenderStyle {
                theme: &look.theme,
                depth: look.depth,
            },
            |role| look.role(role),
        )
        .expect("admitted estimate basis surface")
        .areas
        .outer;
        app.peek_areas
            .set(crate::board::app::Overlay::EstimateBasis, Some(outer));
        if self.scroll.viewport().height > 0 {
            app.frame_clocks
                .borrow_mut()
                .push(crate::board::view::ClockSurface::EstimateBasis);
        }
    }
}

impl App {
    /// Opens the Estimate basis modal over the selected row's Evidence.
    pub(in crate::board) fn open_estimate_basis(&mut self) -> Effect {
        self.estimate_basis = Some(Default::default());
        self.invalidate_frame_geometry();
        Effect::None
    }

    /// Esc or q closes; `y` copies the price-table sources; other input scrolls.
    pub(in crate::board) fn estimate_basis_event(&mut self, event: &Event) -> Option<Effect> {
        use ratatui::crossterm::event::KeyCode;
        let Event::Key(key) = event else {
            self.estimate_basis.as_ref()?.borrow_mut().input(event);
            return Some(Effect::None);
        };
        match key.code {
            KeyCode::Esc | KeyCode::Char('q') => {
                self.estimate_basis = None;
                self.invalidate_frame_geometry();
                Some(Effect::None)
            }
            KeyCode::Char('y') if key.modifiers.is_empty() => {
                let links = links(self);
                if links.is_empty() {
                    return Some(self.say("Digest reported no price sources to copy."));
                }
                Some(Effect::Act(Request::Copy {
                    text: links.join("\n"),
                    program: self.view.as_ref().and_then(|view| view.clipboard.clone()),
                    feedback: crate::board::app::CopyFeedback::Destination,
                }))
            }
            _ => {
                self.estimate_basis.as_ref()?.borrow_mut().input(event);
                Some(Effect::None)
            }
        }
    }
}
