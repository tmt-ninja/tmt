//! Versioned whole-upgrade plan. Legacy installed-only callers keep their original protocol.
use super::super::setup::{self, Installation};
use super::*;
use crate::native_progress::child::{Reporter, UpgradeProgress};
use crate::setup_command::guided::{extensions::choose, upgrade as providers};
use tmt_cli_style::stream::Stream;
use tmt_core::native_install::Channel;

pub(crate) const CAPABILITY: &[u8] = b"{\"upgradePlan\":2}\n";
pub(crate) struct Plan {
    pub(crate) installed: super::Plan,
    pub(crate) missing: Vec<Value>,
    pub(crate) providers: Vec<Value>,
}

impl Plan {
    pub(crate) fn read(prefix: &Path) -> Self {
        let entries = setup::inventory(prefix);
        let mut requests = Vec::new();
        for entry in &entries {
            match &entry.installation {
                Installation::Managed(current) if current.state.pinned_version.is_none() => {
                    requests.push((entry.product, current.state.channel));
                }
                Installation::Missing => {
                    requests.push((entry.product, Channel::Alpha));
                }
                _ => {}
            }
        }
        let discovered = native_install::latest_release_versions(&requests);
        let mut results: std::collections::BTreeMap<&'static str, io::Result<String>> = requests
            .into_iter()
            .zip(discovered)
            .map(|((product, _), res)| (product.as_str(), res.map(|v| v.to_string())))
            .collect();
        let installed = super::plan_entries(setup::inventory(prefix), true, |product, _| {
            results
                .remove(product.as_str())
                .unwrap_or_else(|| Err(io::Error::other("Missing discovery result.")))
        });
        Self::finish_read(prefix, installed, |product| {
            results
                .remove(product.as_str())
                .unwrap_or_else(|| Err(io::Error::other("Missing discovery result.")))
        })
    }

    /// Re-verifies local inventory and provider scopes against an already-approved plan
    /// without repeating network discovery.
    pub(crate) fn read_from_approved(prefix: &Path, approved: &Self) -> Self {
        let installed = super::plan_from_approved(prefix, &approved.installed);
        Self::finish_read(prefix, installed, |product| {
            approved
                .missing
                .iter()
                .find(|row| {
                    row["product"] == product.as_str()
                        && row["action"] == "install"
                        && row["status"] == "pending"
                })
                .and_then(|row| row["version"].as_str())
                .map(ToOwned::to_owned)
                .ok_or_else(|| {
                    io::Error::other("Installation changed after approval; run tmt upgrade again.")
                })
        })
    }

    /// A pinned CLI's plan (#6137): the installed extensions as they are and the local
    /// provider scopes, with no update discovery and no product to install, so no network.
    /// `providers` are the local provider scope rows (`providers::read` in production).
    pub(crate) fn offline(prefix: &Path, providers: Vec<Value>) -> Self {
        Self {
            installed: super::offline(prefix),
            missing: Vec::new(),
            providers,
        }
    }

    #[cfg(test)]
    fn read_with(prefix: &Path, discover: impl FnMut(Product) -> io::Result<String>) -> Self {
        let installed = super::plan(prefix);
        Self::finish_read(prefix, installed, discover)
    }

    fn finish_read(
        prefix: &Path,
        installed: super::Plan,
        mut discover: impl FnMut(Product) -> io::Result<String>,
    ) -> Self {
        let mut missing = Vec::new();
        for entry in setup::inventory(prefix) {
            let product = entry.product;
            let retry = format!(
                "tmt extension install {} --yes --prefix {}",
                product.as_str(),
                crate::output::shell_word(&prefix.to_string_lossy())
            );
            let planned=match &entry.installation {
                Installation::Missing => Some(discover(product).map(|version| json!({"product":product.as_str(),"action":"install","version":version,"channel":"alpha","status":"pending","selected":true,"hint":retry}))),
                Installation::Managed(current) if current.state.pinned_version.is_none()
                    && installed.products.iter().any(|row|row["product"]==product.as_str() && row["status"]=="unchanged") => {
                    match entry.plan() {
                        Ok(state) if !state.skills_current => Some(Ok(json!({"product":product.as_str(),"action":"skills","version":state.version,"status":"pending","selected":true,"hint":retry}))),
                        Err(error) => Some(Err(io::Error::other(error.to_string()))),
                        _=>None,
                    }
                }
                _=>None,
            };
            if let Some(planned) = planned {
                missing.push(planned.unwrap_or_else(|error|json!({"product":product.as_str(),"action":"install","status":"failed","selected":false,"message":error.to_string(),"hint":retry})));
            }
        }
        Self {
            installed,
            missing,
            providers: providers::read(prefix),
        }
    }

    pub(crate) fn document(&self) -> Value {
        json!({"version":2,"installed":self.installed.document(),"missing":self.missing,"providers":self.providers})
    }

    pub(crate) fn parse(bytes: &[u8]) -> Option<Self> {
        if bytes.len() > LIMIT {
            return None;
        }
        let v: Value = serde_json::from_slice(bytes).ok()?;
        if v.as_object()?.len() != 4 || v["version"] != 2 {
            return None;
        }
        let installed = super::Plan::parse(&serde_json::to_vec(&v["installed"]).ok()?)?;
        let missing = v["missing"].as_array()?.clone();
        let providers = v["providers"].as_array()?.clone();
        if missing.len() > setup::PRODUCTS.len() || providers.len() > 16 {
            return None;
        }
        let mut seen = Vec::new();
        for row in &missing {
            if row.as_object()?.keys().any(|key| {
                ![
                    "product", "action", "version", "channel", "status", "selected", "hint",
                    "message",
                ]
                .contains(&key.as_str())
            }) {
                return None;
            }
            let name = row["product"].as_str()?;
            super::protocol::product(name)?;
            if seen.contains(&name)
                || !row["selected"].is_boolean()
                || !row["hint"].is_string()
                || !matches!(row["action"].as_str(), Some("install" | "skills"))
            {
                return None;
            }
            seen.push(name);
            match row["status"].as_str()? {
                "pending" => {
                    super::protocol::version(&row["version"])?;
                    if row["action"] == "install" && row["channel"] != "alpha" {
                        return None;
                    }
                }
                "failed" if row["message"].is_string() && row["selected"] == false => {}
                _ => return None,
            }
        }
        let mut seen = Vec::new();
        for row in &providers {
            if row.as_object()?.keys().any(|key| {
                ![
                    "provider", "status", "selected", "skills", "hooks", "hint", "message",
                ]
                .contains(&key.as_str())
            }) {
                return None;
            }
            let name = row["provider"].as_str()?;
            if seen.contains(&name) || !row["selected"].is_boolean() || !row["hint"].is_string() {
                return None;
            }
            seen.push(name);
            match row["status"].as_str()? {
                "pending"
                    if tmt_adapters::drivers::Registry::builtin()
                        .find(name)
                        .is_some()
                        && row["skills"].is_array()
                        && row["hooks"].is_array() => {}
                "needsApproval" | "skipped"
                    if row["selected"] == false && row["message"].is_string() => {}
                _ => return None,
            }
        }
        Some(Self {
            installed,
            missing,
            providers,
        })
    }

    pub(crate) fn pending(&self) -> bool {
        self.missing
            .iter()
            .chain(&self.providers)
            .any(|r| r["status"] == "pending")
    }

    /// --yes never authorizes a new provider scope, including at a human terminal.
    pub(crate) fn defaults(&mut self, extension_consent: bool) {
        for row in &mut self.missing {
            row["selected"] = (extension_consent && row["status"] == "pending").into();
        }
        for row in &mut self.providers {
            row["selected"] = false.into();
        }
    }

    pub(crate) fn select(
        &mut self,
        output: &mut Stream<impl Write>,
        interactive: bool,
    ) -> io::Result<bool> {
        let labels = self
            .missing
            .iter()
            .map(|row| {
                format!(
                    "{}: {} {} (bundled skills included){}",
                    row["product"].as_str().unwrap(),
                    row["action"].as_str().unwrap(),
                    row["version"].as_str().unwrap_or("unknown"),
                    if row["product"] == "colab" {
                        "; needs remote"
                    } else {
                        ""
                    }
                )
            })
            .chain(self.providers.iter().map(|row| {
                format!(
                    "{} integration: {}",
                    row["provider"].as_str().unwrap(),
                    row["hint"].as_str().unwrap()
                )
            }))
            .collect::<Vec<_>>();
        let mut selected = self
            .missing
            .iter()
            .chain(&self.providers)
            .map(|row| row["selected"] == true)
            .collect::<Vec<_>>();
        let remote = self
            .missing
            .iter()
            .position(|row| row["product"] == "remote");
        let colab = self
            .missing
            .iter()
            .position(|row| row["product"] == "colab");
        let eligible = self
            .missing
            .iter()
            .chain(&self.providers)
            .map(|row| row["status"] == "pending")
            .collect::<Vec<_>>();
        let accepted = if !interactive {
            for (label, selected) in labels.iter().zip(&selected) {
                writeln!(output, "  [{}] {label}", if *selected { "x" } else { " " })?;
            }
            true
        } else {
            choose(output, &labels, &mut selected, |index, selected| {
                if !eligible[index] {
                    return Some("This item needs the displayed recovery command.".into());
                }
                selected[index] = !selected[index];
                if let (Some(remote), Some(colab)) = (remote, colab) {
                    if index == remote && !selected[remote] && selected[colab] {
                        selected[colab] = false;
                        return Some("Colab was unchecked because it needs Remote.".into());
                    }
                    if index == colab && selected[colab] && !selected[remote] {
                        if !eligible[remote] {
                            selected[colab] = false;
                            return Some(
                                "Remote needs attention before Colab can be installed.".into(),
                            );
                        }
                        selected[remote] = true;
                        return Some("Remote was checked because Colab needs it.".into());
                    }
                }
                None
            })?
        };
        for (row, selected) in self
            .missing
            .iter_mut()
            .chain(&mut self.providers)
            .zip(selected)
        {
            row["selected"] = selected.into();
        }
        if self.providers.iter().any(|r| r["selected"] == true) {
            let hooks = self
                .providers
                .iter()
                .filter(|r| r["selected"] == true)
                .flat_map(|r| r["hooks"].as_array().into_iter().flatten())
                .collect::<Vec<_>>();
            if hooks.iter().any(|hook| hook["usage"] == true) {
                writeln!(output, "{}", crate::setup_command::USAGE_NOTE)?;
            } else if !hooks.is_empty() {
                writeln!(output, "{}", crate::setup_command::ANSWERS_NOTE)?;
            }
            for row in self.providers.iter().filter(|r| r["selected"] == true) {
                for skill in row["skills"].as_array().into_iter().flatten() {
                    writeln!(
                        output,
                        "  skill: {}",
                        skill["path"].as_str().unwrap_or("unknown")
                    )?;
                }
                for hooks in row["hooks"].as_array().into_iter().flatten() {
                    writeln!(
                        output,
                        "  {}: {}",
                        hooks["path"].as_str().unwrap_or("unknown"),
                        hooks["events"].as_str().unwrap_or("hooks")
                    )?;
                }
            }
        }
        Ok(accepted)
    }

    /// Consent covers scope and exact versions, independent of selection and diagnostic wording.
    pub(crate) fn same_scope(&self, other: &Self) -> bool {
        crate::native_upgrade_command::extension_targets(&self.installed)
            == crate::native_upgrade_command::extension_targets(&other.installed)
            && self.missing.len() == other.missing.len()
            && self.providers.len() == other.providers.len()
            && self.missing.iter().zip(&other.missing).all(|(a, b)| {
                ["product", "action", "version", "status"]
                    .iter()
                    .all(|key| a[key] == b[key])
            })
            && self
                .providers
                .iter()
                .zip(&other.providers)
                .all(|(a, b)| providers::same_scope(a, b))
    }

    pub(crate) fn without_consent(mut self) -> (Vec<Value>, Vec<Value>) {
        let mut products = super::without_consent(self.installed, Ok(false));
        products.retain(|row| {
            !self
                .missing
                .iter()
                .any(|missing| missing["product"] == row["product"])
        });
        for row in &mut self.missing {
            if row["status"] == "pending" {
                row["status"] = "consentRequired".into();
            }
        }
        for row in &mut self.providers {
            if row["status"] == "pending" {
                row["status"] = "consentRequired".into();
            }
        }
        products.extend(self.missing);
        (products, self.providers)
    }
}

pub(crate) fn apply(
    prefix: &Path,
    plan: Plan,
    progress: bool,
    checkpoint: &(impl Fn() -> bool + Sync),
) -> Value {
    run(
        prefix,
        plan,
        &Reporter::new(progress),
        checkpoint,
        &mut Native,
        |requests, observe, ready| {
            native_install::prefetch_releases_each(requests, checkpoint, observe, |i, r| {
                ready(i, r)
            })
        },
    )
}

/// The per-item effects of one apply. Tests replace the network, activation and restart.
trait Steps {
    type Release;
    type Restart;
    /// The download `item` can take ahead of its activation, if any.
    fn prefetch(&self, prefix: &Path, item: &Item) -> Option<native_install::PrefetchRequest> {
        item.prefetch(prefix)
    }
    #[allow(clippy::too_many_arguments)]
    fn upgrade(
        &mut self,
        product: Product,
        prefix: &Path,
        previous: &str,
        selected: &str,
        release: Option<io::Result<Self::Release>>,
        observe: native_install::ProgressObserver<'_>,
        deferred: &mut Option<Self::Restart>,
    ) -> Result<Value, Failure>;
    fn install(
        &mut self,
        product: Product,
        prefix: &Path,
        version: Option<&str>,
        release: Option<io::Result<Self::Release>>,
        observe: native_install::ProgressObserver<'_>,
    ) -> Result<Value, Failure>;
    fn restart(&mut self, restart: Self::Restart) -> Option<&'static str>;
}

struct Native;

impl Steps for Native {
    type Release = native_install::PrefetchedRelease;
    type Restart = native_install::DeferredRestart;
    fn upgrade(
        &mut self,
        product: Product,
        prefix: &Path,
        previous: &str,
        selected: &str,
        release: Option<io::Result<Self::Release>>,
        observe: native_install::ProgressObserver<'_>,
        deferred: &mut Option<Self::Restart>,
    ) -> Result<Value, Failure> {
        let release = release
            .transpose()
            .map_err(|error| failure("EXTENSION_UPGRADE_FAILED", error))?;
        super::super::list_upgrade::upgrade_at_prefetched_observed(
            product,
            prefix,
            None,
            None,
            false,
            Some((previous, selected)),
            release,
            observe,
            Some(deferred),
        )
        .map(|outcome| outcome.expect("consented upgrade always reports").0)
    }
    fn install(
        &mut self,
        product: Product,
        prefix: &Path,
        version: Option<&str>,
        release: Option<io::Result<Self::Release>>,
        observe: native_install::ProgressObserver<'_>,
    ) -> Result<Value, Failure> {
        setup::apply_at(product, prefix, version, release, observe)
    }
    fn restart(&mut self, restart: Self::Restart) -> Option<&'static str> {
        restart.run()
    }
}

/// One planned change: an installed product to upgrade or an approved missing row.
enum Item {
    Upgrade {
        product: Product,
        previous: String,
        selected: String,
    },
    Missing(Value),
}

impl Item {
    fn product(&self) -> Product {
        match self {
            Self::Upgrade { product, .. } => *product,
            Self::Missing(row) => {
                super::protocol::product(row["product"].as_str().expect("validated product"))
                    .expect("official product")
            }
        }
    }

    /// Whether applying this item may change its product.
    fn changes(&self) -> bool {
        match self {
            Self::Upgrade { .. } => true,
            Self::Missing(row) => row["status"] == "pending" && row["selected"] == true,
        }
    }

    /// The download this item can take ahead of its activation, if any.
    fn prefetch(&self, prefix: &Path) -> Option<native_install::PrefetchRequest> {
        let product = self.product();
        match self {
            Self::Upgrade {
                previous, selected, ..
            } => {
                let current = native_install::inspect_product_prefix(product, prefix).ok()?;
                (current.state.version.to_string() == *previous
                    && current.state.pinned_version.is_none()
                    && !matches!(current.state.channel, Channel::Pr(_)))
                .then(|| native_install::PrefetchRequest {
                    product,
                    channel: current.state.channel,
                    version: selected.clone(),
                    target: current.target,
                })
            }
            Self::Missing(row) => {
                let missing = setup::inventory(prefix).into_iter().any(|entry| {
                    entry.product == product && matches!(entry.installation, Installation::Missing)
                });
                let target = tmt_core::native_install::native_target(
                    std::env::consts::OS,
                    std::env::consts::ARCH,
                )?;
                (self.changes() && row["action"] == "install" && missing).then(|| {
                    native_install::PrefetchRequest {
                        product,
                        channel: Channel::Alpha,
                        version: row["version"].as_str().unwrap_or_default().to_owned(),
                        target: target.to_owned(),
                    }
                })
            }
        }
    }
}

/// Downloads every item it can at once and activates each one, on this thread, as soon as
/// its own download is ready; an item waits only for a dependency in the same plan
/// (Colab for Remote). The one deferred Remote restart runs after every item.
fn run<S: Steps>(
    prefix: &Path,
    plan: Plan,
    reporter: &Reporter,
    checkpoint: &(impl Fn() -> bool + Sync),
    steps: &mut S,
    download: impl FnOnce(
        &[native_install::PrefetchRequest],
        &(dyn Fn(usize, native_install::ProgressEvent<'_>) + Sync),
        &mut dyn FnMut(usize, io::Result<S::Release>),
    ),
) -> Value {
    let mut products = plan.installed.products;
    products.retain(|row| {
        !plan
            .missing
            .iter()
            .any(|missing| missing["product"] == row["product"])
    });
    // New scopes are checked and applied before any extension publication can add bundled skills.
    let (providers, interrupted) = providers::apply(prefix, &plan.providers, checkpoint);
    let items = plan
        .installed
        .pending
        .into_iter()
        .map(|(product, previous, selected)| Item::Upgrade {
            product,
            previous,
            selected,
        })
        .chain(plan.missing.into_iter().map(Item::Missing))
        .collect::<Vec<_>>();
    let mut state = Run {
        prefix,
        reporter,
        checkpoint,
        steps,
        rows: items.iter().map(|_| None).collect(),
        held: Vec::new(),
        deferred: None,
        held_settle: None,
        interrupted,
        items: &items,
    };
    let mut requests = Vec::new();
    let mut requested = Vec::new();
    if !state.interrupted {
        for (index, item) in items.iter().enumerate() {
            if let Some(request) = state.steps.prefetch(prefix, item) {
                requests.push(request);
                requested.push(index);
            }
        }
    }
    let observe = |request: usize, event: native_install::ProgressEvent<'_>| {
        reporter.observe(items[requested[request]].product(), event);
    };
    download(&requests, &observe, &mut |request, release| {
        state.ready(requested[request], Some(release));
    });
    for index in 0..items.len() {
        if state.rows[index].is_none() && !state.held.iter().any(|(held, _)| *held == index) {
            state.ready(index, None);
        }
    }
    while let Some((index, release)) = state.held.pop() {
        state.apply(index, release);
    }
    state.restart();
    let interrupted = state.interrupted | checkpoint();
    products.extend(
        state
            .rows
            .into_iter()
            .map(|row| row.expect("every item settles")),
    );
    json!({"products":products,"providers":providers,"interrupted":interrupted})
}

struct Run<'a, S: Steps, C> {
    prefix: &'a Path,
    reporter: &'a Reporter,
    checkpoint: &'a C,
    steps: &'a mut S,
    items: &'a [Item],
    rows: Vec<Option<Value>>,
    /// Ready items waiting for a dependency in the same plan.
    held: Vec<(usize, Option<io::Result<S::Release>>)>,
    deferred: Option<S::Restart>,
    /// The deferred Remote's final progress line, sent after its restart.
    held_settle: Option<(usize, bool)>,
    interrupted: bool,
}

impl<S: Steps, C: Fn() -> bool> Run<'_, S, C> {
    /// Applies `index` now, or holds it while a dependency in this plan is unsettled,
    /// then applies every held item that no longer waits.
    fn ready(&mut self, index: usize, release: Option<io::Result<S::Release>>) {
        if self.waits(index) {
            self.held.push((index, release));
            return;
        }
        self.apply(index, release);
        while let Some(position) = self.held.iter().position(|(held, _)| !self.waits(*held)) {
            let (held, release) = self.held.remove(position);
            self.apply(held, release);
        }
    }

    fn waits(&self, index: usize) -> bool {
        setup::dependencies(self.items[index].product())
            .iter()
            .any(|dependency| {
                self.items.iter().enumerate().any(|(other, item)| {
                    item.product() == *dependency && item.changes() && self.rows[other].is_none()
                })
            })
    }

    fn apply(&mut self, index: usize, release: Option<io::Result<S::Release>>) {
        let item = &self.items[index];
        let product = item.product();
        let streamed = release.is_some();
        let reporter = self.reporter;
        // A download already showed on the screen; the activation's replay of it does not.
        let observe = |event: native_install::ProgressEvent<'_>| {
            if !(streamed
                && matches!(
                    event,
                    native_install::ProgressEvent::Selected { .. }
                        | native_install::ProgressEvent::Download { .. }
                        | native_install::ProgressEvent::Downloaded
                ))
            {
                reporter.observe(product, event);
            }
        };
        let row = match item {
            Item::Upgrade {
                previous, selected, ..
            } => {
                self.interrupted |= (self.checkpoint)();
                if self.interrupted {
                    skipped(product)
                } else {
                    let deferring = self.deferred.is_none();
                    let mut deferred = None;
                    let result = self.steps.upgrade(
                        product,
                        self.prefix,
                        previous,
                        selected,
                        release,
                        &observe,
                        &mut deferred,
                    );
                    debug_assert!(deferring || deferred.is_none(), "one Remote per plan");
                    let held = deferred.is_some();
                    if held {
                        self.deferred = deferred;
                    }
                    match result {
                        Ok(document) => {
                            let warning = document["skills"]["status"] == "warning";
                            if held {
                                self.held_settle = Some((index, warning));
                            } else {
                                reporter.send(product, UpgradeProgress::Settled { warning });
                            }
                            super::upgraded(product, document)
                        }
                        Err(error) => {
                            reporter.send(product, UpgradeProgress::Failed);
                            self.interrupted = error.status == 130;
                            let mut row = super::failed(product, error);
                            row["interrupted"] = self.interrupted.into();
                            row
                        }
                    }
                }
            }
            Item::Missing(row) => self.install(product, row.clone(), release, &observe),
        };
        // A block that showed a download but ended without a final line closes as stopped.
        if row["status"] != "changed"
            && row["status"] != "unchanged"
            && self.held_settle.is_none_or(|(held, _)| held != index)
        {
            self.close(product);
        }
        self.rows[index] = Some(row);
    }

    fn install(
        &mut self,
        product: Product,
        mut row: Value,
        release: Option<io::Result<S::Release>>,
        observe: native_install::ProgressObserver<'_>,
    ) -> Value {
        if row["status"] != "pending" {
            return row;
        }
        if row["selected"] != true {
            row["status"] = "consentRequired".into();
            return row;
        }
        self.interrupted |= (self.checkpoint)();
        if self.interrupted {
            return skipped(product);
        }
        if setup::dependencies(product).contains(&Product::Remote) && !remote_ready(self.prefix) {
            let mut result = skipped(product);
            result["message"] = "Remote is not ready; Colab needs Remote.".into();
            return result;
        }
        let expected_missing = row["action"] == "install";
        let state = setup::inventory(self.prefix)
            .into_iter()
            .find(|entry| entry.product == product)
            .expect("official inventory");
        let unchanged = match &state.installation {
            Installation::Missing => expected_missing,
            Installation::Managed(current) => {
                !expected_missing
                    && current.state.pinned_version.is_none()
                    && current.state.version.to_string() == row["version"].as_str().unwrap_or("")
            }
            _ => false,
        };
        if !unchanged {
            row["status"] = "failed".into();
            row["message"] = "Installation changed after approval; run tmt upgrade again.".into();
            return row;
        }
        let version = row["version"].as_str().unwrap_or_default().to_owned();
        match self.steps.install(
            product,
            self.prefix,
            expected_missing.then_some(version.as_str()),
            release,
            observe,
        ) {
            Ok(document) => {
                self.reporter.send(
                    product,
                    UpgradeProgress::Settled {
                        warning: document["skills"]["status"] == "warning",
                    },
                );
                row["status"] = if document["changed"] == true {
                    "changed"
                } else {
                    "unchanged"
                }
                .into();
                row["details"] = document;
                row
            }
            Err(error) => {
                self.interrupted = error.status == 130;
                self.reporter.send(product, UpgradeProgress::Failed);
                let mut result = super::failed(product, error);
                result["interrupted"] = self.interrupted.into();
                result
            }
        }
    }

    /// Sends a stopped line for a block left open, unless its final line was sent.
    fn close(&self, product: Product) {
        if self.reporter.started(product) && !self.reporter.finished(product) {
            self.reporter.send(product, UpgradeProgress::Failed);
        }
    }

    /// Runs the one deferred Remote restart, even when a later item failed or was
    /// interrupted, and reports its hint on the Remote row.
    fn restart(&mut self) {
        let Some(restart) = self.deferred.take() else {
            return;
        };
        let hint = self.steps.restart(restart);
        let Some(index) = self.items.iter().position(|item| {
            matches!(item, Item::Upgrade { .. }) && item.product() == Product::Remote
        }) else {
            return;
        };
        let row = self.rows[index].as_mut().expect("the Remote row settled");
        if let Some(hint) = hint {
            if row["status"] == "failed" {
                let suggestion = match row["error"]["suggestion"].as_str() {
                    Some(old) => format!("{old} {hint}"),
                    None => hint.into(),
                };
                row["error"]["suggestion"] = suggestion.into();
            } else {
                row["details"]["restartHint"] = hint.into();
            }
        }
        if let Some((_, warning)) = self.held_settle.take() {
            self.reporter
                .send(Product::Remote, UpgradeProgress::Settled { warning });
        }
    }
}

fn remote_ready(prefix: &Path) -> bool {
    native_install::inspect_product_prefix(Product::Remote, prefix).is_ok()
}
fn skipped(product: Product) -> Value {
    json!({"product":product.as_str(),"status":"failed","message":"Upgrade interrupted; no later item was changed.","hint":"tmt upgrade"})
}

pub(crate) fn execute(planning: bool, progress: bool, mode: OutputMode) -> io::Result<u8> {
    let result = (|| -> Result<(Value, u8), Failure> {
        let executable =
            std::env::current_exe().map_err(|e| failure("EXTENSION_UPGRADE_FAILED", e))?;
        let current = native_install::inspect(&executable)
            .map_err(|e| failure("EXTENSION_UPGRADE_FAILED", e))?;
        if planning {
            tmt_cli_style::stream::stderr()
                .write_all(CAPABILITY)
                .map_err(|e| failure("EXTENSION_UPGRADE_FAILED", e))?;
            let mut bytes = Vec::new();
            let _ = io::stdin().take((LIMIT + 1) as u64).read_to_end(&mut bytes);
            let planned = if !bytes.is_empty()
                && let Some(approved) = Plan::parse(&bytes)
            {
                Plan::read_from_approved(current.prefix(), &approved)
            } else {
                Plan::read(current.prefix())
            };
            return Ok((planned.document(), 0));
        }
        let mut bytes = Vec::new();
        io::stdin()
            .take((LIMIT + 1) as u64)
            .read_to_end(&mut bytes)
            .map_err(|e| failure("EXTENSION_UPGRADE_FAILED", e))?;
        let plan = Plan::parse(&bytes).ok_or_else(|| {
            Failure::new(
                "EXTENSION_UPGRADE_PLAN_INVALID",
                "Invalid whole-upgrade plan; run tmt upgrade again.",
                1,
            )
        })?;
        let interrupt = tmt_adapters::interrupt::Interrupt::install()
            .map_err(|e| failure("EXTENSION_UPGRADE_FAILED", e))?;
        let document = apply(current.prefix(), plan, progress, &|| {
            interrupt.is_interrupted()
        });
        let status = if document["interrupted"] == true {
            130
        } else {
            u8::from(
                document["products"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .chain(document["providers"].as_array().unwrap())
                    .any(|row| row["status"] == "failed"),
            )
        };
        Ok((document, status))
    })();
    match result {
        Ok((document, status)) => {
            writeln!(tmt_cli_style::stream::stdout(mode.json), "{document}")?;
            Ok(status)
        }
        Err(error) => error.publish(mode),
    }
}

#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "tmt extension install {} --yes --prefix {}",
        &[""],
        &[("{}", "ops")],
    ),
    crate::cli_style_tests::HintSpec::core("tmt upgrade", &[""], &[]),
    crate::cli_style_tests::HintSpec::core(
        "Installation changed after approval; run tmt upgrade again.",
        &[" again."],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Invalid whole-upgrade plan; run tmt upgrade again.",
        &[" again."],
        &[],
    ),
];

#[cfg(test)]
#[path = "complete/tests.rs"]
mod tests;
