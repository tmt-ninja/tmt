use super::*;

fn round_trip<F: Frame + PartialEq + std::fmt::Debug>(value: F) {
    let mut decoder = Decoder::new();
    decoder.push(&value.encode()).unwrap();
    assert_eq!(decoder.frame::<F>().unwrap(), Some(value));
    assert_eq!(decoder.frame::<F>().unwrap(), None);
}

#[test]
fn core_controls_round_trip_separately_from_attach_frames() {
    for request in [
        Control::Inspect,
        Control::Capabilities,
        Control::Terminal,
        Control::TerminalDetail,
        Control::TerminalNamedDetail,
        Control::TerminalRename(None),
        Control::TerminalRename(Some("Build shell".into())),
        Control::TerminalRun {
            owner: "11111111-1111-4111-8111-111111111111".into(),
            member_pid: 123,
            member_start: "start-token".into(),
            command: "printf '%s' 'hello world'".into(),
        },
        Control::AwaitLaunch,
        Control::WaitLauncher,
        Control::LaunchReady { pane_pid: 123 },
        Control::Capture,
        Control::Publish {
            pane_pid: 123,
            key: "binding".into(),
            marker: "marker".into(),
        },
        Control::PublishIf {
            pane_pid: 123,
            key: "binding".into(),
            expected_key: None,
            marker: "marker".into(),
        },
        Control::Clear {
            key: "binding".into(),
        },
        Control::Paste(b"two lines\nkept together".to_vec()),
        Control::Enter,
        Control::Resume,
        Control::Relaunch {
            kind: RelaunchKind::Resume,
            program: vec!["/bin/tmt".into(), "resume".into(), String::new()],
        },
        Control::Relaunch {
            kind: RelaunchKind::Shell,
            program: vec!["/bin/sh".into()],
        },
        Control::Close,
    ] {
        let frame = ClientMessage::Control(request);
        assert!((0x20..=0x32).contains(&frame.kind()));
        round_trip(frame);
    }
    for answer in [
        ControlReply::State {
            supervisor_pid: 12,
            pane_pid: 123,
            key_idle_ms: None,
            marker: None,
            paused: false,
            ended: None,
            shell: false,
            relaunching: false,
        },
        ControlReply::State {
            supervisor_pid: 12,
            pane_pid: 123,
            key_idle_ms: Some(0),
            marker: Some("marker".into()),
            paused: true,
            ended: Some(Exit::Signal(2)),
            shell: true,
            relaunching: true,
        },
        ControlReply::State {
            supervisor_pid: 12,
            pane_pid: 123,
            key_idle_ms: None,
            marker: None,
            paused: false,
            ended: Some(Exit::Code(-1)),
            shell: false,
            relaunching: false,
        },
        ControlReply::Launched("committed-marker".into()),
        ControlReply::TerminalRan(TerminalRunResult::Submitted),
        ControlReply::TerminalRan(TerminalRunResult::Stale),
        ControlReply::TerminalRan(TerminalRunResult::Busy),
        ControlReply::TerminalRan(TerminalRunResult::Ended),
        ControlReply::Applied(true),
        ControlReply::Applied(false),
        ControlReply::Capabilities {
            resume: true,
            relaunch: true,
            close: true,
            terminal: false,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: false,
        },
        ControlReply::Capabilities {
            resume: false,
            relaunch: false,
            close: false,
            terminal: false,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: false,
        },
        ControlReply::Capabilities {
            resume: true,
            relaunch: false,
            close: true,
            terminal: false,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: false,
        },
        ControlReply::Capabilities {
            resume: false,
            relaunch: false,
            close: true,
            terminal: true,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: false,
        },
        ControlReply::Terminal {
            owner: "11111111-1111-4111-8111-111111111111".into(),
            created_ms: 1_762_300_000_000,
            busy: true,
        },
        ControlReply::Terminal {
            owner: "11111111-1111-4111-8111-111111111111".into(),
            created_ms: 0,
            busy: false,
        },
        ControlReply::TerminalDetail {
            owner: "11111111-1111-4111-8111-111111111111".into(),
            created_ms: 7,
            busy: true,
            shell: Some("zsh".into()),
            program: Some("cargo".into()),
            name: Some("Build shell".into()),
        },
        ControlReply::TerminalDetail {
            owner: "11111111-1111-4111-8111-111111111111".into(),
            created_ms: 7,
            busy: false,
            shell: None,
            program: None,
            name: None,
        },
        ControlReply::Screen(String::new()),
        ControlReply::Screen("visible".into()),
        ControlReply::Error("screen exceeds capture bound".into()),
    ] {
        round_trip(ServerMessage::Control(answer));
    }
}

#[test]
fn malformed_controls_never_become_input() {
    for (kind, data) in [
        (0x20, vec![1]),
        (0x21, vec![]),
        (0x22, vec![]),
        (0x23, vec![1]),
        (0x24, vec![0; MAX_PAYLOAD + 1]),
        (0x25, vec![1]),
    ] {
        assert!(ClientMessage::read(kind, &data).is_err(), "kind={kind:x}");
    }
    assert!(ServerMessage::read(0xa1, &[2]).is_err());
    assert!(ServerMessage::read(0xa0, &[0; 16]).is_err());
}

#[test]
fn screen_dimensions_are_bounded_before_allocating_a_screen() {
    assert!(Size::new(1000, 1000).is_ok());
    assert!(Size::new(1001, 1).is_err());
    assert!(Size::new(1, 1001).is_err());
    assert!(ClientMessage::read(0x03, &[0x03, 0xe9, 0, 1]).is_err());
    assert!(ServerMessage::read(0x86, &[0, 1, 0x03, 0xe9]).is_err());
}

#[test]
fn a_core_paste_is_one_bounded_frame_even_above_the_keystroke_chunk_size() {
    round_trip(ClientMessage::Control(Control::Paste(vec![
        b'x';
        MAX_PAYLOAD
    ])));
    assert!(Control::read(0x24, &vec![b'x'; MAX_PAYLOAD + 1]).is_err());
}

#[test]
fn legacy_publish_keeps_its_original_frame_bytes() {
    let frame = ClientMessage::Control(Control::Publish {
        pane_pid: 123,
        key: "b".into(),
        marker: "m".into(),
    });
    assert_eq!(
        frame.encode(),
        vec![0x21, 0, 0, 0, 10, 0, 0, 0, 123, 0, 1, b'b', 0, 1, b'm']
    );
}

#[test]
fn resume_is_an_empty_control_frame() {
    assert_eq!(
        ClientMessage::Control(Control::Resume).encode(),
        vec![0x2b, 0, 0, 0, 0]
    );
    assert!(ClientMessage::read(0x2b, &[0]).is_err());
}

/// A supervisor started before `paused` existed outlives an upgrade: its
/// State payload has no trailing byte and must still decode, as not paused.
#[test]
fn a_state_without_the_paused_byte_decodes_as_not_paused() {
    let mut legacy = Vec::new();
    legacy.extend_from_slice(&12u32.to_be_bytes());
    legacy.extend_from_slice(&123u32.to_be_bytes());
    legacy.extend_from_slice(&u64::MAX.to_be_bytes());
    legacy.extend_from_slice(&[0, 1, b'm']);
    assert_eq!(
        ServerMessage::read(0xa0, &legacy).unwrap(),
        ServerMessage::Control(ControlReply::State {
            supervisor_pid: 12,
            pane_pid: 123,
            key_idle_ms: None,
            marker: Some("m".into()),
            paused: false,
            ended: None,
            shell: false,
            relaunching: false,
        })
    );
    for (byte, paused) in [(0u8, false), (1, true)] {
        let mut current = legacy.clone();
        current.push(byte);
        let Ok(ServerMessage::Control(ControlReply::State { paused: read, .. })) =
            ServerMessage::read(0xa0, &current)
        else {
            panic!("a current State must decode");
        };
        assert_eq!(read, paused);
    }
    // The later group is all or nothing: the seven bytes of `ended`, `shell` and
    // `relaunching` (a group without its last byte is malformed), each flag 0 or 1.
    for trailing in [
        vec![2],
        vec![0xff],
        vec![0, 0],
        vec![1, 0],
        vec![0, 0, 0, 0, 0, 0, 0],
        vec![0, 0, 0, 0, 0, 0, 0, 2],
        vec![0, 0, 0, 0, 0, 0, 2, 0],
    ] {
        let mut bad = legacy.clone();
        bad.extend_from_slice(&trailing);
        assert!(
            ServerMessage::read(0xa0, &bad).is_err(),
            "trailing={trailing:?}"
        );
    }
}

#[test]
fn capability_flags_read_every_bit_and_need_exactly_one_byte() {
    assert_eq!(
        ServerMessage::read(0xa5, &[0xff]).unwrap(),
        ServerMessage::Control(ControlReply::Capabilities {
            resume: true,
            relaunch: true,
            close: true,
            terminal: true,
            terminal_detail: true,
            terminal_run: true,
            terminal_rename: true,
            terminal_script: true,
        })
    );
    assert_eq!(
        ServerMessage::read(0xa5, &[0x80]).unwrap(),
        ServerMessage::Control(ControlReply::Capabilities {
            resume: false,
            relaunch: false,
            close: false,
            terminal: false,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: true,
        })
    );
    // A supervisor from #5926 grants resume only: Core sends it no Relaunch or Close.
    assert_eq!(
        ServerMessage::read(0xa5, &[0x01]).unwrap(),
        ServerMessage::Control(ControlReply::Capabilities {
            resume: true,
            relaunch: false,
            close: false,
            terminal: false,
            terminal_detail: false,
            terminal_run: false,
            terminal_rename: false,
            terminal_script: false,
        })
    );
    assert!(ServerMessage::read(0xa5, &[]).is_err());
    assert!(ServerMessage::read(0xa5, &[1, 0]).is_err());
}

/// A supervisor from before the kept terminal sends State with the paused byte
/// and nothing after it; one from before pausing sends neither. Both decode as
/// "not ended, no shell", and only the whole six-byte group is accepted.
#[test]
fn a_state_without_the_ended_group_decodes_as_running() {
    let mut base = Vec::new();
    base.extend_from_slice(&12u32.to_be_bytes());
    base.extend_from_slice(&123u32.to_be_bytes());
    base.extend_from_slice(&u64::MAX.to_be_bytes());
    base.extend_from_slice(&[0, 0]);
    for trailing in [vec![], vec![1]] {
        let mut payload = base.clone();
        payload.extend_from_slice(&trailing);
        let Ok(ServerMessage::Control(ControlReply::State { ended, shell, .. })) =
            ServerMessage::read(0xa0, &payload)
        else {
            panic!("an older State must decode: {trailing:?}");
        };
        assert_eq!((ended, shell), (None, false));
    }
    let current = |tail: &[u8]| {
        let mut payload = base.clone();
        payload.push(0);
        payload.extend_from_slice(tail);
        ServerMessage::read(0xa0, &payload)
    };
    let Ok(ServerMessage::Control(ControlReply::State {
        ended,
        shell,
        relaunching,
        ..
    })) = current(&[1, 0, 0, 0, 3, 1, 1])
    else {
        panic!("a current State must decode");
    };
    assert_eq!(
        (ended, shell, relaunching),
        (Some(Exit::Code(3)), true, true)
    );
    for bad in [
        &[1, 0, 0, 0][..],
        &[1, 0, 0, 0, 3, 1],
        &[3, 0, 0, 0, 0, 0, 0],
        &[0, 0, 0, 0, 1, 0, 0],
        &[1, 0, 0, 0, 0, 2, 0],
        &[1, 0, 0, 0, 0, 0, 2],
        &[1, 0, 0, 0, 0, 0, 0, 0],
    ] {
        assert!(current(bad).is_err(), "{bad:?}");
    }
}

#[test]
fn relaunch_and_close_frames_are_bounded_and_strict() {
    assert_eq!(
        ClientMessage::Control(Control::Close).encode(),
        vec![0x2d, 0, 0, 0, 0]
    );
    assert!(ClientMessage::read(0x2d, &[0]).is_err());
    let encoded = ClientMessage::Control(Control::Relaunch {
        kind: RelaunchKind::New,
        program: vec!["a".into()],
    })
    .encode();
    assert_eq!(encoded, vec![0x2c, 0, 0, 0, 6, 1, 0, 1, 0, 1, b'a']);
    for malformed in [
        // No program words, an unknown kind, an empty program name.
        vec![0, 0, 0],
        vec![3, 0, 1, 0, 1, b'a'],
        vec![0, 0, 1, 0, 0],
        // A word count larger than the words sent, and bytes after the words.
        vec![0, 0, 2, 0, 1, b'a'],
        vec![0, 0, 1, 0, 1, b'a', 0],
        // More than 256 words.
        [vec![0, 1, 1], [0u8, 1, b'a'].repeat(257)].concat(),
    ] {
        assert!(
            ClientMessage::read(0x2c, &malformed).is_err(),
            "{malformed:?}"
        );
    }
}

#[test]
fn a_terminal_reply_needs_an_owner_a_time_and_one_flag_byte() {
    let mut payload = Vec::new();
    payload.extend_from_slice(&0u16.to_be_bytes());
    payload.extend_from_slice(&7u64.to_be_bytes());
    payload.push(0);
    assert!(
        ServerMessage::read(0xa6, &payload).is_err(),
        "an empty owner"
    );
    let mut payload = Vec::new();
    payload.extend_from_slice(&1u16.to_be_bytes());
    payload.push(b'x');
    payload.extend_from_slice(&7u64.to_be_bytes());
    payload.push(2);
    assert!(
        ServerMessage::read(0xa6, &payload).is_err(),
        "a flag other than 0 or 1"
    );
    payload.pop();
    assert!(
        ServerMessage::read(0xa6, &payload).is_err(),
        "a missing flag"
    );
}

fn detail_payload(busy: u8, shell: &[u8], program: &[u8]) -> Vec<u8> {
    let mut payload = Vec::new();
    payload.extend_from_slice(&1u16.to_be_bytes());
    payload.push(b'x');
    payload.extend_from_slice(&7u64.to_be_bytes());
    payload.push(busy);
    for name in [shell, program] {
        payload.extend_from_slice(&u16::try_from(name.len()).unwrap().to_be_bytes());
        payload.extend_from_slice(name);
    }
    payload
}

fn detail_names(message: ServerMessage) -> (Option<String>, Option<String>) {
    match message {
        ServerMessage::Control(ControlReply::TerminalDetail { shell, program, .. }) => {
            (shell, program)
        }
        other => panic!("not a terminal detail: {other:?}"),
    }
}

/// The released reply to `Terminal` keeps its bytes: a released decoder refuses
/// anything after the flag byte, so the names travel only in the detail reply.
#[test]
fn the_terminal_reply_keeps_its_released_bytes_and_refuses_trailing_names() {
    let reply = ControlReply::Terminal {
        owner: "x".into(),
        created_ms: 7,
        busy: true,
    };
    let mut released = Vec::new();
    released.extend_from_slice(&1u16.to_be_bytes());
    released.push(b'x');
    released.extend_from_slice(&7u64.to_be_bytes());
    released.push(1);
    let mut payload = Vec::new();
    reply.write_payload(&mut payload);
    assert_eq!(payload, released);
    let detail = detail_payload(1, b"zsh", b"cargo");
    assert!(
        ServerMessage::read(0xa6, &detail).is_err(),
        "the owner reply with names after it is what a released client would refuse"
    );
}

#[test]
fn terminal_names_are_display_text_cleaned_on_write_and_on_read() {
    // An escape sequence in a process name never reaches a reader.
    assert_eq!(
        detail_names(
            ServerMessage::read(
                0xa7,
                &detail_payload(1, b"zsh", b"\x1b[31mcargo\x1b]0;x\x07")
            )
            .unwrap()
        ),
        (Some("zsh".into()), Some("[31mcargo]0;x".into()))
    );
    // Multibyte text is cut on a character boundary within the bound.
    let long = "編譯".repeat(20);
    let cut = display_name(&long).unwrap();
    assert!(cut.len() <= NAME_LIMIT && long.starts_with(&cut));
    assert_eq!(cut.chars().count(), NAME_LIMIT / 3);
    assert_eq!(display_name(" \u{202e}\t "), None);
    assert_eq!(display_name("  vim\u{1b} "), Some("vim".into()));
    // The writer cleans and bounds too, and drops a program while not busy.
    let reply = ControlReply::TerminalDetail {
        owner: "x".into(),
        created_ms: 7,
        busy: false,
        shell: Some(format!("\u{1b}{long}")),
        program: Some("sleep".into()),
        name: None,
    };
    let mut payload = Vec::new();
    reply.write_payload(&mut payload);
    assert_eq!(
        detail_names(ServerMessage::read(0xa7, &payload).unwrap()),
        (Some(cut), None)
    );
    // A program a peer reports while not busy is dropped on read.
    assert_eq!(
        detail_names(ServerMessage::read(0xa7, &detail_payload(0, b"", b"sleep")).unwrap()),
        (None, None)
    );
}

#[test]
fn a_terminal_detail_reply_is_strict_and_bounded() {
    assert!(
        ServerMessage::read(0xa7, &detail_payload(1, &[b'a'; NAME_LIMIT + 1], b"")).is_err(),
        "an oversized name"
    );
    assert!(
        ServerMessage::read(0xa7, &detail_payload(1, &[0xff], b"")).is_err(),
        "a name that is not UTF-8"
    );
    let mut payload = detail_payload(1, b"zsh", b"cargo");
    payload.push(0);
    assert!(
        ServerMessage::read(0xa7, &payload).is_err(),
        "trailing bytes"
    );
    payload.truncate(payload.len() - 3);
    assert!(ServerMessage::read(0xa7, &payload).is_err(), "a short name");
}

#[test]
fn terminal_run_refuses_hidden_empty_unnormalized_and_oversized_scripts() {
    for command in [
        "",
        "   ",
        " \n\t\n",
        "echo a\r",
        "echo a\recho b",
        "echo a\r\necho b",
        "echo \u{1b}[0m",
        "echo \0",
        "echo \u{202e}hidden",
    ] {
        assert!(!valid_command(command), "{command:?}");
        let frame = Control::TerminalRun {
            owner: "owner".into(),
            member_pid: 1,
            member_start: "start".into(),
            command: command.into(),
        };
        assert!(ClientMessage::read(frame.kind(), &frame.encode()[5..]).is_err());
    }
    assert!(!valid_command(&"x".repeat(COMMAND_LIMIT + 1)));
    assert!(valid_command(&"x".repeat(COMMAND_LIMIT)));
    let frame = Control::TerminalRun {
        owner: "owner".into(),
        member_pid: 1,
        member_start: "start".into(),
        command: "cd /tmp\n\tpwd".into(),
    };
    assert_eq!(
        ClientMessage::read(frame.kind(), &frame.encode()[5..]).unwrap(),
        ClientMessage::Control(frame)
    );
    assert!(ControlReply::read(0xa8, &[4]).is_err());
    assert!(ControlReply::read(0xa8, &[0, 0]).is_err());
}

#[test]
fn a_script_keeps_lines_and_tabs_normalizes_crlf_and_refuses_the_rest() {
    assert_eq!(
        script("cd /tmp\r\n\tpwd\n").as_deref(),
        Some("cd /tmp\n\tpwd\n")
    );
    assert!(
        !valid_command("cd /tmp\npwd"),
        "one-line uses stay one line"
    );
    assert!(staged("cd /tmp\npwd") && staged("printf\tx") && !staged("printf x"));
    for refused in [
        "",
        " \n\t",
        "a\rb",
        "a\u{1b}b",
        "a\u{0}b",
        "a\u{7f}b",
        "a\u{200b}b",
        "a\u{2028}b",
    ] {
        assert_eq!(script(refused), None, "{refused:?}");
    }
    let at_cap = format!("{}\r\n", "x".repeat(COMMAND_LIMIT - 1));
    assert_eq!(
        script(&at_cap).map(|s| s.len()),
        Some(COMMAND_LIMIT),
        "cap after normalization"
    );
    assert_eq!(script(&"x".repeat(COMMAND_LIMIT + 1)), None);
}

#[test]
fn stop_keys_type_only_escape_enter_or_a_short_slash_command() {
    for key in [
        StopKey::Escape,
        StopKey::Enter,
        StopKey::Command("/exit".into()),
        StopKey::Command("/quit".into()),
    ] {
        let frame = Control::StopKey {
            pid: 7,
            start: "start".into(),
            key,
        };
        assert_eq!(
            ClientMessage::read(frame.kind(), &frame.encode()[5..]).unwrap(),
            ClientMessage::Control(frame)
        );
    }
    assert!(stop_command(&format!(
        "/{}",
        "a".repeat(STOP_COMMAND_LIMIT - 1)
    )));
    for text in [
        "",
        "/",
        "exit",
        "/Exit",
        "/exit now",
        "/exit\n",
        "/e-x",
        "rm -rf /",
        &format!("/{}", "a".repeat(STOP_COMMAND_LIMIT)),
    ] {
        assert!(!stop_command(text), "{text:?}");
        let frame = Control::StopKey {
            pid: 7,
            start: "start".into(),
            key: StopKey::Command(text.into()),
        };
        assert!(
            ClientMessage::read(frame.kind(), &frame.encode()[5..]).is_err(),
            "{text:?} must be refused at decode"
        );
    }
    let no_pid = Control::StopKey {
        pid: 0,
        start: "start".into(),
        key: StopKey::Enter,
    };
    assert!(ClientMessage::read(no_pid.kind(), &no_pid.encode()[5..]).is_err());
    let mut bad_tag = Control::StopKey {
        pid: 7,
        start: "start".into(),
        key: StopKey::Enter,
    }
    .encode();
    *bad_tag.last_mut().unwrap() = 3;
    assert!(ClientMessage::read(0x33, &bad_tag[5..]).is_err());
}

#[test]
fn features_and_stop_key_replies_round_trip() {
    round_trip(ClientMessage::Control(Control::Features));
    for reply in [
        ControlReply::Features(FEATURE_STOP_KEYS),
        ControlReply::Features(u32::MAX),
        ControlReply::StopKeyed(StopKeyResult::Typed),
        ControlReply::StopKeyed(StopKeyResult::NotForeground),
        ControlReply::StopKeyed(StopKeyResult::Replaced),
        ControlReply::StopKeyed(StopKeyResult::Busy),
    ] {
        round_trip(ServerMessage::Control(reply));
    }
    assert!(ControlReply::read(0xaa, &[4]).is_err());
    assert!(ControlReply::read(0xab, &[0, 0, 1]).is_err());
}
