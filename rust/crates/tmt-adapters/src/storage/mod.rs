mod bindings;
mod capture_batches;
mod compaction;
mod consumption_family;
mod consumption_history;
mod context;
mod database_rename;
mod digest_hook;
pub use digest_hook::LaunchClaim;
mod discovery;
mod dispatch;
mod errors;
mod footprint;
pub mod hook_queue;
mod host_servers;
mod identities;
mod identity_hooks;
mod identity_metadata;
mod identity_status;
mod launch_observations;
mod migrations;
pub(crate) mod orchestration;
mod profiles;
mod provider_forms;
mod requests;
pub use requests::kept::has_keep_prefix;
pub(crate) use requests::kept::{
    Cursor as KeptReplyCursor, KeptAdd, capture_sequence as kept_capture_sequence,
};
mod responses;
mod room;
mod room_roster;
pub(crate) mod saved_terminal;
mod storage_cutover;
mod usage_changes;

// Unix-only like the crate's other test support (uid and mode checks).
#[cfg(all(test, unix))]
pub(crate) mod template_fixture;
#[cfg(test)]
mod test_support;
#[cfg(test)]
mod tests;

use rusqlite::{Connection, config::DbConfig};
use std::{
    fs,
    path::{Path, PathBuf},
    time::{Duration, Instant},
};

pub use bindings::PurgedSession;
pub use compaction::{AutoVacuum, Compaction, DatabasePages, compact_database, observe_pages};
pub use consumption_history::wake_turns;
pub use consumption_history::{
    BUCKET_MS, ConsumptionLatest, HISTORY_MS, MAX_BUCKETS, MAX_RESPONSE_BUCKETS,
    RuntimeObservation, SampledAccount, TurnBoundary, window_resolution_ms,
};
pub use context::{ContextRequests, ContextWait, IdentityContextSnapshot};
pub use database_rename::{DatabaseRename, Kept, rename_database};
pub use dispatch::DispatchError;
pub use errors::{StorageError, StorageErrorCode, classify};
use errors::{classify_io, classify_open, incompatible};
pub use footprint::{
    ColabFootprint, DatabaseFootprint, Footprint, NotesFootprint, StoreFile, footprint,
};
pub use host_servers::{HostServerIncarnation, RecordedHostServers};
pub use orchestration::jobs::{
    JobImportReceipt, JobImportReference, JobListPage, JobListQuery, JobListRow, JobReadPage,
    JobRunEvidence, JobRunInput, JobRunResult, JobStoreError, preview_job_import,
};
pub use orchestration::{
    ORCH_JOURNAL_RETENTION_MS, OrchJournalPage, OrchStoredState, OrchTalkPair,
    active_leads as orchestration_active_leads,
};
pub use provider_forms::StoredForm;
pub use requests::PassthroughFacts;
use responses::CaptureFailure;
pub use responses::{ResponseCapture, TurnCapture, TurnCaptureOutcome};
pub use room::RoomStoreError;
pub use room_roster::{RoomRoster, RosterError, RosterMember};
pub use storage_cutover::StorageCutover;
pub use usage_changes::{MAX_CHANGED, UsageChanges};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CheckpointMode {
    Passive,
    Truncate,
}

#[derive(Debug, PartialEq, Eq)]
pub struct StorageHealth {
    pub path: PathBuf,
    pub schema_version: u32,
    pub journal_mode: &'static str,
    pub foreign_keys: bool,
    pub busy_timeout_ms: u32,
    pub synchronous: &'static str,
    pub fts5: bool,
}

pub struct SchemaSource {
    pub path: &'static str,
    pub sha256: String,
}

pub struct CompiledSchema {
    pub version: u32,
    pub sources: Vec<SchemaSource>,
}

const BUSY_TIMEOUT: Duration = Duration::from_secs(5);
const WAL_RETRY_INTERVAL: Duration = Duration::from_millis(10);
const WAL_ATTEMPT_TIMEOUT: Duration = Duration::from_millis(50);
const HOOK_WRITER_WAIT: Duration = Duration::from_millis(500);
const HOOK_COMPLETION_RESERVE: Duration = Duration::from_millis(100);
const CONTEXT_READ_WAIT: Duration = Duration::from_millis(100);
/// Bytes a reset write-ahead log is trimmed to: about SQLite's 1,000-page automatic checkpoint.
const WAL_SIZE_LIMIT: i64 = 4 * 1024 * 1024;

fn spent_allowance(error: StorageError, allowance: Instant) -> StorageError {
    if Instant::now() >= allowance && error.is_plain_busy() {
        error.hook_allowance_spent()
    } else {
        error
    }
}

/// The Digest worker's wait for other writers: all of its time before `deadline` but the
/// completion reserve, with no hook cap (#6029).
pub(super) fn worker_writer_wait(deadline: Instant, now: Instant) -> Duration {
    deadline
        .saturating_duration_since(now)
        .saturating_sub(HOOK_COMPLETION_RESERVE)
}

fn hook_writer_wait(deadline: Instant, now: Instant) -> Duration {
    worker_writer_wait(deadline, now).min(HOOK_WRITER_WAIT)
}

/// One invocation-owned connection. The raw handle never crosses this adapter's
/// boundary. Explicit close reports failures; Connection's RAII remains a safety
/// net for early returns and unwinding, not a replacement for fallible cleanup.
pub struct Storage {
    path: PathBuf,
    connection: Option<Connection>,
    /// Whether this connection records lifecycle evidence for enabled
    /// extension hooks (see `extension_hooks`).
    capturing: bool,
    /// When a hook connection's bounded writer wait ends.
    hook_allowance: Option<Instant>,
    /// A hook connection's busy wait for each writer attempt, set at open.
    hook_wait: Option<Duration>,
}

impl Storage {
    pub fn compiled_schema_version() -> u32 {
        migrations::VERSION
    }
    pub fn compiled_schema() -> CompiledSchema {
        migrations::compiled_schema()
    }

    /// Read the existing Core database's application schema in one snapshot.
    /// This never creates, migrates, checkpoints or changes file permissions.
    /// Unknown/malformed history refuses; a future version remains observable
    /// so installer admission can prevent a data downgrade.
    pub fn application_schema(path: &Path) -> Result<u32, StorageError> {
        let mut connection =
            Connection::open_with_flags(path, rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY)
                .map_err(|error| classify(error, "Open application schema observation"))?;
        connection
            .busy_timeout(Duration::from_millis(100))
            .map_err(|error| classify(error, "Bound application schema observation"))?;
        let result = (|| {
            let transaction = connection
                .transaction()
                .map_err(|error| classify(error, "Observe application schema snapshot"))?;
            let version = migrations::observed_schema(&transaction)?;
            transaction
                .commit()
                .map_err(|error| classify(error, "Finish application schema snapshot"))?;
            Ok(version)
        })();
        let closed = connection
            .close()
            .map_err(|(_, error)| classify(error, "Close application schema observation"));
        match result {
            Ok(version) => closed.map(|()| version),
            Err(error) => Err(error),
        }
    }

    /// Hooks observe existing state; they must not initialize or upgrade storage.
    /// The supervising hook process supplies the overall deadline, including any
    /// pathological filesystem wait. Writer admission uses only the remaining
    /// budget, reserving time for commit and context publication.
    /// A hook connection waits for a writer only for its allowance: the time
    /// left before `deadline`, less a completion reserve. An error that shows
    /// that this allowance ran out says so (`is_hook_allowance_spent`).
    pub fn open_hook(path: &Path, deadline: Instant) -> Result<Self, StorageError> {
        let now = Instant::now();
        let wait = hook_writer_wait(deadline, now);
        if wait.is_zero() {
            return Err(StorageError::new(
                StorageErrorCode::Busy,
                "Hook storage budget is exhausted",
            )
            .hook_allowance_spent());
        }
        Self::open_hook_with_wait(path, wait, now + wait)
    }

    /// Tries once within whatever hook writer budget remains before `deadline`
    /// without borrowing from `HOOK_COMPLETION_RESERVE` (diagnostics may drop
    /// under real contention when zero busy wait remains).
    pub fn open_hook_once(path: &Path, deadline: Instant) -> Result<Self, StorageError> {
        let now = Instant::now();
        if now >= deadline {
            return Err(StorageError::new(
                StorageErrorCode::Busy,
                "Hook storage budget is exhausted",
            )
            .hook_allowance_spent());
        }
        let wait = hook_writer_wait(deadline, now);
        Self::open_hook_with_wait(path, wait, now + wait)
    }

    fn open_hook_with_wait(
        path: &Path,
        wait: Duration,
        allowance: Instant,
    ) -> Result<Self, StorageError> {
        let opened = (|| {
            let connection =
                Connection::open_with_flags(path, rusqlite::OpenFlags::SQLITE_OPEN_READ_WRITE)
                    .map_err(|error| classify_open(error, "Open existing hook storage", path))?;
            connection
                .busy_timeout(wait)
                .map_err(|error| classify(error, "Bound hook storage wait"))?;
            migrations::require_current(&connection)?;
            configure_close(&connection)?;
            connection
                .pragma_update(None, "foreign_keys", "ON")
                .map_err(|error| classify(error, "Configure hook foreign keys"))?;
            Ok(connection)
        })()
        .map_err(|error| spent_allowance(error, allowance))?;
        Ok(Self {
            path: path.to_path_buf(),
            connection: Some(opened),
            capturing: false,
            hook_allowance: Some(allowance),
            hook_wait: Some(wait),
        })
    }

    /// Marks `error` when it shows that this hook connection's writer wait
    /// ran out: SQLite's plain BUSY once the whole allowance has passed.
    /// Errors from other connections, LOCKED and close faults stay unmarked.
    pub fn hook_allowance(&self, error: StorageError) -> StorageError {
        match self.hook_allowance {
            Some(allowance) => spent_allowance(error, allowance),
            None => error,
        }
    }

    pub fn open(path: impl AsRef<Path>) -> Result<Self, StorageError> {
        let path = path.as_ref().to_path_buf();
        let directory = path
            .parent()
            .filter(|parent| !parent.as_os_str().is_empty())
            .unwrap_or_else(|| Path::new("."));
        secure_directory(directory)?;
        let mut connection =
            Connection::open(&path).map_err(|error| classify_open(error, "Open storage", &path))?;
        let prepare = (|| {
            connection
                .pragma_update(None, "foreign_keys", "ON")
                .map_err(|error| classify(error, "Configure foreign keys"))?;
            configure_wal(&connection)?;
            configure_close(&connection)?;
            connection
                .pragma_update(None, "synchronous", "NORMAL")
                .map_err(|error| classify(error, "Configure synchronous policy"))?;
            connection.execute_batch("CREATE VIRTUAL TABLE temp._tmt_fts5_check USING fts5(content); DROP TABLE temp._tmt_fts5_check;")
                .map_err(|error| incompatible("The SQLite runtime does not provide FTS5").caused_by(error))?;
            migrations::apply(&mut connection)?;
            hook_queue::HookQueue::initialize_missing(&mut connection)?;
            secure_files(&path)
        })();
        if let Err(primary) = prepare {
            // Closing must not replace the error that prevented a usable handle.
            let _ = connection.close();
            return Err(primary);
        }
        // Observation is best-effort: a capture that cannot be installed is
        // skipped rather than failing storage.
        let capturing = crate::extension_hooks::should_capture(&path)
            && connection
                .execute_batch(crate::extension_hooks::CAPTURE_SQL)
                .is_ok();
        Ok(Self {
            path,
            connection: Some(connection),
            capturing,
            hook_allowance: None,
            hook_wait: None,
        })
    }

    /// The change cursor: advanced by every committed insert, update or
    /// delete of core-owned records (schema 40). Opaque; compare for equality.
    pub fn change_cursor(&self) -> Result<u64, StorageError> {
        self.connection()?
            .query_row("SELECT value FROM change_cursor WHERE id = 1", [], |row| {
                row.get::<_, i64>(0)
            })
            .map_err(|error| classify(error, "Read change cursor"))
            // The schema keeps it non-negative.
            .map(|value| value.unsigned_abs())
    }

    /// The usage cursor: advanced by every committed insert, update or delete of the
    /// sampler's tables (schema 74), which never advance the change cursor. Opaque;
    /// compare for equality.
    pub fn usage_cursor(&self) -> Result<u64, StorageError> {
        self.connection()?
            .query_row("SELECT value FROM usage_cursor WHERE id = 1", [], |row| {
                row.get::<_, i64>(0)
            })
            .map_err(|error| classify(error, "Read usage cursor"))
            // The schema keeps it non-negative.
            .map(|value| value.unsigned_abs())
    }

    /// Current application schema without reopening or validating the migration history.
    pub fn schema_version(&self) -> Result<u32, StorageError> {
        self.connection()?
            .query_row(
                "SELECT COALESCE(MAX(version), 0) FROM _migrations",
                [],
                |row| row.get(0),
            )
            .map_err(|error| classify(error, "Read schema version"))
    }

    pub fn health(&self) -> Result<StorageHealth, StorageError> {
        let connection = self.connection()?;
        let policy = connection.query_row(
            "SELECT (SELECT foreign_keys FROM pragma_foreign_keys), (SELECT journal_mode FROM pragma_journal_mode), (SELECT timeout FROM pragma_busy_timeout), (SELECT synchronous FROM pragma_synchronous)",
            [], |row| Ok((row.get::<_, i64>(0)?, row.get::<_, String>(1)?, row.get::<_, i64>(2)?, row.get::<_, i64>(3)?)),
        ).map_err(|error| classify(error, "Read storage health"))?;
        if policy != (1, "wal".into(), 5000, 1) {
            return Err(incompatible(
                "The SQLite connection does not match storage policy",
            ));
        }
        let version = self.schema_version()?;
        Ok(StorageHealth {
            path: self.path.clone(),
            schema_version: version,
            journal_mode: "wal",
            foreign_keys: true,
            busy_timeout_ms: 5000,
            synchronous: "normal",
            fts5: true,
        })
    }

    pub fn checkpoint(&self, mode: CheckpointMode) -> Result<(), StorageError> {
        checkpoint(self.connection()?, &self.path, mode)
    }

    /// Drain committed lifecycle evidence at an invocation or request boundary.
    pub fn flush_observations(&self) {
        if self.capturing
            && let Some(connection) = &self.connection
        {
            crate::extension_hooks::drain(connection);
        }
    }
    pub fn close(&mut self) -> Result<(), StorageError> {
        self.flush_observations();
        let Some(connection) = self.connection.take() else {
            return Ok(());
        };
        // Copy the log into the file and empty it when no reader holds it, so the next
        // process neither re-copies it nor reads it back; never wait for a reader.
        let checkpoint_result = connection
            .busy_timeout(Duration::ZERO)
            .map_err(|error| classify(error, "Configure close checkpoint wait"))
            .and_then(|()| checkpoint(&connection, &self.path, CheckpointMode::Truncate));
        let close_result = connection
            .close()
            .map_err(|(_connection, error)| classify(error, "Close storage"));
        // Both effects have already run. Preserve the first failure.
        checkpoint_result.and(close_result)
    }

    fn connection(&self) -> Result<&Connection, StorageError> {
        self.connection
            .as_ref()
            .ok_or_else(|| StorageError::new(StorageErrorCode::Closed, "Storage is already closed"))
    }

    fn connection_mut(&mut self) -> Result<&mut Connection, StorageError> {
        self.connection
            .as_mut()
            .ok_or_else(|| StorageError::new(StorageErrorCode::Closed, "Storage is already closed"))
    }
}

impl Drop for Storage {
    fn drop(&mut self) {
        self.flush_observations();
    }
}

fn configure_wal(connection: &Connection) -> Result<(), StorageError> {
    let deadline = Instant::now() + BUSY_TIMEOUT;
    loop {
        // SQLite may skip its busy handler for competing WAL transitions.
        // Bound both its individual waits and our retries by one deadline.
        connection
            .busy_timeout(
                deadline
                    .saturating_duration_since(Instant::now())
                    .min(WAL_ATTEMPT_TIMEOUT),
            )
            .map_err(|error| classify(error, "Configure busy timeout"))?;
        let mode = connection
            .pragma_update_and_check(None, "journal_mode", "WAL", |row| row.get::<_, String>(0));
        match mode {
            Ok(mode) if mode == "wal" => {
                return connection
                    .busy_timeout(BUSY_TIMEOUT)
                    .map_err(|error| classify(error, "Configure busy timeout"));
            }
            Ok(_) => return Err(incompatible("The SQLite connection could not enable WAL")),
            Err(error) => {
                let error = classify(error, "Configure WAL");
                let remaining = deadline.saturating_duration_since(Instant::now());
                if error.code != StorageErrorCode::Busy || remaining.is_zero() {
                    return Err(error);
                }
                std::thread::sleep(remaining.min(WAL_RETRY_INTERVAL));
                if Instant::now() >= deadline {
                    return Err(error);
                }
            }
        }
    }
}

/// A tmt process usually closes the store as its last connection. SQLite's default close then
/// takes an exclusive lock to checkpoint and delete the log and shared memory, and a concurrent
/// reader (a hook's bounded context read) fails with BUSY whenever that checkpoint's fsync
/// outlasts its wait (#6313). Instead `close()` runs a TRUNCATE checkpoint that never waits
/// and holds no database-file lock, so a reader that opens meanwhile reads the file; a log a
/// reader still holds stays for the next connection and is trimmed to `WAL_SIZE_LIMIT` when it
/// resets. Automatic checkpoints on commit are unchanged. Maintenance that needs one file
/// (`database_rename`, compaction) checkpoints with TRUNCATE itself.
fn configure_close(connection: &Connection) -> Result<(), StorageError> {
    connection
        .set_db_config(DbConfig::SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE, true)
        .map_err(|error| classify(error, "Configure close checkpoint"))?;
    connection
        .pragma_update(None, "journal_size_limit", WAL_SIZE_LIMIT)
        .map_err(|error| classify(error, "Configure log size limit"))
}

fn checkpoint(
    connection: &Connection,
    path: &Path,
    mode: CheckpointMode,
) -> Result<(), StorageError> {
    let statement = match mode {
        CheckpointMode::Passive => "PRAGMA wal_checkpoint(PASSIVE)",
        CheckpointMode::Truncate => "PRAGMA wal_checkpoint(TRUNCATE)",
    };
    // A busy result row is not an exception in the reference adapter. Do not
    // reinterpret passive checkpoint contention as a failed committed command.
    connection
        .query_row(statement, [], |row| row.get::<_, i64>(0))
        .map_err(|error| classify(error, "Checkpoint storage"))?;
    secure_files(path)
}

fn secure_directory(path: &Path) -> Result<(), StorageError> {
    let result = (|| {
        let mut builder = fs::DirBuilder::new();
        builder.recursive(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
            if fs::metadata(path).is_ok_and(|metadata| metadata.permissions().mode() & 0o200 == 0) {
                return Err(std::io::Error::from_raw_os_error(nix::libc::EACCES));
            }
            builder.mode(0o700);
            builder.create(path)?;
            fs::set_permissions(path, fs::Permissions::from_mode(0o700))?;
        }
        #[cfg(not(unix))]
        builder.create(path)?;
        Ok::<(), std::io::Error>(())
    })();
    result.map_err(|error| classify_io(error, "Cannot secure storage directory"))
}

fn secure_files(path: &Path) -> Result<(), StorageError> {
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        for suffix in ["", "-wal", "-shm"] {
            let mut file = path.as_os_str().to_os_string();
            file.push(suffix);
            match fs::metadata(&file) {
                Ok(_) => fs::set_permissions(&file, fs::Permissions::from_mode(0o600))
                    .map_err(|error| classify_io(error, "Cannot secure storage file"))?,
                Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
                Err(error) => {
                    return Err(classify_io(error, "Cannot inspect storage file"));
                }
            }
        }
    }
    Ok(())
}
