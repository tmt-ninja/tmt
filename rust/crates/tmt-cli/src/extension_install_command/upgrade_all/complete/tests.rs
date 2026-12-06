use super::*;
use crate::setup_command::guided::tests::Directory;
use std::{
    fs,
    time::{Duration, Instant},
};

/// The installer-only apply these tests drive: nothing is downloaded ahead.
fn apply_with(
    prefix: &Path,
    plan: Plan,
    progress: bool,
    checkpoint: &(impl Fn() -> bool + Sync),
    install: impl FnMut(
        Product,
        &Path,
        Option<&str>,
        native_install::ProgressObserver<'_>,
    ) -> Result<Value, Failure>,
) -> Value {
    struct Installer<F>(F);
    impl<F> Steps for Installer<F>
    where
        F: FnMut(
            Product,
            &Path,
            Option<&str>,
            native_install::ProgressObserver<'_>,
        ) -> Result<Value, Failure>,
    {
        type Release = ();
        type Restart = ();
        fn upgrade(
            &mut self,
            _: Product,
            _: &Path,
            _: &str,
            _: &str,
            _: Option<io::Result<()>>,
            _: native_install::ProgressObserver<'_>,
            _: &mut Option<()>,
        ) -> Result<Value, Failure> {
            unreachable!("installer-only plans upgrade nothing")
        }
        fn install(
            &mut self,
            product: Product,
            prefix: &Path,
            version: Option<&str>,
            release: Option<io::Result<()>>,
            observe: native_install::ProgressObserver<'_>,
        ) -> Result<Value, Failure> {
            assert!(release.is_none(), "nothing was downloaded ahead");
            (self.0)(product, prefix, version, observe)
        }
        fn restart(&mut self, _: ()) -> Option<&'static str> {
            unreachable!("no upgrade defers a restart")
        }
    }
    run(
        prefix,
        plan,
        &Reporter::new(progress),
        checkpoint,
        &mut Installer(install),
        |_, _, _| {},
    )
}

fn plan() -> Plan {
    Plan {installed:super::super::Plan {products:vec![],pending:vec![]},missing:setup::PRODUCTS.iter().map(|product|
        json!({"product":product.as_str(),"action":"install","channel":"alpha","version":"0.1.0-alpha.2","status":"pending","selected":true,
            "hint":format!("tmt extension install {} --yes",product.as_str())})).collect(),
        providers:vec![json!({"provider":"claude","status":"pending","selected":true,"skills":[],"hooks":[],"hint":"tmt setup claude"})]}
}

#[test]
fn yes_applies_extension_defaults_but_never_new_provider_scopes_and_machine_without_yes_only_reports()
 {
    let mut approved = plan();
    approved.defaults(true);
    assert!(approved.missing.iter().all(|row| row["selected"] == true));
    assert!(
        approved
            .providers
            .iter()
            .all(|row| row["selected"] == false)
    );
    let parsed = Plan::parse(&serde_json::to_vec(&approved.document()).unwrap()).unwrap();
    assert!(approved.same_scope(&parsed));
    approved.defaults(false);
    assert!(
        approved
            .missing
            .iter()
            .chain(&approved.providers)
            .all(|row| row["selected"] == false)
    );
    let (products, providers) = approved.without_consent();
    assert!(
        products
            .iter()
            .all(|row| row["status"] == "consentRequired" && row["hint"].is_string())
    );
    assert_eq!(providers[0]["hint"], "tmt setup claude");
    assert_eq!(providers[0]["status"], "consentRequired");
}

#[test]
fn protocol_refuses_unknown_fields_duplicates_products_and_oversize_before_apply() {
    let original = plan().document();
    assert!(Plan::parse(&serde_json::to_vec(&original).unwrap()).is_some());
    for defect in ["extra", "duplicate", "provider", "version", "unknown field"] {
        let mut document = original.clone();
        match defect {
            "extra" => document["extra"] = true.into(),
            "duplicate" => {
                let duplicate = document["missing"][0].clone();
                document["missing"].as_array_mut().unwrap().push(duplicate);
            }
            "provider" => document["providers"][0]["provider"] = "arbitrary".into(),
            "version" => document["missing"][0]["version"] = "../../payload".into(),
            _ => document["missing"][0]["archive"] = "untrusted".into(),
        }
        assert!(
            Plan::parse(&serde_json::to_vec(&document).unwrap()).is_none(),
            "{defect}"
        );
    }
    assert!(Plan::parse(&vec![b' '; LIMIT + 1]).is_none());
}

#[test]
fn apply_without_selected_items_never_calls_an_installer_or_creates_a_prefix() {
    let root = Directory::new();
    let prefix = root.path.join("custom prefix");
    let mut plan = plan();
    plan.defaults(false);
    let result = apply_with(&prefix, plan, false, &|| false, |_, _, _, _| {
        panic!("no consent")
    });
    assert_eq!(result["providers"][0]["status"], "consentRequired");
    assert!(
        result["products"]
            .as_array()
            .unwrap()
            .iter()
            .all(|row| row["status"] == "consentRequired")
    );
    assert!(!prefix.exists());
}

#[test]
fn a_remote_failure_skips_colab_and_continues_independent_installation() {
    let root = Directory::new();
    let prefix = root.path.join("custom prefix");
    let mut plan = plan();
    plan.defaults(true);
    let mut called = Vec::new();
    let result = apply_with(
        &prefix,
        plan,
        false,
        &|| false,
        |product, actual, version, _| {
            assert_eq!(actual, prefix);
            assert_eq!(version, Some("0.1.0-alpha.2"));
            called.push(product);
            if product == Product::Remote {
                return Err(Failure::new(
                    "EXTENSION_INSTALL_FAILED",
                    "fixture verification refused",
                    1,
                ));
            }
            Ok(json!({"changed":true,"version":version,"skills":{"status":"current"}}))
        },
    );
    assert_eq!(called, [Product::Ops, Product::Remote, Product::Digest]);
    let rows = result["products"].as_array().unwrap();
    assert_eq!(
        rows.iter()
            .map(|r| r["status"].as_str().unwrap())
            .collect::<Vec<_>>(),
        ["changed", "failed", "failed", "changed"]
    );
    assert!(
        rows[2]["message"]
            .as_str()
            .unwrap()
            .contains("needs Remote")
    );
    assert_eq!(result["providers"][0]["status"], "consentRequired");
}

#[test]
fn an_in_process_installer_interrupt_keeps_completed_work_and_stops_later_items() {
    let root = Directory::new();
    let prefix = root.path.join("prefix");
    let mut plan = plan();
    plan.defaults(true);
    let mut called = Vec::new();
    let result = apply_with(&prefix, plan, false, &|| false, |product, _, _, _| {
        called.push(product);
        if product == Product::Remote {
            return Err(Failure::new("EXTENSION_INSTALL_FAILED", "interrupted", 130));
        }
        Ok(json!({"changed":true,"skills":{"status":"current"}}))
    });
    assert_eq!(called, [Product::Ops, Product::Remote]);
    assert_eq!(result["interrupted"], true);
    assert_eq!(result["products"][0]["status"], "changed");
    assert_eq!(result["products"][3]["status"], "failed");
}

/// A real apply owner for the parent's SIGINT/process-boundary regression.
#[test]
fn signal_apply_fixture() {
    let Some(root) = std::env::var_os("TMT_UPGRADE_SIGNAL_ROOT") else {
        return;
    };
    let root = std::path::PathBuf::from(root);
    let mode = std::env::var("TMT_UPGRADE_SIGNAL_MODE").unwrap();
    let mut input = Vec::new();
    io::stdin().read_to_end(&mut input).unwrap();
    let plan = Plan::parse(&input).unwrap();
    let interrupt = tmt_adapters::interrupt::Interrupt::install().unwrap();
    let result = apply_with(
        &root.join("prefix"),
        plan,
        false,
        &|| interrupt.is_interrupted(),
        |product, _, version, _| {
            fs::write(
                root.join(format!("{}.started", product.as_str())),
                b"started",
            )
            .unwrap();
            if product == Product::Remote && !matches!(mode.as_str(), "success" | "late") {
                let blocker = root.join("blocked.fifo");
                nix::unistd::mkfifo(
                    &blocker,
                    nix::sys::stat::Mode::S_IRUSR | nix::sys::stat::Mode::S_IWUSR,
                )
                .unwrap();
                fs::write(root.join("ready"), std::process::id().to_string()).unwrap();
                interrupt
                    .wait_until(Instant::now() + Duration::from_secs(30))
                    .unwrap();
                assert!(
                    interrupt.is_interrupted(),
                    "parent SIGINT never reached apply"
                );
                fs::write(root.join("signal-seen"), b"SIGINT").unwrap();
                if mode == "stubborn" || mode == "deadline" {
                    // Acknowledge actual forwarding, then deliberately stop
                    // reaching checkpoints until bounded group cleanup.
                    let _ = fs::OpenOptions::new().read(true).open(&blocker).unwrap();
                    unreachable!("the test never connects to the blocker");
                }
                return Err(Failure::new(
                    "EXTENSION_INSTALL_FAILED",
                    "interrupted at checkpoint",
                    130,
                ));
            }
            fs::write(
                root.join(format!("{}.completed", product.as_str())),
                version.unwrap().as_bytes(),
            )
            .unwrap();
            Ok(json!({"changed":true,"version":version,"skills":{"status":"current"}}))
        },
    );
    fs::write(
        root.join("child-report"),
        serde_json::to_vec(&result).unwrap(),
    )
    .unwrap();
    std::process::exit(if result["interrupted"] == true {
        130
    } else {
        0
    });
}

#[test]
fn a_foreign_entry_that_appears_after_approval_is_preserved_without_an_installer_call() {
    let root = Directory::new();
    let prefix = root.path.join("prefix");
    std::fs::create_dir_all(prefix.join("bin")).unwrap();
    std::fs::write(prefix.join("bin/tmt-ops"), b"user command").unwrap();
    let mut plan = plan();
    plan.defaults(true);
    plan.missing.retain(|row| row["product"] == "ops");
    let result = apply_with(&prefix, plan, false, &|| false, |_, _, _, _| {
        panic!("ownership changed")
    });
    assert_eq!(result["products"][0]["status"], "failed");
    assert_eq!(
        std::fs::read(prefix.join("bin/tmt-ops")).unwrap(),
        b"user command"
    );
}

#[test]
fn missing_plan_uses_shared_inventory_and_a_foreign_command_never_becomes_a_new_install() {
    let root = Directory::new();
    let prefix = root.path.join("custom prefix");
    std::fs::create_dir_all(prefix.join("bin")).unwrap();
    std::fs::write(prefix.join("bin/tmt-ops"), b"user command").unwrap();
    let mut discovered = Vec::new();
    let planned = Plan::read_with(&prefix, |product| {
        discovered.push(product);
        Ok("0.1.0-alpha.2".into())
    });
    assert_eq!(
        discovered,
        [Product::Remote, Product::Colab, Product::Digest]
    );
    assert!(!planned.missing.iter().any(|row| row["product"] == "ops"));
    assert!(
        planned
            .installed
            .products
            .iter()
            .any(|row| row["product"] == "ops" && row["status"] == "failed")
    );
    assert_eq!(
        std::fs::read(prefix.join("bin/tmt-ops")).unwrap(),
        b"user command"
    );
    assert!(!prefix.join("lib").exists());
}

#[test]
fn read_from_approved_reuses_targets_locally_and_detects_local_drift() {
    let root = Directory::new();
    let prefix = root.path.join("prefix");
    let approved = Plan::read_with(&prefix, |_| Ok("0.1.0-alpha.2".into()));
    let reverified = Plan::read_from_approved(&prefix, &approved);
    assert!(approved.same_scope(&reverified));

    // A foreign command appearing after approval must be detected locally as drift.
    std::fs::create_dir_all(prefix.join("bin")).unwrap();
    std::fs::write(prefix.join("bin/tmt-ops"), b"user command").unwrap();
    let drifted = Plan::read_from_approved(&prefix, &approved);
    assert!(!approved.same_scope(&drifted));
    assert!(!drifted.missing.iter().any(|row| row["product"] == "ops"));
    assert!(
        drifted
            .installed
            .products
            .iter()
            .any(|row| row["product"] == "ops" && row["status"] == "failed")
    );
}

/// Fake effects for the download-ordered apply. Downloads finish on worker threads in
/// `order`, one after another; the last one finishes only after every other product was
/// activated, so an apply that waited for all downloads first would never finish.
struct Staggered {
    order: Vec<Product>,
    failing: Vec<Product>,
    log: Vec<String>,
    activated: std::sync::Arc<(std::sync::Mutex<usize>, std::sync::Condvar)>,
    main: std::thread::ThreadId,
}

fn wait_until(gate: &(std::sync::Mutex<usize>, std::sync::Condvar), count: usize) {
    let (value, changed) = gate;
    let (value, timeout) = changed
        .wait_timeout_while(value.lock().unwrap(), Duration::from_secs(20), |value| {
            *value < count
        })
        .unwrap();
    assert!(
        !timeout.timed_out(),
        "a download waited for {count} steps; saw {value}"
    );
}

fn advance(gate: &(std::sync::Mutex<usize>, std::sync::Condvar)) {
    *gate.0.lock().unwrap() += 1;
    gate.1.notify_all();
}

impl Staggered {
    fn new(order: &[Product], failing: &[Product]) -> Self {
        Self {
            order: order.to_vec(),
            failing: failing.to_vec(),
            log: Vec::new(),
            activated: Default::default(),
            main: std::thread::current().id(),
        }
    }

    fn run(&mut self, prefix: &Path, plan: Plan, reporter: &Reporter) -> Value {
        let order = self.order.clone();
        let activated = self.activated.clone();
        let sent: (std::sync::Mutex<usize>, std::sync::Condvar) = Default::default();
        let shown: (std::sync::Mutex<usize>, std::sync::Condvar) = Default::default();
        run(
            prefix,
            plan,
            reporter,
            &|| false,
            self,
            |requests, observe, ready| {
                let (sender, receiver) = std::sync::mpsc::channel();
                std::thread::scope(|scope| {
                    for (index, request) in requests.iter().enumerate() {
                        let sender = sender.clone();
                        let position = order.iter().position(|p| *p == request.product).unwrap();
                        let (sent, shown, activated, order) = (&sent, &shown, &activated, &order);
                        let count = requests.len();
                        let last = position + 1 == order.len();
                        scope.spawn(move || {
                            observe(
                                index,
                                native_install::ProgressEvent::Selected {
                                    version: "0.1.0-alpha.2",
                                    archive_bytes: 4,
                                },
                            );
                            advance(shown);
                            wait_until(shown, count);
                            wait_until(sent, position);
                            if last {
                                wait_until(activated, order.len() - 1);
                            }
                            observe(index, native_install::ProgressEvent::Downloaded);
                            sender.send((index, Ok(request.product))).unwrap();
                            advance(sent);
                        });
                    }
                    drop(sender);
                    for (index, release) in receiver {
                        ready(index, release);
                    }
                });
            },
        )
    }
}

impl Steps for Staggered {
    type Release = Product;
    type Restart = &'static str;
    fn prefetch(&self, _: &Path, item: &Item) -> Option<native_install::PrefetchRequest> {
        Some(native_install::PrefetchRequest {
            product: item.product(),
            channel: Channel::Alpha,
            version: "0.1.0-alpha.2".into(),
            target: "aarch64-apple-darwin".into(),
        })
    }
    fn upgrade(
        &mut self,
        product: Product,
        _: &Path,
        _: &str,
        selected: &str,
        release: Option<io::Result<Product>>,
        observe: native_install::ProgressObserver<'_>,
        deferred: &mut Option<&'static str>,
    ) -> Result<Value, Failure> {
        assert_eq!(
            std::thread::current().id(),
            self.main,
            "activation stays on one thread"
        );
        assert_eq!(release.unwrap().unwrap(), product, "its own download");
        // The activation's replay of the download is not shown again.
        observe(native_install::ProgressEvent::Selected {
            version: selected,
            archive_bytes: 4,
        });
        observe(native_install::ProgressEvent::Activated);
        self.log.push(product.as_str().into());
        advance(&self.activated);
        if product == Product::Remote {
            *deferred = Some("remote restart");
        }
        if self.failing.contains(&product) {
            return Err(Failure::new(
                "EXTENSION_UPGRADE_FAILED",
                "fixture refused",
                1,
            ));
        }
        Ok(json!({"changed":true,"version":selected,"skills":{"status":"current"}}))
    }
    fn install(
        &mut self,
        _: Product,
        _: &Path,
        _: Option<&str>,
        _: Option<io::Result<Product>>,
        _: native_install::ProgressObserver<'_>,
    ) -> Result<Value, Failure> {
        unreachable!("upgrade-only plans install nothing")
    }
    fn restart(&mut self, restart: &'static str) -> Option<&'static str> {
        self.log.push(restart.into());
        Some("Remote upgraded and restarted in the background.")
    }
}

fn upgrades() -> Plan {
    let pending = setup::PRODUCTS
        .iter()
        .map(|product| (*product, "0.1.0-alpha.1".into(), "0.1.0-alpha.2".into()))
        .collect();
    Plan {
        installed: super::super::Plan {
            products: vec![],
            pending,
        },
        missing: vec![],
        providers: vec![],
    }
}

fn lines(reporter: &Reporter) -> Vec<(Product, String)> {
    let bytes = reporter.captured.as_ref().unwrap().lock().unwrap().clone();
    let mut decoder = crate::native_progress::child::Decoder::default();
    let mut lines = Vec::new();
    decoder.feed(&bytes, &mut |product, event| {
        let kind = format!("{event:?}");
        lines.push((product, kind.split([' ', '{']).next().unwrap().to_owned()));
    });
    assert!(decoder.complete(), "every parent decodes the stream");
    lines
}

fn capturing() -> Reporter {
    let mut reporter = Reporter::new(true);
    reporter.captured = Some(Default::default());
    reporter
}

#[test]
fn each_product_activates_when_its_own_download_is_ready_and_remote_restarts_last() {
    let prefix = std::env::temp_dir().join(format!("tmt-apply-order-{}", std::process::id()));
    let reporter = capturing();
    // Ops downloads last; Colab finishes before Remote and still waits for it.
    let mut steps = Staggered::new(
        &[
            Product::Colab,
            Product::Remote,
            Product::Digest,
            Product::Ops,
        ],
        &[],
    );
    let result = steps.run(&prefix, upgrades(), &reporter);
    assert!(!prefix.exists(), "the fakes write nothing");
    assert_eq!(
        steps.log,
        ["remote", "colab", "digest", "ops", "remote restart"]
    );
    let rows = result["products"].as_array().unwrap();
    assert_eq!(
        rows.iter()
            .map(|row| row["product"].as_str().unwrap())
            .collect::<Vec<_>>(),
        ["ops", "remote", "colab", "digest"],
        "rows keep plan order"
    );
    assert!(rows.iter().all(|row| row["status"] == "changed"));
    assert_eq!(
        rows[1]["details"]["restartHint"],
        "Remote upgraded and restarted in the background."
    );
    assert_eq!(result["interrupted"], false);
    let lines = lines(&reporter);
    // Every row is on screen before the first download finishes.
    assert_eq!(
        lines[..4]
            .iter()
            .map(|(_, kind)| kind.as_str())
            .collect::<Vec<_>>(),
        ["Selected"; 4]
    );
    for product in setup::PRODUCTS {
        let own = lines
            .iter()
            .filter(|(p, _)| *p == product)
            .map(|(_, kind)| kind.as_str())
            .collect::<Vec<_>>();
        assert_eq!(own, ["Selected", "Downloaded", "Activated", "Settled"]);
    }
    // Remote's row stays open until the restart: its final line is the last one.
    assert_eq!(lines.last().unwrap(), &(Product::Remote, "Settled".into()));
}

#[test]
fn a_failed_product_never_skips_the_restart_of_a_replaced_remote() {
    for failing in [Product::Remote, Product::Digest] {
        let prefix = std::env::temp_dir().join(format!("tmt-apply-restart-{}", std::process::id()));
        let reporter = capturing();
        let mut steps = Staggered::new(
            &[
                Product::Ops,
                Product::Remote,
                Product::Colab,
                Product::Digest,
            ],
            &[failing],
        );
        let result = steps.run(&prefix, upgrades(), &reporter);
        assert!(!prefix.exists(), "the fakes write nothing");
        assert_eq!(steps.log.last().unwrap(), "remote restart");
        assert_eq!(
            steps
                .log
                .iter()
                .filter(|line| *line == "remote restart")
                .count(),
            1
        );
        let rows = result["products"].as_array().unwrap();
        let remote = &rows[1];
        if failing == Product::Remote {
            assert_eq!(remote["status"], "failed");
            assert!(
                remote["error"]["suggestion"]
                    .as_str()
                    .unwrap()
                    .contains("restarted in the background")
            );
        } else {
            assert_eq!(rows[3]["status"], "failed");
            assert_eq!(
                remote["details"]["restartHint"],
                "Remote upgraded and restarted in the background."
            );
        }
        let lines = lines(&reporter);
        let finals = |product| {
            lines
                .iter()
                .filter(|(p, kind)| *p == product && (kind == "Settled" || kind == "Failed"))
                .count()
        };
        assert!(
            setup::PRODUCTS
                .into_iter()
                .all(|product| finals(product) == 1)
        );
    }
}
