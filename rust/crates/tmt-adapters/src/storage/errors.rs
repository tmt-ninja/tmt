use std::{error::Error, fmt, fs::OpenOptions, io, path::Path};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum StorageErrorCode {
    Busy,
    Corrupt,
    Permission,
    NotWritable,
    IncompatibleSchema,
    Migration,
    Unknown,
    Closed,
}

impl StorageErrorCode {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Busy => "busy",
            Self::Corrupt => "corrupt",
            Self::Permission => "permission",
            Self::NotWritable => "not-writable",
            Self::IncompatibleSchema => "incompatible-schema",
            Self::Migration => "migration",
            Self::Unknown => "unknown",
            Self::Closed => "closed",
        }
    }
}

#[derive(Debug)]
pub struct StorageError {
    pub code: StorageErrorCode,
    pub message: String,
    pub migration_version: Option<u32>,
    pub retryable: bool,
    cause: Option<Box<dyn Error + Send + Sync>>,
    newer_schema: bool,
    hook_allowance_spent: bool,
}

impl StorageError {
    pub fn new(code: StorageErrorCode, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
            migration_version: None,
            retryable: code == StorageErrorCode::Busy,
            cause: None,
            newer_schema: false,
            hook_allowance_spent: false,
        }
    }

    /// The bounded writer wait of a hook connection ran out (see
    /// `Storage::open_hook`). Any other busy or locked result is not this.
    pub fn is_hook_allowance_spent(&self) -> bool {
        self.hook_allowance_spent
    }

    pub(crate) fn hook_allowance_spent(mut self) -> Self {
        self.hook_allowance_spent = true;
        self
    }

    /// SQLite's plain BUSY, which its busy handler returns when it stops
    /// waiting. LOCKED and the extended BUSY codes return without that wait.
    pub(crate) fn is_plain_busy(&self) -> bool {
        self.sqlite_extended_code() == Some(rusqlite::ffi::SQLITE_BUSY)
    }

    /// The numeric SQLite result, without its potentially sensitive message.
    pub fn sqlite_extended_code(&self) -> Option<i32> {
        let mut source = self.source();
        while let Some(error) = source {
            if let Some(rusqlite::Error::SqliteFailure(failure, _)) =
                error.downcast_ref::<rusqlite::Error>()
            {
                return Some(failure.extended_code);
            }
            source = error.source();
        }
        None
    }

    /// The known migration prefix is valid but the next version is unsupported.
    /// Other incompatible histories must not be treated as a newer schema.
    pub fn is_newer_schema(&self) -> bool {
        self.newer_schema
    }

    pub(crate) fn newer_schema(version: i64) -> Self {
        let mut error = incompatible(format!(
            "Database requires unsupported migration version {version}"
        ));
        error.newer_schema = true;
        error
    }

    pub fn caused_by(mut self, cause: impl Error + Send + Sync + 'static) -> Self {
        self.cause = Some(Box::new(cause));
        self
    }

    pub(crate) fn migration(version: u32, cause: Self) -> Self {
        let retryable = cause.retryable;
        let mut error = Self::new(
            if cause.code == StorageErrorCode::NotWritable {
                StorageErrorCode::NotWritable
            } else {
                StorageErrorCode::Migration
            },
            format!("Migration {version} failed"),
        )
        .caused_by(cause);
        error.migration_version = Some(version);
        error.retryable = retryable;
        error
    }
}

impl fmt::Display for StorageError {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(&self.message)
    }
}

impl Error for StorageError {
    fn source(&self) -> Option<&(dyn Error + 'static)> {
        self.cause
            .as_deref()
            .map(|cause| cause as &(dyn Error + 'static))
    }
}

pub fn classify(error: rusqlite::Error, operation: &str) -> StorageError {
    use rusqlite::ErrorCode;
    let code = match error.sqlite_error_code() {
        Some(ErrorCode::DatabaseBusy | ErrorCode::DatabaseLocked) => StorageErrorCode::Busy,
        Some(ErrorCode::DatabaseCorrupt | ErrorCode::NotADatabase) => StorageErrorCode::Corrupt,
        Some(ErrorCode::ReadOnly | ErrorCode::PermissionDenied) => StorageErrorCode::NotWritable,
        Some(ErrorCode::CannotOpen) => StorageErrorCode::Permission,
        Some(ErrorCode::SystemIoFailure) if wal_permission_failure(&error) => {
            StorageErrorCode::NotWritable
        }
        _ => StorageErrorCode::Unknown,
    };
    StorageError::new(code, format!("{operation} failed")).caused_by(error)
}

/// SQLite's CANTOPEN also means missing paths and malformed files. Only a
/// separate OS permission result can identify the sandbox/read-only case.
pub(crate) fn classify_open(error: rusqlite::Error, operation: &str, path: &Path) -> StorageError {
    let companions = ["-wal", "-shm"].map(|suffix| {
        let mut value = path.as_os_str().to_os_string();
        value.push(suffix);
        std::path::PathBuf::from(value)
    });
    let denied = error.sqlite_error_code() == Some(rusqlite::ErrorCode::CannotOpen)
        && [
            path.to_path_buf(),
            companions[0].clone(),
            companions[1].clone(),
        ]
        .iter()
        .any(|candidate| {
            OpenOptions::new()
                .read(true)
                .write(true)
                .open(candidate)
                .err()
                .is_some_and(|cause| is_write_denied(&cause))
        });
    if denied {
        StorageError::new(StorageErrorCode::NotWritable, format!("{operation} failed"))
            .caused_by(error)
    } else {
        classify(error, operation)
    }
}

pub(crate) fn classify_io(error: io::Error, operation: &str) -> StorageError {
    let code = if is_write_denied(&error) {
        StorageErrorCode::NotWritable
    } else {
        StorageErrorCode::Permission
    };
    StorageError::new(code, operation).caused_by(error)
}

fn is_write_denied(error: &io::Error) -> bool {
    matches!(
        error.raw_os_error(),
        Some(code) if code == nix::libc::EACCES || code == nix::libc::EPERM || code == nix::libc::EROFS
    )
}

fn wal_permission_failure(error: &rusqlite::Error) -> bool {
    matches!(error, rusqlite::Error::SqliteFailure(details, _)
        if matches!(details.extended_code,
            rusqlite::ffi::SQLITE_IOERR_SHMOPEN | rusqlite::ffi::SQLITE_IOERR_SHMSIZE))
}

pub(crate) fn incompatible(message: impl Into<String>) -> StorageError {
    StorageError::new(StorageErrorCode::IncompatibleSchema, message)
}
