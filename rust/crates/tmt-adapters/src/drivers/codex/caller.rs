//! Codex invocation evidence. Shared app-server ancestry is not a client pane.

#[cfg(test)]
mod tests;

use crate::process::{
    CommandRunner,
    ancestry::{AncestryError, CallerSnapshot},
};
use std::{
    ffi::OsString,
    path::Path,
    time::{Duration, Instant},
};
use tmt_core::{
    binding::session::{HarnessId, ProviderSessionId},
    driver::{
        ActionResult, Driver,
        caller::{HostAttribution, RuntimeCaller},
    },
};

pub struct CallerEnvironment {
    pub thread_id: Option<OsString>,
    pub process_id: u32,
}

impl CallerEnvironment {
    pub fn current() -> Self {
        Self {
            thread_id: std::env::var_os("CODEX_THREAD_ID"),
            process_id: std::process::id(),
        }
    }
}

pub struct CodexCaller<'a, R> {
    runner: &'a R,
    environment: CallerEnvironment,
}

impl<'a, R: CommandRunner> CodexCaller<'a, R> {
    pub fn new(runner: &'a R, environment: CallerEnvironment) -> Self {
        Self {
            runner,
            environment,
        }
    }

    /// Reused by hooks: the process is evidence of host mode, not identity.
    /// Callers still need a fresh incarnation and independent binding proof.
    pub fn observe_host(&self) -> Result<Option<(HostAttribution, u32)>, AncestryError> {
        self.observe_host_inner(Instant::now() + Duration::from_secs(3), false)
    }

    /// [`Self::observe_host`] within a hook's own deadline: its 3 s cap only tightens it.
    pub fn observe_host_until(
        &self,
        deadline: Instant,
    ) -> Result<Option<(HostAttribution, u32)>, AncestryError> {
        self.observe_host_inner(deadline.min(Instant::now() + Duration::from_secs(3)), false)
    }

    /// Optional environment discovery cannot resolve runtime config overrides.
    pub(super) fn observe_direct_host(
        &self,
        deadline: Instant,
    ) -> Result<Option<(HostAttribution, u32)>, AncestryError> {
        self.observe_host_inner(deadline, true)
    }

    fn observe_host_inner(
        &self,
        deadline: Instant,
        direct: bool,
    ) -> Result<Option<(HostAttribution, u32)>, AncestryError> {
        let snapshot = CallerSnapshot::capture(self.runner, self.environment.process_id, deadline)?;
        observe_snapshot(&snapshot, direct)
    }
}

fn observe_snapshot(
    snapshot: &CallerSnapshot<'_>,
    direct: bool,
) -> Result<Option<(HostAttribution, u32)>, AncestryError> {
    let mut observed = None;
    for (pid, executable) in &snapshot.chain {
        if Path::new(executable)
            .file_name()
            .is_some_and(|name| name == super::NAME)
        {
            let args = snapshot.arguments(*pid)?;
            let args = args.trim();
            let tail = args
                .strip_prefix(executable)
                .filter(|tail| tail.is_empty() || tail.starts_with(char::is_whitespace))
                .or_else(|| {
                    args.strip_prefix(super::NAME)
                        .filter(|tail| tail.is_empty() || tail.starts_with(char::is_whitespace))
                })
                .or_else(|| {
                    // Linux comm is normally a basename while argv[0] may
                    // be absolute. Darwin commonly supplies the full path.
                    let split = args.find(char::is_whitespace).unwrap_or(args.len());
                    (Path::new(&args[..split]).file_name()? == super::NAME)
                        .then_some(&args[split..])
                })
                .ok_or(AncestryError::Unavailable)?;
            // ps does not preserve argv boundaries. Conservatively fence a
            // possible app-server even when global options precede it. A literal
            // app-server word inside an exec prompt can conservatively match too.
            if tail.split_whitespace().any(|word| word == "app-server") {
                return Ok(Some((HostAttribution::Ambiguous, *pid)));
            }
            if direct
                && tail.split_whitespace().any(|word| {
                    matches!(word, "--config" | "--profile")
                            || word.starts_with("--config=")
                            || word.starts_with("--profile=")
                            // Short options also accept attached values. ps
                            // cannot recover quoting, so refuse rather than
                            // infer which configuration the runtime selected.
                            || word.starts_with("-c")
                            || word.starts_with("-p")
                })
            {
                return Err(AncestryError::Unavailable);
            }
            observed.get_or_insert((HostAttribution::Independent, *pid));
        }
    }
    Ok(observed)
}

impl<R: CommandRunner> Driver for CodexCaller<'_, R> {
    type Target = ();
    type Error = AncestryError;
    type Launch = ();

    fn identify_caller(&mut self) -> ActionResult<RuntimeCaller, Self::Error> {
        classify(&self.environment, self.observe_host())
    }
}

pub(super) fn identify(
    snapshot: &CallerSnapshot<'_>,
) -> ActionResult<RuntimeCaller, AncestryError> {
    classify(
        &CallerEnvironment::current(),
        observe_snapshot(snapshot, false),
    )
}

fn classify(
    environment: &CallerEnvironment,
    observation: Result<Option<(HostAttribution, u32)>, AncestryError>,
) -> ActionResult<RuntimeCaller, AncestryError> {
    let host = match observation {
        Ok(observation) => observation,
        Err(error) if environment.thread_id.is_some() => {
            return ActionResult::Failed(error);
        }
        Err(_) => return ActionResult::Unsupported,
    };
    let Some((host, _)) = host else {
        return ActionResult::Unsupported;
    };
    let session = environment
        .thread_id
        .as_ref()
        .and_then(|value| value.to_str())
        .filter(|value| uuid::Uuid::parse_str(value).is_ok())
        .and_then(|value| ProviderSessionId::new(value).ok());
    ActionResult::Completed(RuntimeCaller {
        harness: HarnessId::new(super::NAME).expect("built-in driver ID"),
        session,
        host,
    })
}
