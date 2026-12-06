//! Internal offline installer composition; no config discovery or skill mutation.

use crate::{invocation::OutputMode, output::Failure};
use std::{
    io::{self, Write},
    path::Path,
};
use tmt_adapters::native_install;
use tmt_core::native_install::{Channel, PinAction};

pub fn schema(source_sha: &str, mode: OutputMode) -> io::Result<u8> {
    match native_install::compiled_application_schema(source_sha) {
        Ok(record) => {
            let mut stdout = tmt_cli_style::stream::stdout(true);
            writeln!(stdout, "{record}")?;
            Ok(0)
        }
        Err(error) => Failure::new("NATIVE_SCHEMA_EXPORT_FAILED", error.to_string(), 1)
            .caused_by(error)
            .publish(mode),
    }
}

pub fn execute(
    product: tmt_core::native_install::Product,
    archive: &str,
    manifest: &str,
    prefix: &str,
    channel: Channel,
    pin: PinAction,
    mode: OutputMode,
) -> io::Result<u8> {
    if let Some(refusal) = platform_refusal("NATIVE_INSTALL_UNSUPPORTED") {
        return refusal.publish(mode);
    }
    let target =
        tmt_core::native_install::native_target(std::env::consts::OS, std::env::consts::ARCH)
            .expect("a platform with no refusal has a native target");
    let interrupt = match tmt_adapters::interrupt::Interrupt::install() {
        Ok(interrupt) => interrupt,
        Err(error) => {
            return Failure::new("NATIVE_INSTALL_FAILED", error.to_string(), 1)
                .caused_by(error)
                .publish(mode);
        }
    };
    let request = native_install::InstallRequest {
        archive: Path::new(archive),
        manifest: Path::new(manifest),
        prefix: Path::new(prefix),
        target,
        channel,
        pin,
    };
    let verifier = None;
    let report = match native_install::install_product(product, request, verifier, || {
        if interrupt.is_interrupted() {
            Err(io::Error::new(
                io::ErrorKind::Interrupted,
                "Native installation interrupted before activation.",
            ))
        } else {
            Ok(())
        }
    }) {
        Ok(report) => report,
        Err(error) => {
            let exit = if error.kind() == io::ErrorKind::Interrupted {
                130
            } else {
                1
            };
            return Failure::new("NATIVE_INSTALL_FAILED", error.to_string(), exit)
                .caused_by(error)
                .publish(mode);
        }
    };
    let mut stdout = tmt_cli_style::stream::stdout(mode.json);
    let terminal = stdout.terminal();
    if mode.json {
        writeln!(
            stdout,
            "{}",
            serde_json::json!({"executable": report.executable, "version": report.version, "changed": report.changed})
        )?;
    } else {
        let what = format!(
            "{} {} at {}",
            product.executable(),
            report.version,
            Path::new(prefix)
                .join("bin")
                .join(product.executable())
                .display()
        );
        if report.changed {
            tmt_cli_style::message::success(&mut stdout, terminal, &format!("Installed {what}"))?;
        } else {
            writeln!(stdout, "Current {what}")?;
        }
    }
    Ok(0)
}

/// The version is admitted by the typed grammar before reading input or writing.
pub fn handoff(version: u32, probe: bool, mode: OutputMode) -> io::Result<u8> {
    if !mode.json {
        return Failure::new(
            "NATIVE_INSTALL_FAILED",
            "Installer handoff requires --json.",
            1,
        )
        .publish(mode);
    }
    let mut stdout = tmt_cli_style::stream::stdout(mode.json);
    if probe {
        writeln!(
            stdout,
            "{}",
            native_install::handoff::probe_version(version)
        )?;
        return Ok(0);
    }
    let input = match tmt_adapters::response_input::read_stdin_bounded(
        std::time::Duration::from_secs(5),
        native_install::handoff::input_limit(version),
    ) {
        Ok(input) => input,
        Err(error) => {
            return Failure::new("NATIVE_INSTALL_FAILED", error.to_string(), 1).publish(mode);
        }
    };
    let interrupt = tmt_adapters::interrupt::Interrupt::install()?;
    let (report, failed) =
        native_install::handoff::install_version(version, input.as_bytes(), || {
            if interrupt.is_interrupted() {
                Err(io::Error::new(
                    io::ErrorKind::Interrupted,
                    "Native installation interrupted before activation.",
                ))
            } else {
                Ok(())
            }
        });
    writeln!(stdout, "{report}")?;
    Ok(u8::from(failed))
}

/// The plain refusal on a platform with no native artifact, such as an Intel Mac (#7273).
/// It is checked before anything is fetched, written or pinned.
pub(crate) fn platform_refusal(code: &'static str) -> Option<Failure> {
    platform_refusal_for(std::env::consts::OS, std::env::consts::ARCH, code)
}

fn platform_refusal_for(os: &str, architecture: &str, code: &'static str) -> Option<Failure> {
    tmt_core::native_install::native_target(os, architecture)
        .is_none()
        .then(|| {
            Failure::new(
                code,
                tmt_core::native_install::unsupported_platform_message(os, architecture),
                1,
            )
        })
}

#[cfg(test)]
mod platform_tests {
    #[test]
    fn an_intel_mac_is_refused_plainly_and_supported_platforms_are_not() {
        let refusal = super::platform_refusal_for("macos", "x86_64", "NATIVE_INSTALL_UNSUPPORTED")
            .expect("Intel Mac is refused");
        assert_eq!(refusal.code, "NATIVE_INSTALL_UNSUPPORTED");
        assert_eq!(
            refusal.message,
            "Intel Mac (x86_64) is not supported. Nothing was changed."
        );
        for (os, architecture) in [
            ("macos", "aarch64"),
            ("linux", "aarch64"),
            ("linux", "x86_64"),
        ] {
            assert!(super::platform_refusal_for(os, architecture, "X").is_none());
        }
        assert!(super::platform_refusal_for("windows", "x86_64", "X").is_some());
    }
}
