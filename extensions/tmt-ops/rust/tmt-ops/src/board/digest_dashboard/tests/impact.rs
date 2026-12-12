//! Digest summary facts, the tab-wide window and decoded scenes, using the existing held-data
//! fixture.
use super::*;
use crate::{
    board::app::{App, Choice, Effect},
    config::{DigestWindow, SavingsUnit, TokRange},
};

pub(in crate::board) const SCENES: &[&str] = &[
    "impact-complete",
    "impact-partial",
    "impact-unknown",
    "impact-stale",
    "impact-zero",
    "impact-mixed-prices",
    "impact-separate-coverage",
    "impact-week",
    "impact-basis",
    "impact-generic-labels",
    "digest-chart-day",
    "digest-chart-month",
    "digest-chart-gaps",
    "digest-inline-mode",
    "digest-populated-timer",
    "digest-zero-and-no-source",
    "digest-dollar-totals",
    "digest-all-readonly",
    "digest-spec",
];

pub(in crate::board) fn capture_case(
    scene: &str,
    look: crate::look::Look,
) -> crate::board::app::App {
    if scene == "digest-spec" {
        let mut app = spec_fixture(look);
        app.labels.set_settled(
            DigestWindow::Day,
            &serde_json::json!({
                "version": 1, "since": "24h",
                "fromMs": 1_791_513_600_000u64, "throughMs": 1_791_600_000_000u64,
                "members": [{
                    "id": MEMBER, "messages": 24, "actual": {"deliveries": 6},
                    "coverage": {"complete": false}, "excluded": {"incomplete": 0, "clock": 0}
                }]
            }),
        );
        return app;
    }
    let mut app = super::layout::fixture();
    // Oracle clocks use the same fixed zone as the neighboring Digest captures.
    app.local_zone = Some(jiff::tz::TimeZone::get("Asia/Tokyo").unwrap());
    let now = crate::status::now_ms();
    let mut doc = valued_document();
    doc["observedAtMs"] = serde_json::json!(now);
    doc["tick"] = serde_json::json!({"lastAtMs":now - 30_000});
    doc["global"] = serde_json::json!({"enabled":true,"default":"auto","text":"Digest: on (auto)"});
    let snapshot = app.view.as_mut().unwrap().home.as_mut().unwrap();
    snapshot.workspace.squad_looks.clear();
    let ids: Vec<_> = snapshot.workspace.roster.members.keys().cloned().collect();
    let template = doc["members"][0].clone();
    doc["members"] = ids
        .iter()
        .map(|id| {
            let mut member = template.clone();
            member["identityId"] = serde_json::json!(id);
            member
        })
        .collect();
    let window = if scene == "impact-week" {
        DigestWindow::Week
    } else {
        DigestWindow::Day
    };
    for (index, member) in doc["members"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .enumerate()
    {
        member["savings"]["window"] = serde_json::json!(window.argument());
        match scene {
            "impact-partial" if index > 0 => member["savings"] = serde_json::Value::Null,
            "impact-unknown" => member["savings"] = serde_json::Value::Null,
            "impact-zero" => {
                member["savings"]["estimatedInputTokensAvoided"] = serde_json::json!(0);
                member["savings"]["cost"]["usdMicros"] = serde_json::json!(0);
                member["savings"]["percent"]["basisPoints"] = serde_json::json!(0);
                member["savings"]["percent"]["estimatedInputTokensAvoided"] = serde_json::json!(0);
            }
            "impact-mixed-prices" if index > 0 => {
                member["savings"]["cost"]["pricingVersion"] = serde_json::json!("2026-10-15")
            }
            "impact-separate-coverage" if index > 0 => {
                member["savings"]["cost"] = serde_json::Value::Null
            }
            _ => {}
        }
    }
    app.digest_window = window;
    app.labels = crate::labels::Supplied::from_document("digest", &doc, scene == "impact-stale");
    if scene == "impact-generic-labels" {
        let choose = crate::labels::Choose::parse(
            "digest",
            &serde_json::json!({
                "kind":"choose", "argv":["digest", MEMBER, "{value}"], "current":"auto",
                "options":[{"label":"Auto", "value":"auto"}, {"label":"Off", "value":"off"}]
            }),
        )
        .unwrap();
        let labels = vec![
            crate::labels::Label {
                text: "Auto".into(),
                role: tmt_cli_style::Role::Text,
                action: Some(choose),
            },
            crate::labels::Label {
                text: "3 held".into(),
                role: tmt_cli_style::Role::Muted,
                action: None,
            },
            crate::labels::Label {
                text: "Latest in 4:58".into(),
                role: tmt_cli_style::Role::Muted,
                action: None,
            },
        ];
        app.labels = crate::labels::Supplied::from_rows(vec![(
            "digest".into(),
            std::collections::BTreeMap::from([(MEMBER.into(), labels)]),
        )]);
    }
    app.view.as_mut().unwrap().look = look;
    app.workspace_reconcile();
    if scene.starts_with("impact-")
        && let Some(report) = super::super::metrics::report(&app)
    {
        let mut report = report.clone();
        for seat in &mut report.seats {
            seat.input = 81_800;
            seat.output = 0;
        }
        app.usage_report
            .apply(crate::board::usage_report::Delivery {
                since: window.range(),
                result: Ok(report),
            });
    }
    if scene.starts_with("digest-") {
        install_chart(&mut app, scene, now);
    }
    app
}

/// Rich contract-shaped observations for the chart, selected panel and inline control matrix.
fn install_chart(app: &mut App, scene: &str, now: u64) {
    use crate::board::usage_report::{
        Delivery,
        model::{Point, WindowSeries},
    };
    let (window, bucket, count) = match scene {
        "digest-chart-week" => (DigestWindow::Week, 86_400_000, 7),
        "digest-chart-month" => (DigestWindow::Month, 86_400_000, 30),
        _ => (DigestWindow::Day, 3_600_000, 24),
    };
    let from = now - window.range().milliseconds();
    let mut report = super::super::metrics::report(app).unwrap().clone();
    report.since = window.range();
    report.observed_at_ms = now;
    report.window_from_ms = Some(from);
    let mut doc = valued_document();
    doc["observedAtMs"] = serde_json::json!(now);
    let template = doc["members"][0].clone();
    doc["members"] = report.seats.iter_mut().enumerate().map(|(i, seat)| {
        seat.from_ms = from; seat.to_ms = now; seat.window_ms = window.range().milliseconds(); seat.covered_ms = seat.window_ms;
        let factor = if scene == "digest-spec-review" && seat.who.id.as_deref() == Some(MEMBER) { 60 } else { i + 1 };
        let points = (0..count).map(|n| {
            let absent = scene == "digest-spec-review" && (n + i) % 4 == 0;
            Point { tokens: if absent { 0 } else { ((n + 1) * factor * 100) as u64 }, complete: !absent && (scene != "digest-chart-gaps" || n != 2) }
        }).collect::<Vec<_>>();
        let total = points.iter().map(|point| point.tokens).sum::<u64>();
        seat.input = total * 3 / 4; seat.output = total - seat.input;
        seat.complete = scene != "digest-chart-gaps" && scene != "digest-spec-review";
        if scene == "digest-spec-review" { seat.covered_ms = seat.window_ms * 3 / 4; }
        seat.window_series = Some(WindowSeries { from_ms:from, bucket_ms:bucket, points });
        seat.model_totals = Some(vec![("claude-opus-5-5".into(), seat.total()*3/4),("unattributed".into(), seat.total()-seat.total()*3/4)]);
        let mut member = template.clone(); member["identityId"] = serde_json::json!(seat.who.id);
        if scene == "digest-spec-review" { member["heldCount"] = serde_json::json!(if seat.who.id.as_deref() == Some(MEMBER) { 3 } else { i % 9 }); }
        member["nextEligibleAtMs"] = serde_json::json!(now+90_000); member["lastDelivery"] = serde_json::json!({"settledAtMs":now-60_000,"messages":8,"batches":2});
        member["autoCaps"] = serde_json::json!({"maxWaitMs":300_000,"maxCount":5});
        member["savings"]["window"] = serde_json::json!(window.argument()); member["savings"]["fromMs"] = serde_json::json!(from); member["savings"]["throughMs"] = serde_json::json!(now);
        let divisor = if scene == "digest-spec-review" { 5 + i as u64 % 7 } else { 5 };
        let saved = total / divisor;
        member["savings"]["estimatedInputTokensAvoided"] = serde_json::json!(saved);
        member["savings"]["percent"] = serde_json::json!({"basisPoints":(saved*20_000+(saved+seat.input))/(2*(saved+seat.input)),"estimatedInputTokensAvoided":saved,"observedInputTokens":seat.input,"fromMs":from,"throughMs":now});
        if scene == "digest-spec-review" && i >= 16 { member["savings"]["percent"] = serde_json::Value::Null; }
        if scene == "digest-spec-review" { member["savings"]["cost"]["usdMicros"] = serde_json::json!(saved * 2); member["savings"]["cost"]["modelObservedAtMs"] = serde_json::json!(now - 60_000); } else { member["savings"]["cost"] = serde_json::Value::Null; }
        member["savings"]["series"] = (0..count).map(|n| { let gap = (scene == "digest-chart-gaps" && n == 3) || (scene == "digest-spec-review" && (n + i) % 4 == 0); serde_json::json!({"fromMs":from+n as u64*bucket,"toMs":from+(n+1) as u64*bucket,"estimatedInputTokensAvoided":if gap {None} else {Some(((n+1)*factor*100) as u64 / divisor)},"avoidedSeparateDeliveries":2,"complete":!gap,"gap":if gap {Some("uncollected_deliveries")} else {None}}) }).collect();
        member
    }).collect();
    if scene == "digest-spec-review" {
        doc["global"] = serde_json::json!({"enabled":true,"text":"on · auto"});
        doc["tick"] = serde_json::json!({"lastAtMs":now - 30_000});
        for member in doc["members"].as_array_mut().unwrap() {
            member["labels"] = serde_json::json!([{"text":"Auto","colorClass":"text","action":{
                "kind":"choose","argv":["digest",member["identityId"],"{value}"],
                "options":[{"label":"Auto","value":"auto"},{"label":"1m","value":"1m"},{"label":"Off","value":"off"},{"label":"Use default","value":"default"}],"current":"auto"
            }}]);
        }
    }
    if scene == "digest-zero-and-no-source" && report.seats.len() >= 2 {
        let missing = report.seats.remove(0);
        if let Some(member) = doc["members"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|member| member["identityId"].as_str() == missing.who.id.as_deref())
        {
            member["savings"]["percent"] = serde_json::Value::Null;
        }
        report
            .unavailable
            .push(crate::board::usage_report::model::Unavailable {
                who: missing.who,
                reason: "no usage source".into(),
            });
        let seat = &mut report.seats[0];
        seat.input = 0;
        seat.output = 0;
        seat.model_totals = Some(vec![]);
        let id = seat.who.id.as_deref().unwrap();
        let member = doc["members"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|member| member["identityId"].as_str() == Some(id))
            .unwrap();
        member["savings"]["estimatedInputTokensAvoided"] = serde_json::json!(0);
        member["savings"]["percent"] = serde_json::Value::Null;
        for point in member["savings"]["series"].as_array_mut().unwrap() {
            point["estimatedInputTokensAvoided"] = serde_json::json!(0);
        }
        if let Some(series) = seat.window_series.as_mut() {
            for point in &mut series.points {
                point.tokens = 0;
                point.complete = true;
            }
        }
    }
    app.digest_window = window;
    app.labels = crate::labels::Supplied::from_document("digest", &doc, false);
    app.usage_report.apply(Delivery {
        since: window.range(),
        result: Ok(report),
    });
    app.workspace_reconcile();
    select_worker(app);
    if scene == "digest-dollar-totals" {
        app.digest_cost = true;
    }
    if scene == "digest-all-readonly" {
        app.workspace.selected = Some(crate::board::workspace::OpsTarget::DigestAll);
    }
    if matches!(scene, "digest-populated-timer" | "digest-spec-review") {
        let mut job = crate::board::cronboard::test_view(
            "worker",
            "check status",
            Some(now as i64 + 2_460_000),
        );
        job.job.owner_id = Some(MEMBER.into());
        app.cron.replace(Ok(crate::board::cronboard::test_cron(
            vec![job],
            tmt_ops::cron::ClockStatus::NoClock,
        )));
    }
}

#[test]
fn digest_redesign_chart_join_preserves_gaps_clock_alignment_and_cache_identity() {
    let _no_commands = crate::runner::forbid_commands();
    let mut app = capture_case("digest-chart-gaps", crate::look::Look::default());
    let first = super::super::chart_bars(&app);
    assert!(first[0].used.is_some() && first[0].saved.is_some());
    assert!(first[2].used.is_none());
    assert!(first[3].saved.is_none());
    select_worker(&mut app);
    assert!(std::rc::Rc::ptr_eq(&first, &super::super::chart_bars(&app)));
    let mut report = super::super::metrics::report(&app).unwrap().clone();
    report.seats[0].window_series.as_mut().unwrap().from_ms += 1;
    app.usage_report
        .apply(crate::board::usage_report::Delivery {
            since: TokRange::Day,
            result: Ok(report),
        });
    let shifted = super::super::chart_bars(&app);
    assert!(!std::rc::Rc::ptr_eq(&first, &shifted));
    assert!(shifted.iter().all(|point| point.used.is_none()));
}

/// The summary rows alone, as a `width`×`height` string per line.
fn summary_lines(app: &App, width: u16, height: u16) -> Vec<String> {
    let mut terminal =
        ratatui::Terminal::new(ratatui::backend::TestBackend::new(width, height)).unwrap();
    terminal
        .draw(|frame| super::super::summary::paint(frame, app, frame.area()))
        .unwrap();
    let buffer = terminal.backend().buffer();
    (0..height)
        .map(|y| (0..width).map(|x| buffer[(x, y)].symbol()).collect())
        .collect()
}

#[test]
fn burn_chart_tracks_real_used_and_saved_bars() {
    let app = capture_case("digest-chart-week", crate::look::Look::default());
    let lines = summary_lines(&app, 160, 8);
    if !crate::board::pulse::dashboard(&app) {
        assert!(app.flow.chart.borrow().is_empty());
        return;
    }
    println!("Usage bars\n{}", lines.join("\n"));
    let chart = app.flow.chart.borrow();
    for saved in [false, true] {
        let bars = chart
            .iter()
            .filter(|bar| bar.saved == saved)
            .collect::<Vec<_>>();
        assert!(
            bars.iter().any(|bar| bar.value > 0),
            "saved {saved}, {} bars",
            bars.len()
        );
        assert!(
            bars.iter()
                .all(|bar| bar.from < bar.to && bar.area.y == if saved { 4 } else { 3 })
        );
    }
}

#[test]
fn both_totals_units_keep_independent_coverage_and_money_never_enters_the_chart() {
    let _no_commands = crate::runner::forbid_commands();
    for scene in SCENES.iter().filter(|scene| **scene != "impact-basis") {
        let mut app = capture_case(scene, crate::look::Look::default());
        let shown = paint(&mut app, 160, 50);
        for label in ["Range", "Saved    ", "TOK saved", "Agents by TOK", "Rules"] {
            assert!(shown.contains(label), "{scene}: {label}: {shown}");
        }
        let sum = super::super::savings(&app);
        if *scene == "impact-separate-coverage" {
            assert_eq!((sum.included, sum.cost.included), (7, 1));
        }
        if *scene == "impact-mixed-prices" {
            assert!(sum.cost.conflict);
        }
        app.digest_cost = true;
        let compact = summary_lines(&app, 160, 3);
        let cost = crate::board::savings::savings_value(&sum, crate::config::SavingsUnit::Cost);
        if let Some(estimate) = cost.0 {
            let amount = estimate.strip_suffix(" at list price").unwrap();
            assert!(compact[1].starts_with(&format!("{amount} saved")));
            assert!(compact[1].contains("list price"), "{scene}: {}", compact[1]);
        } else {
            assert!(compact[1].contains("TOK saved"), "{scene}: {}", compact[1]);
            assert!(!compact[1].contains('$'), "{scene}: {}", compact[1]);
        }
        let full = summary_lines(&app, 160, 8);
        assert!(full[3].starts_with("Used ") && full[4].starts_with("Saved "));
        assert!(
            full[2..7].iter().all(|row| !row.contains('$')),
            "{scene}: {full:?}"
        );
    }
}

#[test]
fn the_window_is_the_tabs_own_view_state_and_leaves_the_agents_range_alone() {
    let _no_commands = crate::runner::forbid_commands();
    let mut app = capture_case("impact-complete", crate::look::Look::default());
    let selected = app.workspace.selected.clone();
    paint(&mut app, 160, 50);
    assert_eq!(app.choose(Choice::DigestWindowMenu), Effect::None);
    let menu = app.menu.as_ref().unwrap();
    assert_eq!(menu.title, "Digest window");
    assert_eq!(
        menu.entries
            .iter()
            .map(|entry| entry.choice.clone())
            .collect::<Vec<_>>(),
        DigestWindow::ALL.map(Choice::DigestWindow).to_vec()
    );
    app.menu = None;
    // No Config write: the window changes at once and the next demand reads its range.
    assert_eq!(
        app.choose(Choice::DigestWindow(DigestWindow::Week)),
        Effect::None
    );
    assert_eq!(app.digest_window(), DigestWindow::Week);
    assert_eq!(app.digest_range(), TokRange::Week);
    assert_eq!(
        app.usage_report_want().map(|want| want.range),
        Some(TokRange::Week)
    );
    assert!(paint(&mut app, 160, 50).contains("7d ▾"));
    assert_eq!(app.tok_range(), TokRange::Day);
    assert_eq!(app.savings_unit(), SavingsUnit::Tokens);
    assert_eq!(app.workspace.selected, selected);
    paint(&mut app, 100, 32);
    app.choose(Choice::DigestBasis);
    assert!(
        app.estimate_basis.is_some(),
        "Basis opens the Evidence modal"
    );
    assert_eq!(app.workspace.selected, selected);
    app.estimate_basis = None;
    app.context_menu();
    assert!(
        app.menu
            .as_ref()
            .unwrap()
            .entries
            .iter()
            .any(|entry| entry.choice == Choice::DigestBasis)
    );
}

fn impact_click(app: &App, choice: &Choice) -> ratatui::crossterm::event::MouseEvent {
    use ratatui::crossterm::event::{KeyModifiers, MouseButton, MouseEvent, MouseEventKind};
    let area = app
        .workspace_strip_hits
        .borrow()
        .iter()
        .find_map(|(area, found)| (found == choice).then_some(*area))
        .expect("the control must have painted its own hit");
    MouseEvent {
        kind: MouseEventKind::Down(MouseButton::Left),
        column: area.x,
        row: area.y,
        modifiers: KeyModifiers::NONE,
    }
}

#[test]
fn painted_impact_controls_activate_through_the_digest_mouse_route() {
    let _no_commands = crate::runner::forbid_commands();
    for width in [80, 160] {
        for choice in [Choice::DigestWindowMenu, Choice::DigestBarsMenu] {
            let mut app = capture_case("impact-complete", crate::look::Look::default());
            let selected = app.workspace.selected.clone();
            paint(&mut app, width, 32);
            let click = impact_click(&app, &choice);
            assert_eq!(app.mouse(click, std::time::Instant::now()), Effect::None);
            match choice {
                Choice::DigestWindowMenu => assert_eq!(
                    app.menu.as_ref().map(|menu| menu.title.as_str()),
                    Some("Digest window"),
                    "the painted window chip must open its menu on Digest"
                ),
                Choice::DigestBarsMenu => {
                    assert!(app.menu.is_some(), "the bars chip opens its menu")
                }
                _ => unreachable!(),
            }
            assert_eq!(app.workspace.selected, selected);
            assert_eq!(app.digest_window(), DigestWindow::Day);
            assert_eq!(app.tok_range(), TokRange::Day);
        }
    }
}

#[test]
fn painted_impact_controls_keep_search_loading_overlay_and_geometry_fences() {
    let _no_commands = crate::runner::forbid_commands();
    for choice in [Choice::DigestWindowMenu, Choice::DigestBarsMenu] {
        for fence in ["search", "loading", "overlay", "invalidated", "tab-change"] {
            let mut app = capture_case("impact-complete", crate::look::Look::default());
            paint(&mut app, 160, 32);
            let click = impact_click(&app, &choice);
            match fence {
                "search" => app.searching = true,
                "loading" => app.current = Some("another-squad".into()),
                "overlay" => app.help = true,
                "invalidated" => app.invalidate_frame_geometry(),
                "tab-change" => {
                    press(&mut app, '1');
                }
                _ => unreachable!(),
            }
            app.mouse(click, std::time::Instant::now());
            assert!(app.menu.is_none(), "{fence}: no window menu");
            assert!(app.estimate_basis.is_none(), "{fence}: no basis modal");
        }
    }
}

#[test]
fn basis_opens_the_evidence_modal_and_leaves_hidden_details_hidden() {
    use crate::config::{DigestPanels, PanelSetting};
    let _no_commands = crate::runner::forbid_commands();
    let mut app = capture_case("impact-complete", crate::look::Look::default());
    let mut panels = DigestPanels::default();
    panels.set_side_shown(false).unwrap();
    app.view
        .as_mut()
        .unwrap()
        .home
        .as_mut()
        .unwrap()
        .workspace
        .preferences
        .digest_panels = Some(PanelSetting::configured(panels));
    paint(&mut app, 100, 32);
    assert_eq!(app.choose(Choice::DigestBasis), Effect::None, "no write");
    assert!(app.estimate_basis.is_some());
    assert!(!app.digest_panels().side_shown());
    let shown = paint(&mut app, 100, 32);
    assert!(shown.contains("Estimate basis · Evidence"), "{shown}");
    assert!(shown.contains("Method: saved"), "{shown}");
}

#[test]
fn activity_amounts_keep_provenance_in_estimate_basis() {
    use super::super::details;
    let mut app = valued_board();
    press(&mut app, '2');
    select_worker(&mut app);
    let row = app.selected_row();
    let evidence = details::evidence(&app, 121_000, row).join("\n");
    assert!(!evidence.contains("18.2k"));
    assert!(!evidence.contains("18%"));
    for fact in [
        "$2.00 per 1M",
        "price table 2026-10-14",
        "under 1 s",
        "1–2 min",
        details::METHOD,
    ] {
        assert!(evidence.contains(fact), "{evidence}");
    }
}

#[test]
fn impact_capture_pins_the_clock_zone() {
    let app = capture_case("impact-complete", crate::look::Look::default());
    assert_eq!(
        app.local_zone
            .as_ref()
            .and_then(jiff::tz::TimeZone::iana_name),
        Some("Asia/Tokyo")
    );
}

#[test]
fn money_never_skips_an_unfit_context_field() {
    let _no_commands = crate::runner::forbid_commands();
    let mut app = capture_case("impact-complete", crate::look::Look::default());
    let mut document = valued_document();
    let template = document["members"][0].clone();
    document["members"] = app
        .view
        .as_ref()
        .unwrap()
        .home
        .as_ref()
        .unwrap()
        .workspace
        .roster
        .members
        .keys()
        .map(|id| {
            let mut member = template.clone();
            member["identityId"] = serde_json::json!(id);
            member["savings"]["estimatedInputTokensAvoided"] =
                serde_json::json!(1_000_000_000_000_000u64);
            member["savings"]["cost"]["usdMicros"] = serde_json::json!(0);
            member["savings"]["cost"]["usdMicrosPerMillion"]["input"] = serde_json::json!(0);
            member["savings"]["percent"] = serde_json::Value::Null;
            member
        })
        .collect();
    app.labels = crate::labels::Supplied::from_document("digest", &document, false);
    for width in 40..=120 {
        let line = &summary_lines(&app, width, 3)[1];
        assert!(
            !line.contains("≈ list price saved") || line.contains("Saved "),
            "money must follow context at width {width}: {line}"
        );
    }
}

/// The keyboard walk over the Activity chart at each layout width: ←→ moves a drawn
/// marker one bar, the line below names that bar, and the marker stops at both ends.
#[test]
fn activity_chart_names_the_picked_bar_and_arrows_stop_at_the_ends() {
    use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
    let _no_commands = crate::runner::forbid_commands();
    let named = |shown: &str| -> String {
        let line = shown
            .lines()
            .find(|line| line.contains("· used "))
            .unwrap_or_else(|| panic!("no bar line: {shown}"));
        let start = line[..line.find("· used ").unwrap()].rfind("▸ ").unwrap();
        line[start..].trim_end().to_owned()
    };
    for (scene, window, bars, word) in [
        ("digest-chart-day", DigestWindow::Day, 24, "hour"),
        ("digest-chart-week", DigestWindow::Week, 7, "day"),
        ("digest-chart-month", DigestWindow::Month, 30, "day"),
    ] {
        for width in [240, 160, 100] {
            let mut app = capture_case(scene, crate::look::Look::default());
            assert_eq!(app.digest_window(), window);
            app.orchestration.section = crate::board::orchestration::Section::Chart;
            let shown = paint(&mut app, width, 40);
            assert!(
                !shown.to_lowercase().contains("bucket"),
                "{scene} {width}: {shown}"
            );
            assert!(
                shown.contains(&format!("←→ {word}")),
                "{scene} {width}: {shown}"
            );
            assert_eq!(app.orchestration.chart_bars.get(), bars, "{scene} {width}");
            assert!(shown.contains('▲'), "{scene} {width}: marker");
            let latest = named(&shown);
            let mut seen = vec![latest.clone()];
            for code in [KeyCode::Left, KeyCode::Right] {
                for _ in 0..bars + 2 {
                    app.key(KeyEvent::new(code, KeyModifiers::NONE));
                    let shown = paint(&mut app, width, 40);
                    assert!(shown.contains('▲'), "{scene} {width}: marker drawn");
                    seen.push(named(&shown));
                }
                let end = if code == KeyCode::Left { 0 } else { bars - 1 };
                assert_eq!(app.orchestration.bar, Some(end), "{scene} {width}: stops");
            }
            // Each step left named a different bar until the first; then it stayed.
            let left = &seen[..bars + 3];
            assert_eq!(
                left.iter().collect::<std::collections::BTreeSet<_>>().len(),
                bars,
                "{scene} {width}: {left:?}"
            );
            assert_eq!(seen.last(), Some(&latest), "{scene} {width}");
            app.key(KeyEvent::new(KeyCode::Tab, KeyModifiers::NONE));
            assert_ne!(
                app.orchestration.focus(),
                crate::board::orchestration::Section::Chart,
                "{scene} {width}: Tab leaves the chart"
            );
        }
    }
}

#[test]
fn review_scenes_prove_unavailable_zero_timer_and_all_scope() {
    let _no_commands = crate::runner::forbid_commands();
    for (scene, expected) in [
        ("digest-zero-and-no-source", "data incomplete"),
        ("digest-all-readonly", "Agents by TOK"),
        ("digest-dollar-totals", "Saved    "),
    ] {
        let mut app = capture_case(scene, crate::look::Look::default());
        let shown = paint(&mut app, 160, 50);
        assert!(shown.contains(expected), "{scene}: {expected}: {shown}");
    }
}

/// A populated, source-shaped Digest fixture shared by the oracle and review capture.
pub(in crate::board) fn spec_fixture(look: crate::look::Look) -> crate::board::app::App {
    use crate::board::{
        limits::{Provider, Rates, Reading, Standing, Window},
        usage_report::{
            Delivery,
            model::{Pair, Traffic, Unavailable, Who},
        },
    };
    let now = 1_791_600_000_000u64;
    let mut app = capture_case("digest-populated-timer", look);
    let workspace = &mut app.view.as_mut().unwrap().home.as_mut().unwrap().workspace;
    let room = workspace.roster.squads[0].room_id.clone();
    let template = workspace.roster.members[MEMBER].clone();
    let target = workspace.rows.iter_mut().find(|(target, _)| matches!(target, crate::board::workspace::OpsTarget::Member { identity_id, .. } if identity_id == MEMBER)).unwrap();
    target.1["name"] = serde_json::json!("tui-1");
    workspace.roster.members.get_mut(MEMBER).unwrap().name = "tui-1".into();
    for i in 7..18 {
        let id = format!("40000000-0000-4000-8000-{i:012}");
        let name = if i == 16 {
            "ben".into()
        } else if i == 17 {
            "builder".into()
        } else {
            format!("agent-{i}")
        };
        let mut member = template.clone();
        member.id = id.clone();
        member.name = name.clone();
        member.activity = crate::board::activity::ObservedActivity {
            phase: if i % 2 == 0 {
                crate::board::activity::Phase::Idle
            } else {
                crate::board::activity::Phase::Working
            },
            since_ms: Some(now - (i as u64 - 6) * 3_600_000),
            last_ms: Some(now - (i as u64 - 6) * 3_600_000),
        };
        workspace.roster.members.insert(id.clone(), member);
        workspace.roster.squads[0].members.push(id.clone());
        workspace.rows.insert(
            crate::board::workspace::OpsTarget::Member {
                room_id: Some(room.clone()),
                identity_id: id.clone(),
            },
            serde_json::json!({"id":id,"name":name,"session":{"activity":{
                "state": if i % 2 == 0 { "idle" } else { "working" },
                "sinceMs": now - (i as u64 - 6) * 3_600_000
            }}}),
        );
    }
    let ids: Vec<_> = workspace.roster.members.keys().cloned().collect();
    workspace.identity_ids = ids.clone().into();
    let mut report = super::super::metrics::report(&app).unwrap().clone();
    let template = report.seats[0].clone();
    report.seats = ids
        .iter()
        .map(|id| {
            let mut seat = template.clone();
            seat.who.id = Some(id.clone());
            seat
        })
        .collect();
    app.usage_report.apply(Delivery {
        since: DigestWindow::Day.range(),
        result: Ok(report),
    });
    install_chart(&mut app, "digest-spec-review", now);
    let mut report = super::super::metrics::report(&app).unwrap().clone();
    report.unavailable = report
        .seats
        .drain(16..)
        .map(|s| Unavailable {
            who: s.who,
            reason: "no usage source".into(),
        })
        .collect();
    let selected = report
        .seats
        .iter_mut()
        .find(|s| s.who.id.as_deref() == Some(MEMBER))
        .unwrap();
    let total = selected.total();
    selected.model_totals = Some(vec![
        ("claude-opus-5-5".into(), total * 7 / 10),
        ("claude-sonnet-5-5".into(), total * 2 / 10),
        ("gpt-6-sol".into(), total - total * 9 / 10),
    ]);
    let who = |id: &String| Who {
        id: Some(id.clone()),
        name: None,
        retired: false,
    };
    report.exchange = Some(
        Traffic::from_pairs(
            now - 86_400_000,
            now,
            ids[..4]
                .iter()
                .enumerate()
                .flat_map(|(i, a)| {
                    ids[..4].iter().enumerate().map(move |(j, b)| Pair {
                        sender: who(a),
                        recipient: who(b),
                        kind: "talk".into(),
                        count: ((i + 1) * (j + 1)) as u64,
                    })
                })
                .collect::<Vec<_>>(),
        )
        .unwrap(),
    );
    app.usage_report.apply(Delivery {
        since: DigestWindow::Day.range(),
        result: Ok(report),
    });
    app.limits = Some(
        [("claude", 65.0, 0.3), ("codex", 46.0, 4.0)]
            .into_iter()
            .map(|(name, left, per_hour)| Standing {
                current: None,
                provider: Provider::named(name),
                latest: Some(Reading {
                    observed_at_ms: now - 60_000,
                    weekly: Window {
                        left,
                        resets_at_ms: now + 86_400_000,
                    },
                    short: None,
                }),
                burn: Some(0.4),
                trend: None,
                rates: Rates::measured(
                    Some(per_hour),
                    Some(per_hour),
                    Some(per_hour),
                    Some(per_hour),
                ),
            })
            .collect(),
    );
    app.home_leads.test_results(
        "33333333-3333-4333-8333-333333333333",
        serde_json::json!({
            "items":[{"requestId":"digest-spec-answer", "kind":"request",
                "sender":{"identityId":"33333333-3333-4333-8333-333333333333"},
                "recipientId": ids[8], "final":{"status":"retained","submittedAtMs":now - 60_000},
                "responsePreview":"Fixture answer", "recipientAcknowledged":true}],
            "nextBefore":null
        }),
    );
    app.workspace_reconcile();
    select_worker(&mut app);
    app
}

#[test]
fn populated_spec_fixture_draws_in_each_look_and_small_viewports() {
    for (name, look) in crate::board::home::tests::oracle::looks() {
        for (width, height) in [(160, 36), (100, 36), (80, 24), (60, 8)] {
            let mut app = spec_fixture(look);
            let shown = paint(&mut app, width, height);
            assert!(shown.contains("Digest"), "{name} {width}x{height}: {shown}");
        }
    }
}

#[test]
fn spec_fixture_has_a_timer_and_unread_observation() {
    let app = spec_fixture(crate::look::Look::default());
    let rows = app.workspace_rows();
    assert!(
        rows.iter()
            .filter_map(super::super::metrics::id)
            .any(|id| app.unread_count(id).total > 0)
    );
    let activity = super::super::metrics::activity(super::super::metrics::report(&app), &[MEMBER]);
    assert!(
        activity.iter().any(Option::is_none) && activity.iter().flatten().any(|value| *value > 0),
        "fixture must contain missing and observed hours"
    );
    let percentages = app
        .labels
        .digest()
        .unwrap()
        .0
        .members
        .values()
        .filter_map(|member| {
            member
                .savings
                .as_ref()?
                .percent
                .as_ref()
                .map(|percent| percent.basis_points)
        })
        .collect::<std::collections::BTreeSet<_>>();
    assert!(
        percentages.len() > 2,
        "fixture needs varied saved percentages"
    );
    let report = super::super::metrics::report(&app).unwrap();
    for (id, member) in &app.labels.digest().unwrap().0.members {
        assert_eq!(
            member.savings.as_ref().is_some_and(|s| s.percent.is_some()),
            report.seat(id).is_some(),
            "{id}"
        );
    }
    assert!(
        rows.iter()
            .filter_map(|row| app.activity_label_at(
                row,
                std::time::Instant::now(),
                1_791_600_000_000
            ))
            .any(|label| label.state == "idle" && label.age.is_some()),
        "fixture needs timed idle states"
    );
    let report = super::super::metrics::report(&app).unwrap();
    let ids: Vec<_> = rows.iter().filter_map(super::super::metrics::id).collect();
    let activity = super::super::metrics::activity(Some(report), &ids);
    assert!(
        activity.iter().flatten().any(|value| *value > 0),
        "all must retain sourced activity"
    );
    let patterns = report
        .seats
        .iter()
        .filter_map(|seat| seat.window_series.as_ref())
        .map(|series| {
            series
                .points
                .iter()
                .map(|point| point.complete)
                .collect::<Vec<_>>()
        })
        .collect::<std::collections::BTreeSet<_>>();
    assert!(patterns.len() > 1, "members need varied activity coverage");
}

#[test]
fn spec_list_names_activity_window_and_missing_sources() {
    let mut app = capture_case("digest-spec", crate::look::Look::default());
    let shown = paint(&mut app, 160, 36);
    assert!(
        shown.contains("1d ▾") && shown.contains("Agents by TOK"),
        "{shown}"
    );
    assert!(
        !shown.contains("more ↓ · · ="),
        "duplicate footer separator: {shown}"
    );
    assert!(
        !shown.contains("75 he…"),
        "aggregate held must fit as a number: {shown}"
    );
    let all_rows = paint(&mut app, 160, 50);
    assert!(all_rows.contains("data incomplete"), "{all_rows}");
}

#[test]
fn spec_summary_has_unit_choices_and_one_compact_allowance_row() {
    crate::status::with_now_ms(1_791_600_000_000, || {
        let mut app = capture_case("digest-spec", crate::look::Look::default());
        let shown = paint(&mut app, 160, 36);
        for expected in ["Digest ✓ on", "TOK    $", "65%", "out", "Agents by TOK"] {
            assert!(shown.contains(expected), "missing {expected}: {shown}");
        }
        let allowance = shown
            .chars()
            .collect::<Vec<_>>()
            .chunks(160)
            .map(|cells| cells.iter().collect::<String>())
            .find(|line| line.starts_with("Allowance "))
            .unwrap();
        assert!(
            !allowance.contains('…'),
            "160-column provider summaries must fit: {allowance}"
        );
    });
}

#[test]
fn aggregate_chart_keeps_observed_buckets_when_members_have_no_source() {
    use crate::board::usage_report::Delivery;

    let mut app = capture_case("digest-spec", crate::look::Look::default());
    let rows = app.workspace_rows();
    let ids: Vec<_> = rows.iter().filter_map(super::super::metrics::id).collect();
    let buckets = super::super::summary::capture_bars(&app, &ids);
    assert!(
        buckets
            .iter()
            .any(|bucket| bucket.used.is_some_and(|n| n > 0)),
        "members without a source must not erase observed chart buckets"
    );
    let total = super::super::metrics::token_text(super::super::metrics::tokens(
        super::super::metrics::report(&app),
        &ids,
    ));
    assert!(
        total.starts_with('≥'),
        "partial total must be marked: {total}"
    );
    let shown = paint(&mut app, 160, 36);
    assert!(shown.contains("Saved    "), "chart rows: {shown}");

    let mut report = super::super::metrics::report(&app).unwrap().clone();
    report.seats.clear();
    app.usage_report.apply(Delivery {
        since: DigestWindow::Day.range(),
        result: Ok(report),
    });
    let buckets = super::super::summary::capture_bars(&app, &ids);
    assert_eq!(
        buckets.len(),
        24,
        "all-absent day must retain its time buckets"
    );
    assert!(
        buckets.iter().all(|bucket| bucket.used.is_none()),
        "all-absent buckets must remain unknown"
    );
}
