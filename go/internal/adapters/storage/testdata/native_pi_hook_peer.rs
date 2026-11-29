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

fn main() {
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
