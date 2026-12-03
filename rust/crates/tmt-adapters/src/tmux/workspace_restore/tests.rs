use super::*;

#[test]
fn nested_command_quotes_literal_bytes_without_expanding_saved_data() {
    // Multibyte fixture bytes verify literal UTF-8 preservation by the tmux lexer.
    let value = "'\"$HOME;#(touch /tmp/no)\n\\日本";
    let encoded = command(&[value.into()]);
    assert!(!encoded.contains("$HOME"));
    assert!(!encoded.contains("#("));
    assert!(!encoded.contains('\n'));
    let decoded: Vec<_> = encoded.as_bytes()[1..encoded.len() - 1]
        .as_chunks::<4>()
        .0
        .iter()
        .map(|chunk| u8::from_str_radix(std::str::from_utf8(&chunk[1..]).unwrap(), 8).unwrap())
        .collect();
    assert_eq!(decoded, value.as_bytes());
    assert_eq!(format_literal("#(test)#{pid}"), "##(test)##{pid}");
    assert_eq!(argv_literal("literal\\;"), "literal\\\\;");
}

#[test]
fn revival_startup_preserves_literal_hash_arguments_and_expands_only_cwd() {
    let argv = vec![
        "/tmt".into(),
        "workspace-board".into(),
        "ui".into(),
        "literal '$()#{pid};\n".into(),
    ];
    let args = respawn_args("%4", "/tmp/#{pid}", "/bin/sh", &argv);
    assert_eq!(
        &args[..6],
        ["respawn-pane", "-k", "-t", "%4", "-c", "/tmp/##{pid}"]
    );
    assert_eq!(&args[6..8], ["/bin/sh", "-c"]);
    assert_eq!(
        args[8],
        "'/tmt' 'workspace-board' 'ui' 'literal '\\''$()#{pid};\n'; exec '/bin/sh'"
    );
    // The nested lexer encoding keeps these bytes out of format evaluation.
    let encoded = command(&args);
    assert!(!encoded.contains("#{pid}"));
    assert!(!encoded.contains("$()"));
}

#[test]
fn revival_shell_command_preserves_posix_arguments_and_executes_return_command() {
    let literal = "'\"$()#{pid};\n\\literal";
    let argv = vec!["printf".into(), "%s".into(), literal.into()];
    let args = respawn_args("%4", "/tmp", "/bin/echo", &argv);
    let output = std::process::Command::new("/bin/sh")
        .args(["-c", &args[8]])
        .output()
        .unwrap();
    assert!(output.status.success());
    assert_eq!(output.stdout, format!("{literal}\n").as_bytes());
    assert!(output.stderr.is_empty());
    assert_eq!(
        posix_quote("/path/to/user's shell"),
        "'/path/to/user'\\''s shell'"
    );
}

#[test]
fn revival_never_starts_an_unowned_or_replaced_pane_process() {
    let saved = snapshot();
    let layout = LayoutRestore {
        server: Some((ProcessIncarnation::new(10, "owned-start").unwrap(), 22)),
        ..Default::default()
    };
    let tmux = Tmux::new(Runner::default());
    let mut pane = RestoredPane {
        recorded: "%1".into(),
        native: "%4".into(),
        shell: None,
    };
    let argv = vec!["/tmt".into(), "resume".into(), "identity".into()];
    let deadline = Instant::now() + Duration::from_secs(1);
    assert!(
        tmux.workspace_start_pane(&saved, &layout, &pane, &argv, deadline)
            .is_err()
    );
    pane.shell = Some(ProcessIncarnation::new(20, "older-shell").unwrap());
    assert!(
        tmux.workspace_start_pane(&saved, &layout, &pane, &argv, deadline)
            .is_err()
    );
    assert!(tmux.runner.scripted.calls.borrow().is_empty());
}

#[test]
fn only_selected_created_panes_keep_revival_shell_ownership() {
    let tmux = Tmux::new(Runner::default());
    let targets = vec!["%1".into()];
    let mut owner = restore(&tmux);
    owner.revival_panes = &targets;
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    owner.remember_pane("%1", &created);
    owner.remember_pane("%2", &created);
    assert_eq!(
        owner.outcome.panes[0].shell.as_ref(),
        Some(&created.process)
    );
    assert!(owner.outcome.panes[1].shell.is_none());
}

use crate::{
    process::{CommandError, CommandOutput, CommandRequest},
    scripted_runner::{ScriptedRunner, failure},
};
use std::{cell::Cell, time::Duration};

#[derive(Default)]
struct Runner {
    scripted: ScriptedRunner,
    replaced: Cell<bool>,
}
impl CommandRunner for Runner {
    fn process_observation(&self, pid: u64, _: Instant) -> Option<ProcessObservation> {
        Some(ProcessObservation::Live(
            ProcessIncarnation::new(
                pid,
                if self.replaced.get() {
                    "replacement"
                } else {
                    "owned-start"
                },
            )
            .unwrap(),
        ))
    }
    fn execute(&self, request: CommandRequest<'_>) -> Result<CommandOutput, CommandError> {
        self.scripted.execute(request)
    }
}
fn restore(tmux: &Tmux<Runner>) -> Restore<'_, Runner> {
    Restore {
        tmux,
        socket: "/tmp/selected",
        deadline: Instant::now() + Duration::from_secs(5),
        fence: Some(Fence {
            server: ProcessIncarnation::new(10, "owned-start").unwrap(),
            native_start: 22,
        }),
        windows: HashMap::new(),
        panes: HashMap::new(),
        cwd: HashMap::new(),
        outcome: LayoutRestore::default(),
        revival_panes: &[],
    }
}
fn created_output(session: u64, window: u64, pane: u64, index: u64) -> String {
    format!(
        "/tmp/selected{SEP}10{SEP}22{SEP}${session}{SEP}@{window}{SEP}%{pane}{SEP}20{SEP}{index}\n"
    )
}
fn snapshot() -> WorkspaceSnapshot {
    use tmt_core::workspace::*;
    WorkspaceSnapshot {
        captured_at_ms: 1,
        server: WorkspaceServer {
            socket: "/tmp/selected".into(),
            process: ProcessIncarnation::new(99, "historical").unwrap(),
            id: None,
        },
        sessions: vec![WorkspaceSession {
            id: "$1".into(),
            name: "workspace".into(),
            windows: vec![WindowLink {
                index: 0,
                window: "@1".into(),
                active: true,
            }],
        }],
        windows: vec![WorkspaceWindow {
            id: "@1".into(),
            name: "shell".into(),
            layout: "b25e,80x24,0,0,1".into(),
            visible_layout: "b25e,80x24,0,0,1".into(),
            width: 80,
            height: 24,
            active_pane: "%1".into(),
        }],
        panes: vec![WorkspacePane {
            id: "%1".into(),
            window: "@1".into(),
            index: 0,
            left: 0,
            top: 0,
            width: 80,
            height: 24,
            cwd: "/tmp".into(),
            identity: None,
            command: None,
        }],
    }
}

#[test]
fn invalid_saved_layout_refuses_before_any_host_operation() {
    let tmux = Tmux::new(Runner::default());
    let mut saved = snapshot();
    saved.windows[0].layout = "bad".into();
    assert!(
        tmux.workspace_restore_layout(&saved, Instant::now() + Duration::from_secs(1), &[])
            .is_err()
    );
    assert!(tmux.runner.scripted.calls.borrow().is_empty());
}

#[test]
fn native_server_replacement_refuses_before_effect_and_tmux_false_guard_is_observable() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    tmux.runner.replaced.set(true);
    assert!(
        owner
            .guard(
                Some("%7"),
                &[],
                vec!["select-pane".into(), "-t".into(), "%7".into()]
            )
            .is_err()
    );
    assert!(tmux.runner.scripted.calls.borrow().is_empty());
    tmux.runner.replaced.set(false);
    tmux.runner
        .scripted
        .push_output(format!("{REFUSED}\n").into_bytes(), vec![]);
    assert!(
        owner
            .guard(
                Some("%7"),
                &[],
                vec!["select-pane".into(), "-t".into(), "%7".into()]
            )
            .is_err()
    );
    let calls = tmux.runner.scripted.calls.borrow();
    assert_eq!(
        &calls[0].args[..7],
        ["-u", "-S", "/tmp/selected", "if-shell", "-F", "-t", "%7"]
    );
    assert!(calls[0].args[7].contains("#{pid},10"));
    assert!(calls[0].args[7].contains("#{start_time},22"));
}

#[test]
fn returned_coordinates_are_validated_and_never_adopt_snapshot_incarnation() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let new = owner.created(&created_output(2, 3, 4, 5)).unwrap();
    assert_eq!(
        (&new.session, &new.window, &new.pane, new.index),
        (&"$2".into(), &"@3".into(), &"%4".into(), 5)
    );
    for wrong in [
        created_output(2, 3, 4, 5).replace("/tmp/selected", "/tmp/foreign"),
        created_output(2, 3, 4, 5).replace("@3", "old:target"),
        created_output(2, 3, 4, 5).replace(&format!("{SEP}22{SEP}"), &format!("{SEP}23{SEP}")),
    ] {
        assert!(owner.created(&wrong).is_err());
    }
}

#[test]
fn successful_link_is_required_before_bootstrap_removal_and_failed_link_retains_it() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let saved = snapshot();
    let plan = layout_creation(&saved, &[]).unwrap();
    owner.windows.insert(0, "@3".into());
    let links = vec![tmt_core::workspace::layout::WorkspaceLayoutLink {
        index: 0,
        window: 0,
        create: false,
        active: true,
    }];
    tmux.runner
        .scripted
        .push_output(created_output(2, 4, 5, 1).into_bytes(), vec![]);
    // The session is marked unfinished before anything is linked into it.
    tmux.runner.scripted.push_output(Vec::new(), vec![]);
    tmux.runner
        .scripted
        .results
        .borrow_mut()
        .push_back(Err(failure(false)));
    let mut record = RestoredSession {
        recorded: "$1".into(),
        name: "workspace".into(),
        action: "partial".into(),
        native: None,
        restored_as: None,
        retained_bootstrap: None,
        retained_reason: None,
    };
    assert!(
        owner
            .session(
                &plan,
                "workspace",
                None,
                Some(1),
                &links,
                "1/$1",
                &mut record
            )
            .is_err()
    );
    assert_eq!(record.native.as_deref(), Some("$2"));
    assert_eq!(record.retained_bootstrap.as_deref(), Some("%5"));
    let calls = tmux.runner.scripted.calls.borrow();
    assert_eq!(calls.len(), 3);
    assert_eq!(
        &calls[1].args[calls[1].args.len() - 2],
        &command(&[
            "set-option".into(),
            "-t".into(),
            "$2".into(),
            "@tmt.restored".into(),
            "unfinished".into()
        ])
    );
    let branch = &calls[2].args[calls[2].args.len() - 2];
    assert_eq!(
        branch,
        &command(&[
            "link-window".into(),
            "-d".into(),
            "-s".into(),
            "@3".into(),
            "-t".into(),
            "$2:0".into()
        ])
    );
}

#[test]
fn bootstrap_pid_or_process_mismatch_removes_nothing() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    tmux.runner.replaced.set(true);
    assert!(matches!(
        owner.remove_bootstrap(&created),
        Ok(Removal::Kept(_))
    ));
    assert!(tmux.runner.scripted.calls.borrow().is_empty());
    tmux.runner.replaced.set(false);
    tmux.runner.scripted.push_output(
        format!("%4{SEP}99{SEP}/dev/tty{SEP}/bin/sh -i\n").into_bytes(),
        vec![],
    );
    assert!(matches!(
        owner.remove_bootstrap(&created),
        Ok(Removal::Kept(_))
    ));
    assert_eq!(tmux.runner.scripted.calls.borrow().len(), 1);
    assert_eq!(
        tmux.runner.scripted.calls.borrow()[0].args[8],
        command(&[
            "display-message".into(),
            "-p".into(),
            "-t".into(),
            "%4".into(),
            [
                "#{pane_id}",
                "#{pane_pid}",
                "#{pane_tty}",
                "#{pane_start_command}"
            ]
            .join(SEP)
        ])
    );
}

#[test]
fn directory_readback_refuses_silent_tmux_fallback_and_preserves_literal_newlines() {
    let tmux = Tmux::new(Runner::default());
    // A spent settle bound leaves one read, so the fallback refuses on it.
    let owner = restore(&tmux);
    tmux.runner
        .scripted
        .push_output(b"/fallback\n".to_vec(), vec![]);
    let refused = owner
        .settle_cwd("%7", "/recorded", Instant::now())
        .unwrap_err()
        .to_string();
    assert!(
        refused.contains("opened in /fallback instead of /recorded"),
        "{refused}"
    );
    tmux.runner
        .scripted
        .push_output(b"/recorded\nnewline;\n".to_vec(), vec![]);
    assert!(owner.verify_cwd("%7", "/recorded\nnewline;").is_ok());
    assert_eq!(tmux.runner.scripted.calls.borrow().len(), 2);
}

/// #7162: tmux returns from `split-window` before the pane's `chdir`, so the first read can
/// show the server's directory. The pane is read again until it reports the saved one.
#[test]
fn a_pane_read_before_its_chdir_is_read_again_until_it_settles() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    for read in ["/server-cwd\n", "/server-cwd\n", "/recorded\n"] {
        tmux.runner
            .scripted
            .push_output(read.as_bytes().to_vec(), vec![]);
    }
    owner.verify_cwd("%7", "/recorded").unwrap();
    let calls = tmux.runner.scripted.calls.borrow();
    // The same fenced read of the same pane, three times.
    assert_eq!(calls.len(), 3);
    assert!(calls.iter().all(|call| call.args == calls[0].args));
    assert!(calls[0].args.iter().any(|arg| arg == "%7"));
}

/// A pane that never reaches its directory refuses once the settle bound has passed, with the
/// last path it reported, and is not read after that.
#[test]
fn a_pane_that_never_settles_refuses_with_its_last_path_after_the_bound() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    let start = Instant::now();
    for _ in 0..64 {
        tmux.runner
            .scripted
            .push_output(b"/elsewhere\n".to_vec(), vec![]);
    }
    let refused = owner
        .settle_cwd("%7", "/recorded", start + Duration::from_millis(60))
        .unwrap_err()
        .to_string();
    assert!(start.elapsed() >= Duration::from_millis(60));
    assert!(
        refused.contains("opened in /elsewhere instead of /recorded"),
        "{refused}"
    );
    let reads = tmux.runner.scripted.calls.borrow().len();
    // A runner stall can leave a single read before the bound; the queue is never drained.
    assert!((1..64).contains(&reads), "{reads}");
}

#[test]
fn stale_socket_requires_kernel_refusal_and_leaves_live_and_closed_inodes_untouched() {
    use std::{
        os::unix::{fs::MetadataExt, net::UnixListener},
        path::PathBuf,
    };
    struct OwnedSocket(PathBuf);
    impl Drop for OwnedSocket {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(&self.0);
        }
    }
    let path = OwnedSocket(PathBuf::from(format!(
        "/tmp/tmt-restore-{}.sock",
        uuid::Uuid::new_v4()
    )));
    let listener = UnixListener::bind(&path.0).unwrap();
    let before = std::fs::metadata(&path.0).unwrap().ino();
    let deadline = Instant::now() + Duration::from_secs(1);
    assert!(!stale_socket(path.0.to_str().unwrap(), deadline));
    assert_eq!(std::fs::metadata(&path.0).unwrap().ino(), before);
    let tmux = Tmux::new(Runner::default());
    let mut saved = snapshot();
    saved.server.socket = path.0.to_str().unwrap().into();
    tmux.runner.scripted.results.borrow_mut().push_back(Err(
        crate::scripted_runner::failure_with_kind(
            crate::process::CommandFailure::Exit {
                code: Some(1),
                signal: None,
            },
            false,
        ),
    ));
    assert!(
        tmux.workspace_restore_layout(&saved, deadline, &[])
            .is_err()
    );
    assert_eq!(tmux.runner.scripted.calls.borrow().len(), 1);
    assert_eq!(std::fs::metadata(&path.0).unwrap().ino(), before);
    drop(listener);
    assert!(stale_socket(path.0.to_str().unwrap(), deadline));
    assert_eq!(std::fs::metadata(&path.0).unwrap().ino(), before);
    assert!(!stale_socket(path.0.to_str().unwrap(), Instant::now()));
    assert!(!stale_socket(
        "/tmp/nonexistent-tmt-restore-socket",
        deadline
    ));
}

#[test]
fn bootstrap_with_a_different_start_command_is_retained_before_terminal_or_kill_checks() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    tmux.runner.scripted.push_output(
        format!("%4{SEP}20{SEP}/dev/tty{SEP}/bin/sh user-script\n").into_bytes(),
        vec![],
    );
    assert!(matches!(
        owner.remove_bootstrap(&created),
        Ok(Removal::Kept(_))
    ));
    assert_eq!(tmux.runner.scripted.calls.borrow().len(), 1);
}

#[test]
fn commandless_user_window_guard_has_one_literal_final_cwd_word() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    tmux.runner.scripted.push_output(Vec::new(), Vec::new());
    owner
        .guard(
            None,
            &[],
            vec![
                "new-window".into(),
                "-d".into(),
                "-t".into(),
                "$2:0".into(),
                "-n".into(),
                "literal;$name".into(),
                "-c".into(),
                "/tmp/'$cwd\n;".into(),
            ],
        )
        .unwrap();
    let calls = tmux.runner.scripted.calls.borrow();
    assert_eq!(
        &calls[0].args[..5],
        ["-u", "-S", "/tmp/selected", "if-shell", "-F"]
    );
    assert_eq!(
        calls[0].args[6],
        r#""\156\145\167\055\167\151\156\144\157\167" "\055\144" "\055\164" "\044\062\072\060" "\055\156" "\154\151\164\145\162\141\154\073\044\156\141\155\145" "\055\143" "\057\164\155\160\057\047\044\143\167\144\012\073""#
    );
    assert_eq!(
        calls[0].args[7],
        "display-message -p tmt-workspace-effect-refused"
    );
    assert!(SEP.bytes().all(|byte| byte.is_ascii_graphic()));
}

#[test]
fn owned_window_layout_detection_is_fenced_and_precedes_application() {
    let live_json = r#"{"V":2,"L":{"t":"p","w":80,"h":24,"x":0,"y":0,"i":0,"I":"%4"}}"#;
    for live in ["b25e,80x24,0,0,1", live_json, "unrecognized", REFUSED] {
        let tmux = Tmux::new(Runner::default());
        let mut owner = restore(&tmux);
        let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
        let saved = snapshot();
        let prepared = tmt_core::workspace::layout::prepare_layout(&saved).unwrap();
        // cwd readback, border status, manual sizing and resize precede detection; the size
        // override is released last, whether or not the layout was applied.
        for output in ["/tmp\n", "", "", "", live, "", "", ""] {
            tmux.runner
                .scripted
                .push_output(output.as_bytes().to_vec(), vec![]);
        }
        let result = owner.window(0, &prepared[0], &created);
        let calls = tmux.runner.scripted.calls.borrow();
        let detection = &calls[4];
        assert_eq!(
            &detection.args[..7],
            ["-u", "-S", "/tmp/selected", "if-shell", "-F", "-t", "%4"]
        );
        assert!(detection.args[7].contains("#{==:#{pid},10}"));
        assert!(detection.args[7].contains("#{==:#{start_time},22}"));
        assert!(detection.args[7].contains("#{==:#{window_id},@3}"));
        assert_eq!(
            detection.args[8],
            command(&[
                "display-message".into(),
                "-p".into(),
                "-t".into(),
                "@3".into(),
                "#{window_layout}".into()
            ])
        );
        if live == "unrecognized" || live == REFUSED {
            assert!(result.is_err());
            assert_eq!(calls.len(), 6);
            assert_eq!(calls[5].args[8], release_command("@3"));
        } else {
            assert!(result.is_ok());
            let layout = if live == live_json {
                r#"{"V":2,"L":{"t":"p","w":80,"h":24,"x":0,"y":0,"i":0,"I":"%1"}}"#
            } else {
                "b25e,80x24,0,0,1"
            };
            assert_eq!(
                calls[5].args[8],
                command(&[
                    "select-layout".into(),
                    "-t".into(),
                    "@3".into(),
                    layout.into()
                ])
            );
            assert_eq!(calls.len(), 8);
            assert_eq!(calls[7].args[8], release_command("@3"));
        }
    }
}

/// The only command that gives a window its size back.
fn release_command(window: &str) -> String {
    command(&[
        "set-option".into(),
        "-wu".into(),
        "-t".into(),
        window.into(),
        "window-size".into(),
    ])
}

fn scripted_window(
    outputs: &[Result<&'static str, CommandError>],
) -> (Tmux<Runner>, Result<(), TmuxError>) {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    let saved = snapshot();
    let prepared = tmt_core::workspace::layout::prepare_layout(&saved).unwrap();
    for output in outputs {
        match output {
            Ok(text) => tmux
                .runner
                .scripted
                .push_output(text.as_bytes().to_vec(), vec![]),
            Err(_) => tmux
                .runner
                .scripted
                .results
                .borrow_mut()
                .push_back(Err(failure(false))),
        }
    }
    let result = owner.window(0, &prepared[0], &created);
    (tmux, result)
}

/// Whether the recorded guarded commands start with exactly these tmux commands, in order.
fn ran_in_order(tmux: &Tmux<Runner>, names: &[&str]) -> bool {
    let calls = tmux.runner.scripted.calls.borrow();
    calls.len() == names.len()
        && calls
            .iter()
            .zip(names)
            .all(|(call, name)| call.args[8].starts_with(&command(&[(*name).into()])))
}

#[test]
fn the_size_override_is_released_once_after_the_layout_and_selection() {
    let (tmux, result) = scripted_window(&[
        Ok("/tmp\n"),
        Ok(""),
        Ok(""),
        Ok(""),
        Ok("b25e,80x24,0,0,1"),
        Ok(""),
        Ok(""),
        Ok(""),
    ]);
    result.unwrap();
    assert!(ran_in_order(
        &tmux,
        &[
            "display-message",
            "set-option",
            "set-option",
            "resize-window",
            "display-message",
            "select-layout",
            "select-pane",
            "set-option"
        ]
    ));
    let calls = tmux.runner.scripted.calls.borrow();
    // Every release is scoped to the one window this restore created.
    assert_eq!(calls[7].args[8], release_command("@3"));
    assert_eq!(
        calls
            .iter()
            .filter(|call| call.args[8].contains(&command(&["window-size".into()])))
            .count(),
        2
    );
}

#[test]
fn a_failed_step_after_the_override_still_releases_it_and_keeps_its_own_error() {
    // The layout read fails: the window is half built, but must follow its clients again.
    let (tmux, result) =
        scripted_window(&[Ok("/tmp\n"), Ok(""), Ok(""), Ok(""), Ok(REFUSED), Ok("")]);
    let error = result.unwrap_err();
    assert!(
        error.to_string().contains("no longer"),
        "the layout step's own refusal is reported, got: {error}"
    );
    assert_eq!(
        tmux.runner.scripted.calls.borrow().last().unwrap().args[8],
        release_command("@3")
    );
}

#[test]
fn a_release_that_fails_does_not_hide_the_original_failure_but_does_fail_a_clean_restore() {
    // Original failure wins over a failing release.
    let (_, result) = scripted_window(&[
        Ok("/tmp\n"),
        Ok(""),
        Ok(""),
        Ok(""),
        Ok(REFUSED),
        Err(failure(false)),
    ]);
    assert!(
        result.unwrap_err().to_string().contains("no longer"),
        "the release failure must not replace the layout failure"
    );
    // A restore that only fails to release reports that failure.
    let (_, result) = scripted_window(&[
        Ok("/tmp\n"),
        Ok(""),
        Ok(""),
        Ok(""),
        Ok("b25e,80x24,0,0,1"),
        Ok(""),
        Ok(""),
        Err(failure(false)),
    ]);
    assert!(result.is_err());
}

#[test]
fn a_failing_resize_still_releases_the_override_it_may_have_set() {
    let (tmux, result) =
        scripted_window(&[Ok("/tmp\n"), Ok(""), Ok(""), Err(failure(false)), Ok("")]);
    assert!(result.is_err());
    assert_eq!(
        tmux.runner.scripted.calls.borrow().last().unwrap().args[8],
        release_command("@3")
    );
}

#[test]
fn the_release_runs_after_the_restore_deadline_has_passed() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    owner.deadline = Instant::now() - Duration::from_secs(1);
    let past = owner.deadline;
    tmux.runner.scripted.push_output(vec![], vec![]);
    owner.release_window_size(&created).unwrap();
    let calls = tmux.runner.scripted.calls.borrow();
    assert!(calls[0].deadline > Instant::now());
    assert_eq!(
        owner.deadline, past,
        "the restore's own deadline is unchanged"
    );
}

fn live_row(
    name: &str,
    session: u64,
    window: u64,
    pane: u64,
    agent: &str,
    command: &str,
    marker: &str,
) -> String {
    let control = u8::from(name.chars().any(char::is_control));
    format!(
        "{control}{SEP}{name}{SEP}${session}{SEP}{window}{SEP}%{pane}{SEP}{agent}{SEP}{command}{SEP}{marker}\n"
    )
}

#[test]
fn live_sessions_are_told_apart_by_what_is_in_them() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    let rows = [
        // The server's fresh default: one window, one pane, nothing bound.
        live_row("0", 0, 4, 0, "", "", ""),
        // One pane, but an agent lives there.
        live_row("agent", 1, 0, 1, "alice", "", ""),
        // Two panes in one window.
        live_row("split", 2, 0, 2, "", "", ""),
        live_row("split", 2, 0, 3, "", "", ""),
        // Made by a restore, whose marker is recorded under a new name.
        live_row("work-restored", 3, 0, 4, "", "", "7/$1"),
        // A name no saved session can share.
        live_row("bad\nname", 4, 0, 5, "", "", ""),
    ]
    .concat();
    tmux.runner.scripted.push_output(rows.into_bytes(), vec![]);
    let live = owner.inspect_live().unwrap();
    assert_eq!(
        live.sessions,
        vec![
            LiveSession::Fresh {
                name: "0".into(),
                window_index: 4,
            },
            LiveSession::InUse("agent".into()),
            LiveSession::InUse("split".into()),
            LiveSession::Restored {
                name: "work-restored".into(),
                marker: "7/$1".into(),
            },
        ]
    );
    assert_eq!(live.fresh["0"], ("$0".to_owned(), "%0".to_owned()));
}

#[test]
fn a_shapeless_session_list_is_refused_with_its_cause() {
    let tmux = Tmux::new(Runner::default());
    let owner = restore(&tmux);
    tmux.runner
        .scripted
        .push_output(b"not\x1ffields\n".to_vec(), vec![]);
    let error = owner.inspect_live().err().unwrap();
    assert!(error.to_string().contains("unexpected"), "{error}");
}

#[test]
fn a_missing_directory_falls_back_to_the_nearest_existing_parent() {
    let directory = crate::test_support::TestDirectory::new();
    let existing = directory.path.join("here");
    std::fs::create_dir(&existing).unwrap();
    let gone = existing.join("gone").join("deeper");
    let gone = gone.to_str().unwrap();
    assert_eq!(nearest_directory(gone), existing.to_str().unwrap());
    // Nothing above exists but the root: home is next, then `/`.
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    owner.choose_cwd("%1", existing.to_str().unwrap());
    owner.choose_cwd("%2", gone);
    assert_eq!(owner.outcome.fallbacks.len(), 1);
    assert_eq!(owner.outcome.fallbacks[0].pane, "%2");
    assert_eq!(owner.outcome.fallbacks[0].wanted, gone);
    assert_eq!(owner.outcome.fallbacks[0].used, existing.to_str().unwrap());
    assert!(!nearest_directory("/no/such/place").is_empty());
}

#[test]
fn a_directory_reached_through_a_link_is_the_same_directory() {
    let directory = crate::test_support::TestDirectory::new();
    let real = directory.path.join("real");
    std::fs::create_dir(&real).unwrap();
    let link = directory.path.join("link");
    std::os::unix::fs::symlink(&real, &link).unwrap();
    assert!(same_directory(
        link.to_str().unwrap(),
        real.to_str().unwrap()
    ));
    assert!(!same_directory(
        directory.path.to_str().unwrap(),
        real.to_str().unwrap()
    ));
}

#[test]
fn a_failed_session_says_how_to_clear_what_it_left() {
    let mut record = RestoredSession {
        recorded: "$1".into(),
        name: "work".into(),
        action: "partial".into(),
        native: None,
        restored_as: None,
        retained_bootstrap: None,
        retained_reason: None,
    };
    assert_eq!(partial_note(&record, false), "");
    record.native = Some("$4".into());
    assert!(partial_note(&record, false).contains("Session work ($4) was left part restored"));
    record.restored_as = Some("work-restored".into());
    assert!(partial_note(&record, false).contains("Session work-restored ($4)"));
    // A merge never advises closing the user's own session, only the windows added to it.
    let merged = partial_note(&record, true);
    assert!(!merged.contains("close that session"), "{merged}");
    assert!(merged.contains("work-restored"), "{merged}");
}

#[test]
fn the_placeholder_shell_is_proven_without_its_name() {
    // macOS reports `bash` for /bin/sh -i and Linux `sh` or `dash`: no name may be required.
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    let checks = bootstrap_checks(&created)
        .into_iter()
        .map(|(_, test)| test)
        .collect::<Vec<_>>()
        .join(" ");
    assert!(!checks.contains("pane_current_command"), "{checks}");
    for proof in [
        "pane_pid",
        "pane_start_command",
        "session_id",
        "window_id",
        "window_panes",
    ] {
        assert!(checks.contains(proof), "{proof}: {checks}");
    }
    // The read-back asks for no shell name either, so a `bash` placeholder is the same as `sh`.
    tmux.runner.scripted.push_output(
        format!("%4{SEP}20{SEP}/dev/tty{SEP}/bin/sh user-script\n").into_bytes(),
        vec![],
    );
    assert!(matches!(
        owner.remove_bootstrap(&created),
        Ok(Removal::Kept(_))
    ));
    let calls = tmux.runner.scripted.calls.borrow();
    assert!(
        !calls[0]
            .args
            .iter()
            .any(|arg| arg.contains("pane_current_command")),
        "{:?}",
        calls[0].args
    );
}

/// What a refused placeholder removal is told apart by: the eleven conditions are asked one
/// by one, read-only, and the ones that no longer hold are named.
#[test]
fn a_refused_placeholder_removal_names_what_no_longer_holds() {
    let refused = || b"tmt-workspace-effect-refused\n".to_vec();
    let kill_pane = |attached: bool, gone: bool| {
        let tmux = Tmux::new(Runner::default());
        let mut owner = restore(&tmux);
        let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
        tmux.runner.scripted.push_output(refused(), vec![]);
        let checks = bootstrap_checks(&created);
        for (label, _) in &checks {
            if gone {
                tmux.runner
                    .scripted
                    .results
                    .borrow_mut()
                    .push_back(Err(failure(false)));
                break;
            }
            let holds = !(attached && label.contains("attached"));
            tmux.runner.scripted.push_output(
                if holds {
                    b"1\n".to_vec()
                } else {
                    b"0\n".to_vec()
                },
                vec![],
            );
        }
        let result = owner.kill_bootstrap(&created);
        let calls = tmux.runner.scripted.calls.borrow().len();
        (result, calls, checks.len())
    };
    // A client attached to the new session: kept, and the report says so.
    let (result, calls, checks) = kill_pane(true, false);
    let Ok(Removal::Kept(why)) = result else {
        panic!("a refused removal keeps the placeholder")
    };
    assert_eq!(why, "a client is attached to its session");
    assert_eq!(
        calls,
        1 + checks,
        "one guarded kill, then one question each"
    );
    // Every condition holds again by the time they are asked: still kept, still said.
    let (result, _, _) = kill_pane(false, false);
    assert!(matches!(result, Ok(Removal::Kept(why)) if why.contains("changed it")));
    // A pane that is gone by then needs no removal.
    let (result, calls, _) = kill_pane(false, true);
    assert!(matches!(result, Ok(Removal::Removed)));
    assert_eq!(calls, 2);
}

#[test]
fn an_accepted_placeholder_removal_kills_it_under_every_condition() {
    let tmux = Tmux::new(Runner::default());
    let mut owner = restore(&tmux);
    let created = owner.created(&created_output(2, 3, 4, 0)).unwrap();
    tmux.runner.scripted.push_output(Vec::new(), vec![]);
    assert!(matches!(
        owner.kill_bootstrap(&created),
        Ok(Removal::Removed)
    ));
    let calls = tmux.runner.scripted.calls.borrow();
    assert_eq!(calls.len(), 1);
    let guard = calls[0].args.join(" ");
    assert!(guard.contains("session_attached"), "{guard}");
    assert!(guard.contains(&command(&["kill-pane".into(), "-t".into(), "%4".into()])));
}
