use super::*;
use crate::test_support::TestDirectory;
use std::{fs, io::Write};

const CLAUDE: &str = include_str!("../fixtures/claude-usage-sequence.jsonl");
const CODEX: &str = include_str!("../fixtures/codex-token-count.jsonl");
const NOW: u64 = 1_790_000_000_000;

fn claude(root: &Path, path: &Path, previous: Option<&State>, now: u64) -> Option<State> {
    super::claude(
        root,
        path,
        previous,
        now,
        Instant::now() + std::time::Duration::from_secs(2),
    )
}

fn append(path: &Path, text: &str) {
    let mut file = fs::OpenOptions::new().append(true).open(path).unwrap();
    file.write_all(text.as_bytes()).unwrap();
}

fn claude_file() -> (TestDirectory, std::path::PathBuf, State) {
    let root = TestDirectory::new();
    let path = root.path.join("session.jsonl");
    fs::write(&path, format!("{}\n", CLAUDE.lines().next().unwrap())).unwrap();
    let state = claude(&root.path, &path, None, NOW).unwrap();
    (root, path, state)
}

/// A start document as a pre-v5 binary wrote it: the resume model and any
/// reported usage, without an observed model.
fn legacy_start(
    model: &str,
    usage: Option<crate::runtime::driver_state::Usage>,
) -> tmt_core::binding::session::DriverState {
    let mut fields = serde_json::json!({ "model": model });
    if let Some(usage) = usage {
        fields["usage"] = usage.document();
    }
    let version = if usage.is_some() {
        crate::runtime::driver_state::USAGE_STATE_VERSION
    } else {
        crate::runtime::driver_state::MODEL_STATE_VERSION
    };
    tmt_core::binding::session::DriverState::new(version, &fields.to_string()).unwrap()
}

#[test]
fn recorded_claude_groups_count_once_and_hook_replays_do_not_advance() {
    let (root, path, first) = claude_file();
    assert_eq!(
        first.value.counts(),
        Counts::default(),
        "first read is a baseline"
    );
    let records = CLAUDE
        .lines()
        .skip(1)
        .map(|line| format!("{line}\n"))
        .collect::<String>();
    append(&path, &records);
    let next = claude(&root.path, &path, Some(&first), NOW + 100).unwrap();
    // Independently summed from the redacted fixture's 15 new message IDs;
    // cache-read is included in input, and not added to the total twice.
    assert_eq!(
        next.value.counts(),
        Counts {
            input: 5_415_987,
            output: 5_609,
            cached: 5_405_674,
        }
    );
    assert_eq!(next.value.sequence, 2);
    assert_eq!(next.value.epoch, first.value.epoch);
    assert!(next.value.complete && !next.value.gap);
    assert_eq!(
        claude(&root.path, &path, Some(&next), NOW + 200),
        Some(next)
    );
}

#[test]
fn a_content_block_group_straddling_reads_is_absorbed_exactly_once() {
    let (root, path, first) = claude_file();
    let duplicate = CLAUDE.lines().nth(1).unwrap();
    append(&path, &format!("{duplicate}\n"));
    let second = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let expected = claude_message(duplicate).unwrap().unwrap().counts;
    assert_eq!(second.value.counts(), expected);
    append(&path, &format!("{}\n", CLAUDE.lines().nth(2).unwrap()));
    let third = claude(&root.path, &path, Some(&second), NOW + 2).unwrap();
    assert_eq!(third.value.counts(), expected);
    assert_eq!(
        third.value.sequence, 3,
        "new source evidence, zero token delta"
    );
}

#[test]
fn unfinished_records_wait_for_the_newline_without_losing_or_counting_fragments() {
    let (root, path, first) = claude_file();
    let record = CLAUDE.lines().nth(1).unwrap();
    let split = record.len() / 2;
    append(&path, &record[..split]);
    let pending = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert!(!pending.value.complete && !pending.value.gap);
    assert_eq!(pending.value.counts(), Counts::default());
    assert_eq!(
        pending.cursor.as_ref().unwrap().offset,
        first.cursor.as_ref().unwrap().offset
    );
    assert_eq!(
        claude(&root.path, &path, Some(&pending), NOW + 2),
        Some(pending.clone())
    );
    append(&path, &format!("{}\n", &record[split..]));
    let next = claude(&root.path, &path, Some(&pending), NOW + 3).unwrap();
    assert_eq!(
        next.value.counts(),
        claude_message(record).unwrap().unwrap().counts
    );
    assert!(next.value.complete && !next.value.gap);
}

#[test]
fn source_shrink_replacement_and_scan_overflow_start_at_eof_with_a_gap() {
    for change in ["shrink", "replace", "overflow"] {
        let (root, path, first) = claude_file();
        match change {
            "shrink" => fs::write(&path, "").unwrap(),
            "replace" => {
                let replacement = path.with_extension("replacement");
                fs::write(&replacement, CLAUDE).unwrap();
                fs::rename(replacement, &path).unwrap();
            }
            _ => append(&path, &"x".repeat(transcript::TAIL_LIMIT as usize + 1)),
        }
        let gap = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_ne!(gap.value.epoch, first.value.epoch, "{change}");
        assert!(gap.value.gap && !gap.value.complete);
        assert_eq!(gap.value.counts(), Counts::default());
        assert_eq!(
            gap.cursor.as_ref().unwrap().offset,
            fs::metadata(&path).unwrap().len()
        );
        // Historical records are not replayed on an identical retry.
        let retried = claude(&root.path, &path, Some(&gap), NOW + 2).unwrap();
        assert_eq!(retried.value.counts(), Counts::default(), "{change}");
        append(&path, &format!("\n{}\n", CLAUDE.lines().nth(3).unwrap()));
        let recovered = claude(&root.path, &path, Some(&retried), NOW + 3).unwrap();
        assert_eq!(recovered.value.epoch, gap.value.epoch);
        assert!(recovered.value.complete && !recovered.value.gap);
    }
}

/// A read caught up at a line end has observed everything the source holds:
/// after a gap it is a complete zero observation, so an idle agent is observed,
/// not unknown (#5122). Once complete, an unchanged source writes nothing.
#[test]
fn a_caught_up_read_after_a_gap_is_a_complete_zero_observation() {
    for change in ["shrink", "replace"] {
        let (root, path, first) = claude_file();
        match change {
            "shrink" => fs::write(&path, "").unwrap(),
            _ => {
                let replacement = path.with_extension("replacement");
                fs::write(&replacement, CLAUDE).unwrap();
                fs::rename(replacement, &path).unwrap();
            }
        }
        let gap = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert!(gap.value.gap && !gap.value.complete, "{change}");
        let idle = claude(&root.path, &path, Some(&gap), NOW + 2).unwrap();
        assert!(idle.value.complete && !idle.value.gap, "{change}");
        assert_eq!(idle.value.epoch, gap.value.epoch);
        assert_eq!(idle.value.sequence, gap.value.sequence + 1);
        assert_eq!(idle.value.observed_at_ms, NOW + 2);
        assert_eq!(idle.value.counts(), Counts::default());
        assert_eq!(idle.value.delta_by_model, Some(Vec::new()));
        assert_eq!(idle.cursor, gap.cursor);
        assert_eq!(claude(&root.path, &path, Some(&idle), NOW + 3), Some(idle));
    }
    // Without a line end the source may still hold an unfinished record.
    let (root, path, first) = claude_file();
    append(&path, &"x".repeat(transcript::TAIL_LIMIT as usize + 1));
    let gap = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert!(gap.value.gap && !gap.value.complete);
    assert_eq!(claude(&root.path, &path, Some(&gap), NOW + 2), Some(gap));
}

#[test]
fn malformed_or_divergent_main_records_gap_while_sidechains_are_skipped() {
    for change in [
        "sidechain",
        "synthetic",
        "divergent",
        "request",
        "negative",
        "malformed",
    ] {
        let (root, path, first) = claude_file();
        let mut record: Value = serde_json::from_str(CLAUDE.lines().next().unwrap()).unwrap();
        let skipped = match change {
            "sidechain" => {
                record["isSidechain"] = true.into();
                true
            }
            "synthetic" => {
                record["message"]["model"] = "<synthetic>".into();
                true
            }
            "divergent" => {
                record["message"]["usage"]["output_tokens"] = 9.into();
                false
            }
            "request" => {
                record["requestId"] = "different".into();
                false
            }
            "negative" => {
                record["message"]["usage"]["input_tokens"] = (-1).into();
                false
            }
            _ => false,
        };
        let line = if change == "malformed" {
            "{not json}".to_owned()
        } else {
            record.to_string()
        };
        append(&path, &format!("{line}\n"));
        let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(next.value.counts(), Counts::default());
        assert_eq!(next.value.gap, !skipped, "{change}");
    }
}

#[test]
fn the_approved_noncontiguous_repeat_limitation_is_explicit() {
    let (root, path, first) = claude_file();
    let second = CLAUDE.lines().nth(1).unwrap();
    let old = CLAUDE.lines().next().unwrap();
    append(&path, &format!("{second}\n{old}\n"));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let expected = claude_message(second)
        .unwrap()
        .unwrap()
        .counts
        .add(claude_message(old).unwrap().unwrap().counts)
        .unwrap();
    assert_eq!(next.value.counts(), expected);
}

#[test]
fn recorded_codex_cumulative_totals_include_cache_and_reasoning_once() {
    let root = TestDirectory::new();
    let path = root.path.join("rollout.jsonl");
    fs::write(&path, CODEX).unwrap();
    let state = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(
        state.value.counts(),
        Counts {
            input: 2_674_657_871,
            output: 6_910_968,
            cached: 2_624_251_008
        }
    );
    assert_eq!(
        state.value.input_tokens + state.value.output_tokens,
        2_681_568_839
    );
    assert_eq!(
        codex(&root.path, &path, Some(&state), NOW + 1),
        Some(state.clone())
    );
    let mut next: Value = serde_json::from_str(CODEX).unwrap();
    next["payload"]["info"]["total_token_usage"]["output_tokens"] = 6_910_978.into();
    next["payload"]["info"]["total_token_usage"]["total_tokens"] = 2_681_568_849u64.into();
    append(&path, &format!("{}\n", next));
    let updated = codex(&root.path, &path, Some(&state), NOW + 2).unwrap();
    assert_eq!(updated.value.output_tokens - state.value.output_tokens, 10);
    assert_eq!(updated.value.sequence, 2);
    assert_eq!(updated.value.epoch, state.value.epoch);
}

#[test]
fn codex_partial_lines_wait_and_invalid_newest_events_do_not_reuse_old_totals() {
    let root = TestDirectory::new();
    let path = root.path.join("rollout.jsonl");
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    let mut event: Value = serde_json::from_str(CODEX).unwrap();
    event["payload"]["info"]["total_token_usage"]["output_tokens"] = 6_910_978.into();
    event["payload"]["info"]["total_token_usage"]["total_tokens"] = 2_681_568_849u64.into();
    append(&path, &event.to_string());
    let pending = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(pending.value.counts(), first.value.counts());
    assert!(!pending.value.complete && !pending.value.gap);
    assert_eq!(
        codex(&root.path, &path, Some(&pending), NOW + 2),
        Some(pending.clone())
    );
    append(&path, "\n");
    let next = codex(&root.path, &path, Some(&pending), NOW + 3).unwrap();
    assert!(next.value.complete && !next.value.gap);
    assert_eq!(next.value.output_tokens - first.value.output_tokens, 10);
    event["payload"]["info"]["total_token_usage"]["total_tokens"] = 1.into();
    append(&path, &format!("{}\n", event));
    assert!(codex(&root.path, &path, Some(&next), NOW + 4).is_none());
    fs::write(&path, format!("{CODEX}{{broken}}\n")).unwrap();
    assert!(codex(&root.path, &path, Some(&next), NOW + 5).is_none());
    fs::write(&path, [CODEX.as_bytes(), &[0xff, b'\n']].concat()).unwrap();
    assert!(codex(&root.path, &path, Some(&next), NOW + 6).is_none());
}

#[test]
fn codex_regression_and_file_replacement_are_new_baselines_not_negative_rates() {
    for replacement in [false, true] {
        let root = TestDirectory::new();
        let path = root.path.join("rollout.jsonl");
        fs::write(&path, CODEX).unwrap();
        let first = codex(&root.path, &path, None, NOW).unwrap();
        if replacement {
            let new = root.path.join("new.jsonl");
            fs::write(&new, CODEX).unwrap();
            fs::rename(new, &path).unwrap();
        } else {
            let mut event: Value = serde_json::from_str(CODEX).unwrap();
            event["payload"]["info"]["total_token_usage"] = json!({"input_tokens": 10, "output_tokens": 2, "cached_input_tokens": 5, "total_tokens": 12});
            append(&path, &format!("{}\n", event));
        }
        let next = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_ne!(next.value.epoch, first.value.epoch);
        assert!(next.value.gap && !next.value.complete);
    }
}

/// The Codex reader takes the same caught-up rule as the appended reader: an
/// unchanged, complete read after a gap is a complete zero observation, and
/// an unchanged complete one writes nothing (#5122).
#[test]
fn a_caught_up_codex_read_after_a_gap_is_a_complete_zero_observation() {
    let root = TestDirectory::new();
    let path = root.path.join("rollout.jsonl");
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    let new = root.path.join("new.jsonl");
    fs::write(&new, CODEX).unwrap();
    fs::rename(new, &path).unwrap();
    let gap = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert!(
        gap.value.gap && !gap.value.complete,
        "a replaced rollout is a gap"
    );
    let idle = codex(&root.path, &path, Some(&gap), NOW + 2).unwrap();
    assert!(idle.value.complete && !idle.value.gap);
    assert_eq!(idle.value.epoch, gap.value.epoch);
    assert_eq!(idle.value.sequence, gap.value.sequence + 1);
    assert_eq!(idle.value.observed_at_ms, NOW + 2);
    assert_eq!(idle.value.counts(), gap.value.counts());
    assert_eq!(idle.value.delta_by_model, Some(Vec::new()));
    assert_eq!(idle.cursor, gap.cursor);
    assert_eq!(
        codex(&root.path, &path, Some(&idle), NOW + 3),
        Some(idle.clone())
    );
    let mut event: Value = serde_json::from_str(CODEX).unwrap();
    event["payload"]["info"]["total_token_usage"]["output_tokens"] = 6_910_978.into();
    event["payload"]["info"]["total_token_usage"]["total_tokens"] = 2_681_568_849u64.into();
    append(&path, &format!("{event}\n"));
    let grown = codex(&root.path, &path, Some(&idle), NOW + 4).unwrap();
    assert!(grown.value.complete && !grown.value.gap);
    assert_eq!(grown.value.epoch, idle.value.epoch);
    assert_eq!(grown.value.output_tokens - idle.value.output_tokens, 10);
    // A replacement that ends in an unfinished line is not caught up: the gap stays.
    let new = root.path.join("new.jsonl");
    fs::write(&new, format!("{CODEX}{event}")).unwrap();
    fs::rename(new, &path).unwrap();
    let pending = codex(&root.path, &path, Some(&grown), NOW + 5).unwrap();
    assert!(pending.value.gap && !pending.value.complete);
    assert_eq!(
        codex(&root.path, &path, Some(&pending), NOW + 6),
        Some(pending)
    );
}

#[test]
fn invalid_totals_and_clock_rollback_are_unavailable() {
    let root = TestDirectory::new();
    let path = root.path.join("rollout.jsonl");
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    assert!(codex(&root.path, &path, Some(&first), NOW - 1).is_none());
    for usage in [
        json!({"input_tokens": 1, "output_tokens": 1, "cached_input_tokens": 2, "total_tokens": 2}),
        json!({"input_tokens": 1, "output_tokens": 1, "cached_input_tokens": 0, "total_tokens": 3}),
        json!({"input_tokens": tmt_core::limits::MAX_JS_SAFE_INTEGER, "output_tokens": 1, "cached_input_tokens": 0, "total_tokens": tmt_core::limits::MAX_JS_SAFE_INTEGER + 1}),
    ] {
        let mut event: Value = serde_json::from_str(CODEX).unwrap();
        event["payload"]["info"]["total_token_usage"] = usage;
        fs::write(&path, event.to_string()).unwrap();
        assert!(codex(&root.path, &path, None, NOW).is_none());
    }
    let (root, path, first) = claude_file();
    assert!(claude(&root.path, &path, Some(&first), NOW - 1).is_none());
}

#[test]
fn cursor_data_is_private_and_consumption_documents_are_validated() {
    let (_, _, state) = claude_file();
    let public = state.value.document();
    assert_eq!(public.as_object().unwrap().len(), 11);
    assert!(public.get("cursor").is_none());
    assert_eq!(State::read(&state.document()), Some(state.clone()));
    for pointer in ["/value/sequence", "/value/observedAtMs"] {
        let mut bad = state.document();
        *bad.pointer_mut(pointer).unwrap() = 0.into();
        assert!(State::read(&bad).is_none());
    }
    let mut bad = state.document();
    bad["cursor"]["last"] = "not a hash".into();
    assert!(State::read(&bad).is_none());
}

#[test]
fn consumption_round_trips_with_activity_within_four_kib_cap() {
    use crate::runtime::driver_state;
    use tmt_core::{
        binding::session::{DriverState, ProviderSessionId, activity::Event},
        endpoint::ProcessIncarnation,
    };
    for wide in [false, true] {
        let (_, _, mut consumption) = claude_file();
        let width = if wide { 128 } else { 1 };
        let session = ProviderSessionId::new(&"s".repeat(width)).unwrap();
        let process = ProcessIncarnation::new(42, &"p".repeat(width)).unwrap();
        let event = Event {
            kind: tmt_core::binding::session::activity::EventKind::TurnStarted,
            turn: Some(ProviderSessionId::new(&"t".repeat(width)).unwrap()),
        };
        let usage = driver_state::Usage::new(100, None, NOW).unwrap();
        let old = legacy_start(&"m".repeat(width), Some(usage));
        let active =
            driver_state::after_activity(Some(&old), &session, &process, &event, None, NOW)
                .unwrap();
        assert!(!consumption.value.gap && consumption.value.complete);
        let next =
            driver_state::after_observation(Some(usage), Some(consumption.clone()), Some(&active))
                .unwrap();
        consumption.value.gap = true;
        consumption.value.complete = false;
        assert!(next.document().len() <= DriverState::MAXIMUM_BYTES);
        assert_eq!(driver_state::state_usage(&next), Some(usage));
        assert_eq!(
            driver_state::state_activity(&next),
            driver_state::state_activity(&active)
        );
        assert_eq!(next.version(), driver_state::CONSUMPTION_STATE_VERSION);
        assert_eq!(active.version(), driver_state::ACTIVITY_STATE_VERSION);
        assert!(
            consumption.value.gap && !consumption.value.complete,
            "legacy v3 starts a new measurement with a gap"
        );
        assert_eq!(driver_state::state_consumption(&next), Some(consumption));
        let stop = Event {
            kind: tmt_core::binding::session::activity::EventKind::TurnEnded,
            turn: event.turn.clone(),
        };
        let ended =
            driver_state::after_activity(Some(&next), &session, &process, &stop, None, NOW + 1)
                .unwrap();
        assert_eq!(
            driver_state::state_consumption(&ended),
            driver_state::state_consumption(&next)
        );
        let restarted = driver_state::after_start(None, None, Some(&ended), NOW + 2).unwrap();
        assert!(driver_state::state_consumption(&restarted).is_none());
        assert_eq!(restarted.version(), driver_state::MODEL_STATE_VERSION);
        // Only a compaction keeps the counter: its source continues (#5122).
        let compacted = driver_state::after_compaction(None, Some(&ended), NOW + 2).unwrap();
        assert_eq!(
            driver_state::state_consumption(&compacted),
            driver_state::state_consumption(&ended)
        );
    }
}

#[test]
fn legacy_missing_ids_are_context_only_and_the_scanner_shares_path_safety() {
    let root = TestDirectory::new();
    let outside = TestDirectory::new();
    let path = root.path.join("legacy.jsonl");
    fs::write(
        &path,
        include_str!("../fixtures/claude-assistant-usage.jsonl"),
    )
    .unwrap();
    assert!(claude(&root.path, &path, None, NOW).is_none());
    let foreign = outside.path.join("other.jsonl");
    fs::write(&foreign, CLAUDE).unwrap();
    assert!(claude(&root.path, &foreign, None, NOW).is_none());
    let link = root.path.join("link.jsonl");
    std::os::unix::fs::symlink(&foreign, &link).unwrap();
    assert!(claude(&root.path, &link, None, NOW).is_none());
    let fifo = root.path.join("fifo.jsonl");
    nix::unistd::mkfifo(&fifo, nix::sys::stat::Mode::S_IRWXU).unwrap();
    assert!(claude(&root.path, &fifo, None, NOW).is_none());
}

#[test]
fn bounded_appends_deduplicate_across_buffer_boundaries() {
    let (root, path, first) = claude_file();
    let foreign = format!(
        "{{\"type\":\"user\",\"text\":\"{}\"}}\n",
        "x".repeat(13_000)
    );
    for _ in 0..60 {
        append(&path, &foreign);
    }
    let mut record: Value = serde_json::from_str(CLAUDE.lines().nth(1).unwrap()).unwrap();
    record["message"]["content"] = "x".repeat(9_000).into();
    append(&path, &format!("{record}\n{record}\n"));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(
        next.value.counts(),
        claude_message(&record.to_string()).unwrap().unwrap().counts
    );
    assert_eq!(next.value.epoch, first.value.epoch);
    assert!(next.value.complete && !next.value.gap);
    assert_eq!(
        next.cursor.unwrap().offset,
        fs::metadata(path).unwrap().len()
    );
}

#[test]
fn prefilter_preserves_escaped_keys_missing_usage_and_malformed_foreign_evidence() {
    let record = CLAUDE.lines().nth(1).unwrap();
    for line in [
        record.replace("\"usage\"", "\"\\u0075sage\""),
        record.replace("assistant", "\\u0061ssistant"),
        "{\"type\":\"user\",\"text\":\"large tool output\"}".into(),
        "{\"type\":\"assistant\",\"message\":{}}".into(),
        "{\"type\":\"user\", broken}".into(),
        format!("{}0{}", "[".repeat(128), "]".repeat(128)),
    ] {
        // The old full-Value path is the independent acceptance oracle.
        let reference = serde_json::from_str::<Value>(&line);
        let valid = reference
            .as_ref()
            .is_ok_and(|v| v["type"] != "assistant" || v["message"]["usage"].is_object());
        let (root, path, first) = claude_file();
        append(&path, &format!("{line}\n"));
        let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(next.value.gap, !valid, "{line}");
        if valid && reference.unwrap()["type"] == "assistant" {
            assert_eq!(
                next.value.counts(),
                claude_message(record).unwrap().unwrap().counts
            );
        }
    }
}

#[test]
fn deadline_before_validation_keeps_the_cursor_and_can_retry_without_new_bytes() {
    for expire_at in [0, 1, 2] {
        let (root, path, first) = claude_file();
        let record = CLAUDE.lines().nth(1).unwrap();
        append(&path, &format!("{record}\n"));
        let mut checks = 0;
        let pending = claude_until(&root.path, &path, Some(&first), NOW + 1, || {
            let expired = checks >= expire_at;
            checks += 1;
            expired
        })
        .unwrap();
        assert!(!pending.value.gap && !pending.value.complete);
        assert_eq!(pending.value.epoch, first.value.epoch);
        assert_eq!(pending.value.counts(), first.value.counts());
        assert_eq!(pending.cursor, first.cursor, "buffered is not validated");
        assert_eq!(pending.value.sequence, first.value.sequence + 1);
        assert_eq!(
            claude_until(&root.path, &path, Some(&pending), NOW + 2, || true),
            Some(pending.clone())
        );
        let complete = claude(&root.path, &path, Some(&pending), NOW + 3).unwrap();
        assert!(complete.value.complete && !complete.value.gap);
        assert_eq!(complete.value.epoch, first.value.epoch);
        assert_eq!(
            complete.value.counts(),
            claude_message(record).unwrap().unwrap().counts
        );
    }
}

#[test]
fn deadline_progress_catches_up_across_stops_without_recounting_a_message_group() {
    let (root, path, first) = claude_file();
    let records: Vec<_> = CLAUDE.lines().skip(1).take(3).collect();
    for record in &records {
        append(&path, &format!("{record}\n"));
    }
    let group = claude_message(records[0]).unwrap().unwrap();
    assert_eq!(group.id, claude_message(records[1]).unwrap().unwrap().id);
    let last = claude_message(records[2]).unwrap().unwrap();
    assert_ne!(group.id, last.id);
    let totals = [
        group.counts,
        group.counts,
        group.counts.add(last.counts).unwrap(),
    ];
    let mut state = first.clone();
    let mut offset = first.cursor.as_ref().unwrap().offset;
    for (index, record) in records.iter().enumerate() {
        // Permit one short record's read and validation, then expire before
        // the next record. Completed captured EOF needs no further work.
        let mut checks = 0;
        let next = claude_until(
            &root.path,
            &path,
            Some(&state),
            NOW + index as u64 + 1,
            || {
                checks += 1;
                checks > 3
            },
        )
        .unwrap();
        offset += record.len() as u64 + 1;
        assert_eq!(next.cursor.as_ref().unwrap().offset, offset);
        assert_eq!(next.value.counts(), totals[index]);
        assert_eq!(next.value.epoch, first.value.epoch);
        assert_eq!(next.value.sequence, state.value.sequence + 1);
        assert!(!next.value.gap);
        assert_eq!(next.value.complete, index == 2);
        state = next;
    }
    assert_eq!(offset, fs::metadata(&path).unwrap().len());
    assert_eq!(
        claude(&root.path, &path, Some(&state), NOW + 4),
        Some(state)
    );
}

#[test]
fn streaming_keeps_the_captured_descriptor_and_end() {
    let (root, path, first) = claude_file();
    let record = CLAUDE.lines().nth(1).unwrap();
    append(&path, &format!("{record}\n"));
    let end = fs::metadata(&path).unwrap().len();
    let mut changed = false;
    let next = claude_until(&root.path, &path, Some(&first), NOW + 1, || {
        if !changed {
            append(&path, CLAUDE);
            let replacement = path.with_extension("replacement");
            fs::write(&replacement, CLAUDE).unwrap();
            fs::rename(replacement, &path).unwrap();
            changed = true;
        }
        false
    })
    .unwrap();
    assert_eq!(next.cursor.unwrap().offset, end);
    assert_eq!(
        next.value.counts(),
        claude_message(record).unwrap().unwrap().counts
    );
    assert!(next.value.complete && !next.value.gap);
}

#[test]
#[ignore = "manual synthetic scan timing; run under /usr/bin/time -l for peak RSS"]
fn streaming_scan_measurement() {
    let mib: usize = std::env::var("TMT_SCAN_MIB").unwrap().parse().unwrap();
    let mix = std::env::var("TMT_SCAN_MIX").unwrap();
    let (root, path, first) = claude_file();
    if mib == 0 {
        println!("baseline: fixture and initial cursor only");
        return;
    }
    let candidate = format!("{}\n", CLAUDE.lines().nth(1).unwrap());
    let foreign = format!(
        "{{\"type\":\"user\",\"text\":\"{}\"}}\n",
        "x".repeat(if mix == "long" { 900_000 } else { 8_000 })
    );
    let line = if mix == "usage" { &candidate } else { &foreign };
    let mut file = fs::OpenOptions::new().append(true).open(&path).unwrap();
    let mut remaining = mib * 1024 * 1024 - candidate.len();
    while remaining >= line.len() {
        file.write_all(line.as_bytes()).unwrap();
        remaining -= line.len();
    }
    file.write_all(" ".repeat(remaining.saturating_sub(1)).as_bytes())
        .unwrap();
    if remaining > 0 {
        file.write_all(b"\n").unwrap();
    }
    file.write_all(candidate.as_bytes()).unwrap();
    drop(file);
    let start = Instant::now();
    let next = super::claude(
        &root.path,
        &path,
        Some(&first),
        NOW + 1,
        start + std::time::Duration::from_secs(1),
    )
    .unwrap();
    println!(
        "mib={mib} mix={mix} scan_us={} gap={} complete={}",
        start.elapsed().as_micros(),
        next.value.gap,
        next.value.complete
    );
    let offset = next.cursor.unwrap().offset;
    let end = fs::metadata(path).unwrap().len();
    if mib > 1 {
        assert!(next.value.gap && !next.value.complete);
        assert_ne!(next.value.epoch, first.value.epoch);
        assert_eq!(offset, end);
        return;
    }
    assert!(!next.value.gap);
    assert_eq!(next.value.epoch, first.value.epoch);
    assert!(offset <= end);
    if next.value.complete {
        assert_eq!(offset, end);
        assert_eq!(
            next.value.counts(),
            claude_message(&candidate).unwrap().unwrap().counts
        );
    } else {
        assert!(offset < end, "deadline retains a checkpoint before EOF");
    }
}

#[test]
fn a_record_at_the_cap_counts_but_one_extra_byte_starts_a_gap() {
    for extra in [0, 1] {
        let (root, path, first) = claude_file();
        let record = CLAUDE.lines().nth(1).unwrap();
        let padding = " ".repeat(transcript::TAIL_LIMIT as usize - record.len() - 1 + extra);
        append(&path, &format!("{record}{padding}\n"));
        let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(next.value.gap, extra == 1);
        assert_eq!(next.value.complete, extra == 0);
        assert_eq!(next.value.epoch == first.value.epoch, extra == 0);
        assert_eq!(
            next.cursor.unwrap().offset,
            fs::metadata(path).unwrap().len()
        );
        assert_eq!(
            next.value.counts(),
            if extra == 0 {
                claude_message(record).unwrap().unwrap().counts
            } else {
                Counts::default()
            }
        );
    }
}

#[test]
fn backlog_outside_tail_rebaselines_at_eof_without_catchup() {
    let (root, path, first) = claude_file();
    append(
        &path,
        &format!("{}\n", " ".repeat(transcript::TAIL_LIMIT as usize)),
    );
    append(&path, CLAUDE);
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_ne!(next.value.epoch, first.value.epoch);
    assert!(next.value.gap && !next.value.complete);
    assert_eq!(next.value.input_tokens, 0);
    assert_eq!(
        next.cursor.as_ref().unwrap().offset,
        fs::metadata(path).unwrap().len()
    );
}

#[test]
fn foreign_only_initial_transcripts_count_the_first_assistant_append() {
    let root = TestDirectory::new();
    let path = root.path.join("first-agy-turn.jsonl");
    let user = json!({"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE"});
    fs::write(&path, format!("{user}\n")).unwrap();
    let first = super::agy(
        &root.path,
        &path,
        None,
        NOW,
        Instant::now() + std::time::Duration::from_secs(2),
    )
    .expect("a foreign-only transcript must establish the pre-turn baseline");
    assert_eq!(first.value.counts(), Counts::default());
    assert!(first.value.complete && !first.value.gap);
    let cursor = first.cursor.as_ref().unwrap();
    assert_eq!(cursor.offset, fs::metadata(&path).unwrap().len());
    assert!(cursor.last.is_none() && cursor.counts.is_none());
    let response = json!({"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":1200,"cache_read_tokens":300,"output_tokens":45,"model":"gemini-4-argon"});
    append(&path, &format!("{response}\n"));
    let next = super::agy(
        &root.path,
        &path,
        Some(&first),
        NOW + 1,
        Instant::now() + std::time::Duration::from_secs(2),
    )
    .unwrap();
    assert_eq!(
        next.value.counts(),
        Counts {
            input: 1500,
            output: 45,
            cached: 300
        }
    );
    assert_eq!(next.value.epoch, first.value.epoch);
    assert_eq!(
        super::agy(
            &root.path,
            &path,
            Some(&next),
            NOW + 2,
            Instant::now() + std::time::Duration::from_secs(2)
        ),
        Some(next)
    );

    // The shared cursor owner must also keep Claude's first user record from
    // suppressing its first completed assistant group.
    let path = root.path.join("first-claude-turn.jsonl");
    fs::write(
        &path,
        "{\"type\":\"user\",\"message\":{\"role\":\"user\"}}\n",
    )
    .unwrap();
    let first = claude(&root.path, &path, None, NOW).expect("Claude foreign-only baseline");
    assert_eq!(first.value.counts(), Counts::default());
    assert!(first.cursor.as_ref().unwrap().last.is_none());
    let response = CLAUDE.lines().nth(1).unwrap();
    append(&path, &format!("{response}\n"));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(
        next.value.counts(),
        claude_message(response).unwrap().unwrap().counts
    );
}

#[test]
fn invalid_initial_assistant_evidence_never_becomes_a_complete_foreign_baseline() {
    let root = TestDirectory::new();
    let path = root.path.join("invalid-first-turn.jsonl");
    for content in [
        "{\"type\":\"USER_INPUT\"}\n{broken}\n",
        "{\"type\":\"PLANNER_RESPONSE\",\"source\":\"MODEL\",\"status\":\"DONE\",\"input_tokens\":\"bad\"}\n",
        "{\"type\":\"USER_INPUT\"}",
    ] {
        fs::write(&path, content).unwrap();
        let initial = super::agy(
            &root.path,
            &path,
            None,
            NOW,
            Instant::now() + std::time::Duration::from_secs(2),
        );
        assert!(
            initial.is_none_or(|state| !state.value.complete || state.value.gap),
            "{content}"
        );
    }
}

#[test]
fn empty_source_baseline_counts_first_append_before_stop() {
    let root = TestDirectory::new();
    let path = root.path.join("empty.jsonl");
    fs::write(&path, "").unwrap();
    let first = claude(&root.path, &path, None, NOW).unwrap();
    assert_eq!(first.value.input_tokens, 0);
    append(&path, CLAUDE.lines().nth(1).unwrap());
    append(&path, "\n");
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert!(next.value.input_tokens > 0 && next.value.output_tokens > 0);
    let stop = claude(&root.path, &path, Some(&next), NOW + 2).unwrap();
    assert_eq!(stop, next);
}

fn claude_usage(id: &str, model: Value, write: Value) -> String {
    let mut entry: Value = serde_json::from_str(CLAUDE.lines().next().unwrap()).unwrap();
    entry["message"]["id"] = json!(id);
    entry["message"]["model"] = model;
    entry["message"]["usage"] =
        json!({"input_tokens":2,"cache_read_input_tokens":5,"output_tokens":7});
    if !write.is_null() {
        entry["message"]["usage"]["cache_creation_input_tokens"] = write;
    }
    format!("{entry}\n")
}

#[test]
fn claude_records_each_requests_model_without_changing_legacy_totals() {
    let root = TestDirectory::new();
    let path = root.path.join("models.jsonl");
    fs::write(&path, "").unwrap();
    let first = claude(&root.path, &path, None, NOW).unwrap();
    append(&path, &claude_usage("a", json!("model-a"), json!(3)));
    append(&path, &claude_usage("b", json!("model-b"), json!(6)));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(
        next.value.counts(),
        Counts {
            input: 23,
            output: 14,
            cached: 10
        }
    );
    assert_eq!(next.value.cache_write_tokens, Some(9));
    assert_eq!(next.value.model_id.as_deref(), Some("model-b"));
    let rows = next.value.delta_by_model.as_ref().unwrap();
    assert_eq!(rows.len(), 2);
    assert_eq!(
        (
            rows[0].model_id.as_str(),
            rows[0].input_tokens,
            rows[0].cache_write_tokens
        ),
        ("model-a", 10, Some(3))
    );
    assert_eq!(
        (
            rows[1].model_id.as_str(),
            rows[1].input_tokens,
            rows[1].cache_write_tokens
        ),
        ("model-b", 13, Some(6))
    );
    assert_eq!(claude(&root.path, &path, Some(&next), NOW + 2), Some(next));
}

/// Claude splits its cache writes by retention (#7008): the one-hour part rides on the
/// model row and survives the cursor, and an unsplit or impossible split counts none.
#[test]
fn claude_one_hour_cache_writes_are_kept_per_model_and_survive_the_cursor() {
    let root = TestDirectory::new();
    let path = root.path.join("ttl.jsonl");
    fs::write(&path, "").unwrap();
    let first = claude(&root.path, &path, None, NOW).unwrap();
    let split = |id: &str, model: &str, write: u64, long: u64| {
        let mut entry: Value =
            serde_json::from_str(&claude_usage(id, json!(model), json!(write))).unwrap();
        entry["message"]["usage"]["cache_creation"] = json!({"ephemeral_5m_input_tokens": write.saturating_sub(long), "ephemeral_1h_input_tokens": long});
        format!("{entry}\n")
    };
    append(&path, &split("a", "model-a", 10, 8));
    append(&path, &claude_usage("b", json!("model-a"), json!(4)));
    append(&path, &split("c", "model-b", 6, 99));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let rows = next.value.delta_by_model.as_ref().unwrap();
    let of = |row: &ModelUsage| {
        (
            row.model_id.clone(),
            row.cache_write_tokens,
            row.cache_write_1h_tokens,
        )
    };
    assert_eq!(of(&rows[0]), ("model-a".into(), Some(14), 8));
    assert_eq!(of(&rows[1]), ("model-b".into(), Some(6), 0));
    assert_eq!(State::read(&next.document()), Some(next.clone()));
    assert_eq!(
        next.document()["value"]["deltaByModel"][1]
            .as_array()
            .unwrap()
            .len(),
        5
    );
    assert_eq!(claude(&root.path, &path, Some(&next), NOW + 2), Some(next));
}

#[test]
fn missing_or_unknown_claude_attribution_keeps_totals_but_never_invents_zero() {
    for model in [Value::Null, json!("bad model"), json!({"changed":"shape"})] {
        let root = TestDirectory::new();
        let path = root.path.join("unknown.jsonl");
        fs::write(&path, "").unwrap();
        let first = claude(&root.path, &path, None, NOW).unwrap();
        append(&path, &claude_usage("a", model, Value::Null));
        let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(
            next.value.counts(),
            Counts {
                input: 7,
                output: 7,
                cached: 5
            }
        );
        assert_eq!(next.value.cache_write_tokens, None);
        assert_eq!(next.value.model_id, None);
        assert_eq!(next.value.delta_by_model, None);
        assert!(next.value.valid());
        assert!(next.value.complete && !next.value.gap);
    }
}

fn codex_usage(input: u64, output: u64, cached: u64, write: Value) -> String {
    let mut entry: Value = serde_json::from_str(CODEX).unwrap();
    entry["payload"]["info"]["total_token_usage"] = json!({"input_tokens":input,"output_tokens":output,"cached_input_tokens":cached,"total_tokens":input+output});
    if !write.is_null() {
        entry["payload"]["info"]["total_token_usage"]["cache_write_input_tokens"] = write;
    }
    format!("{entry}\n")
}
fn turn(model: Value) -> String {
    // TurnContextItem.model from the pinned official Codex 0.160.0 wire shape.
    format!(
        "{}\n",
        json!({"type":"turn_context","payload":{"model":model}})
    )
}

#[test]
fn codex_attributes_cumulative_increments_to_each_turn_not_the_latest_launch_model() {
    let root = TestDirectory::new();
    let path = root.path.join("models.jsonl");
    fs::write(
        &path,
        format!(
            "{}{}",
            turn(json!("model-a")),
            codex_usage(100, 20, 50, json!(10))
        ),
    )
    .unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(first.value.cache_write_tokens, Some(10));
    assert_eq!(first.value.model_id.as_deref(), Some("model-a"));
    assert_eq!(
        first.value.delta_by_model, None,
        "historical attribution is not replayed"
    );
    append(&path, &codex_usage(150, 30, 70, json!(20)));
    append(&path, &turn(json!("model-b")));
    append(&path, &codex_usage(200, 40, 90, json!(40)));
    append(&path, &turn(json!("future-model")));
    let next = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(
        next.value.counts(),
        Counts {
            input: 200,
            output: 40,
            cached: 90
        }
    );
    assert_eq!(next.value.cache_write_tokens, Some(40));
    assert_eq!(next.value.model_id.as_deref(), Some("model-b"));
    let rows = next.value.delta_by_model.as_ref().unwrap();
    assert_eq!(rows.len(), 2);
    assert_eq!(
        (
            rows[0].model_id.as_str(),
            rows[0].input_tokens,
            rows[0].cache_write_tokens
        ),
        ("model-a", 50, Some(10))
    );
    assert_eq!(
        (
            rows[1].model_id.as_str(),
            rows[1].input_tokens,
            rows[1].cache_write_tokens
        ),
        ("model-b", 50, Some(20))
    );
    assert_eq!(codex(&root.path, &path, Some(&next), NOW + 2), Some(next));
}

#[test]
fn codex_unknown_model_or_cache_write_shapes_are_optional_not_counter_failure() {
    for model in [Value::Null, json!("bad model"), json!({"model":"changed"})] {
        let root = TestDirectory::new();
        let path = root.path.join("unknown.jsonl");
        fs::write(&path, codex_usage(100, 20, 50, Value::Null)).unwrap();
        let first = codex(&root.path, &path, None, NOW).unwrap();
        append(&path, &turn(model));
        append(&path, &codex_usage(110, 25, 55, json!("unknown")));
        let next = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(
            next.value.counts(),
            Counts {
                input: 110,
                output: 25,
                cached: 55
            }
        );
        assert_eq!(next.value.cache_write_tokens, None);
        assert_eq!(next.value.model_id, None);
        assert_eq!(next.value.delta_by_model, None);
        assert!(next.value.complete && !next.value.gap);
    }
}

#[test]
fn bounded_attribution_round_trips_compactly_without_evicting_legacy_counter() {
    use crate::runtime::driver_state;
    let (root, path, first) = claude_file();
    append(&path, &claude_usage("a", json!("model-a"), json!(3)));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let encoded = driver_state::after_observation(None, Some(next.clone()), None).unwrap();
    assert_eq!(
        driver_state::state_consumption(&encoded),
        Some(next.clone())
    );
    assert!(next.value.document()["deltaByModel"][0].is_object());
    assert!(next.document()["value"]["deltaByModel"][0].is_array());
    let mut huge = next.clone();
    huge.value.input_tokens = 4;
    huge.value.output_tokens = 0;
    huge.value.cached_input_tokens = 0;
    huge.value.cache_write_tokens = Some(0);
    huge.value.delta_by_model = Some(
        (0..4)
            .map(|i| ModelUsage {
                model_id: format!("model-{i}-{}", "x".repeat(118)),
                input_tokens: 1,
                output_tokens: 0,
                cached_input_tokens: 0,
                cache_write_tokens: Some(0),
                cache_write_1h_tokens: 0,
            })
            .collect(),
    );
    let launch = legacy_start(&"m".repeat(128), None);
    let bounded = driver_state::after_observation(None, Some(huge.clone()), Some(&launch)).unwrap();
    assert!(bounded.document().len() <= tmt_core::binding::session::DriverState::MAXIMUM_BYTES);
    let restored = driver_state::state_consumption(&bounded)
        .expect("attribution cannot evict the legacy counter");
    assert_eq!(restored.value.counts(), huge.value.counts());
    assert_eq!(restored.value.delta_by_model, huge.value.delta_by_model);
    assert_eq!(driver_state::state_model(&bounded), Some("m".repeat(128)));
}

#[test]
fn rate_limits_survive_the_state_round_trip_and_are_the_first_optional_evidence_to_go() {
    use crate::runtime::driver_state;
    use tmt_core::binding::session::DriverState;
    let root = TestDirectory::new();
    let path = root.path.join("round-trip.jsonl");
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    append(
        &path,
        &codex_limited(6_910_969, "2026-10-10T03:48:29.763Z", weekly_used(78.0)),
    );
    let limited = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let encoded = driver_state::after_observation(None, Some(limited.clone()), None).unwrap();
    assert!(encoded.document().len() <= DriverState::MAXIMUM_BYTES);
    assert_eq!(
        driver_state::state_consumption(&encoded),
        Some(limited.clone()),
        "a typical Codex state keeps its limits in the opaque bound"
    );

    // Claude's account-store window ages must not change the opaque member state bytes.
    let mut timed = limited.clone();
    let limits = timed.value.rate_limits.as_mut().unwrap();
    limits.provider = "claude".into();
    limits.windows[0].observed_at_ms = Some(limits.observed_at_ms);
    let mut untimed = timed.clone();
    untimed.value.rate_limits.as_mut().unwrap().windows[0].observed_at_ms = None;
    assert_eq!(timed.document(), untimed.document());
    let timed_state = driver_state::after_observation(None, Some(timed), None).unwrap();
    let untimed_state = driver_state::after_observation(None, Some(untimed), None).unwrap();
    assert_eq!(timed_state.document(), untimed_state.document());
    assert!(
        driver_state::state_consumption(&timed_state)
            .unwrap()
            .value
            .rate_limits
            .unwrap()
            .windows[0]
            .observed_at_ms
            .is_none()
    );

    // Sweep the attribution size across the bound. Whatever the size, the
    // counters survive, limits go no later than attribution, and some size
    // loses only the limits.
    let mut full = limited;
    full.value.cache_write_tokens = Some(0);
    full.value
        .rate_limits
        .as_mut()
        .unwrap()
        .windows
        .push(RateWindow {
            window_minutes: 20_000,
            used_percent: 1.0,
            resets_at_ms: 1_791_948_558_000,
            observed_at_ms: None,
        });
    let mut only_limits_lost = false;
    for length in 1..=118 {
        let mut state = full.clone();
        state.value.input_tokens = 4;
        state.value.output_tokens = 0;
        state.value.cached_input_tokens = 0;
        state.value.cache_write_tokens = Some(0);
        state.value.delta_by_model = Some(
            (0..4)
                .map(|i| ModelUsage {
                    model_id: format!("model-{i}-{}", "x".repeat(length)),
                    input_tokens: 1,
                    output_tokens: 0,
                    cached_input_tokens: 0,
                    cache_write_tokens: Some(0),
                    cache_write_1h_tokens: 0,
                })
                .collect(),
        );
        let launch = legacy_start(&"m".repeat(128), None);
        let bounded =
            driver_state::after_observation(None, Some(state.clone()), Some(&launch)).unwrap();
        assert!(bounded.document().len() <= DriverState::MAXIMUM_BYTES);
        let restored = driver_state::state_consumption(&bounded).unwrap();
        assert_eq!(restored.value.counts(), state.value.counts(), "{length}");
        assert!(restored.value.rate_limits.is_some(), "{length}");
        assert!(restored.value.delta_by_model.is_some(), "{length}");
        only_limits_lost |=
            restored.value.rate_limits.is_some() && restored.value.delta_by_model.is_some();
    }
    assert!(
        only_limits_lost,
        "four max-length models and rate limits fit under the 4096-byte cap"
    );
}

#[test]
fn codex_completed_partial_counter_keeps_its_turn_attribution() {
    let root = TestDirectory::new();
    let path = root.path.join("partial.jsonl");
    fs::write(
        &path,
        format!(
            "{}{}",
            turn(json!("a")),
            codex_usage(100, 20, 50, json!(10))
        ),
    )
    .unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    append(&path, &turn(json!("b")));
    let pending = codex_usage(110, 25, 55, json!(12));
    append(&path, pending.trim_end());
    let partial = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(partial.value.counts(), first.value.counts());
    assert!(!partial.value.complete);
    append(&path, "\n");
    let next = codex(&root.path, &path, Some(&partial), NOW + 2).unwrap();
    assert_eq!(next.value.model_id.as_deref(), Some("b"));
    assert_eq!(
        next.value.delta_by_model.as_ref().unwrap()[0],
        ModelUsage {
            model_id: "b".into(),
            input_tokens: 10,
            output_tokens: 5,
            cached_input_tokens: 5,
            cache_write_tokens: Some(2),
            cache_write_1h_tokens: 0,
        }
    );
}

#[test]
fn codex_missing_new_turn_context_never_inherits_the_previous_turn_model() {
    for marker in ["task_started", "turn_started"] {
        let root = TestDirectory::new();
        let path = root.path.join("turns.jsonl");
        fs::write(
            &path,
            format!(
                "{}{}",
                turn(json!("old-model")),
                codex_usage(100, 20, 50, json!(10))
            ),
        )
        .unwrap();
        let first = codex(&root.path, &path, None, NOW).unwrap();
        append(
            &path,
            &format!(
                "{}\n",
                json!({"type":"event_msg","payload":{"type":marker,"turn_id":"new-turn"}})
            ),
        );
        append(&path, &codex_usage(110, 25, 55, json!(12)));
        let next = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
        assert_eq!(
            next.value.counts(),
            Counts {
                input: 110,
                output: 25,
                cached: 55
            }
        );
        assert_eq!(next.value.cache_write_tokens, Some(12));
        assert_eq!(next.value.model_id, None);
        assert_eq!(next.value.delta_by_model, None);
        // A context emitted before its own start marker is still exact evidence.
        append(
            &path,
            &format!(
                "{}\n{}\n",
                json!({"type":"turn_context","payload":{"turn_id":"known-turn","model":"known-model"}}),
                json!({"type":"event_msg","payload":{"type":marker,"turn_id":"known-turn"}})
            ),
        );
        append(&path, &codex_usage(120, 30, 60, json!(14)));
        let known = codex(&root.path, &path, Some(&next), NOW + 2).unwrap();
        assert_eq!(known.value.model_id.as_deref(), Some("known-model"));
        assert_eq!(
            known.value.delta_by_model.as_ref().unwrap()[0].input_tokens,
            10
        );
    }
}

#[test]
fn model_attribution_limit_never_discards_the_measured_legacy_or_write_totals() {
    let root = TestDirectory::new();
    let path = root.path.join("bounded-models.jsonl");
    fs::write(&path, "").unwrap();
    let first = claude(&root.path, &path, None, NOW).unwrap();
    for index in 0..=MAX_MODELS {
        append(
            &path,
            &claude_usage(
                &format!("message-{index}"),
                json!(format!("model-{index}")),
                json!(1),
            ),
        );
    }
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    assert_eq!(
        next.value.counts(),
        Counts {
            input: 40,
            output: 35,
            cached: 25
        }
    );
    assert_eq!(next.value.cache_write_tokens, Some(5));
    assert_eq!(next.value.model_id.as_deref(), Some("model-4"));
    assert_eq!(next.value.delta_by_model, None);
    assert!(next.value.complete && !next.value.gap);
}

fn codex_limited(output: u64, timestamp: &str, limits: Value) -> String {
    let mut entry: Value = serde_json::from_str(CODEX).unwrap();
    entry["timestamp"] = timestamp.into();
    entry["payload"]["info"]["total_token_usage"]["output_tokens"] = output.into();
    entry["payload"]["info"]["total_token_usage"]["total_tokens"] = (2_674_657_871 + output).into();
    if !limits.is_null() {
        entry["payload"]["rate_limits"] = limits;
    }
    format!("{entry}\n")
}

fn weekly_used(percent: f64) -> Value {
    json!({"primary": {"used_percent": percent, "window_minutes": 10080, "resets_at": 1_791_948_558u64}, "secondary": null, "plan_type": "prolite"})
}

#[test]
fn codex_rate_limits_follow_the_newest_line_and_never_disturb_the_counters() {
    let root = TestDirectory::new();
    let path = root.path.join("limits.jsonl");
    // A recorded line from before the provider reported limits has none.
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(first.value.rate_limits, None);

    append(
        &path,
        &codex_limited(6_910_969, "2026-10-10T03:48:29.763Z", weekly_used(78.0)),
    );
    let limited = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let observed = limited.value.rate_limits.clone().unwrap();
    assert_eq!(observed.observed_at_ms, 1_791_604_109_763);
    assert_eq!(observed.windows.len(), 1);
    assert_eq!(observed.windows[0].window_minutes, 10_080);
    assert_eq!(observed.windows[0].used_percent, 78.0);
    assert_eq!(observed.windows[0].resets_at_ms, 1_791_948_558_000);
    assert_eq!(limited.value.output_tokens, 6_910_969);
    assert!(limited.value.valid());

    // The same file read again is the same observation, limits included.
    assert_eq!(
        codex(&root.path, &path, Some(&limited), NOW + 2),
        Some(limited.clone())
    );

    append(
        &path,
        &codex_limited(6_910_970, "2026-10-10T04:10:00.000Z", weekly_used(79.5)),
    );
    let moved = codex(&root.path, &path, Some(&limited), NOW + 3).unwrap();
    assert_eq!(
        moved.value.rate_limits.as_ref().unwrap().windows[0].used_percent,
        79.5
    );
    assert_eq!(
        moved.value.rate_limits.as_ref().unwrap().observed_at_ms,
        1_791_605_400_000
    );
    assert_eq!(moved.value.sequence, limited.value.sequence + 1);

    // Limits that stop appearing are absent, not carried over from an older line.
    append(
        &path,
        &codex_limited(6_910_971, "2026-10-10T04:20:00.000Z", Value::Null),
    );
    let dropped = codex(&root.path, &path, Some(&moved), NOW + 4).unwrap();
    assert_eq!(dropped.value.rate_limits, None);
    assert_eq!(dropped.value.output_tokens, 6_910_971);

    // An invalid object costs only itself: the counters of that line still count.
    let kept = fs::metadata(&path).unwrap().len();
    for invalid in [
        weekly_used(100.5),
        json!({"primary": {"used_percent": 5.0, "window_minutes": 0, "resets_at": 1}}),
    ] {
        append(
            &path,
            &codex_limited(6_910_972, "2026-10-10T04:30:00.000Z", invalid),
        );
        let rejected = codex(&root.path, &path, Some(&dropped), NOW + 5).unwrap();
        assert_eq!(rejected.value.rate_limits, None);
        assert_eq!(rejected.value.output_tokens, 6_910_972);
        assert!(rejected.value.valid() && !rejected.value.gap);
        fs::OpenOptions::new()
            .write(true)
            .open(&path)
            .unwrap()
            .set_len(kept)
            .unwrap();
    }
}

#[test]
fn claude_never_reports_rate_limits() {
    let (_root, _path, state) = claude_file();
    assert_eq!(state.value.rate_limits, None);
    assert!(
        !state
            .value
            .document()
            .as_object()
            .unwrap()
            .contains_key("rateLimits")
    );
}

fn codex_credited(output: u64, timestamp: &str, credits: Value) -> String {
    let mut limits = weekly_used(78.0);
    if !credits.is_null() {
        limits["credits"] = credits;
    }
    codex_limited(output, timestamp, limits)
}

fn credits_of(balance: &str) -> Value {
    json!({"balance": balance, "has_credits": true, "unlimited": false})
}

/// The Codex settings event whose `service_tier` the driver reads.
fn settings(tier: Value) -> String {
    format!(
        "{}\n",
        json!({"timestamp": "2026-10-10T03:48:00.000Z", "type": "event_msg",
               "payload": {"type": "thread_settings_applied", "thread_settings": {"service_tier": tier}}})
    )
}

#[test]
fn codex_credits_and_tier_follow_the_newest_evidence_and_never_disturb_the_counters() {
    let root = TestDirectory::new();
    let path = root.path.join("credits.jsonl");
    // A recorded line from before the provider reported either has neither.
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(
        (&first.value.credits, &first.value.service_tier),
        (&None, &None)
    );

    append(&path, &settings(json!("default")));
    append(
        &path,
        &codex_credited(6_910_969, "2026-10-10T03:48:29.763Z", credits_of("100.5")),
    );
    let read = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let credits = read.value.credits.clone().unwrap();
    assert_eq!(credits.observed_at_ms, 1_791_604_109_763);
    assert_eq!(credits.balance, "100.5");
    assert!(credits.has_credits && !credits.unlimited);
    assert_eq!(read.value.service_tier.as_deref(), Some("default"));
    assert_eq!(read.value.output_tokens, 6_910_969);
    assert!(read.value.valid());

    // The same file read again is the same observation.
    assert_eq!(
        codex(&root.path, &path, Some(&read), NOW + 2),
        Some(read.clone())
    );

    // The newest setting and the newest line win.
    append(&path, &settings(json!("priority")));
    append(
        &path,
        &codex_credited(6_910_970, "2026-10-10T04:10:00.000Z", credits_of("99.25")),
    );
    let moved = codex(&root.path, &path, Some(&read), NOW + 3).unwrap();
    assert_eq!(moved.value.service_tier.as_deref(), Some("priority"));
    assert_eq!(moved.value.credits.as_ref().unwrap().balance, "99.25");
    assert_eq!(moved.value.sequence, read.value.sequence + 1);

    // A setting written after the last counter still changes the tier, and the
    // balance stays the one the newest counter line carried.
    append(&path, &settings(json!("default")));
    let switched = codex(&root.path, &path, Some(&moved), NOW + 4).unwrap();
    assert_eq!(switched.value.service_tier.as_deref(), Some("default"));
    assert_eq!(switched.value.credits, moved.value.credits);
    assert_eq!(switched.value.output_tokens, moved.value.output_tokens);

    // An unusable newest setting is unknown, never the older tier or `default`.
    for bad in [
        json!("Fast"),
        json!("fast mode"),
        json!(7),
        json!(null),
        json!(""),
    ] {
        append(&path, &settings(bad.clone()));
        let unknown = codex(&root.path, &path, Some(&switched), NOW + 5).unwrap();
        assert_eq!(unknown.value.service_tier, None, "{bad}");
        assert!(unknown.value.valid() && !unknown.value.gap);
        let kept = fs::metadata(&path).unwrap().len();
        let line = settings(bad).len() as u64;
        fs::OpenOptions::new()
            .write(true)
            .open(&path)
            .unwrap()
            .set_len(kept - line)
            .unwrap();
    }

    // Credits that stop appearing are absent; an invalid object costs only itself.
    let kept = fs::metadata(&path).unwrap().len();
    for credits in [
        Value::Null,
        credits_of("12e3"),
        json!({"balance": 5, "has_credits": true, "unlimited": false}),
        json!({"balance": "5", "has_credits": true}),
    ] {
        append(
            &path,
            &codex_credited(6_910_971, "2026-10-10T04:30:00.000Z", credits.clone()),
        );
        let rejected = codex(&root.path, &path, Some(&switched), NOW + 6).unwrap();
        assert_eq!(rejected.value.credits, None, "{credits}");
        assert_eq!(rejected.value.output_tokens, 6_910_971);
        assert!(rejected.value.valid() && !rejected.value.gap);
        fs::OpenOptions::new()
            .write(true)
            .open(&path)
            .unwrap()
            .set_len(kept)
            .unwrap();
    }
}

#[test]
fn the_first_codex_observation_reads_credits_and_the_tier_set_before_it() {
    let root = TestDirectory::new();
    let path = root.path.join("baseline.jsonl");
    fs::write(&path, settings(json!("priority"))).unwrap();
    append(
        &path,
        &codex_credited(6_910_969, "2026-10-10T03:48:29.763Z", credits_of("7")),
    );
    let first = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(first.value.service_tier.as_deref(), Some("priority"));
    assert_eq!(first.value.credits.as_ref().unwrap().balance, "7");
    // No settings event in the bounded tail means unknown.
    fs::write(
        &path,
        codex_credited(6_910_969, "2026-10-10T03:48:29.763Z", credits_of("7")),
    )
    .unwrap();
    let bare = codex(&root.path, &path, None, NOW).unwrap();
    assert_eq!(bare.value.service_tier, None);
    assert!(bare.value.credits.is_some());
}

#[test]
fn credits_and_tier_appear_in_the_public_document_only_when_present() {
    let root = TestDirectory::new();
    let path = root.path.join("document.jsonl");
    fs::write(&path, CODEX).unwrap();
    let bare = codex(&root.path, &path, None, NOW).unwrap();
    let document = bare.value.document();
    assert!(!document.as_object().unwrap().contains_key("credits"));
    assert!(!document.as_object().unwrap().contains_key("serviceTier"));

    append(&path, &settings(json!("priority")));
    append(
        &path,
        &codex_credited(6_910_969, "2026-10-10T03:48:29.763Z", credits_of("3.5")),
    );
    let document = codex(&root.path, &path, Some(&bare), NOW + 1)
        .unwrap()
        .value
        .document();
    assert_eq!(document["serviceTier"], "priority");
    assert_eq!(
        document["credits"],
        json!({"observedAtMs": 1_791_604_109_763u64, "balance": "3.5", "hasCredits": true, "unlimited": false})
    );

    // A stored document with an unusable value is refused whole, as any other.
    let mut state = codex(&root.path, &path, Some(&bare), NOW + 1).unwrap();
    state.value.service_tier = Some("Priority".into());
    assert!(!state.value.valid());
    state.value.service_tier = Some("priority".into());
    state.value.credits.as_mut().unwrap().balance = "3.5.1".into();
    assert!(!state.value.valid());
}

#[test]
fn credits_and_tier_are_the_first_optional_evidence_to_go_under_the_opaque_bound() {
    use crate::runtime::driver_state;
    use tmt_core::binding::session::DriverState;
    let root = TestDirectory::new();
    let path = root.path.join("bound.jsonl");
    fs::write(&path, CODEX).unwrap();
    let first = codex(&root.path, &path, None, NOW).unwrap();
    append(&path, &settings(json!("priority")));
    append(
        &path,
        &codex_credited(6_910_969, "2026-10-10T03:48:29.763Z", credits_of("100.5")),
    );
    let full = codex(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let encoded = driver_state::after_observation(None, Some(full.clone()), None).unwrap();
    assert_eq!(
        driver_state::state_consumption(&encoded),
        Some(full.clone()),
        "a typical Codex state keeps credits, tier and limits in the opaque bound"
    );

    let (mut credits_lost_alone, mut limits_lost) = (false, false);
    for length in 1..=118 {
        let mut state = full.clone();
        state.value.input_tokens = 4;
        state.value.output_tokens = 0;
        state.value.cached_input_tokens = 0;
        state.value.cache_write_tokens = Some(0);
        state.value.delta_by_model = Some(
            (0..4)
                .map(|i| ModelUsage {
                    model_id: format!("model-{i}-{}", "x".repeat(length)),
                    input_tokens: 1,
                    output_tokens: 0,
                    cached_input_tokens: 0,
                    cache_write_tokens: Some(0),
                    cache_write_1h_tokens: 0,
                })
                .collect(),
        );
        let launch = legacy_start(&"m".repeat(128), None);
        let bounded =
            driver_state::after_observation(None, Some(state.clone()), Some(&launch)).unwrap();
        assert!(bounded.document().len() <= DriverState::MAXIMUM_BYTES);
        let restored = driver_state::state_consumption(&bounded).unwrap();
        assert_eq!(restored.value.counts(), state.value.counts(), "{length}");
        assert_eq!(
            restored.value.credits.is_some(),
            restored.value.service_tier.is_some(),
            "{length}"
        );
        credits_lost_alone |=
            restored.value.credits.is_some() && restored.value.rate_limits.is_some();
        limits_lost |= restored.value.delta_by_model.is_some();
    }
    assert!(
        credits_lost_alone && limits_lost,
        "credits, tier, limits and four max-length models fit under the 4096-byte cap"
    );
}

#[test]
fn the_observed_model_goes_before_consumption_extras_and_v4_round_trips() {
    use crate::runtime::driver_state;
    let (root, path, first) = claude_file();
    append(&path, &claude_usage("a", json!("model-a"), json!(3)));
    let next = claude(&root.path, &path, Some(&first), NOW + 1).unwrap();
    let model = "m".repeat(128);
    let v4 = driver_state::after_observation(
        None,
        Some(next.clone()),
        Some(&legacy_start(&model, None)),
    )
    .unwrap();
    assert_eq!(v4.version(), driver_state::CONSUMPTION_STATE_VERSION);
    let again =
        driver_state::after_observation(None, driver_state::state_consumption(&v4), Some(&v4))
            .unwrap();
    assert_eq!(again, v4, "a v4 document keeps its bytes");

    let (mut kept, mut evicted_before_extras) = (false, false);
    for width in 1..=118 {
        let mut wide = next.clone();
        wide.value.delta_by_model = Some(
            (0..4)
                .map(|i| ModelUsage {
                    model_id: format!("model-{i}-{}", "x".repeat(width)),
                    input_tokens: 1,
                    output_tokens: 0,
                    cached_input_tokens: 0,
                    cache_write_tokens: Some(0),
                    cache_write_1h_tokens: 0,
                })
                .collect(),
        );
        wide.value.input_tokens = 4;
        wide.value.output_tokens = 0;
        wide.value.cached_input_tokens = 0;
        wide.value.cache_write_tokens = Some(0);
        assert!(driver_state::after_observation(None, Some(wide.clone()), None).is_some());
        let observed = driver_state::after_start(Some(&model), None, None, NOW).unwrap();
        let result =
            driver_state::after_observation(None, Some(wide.clone()), Some(&observed)).unwrap();
        let without =
            driver_state::after_observation(None, Some(wide), Some(&legacy_start(&model, None)))
                .unwrap();
        assert!(
            driver_state::state_consumption(&without).is_some(),
            "{width}"
        );
        assert_eq!(
            driver_state::state_consumption(&result),
            driver_state::state_consumption(&without),
            "{width}"
        );
        if driver_state::state_observed_model(&result).is_some() {
            kept = true;
            assert_eq!(result.version(), driver_state::OBSERVED_STATE_VERSION);
        } else {
            assert_eq!(result, without, "{width}");
            evicted_before_extras |= driver_state::state_consumption(&without)
                .is_some_and(|value| value.value.delta_by_model.is_some());
        }
    }
    assert!(kept || evicted_before_extras);
}

#[test]
fn agy_response_models_override_hook_fallback_and_invalid_explicit_models_stay_unknown() {
    let response = json!({"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2});
    for (model, expected) in [
        (None, Some("gemini-4-argon-high")),
        (Some(json!("gemini-3.8-flash")), Some("gemini-3.8-flash")),
        (Some(json!("auto")), None),
        (Some(json!("Auto")), None),
        (Some(json!(null)), None),
        (Some(json!("invalid model")), None),
    ] {
        let mut entry = response.clone();
        if let Some(model) = model {
            entry["model"] = model;
        }
        let message =
            super::agy_message_with_model(&entry.to_string(), Some("gemini-4-argon-high"))
                .unwrap()
                .unwrap();
        assert_eq!(message.model.as_deref(), expected);
        assert_eq!((message.counts.input, message.counts.output), (8, 2));
    }
    assert!(
        super::agy_message(&response.to_string())
            .unwrap()
            .unwrap()
            .model
            .is_none()
    );
}

#[test]
fn a_clipped_foreign_only_initial_tail_cannot_prove_a_complete_zero_baseline() {
    let root = TestDirectory::new();
    let path = root.path.join("clipped.jsonl");
    fs::write(
        &path,
        "{\"type\":\"USER_INPUT\"}\n".repeat(transcript::TAIL_LIMIT as usize / 20 + 1),
    )
    .unwrap();
    assert!(
        super::agy(
            &root.path,
            &path,
            None,
            NOW,
            Instant::now() + std::time::Duration::from_secs(2)
        )
        .is_none()
    );
}

#[test]
fn the_current_agy_hook_does_not_attribute_historical_baseline_responses() {
    let root = TestDirectory::new();
    let path = root.path.join("history.jsonl");
    let response = |index| json!({"step_index":index,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2});
    fs::write(&path, format!("{}\n", response(1))).unwrap();
    let read = |previous, at| {
        super::agy_with_model(
            &root.path,
            &path,
            previous,
            Some("gemini-4-argon"),
            at,
            Instant::now() + std::time::Duration::from_secs(2),
        )
        .unwrap()
    };
    let baseline = read(None, NOW);
    assert!(baseline.value.model_id.is_none());
    assert!(baseline.value.delta_by_model.as_ref().unwrap().is_empty());
    assert_eq!(baseline.value.input_tokens, 0);
    append(&path, &format!("{}\n", response(2)));
    let next = read(Some(&baseline), NOW + 1);
    assert_eq!(next.value.input_tokens, 8);
    assert_eq!(next.value.model_id.as_deref(), Some("gemini-4-argon"));
}

#[test]
fn pi_reads_assistant_message_and_usage_entries_and_attributes_deltas() {
    let root = TestDirectory::new();
    let path = root.path.join("pi-session.jsonl");
    let first = json!({
        "type": "message",
        "id": "m1",
        "message": {
            "role": "assistant",
            "model": "claude-sonnet-4-5",
            "usage": { "input": 100, "output": 25, "cacheRead": 40, "cacheWrite": 10 }
        }
    });
    let user = json!({
        "type": "message",
        "id": "m2",
        "message": { "role": "user", "content": "next" }
    });
    let second = json!({
        "type": "usage",
        "id": "u1",
        "model": "gpt-5.4",
        "usage": { "input": 50, "output": 12, "cacheRead": 5 }
    });
    fs::write(&path, "").unwrap();
    let read = |previous, at| {
        super::pi(
            &root.path,
            &path,
            previous,
            at,
            Instant::now() + std::time::Duration::from_secs(2),
        )
        .unwrap()
    };
    let baseline = read(None, NOW);
    assert_eq!(baseline.value.input_tokens, 0);

    append(&path, &format!("{first}\n{user}\n"));
    let initial = read(Some(&baseline), NOW + 1);
    assert_eq!(initial.value.input_tokens, 150);
    assert_eq!(initial.value.output_tokens, 25);
    assert_eq!(initial.value.cached_input_tokens, 40);
    assert_eq!(initial.value.cache_write_tokens, Some(10));
    assert_eq!(initial.value.model_id.as_deref(), Some("claude-sonnet-4-5"));

    append(&path, &format!("{second}\n"));
    let next = read(Some(&initial), NOW + 2);
    assert_eq!(next.value.input_tokens, 205);
    assert_eq!(next.value.output_tokens, 37);
    assert_eq!(next.value.cached_input_tokens, 45);
    assert_eq!(next.value.model_id.as_deref(), Some("gpt-5.4"));
    let gpt_delta = next
        .value
        .delta_by_model
        .as_ref()
        .unwrap()
        .iter()
        .find(|entry| entry.model_id == "gpt-5.4")
        .unwrap();
    assert_eq!(
        (
            gpt_delta.input_tokens,
            gpt_delta.output_tokens,
            gpt_delta.cached_input_tokens
        ),
        (55, 12, 5)
    );
}
