//! Verified extension installation through the existing native installer.

use super::{
    Human, InstalledExtension, failure, installed, interruptible, post_upgrade::PostUpgradeNotice,
};
use crate::output::Failure;
use serde_json::json;
use std::{env, io, path::Path};
use tmt_adapters::native_install::{self, InstallRequest, Product, UpgradeRequest};
use tmt_core::native_install::{Channel, PinAction};

/// The installed extension's report and its active command link.
pub(super) fn install(
    product: Product,
    prefix: &Path,
    channel: Option<Channel>,
    exact: Option<&str>,
    archive: Option<&str>,
    manifest: Option<&str>,
    progress: native_install::ProgressObserver<'_>,
) -> Result<InstalledExtension, Failure> {
    let name = product.as_str();
    let target = tmt_core::native_install::native_target(env::consts::OS, env::consts::ARCH)
        .ok_or_else(|| {
            Failure::new(
                "EXTENSION_UNSUPPORTED",
                format!("No {name} artifact supports this platform."),
                1,
            )
        })?;
    let current = if installed(product, prefix)? {
        Some(
            native_install::inspect_product_prefix(product, prefix)
                .map_err(|error| failure("EXTENSION_INSTALLATION_INVALID", error))?,
        )
    } else {
        None
    };
    let executable = current.as_ref().map_or_else(
        || prefix.join("bin").join(product.executable()),
        |current| current.active_executable.clone(),
    );
    // The skills the replaced release carried: only those may be pruned.
    let previous = match &current {
        Some(_) => native_install::release_skill_names(product, &executable)
            .map_err(|error| failure("EXTENSION_INSTALLATION_INVALID", error))?,
        None => Vec::new(),
    };
    let channel = channel
        .or_else(|| current.as_ref().map(|current| current.state.channel))
        .unwrap_or(Channel::Alpha);
    let checkpoint = interruptible("Extension installation interrupted before activation.")?;
    let before = PostUpgradeNotice::capture(
        product,
        current
            .as_ref()
            .map(|current| current.active_executable.as_path()),
    );
    let result = match (archive, manifest) {
        (Some(archive), Some(manifest)) => native_install::install_product(
            product,
            InstallRequest {
                archive: Path::new(archive),
                manifest: Path::new(manifest),
                prefix,
                target,
                channel,
                pin: PinAction::Preserve,
            },
            None,
            checkpoint,
        ),
        (None, None) if current.is_some() => native_install::upgrade_product(
            product,
            UpgradeRequest {
                executable: &executable,
                channel: Some(channel),
                exact,
                unpin: false,
            },
            None,
            checkpoint,
        )
        .map(|report| report.installation)
        .map_err(|error| io::Error::new(error.kind(), error)),
        (None, None) => native_install::install_release_observed(
            product,
            native_install::ReleaseInstallRequest {
                prefix,
                target,
                channel,
                exact,
            },
            None,
            checkpoint,
            progress,
        ),
        _ => {
            return Err(Failure::new(
                "USAGE_ERROR",
                "Archive and manifest must be supplied together.",
                1,
            ));
        }
    };
    let previous_version = current
        .as_ref()
        .map(|current| current.state.version.to_string());
    let report = result.map_err(|error| {
        let notice = PostUpgradeNotice::after_failure(
            product,
            &error,
            previous_version.as_deref(),
            before,
            None,
        );
        notice.retain(installation_failure(error))
    })?;
    let notice =
        PostUpgradeNotice::observe(product, &report, previous_version.as_deref(), before, None);
    let human = if report.changed {
        let mut human = Human::done(format!(
            "Installed {name} {} at {}.",
            report.version,
            report.executable.display()
        ));
        if current.is_none() {
            offer_tmux(product, &mut human);
        }
        human
    } else {
        Human::plain(format!("{name} {} is already installed.", report.version))
    };
    Ok(InstalledExtension {
        document: json!({"extension": name, "installed": true, "changed": report.changed,
            "version": report.version, "executable": report.executable}),
        human,
        executable: report.executable,
        previous,
        notice,
    })
}

/// The product's tmux offer after a first install, only inside tmux.
pub(super) fn offer_tmux(product: Product, human: &mut Human) {
    if let Some(offer) = product
        .tmux_offer()
        .filter(|_| env::var_os("TMUX").is_some())
    {
        human.push(offer.into());
    }
}

fn installation_failure(error: io::Error) -> Failure {
    failure("EXTENSION_INSTALL_FAILED", error)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn missing_local_archive_and_invalid_published_bytes_remain_installation_failures() {
        for kind in [io::ErrorKind::NotFound, io::ErrorKind::InvalidData] {
            let error = installation_failure(io::Error::new(kind, "bad archive"));
            assert_eq!(error.code, "EXTENSION_INSTALL_FAILED");
            assert!(error.message.contains("bad archive"));
        }
    }
}
