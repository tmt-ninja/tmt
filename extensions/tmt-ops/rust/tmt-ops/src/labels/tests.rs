//! Reader and action seam against the supplier's frozen vectors and a fake extension.
use super::*;
use crate::test_support::{Scratch, write_ready_executable};
use serde_json::json;
use std::{fs, path::Path};

const VECTORS: &str = concat!(
    env!("CARGO_MANIFEST_DIR"),
    "/../../../tmt-digest/contracts/vectors/status-v1.json"
);
const NAMESPACE: &str = "digest";

/// The supplier's frozen vectors, read from the one file every Ops test shares.
pub(crate) fn vectors() -> Value {
    serde_json::from_slice(&fs::read(VECTORS).expect("the supplier's vectors")).unwrap()
}

/// The first frozen status response, the base every savings scenario starts from.
pub(crate) fn status_document() -> Value {
    vectors()["status"][0]["response"].clone()
}

/// One member's complete, gap-free `context-input-avoided-v1` estimate.
pub(crate) fn savings(window: &str, from_ms: u64, through_ms: u64, tokens: u64) -> Value {
    json!({"method":"context-input-avoided-v1", "window":window,
        "fromMs":from_ms, "throughMs":through_ms, "estimatedInputTokensAvoided":tokens,
        "complete":true, "gap":null})
}

/// [`status_document`] with `savings` on its members in order, one `(fromMs, throughMs, tokens)`
/// each; members beyond `values` keep none.
pub(crate) fn with_savings(window: &str, values: &[(u64, u64, u64)]) -> Value {
    let mut document = status_document();
    for (row, (from, through, tokens)) in document["members"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .zip(values)
    {
        row["savings"] = savings(window, *from, *through, *tokens);
    }
    document
}

/// A stand-in for `tmt` that answers `digest status --json` from `status.json`
/// after running `before`, and logs every invocation to `calls`.
fn fake_core(scratch: &Path, before: &str) -> Core {
    let script = scratch.join("tmt");
    write_ready_executable(
        &script,
        &format!(
            "#!/bin/sh\necho \"$$ $*\" >> '{dir}/calls'\n{before}\n\
             [ \"$1 $2 $3\" = 'digest status --json' ] || exit 2\n\
             cat '{dir}/status.json'\n",
            dir = scratch.display()
        ),
    );
    Core::at(script)
}

fn write_status(scratch: &Path, document: &Value) {
    fs::write(scratch.join("status.json"), document.to_string()).unwrap();
}

fn recorded_calls(scratch: &Path) -> Vec<String> {
    fs::read_to_string(scratch.join("calls"))
        .map(|calls| calls.lines().map(str::to_owned).collect())
        .unwrap_or_default()
}

fn eventually(what: &str, mut condition: impl FnMut() -> bool) {
    let until = Instant::now() + Duration::from_secs(20);
    while !condition() {
        assert!(Instant::now() < until, "timed out waiting for {what}");
        std::thread::sleep(Duration::from_millis(10));
    }
}

fn quick() -> Timing {
    Timing {
        every: Duration::from_millis(20),
        deadline: Duration::from_secs(5),
        keep: Duration::from_millis(200),
        slowest: Duration::from_millis(80),
    }
}

fn reader(core: &Core, timing: Timing) -> (Reader, mpsc::Receiver<Supplied>) {
    let (sender, received) = mpsc::channel();
    let reader = Reader::spawn(
        core,
        vec![NAMESPACE.into()],
        timing,
        crate::config::DigestWindow::Day,
        move |supplied| sender.send(supplied).is_ok(),
    )
    .expect("a configured source");
    (reader, received)
}

fn next(received: &mpsc::Receiver<Supplied>) -> Supplied {
    received
        .recv_timeout(Duration::from_secs(20))
        .expect("a delivery")
}

#[test]
fn every_status_snapshot_reads_into_rows_exactly_as_supplied() {
    let vectors = vectors();
    let snapshots = vectors["status"].as_array().unwrap();
    assert_eq!(snapshots.len(), 3);
    for snapshot in snapshots {
        let response = &snapshot["response"];
        let rows =
            parse(NAMESPACE, response).unwrap_or_else(|| panic!("{} reads", snapshot["name"]));
        let members = response["members"].as_array().unwrap();
        assert_eq!(rows.len(), members.len(), "{}", snapshot["name"]);
        for member in members {
            let shown = &rows[member["identityId"].as_str().unwrap()];
            let supplied = member["labels"].as_array().unwrap();
            assert_eq!(shown.len(), supplied.len());
            for (label, supplied) in shown.iter().zip(supplied) {
                assert_eq!(label.text, supplied["text"].as_str().unwrap());
                assert_eq!(label.role.name(), supplied["colorClass"].as_str().unwrap());
            }
        }
    }
}

#[test]
fn malformed_documents_are_unavailable_and_malformed_rows_are_left_out() {
    let good =
        json!({"identityId":"a","labels":[{"text":"Auto","colorClass":"text","action":null}]});
    let document = |version: Value, members: Value| json!({"version":version,"members":members});
    assert!(parse(NAMESPACE, &document(json!(1), json!([good]))).is_some());
    for unavailable in [
        document(json!(2), json!([good])),
        document(json!("1"), json!([good])),
        json!({"members":[good]}),
        json!({"version":1}),
        document(json!(1), json!({"a":1})),
        json!([]),
    ] {
        assert!(parse(NAMESPACE, &unavailable).is_none(), "{unavailable}");
    }
    let label = |text: Value, class: &str, action: Value| json!({"identityId":"bad","labels":[{"text":text,"colorClass":class,"action":action}]});
    let rows = parse(
        NAMESPACE,
        &document(
            json!(1),
            json!([
                good,
                label(json!("Auto"), "red", Value::Null),
                label(json!("Auto"), "accent", Value::Null),
                label(json!(""), "text", Value::Null),
                label(json!("Aut\u{1b}[31mo"), "text", Value::Null),
                label(json!("x".repeat(49)), "text", Value::Null),
                label(json!(7), "text", Value::Null),
                json!({"identityId":"four","labels":[
                {"text":"a","colorClass":"text","action":null},
                {"text":"b","colorClass":"text","action":null},
                {"text":"c","colorClass":"text","action":null},
                {"text":"d","colorClass":"text","action":null}]}),
                json!({"labels":[]}),
                json!({"identityId":"nolabels"}),
            ]),
        ),
    )
    .unwrap();
    assert_eq!(rows.keys().collect::<Vec<_>>(), ["a"]);
}

#[test]
fn unknown_additive_fields_are_ignored() {
    let mut document = vectors()["status"][1]["response"].clone();
    document["future"] = json!({"x": 1});
    document["members"][0]["future"] = json!(true);
    document["members"][0]["labels"][0]["future"] = json!("later");
    assert_eq!(
        parse(NAMESPACE, &document).unwrap(),
        parse(NAMESPACE, &vectors()["status"][1]["response"]).unwrap()
    );
}

#[test]
fn a_ready_source_is_delivered_once_and_never_read_twice_at_the_same_time() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &status_document());
    let core = fake_core(
        &scratch,
        &format!(
            "echo start >> '{0}/trace'; sleep 0.05; echo end >> '{0}/trace'",
            scratch.display()
        ),
    );
    let (reader, received) = reader(&core, quick());
    let supplied = next(&received);
    let mixed = parse(NAMESPACE, &status_document()).unwrap();
    let id = mixed.keys().next().unwrap();
    assert_eq!(
        supplied
            .of(id)
            .map(|(source, _)| source)
            .collect::<Vec<_>>(),
        vec![NAMESPACE; mixed[id].len()]
    );
    eventually("repeated reads", || recorded_calls(&scratch).len() >= 3);
    // The answer did not change, so nothing more is delivered.
    assert!(received.try_recv().is_err());
    drop(reader);
    let trace = fs::read_to_string(scratch.join("trace")).unwrap();
    let lines: Vec<_> = trace.lines().collect();
    assert!(
        lines
            .chunks(2)
            .all(|pair| pair[0] == "start" && pair.get(1).is_none_or(|end| *end == "end")),
        "reads overlapped: {lines:?}"
    );
}

#[test]
fn a_changed_answer_is_delivered_again() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &vectors()["status"][1]["response"]);
    let core = fake_core(&scratch, "");
    let (_reader, received) = reader(&core, quick());
    let first = next(&received);
    write_status(&scratch, &vectors()["status"][2]["response"]);
    let second = next(&received);
    assert_ne!(first, second);
    assert!(second.sources[0].1.rows.is_empty());
    assert!(second.digest().unwrap().0.members.is_empty());
}

#[test]
fn one_read_supplies_labels_and_typed_status_and_numeric_changes_are_delivered() {
    let scratch = Scratch::new("labels");
    let mut document = status_document();
    write_status(&scratch, &document);
    let timing = Timing {
        every: Duration::from_secs(3600),
        ..quick()
    };
    let (reader, received) = reader(&fake_core(&scratch, ""), timing);
    let first = next(&received);
    assert_eq!(recorded_calls(&scratch).len(), 1);
    let (status, stale) = first.digest().unwrap();
    assert!(!stale);
    let id = document["members"][0]["identityId"].as_str().unwrap();
    assert_eq!(status.members[id].held_count, Some(0));
    assert_eq!(first.of(id).next().unwrap().1.text, "Auto");
    // A new source observation matters even when the labels are identical.
    document["observedAtMs"] = json!(status.observed_at_ms + 1);
    write_status(&scratch, &document);
    reader.refresher().now();
    let second = next(&received);
    assert_eq!(recorded_calls(&scratch).len(), 2);
    assert_eq!(
        second.digest().unwrap().0.observed_at_ms,
        status.observed_at_ms + 1
    );
    assert_eq!(first.sources[0].1.rows, second.sources[0].1.rows);
    assert!(
        recorded_calls(&scratch)
            .iter()
            .all(|call| call.ends_with("digest status --json"))
    );
}

#[test]
fn invalid_typed_status_does_not_invent_fields_or_discard_valid_generic_labels() {
    let mut document = status_document();
    document["members"][0]["heldCount"] = json!("unknown");
    let snapshot = Snapshot::parse(NAMESPACE, &document).unwrap();
    assert!(snapshot.digest.is_none());
    assert!(!snapshot.rows.is_empty());
}

#[test]
fn a_slow_source_is_cut_at_the_deadline_and_delivers_no_labels() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &status_document());
    let core = fake_core(&scratch, "sleep 30");
    let timing = Timing {
        deadline: Duration::from_millis(100),
        ..quick()
    };
    let (reader, received) = reader(&core, timing);
    eventually("a retry after the deadline", || {
        recorded_calls(&scratch).len() >= 2
    });
    let status = next(&received);
    assert_eq!(status.digest_source, DigestLabelRead::Checked);
    assert!(status.sources.is_empty(), "a cut read showed labels");
    assert!(
        received.try_recv().is_err(),
        "a repeated timeout changed nothing"
    );
    let pids: Vec<i32> = recorded_calls(&scratch)
        .iter()
        .filter_map(|call| call.split(' ').next()?.parse().ok())
        .collect();
    drop(reader);
    for pid in pids {
        eventually("the cut read's process to be gone", || {
            nix::sys::signal::kill(nix::unistd::Pid::from_raw(pid), None).is_err()
        });
    }
}

#[test]
fn a_failed_digest_read_is_unavailable_and_an_uninstalled_source_is_absent() {
    let scratch = Scratch::new("labels");
    // Exits non-zero with no document, then with a structured error.
    let failing = fake_core(&scratch, "exit 1");
    let (reader_one, received) = reader(&failing, quick());
    eventually("retries", || recorded_calls(&scratch).len() >= 2);
    let status = next(&received);
    assert_eq!(status.digest_source, DigestLabelRead::Checked);
    assert!(status.sources.is_empty());
    assert!(received.try_recv().is_err());
    drop(reader_one);
    write_status(
        &scratch,
        &json!({"error":{"code":"SQUAD_CORE_UNAVAILABLE","message":"no"}}),
    );
    let erroring = fake_core(&scratch, "cat \"$(dirname \"$0\")/status.json\"; exit 1");
    let (reader_two, received) = reader(&erroring, quick());
    assert_eq!(next(&received), status);
    drop(reader_two);
    write_status(
        &scratch,
        &json!({"error":{"code":"EXTENSION_NOT_INSTALLED","message":"Digest missing"}}),
    );
    let (reader_uninstalled, received) = reader(&erroring, quick());
    assert_eq!(next(&received), Supplied::default());
    drop(reader_uninstalled);
    let missing = Core::at(scratch.join("absent"));
    let (reader_three, received) = reader(&missing, quick());
    assert_eq!(next(&received), status);
    drop(reader_three);
}

#[test]
fn failures_back_off_and_the_last_good_answer_stands_in_only_briefly() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &vectors()["status"][1]["response"]);
    let core = fake_core(
        &scratch,
        &format!("[ -e '{0}/down' ] && exit 1", scratch.display()),
    );
    // Keep is a margin over one failed read under load, not a measured timing: a slow failed
    // read must not skip the stale step.
    let timing = Timing {
        keep: Duration::from_secs(2),
        ..quick()
    };
    let (_reader, received) = reader(&core, timing);
    let good = next(&received);
    assert!(
        good.of(parse(NAMESPACE, &vectors()["status"][1]["response"])
            .unwrap()
            .keys()
            .next()
            .unwrap())
            .next()
            .is_some()
    );
    fs::write(scratch.join("down"), "").unwrap();
    let stale = next(&received);
    assert!(stale.digest().unwrap().1);
    assert_eq!(stale.digest().unwrap().0, good.digest().unwrap().0);
    let gone = next(&received);
    assert_eq!(
        gone,
        Supplied {
            digest_source: DigestLabelRead::Checked,
            ..Supplied::default()
        },
        "stale labels outlived their keep"
    );
}

#[test]
fn no_configured_source_starts_no_reader() {
    let scratch = Scratch::new("labels");
    assert!(
        Reader::spawn(
            &fake_core(&scratch, ""),
            Vec::new(),
            quick(),
            crate::config::DigestWindow::Day,
            |_| true
        )
        .is_none()
    );
    assert!(recorded_calls(&scratch).is_empty());
}

#[test]
fn a_refresh_reads_again_at_once_instead_of_waiting_for_the_cadence() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &vectors()["status"][1]["response"]);
    let timing = Timing {
        every: Duration::from_secs(3600),
        ..quick()
    };
    let (reader, received) = reader(&fake_core(&scratch, ""), timing);
    let refresh = reader.refresher();
    let first = next(&received);
    write_status(&scratch, &vectors()["status"][2]["response"]);
    assert!(
        received.recv_timeout(Duration::from_millis(200)).is_err(),
        "the cadence is an hour"
    );
    refresh.now();
    refresh.now();
    let second = next(&received);
    assert_ne!(first, second);
    // Two requests while idle are one read each time they are served, never a storm.
    std::thread::sleep(Duration::from_millis(200));
    assert!(
        recorded_calls(&scratch).len() <= 3,
        "{:?}",
        recorded_calls(&scratch)
    );
    drop(reader);
    // A handle outlives the reader harmlessly.
    refresh.now();
}

#[test]
fn dropping_the_reader_stops_the_thread() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &vectors()["status"][1]["response"]);
    let (reader, received) = reader(&fake_core(&scratch, ""), quick());
    next(&received);
    drop(reader);
    let calls = recorded_calls(&scratch).len();
    std::thread::sleep(Duration::from_millis(100));
    assert_eq!(recorded_calls(&scratch).len(), calls);
}

#[test]
fn only_the_mode_chip_carries_an_action_in_the_mixed_snapshot() {
    let rows = parse(NAMESPACE, &status_document()).unwrap();
    for labels in rows.values() {
        assert!(labels[0].action.is_some(), "{labels:?}");
        assert!(labels[1..].iter().all(|label| label.action.is_none()));
    }
    let action = rows.values().next().unwrap()[0].action.as_ref().unwrap();
    assert!(
        action
            .options
            .iter()
            .any(|offer| offer.value == action.current)
    );
}

#[test]
fn an_action_ops_will_not_offer_leaves_its_label_display_only() {
    let label = |action: Value| {
        json!({"version":1,"members":[{"identityId":"a","labels":[
            {"text":"Auto","colorClass":"text","action":action}]}]})
    };
    for action in [
        Value::Null,
        json!({"kind":"shell","argv":"rm -rf /"}),
        json!({"kind":"run","argv":["digest","status","--json"]}),
        json!({"kind":"choose","argv":["ops","{value}"],
            "options":[{"label":"Auto","value":"auto"}],"current":"auto"}),
        json!("x"),
    ] {
        let rows = parse(NAMESPACE, &label(action.clone())).unwrap();
        assert_eq!(rows["a"].len(), 1, "{action}");
        assert_eq!(rows["a"][0].action, None, "{action}");
    }
}

#[test]
fn a_savings_window_change_reuses_the_one_reader_and_its_source_argv() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &status_document());
    let timing = Timing {
        every: Duration::from_secs(3600),
        ..quick()
    };
    let week = with_savings("7d", &[(100, 1000, 42)]);
    fs::write(scratch.join("week.json"), week.to_string()).unwrap();
    let before = format!(
        "if [ \"$*\" = 'digest status --window 7d --json' ]; then cat '{}'; exit 0; fi",
        scratch.join("week.json").display()
    );
    let (reader, received) = reader(&fake_core(&scratch, &before), timing);
    let first = next(&received);
    assert_eq!(recorded_calls(&scratch).len(), 1);
    reader.refresher().scope(ReadDemand {
        window: DigestWindow::Week,
        digest_visible: false,
    });
    eventually("one read after the selected window changes", || {
        recorded_calls(&scratch).len() >= 2
    });
    let calls = recorded_calls(&scratch);
    assert!(calls[0].ends_with("digest status --json"));
    assert!(
        calls[1].ends_with("digest status --window 7d --json"),
        "{calls:?}"
    );
    let second = next(&received);
    let member = second.digest().unwrap().0.members.values().next().unwrap();
    assert_eq!(
        member.savings.as_ref().unwrap().window,
        crate::config::DigestWindow::Week
    );
    assert_eq!(member.savings.as_ref().unwrap().tokens, Some(42));
    // Window selection does not invent any delivered member estimate.
    assert!(
        first
            .digest()
            .unwrap()
            .0
            .members
            .values()
            .all(|member| member.savings.is_none())
    );
    drop(reader);
}

#[test]
fn a_window_change_discards_the_previous_inflight_estimate_before_delivery() {
    let scratch = Scratch::new("labels");
    let doc = |window: &str, tokens: u64| with_savings(window, &[(100, 1000, tokens)]);
    write_status(&scratch, &doc("24h", 10));
    fs::write(scratch.join("late.json"), doc("24h", 999).to_string()).unwrap();
    fs::write(scratch.join("week.json"), doc("7d", 42).to_string()).unwrap();
    let before = format!(
        r#"
if [ "$*" = 'digest status --window 7d --json' ]; then cat '{dir}/week.json'; exit 0; fi
if [ -f '{dir}/block' ]; then
  : > '{dir}/started'
  while [ ! -f '{dir}/release' ]; do sleep 0.01; done
  cat '{dir}/late.json'; exit 0
fi
"#,
        dir = scratch.display()
    );
    let timing = Timing {
        every: Duration::from_secs(3600),
        ..quick()
    };
    let (reader, received) = reader(&fake_core(&scratch, &before), timing);
    let first = next(&received);
    assert_eq!(
        first
            .digest()
            .unwrap()
            .0
            .members
            .values()
            .next()
            .unwrap()
            .savings
            .as_ref()
            .unwrap()
            .tokens,
        Some(10)
    );
    fs::write(scratch.join("block"), "").unwrap();
    reader.refresher().now();
    eventually("old-window read reached its barrier", || {
        scratch.join("started").exists()
    });
    reader.refresher().scope(ReadDemand {
        window: DigestWindow::Week,
        digest_visible: false,
    });
    fs::write(scratch.join("release"), "").unwrap();
    let next = next(&received);
    let savings = next
        .digest()
        .unwrap()
        .0
        .members
        .values()
        .next()
        .unwrap()
        .savings
        .as_ref()
        .unwrap();
    assert_eq!(
        (savings.window, savings.tokens),
        (crate::config::DigestWindow::Week, Some(42))
    );
    drop(reader);
}

#[test]
fn settled_report_is_read_for_visible_digest_and_keeps_scoped_counts_distinct_from_empty() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &status_document());
    let member = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    let absent = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
    let wire = json!({
        "version": 1, "since": "24h", "fromMs": 0, "throughMs": 120_000,
        "members": [
            {"id": member, "messages": 12, "actual": {"deliveries": 4},
                "coverage": {"complete": true}, "excluded": {"incomplete": 0, "clock": 0}},
            {"id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
                "messages": 99, "actual": {"deliveries": 8}}
        ],
        "total": {"messages": 111, "actual": {"deliveries": 12}}
    });
    fs::write(scratch.join("decisions.json"), wire.to_string()).unwrap();
    let before = format!(
        "if [ \"$*\" = 'digest decisions --report --since 24h --json' ]; then cat '{}'; exit 0; fi",
        scratch.join("decisions.json").display()
    );
    let (reader, received) = reader(
        &fake_core(&scratch, &before),
        Timing {
            every: Duration::from_secs(3600),
            ..quick()
        },
    );
    assert!(next(&received).settled(DigestWindow::Day).is_none());
    assert_eq!(recorded_calls(&scratch).len(), 1);
    reader.refresher().scope(ReadDemand {
        window: DigestWindow::Day,
        digest_visible: true,
    });
    let supplied = next(&received);
    let settled = supplied.settled(DigestWindow::Day).unwrap();
    assert_eq!(settled.counts(&[member]), Some((12, 4, true)));
    assert_eq!(
        settled.counts(&[member, member, absent]),
        Some((12, 4, false))
    );
    assert_eq!(settled.counts(&[absent]), None);
    assert!(supplied.settled(DigestWindow::Week).is_none());
    let empty = digest::SettledReport::from_document(
        DigestWindow::Day,
        &json!({"version": 1, "since": "24h", "fromMs": 0, "throughMs": 120_000, "members": []}),
    )
    .unwrap();
    assert_eq!(empty.counts(&[member]), None);
    assert!(!settled.stale);
}

#[test]
fn a_restored_window_is_used_on_the_first_read_without_a_default_probe() {
    let scratch = Scratch::new("labels");
    write_status(&scratch, &status_document());
    let before = format!(
        "if [ \"$*\" = 'digest status --window 7d --json' ]; then cat '{}'; exit 0; fi",
        scratch.join("status.json").display()
    );
    let (sender, received) = mpsc::channel();
    let reader = Reader::spawn(
        &fake_core(&scratch, &before),
        vec![NAMESPACE.into()],
        Timing {
            every: Duration::from_secs(3600),
            ..quick()
        },
        crate::config::DigestWindow::Week,
        move |value| sender.send(value).is_ok(),
    )
    .unwrap();
    next(&received);
    let calls = recorded_calls(&scratch);
    assert_eq!(calls.len(), 1);
    assert!(
        calls[0].ends_with("digest status --window 7d --json"),
        "{calls:?}"
    );
    drop(reader);
}
