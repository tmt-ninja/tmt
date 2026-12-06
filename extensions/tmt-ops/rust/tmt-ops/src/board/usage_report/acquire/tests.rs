use super::*;
use crate::test_support::{Scratch, write_ready_executable};

const ID: &str = "10000000-0000-4000-8000-000000000001";
const NOW: u64 = 1_800_000_000_000;

fn histories(range: TokRange) -> (Value, Value) {
    let from = NOW - range.milliseconds();
    let total = json!({"asOfMs":NOW,"throughMs":NOW,"identities":[{"id":ID,"found":true,"availableFromMs":from,
        "windows":[{"windowMs":range.milliseconds(),"fromMs":from,"toMs":NOW,"availableFromMs":from,
            "buckets":[{"fromMs":from,"toMs":NOW,"inputTokens":900,"outputTokens":100,"cachedInputTokens":800,"coveredMs":range.milliseconds()/2,"complete":false}]}]}]});
    let start = NOW - 86_400_000;
    let points:Vec<_> = (0..24).map(|hour|json!({"fromMs":start+hour*3_600_000,"toMs":start+(hour+1)*3_600_000,
        "inputTokens":1,"outputTokens":0,"cachedInputTokens":0,"coveredMs":3_600_000,"complete":true})).collect();
    let series = json!({"asOfMs":NOW,"throughMs":NOW,"identities":[{"id":ID,"found":true,"windows":[{"windowMs":86_400_000,
        "fromMs":start,"toMs":NOW,"bucketMs":3_600_000,"buckets":points}]}]});
    (total, series)
}

#[test]
fn every_shared_range_uses_exact_core_totals_independent_of_hourly_activity() {
    for range in TokRange::ALL {
        let (totals, series) = histories(range);
        let (seat, warning) = seat(&totals, Ok(&series), ID, range).unwrap();
        assert_eq!(
            seat.total(),
            1000,
            "totals are Core's one aggregate, never the 24 hourly tokens"
        );
        assert_eq!(
            seat.series.iter().map(|point| point.total()).sum::<u64>(),
            24
        );
        assert_eq!(seat.series.iter().count(), 24);
        assert_eq!(seat.window_ms, range.milliseconds());
        assert!(!seat.complete);
        assert_eq!(warning, None);
    }
}

#[test]
fn missing_hourly_series_keeps_valid_totals_but_never_manufactures_zero_activity() {
    let (totals, _) = histories(TokRange::Hour);
    let failure = "history read failed".to_string();
    let (seat, warning) = seat(&totals, Err(&failure), ID, TokRange::Hour).unwrap();
    assert_eq!(seat.total(), 1000);
    assert!(seat.series.is_empty());
    assert_eq!(warning, Some(failure));
}

#[test]
fn echoed_closed_window_bounds_are_not_rederived_from_a_local_resolution() {
    for range in TokRange::ALL {
        let (mut totals, series) = histories(range);
        let total = &mut totals["identities"][0]["windows"][0];
        let from = NOW - range.milliseconds() - 5_000;
        let to = NOW - 5_000;
        total["fromMs"] = json!(from);
        total["toMs"] = json!(to);
        total["buckets"][0]["fromMs"] = json!(from);
        total["buckets"][0]["toMs"] = json!(to);
        let (observed, _) = seat(&totals, Ok(&series), ID, range).unwrap();
        assert_eq!((observed.from_ms, observed.to_ms), (from, to));
        assert_eq!(observed.total(), 1_000);
        let total = &mut totals["identities"][0]["windows"][0];
        total["fromMs"] = json!(from - 1);
        assert!(
            seat(&totals, Ok(&series), ID, range).is_err(),
            "interval length is still checked"
        );
    }
}

#[test]
fn a_changed_or_future_activity_cut_keeps_totals_but_never_admits_its_series() {
    for cut in [NOW - 5_000, NOW + 5_000] {
        let scratch = Scratch::new("usage-acquire");
        let (totals, mut series) = histories(TokRange::Hour);
        series["throughMs"] = json!(cut);
        std::fs::write(scratch.join("totals.json"), totals.to_string()).unwrap();
        std::fs::write(scratch.join("series.json"), series.to_string()).unwrap();
        let script = scratch.join("core");
        write_ready_executable(
            &script,
            &format!(
                "#!/bin/sh\ncase \"$1\" in\nx) printf '%s' '{{\"sinceMs\":0,\"observedAtMs\":{NOW},\"rows\":[]}}';;\napi) payload=$(cat); case \"$payload\" in *'\"maxBuckets\":1'*) cat '{root}/totals.json';; *) cat '{root}/series.json';; esac;;\n*) exit 77;;\nesac\n",
                root = scratch.display()
            ),
        );
        let report = read(
            &Core::at(script),
            &Request::new(TokRange::Hour, vec![ID.into()]),
            Duration::from_secs(10),
        )
        .unwrap();
        assert_eq!(report.seats.len(), 1);
        assert_eq!(report.seats[0].total(), 1_000);
        assert!(report.seats[0].series.is_empty());
        assert_eq!(report.warnings[0].message, "Mismatched consumption cut.");
    }
}

#[test]
fn mismatched_identity_window_or_coverage_cannot_become_a_known_reading() {
    let (mut totals, series) = histories(TokRange::Hour);
    totals["identities"][0]["id"] = json!("another");
    assert!(seat(&totals, Ok(&series), ID, TokRange::Hour).is_err());
    let (mut totals, series) = histories(TokRange::Hour);
    totals["identities"][0]["windows"][0]["toMs"] = json!(NOW + 1);
    assert!(seat(&totals, Ok(&series), ID, TokRange::Hour).is_err());
    let (mut totals, series) = histories(TokRange::Hour);
    totals["identities"][0]["windows"][0]["buckets"][0]["coveredMs"] = json!(3_600_001);
    assert!(seat(&totals, Ok(&series), ID, TokRange::Hour).is_err());
    let (mut totals, series) = histories(TokRange::Hour);
    totals["identities"][0]["availableFromMs"] = Value::Null;
    assert!(seat(&totals, Ok(&series), ID, TokRange::Hour).is_err());
}

#[test]
fn flow_keeps_unknown_participants_and_counts_messages_without_reads_or_acknowledgements() {
    let document = json!({"sinceMs":0,"observedAtMs":NOW,"rows":[
        {"senderIdentityId":ID,"recipientIdentityId":null,"kind":"talk","bucketStartMs":0,"count":3},
        {"senderIdentityId":ID,"recipientIdentityId":null,"kind":"reply","bucketStartMs":0,"count":4},
        {"senderIdentityId":ID,"recipientIdentityId":null,"kind":"result","bucketStartMs":0,"count":100},
        {"senderIdentityId":ID,"recipientIdentityId":null,"kind":"ack","bucketStartMs":0,"count":100}]});
    let flow = traffic(&document).unwrap();
    let sent = flow.recipients_of(Some(ID));
    assert_eq!(sent.len(), 1, "one flow to the unknown recipient");
    assert!(sent[0].recipient.is_none());
    assert_eq!(sent[0].count, 7);
    assert_eq!(flow.maximum, 7);
    let mut malformed = document;
    malformed["rows"][0]["bucketStartMs"] = json!(NOW + 1);
    assert!(traffic(&malformed).is_err());
}

#[test]
fn acquired_roster_drives_batched_public_reads_without_digest_or_per_row_processes() {
    let scratch = Scratch::new("usage-acquire");
    let ids: Vec<_> = (0..35)
        .map(|index| format!("10000000-0000-4000-8000-{index:012}"))
        .collect();
    let (mut totals, mut series) = histories(TokRange::Hour);
    let total = totals["identities"][0].clone();
    let point = series["identities"][0].clone();
    totals["identities"] = Value::Array(
        ids.iter()
            .map(|id| {
                let mut row = total.clone();
                row["id"] = json!(id);
                row
            })
            .collect(),
    );
    series["identities"] = Value::Array(
        ids.iter()
            .map(|id| {
                let mut row = point.clone();
                row["id"] = json!(id);
                row
            })
            .collect(),
    );
    std::fs::write(scratch.join("totals.json"), totals.to_string()).unwrap();
    std::fs::write(scratch.join("series.json"), series.to_string()).unwrap();
    let script = scratch.join("core");
    write_ready_executable(
        &script,
        &format!(
            "#!/bin/sh\ncase \"$1\" in\nx) printf '%s\\n' 'flow' >> '{root}/calls'; printf '%s' '{{\"sinceMs\":0,\"observedAtMs\":{NOW},\"rows\":[]}}';;\napi) payload=$(cat); printf '%s\\n' \"$payload\" >> '{root}/calls'; case \"$payload\" in *'\"maxBuckets\":1'*) cat '{root}/totals.json';; *) cat '{root}/series.json';; esac;;\n*) exit 77;;\nesac\n",
            root = scratch.display()
        ),
    );
    let request = Request::new(TokRange::Hour, ids);
    let report = read(&Core::at(script), &request, Duration::from_secs(10)).unwrap();
    assert_eq!(
        report.seats.len(),
        35,
        "first unavailable: {:?}; calls: {:?}",
        report.unavailable.first(),
        super::super::tests::recorded_calls(&scratch)
    );
    assert!(report.unavailable.is_empty());
    let calls = super::super::tests::recorded_calls(&scratch);
    assert_eq!(
        calls.len(),
        5,
        "one flow plus two history calls for each of two batches"
    );
    for call in &calls[1..] {
        let payload: Value = serde_json::from_str(call).unwrap();
        assert_eq!(payload["operation"], "consumption.history");
        assert!(payload["input"]["identityIds"].as_array().unwrap().len() <= 32);
    }
    assert!(calls.iter().all(|call| !call.contains("digest")));
}

#[test]
fn input_price_attribution_requires_the_whole_input_split_and_valid_distinct_models() {
    let mut bucket = json!({"inputTokens":100,"outputTokens":10,"cachedInputTokens":20,
        "byModel":[{"modelId":"model-a","inputTokens":60,"outputTokens":5,"cachedInputTokens":10},
        {"modelId":"model-b","inputTokens":40,"outputTokens":5,"cachedInputTokens":10}]});
    assert_eq!(
        model_inputs(&bucket),
        Some(vec![("model-a".into(), 60), ("model-b".into(), 40)])
    );
    let complete = bucket.clone();
    bucket["byModel"][1]["inputTokens"] = json!(39);
    assert_eq!(model_inputs(&bucket), None);
    bucket = complete.clone();
    bucket["byModel"][1]["modelId"] = json!("model-a");
    assert_eq!(model_inputs(&bucket), None);
    bucket = complete;
    bucket["byModel"][0]["cachedInputTokens"] = json!(61);
    assert_eq!(model_inputs(&bucket), None);
}

#[test]
fn skewed_batch_clocks_keep_the_all_row_total_and_activity_on_one_cut() {
    use crate::board::{
        app::workspace::tests::board, shell::OpsTab, usage_report::Delivery, workspace::OpsTarget,
    };
    use ratatui::{Terminal, backend::TestBackend};
    const CUT: u64 = NOW - 5_000; // Cross both a fine and rollup boundary on the next call.
    fn shift(value: &mut Value, by: u64) {
        match value {
            Value::Object(fields) => {
                for (key, value) in fields {
                    if matches!(
                        key.as_str(),
                        "asOfMs" | "throughMs" | "fromMs" | "toMs" | "availableFromMs"
                    ) {
                        *value = json!(value.as_u64().unwrap() - by);
                    } else {
                        shift(value, by);
                    }
                }
            }
            Value::Array(items) => items.iter_mut().for_each(|item| shift(item, by)),
            _ => {}
        }
    }
    for range in TokRange::ALL {
        let scratch = Scratch::new("usage-acquire");
        let ids: Vec<_> = (0..35)
            .map(|index| format!("10000000-0000-4000-8000-{index:012}"))
            .collect();
        let (mut totals, mut series) = histories(range);
        // Complete totals make SHARE observable as well as the all-row TOK count.
        totals["identities"][0]["windows"][0]["buckets"][0]["complete"] = json!(true);
        totals["identities"][0]["windows"][0]["buckets"][0]["coveredMs"] =
            json!(range.milliseconds());
        for document in [&mut totals, &mut series] {
            let template = document["identities"][0].clone();
            document["identities"] = json!(
                ids.iter()
                    .map(|id| {
                        let mut row = template.clone();
                        row["id"] = json!(id);
                        row
                    })
                    .collect::<Vec<_>>()
            );
        }
        // Later unpinned reads cross the boundary. A pin must keep the first cut,
        // while asOfMs still advances (it is not the cut, nor a cache clock).
        for (name, mut document) in [
            ("late-total", totals.clone()),
            ("late-series", series.clone()),
        ] {
            document["asOfMs"] = json!(NOW + 10_000);
            std::fs::write(scratch.join(format!("{name}.json")), document.to_string()).unwrap();
        }
        shift(
            &mut totals,
            if range == TokRange::Hour {
                5_000
            } else {
                300_000
            },
        );
        shift(&mut series, 300_000);
        for document in [&mut totals, &mut series] {
            document["throughMs"] = json!(CUT);
            document["asOfMs"] = json!(NOW + 10_000);
        }
        let mut first = totals.clone();
        first["asOfMs"] = json!(NOW - 1);
        for (name, document) in [
            ("first", first),
            ("pinned-total", totals),
            ("pinned-series", series),
        ] {
            std::fs::write(scratch.join(format!("{name}.json")), document.to_string()).unwrap();
        }
        let script = scratch.join("skewed-core");
        write_ready_executable(
            &script,
            &format!(
                "#!/bin/sh\ncase \"$1\" in\nx) printf '%s' '{{\"sinceMs\":0,\"observedAtMs\":{NOW},\"rows\":[]}}';;\napi) payload=$(cat); printf '%s\\n' \"$payload\" >> '{root}/calls'\nif [ ! -f '{root}/first-read' ]; then : > '{root}/first-read'; cat '{root}/first.json'; exit; fi\ncase \"$payload\" in *'\"throughMs\":{CUT}'*) prefix=pinned;; *) prefix=late;; esac\ncase \"$payload\" in *'\"maxBuckets\":1'*) cat '{root}/'\"$prefix\"'-total.json';; *) cat '{root}/'\"$prefix\"'-series.json';; esac;;\n*) exit 77;;\nesac\n",
                root = scratch.display()
            ),
        );
        let report = read(
            &Core::at(script),
            &Request::new(range, ids.clone()),
            Duration::from_secs(10),
        )
        .unwrap();
        assert_eq!(
            report.seats.len(),
            35,
            "{range:?}: {:?}",
            report.unavailable
        );
        assert_eq!(report.observed_at_ms, NOW + 10_000);
        assert!(
            report
                .seats
                .iter()
                .all(|seat| Some(seat.from_ms) == report.window_from_ms)
        );
        let calls: Vec<Value> = super::super::tests::recorded_calls(&scratch)
            .iter()
            .map(|line| serde_json::from_str(line).unwrap())
            .collect();
        assert_eq!(calls.len(), 4);
        assert!(calls[0]["input"].get("throughMs").is_none());
        assert!(
            calls[1..]
                .iter()
                .all(|call| call["input"]["throughMs"] == CUT)
        );

        // The Digest tab reads only its own windows.
        let Some(window) = crate::config::DigestWindow::ALL
            .into_iter()
            .find(|window| window.range() == range)
        else {
            continue;
        };
        let mut app = board();
        app.digest_window = window;
        let snapshot = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
        let template = snapshot.roster.members.values().next().unwrap().clone();
        snapshot.roster.members.clear();
        snapshot.roster.squads.clear();
        snapshot.rows.clear();
        for id in &ids {
            let mut member = template.clone();
            member.id = id.clone();
            member.name = id.clone();
            snapshot.roster.members.insert(id.clone(), member);
            snapshot.rows.insert(
                OpsTarget::Member {
                    room_id: None,
                    identity_id: id.clone(),
                },
                json!({"id":id,"name":id}),
            );
        }
        snapshot.preferences.tok_range = range;
        app.usage_report.apply(Delivery {
            since: range,
            result: Ok(report),
        });
        app.shell.tab = OpsTab::Activity;
        app.workspace.selected = Some(OpsTarget::DigestAll);
        app.workspace_reconcile();
        assert_eq!(app.workspace_rows().len(), 36);
        let mut terminal = Terminal::new(TestBackend::new(160, 44)).unwrap();
        terminal
            .draw(|frame| {
                crate::board::view::prepare(&mut app, frame.area());
                crate::board::view::render(frame, &app);
            })
            .unwrap();
        let lines: Vec<String> = terminal
            .backend()
            .buffer()
            .content
            .chunks(160)
            .map(|line| line.iter().map(|cell| cell.symbol()).collect())
            .collect();
        let all = lines
            .iter()
            .find(|line| line.contains("all") && line.contains("35.0k"))
            .unwrap_or_else(|| panic!("{range:?}: all-row total is missing: {}", lines.join("\n")));
        assert!(
            !all.contains('?'),
            "all-row activity must have a common clock: {all}"
        );
    }
}

#[test]
fn digest_redesign_models_use_input_plus_output_with_explicit_remainder() {
    let bucket = json!({"inputTokens":100,"outputTokens":50,"byModel":[{"modelId":"model-a","inputTokens":80,"outputTokens":20}]});
    assert_eq!(
        model_totals(&bucket),
        Some(vec![("model-a".into(), 100), ("unattributed".into(), 50)])
    );
    assert!(model_totals(&json!({"inputTokens":1,"outputTokens":0,"byModel":[{"modelId":"a","inputTokens":2,"outputTokens":0}]})).is_none());
}

#[test]
fn digest_redesign_daily_buckets_keep_real_resolution_gaps_and_exact_bounds() {
    for range in [TokRange::Week, TokRange::Month] {
        let from = NOW - range.milliseconds();
        let day = 86_400_000u64;
        let count = range.milliseconds() / day;
        let points: Vec<_> = (0..count).map(|n| json!({"fromMs":from+n*day,"toMs":from+(n+1)*day,"inputTokens":0,"outputTokens":0,"cachedInputTokens":0,"coveredMs":if n==0 {0} else {day},"complete":n!=0})).collect();
        let mut document = json!({"asOfMs":NOW,"throughMs":NOW,"identities":[{"id":ID,"found":true,"windows":[{"windowMs":range.milliseconds(),"fromMs":from,"toMs":NOW,"bucketMs":day,"buckets":points}]}]});
        let series = window_series(&document, ID, range).unwrap();
        assert_eq!(series.points.len(), count as usize);
        assert_eq!(series.bucket_ms, day);
        assert!(!series.points[0].complete);
        assert!(series.points[1].complete);
        assert_eq!(series.points[1].tokens, 0);
        document["identities"][0]["windows"][0]["buckets"][1]["fromMs"] = json!(from + day + 1);
        assert!(window_series(&document, ID, range).is_err());
        document["identities"][0]["windows"][0]["bucketMs"] = json!(3_600_000);
        assert!(window_series(&document, ID, range).is_err());
    }
}

#[test]
fn digest_daily_request_keeps_the_existing_cut_and_adds_one_bounded_series_read() {
    let scratch = Scratch::new("digest-series-read");
    let range = TokRange::Week;
    let (totals, hourly) = histories(range);
    let mut daily = hourly.clone();
    let from = NOW - range.milliseconds();
    daily["identities"][0]["windows"][0] = json!({"windowMs":range.milliseconds(),"fromMs":from,"toMs":NOW,"bucketMs":86_400_000u64,
        "buckets":(0..7).map(|n| json!({"fromMs":from+n*86_400_000u64,"toMs":from+(n+1)*86_400_000u64,"inputTokens":1,"outputTokens":2,"cachedInputTokens":0,"coveredMs":86_400_000u64,"complete":true})).collect::<Vec<_>>()});
    for (name, document) in [("totals", totals), ("hourly", hourly), ("daily", daily)] {
        std::fs::write(scratch.join(format!("{name}.json")), document.to_string()).unwrap();
    }
    let script = scratch.join("core");
    let payload = scratch.join("core.py");
    std::fs::write(
        &payload,
        format!(
            r#"import json,pathlib,sys
root=pathlib.Path({root:?})
if sys.argv[1]=='x':
 print(json.dumps({{'sinceMs':0,'observedAtMs':{NOW},'rows':[]}})); sys.exit(0)
request=json.load(sys.stdin)
with open(root/'history-calls','a') as out: out.write(json.dumps(request)+'\n')
count=request['input']['maxBuckets']
print((root/('totals.json' if count==1 else 'hourly.json' if count==24 else 'daily.json')).read_text())
"#,
            root = scratch.display().to_string()
        ),
    ).unwrap();
    write_ready_executable(
        &script,
        &format!(
            "#!/bin/sh\nexec /usr/bin/python3 '{}' \"$@\"\n",
            payload.display()
        ),
    );
    let mut request = Request::new(range, vec![ID.into()]);
    request.window_series = true;
    let report = read(&Core::at(script), &request, Duration::from_secs(10)).unwrap();
    let series = report.seats[0].window_series.as_ref().unwrap();
    assert_eq!(
        (series.from_ms, series.bucket_ms, series.points.len()),
        (from, 86_400_000, 7)
    );
    assert_eq!(series.points[0].tokens, 3);
    let calls: Vec<Value> = std::fs::read_to_string(scratch.join("history-calls"))
        .unwrap()
        .lines()
        .map(|line| serde_json::from_str(line).unwrap())
        .collect();
    assert_eq!(calls.len(), 3);
    assert!(calls[0]["input"].get("throughMs").is_none());
    assert!(
        calls[1..]
            .iter()
            .all(|call| call["input"]["throughMs"] == NOW)
    );
    assert_eq!(calls[2]["input"]["maxBuckets"], 7);
}

#[test]
fn partial_price_attribution_counts_only_complete_hours_and_refuses_unattributed_input() {
    let bucket = |complete: bool, input: u64, model: &str| {
        json!({
            "complete":complete,"inputTokens":input,"outputTokens":0,"cachedInputTokens":0,
            "byModel":[{"modelId":model,"inputTokens":input,"outputTokens":0,"cachedInputTokens":0}]
        })
    };
    let values = vec![bucket(true, 10, "a"), bucket(false, 20, "a")];
    assert_eq!(
        complete_hour_inputs(&values),
        Some((vec![("a".into(), 10)], 1))
    );
    assert_eq!(complete_hour_inputs(&[bucket(false, 20, "a")]), None);
    let mut missing = bucket(true, 10, "a");
    missing["byModel"] = json!([]);
    assert_eq!(complete_hour_inputs(&[missing]), None);
}

#[test]
fn day_seat_keeps_complete_hour_attribution_only_for_the_same_core_cut() {
    let (totals, mut series) = histories(TokRange::Day);
    let buckets = series["identities"][0]["windows"][0]["buckets"]
        .as_array_mut()
        .unwrap();
    for bucket in buckets.iter_mut() {
        bucket["byModel"] = json!([{"modelId":"model-a", "inputTokens":1, "outputTokens":0, "cachedInputTokens":0}]);
    }
    buckets[23]["complete"] = json!(false);
    buckets[23]["coveredMs"] = json!(0);
    let (observed, _) = seat(&totals, Ok(&series), ID, TokRange::Day).unwrap();
    assert_eq!(
        observed.complete_hour_inputs,
        Some((vec![("model-a".into(), 23)], 23))
    );
    series["identities"][0]["windows"][0]["buckets"][0]["fromMs"] = json!(0);
    let (observed, _) = seat(&totals, Ok(&series), ID, TokRange::Day).unwrap();
    assert_eq!(observed.complete_hour_inputs, None);
}
