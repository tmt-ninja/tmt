//! One selected refresh: acquire on the existing worker, then admit one projection.
//! Full request documents live only for this refresh; Session retains the presentation.
use super::{
    app::App,
    home_leads::{FinalsKey, Kind, MessageKey, SentKey, SentTexts},
    recent_responses,
    row_detail::Target,
};
use crate::{core::Core, runner::Cancellation};
use serde_json::Value;
use std::collections::BTreeMap;

#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Message {
    key: MessageKey,
    at_ms: Option<u64>,
    acquired: bool,
}

#[derive(Clone, Debug)]
pub(super) struct Plan {
    key: FinalsKey,
    squad: String,
    finals: bool,
    sent: bool,
    messages: Vec<Message>,
    pane: Option<recent_responses::AnswerRead>,
    held_timeline: Option<std::sync::Arc<recent_responses::Page>>,
    kept_supported: Option<bool>,
    /// Read this thread's terminal sends (#7184); `None` when nothing is due.
    terminal_sends: Option<Option<bool>>,
}

impl PartialEq for Plan {
    fn eq(&self, other: &Self) -> bool {
        self.key == other.key
            && self.squad == other.squad
            && self.finals == other.finals
            && self.sent == other.sent
            && self.messages == other.messages
            && self.pane == other.pane
            && self.kept_supported == other.kept_supported
            && self.terminal_sends == other.terminal_sends
            && match (&self.held_timeline, &other.held_timeline) {
                (None, None) => true,
                (Some(a), Some(b)) => std::sync::Arc::ptr_eq(a, b),
                _ => false,
            }
    }
}
impl Eq for Plan {}

pub(super) struct Projection {
    finals: Option<Result<Vec<Value>, String>>,
    sent: Option<Result<Vec<Value>, String>>,
    bodies: Vec<(MessageKey, Result<String, String>)>,
    pane: Option<recent_responses::Observation>,
    kept_supported: Option<bool>,
    /// Whether Core can keep an existing reply, read with `kept_supported`.
    kept_add: Option<bool>,
    kept: Option<Result<Vec<super::kept_replies::KeptReplySummary>, String>>,
    /// Whether Core offers terminal sends, when this read asked, and the thread's sends.
    terminal_supported: Option<bool>,
    terminal_sends: Option<Result<Vec<super::terminal_send::Send>, String>>,
}

/// A published timeline owns its request-keyed bodies, including unavailable
/// bodies. Only an independent incoming question retains legacy hydration.
pub(super) fn needs_request_body(
    key: &MessageKey,
    timeline: Option<&recent_responses::timeline::Page>,
) -> bool {
    let Some(timeline) = timeline else {
        return true;
    };
    key.kind == Kind::Question
        && !timeline.entries.iter().any(|entry| {
            use recent_responses::timeline::Kind;
            match &entry.kind {
                Kind::Input(input) => input.request == key.request,
                Kind::Reply { request, .. } => request == &key.request,
                _ => false,
            }
        })
}

impl Plan {
    #[cfg(test)]
    pub(super) fn test_message_key(&self) -> &MessageKey {
        &self.messages[0].key
    }

    #[cfg(test)]
    pub(super) fn test_reads_sent(&self) -> bool {
        self.sent
    }

    #[cfg(test)]
    pub(super) fn test_wrong_sender(mut self) -> Self {
        self.key.sender = "another sender".into();
        self
    }

    #[cfg(test)]
    pub(super) fn test_projection(&self, body: &str, pane: Option<&str>) -> Projection {
        Projection {
            finals: self.finals.then(|| Ok(Vec::new())),
            sent: self.sent.then(|| Ok(Vec::new())),
            bodies: self
                .messages
                .iter()
                .filter(|message| !message.acquired)
                .map(|message| (message.key.clone(), Ok(body.into())))
                .collect(),
            pane: self.pane.as_ref().map(|_| {
                pane.map_or(recent_responses::Observation::Unavailable, |text| {
                    recent_responses::Observation::observed(vec![recent_responses::Item {
                        response_id: None,
                        provider: "codex".into(),
                        text: text.into(),
                        ended_ms: crate::status::now_ms().saturating_sub(60_000),
                        truncated: false,
                        original_bytes: 0,
                        session: None,
                    }])
                })
            }),
            kept_supported: None,
            kept_add: None,
            kept: None,
            // A test Core offers no terminal sends unless the plan already knows it does.
            terminal_supported: self
                .terminal_sends
                .and_then(|known| known.is_none().then_some(false)),
            terminal_sends: (self.terminal_sends.flatten() == Some(true)).then(|| Ok(Vec::new())),
        }
    }

    pub(super) fn read(
        &self,
        core: &Core,
        sent_texts: &mut SentTexts,
        cancellation: &Cancellation,
    ) -> Projection {
        let pane = self
            .pane
            .as_ref()
            .filter(|_| !cancellation.cancelled())
            .map(|read| read.read(core, cancellation));
        let timeline = pane
            .as_ref()
            .and_then(|observation| match observation {
                recent_responses::Observation::Observed(page) => page.timeline.as_ref(),
                _ => None,
            })
            .or_else(|| self.held_timeline.as_ref()?.timeline.as_ref());
        // Reply clocks and request source keys are not part of timeline Reply
        // entries. Keep the one bounded metadata list, never its body.
        let finals = (self.finals && !cancellation.cancelled())
            .then(|| self.key.read(core).map_err(|error| error.to_string()));
        let mut kept_add = None;
        let (kept_supported, kept) = if !cancellation.cancelled() && (self.finals || self.sent) {
            let known = match self.kept_supported {
                Some(supported) => Some(supported),
                None => core
                    .api("capabilities", serde_json::json!({}))
                    .ok()
                    .map(|doc| {
                        let operations =
                            doc["operations"].as_array().map_or(&[][..], Vec::as_slice);
                        kept_add = Some(super::kept_replies::add_supported(operations));
                        super::kept_replies::capability_supported(operations)
                    }),
            };
            match known {
                Some(true) => (
                    self.kept_supported.is_none().then_some(true),
                    Some(super::kept_replies::list(
                        core,
                        &self.key.agent,
                        super::kept_replies::DEFAULT_LIST_LIMIT,
                    )),
                ),
                Some(false) => (self.kept_supported.is_none().then_some(false), None),
                None => (None, None),
            }
        } else {
            (None, None)
        };
        let (terminal_supported, terminal_sends) = match self.terminal_sends {
            Some(known) if !cancellation.cancelled() => {
                let supported = known.or_else(|| {
                    core.api("capabilities", serde_json::json!({}))
                        .ok()
                        .map(|doc| {
                            super::terminal_send::supported(
                                doc["operations"].as_array().map_or(&[][..], Vec::as_slice),
                            )
                        })
                });
                let sends = (supported == Some(true))
                    .then(|| super::terminal_send::read(core, &self.key.sender, &self.key.agent));
                (known.is_none().then_some(supported).flatten(), sends)
            }
            _ => (None, None),
        };
        if let Some(timeline) = timeline {
            // The committed stream owns its inputs and replies, including an
            // unavailable body. A legacy show must not replace that observation.
            let mut bodies: Vec<_> = self
                .messages
                .iter()
                .filter(|message| {
                    !message.acquired && needs_request_body(&message.key, Some(timeline))
                })
                .take_while(|_| !cancellation.cancelled())
                .map(|message| {
                    let body = message.key.read(core).map_err(|error| error.to_string());
                    (message.key.clone(), body)
                })
                .collect();
            // Retain existing reply metadata across older-page acquisitions too.
            // Bodies always come from the committed entry, joined by request ID.
            let mut replies: BTreeMap<_, _> = self
                .messages
                .iter()
                .filter(|message| !message.acquired && message.key.kind == Kind::Reply)
                .map(|message| (message.key.request.clone(), message.key.clone()))
                .collect();
            if let Some(Ok(finals)) = &finals {
                for reply in finals {
                    if let Some(request) = reply["requestId"].as_str() {
                        replies.insert(
                            request.to_owned(),
                            MessageKey {
                                sender: self.key.sender.clone(),
                                lead: self.key.agent.clone(),
                                squad: self.squad.clone(),
                                request: request.to_owned(),
                                kind: Kind::Reply,
                            },
                        );
                    }
                }
            }
            for entry in &timeline.entries {
                if let recent_responses::timeline::Kind::Reply {
                    request,
                    body: Some(body),
                } = &entry.kind
                    && let Some(key) = replies.get(request)
                {
                    bodies.push((key.clone(), Ok(body.text.clone())));
                }
            }
            // Held/queued sends have no committed input yet. Restore their
            // Core state and bounded preview without hydrating prompt bodies.
            let sent = (self.sent && !cancellation.cancelled()).then(|| {
                SentKey {
                    sender: self.key.sender.clone(),
                    agent: self.key.agent.clone(),
                }
                .read_with(core, sent_texts, |_| {
                    Err(crate::core::SquadError::new(
                        "SQUAD_RESPONSE_UNAVAILABLE",
                        "The committed conversation owns full prompt bodies.",
                    ))
                })
                .map_err(|error| error.to_string())
            });
            return Projection {
                finals,
                sent,
                bodies,
                pane,
                kept_supported,
                kept_add,
                kept,
                terminal_supported,
                terminal_sends,
            };
        }
        let mut documents = BTreeMap::new();
        let mut show = |request: &str| {
            documents
                .entry(request.to_owned())
                .or_insert_with(|| crate::requests::show_request(core, request))
                .clone()
        };
        let sent = (self.sent && !cancellation.cancelled()).then(|| {
            SentKey {
                sender: self.key.sender.clone(),
                agent: self.key.agent.clone(),
            }
            .read_with(core, sent_texts, &mut show)
            .map_err(|error| error.to_string())
        });
        let mut messages = self.messages.clone();
        if let Some(Ok(finals)) = &finals {
            for reply in finals {
                let Some(request) = reply["requestId"].as_str() else {
                    continue;
                };
                let key = MessageKey {
                    sender: self.key.sender.clone(),
                    lead: self.key.agent.clone(),
                    squad: self.squad.clone(),
                    request: request.into(),
                    kind: Kind::Reply,
                };
                if !messages.iter().any(|message| message.key.same_source(&key)) {
                    messages.push(Message {
                        key,
                        at_ms: reply["submittedAtMs"].as_u64(),
                        acquired: false,
                    });
                }
            }
        }
        // Match the visible finals window after merging the new targeted page with
        // held sources. Questions have their independent bounded inbox ownership.
        messages.sort_by(|a, b| (a.at_ms, &a.key.request).cmp(&(b.at_ms, &b.key.request)));
        let mut finals_left = super::row_detail::FINALS;
        messages.reverse();
        messages.retain(|message| {
            if message.key.kind != Kind::Reply {
                return true;
            }
            if finals_left == 0 {
                return false;
            }
            finals_left -= 1;
            true
        });
        let mut bodies = Vec::new();
        for message in messages.into_iter().filter(|message| !message.acquired) {
            if cancellation.cancelled() {
                break;
            }
            let body = show(&message.key.request)
                .and_then(|document| message.key.body(&document))
                .map_err(|error| error.to_string());
            bodies.push((message.key, body));
        }
        Projection {
            finals,
            sent,
            bodies,
            pane,
            kept_supported,
            kept_add,
            kept,
            terminal_supported,
            terminal_sends,
        }
    }
}

impl App {
    pub(super) fn conversation_read(&self) -> Option<Plan> {
        let key = self.conversation_finals()?;
        let detail = self.detail(&Target::Row(self.conversation_target()?))?;
        let finals = self.finals_read().is_some();
        let sent = finals || self.sent_read().is_some();
        let pane = self.pane_output_plan();
        let terminal_sends = self.terminal_sends_due(&key.agent);
        let held_timeline =
            self.held_conversation_timeline(&(Some(key.sender.clone()), key.agent.clone()));
        let timeline = held_timeline
            .as_ref()
            .and_then(|page| page.timeline.as_ref());
        let messages: Vec<_> = detail
            .messages()
            .into_iter()
            .filter_map(|reply| {
                let key = reply.key.as_ref()?;
                Some(Message {
                    key: key.clone(),
                    at_ms: reply.at_ms,
                    acquired: reply.acquired,
                })
            })
            .collect();
        if !finals
            && !sent
            && pane.is_none()
            && terminal_sends.is_none()
            && messages
                .iter()
                .all(|message| message.acquired || !needs_request_body(&message.key, timeline))
        {
            return None;
        }
        Some(Plan {
            key,
            squad: self
                .message_squad(&self.conversation_target()?)
                .unwrap_or_default()
                .to_owned(),
            finals,
            sent,
            messages,
            pane,
            held_timeline,
            kept_supported: self.kept_replies.supported,
            terminal_sends,
        })
    }

    pub(super) fn apply_conversation(&mut self, plan: Plan, projection: Projection) {
        // The event owner checks the entire plan, revision and cancellation before
        // admission. Apply without painting between parts, under the same source checks
        // used by compact details and readers.
        if let Some(supported) = projection.kept_supported {
            self.kept_replies.supported = Some(supported);
        }
        if let Some(add) = projection.kept_add {
            self.kept_replies.add_supported = Some(add);
        }
        if let Some(Ok(items)) = projection.kept {
            self.kept_replies
                .clear_for_switch(Some(plan.key.agent.clone()));
            self.kept_replies.publish(&plan.key.agent, items);
        }
        if let Some(result) = projection.finals {
            self.apply_finals(plan.key.clone(), result);
        }
        if let Some(supported) = projection.terminal_supported {
            self.terminal_sends.supported = Some(supported);
        }
        match projection.terminal_sends {
            Some(Ok(sends)) => {
                self.terminal_sends
                    .publish(&plan.key.agent, sends, crate::status::now_ms());
            }
            Some(Err(_)) => self
                .terminal_sends
                .failed(&plan.key.agent, crate::status::now_ms()),
            None => {}
        }
        if let Some(result) = projection.sent {
            self.apply_sent(
                SentKey {
                    sender: plan.key.sender,
                    agent: plan.key.agent,
                },
                result,
            );
        }
        for (key, body) in projection.bodies {
            self.apply_message(&key, body);
        }
        if let Some((read, observation)) = plan.pane.zip(projection.pane) {
            self.apply_answer_read(&read, observation);
        }
    }
}

#[cfg(test)]
mod timeline_tests;

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    use std::{sync::mpsc, time::Duration};

    fn message(request: String, kind: Kind, at_ms: u64) -> Message {
        Message {
            key: MessageKey {
                sender: "owner".into(),
                lead: "agent".into(),
                squad: "product".into(),
                request,
                kind,
            },
            at_ms: Some(at_ms),
            acquired: false,
        }
    }

    #[test]
    fn a_typical_refresh_reads_each_request_once_and_publishes_one_complete_projection() {
        let dir = std::env::temp_dir().join(format!(
            "ops-conversation-refresh-{}",
            crate::id::new_v4().unwrap()
        ));
        std::fs::create_dir(&dir).unwrap();
        let calls = dir.join("calls");
        let page: Vec<_> = (0..8)
            .map(|i| {
                json!({"requestId":format!("final-{i}"),"kind":"request",
                "sender":{"identityId":"owner"},"recipientId":"agent",
                "preparedAtMs":i,"preview":"prompt preview",
                "final":{"status":"retained","submittedAtMs":i}})
            })
            .collect();
        let mut script = format!(
            "#!/bin/sh\nif [ \"$1\" != api ]; then printf '%s\\n' '{{}}'; exit 0; fi\nrequest=$(cat)\nprintf '%s\\n' \"$request\" >> '{}'\ncase \"$request\" in\n*requests.list*) printf '%s\\n' '{}';;\n",
            calls.display(),
            json!({"items":page,"nextBefore":null})
        );
        for (prefix, count) in [("final", 8), ("question", 10)] {
            for i in 0..count {
                let question = prefix == "question";
                let detail = json!({"requestId":format!("{prefix}-{i}"),"kind":"request",
                    "sender":{"identityId":if question {"agent"} else {"owner"}},
                    "recipientId":if question {"owner"} else {"agent"},
                    "prompt":{"status":"retained","message":format!("exact prompt {prefix}-{i}\r\n")},
                    "final":{"status":"retained","response":format!("exact reply {i}\r\n")}});
                script.push_str(&format!("*{prefix}-{i}*) printf '%s\\n' '{}';;\n", detail));
            }
        }
        script.push_str("*) printf '%s\\n' '{}';;\nesac\n");
        let fake = dir.join("tmt");
        crate::test_support::write_ready_executable(&fake, &script);
        let plan = Plan {
            key: FinalsKey {
                sender: "owner".into(),
                agent: "agent".into(),
            },
            squad: "product".into(),
            finals: true,
            sent: true,
            messages: (0..10)
                .map(|i| message(format!("question-{i}"), Kind::Question, i + 10))
                .collect(),
            pane: None,
            held_timeline: None,
            kept_supported: None,
            terminal_sends: None,
        };
        let (events, input) = mpsc::channel();
        let worker = super::super::refresh::Worker::spawn(Core::at(fake), false, events, None);
        worker.selected(
            23,
            Some(super::super::refresh::SelectedRead::Conversation(
                plan.clone(),
            )),
        );
        let event = input.recv_timeout(Duration::from_secs(30)).unwrap();
        let super::super::BoardEvent::Conversation {
            plan: delivered,
            projection,
            revision,
            cancellation,
        } = event
        else {
            panic!("one conversation completion, no intermediate body/list events")
        };
        assert_eq!(delivered, plan);
        assert_eq!(revision, 23);
        assert!(!cancellation.cancelled());
        assert_eq!(projection.finals.unwrap().unwrap().len(), 8);
        let sent = projection.sent.unwrap().unwrap();
        assert_eq!(sent.len(), 8);
        assert_eq!(
            sent.iter()
                .filter(|send| send["truncated"] == false)
                .count(),
            5
        );
        assert_eq!(projection.bodies.len(), 18);
        for (key, body) in projection.bodies {
            let text = body.unwrap();
            assert!(text.ends_with("\r\n"), "exact source bytes");
            assert_eq!(
                text,
                if key.kind == Kind::Question {
                    format!("exact prompt {}\r\n", key.request)
                } else {
                    format!(
                        "exact reply {}\r\n",
                        key.request.strip_prefix("final-").unwrap()
                    )
                }
            );
        }
        drop(worker);
        assert_eq!(input.into_iter().count(), 0, "exactly one publication");
        let calls: Vec<Value> = std::fs::read_to_string(&calls)
            .unwrap()
            .lines()
            .map(|line| serde_json::from_str(line).unwrap())
            .collect();
        let shows: Vec<_> = calls
            .iter()
            .filter(|call| call["operation"] == "requests.show")
            .collect();
        assert_eq!(shows.len(), 18);
        let ids: std::collections::BTreeSet<_> = shows
            .iter()
            .map(|call| call["input"]["requestId"].as_str().unwrap())
            .collect();
        assert_eq!(ids.len(), 18, "no prompt/body double reads");
        assert_eq!(
            calls
                .iter()
                .filter(|call| call["operation"] == "requests.list")
                .count(),
            2,
            "targeted list remains: no coverage proof was supplied"
        );
        std::fs::remove_dir_all(dir).unwrap();
    }
    #[test]
    fn a_reused_document_still_verifies_source_and_an_expired_body_is_not_retried() {
        let dir = std::env::temp_dir().join(format!(
            "ops-conversation-source-{}",
            crate::id::new_v4().unwrap()
        ));
        std::fs::create_dir(&dir).unwrap();
        let fake = dir.join("tmt");
        let calls = dir.join("calls");
        let detail = json!({"requestId":"same","kind":"request",
            "sender":{"identityId":"agent"},"recipientId":"owner",
            "prompt":{"status":"expired"},
            "final":{"status":"retained","response":"not this direction"}});
        crate::test_support::write_ready_executable(
            &fake,
            &format!(
                "#!/bin/sh\nrequest=$(cat)\nprintf '%s\\n' \"$request\" >> '{}'\nprintf '%s\\n' '{}'\n",
                calls.display(),
                detail
            ),
        );
        let plan = Plan {
            key: FinalsKey {
                sender: "owner".into(),
                agent: "agent".into(),
            },
            squad: "product".into(),
            finals: false,
            sent: false,
            pane: None,
            held_timeline: None,
            kept_supported: None,
            terminal_sends: None,
            messages: vec![
                message("same".into(), Kind::Reply, 1),
                message("same".into(), Kind::Question, 2),
            ],
        };
        let projection = plan.read(
            &Core::at(fake.clone()),
            &mut SentTexts::default(),
            &Cancellation::default(),
        );
        assert_eq!(projection.bodies.len(), 2);
        for (key, body) in projection.bodies {
            let error = body.unwrap_err();
            assert!(error.contains(if key.kind == Kind::Question {
                "expired"
            } else {
                "no longer matches"
            }));
        }
        let calls = std::fs::read_to_string(calls).unwrap();
        assert_eq!(
            calls.lines().count(),
            1,
            "a refused source is never fetched twice in one refresh"
        );
        let cancelled = Cancellation::default();
        cancelled.cancel();
        let cancelled_projection =
            plan.read(&Core::at(fake), &mut SentTexts::default(), &cancelled);
        assert!(cancelled_projection.bodies.is_empty());
        std::fs::remove_dir_all(dir).unwrap();
    }

    fn batch_board(request: &str, refresh: Option<Duration>) -> App {
        let mut app = crate::board::app::workspace::tests::board();
        let view = app.view.as_mut().unwrap();
        view.refresh = refresh;
        view.replies = vec![json!({
            "recipientId":crate::board::app::workspace::tests::MEMBER,
            "requestId":request,"submittedAtMs":1_000,"response":null
        })];
        app
    }

    fn batch_snapshot(request: &str, refresh: Option<Duration>) -> crate::board::BoardEvent {
        let mut app = batch_board(request, refresh);
        let mut snapshot = crate::board::app::tests::snapshot(crate::board::ALL, json!([]));
        snapshot.tabs.push(crate::board::ALL.into());
        snapshot.view = Ok(app.view.take().unwrap());
        crate::board::BoardEvent::Snapshot {
            cancellation: Default::default(),
            snapshot: Box::new(snapshot),
        }
    }

    fn batch_result(plan: Plan, revision: u64, text: &str) -> crate::board::BoardEvent {
        crate::board::BoardEvent::Conversation {
            cancellation: Default::default(),
            projection: plan.test_projection(text, None),
            plan,
            revision,
        }
    }

    fn batch_key(
        code: ratatui::crossterm::event::KeyCode,
        modifiers: ratatui::crossterm::event::KeyModifiers,
    ) -> crate::board::BoardEvent {
        use ratatui::crossterm::event::{Event, KeyEvent};
        crate::board::BoardEvent::Input(Event::Key(KeyEvent::new(code, modifiers)))
    }

    #[test]
    fn a_slow_batch_survives_several_unchanged_one_second_automatic_snapshots() {
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyModifiers},
        };
        use std::{
            cell::{Cell, RefCell},
            sync::atomic::AtomicUsize,
        };
        let interval = Some(Duration::from_secs(1));
        let mut app = batch_board("slow-final", interval);
        let (events, input) = mpsc::channel();
        let first = RefCell::new(None);
        let reads = Cell::new(0);
        let reloads = Cell::new(0);
        let publications = Cell::new(0);
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        crate::board::tests::session(
            &mut app,
            &AtomicUsize::new(0),
            &input,
            |_, preempt, _, _| {
                assert!(
                    !preempt,
                    "only the automatic timer triggers these snapshots"
                );
                reloads.set(reloads.get() + 1);
                events.send(batch_snapshot("slow-final", interval)).unwrap();
                if reloads.get() == 3 {
                    let (plan, revision) = first.borrow().clone().unwrap();
                    events
                        .send(batch_result(plan, revision, "SLOW COMPLETE BATCH"))
                        .unwrap();
                    events
                        .send(batch_key(KeyCode::Char('q'), KeyModifiers::NONE))
                        .unwrap();
                }
            },
            |revision, selected| {
                if let Some(crate::board::refresh::SelectedRead::Conversation(plan)) = selected {
                    reads.set(reads.get() + 1);
                    first.borrow_mut().get_or_insert((plan, revision));
                }
            },
            |_| panic!("no checklist read"),
            |_| panic!("no command"),
            |app| {
                terminal
                    .draw(|frame| crate::board::view::render(frame, app))
                    .unwrap();
                let text: String = terminal
                    .backend()
                    .buffer()
                    .content
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect();
                if text.contains("SLOW COMPLETE BATCH") {
                    publications.set(publications.get() + 1);
                }
                Ok(())
            },
        )
        .unwrap();
        assert_eq!(
            reloads.get(),
            3,
            "completion follows three actual one-second timer reloads"
        );
        assert_eq!(
            reads.get(),
            1,
            "unchanged automatic snapshots never restart the batch"
        );
        assert_eq!(publications.get(), 1, "the complete batch is painted once");
    }

    #[test]
    fn a_changed_plan_restarts_the_batch_and_never_paints_the_old_projection() {
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyModifiers},
        };
        use std::{cell::Cell, sync::atomic::AtomicUsize};
        let mut app = batch_board("old-final", None);
        let (events, input) = mpsc::channel();
        let reads = Cell::new(0);
        let current = Cell::new(0);
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        crate::board::tests::session(
            &mut app,
            &AtomicUsize::new(0),
            &input,
            |_, _, _, _| {},
            |revision, selected| {
                if let Some(crate::board::refresh::SelectedRead::Conversation(plan)) = selected {
                    reads.set(reads.get() + 1);
                    if reads.get() == 1 {
                        events.send(batch_snapshot("new-final", None)).unwrap();
                        events
                            .send(batch_result(plan, revision, "STALE BATCH"))
                            .unwrap();
                    } else {
                        assert!(
                            plan.messages
                                .iter()
                                .any(|message| message.key.request == "new-final")
                        );
                        events
                            .send(batch_result(plan, revision, "CURRENT PLAN BATCH"))
                            .unwrap();
                        events
                            .send(batch_key(KeyCode::Char('q'), KeyModifiers::NONE))
                            .unwrap();
                    }
                }
            },
            |_| panic!("no checklist read"),
            |_| panic!("no command"),
            |app| {
                terminal
                    .draw(|frame| crate::board::view::render(frame, app))
                    .unwrap();
                let text: String = terminal
                    .backend()
                    .buffer()
                    .content
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect();
                assert!(!text.contains("STALE BATCH"));
                if text.contains("CURRENT PLAN BATCH") {
                    current.set(current.get() + 1);
                }
                Ok(())
            },
        )
        .unwrap();
        assert_eq!(reads.get(), 2);
        assert_eq!(current.get(), 1);
    }

    #[test]
    fn a_manual_refresh_restarts_even_an_unchanged_batch_and_fences_its_completion() {
        use ratatui::{
            Terminal,
            backend::TestBackend,
            crossterm::event::{KeyCode, KeyModifiers},
        };
        use std::{
            cell::{Cell, RefCell},
            sync::atomic::AtomicUsize,
        };
        let mut app = batch_board("same-final", None);
        let (events, input) = mpsc::channel();
        let first = RefCell::new(None);
        let reads = Cell::new(0);
        let reloads = Cell::new(0);
        let current = Cell::new(0);
        let mut terminal = Terminal::new(TestBackend::new(160, 36)).unwrap();
        crate::board::tests::session(
            &mut app,
            &AtomicUsize::new(0),
            &input,
            |_, _, _, _| {
                reloads.set(reloads.get() + 1);
                events.send(batch_snapshot("same-final", None)).unwrap();
                let (plan, revision) = first.borrow().clone().unwrap();
                events
                    .send(batch_result(plan, revision, "BEFORE MANUAL REFRESH"))
                    .unwrap();
            },
            |revision, selected| {
                if let Some(crate::board::refresh::SelectedRead::Conversation(plan)) = selected {
                    reads.set(reads.get() + 1);
                    if reads.get() == 1 {
                        *first.borrow_mut() = Some((plan, revision));
                        events
                            .send(batch_key(KeyCode::Char('r'), KeyModifiers::CONTROL))
                            .unwrap();
                    } else {
                        events
                            .send(batch_result(plan, revision, "AFTER MANUAL REFRESH"))
                            .unwrap();
                        events
                            .send(batch_key(KeyCode::Char('q'), KeyModifiers::NONE))
                            .unwrap();
                    }
                }
            },
            |_| panic!("no checklist read"),
            |_| panic!("no command"),
            |app| {
                terminal
                    .draw(|frame| crate::board::view::render(frame, app))
                    .unwrap();
                let text: String = terminal
                    .backend()
                    .buffer()
                    .content
                    .iter()
                    .map(|cell| cell.symbol())
                    .collect();
                assert!(!text.contains("BEFORE MANUAL REFRESH"));
                if text.contains("AFTER MANUAL REFRESH") {
                    current.set(current.get() + 1);
                }
                Ok(())
            },
        )
        .unwrap();
        assert_eq!(reloads.get(), 1);
        assert_eq!(reads.get(), 2);
        assert_eq!(current.get(), 1);
    }

    #[test]
    fn replacing_a_selected_batch_stops_its_remaining_body_reads() {
        let dir = std::env::temp_dir().join(format!(
            "ops-selected-replacement-{}",
            crate::id::new_v4().unwrap()
        ));
        std::fs::create_dir(&dir).unwrap();
        let started = dir.join("started");
        let release = dir.join("release");
        let calls = dir.join("calls");
        let fake = dir.join("tmt");
        let mut script = format!(
            "#!/bin/sh\nif [ \"$1\" != api ]; then printf '%s\\n' '{{}}'; exit 0; fi\nrequest=$(cat)\nprintf '%s\\n' \"$request\" >> '{}'\ncase \"$request\" in\n",
            calls.display(),
        );
        for request in ["old-first", "old-second", "new"] {
            let barrier = if request == "old-first" {
                format!(
                    ": > '{}'; i=0; while [ ! -f '{}' ]; do i=$((i + 1)); [ \"$i\" -lt 1000 ] || exit 91; sleep 0.01; done; ",
                    started.display(),
                    release.display()
                )
            } else {
                String::new()
            };
            let document = json!({"requestId":request,"kind":"request",
                "sender":{"identityId":"agent"},"recipientId":"owner",
                "prompt":{"status":"retained","message":format!("body {request}")}});
            script.push_str(&format!(
                "*{request}*) {barrier}printf '%s\\n' '{document}';;\n"
            ));
        }
        script.push_str("*) printf '%s\\n' '{}';;\nesac\n");
        crate::test_support::write_ready_executable(&fake, &script);
        let old = Plan {
            key: FinalsKey {
                sender: "owner".into(),
                agent: "agent".into(),
            },
            squad: "product".into(),
            finals: false,
            sent: false,
            pane: None,
            held_timeline: None,
            kept_supported: None,
            terminal_sends: None,
            messages: vec![
                message("old-first".into(), Kind::Question, 2),
                message("old-second".into(), Kind::Question, 1),
            ],
        };
        let mut new = old.clone();
        new.messages = vec![message("new".into(), Kind::Question, 3)];
        let (events, input) = mpsc::channel();
        let worker = crate::board::refresh::Worker::spawn(Core::at(fake), false, events, None);
        worker.selected(
            1,
            Some(crate::board::refresh::SelectedRead::Conversation(old)),
        );
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        while !started.exists() {
            assert!(
                std::time::Instant::now() < deadline,
                "the old first show must reach its barrier"
            );
            std::thread::sleep(Duration::from_millis(5));
        }
        worker.selected(
            2,
            Some(crate::board::refresh::SelectedRead::Conversation(
                new.clone(),
            )),
        );
        std::fs::write(&release, "ready").unwrap();
        loop {
            let event = input.recv_timeout(Duration::from_secs(5)).unwrap();
            if let crate::board::BoardEvent::Conversation {
                plan,
                projection,
                revision,
                cancellation,
            } = event
                && plan == new
            {
                assert_eq!(revision, 2);
                assert!(!cancellation.cancelled());
                assert_eq!(projection.bodies.len(), 1);
                assert_eq!(projection.bodies[0].1.as_ref().unwrap(), "body new");
                break;
            }
        }
        drop(worker);
        let shown: Vec<_> = std::fs::read_to_string(&calls)
            .unwrap()
            .lines()
            .map(|line| serde_json::from_str::<Value>(line).unwrap())
            .filter(|call| call["operation"] == "requests.show")
            .map(|call| call["input"]["requestId"].as_str().unwrap().to_owned())
            .collect();
        assert_eq!(
            shown,
            ["old-first", "new"],
            "replacement cancels the old batch between reads"
        );
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn second_refresh_with_known_capability_skips_capabilities_api() {
        let dir = std::env::temp_dir().join(format!("tmt-kept-cap-once-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir(&dir).unwrap();
        let calls = dir.join("calls");
        let fake = dir.join("tmt");
        let script = format!(
            "#!/bin/sh\nif [ \"$1\" != api ]; then printf '%s\\n' '{{}}'; exit 0; fi\nrequest=$(cat)\nprintf '%s\\n' \"$request\" >> '{}'\ncase \"$request\" in\n*capabilities*) printf '%s\\n' '{{\"operations\":[\"keptReplies.list\",\"keptReplies.show\",\"keptReplies.remove\"]}}';;\n*keptReplies.list*) printf '%s\\n' '{{\"items\":[]}}';;\n*) printf '%s\\n' '{{\"items\":[]}}';;\nesac\n",
            calls.display()
        );
        crate::test_support::write_ready_executable(&fake, &script);
        let core = Core::at(fake);
        let first = Plan {
            key: FinalsKey {
                sender: "owner".into(),
                agent: "agent".into(),
            },
            squad: "product".into(),
            finals: true,
            sent: true,
            messages: Vec::new(),
            pane: None,
            held_timeline: None,
            kept_supported: None,
            terminal_sends: None,
        };
        let p1 = first.read(&core, &mut SentTexts::default(), &Cancellation::default());
        assert_eq!(p1.kept_supported, Some(true));
        assert!(p1.kept.is_some());

        let second = Plan {
            kept_supported: Some(true),
            ..first
        };
        let p2 = second.read(&core, &mut SentTexts::default(), &Cancellation::default());
        assert_eq!(p2.kept_supported, None);
        assert!(p2.kept.is_some());

        let ops: Vec<_> = std::fs::read_to_string(&calls)
            .unwrap()
            .lines()
            .map(|line| {
                serde_json::from_str::<Value>(line).unwrap()["operation"]
                    .as_str()
                    .unwrap()
                    .to_owned()
            })
            .collect();
        assert_eq!(
            ops.iter()
                .filter(|op| op.as_str() == "capabilities")
                .count(),
            1
        );
        assert_eq!(
            ops.iter()
                .filter(|op| op.as_str() == "keptReplies.list")
                .count(),
            2
        );
        std::fs::remove_dir_all(dir).unwrap();
    }
}
