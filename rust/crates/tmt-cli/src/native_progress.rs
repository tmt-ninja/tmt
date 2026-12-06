//! Shared native installation/upgrade observations mapped to the CLI style component.
use std::{
    cell::RefCell,
    rc::Rc,
    sync::{Arc, Mutex, PoisonError, mpsc},
    thread::JoinHandle,
    time::{Duration, Instant},
};
use tmt_adapters::native_install::{Product, ProgressEvent};
use tmt_cli_style::{
    Interaction,
    progress::{Live, SPINNER, SPINNER_TICK, State, Step, StepProgress, Transfer},
};

fn product_label(product: Product) -> &'static str {
    if product == Product::Cli {
        "tmt"
    } else {
        product.as_str()
    }
}

/// The one owner of standard output while progress shows. Every product block
/// of one observed run draws through it, under one lock and one spinner, and
/// anything printed meanwhile goes through [`Screen::note`].
pub(crate) struct Screen(Rc<Shared>);

struct Shared {
    view: Arc<Mutex<View>>,
    /// Only a live, colored terminal animates; pipes, `--json`, dumb terminals and
    /// `NO_COLOR` keep the still mark and their exact bytes.
    animate: bool,
    ticker: RefCell<Option<Ticker>>,
}

/// One product's block on a [`Screen`].
pub(crate) struct InstallProgress {
    shared: Rc<Shared>,
    block: usize,
    product: Product,
    action: &'static str,
    started: Instant,
    step: Step,
    transfer: Option<Transfer>,
}

/// What both the observing thread and the spinner ticker draw, one at a time.
struct View {
    live: Live,
    enabled: bool,
    animate: bool,
    cursor_hidden: bool,
    output_failed: bool,
    last_draw: Option<Instant>,
    /// When the spinner started turning; frames count from here.
    since: Instant,
    frame: Option<usize>,
}

impl View {
    fn draw(&mut self) {
        self.paint(None);
    }

    fn paint(&mut self, note: Option<&str>) {
        if self.output_failed || !self.enabled {
            return;
        }
        let mut output = tmt_cli_style::stream::stdout(false);
        if self.animate && self.live.running() && !self.cursor_hidden {
            if tmt_cli_style::progress::hide_cursor(&mut output).is_err() {
                self.output_failed = true;
                return;
            }
            self.cursor_hidden = true;
        }
        let terminal = output.terminal();
        // Read each frame: the terminal may be resized while progress shows.
        self.live
            .height(crossterm::terminal::size().ok().map(|(_, rows)| rows));
        self.output_failed = match note {
            Some(note) => self.live.note(&mut output, terminal, note),
            None => self.live.write(&mut output, terminal),
        }
        .is_err();
        self.last_draw = Some(Instant::now());
    }

    fn restore_cursor(&mut self) {
        if !self.cursor_hidden {
            return;
        }
        self.cursor_hidden = false;
        if !self.output_failed {
            let mut output = tmt_cli_style::stream::stdout(false);
            let _ = tmt_cli_style::progress::show_cursor(&mut output);
        }
    }

    /// Turns the running mark to the frame `now` selects and redraws when it moved.
    /// Nothing turns once no step runs.
    fn tick(&mut self, now: Instant) -> bool {
        if !self.live.running() {
            return false;
        }
        let frame = (now.saturating_duration_since(self.since).as_millis()
            / SPINNER_TICK.as_millis()) as usize
            % SPINNER.len();
        if self.frame == Some(frame) {
            return false;
        }
        self.frame = Some(frame);
        self.live.frame(frame);
        self.draw();
        true
    }
}

fn lock<T>(value: &Mutex<T>) -> std::sync::MutexGuard<'_, T> {
    value.lock().unwrap_or_else(PoisonError::into_inner)
}

/// Redraws the spinner every tick between events. It lives only while a step may run and
/// is joined when no block runs any more or the screen is dropped.
struct Ticker {
    stop: mpsc::Sender<()>,
    thread: JoinHandle<()>,
}

impl Ticker {
    fn start(view: Arc<Mutex<View>>, tick: Duration) -> Option<Self> {
        let (stop, stopped) = mpsc::channel::<()>();
        lock(&view).since = Instant::now();
        let thread = std::thread::Builder::new()
            .name("tmt-progress-spinner".into())
            .spawn(move || {
                // A message or a dropped sender both end the wait at once.
                while let Err(mpsc::RecvTimeoutError::Timeout) = stopped.recv_timeout(tick) {
                    lock(&view).tick(Instant::now());
                }
            })
            .ok()?;
        Some(Self { stop, thread })
    }

    fn stop(self) {
        let _ = self.stop.send(());
        let _ = self.thread.join();
    }
}

impl Shared {
    fn start_ticker(&self) {
        let mut ticker = self.ticker.borrow_mut();
        if self.animate && ticker.is_none() {
            *ticker = Ticker::start(Arc::clone(&self.view), SPINNER_TICK);
        }
    }

    /// Joins the ticker and shows the caret again once no block runs.
    fn rest_if_idle(&self) {
        if lock(&self.view).live.running() {
            return;
        }
        if let Some(ticker) = self.ticker.borrow_mut().take() {
            ticker.stop();
        }
        lock(&self.view).restore_cursor();
    }
}

impl Drop for Shared {
    fn drop(&mut self) {
        if let Some(ticker) = self.ticker.get_mut().take() {
            ticker.stop();
        }
        lock(&self.view).restore_cursor();
    }
}

impl Screen {
    pub(crate) fn new(interaction: Interaction) -> Self {
        let live = interaction.stdout && !interaction.dumb;
        let animate = live && !interaction.json && tmt_cli_style::Terminal::stdout(false).color;
        Self(Rc::new(Shared {
            view: Arc::new(Mutex::new(View {
                live: Live::new(live),
                enabled: !interaction.json,
                animate,
                cursor_hidden: false,
                output_failed: false,
                last_draw: None,
                since: Instant::now(),
                frame: None,
            })),
            animate,
            ticker: RefCell::new(None),
        }))
    }

    /// Adds `product`'s block below every block already on this screen.
    pub(crate) fn product(&self, action: &'static str, product: Product) -> InstallProgress {
        self.ranked(action, product, usize::MAX)
    }

    /// Adds `product`'s block at its place in the plan (`rank`), whatever order the
    /// products start in.
    pub(crate) fn ranked(
        &self,
        action: &'static str,
        product: Product,
        rank: usize,
    ) -> InstallProgress {
        let block = lock(&self.0.view)
            .live
            .add_ranked(&format!("{action} {}", product_label(product)), rank);
        InstallProgress {
            shared: Rc::clone(&self.0),
            block,
            product,
            action,
            started: Instant::now(),
            step: Step::Download,
            transfer: None,
        }
    }

    /// Prints a line above the blocks still in progress; they redraw below it.
    #[allow(
        dead_code,
        reason = "the screen's only path for output during progress"
    )]
    pub(crate) fn note(&self, text: &str) {
        lock(&self.0.view).paint(Some(text));
    }
}

impl InstallProgress {
    /// A screen of its own, for a caller that shows one product at a time.
    pub(crate) fn new(action: &'static str, product: Product, interaction: Interaction) -> Self {
        Screen::new(interaction).product(action, product)
    }

    pub(crate) fn observe(&mut self, event: ProgressEvent<'_>) {
        let mut view = lock(&self.shared.view);
        let (step, state, transfer, detail) = match event {
            ProgressEvent::Selected {
                version,
                archive_bytes,
            } => {
                view.live.block(self.block).title(&format!(
                    "{} {} {version}",
                    self.action,
                    product_label(self.product)
                ));
                self.started = Instant::now();
                (
                    Step::Download,
                    State::Running,
                    Some(Transfer {
                        received_bytes: 0,
                        total_bytes: Some(archive_bytes),
                        elapsed: Duration::ZERO,
                    }),
                    String::new(),
                )
            }
            ProgressEvent::Download {
                received_bytes,
                total_bytes,
            } => (
                Step::Download,
                State::Running,
                Some(Transfer {
                    received_bytes,
                    total_bytes: total_bytes
                        .or_else(|| self.transfer.and_then(|transfer| transfer.total_bytes)),
                    elapsed: self.started.elapsed(),
                }),
                String::new(),
            ),
            ProgressEvent::Downloaded => (
                Step::Download,
                State::Done,
                self.transfer,
                "archive downloaded".into(),
            ),
            ProgressEvent::Verifying => (
                Step::Verify,
                State::Running,
                None,
                "checking release record and archive".into(),
            ),
            ProgressEvent::Verified => (
                Step::Verify,
                State::Done,
                None,
                "checksum matches the release record; archive checked".into(),
            ),
            ProgressEvent::Activating => (
                Step::Activate,
                State::Running,
                None,
                "publishing verified release".into(),
            ),
            ProgressEvent::Activated => (
                Step::Activate,
                State::Running,
                None,
                "settling bundled agent skills".into(),
            ),
        };
        self.step = step;
        if step == Step::Download {
            self.transfer = transfer;
        }
        view.live.block(self.block).update(StepProgress {
            step,
            state,
            transfer,
            detail: &detail,
        });
        let throttled = matches!(event, ProgressEvent::Download { .. })
            && view
                .last_draw
                .is_some_and(|last| last.elapsed() < Duration::from_millis(100));
        if !throttled {
            view.draw();
        }
        let running = view.live.running();
        drop(view);
        if running {
            self.shared.start_ticker();
        }
    }

    pub(crate) fn settled(&mut self, warning: bool) {
        let mut view = lock(&self.shared.view);
        view.live.block(self.block).update(StepProgress {
            step: Step::Activate,
            state: if warning { State::Warning } else { State::Done },
            transfer: None,
            detail: if warning {
                "installed; skills need attention"
            } else {
                "release and bundled skills ready"
            },
        });
        view.draw();
        drop(view);
        self.shared.rest_if_idle();
    }

    pub(crate) fn failed(&mut self) {
        let mut view = lock(&self.shared.view);
        view.live.block(self.block).update(StepProgress {
            step: self.step,
            state: State::Failed,
            transfer: None,
            detail: "stopped; inspect the reported installation outcome",
        });
        view.draw();
        drop(view);
        self.shared.rest_if_idle();
    }
}

/// Private new-CLI observations. The final stdout document remains the legacy protocol.
pub(crate) mod child {
    use super::*;
    use serde_json::{Value, json};
    use std::io::Write;

    pub(crate) const CAPABILITY: &[u8] = b"{\"upgradeProgress\":1}\n";
    pub(crate) const LIMIT: usize = 1024 * 1024;
    const LINE_LIMIT: usize = 1024;

    #[derive(Debug)]
    pub(crate) enum UpgradeProgress {
        Selected {
            version: String,
            archive_bytes: u64,
        },
        Download {
            received_bytes: u64,
            total_bytes: Option<u64>,
        },
        Downloaded,
        Verifying,
        Verified,
        Activating,
        Activated,
        Settled {
            warning: bool,
        },
        Failed,
    }
    impl UpgradeProgress {
        fn from_observation(event: ProgressEvent<'_>) -> Self {
            match event {
                ProgressEvent::Selected {
                    version,
                    archive_bytes,
                } => Self::Selected {
                    version: version.into(),
                    archive_bytes,
                },
                ProgressEvent::Download {
                    received_bytes,
                    total_bytes,
                } => Self::Download {
                    received_bytes,
                    total_bytes,
                },
                ProgressEvent::Downloaded => Self::Downloaded,
                ProgressEvent::Verifying => Self::Verifying,
                ProgressEvent::Verified => Self::Verified,
                ProgressEvent::Activating => Self::Activating,
                ProgressEvent::Activated => Self::Activated,
            }
        }
        pub(crate) fn present(&self, progress: &mut InstallProgress) {
            progress.observe(match self {
                Self::Selected {
                    version,
                    archive_bytes,
                } => ProgressEvent::Selected {
                    version,
                    archive_bytes: *archive_bytes,
                },
                Self::Download {
                    received_bytes,
                    total_bytes,
                } => ProgressEvent::Download {
                    received_bytes: *received_bytes,
                    total_bytes: *total_bytes,
                },
                Self::Downloaded => ProgressEvent::Downloaded,
                Self::Verifying => ProgressEvent::Verifying,
                Self::Verified => ProgressEvent::Verified,
                Self::Activating => ProgressEvent::Activating,
                Self::Activated => ProgressEvent::Activated,
                Self::Settled { warning } => return progress.settled(*warning),
                Self::Failed => return progress.failed(),
            });
        }
    }

    fn event_document(event: UpgradeProgress) -> Value {
        match event {
            UpgradeProgress::Selected {
                version,
                archive_bytes,
            } => json!({"kind":"selected","version":version,"archive_bytes":archive_bytes}),
            UpgradeProgress::Download {
                received_bytes,
                total_bytes,
            } => {
                json!({"kind":"download","received_bytes":received_bytes,"total_bytes":total_bytes})
            }
            UpgradeProgress::Settled { warning } => json!({"kind":"settled","warning":warning}),
            UpgradeProgress::Downloaded => json!({"kind":"downloaded"}),
            UpgradeProgress::Verifying => json!({"kind":"verifying"}),
            UpgradeProgress::Verified => json!({"kind":"verified"}),
            UpgradeProgress::Activating => json!({"kind":"activating"}),
            UpgradeProgress::Activated => json!({"kind":"activated"}),
            UpgradeProgress::Failed => json!({"kind":"failed"}),
        }
    }

    fn parse(bytes: &[u8]) -> Option<(Product, UpgradeProgress)> {
        let record: Value = serde_json::from_slice(bytes).ok()?;
        if record.as_object()?.len() != 3 || record["version"].as_u64() != Some(1) {
            return None;
        }
        let product = Product::ALL.into_iter().find(|p| {
            *p != Product::Cli && p.as_str() == record["product"].as_str().unwrap_or("")
        })?;
        let event = &record["event"];
        let fields = event.as_object()?.len();
        let parsed = match event["kind"].as_str()? {
            "selected" if fields == 3 => {
                let version = event["version"].as_str()?;
                if version.is_empty() || version.len() > 128 {
                    return None;
                }
                UpgradeProgress::Selected {
                    version: version.into(),
                    archive_bytes: event["archive_bytes"].as_u64()?,
                }
            }
            "download" if fields == 3 => UpgradeProgress::Download {
                received_bytes: event["received_bytes"].as_u64()?,
                total_bytes: if event["total_bytes"].is_null() && event.get("total_bytes").is_some()
                {
                    None
                } else {
                    Some(event["total_bytes"].as_u64()?)
                },
            },
            "settled" if fields == 2 => UpgradeProgress::Settled {
                warning: event["warning"].as_bool()?,
            },
            "downloaded" if fields == 1 => UpgradeProgress::Downloaded,
            "verifying" if fields == 1 => UpgradeProgress::Verifying,
            "verified" if fields == 1 => UpgradeProgress::Verified,
            "activating" if fields == 1 => UpgradeProgress::Activating,
            "activated" if fields == 1 => UpgradeProgress::Activated,
            "failed" if fields == 1 => UpgradeProgress::Failed,
            _ => return None,
        };
        Some((product, parsed))
    }

    #[derive(Default)]
    pub(crate) struct Sender {
        /// A final line (settled or failed) was sent.
        finished: bool,
        written: usize,
        disabled: bool,
        last_download: Option<Instant>,
        pending_download: Option<(u64, Option<u64>)>,
    }
    impl Sender {
        pub(crate) fn observe(&mut self, product: Product, event: ProgressEvent<'_>) {
            self.observe_to(
                product,
                event,
                &mut tmt_cli_style::stream::stderr(),
                Instant::now(),
            );
        }
        fn observe_to(
            &mut self,
            product: Product,
            event: ProgressEvent<'_>,
            output: &mut dyn Write,
            now: Instant,
        ) {
            if matches!(event, ProgressEvent::Selected { .. }) {
                self.pending_download = None;
                self.last_download = None;
            }
            if let ProgressEvent::Download {
                received_bytes,
                total_bytes,
            } = event
            {
                self.pending_download = Some((received_bytes, total_bytes));
                if total_bytes != Some(received_bytes)
                    && self.last_download.is_some_and(|last| {
                        now.saturating_duration_since(last) < Duration::from_millis(100)
                    })
                {
                    return;
                }
                self.last_download = Some(now);
                self.pending_download = None;
            } else {
                self.flush_download(product, output);
            }
            self.send_to(product, UpgradeProgress::from_observation(event), output);
        }
        fn flush_download(&mut self, product: Product, output: &mut dyn Write) {
            if let Some((received_bytes, total_bytes)) = self.pending_download.take() {
                self.send_to(
                    product,
                    UpgradeProgress::Download {
                        received_bytes,
                        total_bytes,
                    },
                    output,
                );
            }
        }
        pub(crate) fn send(&mut self, product: Product, event: UpgradeProgress) {
            let mut output = tmt_cli_style::stream::stderr();
            self.flush_download(product, &mut output);
            self.send_to(product, event, &mut output);
        }
        fn send_to(&mut self, product: Product, event: UpgradeProgress, output: &mut dyn Write) {
            self.finished |= matches!(
                event,
                UpgradeProgress::Settled { .. } | UpgradeProgress::Failed
            );
            if self.disabled {
                return;
            }
            let record =
                json!({"version":1,"product":product.as_str(),"event":event_document(event)});
            let Ok(mut bytes) = serde_json::to_vec(&record) else {
                self.disabled = true;
                return;
            };
            bytes.push(b'\n');
            if bytes.len() > LINE_LIMIT || self.written + bytes.len() > LIMIT {
                self.disabled = true;
                return;
            }
            self.written += bytes.len();
            if output
                .write_all(&bytes)
                .and_then(|_| output.flush())
                .is_err()
            {
                self.disabled = true;
            }
        }
    }

    /// One apply's progress lines for every product, written from the main thread or from
    /// any download worker. Each product keeps its own throttle; lines never interleave.
    pub(crate) struct Reporter {
        enabled: bool,
        senders: Mutex<std::collections::BTreeMap<&'static str, Sender>>,
        /// Tests read the lines here instead of standard error.
        #[cfg(test)]
        pub(crate) captured: Option<Mutex<Vec<u8>>>,
    }
    impl Reporter {
        pub(crate) fn new(enabled: bool) -> Self {
            Self {
                enabled,
                senders: Mutex::default(),
                #[cfg(test)]
                captured: None,
            }
        }
        pub(crate) fn observe(&self, product: Product, event: ProgressEvent<'_>) {
            self.write(product, |sender, output| {
                sender.observe_to(product, event, output, Instant::now())
            });
        }
        pub(crate) fn send(&self, product: Product, event: UpgradeProgress) {
            self.write(product, |sender, output| {
                sender.flush_download(product, output);
                sender.send_to(product, event, output);
            });
        }
        fn write(&self, product: Product, line: impl FnOnce(&mut Sender, &mut dyn Write)) {
            if !self.enabled {
                return;
            }
            let mut senders = lock(&self.senders);
            let sender = senders.entry(product.as_str()).or_default();
            #[cfg(test)]
            if let Some(captured) = &self.captured {
                return line(sender, &mut *lock(captured));
            }
            line(sender, &mut tmt_cli_style::stream::stderr());
        }
        /// Whether `product`'s block got its final line.
        pub(crate) fn finished(&self, product: Product) -> bool {
            lock(&self.senders)
                .get(product.as_str())
                .is_some_and(|sender| sender.finished)
        }
        /// Whether `product` has a block on the parent's screen.
        pub(crate) fn started(&self, product: Product) -> bool {
            lock(&self.senders).contains_key(product.as_str())
        }
    }

    #[derive(Default)]
    pub(crate) struct Decoder {
        pending: Vec<u8>,
        invalid: bool,
        received: usize,
    }
    impl Decoder {
        pub(crate) fn feed(
            &mut self,
            bytes: &[u8],
            observe: &mut dyn FnMut(Product, UpgradeProgress),
        ) {
            self.received = self.received.saturating_add(bytes.len());
            if self.received > LIMIT {
                self.invalid = true;
            }
            if self.invalid {
                return;
            }
            for &byte in bytes {
                self.pending.push(byte);
                if self.pending.len() > LINE_LIMIT {
                    self.invalid = true;
                    return;
                }
                if byte == b'\n' {
                    let Some((product, event)) = parse(&self.pending) else {
                        self.invalid = true;
                        return;
                    };
                    self.pending.clear();
                    observe(product, event);
                }
            }
        }
        pub(crate) fn complete(&self) -> bool {
            !self.invalid && self.pending.is_empty()
        }
    }

    #[cfg(test)]
    mod tests {
        use super::*;
        #[test]
        fn a_throttled_unknown_length_transfer_flushes_actual_final_bytes_before_downloaded() {
            let mut sender = Sender::default();
            let mut output = Vec::new();
            let now = Instant::now();
            sender.observe_to(
                Product::Ops,
                ProgressEvent::Selected {
                    version: "1.2.3",
                    archive_bytes: 4,
                },
                &mut output,
                now,
            );
            sender.observe_to(
                Product::Ops,
                ProgressEvent::Download {
                    received_bytes: 2,
                    total_bytes: None,
                },
                &mut output,
                now,
            );
            sender.last_download = Some(now);
            sender.observe_to(
                Product::Ops,
                ProgressEvent::Download {
                    received_bytes: 4,
                    total_bytes: None,
                },
                &mut output,
                now,
            );
            assert_eq!(sender.pending_download, Some((4, None)));
            sender.observe_to(Product::Ops, ProgressEvent::Downloaded, &mut output, now);
            let mut decoder = Decoder::default();
            let mut observed = Vec::new();
            decoder.feed(&output, &mut |_, event| {
                observed.push(match event {
                    UpgradeProgress::Selected { .. } => ("selected", 0),
                    UpgradeProgress::Download { received_bytes, .. } => ("bytes", received_bytes),
                    UpgradeProgress::Downloaded => ("downloaded", 0),
                    _ => panic!("unexpected progress"),
                });
            });
            assert!(decoder.complete());
            assert_eq!(
                observed,
                [
                    ("selected", 0),
                    ("bytes", 2),
                    ("bytes", 4),
                    ("downloaded", 0)
                ]
            );
        }
        #[test]
        fn many_valid_records_cannot_exceed_the_stream_bound() {
            let bytes = b"{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"verified\"}}\n";
            let mut decoder = Decoder::default();
            for _ in 0..LIMIT / bytes.len() {
                decoder.feed(bytes, &mut |_, _| {});
            }
            assert!(decoder.complete());
            decoder.feed(bytes, &mut |_, _| panic!("over-bound record"));
            assert!(!decoder.complete());
        }
        #[test]
        fn records_arrive_across_arbitrary_chunks_and_bad_records_stay_invalid() {
            let bytes = b"{\"version\":1,\"product\":\"ops\",\"event\":{\"kind\":\"download\",\"received_bytes\":2,\"total_bytes\":4}}\n";
            for width in [1, 3, bytes.len()] {
                let mut decoder = Decoder::default();
                let mut seen = 0;
                for chunk in bytes.chunks(width) {
                    decoder.feed(chunk, &mut |p, e| {
                        assert_eq!(p, Product::Ops);
                        assert!(matches!(
                            e,
                            UpgradeProgress::Download {
                                received_bytes: 2,
                                total_bytes: Some(4)
                            }
                        ));
                        seen += 1;
                    });
                }
                assert_eq!(seen, 1);
                assert!(decoder.complete());
            }
            for bytes in [
                b"bad\n".as_slice(),
                b"{}\n",
                b"{\"version\":2}\n",
                b"partial",
                &vec![b'x'; LINE_LIMIT + 1],
            ] {
                let mut decoder = Decoder::default();
                decoder.feed(bytes, &mut |_, _| panic!("invalid record"));
                assert!(!decoder.complete());
            }
        }
    }
}

#[cfg(test)]
mod screen_tests;

#[cfg(test)]
mod presentation_tests {
    use super::*;

    fn quiet() -> Interaction {
        Interaction {
            json: true,
            stdin: false,
            stdout: false,
            stderr: false,
            dumb: true,
        }
    }

    fn plain(view: &Mutex<View>) -> String {
        let mut bytes = Vec::new();
        lock(view)
            .live
            .capture(0, &mut bytes, tmt_cli_style::Terminal::PLAIN)
            .unwrap();
        String::from_utf8(bytes).unwrap()
    }

    #[test]
    fn the_running_mark_turns_on_the_clock_without_new_events_and_stops_when_settled() {
        let progress = InstallProgress::new("Upgrading", Product::Cli, quiet());
        let view = Arc::clone(&progress.shared.view);
        let start = Instant::now();
        lock(&view).since = start;
        lock(&view).live.block(0).update(StepProgress {
            step: Step::Verify,
            state: State::Running,
            transfer: None,
            detail: "checking release record and archive",
        });
        let at = |ms: u64| start + Duration::from_millis(ms);
        let mut marks = Vec::new();
        for (ms, moved) in [(0, true), (40, false), (80, true), (160, true), (900, true)] {
            assert_eq!(lock(&view).tick(at(ms)), moved, "{ms} ms");
            let text = plain(&view);
            let row = text.lines().find(|l| l.contains("Verify")).unwrap();
            marks.push(row.trim_start().chars().next().unwrap());
        }
        // One frame per tick from the clock alone; 900 ms is frame 11, which wraps to 1.
        assert_eq!(marks, ['⠋', '⠋', '⠙', '⠹', '⠙']);
        lock(&view).live.block(0).update(StepProgress {
            step: Step::Verify,
            state: State::Done,
            transfer: None,
            detail: "checked",
        });
        assert!(
            !lock(&view).tick(at(2_000)),
            "nothing turns once no step runs"
        );
    }

    #[test]
    fn only_a_live_colored_terminal_animates_and_still_output_keeps_its_mark() {
        for interaction in [
            quiet(),
            Interaction {
                json: false,
                ..quiet()
            },
            Interaction {
                json: false,
                stdout: true,
                dumb: true,
                ..quiet()
            },
        ] {
            let mut progress = InstallProgress::new("Upgrading", Product::Cli, interaction);
            assert!(!progress.shared.animate);
            // Keep this check's frames off the test's own stdout.
            lock(&progress.shared.view).enabled = false;
            progress.observe(ProgressEvent::Verifying);
            assert!(progress.shared.ticker.borrow().is_none());
            assert!(plain(&progress.shared.view).contains("⠹ Verify"));
        }
    }

    #[test]
    fn the_ticker_lives_only_while_a_step_runs_and_leaves_nothing_behind() {
        // Settled and failed join the ticker and release its share of the view.
        for settle in [true, false] {
            let mut progress = InstallProgress::new("Upgrading", Product::Ops, quiet());
            Rc::get_mut(&mut progress.shared).unwrap().animate = true;
            progress.observe(ProgressEvent::Verifying);
            assert!(progress.shared.ticker.borrow().is_some());
            assert_eq!(Arc::strong_count(&progress.shared.view), 2);
            if settle {
                progress.settled(false);
            } else {
                progress.failed();
            }
            assert!(progress.shared.ticker.borrow().is_none());
            assert_eq!(Arc::strong_count(&progress.shared.view), 1);
        }
        // Dropping a view mid-step joins its ticker too.
        let mut progress = InstallProgress::new("Upgrading", Product::Ops, quiet());
        Rc::get_mut(&mut progress.shared).unwrap().animate = true;
        progress.observe(ProgressEvent::Activating);
        let view = Arc::clone(&progress.shared.view);
        assert_eq!(Arc::strong_count(&view), 3);
        drop(progress);
        assert_eq!(Arc::strong_count(&view), 1);
        // A ticker that never ticked stops at once; its wait is never a sleep.
        let ticker = Ticker::start(Arc::clone(&view), Duration::from_secs(3_600)).unwrap();
        ticker.stop();
        assert_eq!(Arc::strong_count(&view), 1);
    }
    #[test]
    fn observed_install_and_upgrade_share_bounded_plain_frames() {
        for action in ["Installing", "Upgrading"] {
            let mut view = InstallProgress::new(
                action,
                Product::Cli,
                Interaction {
                    json: true,
                    stdin: false,
                    stdout: false,
                    stderr: false,
                    dumb: true,
                },
            );
            // JSON suppresses writes while retaining the exact presentation model for this check.
            for event in [
                ProgressEvent::Selected {
                    version: "1.2.3",
                    archive_bytes: 4,
                },
                ProgressEvent::Download {
                    received_bytes: 4,
                    total_bytes: None,
                },
                ProgressEvent::Downloaded,
                ProgressEvent::Verifying,
                ProgressEvent::Verified,
                ProgressEvent::Activating,
                ProgressEvent::Activated,
            ] {
                view.observe(event);
            }
            view.settled(false);
            for width in [20, 40, 80] {
                let mut bytes = Vec::new();
                lock(&view.shared.view)
                    .live
                    .block(0)
                    .write(
                        &mut bytes,
                        tmt_cli_style::Terminal {
                            width: Some(width),
                            ..tmt_cli_style::Terminal::PLAIN
                        },
                    )
                    .unwrap();
                let text = String::from_utf8(bytes).unwrap();
                assert!(!text.contains('\x1b'));
                assert_eq!(text.lines().count(), 4);
                assert!(
                    text.lines()
                        .all(|l| l.chars().count() <= usize::from(width)),
                    "{text}"
                );
                if width == 80 {
                    assert!(text.contains("4 B of 4 B"), "{text}");
                    assert!(text.contains("bundled skills ready"));
                    eprintln!("{action} plain frame:\n{text}");
                }
            }
        }
    }

    const PTY_ROWS: u16 = 30;
    const PTY_COLS: u16 = 80;

    fn pty_child_output(mode: &str, env: &[(&str, &str)], pty_rows: Option<u16>) -> Vec<u8> {
        use std::io::Read;
        use std::process::{Command, Stdio};
        let exe = std::env::current_exe().unwrap();
        let mut command = Command::new(exe);
        command
            .args([
                "--exact",
                "native_progress::presentation_tests::cursor_pty_child_fixture",
                "--nocapture",
                "-q",
            ])
            .env("TMT_TEST_CURSOR_MODE", mode)
            .env_remove("NO_COLOR")
            .env_remove("CLICOLOR")
            .env_remove("CLICOLOR_FORCE")
            // The fixture's only terminal is this private PTY; no tmux is involved.
            .env_remove("TMUX")
            .env_remove("TMUX_PANE")
            .env("TERM", "xterm-256color")
            .stdin(Stdio::null())
            .stderr(Stdio::null());
        for (k, v) in env {
            command.env(k, v);
        }
        let Some(rows) = pty_rows else {
            let output = command.stdout(Stdio::piped()).output().unwrap();
            assert!(output.status.success());
            return output.stdout;
        };
        let size = nix::pty::Winsize {
            ws_row: rows,
            ws_col: PTY_COLS,
            ws_xpixel: 0,
            ws_ypixel: 0,
        };
        let pty = nix::pty::openpty(Some(&size), None).unwrap();
        let slave_stdout = Stdio::from(pty.slave);
        let mut child = command.stdout(slave_stdout).spawn().unwrap();
        // Drop slave in parent so master sees EOF once child exits.
        drop(command);
        let mut master = std::fs::File::from(pty.master);
        let mut bytes = Vec::new();
        let _ = master.read_to_end(&mut bytes);
        let status = child.wait().unwrap();
        assert!(status.success(), "child status={status:?}");
        bytes
    }

    fn resize_fixture_pty(rows: u16) {
        use std::{
            io::{IsTerminal, stdout},
            os::fd::AsFd,
            process::{Command, Stdio},
        };
        let terminal = stdout();
        assert!(terminal.is_terminal());
        let slave = terminal.as_fd().try_clone_to_owned().unwrap();
        let status = Command::new("stty")
            .args(["rows", &rows.to_string()])
            .stdin(Stdio::from(slave))
            .status()
            .unwrap();
        assert!(status.success());
        assert_eq!(crossterm::terminal::size().unwrap(), (PTY_COLS, rows));
    }

    fn short_progress_fixture(shrink: bool) {
        // Size probing must fall back to the private stdout PTY even when the
        // parent test runner has a different controlling terminal.
        nix::unistd::setsid().unwrap();
        let screen = Screen::new(Interaction::detect(false));
        let mut view = lock(&screen.0.view);
        assert!(
            !view.animate,
            "fixture draws only in response to its own steps"
        );
        let ops = view.live.add("Upgrading ops");
        let digest = view.live.add("Upgrading digest");
        for block in [ops, digest] {
            view.live.block(block).update(StepProgress {
                step: Step::Download,
                state: State::Running,
                transfer: None,
                detail: "downloading",
            });
        }
        view.draw();
        if shrink {
            resize_fixture_pty(6);
            view.draw();
        }
        view.live.block(ops).update(StepProgress {
            step: Step::Verify,
            state: State::Running,
            transfer: None,
            detail: "checking archive",
        });
        view.draw();
        view.draw();
        if shrink {
            resize_fixture_pty(12);
            view.draw();
        }
    }

    #[test]
    fn cursor_pty_child_fixture() {
        let Ok(mode) = std::env::var("TMT_TEST_CURSOR_MODE") else {
            return;
        };
        let json = mode == "json";
        let mut progress =
            InstallProgress::new("Upgrading", Product::Ops, Interaction::detect(json));
        match mode.as_str() {
            "short" | "shrink" => short_progress_fixture(mode == "shrink"),
            "success" | "no_color" | "json" | "pipe" => {
                progress.observe(ProgressEvent::Verifying);
                progress.settled(false);
            }
            "failure" => {
                progress.observe(ProgressEvent::Verifying);
                progress.failed();
            }
            "panic" => {
                let _ = std::panic::catch_unwind(std::panic::AssertUnwindSafe(move || {
                    progress.observe(ProgressEvent::Verifying);
                    panic!("simulated panic");
                }));
            }
            "interrupt" => {
                let interrupt = tmt_adapters::interrupt::Interrupt::install().unwrap();
                progress.observe(ProgressEvent::Verifying);
                nix::sys::signal::raise(nix::sys::signal::Signal::SIGINT).unwrap();
                if interrupt.is_interrupted() {
                    progress.failed();
                }
            }
            "note" => {
                drop(progress);
                let screen = Screen::new(Interaction::detect(false));
                let mut ops = screen.product("Upgrading", Product::Ops);
                let mut digest = screen.product("Upgrading", Product::Digest);
                ops.observe(ProgressEvent::Verifying);
                digest.observe(ProgressEvent::Verifying);
                std::thread::sleep(Duration::from_millis(250));
                screen.note("warning: printed while both blocks run");
                std::thread::sleep(Duration::from_millis(250));
                ops.settled(false);
                digest.settled(true);
            }
            "close" => {
                drop(progress);
                let screen = Screen::new(Interaction::detect(false));
                let mut ops = screen.product("Upgrading", Product::Ops);
                ops.observe(ProgressEvent::Verifying);
                std::thread::sleep(Duration::from_millis(250));
                // The run ends with the block still running: closing the screen
                // stops every redraw before anything else prints.
                drop(ops);
                drop(screen);
                println!("printed after the screen closed");
                std::thread::sleep(Duration::from_millis(250));
            }
            other => panic!("unknown mode {other}"),
        }
    }

    #[test]
    fn cursor_is_hidden_and_restored_on_tty_and_omitted_on_non_tty_no_color_and_json() {
        let mut hide = Vec::new();
        tmt_cli_style::progress::hide_cursor(&mut hide).unwrap();
        let mut show = Vec::new();
        tmt_cli_style::progress::show_cursor(&mut show).unwrap();
        let contains =
            |haystack: &[u8], needle: &[u8]| haystack.windows(needle.len()).any(|w| w == needle);
        for mode in ["success", "failure", "panic", "interrupt", "note", "close"] {
            let bytes = pty_child_output(mode, &[], Some(PTY_ROWS));
            assert!(
                contains(&bytes, &hide),
                "mode={mode} should hide cursor on PTY"
            );
            assert!(
                contains(&bytes, &show),
                "mode={mode} should restore cursor on PTY"
            );
            let last_hide = bytes
                .windows(hide.len())
                .rposition(|w| w == hide.as_slice())
                .unwrap();
            let last_show = bytes
                .windows(show.len())
                .rposition(|w| w == show.as_slice())
                .unwrap();
            assert!(
                last_show > last_hide,
                "mode={mode} must restore cursor after hiding"
            );
            // Autowrap is off only inside a frame and always comes back.
            let last_off = bytes.windows(5).rposition(|w| w == b"\x1b[?7l").unwrap();
            let last_on = bytes.windows(5).rposition(|w| w == b"\x1b[?7h").unwrap();
            assert!(last_on > last_off, "mode={mode} must restore autowrap");
            assert_eq!(
                bytes.windows(5).filter(|w| *w == b"\x1b[?7l").count(),
                bytes.windows(5).filter(|w| *w == b"\x1b[?7h").count(),
                "mode={mode} pairs every autowrap change"
            );
        }
        for (mode, env, rows) in [
            ("no_color", &[("NO_COLOR", "1")][..], Some(PTY_ROWS)),
            ("json", &[][..], Some(PTY_ROWS)),
            ("pipe", &[][..], None),
        ] {
            let bytes = pty_child_output(mode, env, rows);
            assert!(
                !contains(&bytes, &hide) && !contains(&bytes, &show),
                "mode={mode} must not emit cursor sequences"
            );
            // NO_COLOR still replaces its rows in place; it only never animates.
            if mode != "no_color" {
                assert!(
                    !contains(&bytes, b"\x1b[?7l") && !contains(&bytes, b"\x1b[?2026h"),
                    "mode={mode} must not emit frame sequences"
                );
            }
        }
    }

    fn screen_rows(bytes: &[u8], rows: u16) -> Vec<String> {
        use std::num::NonZeroU16;
        let mut parser = vt100::Parser::new(
            NonZeroU16::new(rows).unwrap(),
            NonZeroU16::new(PTY_COLS).unwrap(),
            0,
        );
        parser.process(bytes);
        assert!(!parser.screen().hide_cursor(), "the caret is shown again");
        parser
            .screen()
            .contents()
            .lines()
            .map(|row| row.trim_end().to_owned())
            .collect()
    }

    fn row_of(rows: &[String], text: &str) -> usize {
        let at = rows
            .iter()
            .enumerate()
            .filter(|(_, row)| row.trim() == text)
            .map(|(index, _)| index)
            .collect::<Vec<_>>();
        assert_eq!(at.len(), 1, "{text} shows once:\n{}", rows.join("\n"));
        at[0]
    }

    #[test]
    fn short_pty_compacts_progress_and_shrink_appends_only_new_steps() {
        const FRAME_END: &[u8] = b"\x1b[?2026l";
        let no_color = [("NO_COLOR", "1")];
        let short = pty_child_output("short", &no_color, Some(6));
        let end = short
            .windows(FRAME_END.len())
            .rposition(|bytes| bytes == FRAME_END)
            .unwrap()
            + FRAME_END.len();
        let rows = screen_rows(&short[..end], 6);
        let progress: Vec<_> = rows
            .iter()
            .filter(|row| row.contains("Upgrading"))
            .collect();
        assert_eq!(progress.len(), 2, "{rows:?}");
        assert!(progress[0].contains("Upgrading ops  Verify checking archive"));
        assert!(progress[1].contains("Upgrading digest  Download downloading"));

        let shrunk = pty_child_output("shrink", &no_color, Some(12));
        let end = shrunk
            .windows(FRAME_END.len())
            .position(|bytes| bytes == FRAME_END)
            .unwrap()
            + FRAME_END.len();
        let first = &shrunk[..end];
        assert_eq!(
            first
                .windows(4)
                .filter(|bytes| *bytes == b"\x1b[2K")
                .count(),
            8,
            "the resize follows two full blocks"
        );
        let fallback = std::str::from_utf8(&shrunk[end..]).unwrap();
        assert!(
            !fallback.contains("\x1b["),
            "fallback moved the cursor: {fallback:?}"
        );
        let progress: Vec<_> = fallback
            .lines()
            .filter(|line| line.contains("Upgrading"))
            .collect();
        assert_eq!(
            progress,
            ["  ⠹ Upgrading ops  Verify checking archive"],
            "only the new step prints, even after growing: {fallback:?}"
        );
    }

    #[test]
    fn output_during_progress_prints_above_every_running_block_through_the_screen() {
        let bytes = pty_child_output("note", &[], Some(PTY_ROWS));
        let rows = screen_rows(&bytes, PTY_ROWS);
        let note = row_of(&rows, "warning: printed while both blocks run");
        let ops = row_of(&rows, "Upgrading ops");
        let digest = row_of(&rows, "Upgrading digest");
        assert_eq!((ops, digest), (note + 1, note + 5), "{}", rows.join("\n"));
        assert!(rows[ops + 3].contains("release and bundled skills ready"));
        assert!(rows[digest + 3].contains("installed; skills need attention"));
    }

    #[test]
    fn a_closed_screen_never_redraws_over_later_output() {
        let bytes = pty_child_output("close", &[], Some(PTY_ROWS));
        let rows = screen_rows(&bytes, PTY_ROWS);
        let ops = row_of(&rows, "Upgrading ops");
        assert_eq!(
            row_of(&rows, "printed after the screen closed"),
            ops + 4,
            "{}",
            rows.join("\n")
        );
        let text = b"printed after the screen closed";
        let after = bytes.windows(text.len()).position(|w| w == text).unwrap();
        assert!(
            !bytes[after..].windows(2).any(|w| w == b"\x1b["),
            "nothing draws after the screen closed"
        );
    }
}
