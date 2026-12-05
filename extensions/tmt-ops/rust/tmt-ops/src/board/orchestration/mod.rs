//! Orchestration owns held public observations and local view state; Core owns every policy.
pub(in crate::board) mod context;
mod input;
mod load;
mod model;
pub(super) mod plan_form;
pub(in crate::board) mod route_matrix;
pub(super) mod surface;
#[cfg(test)]
pub(in crate::board) mod tests;
pub(in crate::board) mod why;
pub(in crate::board) mod write;
pub(in crate::board) use input::Control;
pub(in crate::board) use load::{Observation, Read};
pub(in crate::board) use model::{Overview, field_value};
use model::{Query, Snapshot};
use std::sync::Arc;

/// The Activity areas that take focus, in Tab order. The context panel is never focused.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub(in crate::board) enum Section {
    /// The usage chart band.
    Chart,
    /// Agents by TOK.
    #[default]
    Agents,
    /// Who can talk to whom.
    Matrix,
    /// The bottom deck: Rules, Jobs or the Digest owner, one page at a time.
    Deck,
}
impl Section {
    pub(in crate::board) const ORDER: [Section; 4] = [
        Section::Chart,
        Section::Agents,
        Section::Matrix,
        Section::Deck,
    ];
}
/// One row of the Rules page.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(in crate::board) enum RuleRow {
    /// A rule, by its index in the observed plans.
    Plan(usize),
    /// The folded row for this many ended one-off rules.
    Ended(usize),
}
/// The deck's pages, switched with `[` and `]`.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub(in crate::board) enum DeckPage {
    #[default]
    Rules,
    Jobs,
    Owner,
}
impl DeckPage {
    pub(in crate::board) const ORDER: [DeckPage; 3] =
        [DeckPage::Rules, DeckPage::Jobs, DeckPage::Owner];
    pub(in crate::board) fn title(self) -> &'static str {
        match self {
            DeckPage::Rules => "Rules",
            DeckPage::Jobs => "Jobs",
            DeckPage::Owner => "Owner",
        }
    }
}
pub(in crate::board) struct State {
    pub query: Query,
    pub section: Section,
    /// The selected job, by Core's job UUID.
    pub job: Option<String>,
    /// The selected job's full message, read when it was selected: (job UUID, message).
    pub job_message: Option<(String, String)>,
    pub follow_now: bool,
    pub selected: Option<String>,
    /// The matrix column: the recipient of the selected route.
    pub target: Option<String>,
    pub matrix: route_matrix::Selection,
    /// The Activity area shown full screen, other than the matrix, which has its own (#7256).
    pub zoom: Option<Section>,
    /// The last journal read, for the member it was read for.
    /// The Why dialog, while open.
    pub form: Option<Box<plan_form::Form>>,
    pub job_text: Option<super::activity_tab::JobText>,
    pub why: Option<std::cell::RefCell<why::Why>>,
    pub plan_selection: Option<String>,
    /// The chart bar ←→ picked; none follows the latest bar.
    pub bar: Option<usize>,
    /// How many bars the last chart paint drew at its width, for ←→ to stop at the ends.
    pub chart_bars: std::cell::Cell<usize>,
    cursor: Option<u64>,
    pub hits: std::cell::RefCell<Vec<(ratatui::layout::Rect, input::Control)>>,
    /// The last paint was too small to show the tab: its footer then offers moves only.
    pub enlarge: std::cell::Cell<bool>,
    report: Option<(Query, Arc<Snapshot>)>,
    pub failure: Option<String>,
    pub unavailable: bool,
    /// What the last time step could not do (`no earlier change`), shown until the next step.
    pub note: Option<String>,
    /// A step past the held range: the one read it asked for, and what to keep if it finds nothing.
    edge: Option<Edge>,
    /// The deck page shown under the context panel.
    pub deck: DeckPage,
    /// Rules: the "N ended" row is selected instead of a rule.
    pub on_ended: bool,
    /// Rules: ended one-off rules are listed under their row.
    pub ended_open: bool,
    /// The selected open suggestion card.
    pub owner_card: usize,
    /// The card whose reviewed change is being applied: (card id, Core's normalized mutation).
    pub owner_pending: Option<(String, serde_json::Value)>,
}
/// A step that reads the neighbouring range: its direction, the instant it started from and the
/// observation to restore when that range holds no further change.
struct Edge {
    later: bool,
    from_ms: u64,
    /// Whether the view followed now before the step, restored when nothing changes there.
    follow_now: bool,
    prior: Option<(Query, Arc<Snapshot>)>,
}
/// Every instant where the effective policy may change: interval bounds and next changes.
fn boundaries(snapshot: &Snapshot) -> Vec<u64> {
    let mut at: Vec<u64> = snapshot
        .document
        .timeline
        .iter()
        .flat_map(|interval| [interval.start_ms, interval.end_ms])
        .chain(
            snapshot
                .document
                .members
                .iter()
                .filter_map(|member| member.next_change_at_ms),
        )
        .collect();
    at.sort_unstable();
    at.dedup();
    at
}
fn beyond(boundaries: &[u64], from: u64, later: bool) -> Option<u64> {
    if later {
        boundaries.iter().copied().find(|at| *at > from)
    } else {
        boundaries.iter().copied().rev().find(|at| *at < from)
    }
}
impl Default for State {
    fn default() -> Self {
        Self {
            query: Query::default(),
            section: Section::default(),
            job: None,
            job_message: None,
            follow_now: true,
            selected: None,
            target: None,
            matrix: Default::default(),
            zoom: None,
            why: None,
            form: None,
            job_text: None,
            plan_selection: None,
            bar: None,
            chart_bars: Default::default(),
            report: None,
            failure: None,
            unavailable: false,
            note: None,
            edge: None,
            cursor: None,
            hits: Default::default(),
            enlarge: Default::default(),
            deck: DeckPage::default(),
            on_ended: false,
            ended_open: false,
            owner_card: 0,
            owner_pending: None,
        }
    }
}
impl State {
    /// The picked chart bar within `count` drawn bars; the latest when none is picked.
    pub(in crate::board) fn selected_bar(&self, count: usize) -> Option<usize> {
        let last = count.checked_sub(1)?;
        Some(self.bar.map_or(last, |bar| bar.min(last)))
    }
    pub fn read(&self) -> Read {
        Read {
            query: self.query.clone(),
            cursor: self.cursor,
            follow_now: self.follow_now,
        }
    }
    pub fn observe_cursor(&mut self, cursor: Option<u64>) {
        self.cursor = cursor;
    }
    pub fn invalidate(&self) {
        self.hits.borrow_mut().clear();
    }
    /// The selected job's row, when Core lists it.
    pub fn delivery_tag(&self, id: &str) -> Option<String> {
        let member = self
            .snapshot()?
            .document
            .members
            .iter()
            .find(|member| member.identity_id == id)?;
        let effective = &member.effective;
        if effective.state.source.kind == "focus" || effective.receiving.source.kind == "focus" {
            return Some("focus".into());
        }
        (effective.receiving.source.kind == "plan").then(|| match &effective.receiving.value {
            Some(model::Receiving::Batch { interval_ms }) if interval_ms % 60_000 == 0 => {
                format!("◷ {}m", interval_ms / 60_000)
            }
            Some(receiving) => receiving.label(),
            None => "—".into(),
        })
    }

    pub fn selected_job(&self) -> Option<&crate::cron_service::rows::JobRow> {
        let id = self.job.as_ref()?;
        self.snapshot()?
            .jobs
            .listed()?
            .rows
            .iter()
            .find(|job| &job.job_id == id)
    }
    /// The Rules page rows: live rules by priority, the "N ended" row, and the ended rules
    /// while that row is open.
    pub fn rule_rows(&self) -> Vec<RuleRow> {
        let Some(snapshot) = self.snapshot() else {
            return Vec::new();
        };
        let at = snapshot.document.at_ms;
        let (ended, live): (Vec<_>, Vec<_>) = snapshot
            .plans_in_priority_order()
            .into_iter()
            .partition(|(_, plan)| plan.ended(at));
        let mut rows: Vec<RuleRow> = live
            .iter()
            .map(|(index, _)| RuleRow::Plan(*index))
            .collect();
        if !ended.is_empty() {
            rows.push(RuleRow::Ended(ended.len()));
            if self.ended_open {
                rows.extend(ended.iter().map(|(index, _)| RuleRow::Plan(*index)));
            }
        }
        rows
    }
    /// The selected Rules row.
    pub fn selected_rule_row(&self) -> Option<RuleRow> {
        let rows = self.rule_rows();
        if self.on_ended {
            return rows
                .into_iter()
                .find(|row| matches!(row, RuleRow::Ended(_)));
        }
        let plans = &self.snapshot()?.plan_rows;
        rows.into_iter().find(|row| match row {
            RuleRow::Plan(index) => {
                plans.get(*index).map(|plan| &plan.id) == self.plan_selection.as_ref()
            }
            RuleRow::Ended(_) => false,
        })
    }
    /// The plan selected in the plans list; none while the "N ended" row is selected.
    pub fn selected_plan(&self) -> Option<&model::PlanRow> {
        if self.on_ended {
            return None;
        }
        let id = self.plan_selection.as_ref()?;
        self.snapshot()?.plan_rows.iter().find(|p| &p.id == id)
    }
    /// The focused area. Every area exists; whether it is drawn is the layout's question.
    pub fn focus(&self) -> Section {
        self.section
    }
    /// Whether the deck is focused on `page`.
    pub fn on_page(&self, page: DeckPage) -> bool {
        self.section == Section::Deck && self.deck == page
    }
    /// The deck pages Core can fill: Jobs only when the job list is reported.
    pub fn deck_pages(&self) -> Vec<DeckPage> {
        DeckPage::ORDER
            .into_iter()
            .filter(|page| {
                *page != DeckPage::Jobs
                    || self
                        .snapshot()
                        .is_some_and(|s| !matches!(s.jobs, model::Jobs::Unavailable))
            })
            .collect()
    }
    /// `[` or `]`: the previous or next deck page, stopping at the ends.
    pub fn turn_deck(&mut self, later: bool) -> bool {
        let pages = self.deck_pages();
        let at = pages
            .iter()
            .position(|page| *page == self.deck)
            .unwrap_or(0);
        let next = if later {
            (at + 1).min(pages.len().saturating_sub(1))
        } else {
            at.saturating_sub(1)
        };
        let Some(page) = pages.get(next).copied() else {
            return false;
        };
        let moved = page != self.deck;
        self.deck = page;
        moved
    }
    pub fn snapshot(&self) -> Option<&Snapshot> {
        self.report
            .as_ref()
            .filter(|(query, _)| query == &self.query)
            .map(|(_, report)| report.as_ref())
    }
    /// What the selected matrix cell offers: (a blocked route to allow once, a held pair to
    /// release). Both are false without a reported route matrix or in the plans list.
    pub fn selected_pair_is_held(&self) -> bool {
        self.snapshot()
            .and_then(|snapshot| {
                snapshot
                    .sending
                    .pair(self.selected.as_deref()?, self.target.as_deref()?)
            })
            .is_some_and(|pair| pair.held)
    }

    pub fn apply(&mut self, read: Read, observation: Observation) {
        if read != self.read() {
            return;
        }
        match observation {
            Observation::Ready(snapshot) => {
                if self.selected.as_ref().is_none_or(|id| {
                    !snapshot
                        .document
                        .members
                        .iter()
                        .any(|member| &member.identity_id == id)
                }) {
                    self.selected = snapshot
                        .document
                        .members
                        .first()
                        .map(|member| member.identity_id.clone());
                }
                if self.target.as_ref().is_none_or(|id| {
                    !snapshot
                        .document
                        .members
                        .iter()
                        .any(|member| &member.identity_id == id)
                }) {
                    self.target = snapshot
                        .document
                        .members
                        .iter()
                        .map(|member| &member.identity_id)
                        .find(|id| Some(*id) != self.selected.as_ref())
                        .cloned();
                }
                if self.plan_selection.as_ref().is_none_or(|id| {
                    !snapshot
                        .document
                        .plans
                        .iter()
                        .any(|plan| plan["id"].as_str() == Some(id))
                }) {
                    self.plan_selection = snapshot
                        .document
                        .plans
                        .first()
                        .and_then(|plan| plan["id"].as_str().map(str::to_owned));
                }
                let jobs = snapshot
                    .jobs
                    .listed()
                    .into_iter()
                    .flat_map(|jobs| &jobs.rows);
                if self
                    .job
                    .as_ref()
                    .is_none_or(|id| !jobs.clone().any(|job| &job.job_id == id))
                {
                    self.job = jobs.clone().next().map(|job| job.job_id.clone());
                }
                self.report = Some((read.query, Arc::from(snapshot)));
                self.failure = None;
                self.unavailable = false;
                if let Some(edge) = self.edge.take() {
                    self.finish_edge(edge);
                }
            }
            Observation::Unavailable => {
                self.unavailable = true;
                self.failure = None;
                self.report = None;
            }
            Observation::Failed(error) => {
                self.failure = Some(error);
            }
        }
    }
    /// `[` or `]`: the previous or next change in the held range. Past its first or last change,
    /// one read of the neighbouring range is asked for; [`Self::finish_edge`] ends the step on it.
    pub fn step(&mut self, later: bool) -> bool {
        let Some(snapshot) = self.snapshot() else {
            return false;
        };
        let from = self.query.at_ms;
        let next = beyond(&boundaries(snapshot), from, later);
        let target = if later {
            snapshot.document.range.end_ms
        } else {
            snapshot.document.range.start_ms.saturating_sub(1)
        };
        self.note = None;
        if let Some(at) = next {
            self.query.at_ms = at;
            self.follow_now = false;
            return true;
        }
        if target == from {
            return false;
        }
        self.edge = Some(Edge {
            later,
            from_ms: from,
            follow_now: self.follow_now,
            prior: self.report.clone(),
        });
        self.query.at_ms = target;
        self.follow_now = false;
        true
    }
    /// The neighbouring range's change nearest the step's start, or, with none there, the
    /// observation the step started from: never a second edge read.
    fn finish_edge(&mut self, edge: Edge) {
        let found = self
            .snapshot()
            .and_then(|snapshot| beyond(&boundaries(snapshot), edge.from_ms, edge.later));
        match (found, edge.prior) {
            (Some(at), _) => self.query.at_ms = at,
            (None, Some((query, report))) => {
                self.follow_now = edge.follow_now;
                self.query = query.clone();
                self.report = Some((query, report));
                self.note = Some(
                    if edge.later {
                        "no later change"
                    } else {
                        "no earlier change"
                    }
                    .into(),
                );
            }
            (None, None) => {}
        }
    }
    /// The person chose a time: a pending edge step no longer decides where the view lands.
    #[cfg(test)]
    pub fn at(&mut self, at: u64) {
        self.edge = None;
        self.note = None;
        self.query.at_ms = at;
        self.follow_now = false;
    }
    /// Back to now, dropping any pending edge step.
    pub fn now(&mut self, now: u64) {
        self.edge = None;
        self.note = None;
        self.follow_now = true;
        self.query.at_ms = now;
    }
    /// Another range around the same time, dropping any pending edge step.
    pub fn range(&mut self, days: u8) {
        self.edge = None;
        self.query.days = days;
    }
    pub fn tick(&mut self, now: u64) -> bool {
        if !self.follow_now {
            return false;
        }
        let boundary = self
            .snapshot()
            .into_iter()
            .flat_map(|s| {
                s.document
                    .members
                    .iter()
                    .filter_map(|m| m.next_change_at_ms)
                    .chain(
                        s.document
                            .timeline
                            .iter()
                            .flat_map(|i| [i.start_ms, i.end_ms]),
                    )
            })
            .filter(|at| *at > self.query.at_ms)
            .min();
        if boundary.is_some_and(|at| now >= at) {
            self.query.at_ms = now;
            true
        } else {
            false
        }
    }
}
