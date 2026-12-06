//! One-shot public subprocesses; no core dependencies, storage or PATH fallback.
use crate::error::RemoteError;
use serde_json::{Value, json};
use std::{
    ffi::OsString,
    path::PathBuf,
    sync::atomic::AtomicBool,
    time::{Duration, Instant},
};
use tmt_invoke::{Cleanup, DiscoveryError, FailureKind, InvokeError, Phase, Request};

pub const OUTPUT_LIMIT: usize = 16 * 1024 * 1024;

#[derive(Clone)]
pub struct CoreClient {
    executable: PathBuf,
}
impl CoreClient {
    pub fn discover() -> Result<Self, RemoteError> {
        let executable = tmt_invoke::invoking_tmt().map_err(|error| match error {
            DiscoveryError::Missing => {
                failure("Run through tmt remote; TMT_EXECUTABLE is required.")
            }
            DiscoveryError::NotAbsolute(_) => failure("TMT_EXECUTABLE must be absolute."),
        })?;
        Ok(Self { executable })
    }
    pub fn at(executable: PathBuf) -> Result<Self, RemoteError> {
        if !executable.is_absolute() {
            return Err(failure("TMT_EXECUTABLE must be absolute."));
        }
        Ok(Self { executable })
    }
    /// Installed extension discovery uses this same supplied public executable.
    pub fn executable(&self) -> &std::path::Path {
        &self.executable
    }
    pub fn capabilities(&self, stop: &AtomicBool) -> Result<Value, RemoteError> {
        self.call(
            &["api"],
            json!({"version":1,"operation":"capabilities","input":{}})
                .to_string()
                .as_bytes(),
            stop,
            crate::limits::CORE_CALL,
            OUTPUT_LIMIT,
        )
    }
    /// Absolute core data root; remote state and extension sockets live beneath it.
    pub fn storage_root(&self, stop: &AtomicBool) -> Result<PathBuf, RemoteError> {
        self.storage_root_until(stop, Instant::now() + crate::limits::CORE_CALL)
    }
    /// Read-only root discovery clipped to the caller's absolute operation bound.
    pub fn storage_root_until(
        &self,
        stop: &AtomicBool,
        deadline: Instant,
    ) -> Result<PathBuf, RemoteError> {
        let reply = self.call_until(
            &["api"],
            json!({"version":1,"operation":"storage.root","input":{}})
                .to_string()
                .as_bytes(),
            stop,
            deadline.min(Instant::now() + crate::limits::CORE_CALL),
            64 * 1024,
        )?;
        reply["dataRoot"]
            .as_str()
            .map(PathBuf::from)
            .filter(|root| root.is_absolute())
            .ok_or_else(|| failure("Core storage.root did not report an absolute dataRoot."))
    }
    pub fn agents(&self, stop: &AtomicBool) -> Result<Value, RemoteError> {
        self.call(
            &["list", "--json"],
            &[],
            stop,
            crate::limits::CORE_CALL,
            OUTPUT_LIMIT,
        )
    }
    pub(crate) fn check(
        &self,
        agent: &str,
        lines: Option<u64>,
        stop: &AtomicBool,
    ) -> Result<Value, RemoteError> {
        self.check_until(
            agent,
            lines,
            stop,
            Instant::now() + crate::limits::CORE_CALL,
        )
    }

    fn check_until(
        &self,
        agent: &str,
        lines: Option<u64>,
        stop: &AtomicBool,
        deadline: Instant,
    ) -> Result<Value, RemoteError> {
        // Core selects this admitted UUID's binding directly; names grant no authority.
        if !crate::canonical::is_core_id(agent) {
            return Err(failure("Agent capture requires a canonical identity UUID."));
        }
        let count = lines.map(|value| value.to_string());
        let mut argv = vec!["check", "--capture-only", "--json"];
        if let Some(count) = count.as_deref() {
            argv.extend(["--lines", count]);
        }
        argv.extend(["--", agent]);
        self.call_until(&argv, &[], stop, deadline, OUTPUT_LIMIT)
            .map_err(|error| match error.code.as_str() {
                "IDENTITY_CHANGED" => {
                    RemoteError::new("REMOTE_AGENT_STALE", "The recipient identity changed.")
                }
                "NAME_NOT_FOUND" => RemoteError::new(
                    "REMOTE_AGENT_NOT_FOUND",
                    "The recipient identity was not found.",
                ),
                _ => error,
            })
    }
    pub(crate) fn api_with_limit(
        &self,
        input: &[u8],
        stop: &AtomicBool,
        limit: usize,
    ) -> Result<Value, RemoteError> {
        self.call(&["api"], input, stop, crate::limits::CORE_CALL, limit)
    }
    fn call(
        &self,
        argv: &[&str],
        input: &[u8],
        stop: &AtomicBool,
        timeout: Duration,
        limit: usize,
    ) -> Result<Value, RemoteError> {
        self.call_until(argv, input, stop, Instant::now() + timeout, limit)
    }
    fn call_until(
        &self,
        argv: &[&str],
        input: &[u8],
        stop: &AtomicBool,
        deadline: Instant,
        limit: usize,
    ) -> Result<Value, RemoteError> {
        let args: Vec<OsString> = argv.iter().map(OsString::from).collect();
        let output = tmt_invoke::invoke(
            Request {
                program: &self.executable,
                args: &args,
                input,
                deadline,
                max_stream_bytes: limit,
                launch: Default::default(),
            },
            Some(stop),
        )
        .map_err(invocation_error)?;
        let success = output.status.success();
        let bytes = output.stdout;
        let document: Value =
            serde_json::from_slice(&bytes).map_err(|_| failure("Core returned invalid JSON."))?;
        if success {
            return Ok(document);
        }
        Err(decode_error(&document))
    }
}

fn decode_error(document: &Value) -> RemoteError {
    let error = &document["error"];
    let (Some(code), Some(message)) = (error["code"].as_str(), error["message"].as_str()) else {
        return failure("Core failed without a structured error.");
    };
    RemoteError::new(code, message)
}
fn failure(message: &str) -> RemoteError {
    RemoteError::new("REMOTE_CORE_UNAVAILABLE", message)
}
fn invocation_error(error: InvokeError) -> RemoteError {
    if matches!(error.cleanup, Cleanup::Unconfirmed(_)) {
        return RemoteError::new(
            "REMOTE_CORE_UNCERTAIN",
            "Core cleanup could not be confirmed; outcome is unknown.",
        );
    }
    match error.kind {
        FailureKind::Spawn => failure("Could not start the supplied tmt executable."),
        FailureKind::Interrupted => failure(if matches!(error.cleanup, Cleanup::NotStarted) {
            "Core observation interrupted."
        } else {
            "Core observation interrupted; outcome is unknown."
        }),
        FailureKind::Deadline => failure("Core timed out; outcome is unknown."),
        FailureKind::OutputLimit(_) | FailureKind::Io(Phase::Communicate) => {
            failure("Core output could not be read within its bound.")
        }
        FailureKind::Io(Phase::OpenPipes | Phase::Wait) => {
            RemoteError::new("REMOTE_IO", "Remote I/O failed; the door is closed.")
        }
    }
}

#[cfg(test)]
#[path = "core_tests.rs"]
pub(crate) mod tests;
