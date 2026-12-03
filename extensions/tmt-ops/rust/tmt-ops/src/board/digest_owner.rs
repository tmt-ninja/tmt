//! The Digest owner view in Activity's feed area: who tunes Digest, the last few exchanges with
//! it and its open suggestion cards. Data arrives with the Activity snapshot (worker); paint and
//! input read only what is held. Apply goes through the orchestration Preview → confirm → Apply.
use super::{
    app::{App, Choice, Effect, Menu, MenuEntry},
    orchestration::{
        Control, DeckPage, Section,
        write::{Completed, Step, Task},
    },
    recent_responses::timeline,
    workspace::OpsTarget,
};
use crate::action::OpsUiAction as Ui;
use crate::digest_owner::{Document, Suggestion};
use ratatui::{
    Frame,
    layout::Rect,
    text::{Line, Span},
};
use serde_json::Value;
use tmt_cli_style::Role;
use tmt_tui::components::{Outline, strip};

/// Exchanges shown above the cards: the person's requests and the owner's replies.
const EXCHANGES: usize = 4;

/// One message to or from the owner, oldest first.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(in crate::board) struct Said {
    /// The sender of a request; `None` for the owner's own reply.
    pub sender: Option<String>,
    pub sender_name: Option<String>,
    pub text: String,
}

/// The last exchanges in a held timeline page (entries are oldest first).
pub(in crate::board) fn exchanges(page: &timeline::Page) -> Vec<Said> {
    let said: Vec<Said> = page
        .entries
        .iter()
        .filter_map(|entry| match &entry.kind {
            timeline::Kind::Input(input) => Some(Said {
                sender: input.sender.identity.clone(),
                sender_name: input.sender.name.clone(),
                text: input.body.as_ref()?.text.clone(),
            }),
            timeline::Kind::Reply { body, .. } => Some(Said {
                sender: None,
                sender_name: None,
                text: body.as_ref()?.text.clone(),
            }),
            timeline::Kind::Final { response_id, .. } => Some(Said {
                sender: None,
                sender_name: None,
                text: page.responses.get(response_id)?.text.clone(),
            }),
            timeline::Kind::Failure { .. } => None,
        })
        .collect();
    said[said.len().saturating_sub(EXCHANGES)..].to_vec()
}

/// A plan field's value as the plans list words it; `inherit` for an unset one.
fn value(field: &str, value: &Value) -> String {
    if value == "inherit" {
        "inherit".into()
    } else {
        super::orchestration::field_value(field, value)
    }
}
fn label(field: &str) -> &str {
    match field {
        "talkLimit" => "talk limit",
        other => other,
    }
}

/// The words of one card: what changes, then whom it affects.
pub(in crate::board) fn card_lines(card: &Suggestion) -> (String, String) {
    let changes = card
        .changes
        .iter()
        .map(|change| {
            format!(
                "{} {} → {}",
                label(&change.field),
                value(&change.field, &change.from),
                value(&change.field, &change.to)
            )
        })
        .collect::<Vec<_>>()
        .join("   ");
    let affects = if card.affects.is_empty() {
        "affects no agent right now".to_owned()
    } else {
        format!(
            "affects {}",
            card.affects
                .iter()
                .map(|(_, name)| name.as_str())
                .collect::<Vec<_>>()
                .join(" ")
        )
    };
    (changes, affects)
}

/// The held document, or why there is none.
pub(in crate::board) fn document(app: &App) -> Option<Result<&Document, &str>> {
    let owner = app.orchestration.snapshot()?.owner.as_ref()?;
    Some(owner.as_ref().map_err(String::as_str))
}

pub(in crate::board) fn open_cards(app: &App) -> Vec<&Suggestion> {
    match document(app) {
        Some(Ok(document)) => document.open().collect(),
        _ => Vec::new(),
    }
}

/// The Owner page status for the deck heading: `worker-3 ● online`, `offline`, `none`.
pub(in crate::board) fn status(app: &App) -> String {
    let held = document(app);
    let owner = held
        .and_then(Result::ok)
        .and_then(|document| document.owner.as_ref());
    match (held, owner) {
        (None, _) => "loading".into(),
        (Some(Err(_)), _) => "unavailable".into(),
        (Some(Ok(_)), None) => "no owner".into(),
        (Some(Ok(_)), Some(owner)) => {
            let online = app
                .workspace_snapshot()
                .and_then(|snapshot| snapshot.roster.members.get(&owner.id))
                .is_some_and(|member| member.presence == Some(true));
            format!(
                "{} {}",
                owner.name,
                if online { "● online" } else { "offline" }
            )
        }
    }
}

/// The Owner page body under the deck heading.
pub(in crate::board) fn paint(frame: &mut Frame, app: &App, area: Rect) {
    if area.height == 0 || area.width < 8 {
        return;
    }
    let look = app.look();
    let state = &app.orchestration;
    let focused = state.focus() == Section::Deck;
    let held = document(app);
    // The deck heading names the page and carries `status`; the body starts at the top.
    let body = area;
    let mut hits = state.hits.borrow_mut();
    let text = |frame: &mut Frame, y: u16, line: Line<'static>| {
        if y < body.bottom() {
            strip::paint_left(
                frame.buffer_mut(),
                Rect {
                    y,
                    height: 1,
                    ..body
                },
                line,
            );
        }
    };
    let document = match held {
        None => return,
        Some(Err(reason)) => {
            text(
                frame,
                body.y,
                Line::styled(
                    format!("✕ Could not read the Digest owner · {reason}"),
                    look.role(Role::Blocked),
                ),
            );
            return;
        }
        Some(Ok(document)) => document,
    };
    let Some(owner) = &document.owner else {
        text(
            frame,
            body.y,
            Line::styled("No agent is tuning Digest yet.", look.role(Role::Text)),
        );
        text(
            frame,
            body.y + 1,
            Line::styled(
                "Pick one: it reads usage, suggests plan changes here, and you apply them.",
                look.role(Role::Muted),
            ),
        );
        let y = body.y + 3;
        if y < body.bottom() {
            let button = " Choose agent… ";
            text(
                frame,
                y,
                Line::from(vec![
                    Span::styled(button, look.role(Role::Selection)),
                    Span::raw("   "),
                    Span::styled("o", look.role(Role::Accent)),
                    Span::styled(" choose", look.role(Role::Muted)),
                ]),
            );
            hits.push((
                Rect::new(body.x, y, button.chars().count() as u16, 1),
                Control::OwnerChoose,
            ));
        }
        return;
    };
    let me = app.view.as_ref().and_then(|view| view.me_id.clone());
    let wide = usize::from(body.width.saturating_sub(4)).max(8);
    let mut said_lines: Vec<Line<'static>> = Vec::new();
    let talk = state
        .snapshot()
        .map_or(&[][..], |s| s.owner_talk.as_slice());
    for said in talk {
        let who = match (&said.sender, &me) {
            (None, _) => Span::styled(owner.name.clone(), look.role(Role::Text).bold()),
            (Some(sender), Some(me)) if sender == me => {
                Span::styled("You", look.role(Role::Accent).bold())
            }
            (Some(_), _) => Span::styled(
                said.sender_name.clone().unwrap_or_else(|| "someone".into()),
                look.role(Role::Muted).bold(),
            ),
        };
        said_lines.push(Line::from(vec![
            Span::styled("│ ", look.role(Role::Dim)),
            who,
        ]));
        for line in crate::board::notes::wrap(&super::workspace::render::safe(&said.text), wide)
            .into_iter()
            .take(3)
        {
            said_lines.push(Line::from(vec![
                Span::styled("│   ", look.role(Role::Dim)),
                Span::styled(line, look.role(Role::Text)),
            ]));
        }
    }
    let inner = usize::from(body.width.saturating_sub(7)).max(8);
    let cards: Vec<(&Suggestion, Vec<String>)> = document
        .open()
        .map(|card| {
            let (changes, affects) = card_lines(card);
            let lines = crate::board::notes::wrap(&changes, inner)
                .into_iter()
                .chain(crate::board::notes::wrap(&affects, inner))
                .collect();
            (card, lines)
        })
        .collect();
    // The selected card keeps its rows; the conversation shows its latest lines above it.
    let card_rows = cards
        .get(state.owner_card.min(cards.len().saturating_sub(1)))
        .map_or(0, |(_, lines)| lines.len() as u16 + 3);
    let said_rows = usize::from(body.height.saturating_sub(card_rows));
    let skip = said_lines.len().saturating_sub(said_rows);
    let mut y = body.y;
    for line in said_lines.into_iter().skip(skip) {
        text(frame, y, line);
        y += 1;
    }
    let height = |lines: &Vec<String>| lines.len() as u16 + 3;
    let selected = state.owner_card.min(cards.len().saturating_sub(1));
    // Start late enough that the selected card is drawn whole, with a line for those above.
    let room = body.bottom().saturating_sub(y);
    let mut start = 0;
    while start < selected {
        let above = u16::from(start > 0);
        let used: u16 = cards[start..=selected].iter().map(|(_, l)| height(l)).sum();
        if above + used <= room {
            break;
        }
        start += 1;
    }
    // The earlier-cards line yields its row when the selected card alone fills the room.
    if start > 0 && height(&cards[selected].1) < room {
        text(
            frame,
            y,
            Line::styled(
                format!("   … {start} earlier suggestions above"),
                look.role(Role::Muted),
            ),
        );
        y += 1;
    }
    for (index, (card, lines)) in cards.iter().enumerate().skip(start) {
        let height = height(lines);
        if y + height > body.bottom() {
            if y < body.bottom() {
                let rest = cards.len() - index;
                text(
                    frame,
                    y,
                    Line::styled(
                        format!("   … {rest} more suggestions below"),
                        look.role(Role::Muted),
                    ),
                );
            }
            break;
        }
        let area = Rect::new(body.x + 3, y, body.width.saturating_sub(3), height);
        let chosen = focused && index == selected;
        Outline {
            title: Line::from(vec![
                Span::raw(" Suggested change · "),
                Span::raw(super::workspace::render::safe(&card.plan_name)),
                Span::raw(" "),
            ]),
            border: look.role(if chosen { Role::Accent } else { Role::Dim }),
            title_style: look.role(Role::Text),
        }
        .paint(area, frame.buffer_mut());
        for (offset, line) in lines.iter().enumerate() {
            strip::paint_left(
                frame.buffer_mut(),
                Rect::new(
                    area.x + 2,
                    y + 1 + offset as u16,
                    area.width.saturating_sub(4),
                    1,
                ),
                Line::styled(line.clone(), look.role(Role::Text)),
            );
        }
        let buttons = y + height - 2;
        let apply = Rect::new(area.x + 2, buttons, 7, 1);
        let dismiss = Rect::new(apply.right() + 2, buttons, 9, 1);
        let button = |selected: bool| {
            look.role(if selected {
                Role::Selection
            } else {
                Role::Keycap
            })
        };
        strip::paint_left(
            frame.buffer_mut(),
            apply,
            Line::styled(" Apply ", button(chosen)),
        );
        strip::paint_left(
            frame.buffer_mut(),
            dismiss,
            Line::styled(" Dismiss ", button(false)),
        );
        hits.push((area, Control::OwnerCard(index)));
        hits.push((apply, Control::OwnerApply(index)));
        hits.push((dismiss, Control::OwnerDismiss(index)));
        y += height;
    }
}

impl App {
    /// `c`: the deck opens its Owner page and takes focus.
    pub(in crate::board) fn owner_toggle(&mut self) -> Effect {
        let state = &mut self.orchestration;
        state.deck = DeckPage::Owner;
        state.section = Section::Deck;
        state.matrix.expanded = false;
        self.invalidate_frame_geometry();
        Effect::None
    }

    /// Keys while the owner view is focused; `None` keeps an action's usual meaning.
    pub(in crate::board) fn owner_bound(&mut self, action: Ui) -> Option<Effect> {
        let count = open_cards(self).len();
        let card = self.orchestration.owner_card.min(count.saturating_sub(1));
        Some(match action {
            Ui::AllowOnce => self.owner_control(Control::OwnerApply(card)),
            Ui::DismissSuggestion => self.owner_control(Control::OwnerDismiss(card)),
            Ui::PlanOnly => self.owner_talk(None),
            Ui::Previous | Ui::Next | Ui::First | Ui::Last => {
                let last = count.saturating_sub(1);
                self.orchestration.owner_card = match action {
                    Ui::Previous => card.saturating_sub(1),
                    Ui::Next => (card + 1).min(last),
                    Ui::First => 0,
                    _ => last,
                };
                self.invalidate_frame_geometry();
                Effect::None
            }
            Ui::ReleaseHeld
            | Ui::JobPause
            | Ui::JobRun
            | Ui::JobNew
            | Ui::OrchestrationEdit
            | Ui::PlanToggle
            | Ui::FocusHour
            | Ui::EndFocus => Effect::None,
            _ => return None,
        })
    }

    pub(in crate::board) fn owner_control(&mut self, control: Control) -> Effect {
        self.orchestration.section = Section::Deck;
        self.orchestration.deck = DeckPage::Owner;
        let Some(Ok(document)) = document(self) else {
            return self.say("The Digest owner is not read yet; refresh first.");
        };
        let revision = document.revision;
        let owner = document.owner.clone();
        let card = |index: usize| open_cards(self).get(index).map(|card| (*card).clone());
        match control {
            Control::OwnerChoose => {
                let Some(snapshot) = self.workspace_snapshot() else {
                    return self.say("The workspace has not loaded.");
                };
                let mut members: Vec<_> = snapshot.roster.members.values().cloned().collect();
                members.sort_by(|a, b| a.name.cmp(&b.name).then(a.id.cmp(&b.id)));
                let task = |owner: Option<(String, String)>| {
                    Choice::OrchestrationTask(Box::new(Task {
                        step: Step::Owner {
                            expected_revision: revision,
                            owner,
                        },
                    }))
                };
                let mut entries: Vec<MenuEntry> = members
                    .into_iter()
                    .filter(|member| owner.as_ref().is_none_or(|owner| owner.id != member.id))
                    .map(|member| MenuEntry {
                        chip: None,
                        separator: false,
                        key: String::new(),
                        label: super::workspace::render::safe(&member.name),
                        choice: task(Some((member.id, member.name))),
                    })
                    .collect();
                if owner.is_some() {
                    entries.push(MenuEntry {
                        chip: None,
                        separator: true,
                        key: String::new(),
                        label: "No owner".into(),
                        choice: task(None),
                    });
                }
                if entries.is_empty() {
                    return self.say("No agent is observed to choose.");
                }
                self.menu = Some(Menu {
                    link: None,
                    prefill: String::new(),
                    title: "Digest owner · choose agent".into(),
                    entries,
                    selected: 0,
                    anchor: None,
                    surface: Default::default(),
                });
                Effect::None
            }
            Control::OwnerCard(index) => {
                self.orchestration.owner_card = index;
                self.invalidate_frame_geometry();
                Effect::None
            }
            Control::OwnerApply(index) => {
                let Some(card) = card(index) else {
                    return self.say("No suggestion is selected.");
                };
                self.orchestration.owner_card = index;
                self.orchestration.owner_pending = Some((card.id.clone(), card.mutation.clone()));
                Effect::Orchestration(Task {
                    step: Step::Preview {
                        title: format!("Suggested change · {}", card.plan_name),
                        mutation: card.mutation,
                    },
                })
            }
            Control::OwnerDismiss(index) => {
                let Some(card) = card(index) else {
                    return self.say("No suggestion is selected.");
                };
                Effect::Orchestration(Task {
                    step: Step::Settle {
                        id: card.id,
                        applied_revision: None,
                    },
                })
            }
            _ => Effect::None,
        }
    }

    /// ⏎: the normal Talk composer, addressed to the owner; `guide` prefills the text.
    pub(in crate::board) fn owner_talk(&mut self, guide: Option<String>) -> Effect {
        let Some(Ok(document)) = document(self) else {
            return Effect::None;
        };
        let Some(owner) = document.owner.clone() else {
            return self.owner_control(Control::OwnerChoose);
        };
        let target = self.workspace_snapshot().and_then(|snapshot| {
            snapshot.rows.keys().find(|target| {
                matches!(target, OpsTarget::Member { identity_id, .. } if *identity_id == owner.id)
            })
        });
        let Some(target) = target.cloned() else {
            return self.say(format!("{} is not observed in Agents.", owner.name));
        };
        self.workspace.selected = Some(target);
        self.workspace_reconcile();
        let effect =
            self.perform(&crate::action::Action::parse("talk").expect("factory Talk action"));
        if let (Some(guide), Some(input)) = (guide, self.input.as_mut()) {
            input.text = guide.into();
        }
        effect
    }

    /// Owner steps and the Apply of a reviewed card; `None` leaves the result to its owner.
    pub(in crate::board) fn owner_finished(&mut self, completed: &Completed) -> Option<Effect> {
        let pending = self.orchestration.owner_pending.clone();
        let reviewed = |preview: &Value| {
            pending
                .as_ref()
                .filter(|(_, mutation)| *mutation == preview["mutation"])
                .map(|(id, _)| id.clone())
        };
        match (&completed.task.step, &completed.result) {
            (Step::Owner { owner, .. }, Ok(_)) => {
                self.orchestration.owner_card = 0;
                match owner {
                    Some((_, name)) => {
                        self.set_notice(Some(format!("{name} now tunes Digest.")), false);
                        let effect = self.owner_talk(Some(guide()));
                        Some(if effect == Effect::None {
                            Effect::Refresh
                        } else {
                            effect
                        })
                    }
                    None => {
                        self.set_notice(Some("No agent tunes Digest now.".into()), false);
                        Some(Effect::Refresh)
                    }
                }
            }
            (
                Step::Settle {
                    applied_revision, ..
                },
                Ok(_),
            ) => {
                if applied_revision.is_none() {
                    self.set_notice(Some("Suggestion dismissed; nothing changed.".into()), false);
                }
                Some(Effect::Refresh)
            }
            (Step::Owner { .. } | Step::Settle { .. }, Err(error)) => {
                self.set_notice(Some(error.message.clone()), true);
                Some(Effect::Refresh)
            }
            (Step::Apply(preview), Ok(result)) => {
                let id = reviewed(preview)?;
                self.orchestration.owner_pending = None;
                let card = open_cards(self)
                    .into_iter()
                    .find(|card| card.id == id)
                    .cloned();
                if let Some(card) = card {
                    // The card keeps what changed; the notice fits a narrow footer.
                    self.set_notice(
                        Some(format!(
                            "✓ Applied {} (suggested by {}).",
                            card.plan_name, card.by_name
                        )),
                        false,
                    );
                }
                Some(Effect::Orchestration(Task {
                    step: Step::Settle {
                        id,
                        applied_revision: Some(
                            result["configurationRevision"].as_u64().unwrap_or(0),
                        ),
                    },
                }))
            }
            (step, Err(error))
                if error.code == "ORCH_CONFLICT"
                    && pending.as_ref().is_some_and(|(_, reviewed)| match step {
                        Step::Preview { mutation, .. } => mutation == reviewed,
                        Step::Apply(preview) => preview["mutation"] == *reviewed,
                        _ => false,
                    }) =>
            {
                self.orchestration.owner_pending = None;
                let owner = match document(self) {
                    Some(Ok(document)) => document.owner.as_ref().map(|owner| owner.name.clone()),
                    _ => None,
                }
                .unwrap_or_else(|| "the owner".into());
                self.set_notice(
                    Some(format!(
                        "Plan changed since this suggestion; ask {owner} again."
                    )),
                    true,
                );
                Some(Effect::Refresh)
            }
            _ => None,
        }
    }
}

/// What the person sends the owner after choosing it: the rules, in one Talk they confirm.
pub(in crate::board) fn guide() -> String {
    "You are now the Digest owner. Read `tmt digest usage`, `tmt digest decisions` and \
`tmt digest status`, and when a plan change would help, propose it with \
`tmt ops squad digest suggest --plan <plan> --set FIELD=VALUE --note <why>`. It shows up as a \
card in Ops Activity; nothing changes until I press Apply. Never change Digest or plan settings \
yourself. You may review on a schedule with an Ops timer and only leave suggestions."
        .into()
}

#[cfg(test)]
mod tests;
