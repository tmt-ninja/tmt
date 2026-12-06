//! The live region replayed through a terminal model: a concurrent upgrade on a
//! short screen leaves no stale rows and keeps the plan's order (#7066).
use std::num::NonZeroU16;
use tmt_cli_style::{
    Terminal,
    progress::{Live, State, Step, StepProgress, Transfer},
};

const COLUMNS: u16 = 100;
const PLAN: [&str; 5] = [
    "Upgrading tmt 5.0.0-alpha.705",
    "Upgrading ops 0.1.0-alpha.355",
    "Upgrading colab 0.1.0-alpha.552",
    "Upgrading remote 0.1.0-alpha.343",
    "Upgrading digest 0.1.0-alpha.68",
];

/// Every line the terminal holds, scrollback first.
fn lines(parser: &mut vt100::Parser) -> Vec<String> {
    let rows = usize::from(parser.screen().size().0.get());
    parser.screen_mut().set_scrollback(usize::MAX);
    let mut offset = parser.screen().scrollback();
    let mut lines = Vec::new();
    while offset > 0 {
        let take = offset.min(rows);
        lines.extend(parser.screen().rows(0, COLUMNS).take(take));
        offset -= take;
        parser.screen_mut().set_scrollback(offset);
    }
    lines.extend(parser.screen().rows(0, COLUMNS));
    lines
}

fn step(live: &mut Live, block: usize, step: Step, state: State, received: u64) {
    live.block(block).update(StepProgress {
        step,
        state,
        transfer: (step == Step::Download).then_some(Transfer {
            received_bytes: received,
            total_bytes: Some(10_000_000),
            elapsed: std::time::Duration::from_secs(1),
        }),
        detail: if state == State::Done { "ready" } else { "" },
    });
}

/// The CLI finishes alone, then four extensions download together, started out
/// of plan order, and finish in another order. Each frame goes to the model.
fn upgrade(rows: u16) -> (vt100::Parser, Vec<Vec<String>>) {
    let mut parser = vt100::Parser::new(
        NonZeroU16::new(rows).unwrap(),
        NonZeroU16::new(COLUMNS).unwrap(),
        1_000,
    );
    let mut live = Live::new(true);
    live.height(Some(rows));
    let terminal = Terminal {
        width: Some(COLUMNS),
        ..Terminal::PLAIN
    };
    let mut frames = Vec::new();
    let mut draw = |live: &mut Live, parser: &mut vt100::Parser| {
        let mut bytes = Vec::new();
        live.write(&mut bytes, terminal).unwrap();
        parser.process(&bytes);
        frames.push(lines(parser));
    };
    let cli = live.add_ranked(PLAN[0], 0);
    step(&mut live, cli, Step::Download, State::Running, 0);
    draw(&mut live, &mut parser);
    step(&mut live, cli, Step::Download, State::Done, 10_000_000);
    step(&mut live, cli, Step::Activate, State::Done, 0);
    draw(&mut live, &mut parser);
    let mut blocks = [0; 5];
    for planned in [2, 1, 4, 3] {
        blocks[planned] = live.add_ranked(PLAN[planned], planned);
        step(
            &mut live,
            blocks[planned],
            Step::Download,
            State::Running,
            0,
        );
        draw(&mut live, &mut parser);
    }
    for (tick, received) in (1..=4u64).map(|tick| (tick, tick * 2_500_000)) {
        live.frame(tick as usize);
        for block in &blocks[1..] {
            step(&mut live, *block, Step::Download, State::Running, received);
        }
        draw(&mut live, &mut parser);
    }
    for planned in [3, 1, 4, 2] {
        step(
            &mut live,
            blocks[planned],
            Step::Download,
            State::Done,
            10_000_000,
        );
        step(&mut live, blocks[planned], Step::Activate, State::Done, 0);
        draw(&mut live, &mut parser);
    }
    (parser, frames)
}

#[test]
fn a_short_screen_shows_each_product_once_in_plan_order_on_every_frame() {
    for rows in [8, 12] {
        let (_, frames) = upgrade(rows);
        for (index, frame) in frames.iter().enumerate() {
            for title in PLAN {
                let name = title.split(' ').nth(1).unwrap();
                let shown = frame
                    .iter()
                    .filter(|line| line.contains(&format!("Upgrading {name} ")))
                    .count();
                assert!(
                    shown <= 1,
                    "{rows} rows, frame {index}: {title} {shown}×\n{frame:#?}"
                );
            }
        }
        let last = frames.last().unwrap();
        let positions: Vec<_> = PLAN
            .iter()
            .map(|title| last.iter().position(|line| line.contains(title)).unwrap())
            .collect();
        assert!(
            positions.windows(2).all(|pair| pair[0] < pair[1]),
            "{rows} rows: plan order {positions:?}\n{last:#?}"
        );
        assert!(
            last.iter().filter(|line| line.contains("ready")).count() >= 5,
            "{rows} rows: every product ends finished\n{last:#?}"
        );
    }
}

#[test]
fn a_tall_screen_keeps_the_full_blocks() {
    let (mut parser, _) = upgrade(40);
    let all = lines(&mut parser);
    assert_eq!(parser.screen().scrollback(), 0);
    for title in PLAN {
        let at = all.iter().position(|line| line.contains(title)).unwrap();
        assert!(all[at + 1].contains("Download"), "{all:#?}");
        assert!(all[at + 3].contains("Activate"), "{all:#?}");
    }
}

#[test]
fn a_screen_too_short_for_one_row_each_or_of_unknown_height_appends() {
    for rows in [Some(4), None] {
        let mut live = Live::new(true);
        live.height(rows);
        let blocks: Vec<_> = PLAN
            .iter()
            .enumerate()
            .map(|(rank, title)| live.add_ranked(title, rank))
            .collect();
        let mut bytes = Vec::new();
        for tick in 0..3u64 {
            live.frame(tick as usize);
            for block in &blocks {
                step(&mut live, *block, Step::Download, State::Running, tick);
            }
            live.write(&mut bytes, Terminal::PLAIN).unwrap();
        }
        let text = String::from_utf8(bytes).unwrap();
        assert!(
            !text.contains("\x1b["),
            "{rows:?}: no cursor movement: {text:?}"
        );
        for title in PLAN {
            assert_eq!(text.matches(title).count(), 1, "{rows:?}: {text}");
        }
    }
}
