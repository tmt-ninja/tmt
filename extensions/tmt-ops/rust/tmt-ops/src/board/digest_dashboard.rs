//! Existing-data Digest view. Acquisition, effects, scrolls and terminal diffing
//! remain with their existing owners; this module projects already-held values.
mod allowance;
mod details;
mod metrics;
pub(in crate::board) mod model;
mod render;
mod summary;
pub(in crate::board) use allowance::Scroll as AllowanceScroll;
pub(in crate::board) use details::Basis as EstimateBasis;
pub(in crate::board) use render::open_basis;
mod table;

pub(super) fn paint_activity_summary(
    frame: &mut ratatui::Frame,
    app: &App,
    area: ratatui::layout::Rect,
) -> ratatui::layout::Rect {
    use ratatui::layout::Rect;
    let band_height = summary::height(app, area.width, area.height);
    summary::paint(
        frame,
        app,
        Rect {
            height: band_height,
            ..area
        },
    );
    let mut body = Rect::new(
        area.x,
        area.y + band_height,
        area.width,
        area.height - band_height,
    );
    let budget = allowance::budget_height(app, body.width, body.height.saturating_sub(10));
    allowance::paint_budgets(
        frame,
        app,
        Rect {
            height: budget,
            ..body
        },
    );
    body.y += budget;
    body.height -= budget;
    body
}

pub(super) fn paint_activity_agents(
    frame: &mut ratatui::Frame,
    app: &App,
    area: ratatui::layout::Rect,
) {
    table::paint(frame, app, area);
}

pub(super) fn activity_visible_rows(app: &App) -> Vec<usize> {
    table::active_rows(app, &app.workspace_rows())
}

fn paint_grid(
    frame: &mut ratatui::Frame,
    app: &crate::board::app::App,
    area: ratatui::layout::Rect,
    draw: impl FnOnce(&mut tmt_tui::components::design_system::CellGrid),
) {
    use tmt_tui::components::{design_system as ds, design_system_ratatui};
    let mut grid = ds::CellGrid::new(ds::Size {
        width: area.width,
        height: area.height,
    });
    draw(&mut grid);
    design_system_ratatui::paint(
        &grid,
        area,
        frame.buffer_mut(),
        &app.look().theme,
        app.look().depth,
    );
}

use crate::board::{
    app::App,
    usage_report::Report,
    workspace::{OpsTarget, OpsTreeRow, OpsVisibility, observe::OpsWorkspaceSnapshot},
};
use crate::labels::digest::SavingsSummary;
use std::{
    rc::{self, Rc},
    sync::{self, Arc},
};

#[derive(Default)]
pub(in crate::board) struct Cache {
    held: Option<(Key, Projection)>,
    savings: Option<(SavingsKey, Rc<SavingsSummary>)>,
    held_text: Option<(SavingsKey, Rc<str>)>,
    chart: Option<Chart>,
}

struct Chart {
    key: SavingsKey,
    report: Option<Arc<Report>>,
    points: Rc<[summary::Bucket]>,
}

/// The admitted rows' saved sum is one read of one status; the projection key leaves labels out
/// so supplier text stays live, so the sum keys on the held status itself. Weak pointers name
/// the status and rows without keeping a replaced generation alive, and its address taken.
struct SavingsKey {
    status: Option<(sync::Weak<crate::labels::digest::Status>, bool)>,
    rows: rc::Weak<[OpsTreeRow]>,
    window: crate::config::DigestWindow,
}

impl SavingsKey {
    fn of(app: &App, rows: &Rc<[OpsTreeRow]>) -> Self {
        Self {
            status: app
                .labels
                .digest_held()
                .map(|(status, stale)| (Arc::downgrade(status), stale)),
            rows: Rc::downgrade(rows),
            window: app.digest_window(),
        }
    }

    fn matches(&self, other: &Self) -> bool {
        self.window == other.window
            && rc::Weak::ptr_eq(&self.rows, &other.rows)
            && match (&self.status, &other.status) {
                (Some((a, stale)), Some((b, now))) => sync::Weak::ptr_eq(a, b) && stale == now,
                (None, None) => true,
                _ => false,
            }
    }
}

#[derive(Clone)]
struct Projection {
    rows: Rc<[OpsTreeRow]>,
    exchanges: Rc<[crate::board::exchange_matrix::ExchangeParticipant]>,
}

struct Key {
    query: String,
    visibility: OpsVisibility,
    range: crate::config::TokRange,
    report: Option<Arc<Report>>,
}

impl Key {
    fn matches(&self, other: &Self) -> bool {
        self.query == other.query
            && self.visibility == other.visibility
            && self.range == other.range
            && match (&self.report, &other.report) {
                (Some(a), Some(b)) => Arc::ptr_eq(a, b),
                (None, None) => true,
                _ => false,
            }
    }
}

impl Cache {
    pub fn clear(&mut self) {
        self.held = None;
        self.savings = None;
        self.chart = None;
    }

    /// Holds the projection `build` makes for `key`. The stale one is released first: it pins
    /// the previous usage report through its key, and rows plus ranking are built while the
    /// new report is held, so keeping it would put both generations on the heap at once.
    fn rebuild(&mut self, key: Key, build: impl FnOnce() -> Projection) -> Projection {
        self.held = None;
        let projection = build();
        self.held.insert((key, projection.clone())).1.clone()
    }
}

/// Cursor changes reuse admitted facts. Snapshot/preferences reconciliation
/// invalidates them; an immutable usage receipt also changes the key.
fn projection(app: &App, snapshot: &OpsWorkspaceSnapshot) -> Projection {
    let key = Key {
        query: app.workspace.query.clone(),
        visibility: app.workspace.visibility.clone(),
        range: app.digest_range(),
        report: app.usage_report.retained_report(app.digest_range()),
    };
    let mut cache = app.digest_rows.borrow_mut();
    if let Some((old, held)) = &cache.held
        && old.matches(&key)
    {
        return held.clone();
    }
    cache.rebuild(key, || {
        let rows: Rc<[OpsTreeRow]> = projected_rows(app, snapshot, None).into();
        let exchanges = crate::board::exchange_matrix::by_traffic(
            rows.iter()
                .filter_map(|row| {
                    Some(crate::board::exchange_matrix::ExchangeParticipant {
                        id: metrics::id(row)?.into(),
                        name: row.title.clone(),
                    })
                })
                .collect(),
            metrics::report(app).and_then(|report| report.exchange.as_ref()),
        )
        .into();
        Projection { rows, exchanges }
    })
}

pub(in crate::board) fn rows(app: &App, snapshot: &OpsWorkspaceSnapshot) -> Rc<[OpsTreeRow]> {
    let canonical = projection(app, snapshot).rows;
    // An explicit noncanonical membership keeps the pre-existing occurrence's
    // scoped state, action target and existing ordering tie-breaks. The cached
    // canonical projection stays unchanged when that explicit selection ends.
    if let Some(selected @ OpsTarget::Member { identity_id, .. }) = app.workspace.selected.as_ref()
        && canonical.iter().any(|row| matches!(&row.target,
            OpsTarget::Member { identity_id: id, .. } if id == identity_id && &row.target != selected))
    {
        return projected_rows(app, snapshot, Some(selected)).into();
    }
    canonical
}

/// The saved sum over the admitted rows, shared by the summary tiles, Details for `all` and the
/// table's `all` row.
pub(super) fn chart_buckets(app: &App) -> Rc<[summary::Bucket]> {
    let Some(snapshot) = app.workspace_snapshot() else {
        return Rc::from([]);
    };
    let rows = projection(app, snapshot).rows;
    let key = SavingsKey::of(app, &rows);
    let report = app.usage_report.retained_report(app.digest_range());
    let mut cache = app.digest_rows.borrow_mut();
    if let Some(Chart {
        key: held,
        report: old,
        points,
    }) = &cache.chart
        && held.matches(&key)
        && match (old, &report) {
            (Some(a), Some(b)) => Arc::ptr_eq(a, b),
            (None, None) => true,
            _ => false,
        }
    {
        return points.clone();
    }
    cache.chart = None;
    let ids = rows.iter().filter_map(metrics::id).collect::<Vec<_>>();
    let points: Rc<[summary::Bucket]> = summary::capture_buckets(app, &ids).into();
    cache.chart = Some(Chart {
        key,
        report,
        points: points.clone(),
    });
    points
}

pub(super) fn savings(app: &App) -> Rc<SavingsSummary> {
    let Some(snapshot) = app.workspace_snapshot() else {
        return Rc::new(metrics::savings(app, &[]));
    };
    let rows = projection(app, snapshot).rows;
    let key = SavingsKey::of(app, &rows);
    let mut cache = app.digest_rows.borrow_mut();
    if let Some((held, summary)) = &cache.savings
        && held.matches(&key)
    {
        return summary.clone();
    }
    let ids: Vec<_> = rows.iter().filter_map(metrics::id).collect();
    let summary = Rc::new(metrics::savings(app, &ids));
    cache.savings.insert((key, summary)).1.clone()
}

fn exchange_participants(app: &App) -> Rc<[crate::board::exchange_matrix::ExchangeParticipant]> {
    app.workspace_snapshot().map_or_else(
        || Rc::from([]),
        |snapshot| projection(app, snapshot).exchanges,
    )
}

/// Session scope uses exactly the admitted Digest identities, including its
/// current search, while saved hiding remains an Agents/Overview preference.
/// The status row and Details for `all` share one count per held status and row set.
pub(super) fn held_text(app: &crate::board::app::App) -> Rc<str> {
    let rows = app.workspace_rows();
    let key = SavingsKey::of(app, &rows);
    let mut cache = app.digest_rows.borrow_mut();
    if let Some((held, text)) = &cache.held_text
        && held.matches(&key)
    {
        return text.clone();
    }
    let identities = rows
        .iter()
        .filter_map(|row| match &row.target {
            crate::board::workspace::OpsTarget::Member { identity_id, .. } => {
                Some(identity_id.as_str())
            }
            _ => None,
        })
        .collect();
    let text = Rc::from(model::held_text(&app.labels, Some(&identities)));
    cache.held_text.insert((key, text)).1.clone()
}
pub(super) use render::{details_clock_mark, render};

#[cfg(test)]
pub(in crate::board) mod tests;

/// Table ordering and its aggregate target share the same UUID projection used
/// by input. A paint-only sort cannot silently change the action recipient.
fn projected_rows(
    app: &crate::board::app::App,
    snapshot: &crate::board::workspace::observe::OpsWorkspaceSnapshot,
    preferred: Option<&OpsTarget>,
) -> Vec<crate::board::workspace::OpsTreeRow> {
    use crate::board::{
        usage_report::View,
        workspace::{self, OpsTarget, OpsTreeRow},
    };
    let mut rows = workspace::admitted_identity_rows(
        snapshot,
        &app.workspace.query,
        preferred,
        &workspace::OpsVisibility {
            scope: app.workspace.visibility.scope.clone(),
            reveal_hidden: true,
        },
        |_| true,
    );
    let report = match app.usage_report.view_for(app.digest_range()) {
        View::Report(report) => Some(report),
        _ => None,
    };
    for row in &mut rows {
        if let OpsTarget::Member { identity_id, .. } = &row.target {
            row.usage = report
                .and_then(|report| report.seat(identity_id))
                .and_then(|seat| seat.observed_total());
        }
    }
    rows.sort_by(|a, b| {
        b.usage
            .cmp(&a.usage)
            .then_with(|| a.title.cmp(&b.title))
            .then_with(|| a.target.cmp(&b.target))
    });
    let count = rows.len();
    rows.insert(
        0,
        OpsTreeRow {
            target: OpsTarget::DigestAll,
            title: "all".into(),
            depth: 0,
            lead: false,
            state: None,
            presence: None,
            usage: None,
            activity: None,
            count: Some(count),
            observation: snapshot.roster.observation,
        },
    );
    rows
}
