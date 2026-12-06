//! Managed extension observations and consented upgrades.

use super::post_upgrade::PostUpgradeNotice;
use super::skills::{SkillIntent, settle_skills};
use super::{
    ExtensionListRow, Human, INSTALLABLE_EXTENSIONS, Outcome, ask, extension, extension_list,
    failure, installed, interruptible, prefix, repair_required, require_installable,
};
use crate::{invocation::OutputMode, output::Failure};
use serde_json::{Value, json};
use std::{
    env, fmt, fs, io,
    os::unix::fs::PermissionsExt,
    path::{Path, PathBuf},
};
use tmt_adapters::native_install::{self, Product, UpgradeRequest};
use tmt_cli_style::value;
use tmt_core::native_install::Channel;

pub(super) fn upgrade_extension(
    name: String,
    selected: Option<String>,
    channel: Option<Channel>,
    to: Option<String>,
    unpin: bool,
    yes: bool,
    mode: OutputMode,
) -> Result<Outcome, Failure> {
    let product = extension(&name)?;
    require_installable(product)?;
    let prefix = prefix(selected.as_deref())?;
    if !installed(product, &prefix)? {
        return Err(Failure::new(
            "EXTENSION_NOT_INSTALLED",
            format!("{name} is not installed. Install it with: tmt extension install {name}"),
            1,
        ));
    }
    let affects = to
        .as_deref()
        .and_then(|version| version.parse().ok())
        .map(|version| native_install::affected(&prefix, product, Some(&version)))
        .unwrap_or_default();
    let mut question = format!("Update the {name} extension");
    if let Some(warning) = affects_warning(&affects) {
        question.push_str(&warning);
    }
    if !ask(yes, mode, &question)? {
        return Ok(None);
    }
    let mut outcome = upgrade_at(product, &prefix, channel, to.as_deref(), unpin, None)?;
    if let Some((document, _)) = outcome.as_mut() {
        record_affects(document, &affects);
    }
    Ok(outcome)
}

/// The installed extensions whose declared features stop working, as one
/// sentence for a consent question. A warning only: nothing is blocked.
pub(super) fn affects_warning(affects: &[native_install::Affected]) -> Option<String> {
    if affects.is_empty() {
        return None;
    }
    let features = affects
        .iter()
        .map(|used| format!("{}'s {}", used.extension.as_str(), used.label))
        .collect::<Vec<_>>()
        .join(", ");
    Some(format!(". This stops {features} from working"))
}

pub(super) fn record_affects(document: &mut Value, affects: &[native_install::Affected]) {
    if !affects.is_empty() {
        document["affects"] = affects
            .iter()
            .map(|used| {
                json!({"extension": used.extension.as_str(), "feature": used.feature,
                    "label": used.label})
            })
            .collect::<Vec<_>>()
            .into();
    }
}

pub(super) fn upgrade_at(
    product: Product,
    prefix: &Path,
    channel: Option<Channel>,
    to: Option<&str>,
    unpin: bool,
    selected: Option<(&str, &str)>,
) -> Result<Outcome, Failure> {
    upgrade_at_observed(product, prefix, channel, to, unpin, selected, &|_| {})
}

pub(super) fn upgrade_at_observed(
    product: Product,
    prefix: &Path,
    channel: Option<Channel>,
    to: Option<&str>,
    unpin: bool,
    selected: Option<(&str, &str)>,
    progress: native_install::ProgressObserver<'_>,
) -> Result<Outcome, Failure> {
    upgrade_at_prefetched_observed(
        product, prefix, channel, to, unpin, selected, None, progress, None,
    )
}

#[allow(clippy::too_many_arguments)]
pub(super) fn upgrade_at_prefetched_observed(
    product: Product,
    prefix: &Path,
    channel: Option<Channel>,
    to: Option<&str>,
    unpin: bool,
    selected: Option<(&str, &str)>,
    prefetched: Option<native_install::PrefetchedRelease>,
    progress: native_install::ProgressObserver<'_>,
    mut deferred: Option<&mut Option<native_install::DeferredRestart>>,
) -> Result<Outcome, Failure> {
    let name = product.as_str();
    let current = native_install::inspect_product_prefix(product, prefix)
        .map_err(|error| failure("EXTENSION_INSTALLATION_INVALID", error))?;
    // The immutable executable path below, and the adapter's current-id CAS,
    // carry this snapshot through acquisition and publication.
    if selected.is_some_and(|(previous, _)| {
        current.state.version.to_string() != previous || current.state.pinned_version.is_some()
    }) {
        return Err(Failure::new(
            "EXTENSION_UPGRADE_PLAN_INVALID",
            format!(
                "The {name} installation changed after the upgrade preview. No new release was activated; run tmt upgrade again."
            ),
            1,
        ));
    }
    let executable = current.active_executable;
    // The skills the replaced release carried: only those may be pruned.
    let previous = native_install::release_skill_names(product, &executable)
        .map_err(|error| failure("EXTENSION_INSTALLATION_INVALID", error))?;
    let request = UpgradeRequest {
        executable: &executable,
        channel,
        exact: to,
        unpin,
    };
    let verifier = None;
    let checkpoint = interruptible("Extension update interrupted before activation.")?;
    let before = PostUpgradeNotice::capture(product, Some(&executable));
    let report = match (prefetched, selected) {
        (Some(prefetched), Some(_)) => native_install::upgrade_product_prefetched_observed(
            product, request, prefetched, verifier, checkpoint, progress,
        ),
        (None, Some((_, version))) => native_install::upgrade_product_selected_observed(
            product, request, version, verifier, checkpoint, progress,
        ),
        (_, None) => native_install::upgrade_product(product, request, verifier, checkpoint),
    }
    .map_err(|error| {
        let error = io::Error::new(error.kind(), error);
        let notice = PostUpgradeNotice::after_failure(
            product,
            &error,
            Some(&current.state.version.to_string()),
            before,
            deferred.as_deref_mut(),
        );
        notice.retain(failure("EXTENSION_UPGRADE_FAILED", error))
    })?;
    let notice = PostUpgradeNotice::observe(
        product,
        &report.installation,
        Some(&current.state.version.to_string()),
        before,
        deferred,
    );
    let version = report.installation.version.clone();
    let human = if report.skipped_pinned {
        Human::plain(format!(
            "{name} {version} is pinned; nothing changed. Clear the pin with: tmt extension upgrade {name} --unpin"
        ))
    } else if report.installation.changed {
        Human::done(format!("Updated {name} to {version}."))
    } else {
        Human::plain(format!("{name} {version} is current."))
    };
    let mut document = json!({"extension": name, "installed": true,
        "changed": report.installation.changed, "version": version,
        "skippedPinned": report.skipped_pinned,
        "executable": report.installation.executable});
    let mut human = human;
    // Unpinned no-op upgrades also retry publication after a skills warning.
    if !report.skipped_pinned {
        settle_skills(
            product,
            &report.installation.executable,
            &previous,
            SkillIntent::RefreshOwned,
            &mut document,
            &mut human,
        )
        .map_err(|error| notice.retain(error))?;
    }
    notice.record(&mut document, &mut human);
    Ok(Some((document, human)))
}

pub(crate) fn listing(
    prefix: &Path,
    check: bool,
    search: &std::ffi::OsStr,
) -> Result<(Value, Human), Failure> {
    listing_with_guidance(prefix, check, search, &[]).map(|(document, human, _)| (document, human))
}

pub(crate) fn listing_with_guidance(
    prefix: &Path,
    check: bool,
    search: &std::ffi::OsStr,
    confirmed: &[Value],
) -> Result<(Value, Human, crate::install_guidance::Guidance), Failure> {
    let inventory = super::setup::inventory(prefix);
    let mut rows = Vec::new();
    let mut lines = Vec::new();
    let mut recovery = Vec::new();
    for entry in &inventory {
        let product = entry.product;
        let name = product.as_str();
        let mut cli = None;
        let mut state = None;
        let mut partial = false;
        let mut issue = None;
        match &entry.installation {
            super::setup::Installation::Missing => {}
            super::setup::Installation::PartiallyRemoved => partial = true,
            super::setup::Installation::Managed(installation) => {
                cli = installation.cli_compatibility();
                state = Some(&installation.state);
            }
            super::setup::Installation::Invalid(error) => {
                issue = Some(Issue::io(product, prefix, error))
            }
        }
        let frozen = !INSTALLABLE_EXTENSIONS.contains(&product);
        // A frozen product is only reported while its own installation exists.
        if frozen && issue.as_ref().is_some_and(|issue| issue.unmanaged) {
            issue = None;
        }
        if frozen && state.is_none() && !partial && issue.is_none() {
            continue;
        }
        let shadowed = shadowing_in(product, prefix, search);
        // Only an explicit --check touches the network; unreachable is unknown.
        let update = if check && frozen {
            Some("frozen")
        } else if check {
            let channel = state.as_ref().map_or(Channel::Alpha, |state| state.channel);
            Some(
                match native_install::latest_release_version(product, channel) {
                    Ok(latest) => match &state {
                        Some(state) if latest > state.version => "available",
                        Some(_) => "current",
                        None => "available",
                    },
                    Err(_) => "unknown",
                },
            )
        } else {
            None
        };
        let mut row = entry.facts();
        row["channel"] = json!(state.as_ref().map(|state| state.channel.as_str()));
        row["pinned"] = json!(
            state
                .as_ref()
                .and_then(|state| state.pinned_version.as_ref())
                .map(ToString::to_string)
        );
        row["commands"] = json!(product.links());
        let selected = tmt_adapters::extension_command::resolve(name, search)
            .ok()
            .flatten();
        row["onPath"] = json!(
            selected
                .and_then(|path| fs::canonicalize(path).ok())
                .zip(fs::canonicalize(prefix.join("bin").join(product.executable())).ok())
                .is_some_and(|(selected, managed)| selected == managed)
        );
        row["shadowedBy"] = json!(shadowed);
        if frozen {
            row["frozen"] = true.into();
        }
        if let Some(update) = update {
            row["update"] = update.into();
        }
        let hint = format!(
            "tmt extension rm {name} --yes --prefix {}",
            crate::output::shell_word(&prefix.to_string_lossy())
        );
        if partial {
            row["status"] = "partiallyRemoved".into();
            row["hint"] = hint.clone().into();
            recovery.push(crate::install_guidance::Action::repair(
                name,
                removal_argv(product, prefix),
                "Finish removing this installation",
            ));
        }
        let mut notes = Vec::new();
        if let Some(cli) = cli {
            row["cli"] = cli.to_json();
            if !cli.compatible() {
                recovery.push(crate::install_guidance::Action::repair(
                    "cli",
                    vec!["tmt".into(), "upgrade".into()],
                    "Update TMT before using this extension",
                ));
                notes.push(format!(
                    "requires tmt {} or newer (running {}); run tmt upgrade",
                    cli.minimum, cli.running
                ));
            }
        }
        let explicit = non_default(prefix);
        if state.is_some() {
            // A declaration that cannot be read is simply not shown: the entry
            // itself is already verified above.
            let statuses = native_install::use_statuses(product, prefix).unwrap_or_default();
            if !statuses.is_empty() {
                row["uses"] = statuses
                    .iter()
                    .map(native_install::UseStatus::to_json)
                    .collect::<Vec<_>>()
                    .into();
                notes.extend(statuses.iter().map(|used| use_line(used, explicit)));
            }
        }
        if let Some(issue) = &issue {
            row["status"] = issue.status().into();
            row["path"] = issue.path.to_string_lossy().into_owned().into();
            row["detail"] = issue.detail.clone().into();
            row["hint"] = issue.hint(product, prefix).into();
            notes.push(issue.hint(product, prefix));
            if !issue.unmanaged {
                recovery.push(crate::install_guidance::Action::repair(
                    name,
                    issue
                        .repair
                        .clone()
                        .unwrap_or_else(|| removal_argv(product, prefix)),
                    if issue.repair.is_some() {
                        "Repair this release"
                    } else {
                        "Remove invalid commands before reinstalling"
                    },
                ));
            }
        }
        let status = if let Some(issue) = &issue {
            format!(
                "{}: {} ({})",
                issue.status(),
                value::home_path(&issue.path, env::home_dir().as_deref()),
                issue.detail
            )
        } else if partial {
            format!("partially removed; finish with: {hint}")
        } else {
            match &state {
                Some(state) => format!(
                    "{}{}",
                    state.version,
                    state
                        .pinned_version
                        .as_ref()
                        .map(|pinned| format!(" (pinned {pinned})"))
                        .unwrap_or_default()
                ),
                None => "not installed".into(),
            }
        };
        let status = if frozen {
            format!("{status} (frozen)")
        } else {
            status
        };
        lines.push(ExtensionListRow {
            name: name.into(),
            status,
            update,
            shadowed,
            notes,
        });
        rows.push(row);
    }
    let guidance =
        crate::install_guidance::project(&rows, confirmed, recovery, non_default(prefix), search);
    for row in &mut rows {
        row.as_object_mut().expect("inventory row").remove("onPath");
    }
    Ok((
        json!({"extensions": rows, "guidance": guidance.document()}),
        extension_list(&lines, env::home_dir().as_deref()),
        guidance,
    ))
}

fn removal_argv(product: Product, prefix: &Path) -> Vec<String> {
    vec![
        "tmt".into(),
        "extension".into(),
        "rm".into(),
        product.as_str().into(),
        "--yes".into(),
        "--prefix".into(),
        prefix.to_string_lossy().into_owned(),
    ]
}

/// The prefix only when it is not the one `tmt extension` uses by default, so a
/// printed command carries `--prefix` exactly when it needs it.
fn non_default(prefix: &Path) -> Option<&Path> {
    let canonical = |path: &Path| fs::canonicalize(path).unwrap_or_else(|_| path.to_path_buf());
    let default = native_install::default_install_prefix().ok()?;
    (canonical(&default) != canonical(prefix)).then_some(prefix)
}

/// One dim line per declared use: available, or the exact next step.
fn use_line(used: &native_install::UseStatus, prefix: Option<&Path>) -> String {
    if used.available() {
        format!(
            "{}: uses {} >={}, available",
            used.declared.label,
            used.declared.extension.as_str(),
            used.declared.minimum
        )
    } else {
        used.hint(prefix)
    }
}

/// One extension entry TMT cannot read as a managed installation. Listing
/// reports it beside the healthy entries instead of failing as a whole.
struct Issue {
    path: PathBuf,
    /// A command link with no TMT activation behind it: not TMT's file.
    unmanaged: bool,
    detail: String,
    /// The exact repair when verification found damage the installer can restore.
    repair: Option<Vec<String>>,
}

impl Issue {
    fn new(product: Product, prefix: &Path, error: &dyn fmt::Display) -> Self {
        let unmanaged = !matches!(
            exists(&prefix.join(product.namespace()).join("current")),
            Ok(true)
        );
        Self {
            path: prefix.join("bin").join(product.executable()),
            unmanaged,
            detail: if unmanaged {
                "no TMT installation behind it".into()
            } else {
                error.to_string()
            },
            repair: None,
        }
    }

    fn io(product: Product, prefix: &Path, error: &io::Error) -> Self {
        let mut issue = Self::new(product, prefix, error);
        issue.repair = repair_required(error).map(super::repair_argv);
        issue
    }

    fn status(&self) -> &'static str {
        if self.repair.is_some() {
            "repairRequired"
        } else if self.unmanaged {
            "unmanaged"
        } else {
            "invalid"
        }
    }

    /// A repair that never points back at the failing listing.
    fn hint(&self, product: Product, prefix: &Path) -> String {
        let name = product.as_str();
        let prefix = crate::output::shell_word(&prefix.to_string_lossy());
        if let Some(command) = &self.repair {
            format!(
                "repair this release with: {}",
                crate::install_guidance::command(command)
            )
        } else if self.unmanaged {
            format!(
                "move or remove {}, then install the managed one with: tmt extension install {name} --yes --prefix {prefix}",
                crate::output::shell_word(&self.path.to_string_lossy())
            )
        } else {
            format!(
                "remove its commands with: tmt extension rm {name} --yes --prefix {prefix}, then reinstall it"
            )
        }
    }
}

/// Every other `tmt-<name>` command on PATH that does not resolve to this
/// installation's file. Paths are canonicalized; nothing is executed.
pub(super) fn shadowing_in(
    product: Product,
    prefix: &Path,
    search: &std::ffi::OsStr,
) -> Vec<String> {
    let mut found = Vec::new();
    for link in product.links() {
        let ours = fs::canonicalize(prefix.join("bin").join(link)).ok();
        for directory in env::split_paths(search) {
            let candidate = directory.join(link);
            let Ok(metadata) = fs::metadata(&candidate) else {
                continue;
            };
            if !metadata.is_file() || metadata.permissions().mode() & 0o111 == 0 {
                continue;
            }
            let Ok(resolved) = fs::canonicalize(&candidate) else {
                continue;
            };
            if Some(&resolved) != ours.as_ref() {
                let shown = candidate.display().to_string();
                if !found.contains(&shown) {
                    found.push(shown);
                }
            }
        }
    }
    found
}

fn exists(path: &Path) -> io::Result<bool> {
    match fs::symlink_metadata(path) {
        Ok(_) => Ok(true),
        Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(false),
        Err(error) => Err(error),
    }
}

// Source-checked command samples for the printed-command guard.
#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "The {name} installation changed after the upgrade preview. No new release was activated; run tmt upgrade again.",
        &[" again"],
        &[("{name}", "ops")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "requires tmt {} or newer (running {}); run tmt upgrade",
        &[""],
        // The version subject is prose; the run clause is the command to parse.
        &[("requires tmt {}", "requires CLI version"), ("{}", "5.0.0")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "move or remove {}, then install the managed one with: tmt extension install {name} --yes --prefix {prefix}",
        &[""],
        &[
            ("{name}", "ops"),
            ("{prefix}", "/tmp/hint-prefix"),
            ("{}", "/tmp/hint-prefix/bin/tmt-ops"),
        ],
    ),
    crate::cli_style_tests::HintSpec::core(
        "remove its commands with: tmt extension rm {name} --yes --prefix {prefix}, then reinstall it",
        &[", then"],
        &[("{name}", "ops"), ("{prefix}", "/tmp/hint-prefix")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "tmt extension rm {name} --yes --prefix {}",
        &[""],
        &[
            ("{name}", "ops"),
            ("{SUGGESTED_EXTENSION}", "ops"),
            ("{}", "/tmp/hint-prefix"),
        ],
    ),
    crate::cli_style_tests::HintSpec::core(
        "{name} is not installed. Install it with: tmt extension install {name}",
        &[""],
        &[
            ("{name}", "ops"),
            ("{}", "ops"),
            ("{SUGGESTED_EXTENSION}", "ops"),
        ],
    ),
    crate::cli_style_tests::HintSpec::core(
        "{name} {version} is pinned; nothing changed. Clear the pin with: tmt extension upgrade {name} --unpin",
        &[""],
        &[
            ("{name}", "ops"),
            ("{}", "ops"),
            ("{SUGGESTED_EXTENSION}", "ops"),
        ],
    ),
];
