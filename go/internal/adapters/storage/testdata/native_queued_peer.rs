//! Private mixed-DB oracle for GO1-42/43/44. See go/PORTING.md.
use rusqlite::{Connection, params};
use std::{
    path::Path,
    process::{Command, id},
    time::{Duration, Instant},
};
use tmt_adapters::{
    config::ConfigPaths,
    process::{
        SupervisedProbeRunner,
        runtime::{ProcessObservation, observe_runtime_process},
    },
    request_runtime::wall_time_ms,
    runtime::hook_protocol::{ActivityObservation, HookLaunch},
    storage::{
        ResponseCapture, Storage, StorageError, StorageErrorCode, TurnCapture,
        hook_queue::{
            CaptureEvent, CaptureFollowUp, CaptureLearning, CapturePublication, CaptureResult,
            HookQueue,
        },
    },
};
use tmt_core::{
    binding::session::activity::{Event, EventKind},
    endpoint::ProcessIncarnation,
    identity::{Lifetime, create_or_resolve},
};

fn main() {
    let mut args = std::env::args().skip(1);
    let worker = args.next().unwrap();
    if worker == "unpublished-capture" {
        let database = args.next().unwrap();
        let event: CaptureEvent = serde_json::from_str(&args.next().unwrap()).unwrap();
        assert!(args.next().is_none());
        CapturePublication::Unpublished(StorageError::new(
            StorageErrorCode::Permission,
            "private fixture queue refusal",
        ))
        .record_failure(
            Path::new(&database),
            &event,
            Instant::now() + Duration::from_secs(2),
        )
        .unwrap();
        println!("recorded");
        return;
    }
    if worker == "diagnostic" {
        let database = args.next().unwrap();
        let learning: CaptureLearning = serde_json::from_str(&args.next().unwrap()).unwrap();
        let follow_up = CaptureFollowUp {
            usage: false,
            transcript: None,
            learning: Some(learning),
        };
        match CaptureEvent::diagnostic(Path::new(&database), follow_up) {
            Ok(event) => println!("{}", serde_json::to_string(&event).unwrap()),
            Err(_) => println!("refused"),
        }
        return;
    }
    let root = args.next().unwrap();
    let root = Path::new(&root);
    assert!(
        root.is_absolute() && root.read_dir().unwrap().next().is_none(),
        "fixture requires an empty absolute private root"
    );
    let paths = ConfigPaths::resolve(root, root, Some(root), None);
    let db_path = paths.database;
    let provider = root.join("fake-provider");
    let project = provider.join("projects/fixture");
    std::fs::create_dir_all(&project).unwrap();
    let source = project.join("session.jsonl");
    let marker = "PRIVATE-FAKE-TRANSCRIPT-MESSAGE";
    std::fs::write(&source, format!("{}\n", serde_json::json!({
        "type":"assistant","requestId":"request-1","message":{
            "id":"m1","model":"claude-sonnet","content":[{"type":"text","text":marker}],
            "usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}
    }))).unwrap();
    std::fs::write(provider.join("settings.json"), r#"{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/tmt' __hook claude","timeout":3}]}]}}"#).unwrap();

    let mut storage = Storage::open(&db_path).unwrap();
    let identity = create_or_resolve(&mut storage, "Mixed Queue", Lifetime::Saved)
        .unwrap()
        .identity
        .id;
    storage.close().unwrap();
    let db = Connection::open(&db_path).unwrap();
    let owner_pid = u64::from(id());
    let ProcessObservation::Live(owner) = observe_runtime_process(
        &SupervisedProbeRunner,
        owner_pid,
        Instant::now() + Duration::from_secs(2),
    )
    .unwrap() else {
        panic!("native probe lacks its own exact process");
    };
    let binding = "b0a35e44-1622-4e56-8881-fc3ff08267eb";
    let now = wall_time_ms();
    db.execute("INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,pane_pid,bound_at,last_verified_at,runtime_state,last_transition,runtime_pid,runtime_start_identity,observed_provider_session_id,launch_owner_pid,launch_owner_start_identity) VALUES(?1,?2,'tmux','%1','fixture-server','/tmp/private-fixture-socket',10,'start',11,'1','1','running','started',120,'runtime','fixture-session',?3,?4)", params![binding,&identity,owner_pid as i64,owner.start_identity()]).unwrap();
    db.execute("INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state) VALUES(?1,'claude','claude','default','fixture-session',3,json_object('activity',json_object('session','fixture-session','pid',120,'start','runtime','state','working','turn',NULL,'sinceMs',?2,'lastActivityMs',?2)))",params![&identity, (now-1) as i64]).unwrap();
    db.execute("INSERT INTO launch_observations(binding_id,preferences_fingerprint,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status) VALUES(?1,?2,?3,?4,'claude',1,2000000000000,'admitted')",params![binding,"a".repeat(64),owner_pid as i64,owner.start_identity()]).unwrap();
    db.execute(
        "INSERT INTO wake_turns(identity_id,started_ms) VALUES(?1,?2)",
        params![&identity, (now - 1) as i64],
    )
    .unwrap();

    let launch = HookLaunch {
        identity_id: identity.clone(),
        binding_id: binding.into(),
        owner_pid,
        owner_start: owner.start_identity().into(),
        startup_input: false,
    };
    let diagnostic = CaptureEvent::diagnostic(
        &db_path,
        CaptureFollowUp {
            usage: false,
            transcript: None,
            learning: Some(CaptureLearning {
                launch,
                provider: "claude".into(),
                step: Some("storage".into()),
                detail: Some("refused:turn:Stop".into()),
                failure: None,
            }),
        },
    )
    .unwrap();

    let expected = Storage::context_by_identity(&db_path, &identity, now)
        .unwrap()
        .unwrap();
    let runtime = ProcessIncarnation::new(120, "runtime").unwrap();
    let activity = ActivityObservation {
        event: Event {
            kind: EventKind::TurnEnded,
            turn: None,
        },
        model: None,
    };
    let usage = CaptureEvent::prepare(
        &db_path,
        &TurnCapture {
            expected: &expected,
            process: &runtime,
            activity: &activity,
            response: Some(ResponseCapture {
                text: tmt_core::responses::FinalText::new("fixture final").unwrap(),
            }),
            interrupted: false,
            now_ms: now,
            deadline: Instant::now() + Duration::from_secs(2),
        },
        CaptureFollowUp {
            usage: true,
            transcript: Some(source.clone()),
            learning: None,
        },
    )
    .unwrap();
    assert_eq!(usage.admission(), CaptureResult::Committed);
    let queue = HookQueue::open(&db_path, Duration::from_millis(100)).unwrap();
    queue.enqueue(&diagnostic).unwrap();
    queue.enqueue(&usage).unwrap();
    drop(queue);
    let worker = Command::new(worker)
        .args(["__flush", diagnostic.id()])
        .env("TMT_HOME", root)
        .env("CLAUDE_CONFIG_DIR", &provider)
        .env_remove("TMUX")
        .env_remove("TMUX_PANE")
        .output()
        .unwrap();
    assert!(
        worker.status.success() && worker.stdout == b"R",
        "worker: {:?}",
        worker
    );
    let queue = HookQueue::open(&db_path, Duration::from_millis(100)).unwrap();
    assert!(queue.next().unwrap().is_none());

    let receipts: i64 = db
        .query_row(
            "SELECT count(*) FROM hook_capture_receipts WHERE event_id IN (?1,?2)",
            params![diagnostic.id(), usage.id()],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(receipts, 2);
    let detail: String = db
        .query_row(
            "SELECT detail FROM launch_observations WHERE binding_id=?",
            [binding],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(detail, "refused:turn:Stop");
    let (driver, session, locator, latest): (String, String, String, String) = db
        .query_row(
            "SELECT driver,session,locator,latest FROM consumption_sources WHERE identity_id=?",
            [&identity],
            |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?, r.get(3)?)),
        )
        .unwrap();
    assert_eq!(
        (&*driver, &*session, &*locator),
        ("claude", "fixture-session", "fixture/session.jsonl")
    );
    assert!(!latest.contains(marker) && !latest.contains(source.to_str().unwrap()));
    let ended: i64 = db
        .query_row(
            "SELECT ended_ms FROM wake_turns WHERE identity_id=?",
            [&identity],
            |r| r.get(0),
        )
        .unwrap();
    assert_eq!(ended, now as i64);
    println!(
        "queue=0 receipts={receipts} diagnostic={detail} relative_locator={locator} wake_closed=true"
    );
}
