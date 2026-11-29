//! Private native Pi lifecycle row oracle. See go/PORTING.md.
use rusqlite::Connection;
use std::path::Path;
use tmt_adapters::{
    drivers::pi::decode_hook,
    runtime::lifecycle::LifecycleObservation,
    storage::{Storage, StorageError},
};
use tmt_core::{
    binding::{
        BindingRepository,
        session::{HarnessId, RuntimeLiveness, RuntimeMode},
    },
    endpoint::ProcessIncarnation,
};

const ID: &str = "04de7153-8b12-4665-8fba-718e358fa68c";
const BINDING: &str = "6c57fcc9-96b1-4022-b071-870b81288814";
const SEED: &str = "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
  VALUES ('04de7153-8b12-4665-8fba-718e358fa68c','Alice','alice','saved','1000','1000');
  INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
  pane_pid,bound_at,last_verified_at,pane_incarnation)
  VALUES ('6c57fcc9-96b1-4022-b071-870b81288814','04de7153-8b12-4665-8fba-718e358fa68c','tmux',
  '%1','server-id','/tmp/go-fixture.sock',456,'server-start',789,'2100','2100','pane-start');";

use tmt_core::binding::session::{
    ObservedSessionKey, SessionTransition,
    launch::{
        LaunchStatus, PendingStart, SessionLearningDiagnostic, SessionLearningReason,
        SessionLearningStep,
    },
};
fn main() {
    if std::env::args().nth(2).as_deref() == Some("capture") {
        capture_rows();
        return;
    }
    if std::env::args().nth(2).as_deref() == Some("prompt") {
        prompt_rows();
        return;
    }
    if std::env::args().nth(2).as_deref() == Some("activity") {
        activity_rows();
        return;
    }
    if std::env::args().nth(2).as_deref() == Some("managed") {
        managed_rows();
        return;
    }
    if std::env::args().nth(2).as_deref() == Some("replacement") {
        replacement_rows();
        return;
    }
    let path = std::env::args().nth(1).unwrap();
    let path = Path::new(&path);
    assert!(path.is_absolute() && path.parent().unwrap().read_dir().unwrap().next().is_none());
    let mut storage = Storage::open(path).unwrap();
    let db = Connection::open(path).unwrap();
    db.execute_batch(SEED).unwrap();
    let runtime = ProcessIncarnation::new(120, "pi-runtime").unwrap();
    let harness = HarnessId::new("pi").unwrap();
    let mode = RuntimeMode::new("default").unwrap();
    for (payload, now) in [
        (
            r#"{"event":"session_start","session_id":"pi-one","reason":"startup","model":"fixture/model","startup_ready":true}"#,
            10000,
        ),
        (
            r#"{"event":"session_start","session_id":"pi-two","reason":"resume"}"#,
            11000,
        ),
        (
            r#"{"event":"session_shutdown","session_id":"pi-two"}"#,
            12000,
        ),
    ] {
        let event = decode_hook(payload.as_bytes()).unwrap();
        storage
            .with_binding_transaction::<_, StorageError>(|r| {
                let prior = r.entry_by_id(ID)?.unwrap().binding.unwrap();
                let next = event
                    .propose(&prior.session, &runtime, RuntimeLiveness::Alive)
                    .unwrap();
                assert!(r.set_session_state(BINDING, &prior.session, &next)?);
                if event.starting() {
                    let mut prefs = r.session_preferences(ID)?;
                    prefs.launched(&harness);
                    prefs.remember(harness.clone(), mode.clone(), event.session().clone());
                    let remembered = prefs.remembered.as_mut().unwrap();
                    remembered.state = event.driver_state(remembered.state.as_ref(), now);
                    assert!(r.set_session_preferences(ID, &prefs)?);
                }
                Ok(())
            })
            .unwrap();
        for table in ["bindings", "identity_session_preferences"] {
            let args: String = db
                .query_row(
                    &format!("SELECT group_concat(name) FROM pragma_table_info('{table}')"),
                    [],
                    |r| r.get(0),
                )
                .unwrap();
            let json: String = db
                .query_row(
                    &format!("SELECT json_array({args}) FROM {table}"),
                    [],
                    |r| r.get(0),
                )
                .unwrap();
            println!("{json}");
        }
    }
    storage.close().unwrap();
}

fn managed_rows() {
    let root = std::env::args().nth(1).unwrap();
    for end in [true, false] {
        let parent = Path::new(&root).join(if end { "early-end" } else { "conflict" });
        assert!(parent.is_absolute() && parent.read_dir().unwrap().next().is_none());
        let path = parent.join("tmt.db");
        let mut storage = Storage::open(&path).unwrap();
        let db = Connection::open(&path).unwrap();
        db.execute_batch(SEED).unwrap();
        let owner = ProcessIncarnation::new(42, "owner-start").unwrap();
        let runtime = ProcessIncarnation::new(120, "pi-runtime").unwrap();
        let driver = HarnessId::new("pi").unwrap();
        let event=decode_hook(br#"{"event":"session_start","session_id":"pi-one","reason":"startup","model":"fixture/model","startup_ready":true}"#).unwrap();
        storage
            .with_binding_transaction::<_, StorageError>(|r| {
                let binding = r.entry_by_id(ID)?.unwrap().binding.unwrap();
                assert!(r.begin_launch_observation(&binding, &owner, &driver, 9000)?);
                let intent = r.launch_observation(BINDING, &owner)?.unwrap();
                assert!(r.launch_preferences_match(&intent)?);
                let mut next = intent.clone();
                next.status = LaunchStatus::Pending;
                next.pending = Some(PendingStart {
                    process: runtime.clone(),
                    transition: event.transition,
                    session: event.session.clone(),
                    mode: RuntimeMode::new("default").unwrap(),
                    state: event.launch_state(None, &runtime, true, 10000),
                    observed_at_ms: 10000,
                });
                next.diagnostic = Some(SessionLearningDiagnostic::new(
                    SessionLearningStep::Storage,
                    SessionLearningReason::NotAdmitted,
                ));
                assert!(r.set_launch_observation(&intent, &next)?);
                Ok(())
            })
            .unwrap();
        report(&db, "pending");
        storage
            .with_binding_transaction::<_, StorageError>(|r| {
                let current = r.launch_observation(BINDING, &owner)?.unwrap();
                let mut next = current.clone();
                let reason = if end {
                    next.pending.as_mut().unwrap().transition = SessionTransition::Ended;
                    SessionLearningReason::LaunchEnded
                } else {
                    next.status = LaunchStatus::Settled;
                    next.pending = None;
                    SessionLearningReason::Conflict
                };
                next.diagnostic = Some(SessionLearningDiagnostic::new(
                    SessionLearningStep::Storage,
                    reason,
                ));
                assert!(r.set_launch_observation(&current, &next)?);
                Ok(())
            })
            .unwrap();
        report(&db, if end { "early-end" } else { "conflict" });
        if end {
            storage
                .with_binding_transaction::<_, StorageError>(|r| {
                    let prior = r.entry_by_id(ID)?.unwrap().binding.unwrap();
                    let intent = r.launch_observation(BINDING, &owner)?.unwrap();
                    let pending = intent
                        .pending_for(&owner, &runtime, &driver, 11_000)
                        .unwrap();
                    let key = ObservedSessionKey {
                        incarnation: runtime.clone(),
                        provider_session: Some(pending.session.clone()),
                    };
                    let next = prior
                        .session
                        .admit_launched(
                            key.clone(),
                            owner.clone(),
                            SessionTransition::Started,
                            RuntimeLiveness::Alive,
                            RuntimeLiveness::Alive,
                        )
                        .unwrap();
                    let ended = next.transition(&key, pending.transition, None).unwrap();
                    assert!(r.set_session_state(BINDING, &prior.session, &ended)?);
                    let mut prefs = r.session_preferences(ID)?;
                    prefs.launched(&driver);
                    prefs.remember(
                        driver.clone(),
                        pending.mode.clone(),
                        pending.session.clone(),
                    );
                    prefs.remembered.as_mut().unwrap().state = pending.state.clone();
                    prefs.channel = Some(false);
                    assert!(r.set_session_preferences(ID, &prefs)?);
                    let mut settled = intent.clone();
                    settled.status = LaunchStatus::Admitted;
                    settled.pending = None;
                    settled.diagnostic = None;
                    assert!(r.set_launch_observation(&intent, &settled)?);
                    Ok(())
                })
                .unwrap();
            for table in [
                "bindings",
                "identity_session_preferences",
                "launch_observations",
            ] {
                let cols: String = db
                    .query_row(
                        &format!("SELECT group_concat(name) FROM pragma_table_info('{table}')"),
                        [],
                        |r| r.get(0),
                    )
                    .unwrap();
                let row: String = db
                    .query_row(
                        &format!("SELECT json_array({cols}) FROM {table}"),
                        [],
                        |r| r.get(0),
                    )
                    .unwrap();
                println!("admitted {row}");
            }
        }
        storage.close().unwrap();
    }
}
fn report(db: &Connection, label: &str) {
    let cols: String = db
        .query_row(
            "SELECT group_concat(name) FROM pragma_table_info('launch_observations')",
            [],
            |r| r.get(0),
        )
        .unwrap();
    let row: String = db
        .query_row(
            &format!("SELECT json_array({cols}) FROM launch_observations"),
            [],
            |r| r.get(0),
        )
        .unwrap();
    let state:(String,i64)=db.query_row("SELECT runtime_state,(SELECT count(*) FROM identity_session_preferences) FROM bindings",[],|r|Ok((r.get(0)?,r.get(1)?))).unwrap();
    assert_eq!(state, ("unknown".into(), 0));
    println!("{label} {row}");
}

fn replacement_rows() {
    let root = std::env::args().nth(1).unwrap();
    let driver = HarnessId::new("pi").unwrap();
    let mode = RuntimeMode::new("default").unwrap();
    let candidate = ProcessIncarnation::new(120, "reused-120").unwrap();
    let event = decode_hook(br#"{"event":"session_start","session_id":"pi-one","reason":"resume","model":"fixture/model"}"#).unwrap();
    for (name, transition, state, liveness) in [
        ("gone", "started", "running", RuntimeLiveness::Gone),
        ("alive-ended", "ended", "unknown", RuntimeLiveness::Alive),
    ] {
        let parent = Path::new(&root).join(name);
        assert!(parent.is_absolute() && parent.read_dir().unwrap().next().is_none());
        let path = parent.join("tmt.db");
        let mut storage = Storage::open(&path).unwrap();
        let db = Connection::open(&path).unwrap();
        db.execute_batch(SEED).unwrap();
        db.execute(
            "UPDATE bindings SET runtime_state=?1,last_transition=?2,runtime_pid=120,
             runtime_start_identity='pi-runtime',observed_provider_session_id='pi-one',
             launch_owner_pid=42,launch_owner_start_identity='owner'",
            [state, transition],
        )
        .unwrap();
        db.execute(
            "INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
             runtime_mode,provider_session_id,channel) VALUES (?1,'pi','pi','default','pi-one',0)", [ID],
        ).unwrap();
        db.execute(
            "INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,
             runtime_start,created_ms) VALUES ('old-pi-capture',?1,?2,'pi','pi-one',120,'pi-runtime',9000)",
            [ID, BINDING],
        ).unwrap();
        let candidate = if name == "gone" {
            candidate.clone()
        } else {
            ProcessIncarnation::new(121, "pi-next").unwrap()
        };
        storage
            .with_binding_transaction::<_, StorageError>(|r| {
                let prior = r.entry_by_id(ID)?.unwrap().binding.unwrap();
                let next = event.propose(&prior.session, &candidate, liveness).unwrap();
                assert!(next.launch_owner.is_none());
                assert!(r.set_session_state(BINDING, &prior.session, &next)?);
                let mut prefs = r.session_preferences(ID)?;
                prefs.launched(&driver);
                prefs.remember(driver.clone(), mode.clone(), event.session().clone());
                let remembered = prefs.remembered.as_mut().unwrap();
                remembered.state = event.driver_state(remembered.state.as_ref(), 11000);
                assert!(r.set_session_preferences(ID, &prefs)?);
                Ok(())
            })
            .unwrap();
        for table in ["bindings", "identity_session_preferences"] {
            let columns: String = db
                .query_row(
                    &format!("SELECT group_concat(name) FROM pragma_table_info('{table}')"),
                    [],
                    |row| row.get(0),
                )
                .unwrap();
            let doc: String = db
                .query_row(
                    &format!("SELECT json_array({columns}) FROM {table}"),
                    [],
                    |row| row.get(0),
                )
                .unwrap();
            println!("{doc}");
        }
        let closed: i64 = db
            .query_row(
                "SELECT closed_ms FROM capture_batches WHERE id='old-pi-capture'",
                [],
                |row| row.get(0),
            )
            .unwrap();
        assert!(closed >= 9000);
        storage.close().unwrap();
    }
}

fn activity_rows() {
    use tmt_adapters::runtime::driver_state::after_activity;
    use tmt_core::binding::session::{
        DriverState, ProviderSessionId,
        activity::{Event, EventKind},
    };
    let session = ProviderSessionId::new("pi-one").unwrap();
    let process = ProcessIncarnation::new(120, "pi-runtime").unwrap();
    let initial = DriverState::new(
        6,
        r#"{"model":"fixture/start","noStartupIdle":{"session":"pi-one","pid":120,"start":"pi-runtime"}}"#,
    ).unwrap();
    let observe = |previous: &DriverState, kind, model, now| {
        after_activity(
            Some(previous),
            &session,
            &process,
            &Event { kind, turn: None },
            model,
            now,
        )
    };
    assert!(
        observe(
            &initial,
            EventKind::InputPrompt { initial: false },
            None,
            11000
        )
        .is_none()
    );
    assert!(observe(&initial, EventKind::TurnEnded, None, 11000).is_none());
    let waiting = observe(
        &initial,
        EventKind::InputPrompt { initial: true },
        Some("fixture/wait"),
        12000,
    )
    .unwrap();
    assert!(
        observe(
            &waiting,
            EventKind::InputPrompt { initial: true },
            None,
            12100
        )
        .is_none()
    );
    assert!(observe(&waiting, EventKind::ToolFinished, None, 11999).is_none());
    let idle = observe(&waiting, EventKind::TurnEnded, None, 13000).unwrap();
    let working = observe(
        &waiting,
        EventKind::ToolFinished,
        Some("fixture/tool"),
        14000,
    )
    .unwrap();
    assert!(observe(&idle, EventKind::ToolFinished, None, 15000).is_none());
    for state in [waiting, idle, working] {
        println!("{} {}", state.version(), state.document());
    }
}

fn prompt_rows() {
    use std::time::{Duration, Instant};
    use tmt_adapters::{
        runtime::driver_state::after_activity,
        storage::{RuntimeObservation, TurnBoundary},
    };
    use tmt_core::binding::session::activity::{Event, EventKind};
    let root = std::env::args().nth(1).unwrap();
    let parent = Path::new(&root);
    assert!(parent.is_absolute() && parent.read_dir().unwrap().next().is_none());
    let path = parent.join("tmt.db");
    let mut storage = Storage::open(&path).unwrap();
    let db = Connection::open(&path).unwrap();
    db.execute_batch(SEED).unwrap();
    db.execute_batch(
        "UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=120,
         runtime_start_identity='pi-runtime',observed_provider_session_id='pi-one',
         launch_owner_pid=42,launch_owner_start_identity='owner'",
    )
    .unwrap();
    db.execute(
        "INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
         runtime_mode,provider_session_id,channel,driver_state_version,driver_state)
         VALUES (?1,'pi','pi','default','pi-one',0,6,?2)",
        [ID, r#"{"model":"fixture/start","noStartupIdle":{"session":"pi-one","pid":120,"start":"pi-runtime"}}"#],
    ).unwrap();
    let earlier = tmt_adapters::request_runtime::wall_time_ms() - 1000;
    db.execute(
        "INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,
         runtime_start,created_ms) VALUES ('old-pi-capture',?1,?2,'pi','pi-one',120,'pi-runtime',?3)",
        rusqlite::params![ID, BINDING, i64::try_from(earlier).unwrap()],
    ).unwrap();
    let expected = Storage::context_by_identity(&path, ID, 12000)
        .unwrap()
        .unwrap();
    let mut preferences = expected.preferences.clone();
    let remembered = preferences.remembered.as_mut().unwrap();
    remembered.state = after_activity(
        remembered.state.as_ref(),
        &remembered.provider_session,
        &ProcessIncarnation::new(120, "pi-runtime").unwrap(),
        &Event {
            kind: EventKind::TurnStarted,
            turn: None,
        },
        Some("fixture/model"),
        12000,
    );
    assert!(
        storage
            .commit_runtime_observation(RuntimeObservation {
                expected: &expected,
                preferences: &preferences,
                remember_source: false,
                locator: None,
                sampled: false,
                consumption: None,
                family: None,
                response: None,
                boundary: Some(TurnBoundary::StartedWithoutPrompt { turn: None }),
                now_ms: 12000,
                deadline: Instant::now() + Duration::from_secs(2),
            })
            .unwrap()
    );
    let (version, state): (u16, String) = db
        .query_row(
            "SELECT driver_state_version,driver_state FROM identity_session_preferences",
            [],
            |row| Ok((row.get(0)?, row.get(1)?)),
        )
        .unwrap();
    let batch: String = db
        .query_row(
            "SELECT json_array(identity_id,binding_id,driver,session_id,runtime_pid,
            runtime_start,provider_turn,kept_owner_identity_id,
            created_ms=(SELECT closed_ms FROM capture_batches WHERE id='old-pi-capture'))
         FROM capture_batches WHERE closed_ms IS NULL",
            [],
            |row| row.get(0),
        )
        .unwrap();
    println!("{version} {state}\n{batch}");
    storage.close().unwrap();
}

fn capture_rows() {
    use std::time::{Duration, Instant};
    use tmt_adapters::{
        runtime::hook_protocol::ActivityObservation,
        storage::{
            ResponseCapture, TurnCapture,
            hook_queue::{CaptureEvent, CaptureFollowUp, CaptureResult},
        },
    };
    use tmt_core::{
        binding::session::activity::{Event, EventKind},
        responses::FinalText,
    };
    let root = std::env::args().nth(1).unwrap();
    let parent = Path::new(&root);
    assert!(parent.is_absolute() && parent.read_dir().unwrap().next().is_none());
    let path = parent.join("tmt.db");
    let mut storage = Storage::open(&path).unwrap();
    let db = Connection::open(&path).unwrap();
    db.execute_batch(SEED).unwrap();
    db.execute_batch(
        "UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=120,
         runtime_start_identity='pi-runtime',observed_provider_session_id='pi-one'",
    )
    .unwrap();
    db.execute(
        "INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
         runtime_mode,provider_session_id,channel,driver_state_version,driver_state)
         VALUES (?1,'pi','pi','default','pi-one',0,3,?2)",
        [ID, r#"{"model":"fixture/start","activity":{"session":"pi-one","pid":120,"start":"pi-runtime","state":"working","turn":null,"sinceMs":12000,"lastActivityMs":12000}}"#],
    ).unwrap();
    db.execute(
        "INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,
         runtime_start,created_ms) VALUES ('old-pi-capture',?1,?2,'pi','pi-one',120,'pi-runtime',9000)",
        [ID, BINDING],
    ).unwrap();
    let expected = Storage::context_by_identity(&path, ID, 13000)
        .unwrap()
        .unwrap();
    db.execute_batch(
        "UPDATE identity_session_preferences
         SET driver_state_version=6,driver_state=json_set(driver_state,'$.activity.state','waiting',
           '$.activity.lastActivityMs',12001,'$.noStartupIdle',json_object('session','pi-one','pid',120,'start','pi-runtime'))",
    ).unwrap();
    let activity = ActivityObservation {
        event: Event {
            kind: EventKind::TurnEnded,
            turn: None,
        },
        model: Some("fixture/settled".into()),
    };
    let event = CaptureEvent::prepare(
        &path,
        &TurnCapture {
            expected: &expected,
            process: &ProcessIncarnation::new(120, "pi-runtime").unwrap(),
            activity: &activity,
            response: Some(ResponseCapture {
                text: FinalText::new("Pi final 🐈").unwrap(),
            }),
            interrupted: false,
            now_ms: 13000,
            deadline: Instant::now() + Duration::from_secs(2),
        },
        CaptureFollowUp::default(),
    )
    .unwrap();
    assert_eq!(event.admission(), CaptureResult::Committed);
    assert_eq!(event.recorded_batch(), Some("old-pi-capture"));
    assert_eq!(
        storage.ingest_hook_capture(&event).unwrap(),
        CaptureResult::Committed
    );
    assert_eq!(
        storage.ingest_hook_capture(&event).unwrap(),
        CaptureResult::Committed
    );
    for table in [
        "identity_session_preferences",
        "recent_responses",
        "capture_entries",
    ] {
        let fields: String = db
            .query_row(
                &format!("SELECT group_concat(name) FROM pragma_table_info('{table}')"),
                [],
                |r| r.get(0),
            )
            .unwrap();
        let values: String = db
            .query_row(
                &format!("SELECT json_array({fields}) FROM {table}"),
                [],
                |r| r.get(0),
            )
            .unwrap();
        println!("{values}");
    }
    storage.close().unwrap();
}
