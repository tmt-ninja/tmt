use super::*;
use crate::history::Rule;

const A: &str = "10000000-0000-4000-8000-000000000001";
const B: &str = "10000000-0000-4000-8000-000000000002";

/// A settled checklist whose messages arrived at `arrivals`; `complete` false keeps
/// two of its messages out of the retained items.
fn checklist(
    sequence: u64,
    claimed: u64,
    settled: u64,
    arrivals: &[u64],
    outcome: &str,
    complete: bool,
) -> ChecklistSettlement {
    let sealed = arrivals.len() as u64 + if complete { 0 } else { 2 };
    serde_json::from_value(json!({
        "checklistId": format!("20000000-0000-4000-8000-{sequence:012}"),
        "settlementSequence": sequence, "claimedAtMs": claimed, "settledAtMs": settled,
        "outcome": outcome, "opportunity": "idle",
        "sealedCount": sealed, "retainedCount": arrivals.len(),
        "membershipComplete": complete, "nextItemAfter": null,
        "items": arrivals.iter().enumerate().map(|(index, at)| json!({
            "sequence": index + 1, "createdAtMs": at,
            "contextTokensAtArrival": null, "contextObservedAtMs": null
        })).collect::<Vec<_>>(),
    }))
    .unwrap()
}

fn delivered(at_ms: u64, rule: Rule) -> Decision {
    Decision {
        at_ms,
        identity_id: A.into(),
        interval_ms: matches!(
            rule,
            Rule::IntervalDeadline | Rule::FlushCount | Rule::NotDue
        )
        .then_some(20_000),
        flush_count: 10,
        rule,
        held_count: 2,
        oldest_held_age_ms: Some(1_000),
        outcome: Some("delivered"),
    }
}

fn run(
    settlements: &[(String, ChecklistSettlement)],
    decisions: &[Decision],
    recompute: Option<Recompute>,
) -> Value {
    run_with_wake(settlements, decisions, recompute, None)
}

fn run_with_wake(
    settlements: &[(String, ChecklistSettlement)],
    decisions: &[Decision],
    recompute: Option<Recompute>,
    wake_turns: Option<&[WakeTurn]>,
) -> Value {
    run_with_settings(settlements, decisions, recompute, wake_turns, None)
}

fn run_with_settings(
    settlements: &[(String, ChecklistSettlement)],
    decisions: &[Decision],
    recompute: Option<Recompute>,
    wake_turns: Option<&[WakeTurn]>,
    settings: Option<&DigestConfig>,
) -> Value {
    document(&Input {
        since: "24h",
        from_ms: 0,
        through_ms: 1_000_000,
        settlements,
        decisions,
        coverage: &BTreeMap::from([(
            A.to_owned(),
            Coverage {
                started: 0,
                through: 900_000,
                raw_from: 0,
                gap: None,
            },
        )]),
        names: &BTreeMap::from([(A.to_owned(), "worker".to_owned())]),
        recompute,
        wake_turns,
        prices: &crate::pricing::Resolved::built_in(),
        settings,
    })
}

fn turn(
    measured: bool,
    tokens: Option<(u64, u64)>,
    by_model: Option<Vec<(&str, u64)>>,
) -> WakeTurn {
    WakeTurn {
        identity_id: A.into(),
        ended_at_ms: 50_000,
        measured,
        tokens: tokens.map(|(input, output)| input + output),
        input_tokens: tokens.map(|(input, _)| input),
        by_model: by_model.map(|rows| {
            rows.into_iter()
                .map(|(m, n)| (m.to_owned(), crate::pricing::Tokens::uncached_input(n)))
                .collect()
        }),
    }
}

fn rows(member: &str, items: Vec<ChecklistSettlement>) -> Vec<(String, ChecklistSettlement)> {
    items
        .into_iter()
        .map(|item| (member.to_owned(), item))
        .collect()
}

#[test]
fn every_report_carries_the_baseline_and_the_turns_saved_beside_the_actual_delay() {
    // Three deliveries took 6 messages: delays 40/30/20 s, 5 s, 15/10 s.
    // Each message keeps the phase its member was in when Core held it (#6453).
    let phased = |mut checklist: ChecklistSettlement, phases: &[Option<&str>]| {
        for (item, phase) in checklist.items.iter_mut().zip(phases) {
            item.phase_at_arrival = phase.map(str::to_owned);
        }
        checklist
    };
    let settlements = rows(
        A,
        vec![
            phased(
                checklist(
                    1,
                    50_000,
                    60_000,
                    &[20_000, 30_000, 40_000],
                    "delivered",
                    true,
                ),
                &[Some("idle"), Some("idle"), Some("working")],
            ),
            phased(
                checklist(2, 95_000, 100_000, &[95_000], "delivered", true),
                &[Some("idle")],
            ),
            phased(
                checklist(3, 140_000, 150_000, &[135_000, 140_000], "delivered", true),
                &[Some("working"), None],
            ),
        ],
    );
    // A measured priced turn, a measured turn of a model without a price row, and a partial one.
    let turns = [
        turn(
            true,
            Some((1_000, 200)),
            Some(vec![("claude-opus-5-5", 1_000)]),
        ),
        turn(true, Some((3_000, 100)), Some(vec![("hydrogen-1", 3_000)])),
        turn(false, Some((50, 5)), None),
    ];
    let document = run_with_wake(&settlements, &[], None, Some(&turns));
    assert_eq!(
        document["baseline"],
        "each message delivered on its own; turnsSaved is an upper bound, because a busy agent may combine queued messages anyway"
    );
    let member = &document["members"][0];
    assert_eq!(member["id"], A);
    assert_eq!(member["name"], "worker");
    assert_eq!(member["messages"], 6);
    assert_eq!(member["baseline"], json!({"deliveries": 6}));
    assert_eq!(member["actual"]["deliveries"], 3);
    assert_eq!(member["turnsSaved"], 3);
    // Delays in ms, sorted: 5000 10000 15000 20000 30000 40000.
    assert_eq!(
        member["actual"]["delayMs"],
        json!({"median": 15_000, "p90": 40_000, "max": 40_000})
    );
    assert_eq!(document["total"]["turnsSaved"], 3);
    assert_eq!(document["total"]["baseline"], json!({"deliveries": 6}));
    // Measured: checklists 1 and 2 know every phase; their three idle arrivals took two
    // deliveries. The working arrival would have joined that turn, so it saves nothing.
    assert_eq!(member["measuredSaved"], 1);
    assert_eq!(
        member["arrivals"],
        json!({"idle": 3, "working": 2, "waiting": 0, "unknown": 1})
    );
    let wake = &member["wakeUps"];
    assert_eq!(
        (wake["delivered"].clone(), wake["measured"].clone()),
        (json!(3), json!(2))
    );
    assert_eq!(
        wake["tokensPerWake"],
        json!({"measured": {"count": 2, "mean": 2_150, "median": 1_200},
               "partial": {"count": 1, "mean": 55, "median": 55}})
    );
    // 1,000 input tokens at the listed USD 4 per million; the unlisted model is not priced.
    assert_eq!(
        wake["costPerWake"],
        json!({"medianUsdMicros": 4_000, "priced": 1, "reason": null, "lowerBound": false})
    );
    // One of the two measured wake-ups had no price: the priced one's median is not stretched
    // over it, so the member has no cost and names the model (#6794).
    assert_eq!(
        member["avoidedCost"],
        json!({"usdMicros": null, "reason": "no_price", "estimate": true,
               "unpricedModels": ["hydrogen-1"]})
    );
    assert_eq!(document["total"]["measuredSaved"], 1);
    assert_eq!(
        document["total"]["avoidedCost"],
        json!({"usdMicros": null, "reason": "no_price", "estimate": true, "covered": [],
               "unpriced": [{"id": A, "name": "worker", "measuredSaved": 1,
                             "models": ["hydrogen-1"], "reason": "no_price"}]})
    );
    assert!(
        document["wakeMethod"]["avoidedCost"]
            .as_str()
            .unwrap()
            .starts_with("estimate")
    );
    // Only the unlisted model measured: no cost is invented.
    let unpriced = [turn(
        true,
        Some((3_000, 100)),
        Some(vec![("hydrogen-1", 3_000)]),
    )];
    let member = &run_with_wake(&settlements, &[], None, Some(&unpriced))["members"][0];
    assert_eq!(
        member["wakeUps"]["costPerWake"],
        json!({"medianUsdMicros": null, "priced": 0, "reason": "no_price", "lowerBound": false})
    );
    assert_eq!(member["avoidedCost"]["usdMicros"], Value::Null);
    // Without Core's turns the report says so rather than showing zero.
    let member = &run(&settlements, &[], None)["members"][0];
    assert_eq!(member["wakeUps"], Value::Null);
    assert_eq!(member["avoidedCost"]["reason"], "wake_turns_unavailable");
    // Without an alternative nothing is recomputed or labelled as an estimate.
    assert!(member.get("recomputed").is_none());
    assert!(document.get("recompute").is_none());
}

#[test]
fn the_total_cost_sums_only_priced_members_and_lists_the_unpriced_with_their_saved_wake_ups() {
    // Each member: one delivery took three messages that arrived while it was idle, so it saved
    // two wake-ups.
    let idle = |id: &str, sequence: u64| {
        let mut item = checklist(
            sequence,
            50_000,
            60_000,
            &[20_000, 30_000, 40_000],
            "delivered",
            true,
        );
        for message in &mut item.items {
            message.phase_at_arrival = Some("idle".into());
        }
        (id.to_owned(), item)
    };
    let settlements = [idle(A, 1), idle(B, 2)];
    let on = |id: &str, model: &str| WakeTurn {
        identity_id: id.into(),
        ..turn(true, Some((1_000, 200)), Some(vec![(model, 1_000)]))
    };
    // A's model has a price (USD 4 per million input tokens), B's has none.
    let turns = [on(A, "claude-opus-5-5"), on(B, "gpt-7-sol")];
    let document = run_with_wake(&settlements, &[], None, Some(&turns));
    assert_eq!(document["total"]["measuredSaved"], 4);
    // A's own 2 x 4,000, never 4 saved x the 4,000 median across both members.
    assert_eq!(
        document["total"]["avoidedCost"],
        json!({"usdMicros": 8_000, "estimate": true, "lowerBound": false,
               "covered": [{"id": A, "name": "worker", "measuredSaved": 2, "usdMicros": 8_000,
                            "lowerBound": false}],
               "unpriced": [{"id": B, "name": null, "measuredSaved": 2,
                             "models": ["gpt-7-sol"], "reason": "no_price"}]})
    );
    // No member priced: no cost at all, and both are listed.
    let none = [on(A, "gpt-7-sol"), on(B, "gpt-7-sol")];
    let cost = &run_with_wake(&settlements, &[], None, Some(&none))["total"]["avoidedCost"];
    assert_eq!(cost["usdMicros"], Value::Null);
    assert_eq!(cost["reason"], "no_price");
    assert_eq!(cost["unpriced"].as_array().unwrap().len(), 2);
    // Every member priced: the sum of their own costs, with nothing unpriced.
    let all = [on(A, "claude-opus-5-5"), on(B, "claude-opus-5-5")];
    let cost = &run_with_wake(&settlements, &[], None, Some(&all))["total"]["avoidedCost"];
    assert_eq!(cost["usdMicros"], 16_000);
    assert_eq!(cost["unpriced"], json!([]));
    // Without Core's turns there is no cost and nothing is listed.
    let cost = &run(&settlements, &[], None)["total"]["avoidedCost"];
    assert_eq!(cost["reason"], "wake_turns_unavailable");
    assert_eq!(
        (cost["covered"].clone(), cost["unpriced"].clone()),
        (json!([]), json!([]))
    );
}

#[test]
fn a_wake_up_is_priced_over_every_class_and_a_floor_is_carried_to_the_total() {
    let mut item = checklist(
        1,
        50_000,
        60_000,
        &[20_000, 30_000, 40_000],
        "delivered",
        true,
    );
    for message in &mut item.items {
        message.phase_at_arrival = Some("idle".into());
    }
    let settlements = [(A.to_owned(), item)];
    let priced = |model: &str, tokens: crate::pricing::Tokens| WakeTurn {
        by_model: Some(vec![(model.to_owned(), tokens)]),
        ..turn(true, Some((1_000, 100)), None)
    };
    // Claude reports its writes: 500 uncached x 4 + 300 cached x 0.2 + 200 written x 5
    // + 100 output x 20 = 2,000 + 60 + 1,000 + 2,000, at the real rates.
    let claude = crate::pricing::Tokens {
        input: 1_000,
        cached: 300,
        cache_write: Some(200),
        cache_write_1h: 0,
        output: 100,
    };
    let member = &run_with_wake(
        &settlements,
        &[],
        None,
        Some(&[priced("claude-opus-5-5", claude)]),
    )["members"][0];
    assert_eq!(member["wakeUps"]["costPerWake"]["medianUsdMicros"], 5_060);
    assert_eq!(member["wakeUps"]["costPerWake"]["lowerBound"], false);
    assert_eq!(
        member["avoidedCost"],
        json!({"usdMicros": 10_120, "estimate": true, "lowerBound": false})
    );
    // Codex reports no writes and OpenAI bills them: 1,000 at 2 + 100 output x 10 is a floor,
    // and so is every total that includes it.
    let codex = crate::pricing::Tokens {
        input: 1_000,
        cached: 0,
        cache_write: None,
        cache_write_1h: 0,
        output: 100,
    };
    let document = run_with_wake(
        &settlements,
        &[],
        None,
        Some(&[priced("gpt-6.2-sol", codex)]),
    );
    let member = &document["members"][0];
    assert_eq!(member["wakeUps"]["costPerWake"]["medianUsdMicros"], 3_000);
    assert_eq!(member["wakeUps"]["costPerWake"]["lowerBound"], true);
    assert_eq!(member["avoidedCost"]["usdMicros"], 6_000);
    assert_eq!(member["avoidedCost"]["lowerBound"], true);
    let total = &document["total"]["avoidedCost"];
    assert_eq!(total["usdMicros"], 6_000);
    assert_eq!(total["lowerBound"], true);
    assert_eq!(total["covered"][0]["lowerBound"], true);
}

#[test]
fn members_total_by_pooling_and_what_cannot_be_measured_is_counted_not_hidden() {
    let mut settlements = rows(
        A,
        vec![
            checklist(1, 0, 20_000, &[10_000, 15_000], "delivered", true),
            checklist(2, 0, 30_000, &[25_000], "uncertain", true),
            checklist(3, 0, 40_000, &[35_000], "delivered", false),
            // A message that arrived after the checklist settled is a clock fault.
            checklist(4, 0, 50_000, &[60_000], "delivered", true),
        ],
    );
    settlements.extend(rows(
        B,
        vec![checklist(5, 0, 45_000, &[40_000], "delivered", true)],
    ));
    let document = run(&settlements, &[], None);
    let a = &document["members"][0];
    assert_eq!(a["messages"], 2);
    assert_eq!(
        a["excluded"],
        json!({"notDelivered": 1, "incomplete": 1, "clock": 1})
    );
    // B has no coverage row and no name.
    let b = &document["members"][1];
    assert_eq!(
        (b["id"].as_str(), b["name"].clone()),
        (Some(B), Value::Null)
    );
    assert_eq!(b["coverage"], Value::Null);
    let total = &document["total"];
    assert_eq!(total["messages"], 3);
    assert_eq!(total["actual"]["deliveries"], 2);
    assert_eq!(total["turnsSaved"], 1);
    assert_eq!(
        total["excluded"],
        json!({"notDelivered": 1, "incomplete": 1, "clock": 1})
    );
    // Delays pool across members: 10 s, 5 s, 5 s.
    assert_eq!(total["actual"]["delayMs"]["max"], 10_000);
}

#[test]
fn nothing_delivered_is_zero_turns_saved_and_no_delay_not_a_guess() {
    let document = run(
        &[],
        &[],
        Some(Recompute {
            interval_ms: 60_000,
            flush_count: 10,
        }),
    );
    assert_eq!(document["members"], json!([]));
    let total = &document["total"];
    assert_eq!(total["messages"], 0);
    assert_eq!(total["actual"]["delayMs"], Value::Null);
    assert_eq!(total["recomputed"]["delayMs"], Value::Null);
    assert_eq!(total["turnsSaved"], 0);
}

#[test]
fn a_recomputed_interval_batches_by_arrival_and_is_labelled_an_estimate() {
    let arrivals = [0, 10_000, 20_000, 100_000, 105_000];
    let settlements = rows(
        A,
        vec![checklist(1, 0, 110_000, &arrivals, "delivered", true)],
    );
    let document = run(
        &settlements,
        &[],
        Some(Recompute {
            interval_ms: 30_000,
            flush_count: 10,
        }),
    );
    // 30 s after the first arrival takes 0, 10 and 20 s together; 100 s starts the next.
    let member = &document["members"][0];
    assert_eq!(member["recomputed"]["deliveries"], 2);
    assert_eq!(member["recomputed"]["turnsSaved"], 3);
    // Delays: 30 20 10 and 30 25 s.
    assert_eq!(
        member["recomputed"]["delayMs"],
        json!({"median": 25_000, "p90": 30_000, "max": 30_000})
    );
    // The same messages were actually delivered at once, 110 s after the first.
    assert_eq!(member["actual"]["deliveries"], 1);
    assert_eq!(member["actual"]["delayMs"]["max"], 110_000);
    let recompute = &document["recompute"];
    assert_eq!(recompute["method"], METHOD);
    assert_eq!(recompute["estimate"], true);
    assert_eq!(recompute["intervalMs"], 30_000);
    assert!(
        recompute["notes"][0]
            .as_str()
            .unwrap()
            .contains("lower bound")
    );
}

#[test]
fn reaching_the_flush_count_delivers_at_that_arrival() {
    let (deliveries, delays) = batch(
        &[0, 1_000, 2_000, 3_000],
        Recompute {
            interval_ms: 3_600_000,
            flush_count: 3,
        },
    );
    // 0, 1 and 2 s go at the third arrival; the fourth waits out the interval.
    assert_eq!(deliveries, 2);
    assert_eq!(delays, [2_000, 1_000, 0, 3_600_000]);
    // A flush count of one delivers every message as it arrives.
    let (deliveries, delays) = batch(
        &[0, 5, 5, 9],
        Recompute {
            interval_ms: 1_000,
            flush_count: 1,
        },
    );
    assert_eq!((deliveries, delays), (3, vec![0, 0, 0, 0]));
    // No messages is no delivery.
    assert_eq!(
        batch(
            &[],
            Recompute {
                interval_ms: 1,
                flush_count: 1
            }
        ),
        (0, vec![])
    );
}

#[test]
fn each_delivery_is_matched_to_one_recorded_rule_or_counted_unrecorded() {
    let settlements = rows(
        A,
        vec![
            checklist(1, 10_000, 20_000, &[9_000], "delivered", true),
            checklist(2, 30_000, 40_000, &[29_000], "delivered", true),
            checklist(3, 50_000, 60_000, &[49_000], "delivered", true),
        ],
    );
    let decisions = [
        delivered(20_500, Rule::IntervalDeadline),
        // Another member's row and a row long after are not this member's delivery.
        Decision {
            identity_id: B.into(),
            ..delivered(40_500, Rule::Off)
        },
        delivered(40_900, Rule::FlushCount),
    ];
    let document = run(&settlements, &decisions, None);
    assert_eq!(
        document["members"][0]["actual"]["byRule"],
        json!({"flush_count": 1, "interval_deadline": 1, "unrecorded": 1})
    );
    // A row is used once: two deliveries cannot share it.
    let twice = rows(
        A,
        vec![
            checklist(1, 10_000, 20_000, &[9_000], "delivered", true),
            checklist(2, 11_000, 21_000, &[10_000], "delivered", true),
        ],
    );
    let document = run(&twice, &[delivered(21_500, Rule::Off)], None);
    assert_eq!(
        document["members"][0]["actual"]["byRule"],
        json!({"off": 1, "unrecorded": 1})
    );
}

#[test]
fn coverage_says_where_the_evidence_begins_and_whether_it_has_a_gap() {
    let settlements = rows(
        A,
        vec![checklist(1, 0, 20_000, &[10_000], "delivered", true)],
    );
    let cover = |coverage: Coverage| {
        document(&Input {
            since: "24h",
            from_ms: 100,
            through_ms: 1_000_000,
            settlements: &settlements,
            decisions: &[],
            coverage: &BTreeMap::from([(A.to_owned(), coverage)]),
            names: &BTreeMap::new(),
            recompute: None,
            wake_turns: None,
            prices: &crate::pricing::Resolved::built_in(),
            settings: None,
        })["members"][0]["coverage"]
            .clone()
    };
    let whole = cover(Coverage {
        started: 50,
        through: 900_000,
        raw_from: 0,
        gap: None,
    });
    assert_eq!(whole["startsAtMs"], 100);
    assert_eq!(whole["complete"], true);
    // Collection began inside the window, or older settlements were evicted.
    let late = cover(Coverage {
        started: 400,
        through: 900_000,
        raw_from: 0,
        gap: None,
    });
    assert_eq!(
        (late["startsAtMs"].clone(), late["complete"].clone()),
        (json!(400), json!(false))
    );
    let evicted = cover(Coverage {
        started: 0,
        through: 900_000,
        raw_from: 700,
        gap: None,
    });
    assert_eq!(evicted["startsAtMs"], 700);
    let gap = cover(Coverage {
        started: 0,
        through: 900_000,
        raw_from: 0,
        gap: Some("missing_deliveries".into()),
    });
    assert_eq!(
        (gap["complete"].clone(), gap["gap"].clone()),
        (json!(false), json!("missing_deliveries"))
    );
    assert_eq!(gap["collectedThroughMs"], 900_000);
}

/// Core's wake-turn rows now keep Claude's cache writes (#6860): the same turn read from a
/// page with the count is priced exactly at the write rate, and without it is a floor.
#[test]
fn a_claude_wake_up_with_its_reported_cache_writes_is_exact_not_a_floor() {
    let mut item = checklist(
        1,
        50_000,
        60_000,
        &[20_000, 30_000, 40_000],
        "delivered",
        true,
    );
    for message in &mut item.items {
        message.phase_at_arrival = Some("idle".into());
    }
    let settlements = [(A.to_owned(), item)];
    let page = |cache_write: Option<u64>| {
        let mut row = json!({"modelId": "claude-opus-5-5", "inputTokens": 1_000,
            "outputTokens": 100, "cachedInputTokens": 300});
        if let Some(count) = cache_write {
            row["cacheWriteTokens"] = json!(count);
        }
        json!({"fromMs": 0, "throughMs": 100_000, "more": false, "turns": [{
            "identityId": A, "startedAtMs": 45_000, "endedAtMs": 50_000,
            "requestIds": ["r1"], "measured": true,
            "tokens": {"inputTokens": 1_000, "outputTokens": 100, "cachedInputTokens": 300},
            "byModel": [row]}]})
    };
    let cost = |cache_write| {
        let (turns, _) = wake::parse(&page(cache_write)).unwrap();
        run_with_wake(&settlements, &[], None, Some(&turns))["members"][0]["wakeUps"]["costPerWake"]
            .clone()
    };
    // 500 uncached x 4 + 300 cached x 0.2 + 200 written x 5 + 100 output x 20.
    assert_eq!(
        cost(Some(200)),
        json!({"medianUsdMicros": 5_060, "priced": 1, "reason": null, "lowerBound": false})
    );
    // An older Core sends no count: all 700 uncached at the input rate, marked a floor.
    assert_eq!(
        cost(None),
        json!({"medianUsdMicros": 4_860, "priced": 1, "reason": null, "lowerBound": true})
    );
}

fn settings(toml: &str) -> DigestConfig {
    DigestConfig::parse(toml.as_bytes()).unwrap()
}

#[test]
fn a_member_woken_only_outside_digest_still_has_a_row_and_the_total_is_unchanged() {
    // B held nothing, so it has no settlement, but Core measured two of its wake-ups.
    let on_b = |measured: bool, tokens: Option<(u64, u64)>| WakeTurn {
        identity_id: B.into(),
        ..turn(measured, tokens, None)
    };
    let turns = [
        on_b(true, Some((900, 100))),
        on_b(false, Some((40, 10))),
        turn(false, None, None),
    ];
    let settlements = rows(
        A,
        vec![checklist(
            1,
            50_000,
            60_000,
            &[20_000, 30_000],
            "delivered",
            true,
        )],
    );
    let without = run_with_wake(&settlements, &[], None, Some(&turns[2..]));
    let document = run_with_wake(&settlements, &[], None, Some(&turns));
    let members = document["members"].as_array().unwrap();
    assert_eq!(members.len(), 2);
    let b = &members[1];
    assert_eq!(b["id"], B);
    assert_eq!(b["messages"], 0);
    assert_eq!(b["actual"]["deliveries"], 0);
    assert_eq!(b["wakeUps"]["delivered"], 2);
    assert_eq!(b["wakeUps"]["measured"], 1);
    assert_eq!(b["wakeUps"]["partial"], 1);
    assert_eq!(b["measuredSaved"], Value::Null);
    // A's own figures and the message totals do not move; the total wake-ups count every turn.
    assert_eq!(members[0], without["members"][0]);
    assert_eq!(document["total"]["messages"], without["total"]["messages"]);
    assert_eq!(document["total"]["actual"], without["total"]["actual"]);
    assert_eq!(document["total"]["wakeUps"]["delivered"], 3);
    // Without Core's turns nothing is invented: only members with settlements have rows.
    assert_eq!(
        run(&settlements, &[], None)["members"]
            .as_array()
            .unwrap()
            .len(),
        1
    );
}

#[test]
fn partial_wake_ups_are_counted_even_when_there_are_none() {
    let settlements = rows(
        A,
        vec![checklist(1, 50_000, 60_000, &[20_000], "delivered", true)],
    );
    let turns = [turn(true, Some((900, 100)), None), turn(false, None, None)];
    let member = &run_with_wake(&settlements, &[], None, Some(&turns))["members"][0];
    // A turn with no tokens at all is neither measured nor partial.
    assert_eq!(member["wakeUps"]["delivered"], 2);
    assert_eq!(member["wakeUps"]["measured"], 1);
    assert_eq!(member["wakeUps"]["partial"], 0);
    assert_eq!(member["wakeUps"]["tokensPerWake"]["partial"], Value::Null);
}

#[test]
fn each_member_carries_its_stored_setting_and_the_command_that_restores_it() {
    let settlements = |id: &str| {
        rows(
            id,
            vec![checklist(1, 50_000, 60_000, &[20_000], "delivered", true)],
        )
    };
    let one = |toml: &str, id: &str, recompute: Option<Recompute>| {
        let config = settings(toml);
        let document = run_with_settings(&settlements(id), &[], recompute, None, Some(&config));
        (
            document["members"][0].clone(),
            document["total"]["setting"].clone(),
        )
    };
    let five = Some(Recompute {
        interval_ms: 300_000,
        flush_count: 10,
    });

    // Inherited: restore removes the member setting; set tries the recomputed interval.
    let (member, global) = one("default = \"auto\"\n", A, five);
    assert_eq!(
        member["setting"],
        json!({"mode": "auto", "inherited": true})
    );
    assert_eq!(
        member["commands"],
        json!({"restore": "tmt digest worker default", "set": "tmt digest worker 5m"})
    );
    assert_eq!(global, json!({"mode": "auto", "enabled": true}));

    // Auto with its own caps: setting an interval drops them, so restore names them.
    let (member, _) = one(
        &format!("[members.\"{A}\"]\nmode = \"auto\"\nmaxWait = \"90s\"\nmaxCount = 3\n"),
        A,
        None,
    );
    assert_eq!(
        member["setting"],
        json!({"mode": "auto", "inherited": false, "maxWaitMs": 90_000, "maxCount": 3})
    );
    // Without a recompute there is nothing to set.
    assert_eq!(
        member["commands"],
        json!({"restore": "tmt digest worker auto --max-wait 90s --max-count 3"})
    );

    // An interval or off override restores as itself; caps it cannot hold are not shown.
    let (member, _) = one(&format!("[members.\"{A}\"]\nmode = \"20m\"\n"), A, five);
    assert_eq!(
        member["setting"],
        json!({"mode": "20m", "inherited": false})
    );
    assert_eq!(member["commands"]["restore"], "tmt digest worker 20m");
    let (member, global) = one(
        &format!("enabled = false\n[members.\"{A}\"]\nmode = \"off\"\n"),
        A,
        None,
    );
    assert_eq!(member["commands"]["restore"], "tmt digest worker off");
    assert_eq!(global["enabled"], false);

    // A member without a usable name is named by its UUID.
    let (member, _) = one("", B, five);
    assert_eq!(
        member["commands"]["restore"],
        format!("tmt digest {B} default")
    );
    assert_eq!(member["commands"]["set"], format!("tmt digest {B} 5m"));

    // Unreadable settings: no setting and no command, never a guessed one.
    let document = run(&settlements(A), &[], five);
    assert_eq!(document["members"][0]["setting"], Value::Null);
    assert_eq!(document["members"][0]["commands"], Value::Null);
    assert_eq!(document["total"]["setting"], Value::Null);
}

#[test]
fn a_name_the_shell_would_change_is_replaced_by_the_uuid() {
    for (name, safe) in [
        ("go-1", true),
        ("tmt.lead_2", true),
        ("a b", false),
        ("-x", false),
        ("$(x)", false),
        ("名", false),
        ("", false),
    ] {
        assert_eq!(
            setting::commands(
                &json!({"mode": "5m", "inherited": false}),
                A,
                Some(name),
                None
            )["restore"],
            if safe {
                format!("tmt digest {name} 5m")
            } else {
                format!("tmt digest {A} 5m")
            },
            "{name}"
        );
    }
    assert_eq!(setting::interval_text(120_000), "2m");
    assert_eq!(setting::interval_text(3_600_000), "1h");
    assert_eq!(setting::interval_text(90_000), "90s");
}
