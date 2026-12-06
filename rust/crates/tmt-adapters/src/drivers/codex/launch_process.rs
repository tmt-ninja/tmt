//! The selected npm launcher and its native foreground are different processes.
use crate::{
    bounded_file,
    process::{
        CommandRunner,
        ps::query_ps,
        runtime::{ProcessObservation, observe_runtime_process},
    },
    runtime::{evidence, lifecycle::ForegroundLaunch},
    skill_installation::ProviderEnvironment,
};
use serde::Deserialize;
use std::{
    ffi::OsStr,
    fs,
    os::unix::fs::MetadataExt,
    path::{Path, PathBuf},
    time::{Duration, Instant},
};

const PACKAGE_LIMIT: usize = 64 * 1024;
#[derive(Deserialize)]
struct Package {
    name: String,
    bin: Bins,
}
#[derive(Deserialize)]
#[serde(untagged)]
enum Bins {
    Named { codex: String },
    Single(String),
}
#[derive(PartialEq, Eq)]
struct Stamp {
    device: u64,
    inode: u64,
    size: u64,
    modified: i64,
    nanos: i64,
}
fn stamp(path: &Path) -> Option<Stamp> {
    let m = fs::metadata(path).ok()?;
    m.is_file().then(|| Stamp {
        device: m.dev(),
        inode: m.ino(),
        size: m.len(),
        modified: m.mtime(),
        nanos: m.mtime_nsec(),
    })
}
struct NpmShim {
    selected: PathBuf,
    script: PathBuf,
    package: PathBuf,
    bytes: Vec<u8>,
    stamp: Stamp,
}
impl NpmShim {
    fn selected(
        command: &crate::runtime::RuntimeCommand,
        environment: &ProviderEnvironment,
    ) -> Result<Option<Self>, ()> {
        let Some(selected) = environment.find_executable(&command.executable) else {
            return Ok(None);
        };
        let script = fs::canonicalize(&selected).map_err(|_| ())?;
        // A directly selected native executable keeps its existing observation.
        if script.file_name().is_none_or(|n| n != "codex.js") {
            return Ok(None);
        }
        let root = script
            .parent()
            .filter(|p| p.file_name().is_some_and(|n| n == "bin"))
            .and_then(Path::parent)
            .ok_or(())?;
        let package = root.join("package.json");
        let bytes = bounded_file::read_no_follow(&package, PACKAGE_LIMIT).map_err(|_| ())?;
        let parsed: Package = serde_json::from_slice(&bytes).map_err(|_| ())?;
        if parsed.name != "@openai/codex" {
            return Err(());
        }
        let bin = match parsed.bin {
            Bins::Named { codex } => codex,
            Bins::Single(bin) => bin,
        };
        if fs::canonicalize(root.join(bin)).map_err(|_| ())? != script {
            return Err(());
        }
        let stamp = stamp(&script).ok_or(())?;
        Ok(Some(Self {
            selected,
            script,
            package,
            bytes,
            stamp,
        }))
    }
    fn unchanged(&self) -> bool {
        fs::canonicalize(&self.selected).ok().as_ref() == Some(&self.script)
            && stamp(&self.script).as_ref() == Some(&self.stamp)
            && bounded_file::read_no_follow(&self.package, PACKAGE_LIMIT)
                .ok()
                .as_ref()
                == Some(&self.bytes)
    }
    fn matches_arguments(&self, text: &str) -> bool {
        // ps cannot recover quoted argv. Ambiguity supplies no launcher proof.
        let mut words = text.split_whitespace();
        let Some(program) = words.next() else {
            return false;
        };
        if !Path::new(program)
            .file_name()
            .is_some_and(|name| name == "node" || name == "nodejs")
        {
            return false;
        }
        let Some(script) = words.next() else {
            return false;
        };
        fs::canonicalize(script).ok().as_ref() == Some(&self.script)
    }
}

pub(super) fn observe(
    runner: &dyn CommandRunner,
    launch: ForegroundLaunch<'_>,
    child: &ProcessObservation,
    deadline: Instant,
) -> ProcessObservation {
    if Instant::now() >= deadline {
        return ProcessObservation::Unknown;
    }
    let environment = match ProviderEnvironment::capture() {
        Ok(environment) => environment,
        Err(_) => return ProcessObservation::Unknown,
    };
    let shim = match NpmShim::selected(launch.command, &environment) {
        Ok(Some(shim)) => shim,
        Ok(None) => return child.clone(),
        Err(()) => return ProcessObservation::Unknown,
    };
    observe_selected(runner, launch, child, &shim, deadline, |pid| {
        tmt_sys::process_executable(i32::try_from(pid).ok()?).map(PathBuf::from)
    })
}

enum InterpreterObservation {
    Pending,
    RecheckNode,
    Refused,
}

/// Linux may label the shebang interpreter with the selected script's
/// basename. This only proves a pending transition on the owned launcher.
fn observe_interpreter(
    runner: &dyn CommandRunner,
    launcher: &tmt_core::endpoint::ProcessIncarnation,
    shim: &NpmShim,
    deadline: Instant,
    executable: impl Fn(u64) -> Option<PathBuf>,
) -> InterpreterObservation {
    const INTERPRETER: &str = "/usr/bin/env";
    let same_launcher = || {
        matches!(
            observe_runtime_process(&runner, launcher.pid(), deadline),
            Ok(ProcessObservation::Live(current)) if &current == launcher
        )
    };
    if !same_launcher()
        || !executable(launcher.pid()).is_some_and(|path| {
            fs::canonicalize(path)
                .ok()
                .zip(fs::canonicalize(INTERPRETER).ok())
                .is_some_and(|(actual, expected)| actual == expected)
        })
    {
        return InterpreterObservation::Refused;
    }
    let Ok(out) = query_ps(
        &runner,
        &[
            "-o".into(),
            "args=".into(),
            "-p".into(),
            launcher.pid().to_string().into(),
        ],
        deadline,
        32 * 1024,
    ) else {
        return InterpreterObservation::Refused;
    };
    let Ok(args) = std::str::from_utf8(&out.stdout) else {
        return InterpreterObservation::Refused;
    };
    if !shim.unchanged() || !same_launcher() || Instant::now() >= deadline {
        return InterpreterObservation::Refused;
    }
    let mut words = args.split_whitespace();
    if words.next() == Some(INTERPRETER)
        && words.next() == Some("node")
        && words
            .next()
            .is_some_and(|script| fs::canonicalize(script).ok().as_ref() == Some(&shim.script))
    {
        InterpreterObservation::Pending
    } else if shim.matches_arguments(args) {
        // comm and the executable saw env, but argv already saw our Node
        // invocation. This sample can only ask for fresh Node evidence.
        InterpreterObservation::RecheckNode
    } else {
        InterpreterObservation::Refused
    }
}

fn is_node(comm: &str) -> bool {
    Path::new(comm.trim())
        .file_name()
        .is_some_and(|name| name == "node" || name == "nodejs" || name == "node-MainThread")
}

fn observe_selected(
    runner: &dyn CommandRunner,
    launch: ForegroundLaunch<'_>,
    child: &ProcessObservation,
    shim: &NpmShim,
    deadline: Instant,
    executable: impl Fn(u64) -> Option<PathBuf>,
) -> ProcessObservation {
    let ProcessObservation::Live(launcher) = child else {
        return ProcessObservation::Unknown;
    };
    loop {
        if Instant::now() >= deadline || !shim.unchanged() {
            return ProcessObservation::Unknown;
        }
        let read_comm = || {
            query_ps(
                &runner,
                &[
                    "-o".into(),
                    "comm=".into(),
                    "-p".into(),
                    launcher.pid().to_string().into(),
                ],
                deadline,
                16 * 1024,
            )
            .ok()
            .and_then(|out| String::from_utf8(out.stdout).ok())
        };
        let Some(command) = read_comm() else {
            return ProcessObservation::Unknown;
        };
        let mut node = is_node(&command);
        if !node {
            let comm = OsStr::new(command.trim());
            if Path::new(comm).file_name() != Some(OsStr::new("env"))
                && Some(comm) != shim.selected.file_name()
            {
                return ProcessObservation::Unknown;
            }
            match observe_interpreter(runner, launcher, shim, deadline, &executable) {
                InterpreterObservation::Pending => (),
                InterpreterObservation::RecheckNode => {
                    node = read_comm().is_some_and(|command| is_node(&command));
                    if !node {
                        return ProcessObservation::Unknown;
                    }
                }
                InterpreterObservation::Refused => return ProcessObservation::Unknown,
            }
        }
        if node {
            let args = match query_ps(
                &runner,
                &[
                    "-o".into(),
                    "args=".into(),
                    "-p".into(),
                    launcher.pid().to_string().into(),
                ],
                deadline,
                32 * 1024,
            ) {
                Ok(out) => match String::from_utf8(out.stdout) {
                    Ok(text) => text,
                    Err(_) => return ProcessObservation::Unknown,
                },
                Err(_) => return ProcessObservation::Unknown,
            };
            if !shim.matches_arguments(&args) {
                return ProcessObservation::Unknown;
            }
            match evidence::observe_direct_main_child(
                &runner,
                launcher,
                launch.owner,
                launch.pane_pid,
                deadline,
                super::NAME,
            ) {
                Ok(Some(native)) => {
                    let unchanged_args = query_ps(
                        &runner,
                        &[
                            "-o".into(),
                            "args=".into(),
                            "-p".into(),
                            launcher.pid().to_string().into(),
                        ],
                        deadline,
                        32 * 1024,
                    )
                    .ok()
                    .and_then(|out| String::from_utf8(out.stdout).ok())
                    .is_some_and(|args| shim.matches_arguments(&args));
                    if unchanged_args && shim.unchanged() && Instant::now() < deadline {
                        return ProcessObservation::Live(native);
                    }
                    return ProcessObservation::Unknown;
                }
                Ok(None) => (),
                _ => return ProcessObservation::Unknown,
            }
        }
        // Observation readiness, never a launch or delivery retry. Share the
        // caller's existing monotonic deadline, without opening a writer.
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return ProcessObservation::Unknown;
        }
        std::thread::sleep(remaining.min(Duration::from_millis(10)));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{runtime::RuntimeCommand, test_support::TestDirectory};
    use std::os::unix::fs::{PermissionsExt, symlink};

    fn shim(root: &Path) -> (RuntimeCommand, ProviderEnvironment) {
        let package = root.join("node_modules/@openai/codex");
        fs::create_dir_all(package.join("bin")).unwrap();
        let script = package.join("bin/codex.js");
        fs::write(&script, "#!/usr/bin/env node\n").unwrap();
        fs::set_permissions(&script, fs::Permissions::from_mode(0o700)).unwrap();
        fs::write(
            package.join("package.json"),
            br#"{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}"#,
        )
        .unwrap();
        fs::create_dir(root.join("bin")).unwrap();
        symlink(&script, root.join("bin/codex")).unwrap();
        (
            RuntimeCommand {
                executable: "codex".into(),
                args: vec![],
            },
            ProviderEnvironment::from_parts(root, root, vec![root.join("bin")], []),
        )
    }

    fn incarnation(pid: u64) -> tmt_core::endpoint::ProcessIncarnation {
        tmt_core::endpoint::ProcessIncarnation::new(pid, "fixture-start").unwrap()
    }

    /// Models the exact launched shim before its interpreter execs Node, then
    /// the continuing launcher and its direct native child.
    struct InterpreterHandoff<'a> {
        shim: &'a NpmShim,
        comm_reads: std::cell::Cell<usize>,
        deadline: Instant,
        first_comm: &'static str,
        becomes_node: bool,
        wrong_script: bool,
        straddled: bool,
        changed: bool,
        sampled_argv: std::cell::Cell<bool>,
    }

    impl CommandRunner for InterpreterHandoff<'_> {
        fn execute(
            &self,
            request: crate::process::CommandRequest<'_>,
        ) -> Result<crate::process::CommandOutput, crate::process::CommandError> {
            assert_eq!(request.deadline, self.deadline);
            let output = if request.args[3] == "-A" {
                "1 0 init\n4 1 sh\n5 4 tmt\n10 5 node\n20 10 codex\n".into()
            } else if request.args[4] == "comm=" {
                let reads = self.comm_reads.get() + 1;
                self.comm_reads.set(reads);
                if reads == 1 || !self.becomes_node {
                    self.first_comm.into()
                } else {
                    "node\n".into()
                }
            } else {
                assert_eq!(request.args[4], "args=");
                self.sampled_argv.set(true);
                let first = self.comm_reads.get() == 1 || !self.becomes_node;
                let script = if first && self.wrong_script {
                    Path::new("/wrong/codex.js")
                } else {
                    &self.shim.selected
                };
                let interpreter = if first && !self.straddled {
                    "/usr/bin/env node"
                } else {
                    "/usr/bin/node"
                };
                format!("{interpreter} {}", script.display())
            };
            Ok(crate::process::CommandOutput {
                stdout: output.into_bytes(),
                stderr: vec![],
            })
        }

        fn process_observation(&self, pid: u64, deadline: Instant) -> Option<ProcessObservation> {
            assert_eq!(deadline, self.deadline);
            let current = if pid == 10 && self.changed && self.sampled_argv.get() {
                tmt_core::endpoint::ProcessIncarnation::new(pid, "other-start").unwrap()
            } else {
                incarnation(pid)
            };
            Some(ProcessObservation::Live(current))
        }

        fn process_link(
            &self,
            pid: u64,
            deadline: Instant,
        ) -> Option<crate::process::ancestry::ProcessLink> {
            Some(crate::process::ancestry::ProcessLink {
                observation: self.process_observation(pid, deadline).unwrap(),
                parent: match pid {
                    20 => 10,
                    10 => 5,
                    5 => 4,
                    4 => 1,
                    _ => return None,
                },
                start: crate::process::ancestry::StartOrder::precise(1, 0),
            })
        }
    }

    #[test]
    fn interpreter_handoff_requires_final_native_proof() {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let shim = NpmShim::selected(&command, &environment).unwrap().unwrap();
        let owner = incarnation(5);
        for first_comm in ["codex", "env"] {
            let deadline = Instant::now() + Duration::from_secs(1);
            let runner = InterpreterHandoff {
                shim: &shim,
                comm_reads: 0.into(),
                deadline,
                first_comm,
                becomes_node: true,
                wrong_script: false,
                straddled: false,
                changed: false,
                sampled_argv: false.into(),
            };
            let observed = observe_selected(
                &runner,
                ForegroundLaunch {
                    command: &command,
                    owner: &owner,
                    pane_pid: 4,
                },
                &ProcessObservation::Live(incarnation(10)),
                &shim,
                deadline,
                |pid| {
                    assert_eq!(pid, 10);
                    Some("/usr/bin/env".into())
                },
            );
            assert_eq!(observed, ProcessObservation::Live(incarnation(20)));
            assert_eq!(runner.comm_reads.get(), 2);
        }
    }

    #[test]
    fn unproved_interpreter_refuses_without_reobserving() {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let shim = NpmShim::selected(&command, &environment).unwrap().unwrap();
        let owner = incarnation(5);
        for (comm, wrong_script, executable) in [
            ("foreign", false, "/usr/bin/env"),
            ("codex", true, "/usr/bin/env"),
            ("codex", false, "/bin/sh"),
        ] {
            let deadline = Instant::now() + Duration::from_secs(1);
            let runner = InterpreterHandoff {
                shim: &shim,
                comm_reads: 0.into(),
                deadline,
                first_comm: comm,
                becomes_node: true,
                wrong_script,
                straddled: false,
                changed: false,
                sampled_argv: false.into(),
            };
            assert_eq!(
                observe_selected(
                    &runner,
                    ForegroundLaunch {
                        command: &command,
                        owner: &owner,
                        pane_pid: 4
                    },
                    &ProcessObservation::Live(incarnation(10)),
                    &shim,
                    deadline,
                    |_| Some(executable.into()),
                ),
                ProcessObservation::Unknown,
                "comm={comm}, wrong_script={wrong_script}, executable={executable}"
            );
            assert_eq!(runner.comm_reads.get(), 1);
        }
        fs::write(
            &shim.package,
            br#"{"name":"wrong","bin":{"codex":"bin/codex.js"}}"#,
        )
        .unwrap();
        let deadline = Instant::now() + Duration::from_secs(1);
        let runner = InterpreterHandoff {
            shim: &shim,
            comm_reads: 0.into(),
            deadline,
            first_comm: "codex",
            becomes_node: true,
            wrong_script: false,
            straddled: false,
            changed: false,
            sampled_argv: false.into(),
        };
        assert_eq!(
            observe_selected(
                &runner,
                ForegroundLaunch {
                    command: &command,
                    owner: &owner,
                    pane_pid: 4
                },
                &ProcessObservation::Live(incarnation(10)),
                &shim,
                deadline,
                |_| panic!("invalid package must refuse before reading the executable"),
            ),
            ProcessObservation::Unknown
        );
        assert_eq!(runner.comm_reads.get(), 0);
    }

    #[test]
    fn interpreter_that_never_becomes_node_does_not_admit() {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let shim = NpmShim::selected(&command, &environment).unwrap().unwrap();
        let owner = incarnation(5);
        let deadline = Instant::now() + Duration::from_millis(100);
        let runner = InterpreterHandoff {
            shim: &shim,
            comm_reads: 0.into(),
            deadline,
            first_comm: "codex",
            becomes_node: false,
            wrong_script: false,
            straddled: false,
            changed: false,
            sampled_argv: false.into(),
        };
        assert_eq!(
            observe_selected(
                &runner,
                ForegroundLaunch {
                    command: &command,
                    owner: &owner,
                    pane_pid: 4
                },
                &ProcessObservation::Live(incarnation(10)),
                &shim,
                deadline,
                |_| Some("/usr/bin/env".into()),
            ),
            ProcessObservation::Unknown
        );
        assert!(runner.comm_reads.get() > 0);
        assert!(Instant::now() >= deadline);
    }

    #[test]
    fn straddled_exec_rechecks_node_before_native_proof() {
        assert_straddled_observation(false, false, ProcessObservation::Live(incarnation(20)), 2);
    }

    #[test]
    fn straddled_exec_refuses_a_changed_incarnation_or_wrong_shim() {
        assert_straddled_observation(true, false, ProcessObservation::Unknown, 1);
        assert_straddled_observation(false, true, ProcessObservation::Unknown, 1);
    }

    fn assert_straddled_observation(
        changed: bool,
        wrong_script: bool,
        expected: ProcessObservation,
        comm_reads: usize,
    ) {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let shim = NpmShim::selected(&command, &environment).unwrap().unwrap();
        let owner = incarnation(5);
        let deadline = Instant::now() + Duration::from_secs(1);
        let runner = InterpreterHandoff {
            shim: &shim,
            comm_reads: 0.into(),
            deadline,
            first_comm: "env",
            becomes_node: true,
            wrong_script,
            straddled: true,
            changed,
            sampled_argv: false.into(),
        };
        assert_eq!(
            observe_selected(
                &runner,
                ForegroundLaunch {
                    command: &command,
                    owner: &owner,
                    pane_pid: 4
                },
                &ProcessObservation::Live(incarnation(10)),
                &shim,
                deadline,
                |_| Some("/usr/bin/env".into()),
            ),
            expected
        );
        assert_eq!(runner.comm_reads.get(), comm_reads);
    }

    #[test]
    fn selected_package_and_running_script_must_agree() {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let selected = NpmShim::selected(&command, &environment).unwrap().unwrap();
        let args = format!("/usr/bin/node {} --no-daemon", selected.script.display());
        assert!(selected.matches_arguments(&args));
        assert!(!selected.matches_arguments("node /other/codex.js"));
        assert!(!selected.matches_arguments(&format!("arbitrary {}", selected.script.display())));
        assert!(selected.unchanged());
        fs::write(
            &selected.package,
            br#"{"name":"other","bin":{"codex":"bin/codex.js"}}"#,
        )
        .unwrap();
        assert!(!selected.unchanged());
        assert!(NpmShim::selected(&command, &environment).is_err());
    }

    #[test]
    fn direct_native_is_unchanged_but_an_unproved_npm_shape_is_not_native() {
        let directory = TestDirectory::new();
        let (command, environment) = shim(&directory.path);
        let selected = environment.find_executable(&command.executable).unwrap();
        fs::remove_file(&selected).unwrap();
        fs::write(&selected, "native fixture").unwrap();
        fs::set_permissions(&selected, fs::Permissions::from_mode(0o700)).unwrap();
        assert!(NpmShim::selected(&command, &environment).unwrap().is_none());
        let script = directory
            .path
            .join("node_modules/@openai/codex/bin/codex.js");
        fs::remove_file(&selected).unwrap();
        symlink(script, &selected).unwrap();
        fs::write(
            directory
                .path
                .join("node_modules/@openai/codex/package.json"),
            br#"{"name":"@openai/codex","bin":{"codex":"wrong.js"}}"#,
        )
        .unwrap();
        assert!(NpmShim::selected(&command, &environment).is_err());
    }
}
