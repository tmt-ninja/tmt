//! Versioned CLI installer delegation. The verified candidate owns publication.

use super::{
    ActivatedInstallation, InstallReport, ManagedInstallation, artifact, invalid,
    receipt::{GitHubProvenance, Provenance},
    release::DownloadedRelease,
};
use crate::{
    bounded_file,
    process::{CommandError, CommandFailure, CommandRequest, CommandRunner},
};
use serde::{Deserialize, Serialize};
use std::{
    fs,
    io::{self, Write},
    os::unix::fs::{DirBuilderExt, OpenOptionsExt},
    path::PathBuf,
    time::{Duration, Instant},
};
use tmt_core::native_install::{Channel, OFFICIAL_REPOSITORY, PinAction};
use uuid::Uuid;

/// Protocols 1 and 2 belong to updaters that validate the former `lib/tmux-team`
/// prefix; protocols 3 and 4 carry the same requests from updaters that
/// validate `lib/tmt`. The candidate serves all four, the updater speaks 3 and 4.
pub const VERSION: u32 = 1;
pub const LIMIT: usize = 16 * 1024;
pub const PR_VERSION: u32 = 2;
pub const PR_LIMIT: usize = 64 * 1024;
pub const MOVED_VERSION: u32 = 3;
pub const MOVED_PR_VERSION: u32 = 4;

fn is_pr(version: u32) -> bool {
    matches!(version, PR_VERSION | MOVED_PR_VERSION)
}

/// The protocol of the byte-transfer object a version carries.
fn transfer_protocol(version: u32) -> u32 {
    if version >= MOVED_VERSION {
        MOVED_VERSION
    } else {
        VERSION
    }
}

fn caller(version: u32) -> super::Caller {
    if version >= MOVED_VERSION {
        super::Caller::Current
    } else {
        super::Caller::Legacy
    }
}

const PROBE_DEADLINE: Duration = Duration::from_secs(30);
const PROBE_EXCERPT_LIMIT: usize = 256;

fn sanitize_excerpt(bytes: &[u8], limit: usize) -> String {
    let text = String::from_utf8_lossy(bytes);
    let mut clean = String::with_capacity(text.len().min(limit));
    for ch in text.chars() {
        let mapped = if ch.is_control() { ' ' } else { ch };
        if clean.len() + mapped.len_utf8() > limit {
            break;
        }
        clean.push(mapped);
    }
    clean.trim().to_owned()
}

fn describe_json_mismatch(expected: &serde_json::Value, actual: &serde_json::Value) -> String {
    let (Some(exp_obj), Some(act_obj)) = (expected.as_object(), actual.as_object()) else {
        return sanitize_excerpt(
            format!("expected JSON object, got {actual}").as_bytes(),
            PROBE_EXCERPT_LIMIT,
        );
    };
    for (key, exp_val) in exp_obj {
        match act_obj.get(key) {
            None => {
                return sanitize_excerpt(
                    format!("missing field {key:?} (expected {exp_val})").as_bytes(),
                    PROBE_EXCERPT_LIMIT,
                );
            }
            Some(act_val) if act_val != exp_val => {
                return sanitize_excerpt(
                    format!("field {key:?}: expected {exp_val}, got {act_val}").as_bytes(),
                    PROBE_EXCERPT_LIMIT,
                );
            }
            Some(_) => {}
        }
    }
    for key in act_obj.keys() {
        if !exp_obj.contains_key(key) {
            return sanitize_excerpt(
                format!("unexpected field {key:?}").as_bytes(),
                PROBE_EXCERPT_LIMIT,
            );
        }
    }
    "value differed from expected probe version".to_owned()
}

#[derive(Debug)]
pub(super) enum UnsupportedReason {
    Timeout {
        elapsed_ms: u128,
        limit_ms: u128,
        source: CommandError,
    },
    Exit {
        code: Option<u32>,
        signal: Option<i32>,
        stderr: Option<String>,
        source: CommandError,
    },
    Command {
        kind: CommandFailure,
        source: CommandError,
    },
    UnexpectedStderr {
        stderr: String,
    },
    InvalidJson {
        detail: String,
    },
    VersionMismatch {
        detail: String,
    },
}

#[derive(Debug)]
pub(super) struct Unsupported(UnsupportedReason);

impl Unsupported {
    fn from_command_error(error: CommandError, elapsed: Duration, limit: Duration) -> Self {
        let reason = match error.kind {
            CommandFailure::Timeout => UnsupportedReason::Timeout {
                elapsed_ms: elapsed.as_millis(),
                limit_ms: limit.as_millis(),
                source: error,
            },
            CommandFailure::Exit { code, signal } => {
                let stderr = error
                    .output
                    .as_ref()
                    .map(|out| sanitize_excerpt(&out.stderr, PROBE_EXCERPT_LIMIT))
                    .filter(|s| !s.is_empty());
                UnsupportedReason::Exit {
                    code,
                    signal,
                    stderr,
                    source: error,
                }
            }
            kind => UnsupportedReason::Command {
                kind,
                source: error,
            },
        };
        Self(reason)
    }
}

impl std::fmt::Display for UnsupportedReason {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Timeout {
                elapsed_ms,
                limit_ms,
                ..
            } => write!(
                formatter,
                "timed out after {elapsed_ms}ms (limit {limit_ms}ms)"
            ),
            Self::Exit {
                code,
                signal,
                stderr,
                ..
            } => {
                match (code, signal) {
                    (Some(code), _) => write!(formatter, "exited with code {code}")?,
                    (None, Some(sig)) => write!(formatter, "terminated by signal {sig}")?,
                    (None, None) => write!(formatter, "exited with unknown status")?,
                }
                if let Some(excerpt) = stderr {
                    write!(formatter, ", stderr: {excerpt}")?;
                }
                Ok(())
            }
            Self::Command { kind, .. } => write!(formatter, "command failed ({kind:?})"),
            Self::UnexpectedStderr { stderr } => {
                write!(formatter, "unexpected stderr: {stderr}")
            }
            Self::InvalidJson { detail } => write!(formatter, "invalid JSON: {detail}"),
            Self::VersionMismatch { detail } => write!(formatter, "JSON mismatch: {detail}"),
        }
    }
}

impl std::fmt::Display for Unsupported {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            formatter,
            "This release needs a newer installer: rerun install.sh with: curl -fsSL https://github.com/{OFFICIAL_REPOSITORY}/releases/latest/download/install.sh | sh (probe: {})",
            self.0
        )
    }
}

impl std::error::Error for Unsupported {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match &self.0 {
            UnsupportedReason::Timeout { source, .. }
            | UnsupportedReason::Exit { source, .. }
            | UnsupportedReason::Command { source, .. } => Some(source),
            UnsupportedReason::UnexpectedStderr { .. }
            | UnsupportedReason::InvalidJson { .. }
            | UnsupportedReason::VersionMismatch { .. } => None,
        }
    }
}

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Request {
    protocol: u32,
    archive: PathBuf,
    manifest: PathBuf,
    prefix: PathBuf,
    target: String,
    version: String,
    archive_sha256: String,
    manifest_sha256: String,
    channel: String,
    pin: String,
    expected_current: String,
    release_id: u64,
}

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Response {
    protocol: u32,
    installation: Option<InstallReport>,
    error: Option<String>,
}

/// Protocol 1 remains frozen. Protocol 2 wraps the same local byte transfer
/// with acquisition provenance and explicit channel intent, without teaching
/// an older executable to interpret unknown evidence. Protocol 4 is protocol 2
/// for an updater that validates `lib/tmt`.
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct PrRequest {
    protocol: u32,
    transfer: Request,
    provenance: Provenance,
    explicit_channel: bool,
}

pub fn probe() -> serde_json::Value {
    serde_json::json!({"protocol": VERSION})
}
pub fn probe_version(version: u32) -> serde_json::Value {
    serde_json::json!({"protocol": version})
}
pub fn input_limit(version: u32) -> usize {
    if is_pr(version) { PR_LIMIT } else { LIMIT }
}

/// Only the candidate calls this. Revalidate local bytes and the complete
/// inventory before entering the existing publication/receipt owner.
pub fn install(
    input: &[u8],
    checkpoint: impl FnMut() -> io::Result<()>,
) -> (serde_json::Value, bool) {
    install_version(VERSION, input, checkpoint)
}

pub fn install_version(
    version: u32,
    input: &[u8],
    checkpoint: impl FnMut() -> io::Result<()>,
) -> (serde_json::Value, bool) {
    let result = (|| {
        if input.len() > input_limit(version) {
            return Err(invalid("Installer handoff exceeds its bound."));
        }
        let (request, provenance, explicit_channel) = match version {
            VERSION | MOVED_VERSION => {
                let request: Request = super::pr_json::parse(input, LIMIT)?;
                let provenance = GitHubProvenance {
                    release_id: request.release_id,
                    manifest_sha256: request.manifest_sha256.clone(),
                }
                .into();
                (request, provenance, true)
            }
            PR_VERSION | MOVED_PR_VERSION => {
                let request: PrRequest = super::pr_json::parse(input, PR_LIMIT)?;
                if request.protocol != version {
                    return Err(invalid("Unsupported PR installer handoff."));
                }
                (
                    request.transfer,
                    request.provenance,
                    request.explicit_channel,
                )
            }
            _ => return Err(invalid("Unsupported native installer handoff.")),
        };
        if request.protocol != transfer_protocol(version)
            || (!is_pr(version) && request.release_id == 0)
            || provenance.manifest_sha256() != request.manifest_sha256
            || provenance.release().is_some_and(|release| {
                release.release_id == 0 || release.release_id != request.release_id
            })
            || (matches!(provenance, Provenance::Pr(_)) && request.release_id != 0)
        {
            return Err(invalid("Unsupported native installer handoff."));
        }
        if !request.archive.is_absolute()
            || !request.manifest.is_absolute()
            || !request.prefix.is_absolute()
        {
            return Err(invalid("Installer handoff paths must be absolute."));
        }
        let target =
            tmt_core::native_install::native_target(std::env::consts::OS, std::env::consts::ARCH)
                .ok_or_else(|| {
                invalid(tmt_core::native_install::unsupported_platform_message(
                    std::env::consts::OS,
                    std::env::consts::ARCH,
                ))
            })?;
        if request.target != target {
            return Err(invalid("Installer handoff target mismatch."));
        }
        let channel = Channel::parse(&request.channel)
            .ok_or_else(|| invalid("Invalid installer channel."))?;
        let pin = match request.pin.as_str() {
            "preserve" => PinAction::Preserve,
            "pin" => PinAction::PinCandidate,
            "clear" => PinAction::Clear,
            _ => return Err(invalid("Invalid installer pin action.")),
        };
        let manifest = bounded_file::read_no_follow(&request.manifest, artifact::MANIFEST_LIMIT)
            .map_err(io::Error::other)?;
        if artifact::digest(&manifest) != request.manifest_sha256 {
            return Err(invalid("Installer handoff manifest checksum mismatch."));
        }
        let archive = bounded_file::read_no_follow(&request.archive, artifact::COMPRESSED_LIMIT)
            .map_err(io::Error::other)?;
        let archive_name = request
            .archive
            .file_name()
            .and_then(|name| name.to_str())
            .ok_or_else(|| invalid("Invalid handoff archive filename."))?;
        let artifact = artifact::acquire_bytes(
            super::Product::Cli,
            &manifest,
            archive_name,
            &archive,
            target,
        )?;
        if artifact.version.to_string() != request.version
            || artifact.sha256 != request.archive_sha256
        {
            return Err(invalid("Installer handoff release mismatch."));
        }
        if is_pr(version) {
            let schema = super::manifest_application_schema(super::Product::Cli, &manifest)?;
            if serde_json::to_value(&schema).map_err(io::Error::other)?
                != super::compiled_application_schema(&schema.source_sha)?
            {
                return Err(invalid(
                    "Candidate manifest schema does not match this compiled binary and source closure.",
                ));
            }
            if let Provenance::Pr(proof) = &provenance {
                proof.verify_manifest(&manifest)?;
            } else {
                // A return to a published channel cannot downgrade local data.
                let local = super::local_application_schema(super::Product::Cli)?;
                super::pr_receipt::admit_databases(
                    super::Product::Cli,
                    &schema,
                    &schema,
                    &local,
                    false,
                )?;
            }
        }
        super::activate(
            super::ActivationRequest {
                caller: caller(version),
                product: super::Product::Cli,
                prefix: &request.prefix,
                channel,
                pin,
                expected: Some(
                    Uuid::parse_str(&request.expected_current).map_err(io::Error::other)?,
                )
                .into(),
                provenance: Some(provenance),
                verifier: None,
                explicit_channel,
                schema: if is_pr(version) {
                    Some(super::manifest_application_schema(
                        super::Product::Cli,
                        &manifest,
                    )?)
                } else {
                    None
                },
            },
            &artifact,
            checkpoint,
        )
    })();
    let (installation, error) = match result {
        Ok(report) => (Some(report), None),
        Err(error) => {
            let activated = error
                .get_ref()
                .and_then(|cause| cause.downcast_ref::<ActivatedInstallation>())
                .map(|cause| cause.report.clone());
            (activated, Some(error.to_string()))
        }
    };
    let failed = error.is_some();
    (
        serde_json::to_value(Response {
            protocol: version,
            installation,
            error,
        })
        .expect("installer report"),
        failed,
    )
}

struct Staging(PathBuf);
impl Staging {
    fn create() -> io::Result<Self> {
        let root = std::env::temp_dir().join(format!("tmt-upgrade-{}", Uuid::new_v4()));
        fs::DirBuilder::new().mode(0o700).create(&root)?;
        Ok(Self(root.canonicalize()?))
    }
    fn write(&self, name: &str, bytes: &[u8], mode: u32) -> io::Result<PathBuf> {
        let path = self.0.join(name);
        let mut file = fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(mode)
            .open(&path)?;
        file.write_all(bytes)?;
        file.sync_all()?;
        Ok(path)
    }
}
impl Drop for Staging {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

pub(super) fn upgrade(
    current: &ManagedInstallation,
    downloaded: &DownloadedRelease,
    channel: Channel,
    pin: PinAction,
    checkpoint: impl FnMut() -> io::Result<()>,
    runner: &impl CommandRunner,
) -> io::Result<InstallReport> {
    upgrade_observed(
        current,
        downloaded,
        channel,
        pin,
        checkpoint,
        runner,
        &|_| {},
    )
}

pub(super) fn upgrade_observed(
    current: &ManagedInstallation,
    downloaded: &DownloadedRelease,
    channel: Channel,
    pin: PinAction,
    mut checkpoint: impl FnMut() -> io::Result<()>,
    runner: &impl CommandRunner,
    progress: super::ProgressObserver<'_>,
) -> io::Result<InstallReport> {
    let version = if matches!(downloaded.provenance, Provenance::Pr(_))
        || matches!(current.state.channel, Channel::Pr(_))
    {
        MOVED_PR_VERSION
    } else {
        MOVED_VERSION
    };
    let limit = input_limit(version);
    progress(super::ProgressEvent::Verifying);
    let artifact = artifact::acquire_candidate(
        &downloaded.manifest,
        &downloaded.archive_name,
        &downloaded.archive,
        &current.target,
    )?;
    if artifact.version != downloaded.version
        || artifact::digest(&downloaded.manifest) != downloaded.provenance.manifest_sha256()
    {
        return Err(invalid(
            "Candidate does not match the verified release metadata.",
        ));
    }
    progress(super::ProgressEvent::Verified);
    let staging = Staging::create()?;
    let result = (|| {
        // The transport decoder validated every entry before creating this private tree.
        let extracted = staging.0.join("candidate");
        fs::DirBuilder::new().mode(0o700).create(&extracted)?;
        for (name, bytes) in &artifact.files {
            let relative = format!("candidate/{name}");
            let parent = staging
                .0
                .join(&relative)
                .parent()
                .expect("candidate parent")
                .to_path_buf();
            fs::DirBuilder::new()
                .recursive(true)
                .mode(0o700)
                .create(parent)?;
            let mode = if artifact.executable_files.contains(name) {
                0o700
            } else {
                0o600
            };
            staging.write(&relative, bytes, mode)?;
        }
        let candidate = extracted.join("tmt");
        let archive = staging.write(&downloaded.archive_name, &downloaded.archive, 0o600)?;
        let manifest = staging.write("dist-manifest.json", &downloaded.manifest, 0o600)?;
        checkpoint()?;
        let probe_started = Instant::now();
        let probe = runner
            .execute(CommandRequest {
                program: std::ffi::OsStr::new("/usr/bin/env"),
                args: &[
                    "-u".into(),
                    "GH_TOKEN".into(),
                    "-u".into(),
                    "GITHUB_TOKEN".into(),
                    super::env_program_operand(&candidate)
                        .map_err(io::Error::other)?
                        .to_owned(),
                    "__native-install".into(),
                    "--handoff-version".into(),
                    version.to_string().into(),
                    "--probe".into(),
                    "--json".into(),
                ],
                input: &[],
                deadline: probe_started + PROBE_DEADLINE,
                max_output_bytes: limit,
            })
            .map_err(|error| {
                io::Error::other(Unsupported::from_command_error(
                    error,
                    probe_started.elapsed(),
                    PROBE_DEADLINE,
                ))
            })?;
        if !probe.stderr.is_empty() {
            return Err(io::Error::other(Unsupported(
                UnsupportedReason::UnexpectedStderr {
                    stderr: sanitize_excerpt(&probe.stderr, PROBE_EXCERPT_LIMIT),
                },
            )));
        }
        let expected_probe = probe_version(version);
        match serde_json::from_slice::<serde_json::Value>(&probe.stdout) {
            Err(error) => {
                return Err(io::Error::other(Unsupported(
                    UnsupportedReason::InvalidJson {
                        detail: sanitize_excerpt(error.to_string().as_bytes(), PROBE_EXCERPT_LIMIT),
                    },
                )));
            }
            Ok(actual) if actual != expected_probe => {
                return Err(io::Error::other(Unsupported(
                    UnsupportedReason::VersionMismatch {
                        detail: describe_json_mismatch(&expected_probe, &actual),
                    },
                )));
            }
            Ok(_) => {}
        }
        checkpoint()?;
        let transfer = Request {
            protocol: transfer_protocol(version),
            archive,
            manifest,
            prefix: current.prefix.clone(),
            target: current.target.clone(),
            version: downloaded.version.to_string(),
            archive_sha256: artifact.sha256,
            manifest_sha256: downloaded.provenance.manifest_sha256().into(),
            channel: channel.as_str().into(),
            pin: match pin {
                PinAction::Preserve => "preserve",
                PinAction::PinCandidate => "pin",
                PinAction::Clear => "clear",
            }
            .into(),
            expected_current: current.id.to_string(),
            release_id: downloaded
                .provenance
                .release()
                .map_or(0, |proof| proof.release_id),
        };
        let input = if is_pr(version) {
            serde_json::to_vec(&PrRequest {
                protocol: version,
                transfer,
                provenance: downloaded.provenance.clone(),
                explicit_channel: downloaded.explicit_channel,
            })
        } else {
            serde_json::to_vec(&transfer)
        }
        .map_err(io::Error::other)?;
        if input.len() > limit {
            return Err(invalid("Installer handoff exceeds its bound."));
        }
        progress(super::ProgressEvent::Activating);
        let result = runner.execute(CommandRequest {
            program: std::ffi::OsStr::new("/usr/bin/env"),
            args: &[
                "-u".into(),
                "GH_TOKEN".into(),
                "-u".into(),
                "GITHUB_TOKEN".into(),
                super::env_program_operand(&candidate)
                    .map_err(io::Error::other)?
                    .to_owned(),
                "__native-install".into(),
                "--handoff-version".into(),
                version.to_string().into(),
                "--json".into(),
            ],
            input: &input,
            deadline: Instant::now() + Duration::from_secs(60),
            max_output_bytes: limit,
        });
        let (output, failed) = match result {
            Ok(output) => (output, false),
            Err(mut error) => {
                if !matches!(
                    error.kind,
                    CommandFailure::Exit {
                        code: Some(1),
                        signal: None
                    }
                ) || error.cleanup_failed()
                {
                    return Err(io::Error::other(format!(
                        "Candidate installer did not return a completed report; inspect the active installation before retrying: {error}"
                    )));
                }
                let output = error.output.take().ok_or_else(|| io::Error::other(error))?;
                (output, true)
            }
        };
        let response = parse_response(&output.stdout)?;
        if !output.stderr.is_empty()
            || response.protocol != version
            || failed != response.error.is_some()
        {
            return Err(invalid(
                "Invalid candidate installer report; inspect the active installation before retrying.",
            ));
        }
        if let Some(report) = &response.installation {
            validate_report(current, downloaded, report)?;
            progress(super::ProgressEvent::Activated);
        }
        match (response.installation, response.error) {
            (Some(report), None) => Ok(report),
            (Some(report), Some(error)) => Err(io::Error::other(ActivatedInstallation {
                report,
                cause: io::Error::other(error),
            })),
            (None, Some(error)) => Err(io::Error::other(error)),
            _ => Err(invalid(
                "Candidate installer omitted its installation report.",
            )),
        }
    })();
    if let Err(cleanup) = fs::remove_dir_all(&staging.0) {
        return Err(match result {
            Ok(report) => io::Error::other(ActivatedInstallation {
                report,
                cause: io::Error::other(format!(
                    "Native installation completed, but owned staging cleanup failed: {cleanup}"
                )),
            }),
            Err(error) => {
                let message = format!("{error}; owned staging cleanup failed: {cleanup}");
                if let Some(active) = error
                    .get_ref()
                    .and_then(|cause| cause.downcast_ref::<ActivatedInstallation>())
                {
                    io::Error::new(
                        error.kind(),
                        ActivatedInstallation {
                            report: active.report.clone(),
                            cause: io::Error::other(message),
                        },
                    )
                } else {
                    io::Error::new(error.kind(), message)
                }
            }
        });
    }
    result
}

fn parse_response(bytes: &[u8]) -> io::Result<Response> {
    let invalid_report = || {
        invalid(
            "Invalid candidate installer report; inspect the active installation before retrying.",
        )
    };
    let value: serde_json::Value = serde_json::from_slice(bytes).map_err(|_| invalid_report())?;
    if value.as_object().is_none_or(|fields| fields.len() != 3) {
        return Err(invalid_report());
    }
    serde_json::from_value(value).map_err(|_| invalid_report())
}

fn validate_report(
    current: &ManagedInstallation,
    downloaded: &DownloadedRelease,
    report: &InstallReport,
) -> io::Result<()> {
    let releases = current
        .prefix
        .join(super::Product::Cli.namespace())
        .join("releases");
    let parent = report
        .active_executable
        .parent()
        .ok_or_else(|| invalid("Invalid candidate installation path."))?;
    if report.version != downloaded.version.to_string()
        || report.executable != current.executable
        || report.active_executable.file_name() != Some(std::ffi::OsStr::new("tmt"))
        || parent.parent() != Some(releases.as_path())
        || parent
            .file_name()
            .and_then(|s| s.to_str())
            .and_then(|s| Uuid::parse_str(s).ok())
            .is_none()
    {
        return Err(invalid(
            "Candidate installation report does not match the selected release.",
        ));
    }
    Ok(())
}

#[cfg(test)]
mod tests;
