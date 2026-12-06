use super::*;
use std::{fs, os::unix::fs::DirBuilderExt, path::PathBuf};

struct World(PathBuf);
impl World {
    fn new() -> Self {
        static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
        let path = std::env::temp_dir().join(format!(
            "ops-state-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
        ));
        fs::create_dir(&path).unwrap();
        Self(path)
    }
    fn root(&self) -> PathBuf {
        self.0.join("ops")
    }
    fn slot(&self, limit: u64) -> Slot {
        Slot {
            kind: "test",
            key: "one".into(),
            limit,
        }
    }
}
impl Drop for World {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn keep(bytes: Option<&[u8]>) -> Result<Option<Vec<u8>>, String> {
    Ok(bytes.map(<[u8]>::to_vec))
}

#[test]
fn an_absent_database_reads_as_nothing_and_creates_nothing() {
    let world = World::new();
    assert!(Database::open_existing(&world.root()).unwrap().is_none());
    assert!(!world.root().exists());
    // The directory alone is not enough either: only a database is.
    fs::DirBuilder::new()
        .mode(0o700)
        .create(world.root())
        .unwrap();
    assert!(Database::open_existing(&world.root()).unwrap().is_none());
    assert!(!world.root().join("ops.db").exists());
}

#[test]
fn a_document_over_its_limit_is_refused_and_the_stored_one_stays() {
    let world = World::new();
    let slot = world.slot(8);
    let mut database = Database::open(&world.root()).unwrap();
    database
        .update(
            &slot,
            |_| Ok::<_, String>((Some(b"small".to_vec()), ())),
            |(), _| Ok(()),
        )
        .map_err(|_| ())
        .unwrap();
    let Err(StateFailure::Refused(refusal)) = database.update(
        &slot,
        |_| Ok::<_, String>((Some(b"far too large".to_vec()), ())),
        |(), _| Ok(()),
    ) else {
        panic!("an oversized document must be refused");
    };
    assert!(refusal.message.contains("limit"), "{}", refusal.message);
    assert_eq!(
        database.read(&slot, keep).map_err(|_| ()).unwrap(),
        Some(b"small".to_vec())
    );
}

#[test]
fn only_a_newer_history_is_reported_as_newer() {
    let world = World::new();
    drop(Database::open(&world.root()).unwrap());
    let connection = rusqlite::Connection::open(world.root().join("ops.db")).unwrap();
    connection
        .execute(
            "INSERT INTO _tmt_state_migrations(version, name, sql) SELECT MAX(version) + 1, 'later', 'SELECT 1' FROM _tmt_state_migrations",
            [],
        )
        .unwrap();
    let Err(refusal) = Database::open(&world.root()).map(|_| ()) else {
        panic!("a newer database must be refused");
    };
    assert_eq!(refusal.cause, Cause::Newer);
    assert!(
        refusal.message.contains("Upgrade Ops"),
        "{}",
        refusal.message
    );

    // History that is not a prefix of this binary's is something else, not "newer".
    connection
        .execute("DELETE FROM _tmt_state_migrations WHERE name = 'later'", [])
        .unwrap();
    connection
        .execute("UPDATE _tmt_state_migrations SET name = 'other'", [])
        .unwrap();
    let Err(refusal) = Database::open(&world.root()).map(|_| ()) else {
        panic!("a foreign history must be refused");
    };
    assert_eq!(refusal.cause, Cause::Failed);
    assert!(Database::open_existing(&world.root()).is_err());
}

#[test]
fn a_newer_database_is_told_by_the_leaf_not_by_its_display_text() {
    let lookalike = StateError::Migration {
        path: PathBuf::from("/data/ops/ops.db"),
        reason: "store is newer than this binary, or so a message says",
    };
    assert_eq!(Refusal::from(lookalike).cause, Cause::Failed);
}
