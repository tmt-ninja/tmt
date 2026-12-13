use std::time::{Duration, Instant};

use rusqlite::{Connection, Transaction, TransactionBehavior, params};
use tmt_core::limits::MAX_JS_SAFE_INTEGER;

use super::errors::{StorageError, StorageErrorCode, classify, incompatible};

#[cfg(test)]
mod agy_capture_tests;
#[cfg(test)]
mod announcement_tests;
#[cfg(test)]
mod auto_name_tests;
#[cfg(test)]
mod board_scope_tests;
#[cfg(test)]
mod change_cursor_tests;
#[cfg(test)]
mod digest_hold_tests;
#[cfg(test)]
mod digest_tests;
#[cfg(test)]
mod dispatch_tests;
mod host_names;
#[cfg(test)]
mod host_names_tests;
#[cfg(test)]
mod host_tests;
#[cfg(test)]
#[path = "identity_lifetime_tests.rs"]
mod identity_lifetime_tests;
#[cfg(test)]
mod local_block_tests;
#[cfg(test)]
mod notification_tests;
#[cfg(test)]
mod orchestration_job_tests;
#[cfg(test)]
mod orchestration_receiving_tests;
#[cfg(test)]
mod orchestration_wake_tests;
#[cfg(test)]
mod pane_incarnation_tests;
#[cfg(test)]
mod prop_pack_tests;
#[cfg(test)]
mod read_only_open_tests;
#[cfg(test)]
mod receipt_tests;
#[cfg(test)]
mod remote_response_tests;
#[cfg(test)]
mod remote_route_tests;
#[cfg(test)]
mod request_delivery_mode_tests;
#[cfg(test)]
mod request_history_tests;
#[cfg(test)]
mod request_origin_tests;
#[cfg(test)]
mod request_passthrough_tests;
#[cfg(test)]
mod request_room_tests;
#[cfg(test)]
mod request_turn_tests;
#[cfg(test)]
mod rollup_account_tests;
#[cfg(test)]
mod room_tests;
#[cfg(test)]
mod saved_terminal_tests;
#[cfg(test)]
mod session_detail_tests;
#[cfg(test)]
mod session_tests;
#[cfg(test)]
mod storage_cutover_tests;
#[cfg(test)]
mod test_support;
#[cfg(test)]
mod typed_checklist_tests;
#[cfg(test)]
mod whiteboard_snapshot_tests;
#[cfg(test)]
mod whiteboard_tests;
#[cfg(test)]
mod world_layout_tests;
#[cfg(test)]
mod writer_wait_tests;

/// Use the actual predecessor schemas, never a subtraction from today's inventory.
#[cfg(test)]
pub(super) fn seed_hook_predecessor(connection: &mut Connection) {
    test_support::seed_history(connection);
    apply_identity_lifetime(connection, &MIGRATIONS[8]).unwrap();
}

/// Actual predecessor of the hook-queue receipt/bootstrap migration. Tests must
/// build this history, never subtract fields from today's schema.
#[cfg(test)]
pub(super) fn seed_capture_queue_predecessor(connection: &mut Connection) {
    apply_through(connection, 83).unwrap();
}

struct Migration {
    path: &'static str,
    name: &'static str,
    sql: &'static str,
}

macro_rules! migration {
    ($name:literal, $path:literal) => {
        Migration {
            path: concat!("rust/crates/tmt-adapters/src/storage/", $path),
            name: $name,
            sql: include_str!($path),
        }
    };
}

const MIGRATIONS: &[Migration] = &[
    migration!(
        "create durable identities and transient tmux bindings",
        "schema/001.sql"
    ),
    migration!("create optional identity role profiles", "schema/002.sql"),
    migration!("create durable identity preambles", "schema/003.sql"),
    migration!(
        "create request attempts and preamble cadence counters",
        "schema/004.sql"
    ),
    migration!("create immutable request responses", "schema/005.sql"),
    migration!(
        "freeze exchange retention and response expiry horizons",
        "schema/006_columns.sql"
    ),
    migration!(
        "retain request provenance and bounded original prompts",
        "schema/007.sql"
    ),
    migration!(
        "add identity-scoped exchange attention revisions",
        "schema/008.sql"
    ),
    migration!(
        "add identity lifetimes and reusable retired names",
        "schema/009.sql"
    ),
    migration!("add durable identity retirement hooks", "schema/010.sql"),
    migration!(
        "add installation-owned local Office blocks",
        "schema/011.sql"
    ),
    migration!(
        "add durable inbox routes and recipient attention",
        "schema/012.sql"
    ),
    migration!("add searchable identity metadata", "schema/013.sql"),
    migration!("add local Office discussion board", "schema/014.sql"),
    migration!(
        "add identity-owned local Office presentation profiles",
        "schema/015.sql"
    ),
    migration!(
        "add installation-owned local Office prop catalog",
        "schema/016.sql"
    ),
    migration!(
        "add installation-owned local Office avatar catalog",
        "schema/017.sql"
    ),
    migration!(
        "admit bounded directional Office prop packs",
        "schema/018.sql"
    ),
    migration!(
        "add installation lobby target to local Office layouts",
        "schema/019.sql"
    ),
    migration!(
        "allow bounded local Office placement customization",
        "schema/020.sql"
    ),
    migration!(
        "add local whiteboard documents and operation receipts",
        "schema/021.sql"
    ),
    migration!(
        "capture immutable whiteboard revisions and annotations",
        "schema/022.sql"
    ),
    migration!(
        "retain Office request dispatch operation receipts",
        "schema/023.sql"
    ),
    migration!(
        "add explicit local Office meeting membership",
        "schema/024.sql"
    ),
    migration!(
        "distinguish inbox announcements from replyable requests",
        "schema/025.sql"
    ),
    migration!(
        "retain original room context on durable requests",
        "schema/026.sql"
    ),
    migration!("index retained request conversations", "schema/027.sql"),
    migration!(
        "add atomic user-built Office world layouts",
        "schema/028.sql"
    ),
    migration!(
        "add identity-owned expiring self-reported status",
        "schema/029.sql"
    ),
    migration!(
        "extend shared Office discussions with room scopes",
        "schema/030.sql"
    ),
    migration!(
        "retain retired meeting rooms without accepting new work",
        "schema/031.sql"
    ),
    migration!(
        "track advisory wake attempts on durable inbox requests",
        "schema/032.sql"
    ),
    migration!(
        "separate remembered harness preferences from binding runtime observations",
        "schema/033.sql"
    ),
    migration!(
        "retain foreground launch ownership for binding runtime observations",
        "schema/034.sql"
    ),
    migration!(
        "claim originator reply and detached timeout hints",
        "schema/035.sql"
    ),
    migration!(
        "record extension storage cutovers and fence moved Office rows",
        "schema/036.sql"
    ),
    migration!(
        "keep driver-owned resume state beside remembered sessions",
        "schema/037.sql"
    ),
    migration!(
        "mark resume launches pending until a provider start confirms them",
        "schema/038.sql"
    ),
    migration!(
        "admit a second terminal host in bindings, request fences and host servers",
        "schema/039.sql"
    ),
    migration!(
        "advance one change cursor on every change to core-owned records",
        "schema/040.sql"
    ),
    migration!(
        "admit any approved host driver in bindings, request fences and host servers",
        "schema/041.sql"
    ),
    migration!(
        "record the observed pane process incarnation beside each binding's pane pid",
        "schema/042.sql"
    ),
    migration!(
        "record explicit automatic identity name provenance",
        "schema/043.sql"
    ),
    migration!(
        "persist pane reply notice batches and one-shot worker claims",
        "schema/044.sql"
    ),
    migration!(
        "remember runtime channel preference for exact resume",
        "schema/045.sql"
    ),
    migration!(
        "retain bounded consumption sources and timestamped history",
        "schema/046.sql"
    ),
    migration!(
        "index originator results by final submission time",
        "schema/047.sql"
    ),
    migration!(
        "retain originator withdrawal of unanswered requests",
        "schema/048.sql"
    ),
    migration!(
        "hold focus delivery and seal ordered checklists",
        "schema/049.sql"
    ),
    migration!(
        "retain consumption cache-write and per-turn model attribution",
        "schema/050.sql"
    ),
    migration!(
        "retain digest due ranges, arrival context and successful delivery counters",
        "schema/051.sql"
    ),
    migration!(
        "retain content-free exchange flow aggregates",
        "schema/052.sql"
    ),
    migration!(
        "retain checklist settlement order and delivery inputs",
        "schema/053.sql"
    ),
    migration!(
        "keep a 30-day five-minute consumption rollup",
        "schema/054.sql"
    ),
    migration!("retain recent provider-final responses", "schema/055.sql"),
    migration!(
        "keep the last credit balance and service tier per consumption rollup bucket",
        "schema/056.sql"
    ),
    migration!(
        "record whether a person or automation made each request",
        "schema/057.sql"
    ),
    migration!(
        "follow the Codex sessions a bound session started as part of its seat",
        "schema/058.sql"
    ),
    migration!(
        "record whether a request is a request or a person's passthrough text",
        "schema/059.sql"
    ),
    migration!(
        "keep the turn output a person's passthrough message earned",
        "schema/060.sql"
    ),
    migration!(
        "record how long a digest rule keeps a member's oldest held message",
        "schema/061.sql"
    ),
    migration!(
        "retain an inactive resume record per driver",
        "schema/062.sql"
    ),
    migration!(
        "record refused runtime starts on their binding",
        "schema/063.sql"
    ),
    migration!(
        "index the passthrough turns an originator has had answered",
        "schema/064.sql"
    ),
    migration!("let a request carry a remote route", "schema/065.sql"),
    migration!("let a final answer a remote request", "schema/066.sql"),
    migration!(
        "retain early provider starts until exact launch admission",
        "schema/067.sql"
    ),
    migration!(
        "confirm a checklist only when a prompt carries it",
        "schema/068.sql"
    ),
    migration!(
        "mark a passthrough folded into a running turn",
        "schema/069.sql"
    ),
    migration!(
        "record the turn that began after a request was handed over",
        "schema/070.sql"
    ),
    migration!(
        "keep an agent's answers 7 days, 16 KiB each, and say what was dropped",
        "schema/071.sql"
    ),
    migration!(
        "name the retained final a captured passthrough answer came from",
        "schema/072.sql"
    ),
    migration!(
        "store orchestration plans and their decision journal",
        "schema/073.sql"
    ),
    migration!(
        "count usage writes on their own cursor, so the sampler does not wake the board",
        "schema/074.sql"
    ),
    migration!(
        "let a session-learning diagnostic name what its step stopped on",
        "schema/075.sql"
    ),
    migration!(
        "record ordered conversation input batches and finals",
        "schema/076.sql"
    ),
    migration!(
        "let a session-learning diagnostic name why a decoded hook admitted nothing",
        "schema/077.sql"
    ),
    migration!(
        "publish typed configured Digest receiving",
        "schema/078.sql"
    ),
    migration!(
        "admit every full runtime in retained finals",
        "schema/079.sql"
    ),
    migration!(
        "let a session-learning diagnostic name why a Digest Stop refused",
        "schema/080.sql"
    ),
    migration!(
        "record pending orchestration wakes and summary projection",
        "schema/081.sql"
    ),
    migration!(
        "name a Stop rejected without an admitted start",
        "schema/082.sql"
    ),
    migration!(
        "reserve binding publication outside the writer",
        "schema/083.sql"
    ),
    migration!("receipt durable hook capture ingestion", "schema/084.sql"),
    migration!(
        "name bounded Digest worker and caller failure stages",
        "schema/085.sql"
    ),
    migration!(
        "record a binding that runs a plain program, not an agent",
        "schema/086.sql"
    ),
    migration!(
        "record leads, route grants and talk-limit holds",
        "schema/087.sql"
    ),
    migration!(
        "index each direction of a two-party conversation",
        "schema/088.sql"
    ),
    migration!(
        "create canonical agent jobs and legacy import receipts",
        "schema/089.sql"
    ),
    migration!(
        "record an empty Digest turn boundary while references are due",
        "schema/090.sql"
    ),
    migration!(
        "record the interactive forms a provider session waits on",
        "schema/091.sql"
    ),
    migration!(
        "stamp which identity each usage write changed",
        "schema/092.sql"
    ),
    migration!(
        "record thread roots and stamp room request changes",
        "schema/093.sql"
    ),
    migration!(
        "measure wake-up turns and the phase a held message arrived in",
        "schema/094.sql"
    ),
    migration!(
        "record the provider version of a form and when a client sent its answer",
        "schema/095.sql"
    ),
    migration!(
        "admit PerLaunch runtimes (pi) in retained finals",
        "schema/096.sql"
    ),
    migration!(
        "retain standalone terminal command results",
        "schema/097.sql"
    ),
    migration!(
        "bound channel receipt evidence to its attempt deadline",
        "schema/098.sql"
    ),
    migration!(
        "widen driver_state cap from 1024 to 4096 bytes",
        "schema/099.sql"
    ),
    migration!(
        "retain person-marked reply intent and pins",
        "schema/100.sql"
    ),
    migration!("mark confirmation-only replies quiet", "schema/101.sql"),
    migration!(
        "record capture-only replies by their typed text",
        "schema/102.sql"
    ),
    migration!(
        "hold lines agents ask to type into another member's terminal",
        "schema/103.sql"
    ),
    migration!(
        "retain digest priority, rule revisions and observed events",
        "schema/104.sql"
    ),
];

pub(super) fn apply(connection: &mut Connection) -> Result<(), StorageError> {
    apply_through(connection, MIGRATIONS.len())
}

pub(super) const VERSION: u32 = MIGRATIONS.len() as u32;

/// Compiled migration authority, with the actual Rust/SQL source closure.
/// This is not a filesystem scan or a count inferred by release tooling.
pub(super) fn compiled_schema() -> super::CompiledSchema {
    use tmt_core::content_digest::sha256;
    let mut sources = MIGRATIONS
        .iter()
        .map(|migration| super::SchemaSource {
            path: migration.path,
            sha256: sha256(migration.sql.as_bytes()),
        })
        .collect::<Vec<_>>();
    for (path, bytes) in [
        (
            "rust/crates/tmt-adapters/src/storage/migrations.rs",
            include_bytes!("migrations.rs").as_slice(),
        ),
        (
            "rust/crates/tmt-adapters/src/storage/hook_queue.rs",
            include_bytes!("hook_queue.rs").as_slice(),
        ),
        (
            "rust/crates/tmt-adapters/src/storage/migrations/host_names.rs",
            include_bytes!("migrations/host_names.rs").as_slice(),
        ),
        (
            "rust/crates/tmt-adapters/src/storage/schema/006_indexes.sql",
            include_bytes!("schema/006_indexes.sql").as_slice(),
        ),
    ] {
        sources.push(super::SchemaSource {
            path,
            sha256: sha256(bytes),
        });
    }
    sources.sort_by_key(|source| source.path);
    super::CompiledSchema {
        version: VERSION,
        sources,
    }
}

/// The number of migrations recorded as applied, read in one snapshot with no
/// write lock; None when there is no history table yet.
fn recorded_through(connection: &Connection) -> Result<Option<usize>, StorageError> {
    let snapshot = connection
        .unchecked_transaction()
        .map_err(|error| classify(error, "Read migration history"))?;
    let recorded: bool = snapshot
        .query_row(
            "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = '_migrations')",
            [],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Read migration history"))?;
    if !recorded {
        return Ok(None);
    }
    validate_table(&snapshot)?;
    validate_history(&snapshot).map(Some)
}

/// How long one wait for the migration writer lasts before the history is read.
const WRITER_SLICE: Duration = Duration::from_millis(100);

/// Takes the migration writer, or returns None once `needed` versions are
/// recorded and there is nothing left to apply.
///
/// SQLite's busy handler polls, and the opener that is migrating takes the
/// writer again right after each version commits, so a waiter can starve for
/// the whole chain. A total-time bound would then fail an opener behind a
/// healthy but slow chain (#5335). Wait in short slices and read the lock-free
/// history between them: return as soon as it is complete, restart the stall
/// clock whenever it advances, and fail with Busy only when it has not advanced
/// for `stall`, which is how a stuck writer still ends.
fn take_migration_writer<'a>(
    connection: &'a Connection,
    needed: usize,
    stall: Duration,
    what: &'static str,
) -> Result<Option<Transaction<'a>>, StorageError> {
    let result = wait_for_migration_writer(connection, needed, stall, what, Instant::now);
    connection
        .busy_timeout(super::BUSY_TIMEOUT)
        .map_err(|error| classify(error, "Configure busy timeout"))?;
    result
}

fn wait_for_migration_writer<'a>(
    connection: &'a Connection,
    needed: usize,
    stall: Duration,
    what: &'static str,
    mut now: impl FnMut() -> Instant,
) -> Result<Option<Transaction<'a>>, StorageError> {
    let mut seen = recorded_through(connection)?.unwrap_or(0);
    let mut advanced = now();
    loop {
        connection
            .busy_timeout(WRITER_SLICE)
            .map_err(|error| classify(error, "Configure busy timeout"))?;
        let error = match Transaction::new_unchecked(connection, TransactionBehavior::Immediate) {
            Ok(transaction) => return Ok(Some(transaction)),
            Err(error) => classify(error, what),
        };
        if error.code != StorageErrorCode::Busy {
            return Err(error);
        }
        let recorded = recorded_through(connection)?.unwrap_or(0);
        if recorded >= needed {
            return Ok(None);
        }
        if recorded > seen {
            seen = recorded;
            advanced = now();
        } else if now().saturating_duration_since(advanced) >= stall {
            return Err(error);
        }
    }
}

/// Applies the pending migrations up to and including version `last`.
fn apply_through(connection: &mut Connection, last: usize) -> Result<(), StorageError> {
    // A current database has nothing to apply. Opening it must neither wait for
    // a writer nor block one (#5019); only a database behind takes the lock,
    // and `apply_version` re-reads the history under it.
    if recorded_through(connection)?.is_some_and(|recorded| recorded >= last) {
        return Ok(());
    }
    let Some(transaction) = take_migration_writer(
        connection,
        last,
        super::BUSY_TIMEOUT,
        "Initialize migration history",
    )?
    else {
        return Ok(());
    };
    transaction.execute_batch("CREATE TABLE IF NOT EXISTS _migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)")
        .map_err(|error| classify(error, "Initialize migration history"))?;
    validate_table(&transaction)?;
    transaction
        .commit()
        .map_err(|error| classify(error, "Commit migration history"))?;
    let current = validate_history(connection)?;
    for (index, migration) in MIGRATIONS.iter().enumerate().take(last).skip(current) {
        let version = index as u32 + 1;
        if matches!(version, 9 | 41 | 65 | 66) {
            apply_without_foreign_keys(connection, version, migration)?;
        } else {
            apply_version(connection, version, migration)?;
        }
    }
    Ok(())
}

#[cfg(test)]
fn apply_identity_lifetime(
    connection: &mut Connection,
    migration: &Migration,
) -> Result<(), StorageError> {
    apply_without_foreign_keys(connection, 9, migration)
}

/// A table rebuild: dropping a table with foreign keys on would cascade into
/// the tables that reference it.
fn apply_without_foreign_keys(
    connection: &mut Connection,
    version: u32,
    migration: &Migration,
) -> Result<(), StorageError> {
    // SQLite requires foreign_keys to change outside a transaction.
    // The private opening connection cannot escape during this rebuild.
    let result = set_foreign_keys(connection, false)
        .map_err(|error| StorageError::migration(version, error))
        .and_then(|()| apply_version(connection, version, migration));
    // apply_version has committed or dropped its transaction before
    // restoration. Always attempt it, preserving a primary failure.
    // Attempt restoration even if disabling succeeded but its verification failed.
    let restore =
        set_foreign_keys(connection, true).map_err(|error| StorageError::migration(version, error));
    result.and(restore)
}

/// What migrations 1 through `last` make in an empty database, to compare a
/// real source with.
fn fresh_through(last: usize) -> Result<Connection, StorageError> {
    let mut connection =
        Connection::open_in_memory().map_err(|error| classify(error, "Open reference schema"))?;
    set_foreign_keys(&connection, true)?;
    apply_through(&mut connection, last)?;
    Ok(connection)
}

fn apply_version(
    connection: &mut Connection,
    version: u32,
    migration: &Migration,
) -> Result<(), StorageError> {
    let Some(transaction) = take_migration_writer(
        connection,
        version as usize,
        super::BUSY_TIMEOUT,
        "Acquire migration lock",
    )?
    else {
        // Another opener migrated while this one waited for the lock.
        return Ok(());
    };
    let apply_one = (|| {
        // Another opener may have migrated while this one waited for the lock.
        if validate_history(&transaction)? >= version as usize {
            return Ok(());
        }
        if version == 9 {
            validate_identity_source(&transaction)?;
            check_foreign_keys(&transaction)?;
        }
        if version == 39 {
            validate_bindings_source(&transaction, migration)?;
        }
        if version == 41 {
            host_names::validate_source(&transaction, &fresh_through(40)?)?;
            check_foreign_keys(&transaction)?;
        }
        transaction
            .execute_batch(migration.sql)
            .map_err(|error| classify(error, "Apply migration SQL"))?;
        if version == 84 {
            super::hook_queue::HookQueue::initialize(&transaction)?;
        }
        if version == 6 {
            backfill_retention(&transaction)?;
        }
        if version == 41 {
            host_names::rebuild(&transaction)?;
        }
        transaction.execute(
            "INSERT INTO _migrations (version, name, applied_at) VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))",
            params![version, migration.name],
        ).map_err(|error| classify(error, "Record migration"))?;
        if matches!(version, 9 | 39 | 41 | 65 | 66) {
            check_foreign_keys(&transaction)?;
        }
        Ok(())
    })();
    apply_one.map_err(|error| StorageError::migration(version, error))?;
    transaction
        .commit()
        .map_err(|error| classify(error, "Commit migration"))
}

fn set_foreign_keys(connection: &Connection, enabled: bool) -> Result<(), StorageError> {
    connection
        .pragma_update(None, "foreign_keys", enabled)
        .map_err(|error| classify(error, "Configure migration foreign keys"))?;
    let actual: bool = connection
        .pragma_query_value(None, "foreign_keys", |row| row.get(0))
        .map_err(|error| classify(error, "Verify migration foreign keys"))?;
    if actual != enabled {
        return Err(incompatible(
            "Migration foreign-key policy did not take effect",
        ));
    }
    Ok(())
}

fn check_foreign_keys(connection: &Connection) -> Result<(), StorageError> {
    let mut statement = connection
        .prepare("PRAGMA foreign_key_check")
        .map_err(|error| classify(error, "Inspect migration foreign keys"))?;
    let mut rows = statement
        .query([])
        .map_err(|error| classify(error, "Inspect migration foreign keys"))?;
    if rows
        .next()
        .map_err(|error| classify(error, "Read migration foreign keys"))?
        .is_some()
    {
        return Err(incompatible("Migration requires consistent foreign keys"));
    }
    Ok(())
}

fn validate_identity_source(connection: &Connection) -> Result<(), StorageError> {
    // Compare only the frozen first CREATE TABLE statement, not arbitrary SQL.
    // Whitespace differs between historical TS and Rust migration formatting.
    // Refuse custom columns/constraints rather than discarding their data/rules.
    let original = MIGRATIONS[0].sql.split(';').next().unwrap_or_default();
    let actual: String = connection
        .query_row(
            "SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'identities'",
            [],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Inspect identity source schema"))?;
    if !actual.split_whitespace().eq(original.split_whitespace()) {
        return Err(incompatible(
            "Identity migration requires the historical table definition",
        ));
    }
    // Only the two implicit identity indexes are part of schema 8. Never drop
    // an unrecognized user index or trigger as a side effect of table replacement.
    let custom: bool = connection.query_row(
        "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE tbl_name = 'identities' AND type IN ('index', 'trigger') AND sql IS NOT NULL)",
        [], |row| row.get(0),
    ).map_err(|error| classify(error, "Inspect identity schema extensions"))?;
    if custom {
        return Err(incompatible(
            "Identity migration cannot replace custom indexes or triggers",
        ));
    }
    Ok(())
}

/// Schema 39 rebuilds `bindings` from a verbatim copy of its schema-38
/// definition. Refuse a table that differs from that copy, or anything else
/// that depends on it, rather than dropping custom columns or rules.
fn validate_bindings_source(
    connection: &Connection,
    migration: &Migration,
) -> Result<(), StorageError> {
    let start = migration
        .sql
        .find("CREATE TABLE bindings_039")
        .expect("schema 39 creates bindings_039");
    let rebuilt = migration.sql[start..].split(';').next().unwrap_or_default();
    let expected = rebuilt
        .replace("CREATE TABLE bindings_039", "CREATE TABLE bindings")
        .replace(
            "CHECK (transport IN ('tmux', 'herdr'))",
            "CHECK (transport = 'tmux')",
        );
    let actual: String = connection
        .query_row(
            "SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'bindings'",
            [],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Inspect binding source schema"))?;
    if !actual.split_whitespace().eq(expected.split_whitespace()) {
        return Err(incompatible(
            "Host migration requires the schema-38 bindings definition",
        ));
    }
    let dependents: bool = connection
        .query_row(
            "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE sql IS NOT NULL
             AND name NOT IN ('bindings', 'bindings_endpoint') AND sql LIKE '%bindings%')",
            [],
            |row| row.get(0),
        )
        .map_err(|error| classify(error, "Inspect binding dependents"))?;
    if dependents {
        return Err(incompatible(
            "Host migration cannot rebuild bindings with dependent schema objects",
        ));
    }
    Ok(())
}

fn validate_table(connection: &Connection) -> Result<(), StorageError> {
    let mut query = connection
        .prepare("PRAGMA table_info(_migrations)")
        .map_err(|error| classify(error, "Inspect migration schema"))?;
    let columns = query
        .query_map([], |row| {
            Ok((
                row.get::<_, String>(1)?,
                row.get::<_, String>(2)?,
                row.get::<_, i64>(3)?,
                row.get::<_, i64>(5)?,
            ))
        })
        .map_err(|error| classify(error, "Inspect migration schema"))?
        .collect::<rusqlite::Result<Vec<_>>>()
        .map_err(|error| classify(error, "Read migration schema"))?;
    let expected = [
        ("version", "INTEGER", 0, 1),
        ("name", "TEXT", 1, 0),
        ("applied_at", "TEXT", 1, 0),
    ];
    if columns.len() != expected.len()
        || columns.iter().zip(expected).any(|(actual, expected)| {
            actual.0 != expected.0
                || actual.1.to_ascii_uppercase() != expected.1
                || actual.2 != expected.2
                || actual.3 != expected.3
        })
    {
        return Err(incompatible(
            "The _migrations table does not match the supported schema",
        ));
    }
    Ok(())
}

/// Observe the recorded application schema, including a future schema, without
/// interpreting its tables or admitting it for ordinary runtime use.
pub(super) fn observed_schema(connection: &Connection) -> Result<u32, StorageError> {
    validate_table(connection)?;
    let (count, minimum, maximum): (i64, Option<u32>, Option<u32>) = connection
        .query_row(
            "SELECT COUNT(*), MIN(version), MAX(version) FROM _migrations",
            [],
            |row| Ok((row.get(0)?, row.get(1)?, row.get(2)?)),
        )
        .map_err(|error| classify(error, "Observe application schema"))?;
    let version = maximum
        .filter(|maximum| minimum == Some(1) && count == i64::from(*maximum))
        .ok_or_else(|| incompatible("Application schema history is missing or incomplete"))?;
    let mut statement = connection
        .prepare("SELECT version, name FROM _migrations WHERE version <= ? ORDER BY version")
        .map_err(|error| classify(error, "Inspect known application migrations"))?;
    let rows = statement
        .query_map([MIGRATIONS.len() as u32], |row| {
            Ok((row.get::<_, u32>(0)?, row.get::<_, String>(1)?))
        })
        .map_err(|error| classify(error, "Inspect known application migrations"))?;
    for row in rows {
        let (version, name) =
            row.map_err(|error| classify(error, "Read known application migration"))?;
        if MIGRATIONS
            .get(version as usize - 1)
            .is_none_or(|migration| migration.name != name)
        {
            return Err(incompatible(
                "Known application migration provenance has changed",
            ));
        }
    }
    Ok(version)
}

/// Read-only consumers must not interpret an unsupported or incomplete schema.
pub(super) fn require_current(connection: &Connection) -> Result<(), StorageError> {
    if validate_history(connection)? != MIGRATIONS.len() {
        return Err(incompatible(
            "Database requires migration before context can be read",
        ));
    }
    Ok(())
}

fn validate_history(connection: &Connection) -> Result<usize, StorageError> {
    let mut statement = connection
        .prepare("SELECT version, name FROM _migrations ORDER BY version")
        .map_err(|error| classify(error, "Read migration history"))?;
    let rows = statement
        .query_map([], |row| {
            Ok((row.get::<_, i64>(0)?, row.get::<_, String>(1)?))
        })
        .map_err(|error| classify(error, "Read migration history"))?;
    let mut count = 0;
    for row in rows {
        let (version, name) = row.map_err(|error| {
            incompatible("Migration history contains invalid values").caused_by(error)
        })?;
        if version != count as i64 + 1 {
            return Err(incompatible(format!(
                "Migration history is not contiguous at version {version}"
            )));
        }
        let Some(definition) = MIGRATIONS.get(count) else {
            return Err(StorageError::newer_schema(version));
        };
        if definition.name != name {
            return Err(incompatible(format!(
                "Migration {version} has changed from {name} to {}",
                definition.name
            )));
        }
        count += 1;
    }
    Ok(count)
}

// Historical migration policy is frozen independently of today's settings.
const LEGACY_RETENTION_MS: i64 = 7 * 86_400_000;
const SETTLEMENT_FLOOR_MS: i64 = 86_400_000;

fn saturating_deadline(value: i64, delta: i64) -> Result<i64, StorageError> {
    let maximum = MAX_JS_SAFE_INTEGER as i64;
    if !(1..=maximum).contains(&value) || !(0..=maximum).contains(&delta) {
        return Err(StorageError::new(
            StorageErrorCode::Unknown,
            "Historical timestamp is outside the supported range",
        ));
    }
    Ok(value.saturating_add(delta).min(maximum))
}

fn backfill_retention(connection: &Connection) -> Result<(), StorageError> {
    let mut first = connection.prepare("SELECT attempt_id, prepared_at_ms, expires_at_ms, settled_at_ms FROM request_attempts ORDER BY attempt_id LIMIT 100")
        .map_err(|error| classify(error, "Prepare retention migration"))?;
    let mut next = connection.prepare("SELECT attempt_id, prepared_at_ms, expires_at_ms, settled_at_ms FROM request_attempts WHERE attempt_id > ? ORDER BY attempt_id LIMIT 100")
        .map_err(|error| classify(error, "Prepare retention migration"))?;
    let mut update = connection
        .prepare("UPDATE request_attempts SET retention_expires_at_ms = ? WHERE attempt_id = ?")
        .map_err(|error| classify(error, "Prepare retention migration"))?;
    let mut previous: Option<String> = None;
    loop {
        let read = |row: &rusqlite::Row<'_>| {
            Ok((
                row.get::<_, String>(0)?,
                row.get::<_, i64>(1)?,
                row.get::<_, i64>(2)?,
                row.get::<_, Option<i64>>(3)?,
            ))
        };
        let rows = match &previous {
            Some(previous) => next.query_map([previous], read),
            None => first.query_map([], read),
        }
        .map_err(|error| classify(error, "Read historical attempts"))?
        .collect::<rusqlite::Result<Vec<_>>>()
        .map_err(|error| classify(error, "Decode historical attempts"))?;
        if rows.is_empty() {
            break;
        }
        for (id, prepared, expires, settled) in rows {
            // The historical reply-acceptance window is also seven days.
            let horizon = saturating_deadline(prepared, LEGACY_RETENTION_MS)?
                .max(saturating_deadline(expires, SETTLEMENT_FLOOR_MS)?)
                .max(
                    settled
                        .map(|time| saturating_deadline(time, SETTLEMENT_FLOOR_MS))
                        .transpose()?
                        .unwrap_or(0),
                );
            update
                .execute(params![horizon, id])
                .map_err(|error| classify(error, "Backfill attempt horizon"))?;
            previous = Some(id);
        }
    }

    let mut first = connection.prepare("SELECT request_id, submitted_at_ms FROM request_responses ORDER BY request_id LIMIT 100")
        .map_err(|error| classify(error, "Prepare response migration"))?;
    let mut next = connection.prepare("SELECT request_id, submitted_at_ms FROM request_responses WHERE request_id > ? ORDER BY request_id LIMIT 100")
        .map_err(|error| classify(error, "Prepare response migration"))?;
    let mut update = connection
        .prepare("UPDATE request_responses SET response_expires_at_ms = ? WHERE request_id = ?")
        .map_err(|error| classify(error, "Prepare response migration"))?;
    let mut previous: Option<String> = None;
    loop {
        let read = |row: &rusqlite::Row<'_>| Ok((row.get::<_, String>(0)?, row.get::<_, i64>(1)?));
        let rows = match &previous {
            Some(previous) => next.query_map([previous], read),
            None => first.query_map([], read),
        }
        .map_err(|error| classify(error, "Read historical responses"))?
        .collect::<rusqlite::Result<Vec<_>>>()
        .map_err(|error| classify(error, "Decode historical responses"))?;
        if rows.is_empty() {
            break;
        }
        for (id, submitted) in rows {
            update
                .execute(params![
                    saturating_deadline(submitted, LEGACY_RETENTION_MS)?,
                    id
                ])
                .map_err(|error| classify(error, "Backfill response horizon"))?;
            previous = Some(id);
        }
    }
    connection.execute_batch("UPDATE request_attempts SET retention_expires_at_ms = MAX(retention_expires_at_ms, COALESCE((SELECT response_expires_at_ms FROM request_responses WHERE request_responses.request_id = request_attempts.request_id AND request_responses.attempt_id = request_attempts.attempt_id), retention_expires_at_ms))")
        .map_err(|error| classify(error, "Extend matching response horizons"))?;
    connection
        .execute_batch(include_str!("schema/006_indexes.sql"))
        .map_err(|error| classify(error, "Index retention horizons"))?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn binding_reservation_migration_preserves_active_binding_and_enforces_fences() {
        let mut connection = Connection::open_in_memory().unwrap();
        connection
            .pragma_update(None, "foreign_keys", "ON")
            .unwrap();
        apply_through(&mut connection, MIGRATIONS.len() - 1).unwrap();
        connection.execute_batch(
            "INSERT INTO identities (id, name, canonical_name, created_at, updated_at) VALUES
                ('one', 'One', 'one', 'now', 'now'), ('two', 'Two', 'two', 'now', 'now');
             INSERT INTO bindings (id, identity_id, transport, pane_id, server_id, socket_path,
                server_pid, server_start_time, pane_pid, bound_at, last_verified_at)
             VALUES ('active', 'one', 'tmux', '%1', 'server', '/private/socket', 1, 'start', 2, 'now', 'now');"
        ).unwrap();
        apply(&mut connection).unwrap();
        assert_eq!(validate_history(&connection).unwrap(), MIGRATIONS.len());
        let active: String = connection
            .query_row(
                "SELECT id FROM bindings WHERE identity_id = 'one'",
                [],
                |row| row.get(0),
            )
            .unwrap();
        assert_eq!(active, "active");
        let insert = "INSERT INTO binding_reservations (target_binding_id, identity_id, transport, server_id,
            socket_path, server_pid, server_start_time, pane_id, pane_pid, publisher_pid,
            publisher_start, created_at_ms, expires_at_ms)
            VALUES (?1, ?2, 'tmux', 'server', '/private/socket', 1, 'start', ?3, 2, 3, 'publisher', 100, 10000)";
        connection
            .execute(insert, params!["reserved", "one", "%2"])
            .unwrap();
        assert!(
            connection
                .execute(insert, params!["same-identity", "one", "%3"])
                .is_err()
        );
        assert!(
            connection
                .execute(insert, params!["same-pane", "two", "%2"])
                .is_err()
        );
        let active: String = connection
            .query_row(
                "SELECT id FROM bindings WHERE identity_id = 'one'",
                [],
                |row| row.get(0),
            )
            .unwrap();
        assert_eq!(active, "active");
    }

    #[test]
    fn historical_deadlines_saturate_but_do_not_accept_invalid_anchors() {
        assert_eq!(
            saturating_deadline(1, LEGACY_RETENTION_MS).unwrap(),
            604_800_001
        );
        assert_eq!(
            saturating_deadline(MAX_JS_SAFE_INTEGER as i64 - 1, LEGACY_RETENTION_MS).unwrap(),
            MAX_JS_SAFE_INTEGER as i64
        );
        for value in [i64::MIN, -1, 0, MAX_JS_SAFE_INTEGER as i64 + 1, i64::MAX] {
            assert_eq!(
                saturating_deadline(value, 1).unwrap_err().code,
                StorageErrorCode::Unknown
            );
        }
    }
}
