use std::ffi::OsString;

use clap::{ArgMatches, Command, parser::ValueSource};
use tmt_core::limits::{
    MAX_CAPTURE_LINES, MAX_JS_SAFE_INTEGER, is_valid_observer_timeout_seconds,
    is_valid_timer_delay_ms,
};

use crate::{grammar::grammar, invocation::*};

#[cfg(test)]
mod tests;

#[cfg(test)]
#[path = "help_tests.rs"]
mod help_tests;

pub fn parse(argv: &[OsString]) -> Result<Parsed, ParseError> {
    if let Some(result) = crate::grammar::extensions::candidate(&grammar(), argv) {
        return result;
    }
    parse_core(argv)
}

pub fn parse_core(argv: &[OsString]) -> Result<Parsed, ParseError> {
    let definition = grammar();
    if let Some((path, mode)) = crate::diagnostics::help_intent(&definition, argv) {
        return help(path, mode);
    }
    let mut parser = definition.clone();
    let arguments = std::iter::once(OsString::from("tmt")).chain(argv.iter().cloned());
    let matches = match parser.try_get_matches_from_mut(arguments) {
        Ok(matches) => matches,
        Err(mut error) => {
            let (mode, path, all_hidden) =
                crate::diagnostics::parser_error_context(&definition, argv, &mut error);
            let hint = (error.kind() == clap::error::ErrorKind::UnknownArgument || all_hidden)
                .then(|| {
                    if path.is_empty() {
                        "Run tmt help to see the commands and options.".to_owned()
                    } else {
                        format!("Run tmt help {} to see its options.", path.join(" "))
                    }
                });
            return Err(ParseError {
                hint,
                code: "USAGE_ERROR",
                message: error.to_string(),
                mode,
            });
        }
    };
    let mode = mode(&matches);
    let fail = |message: String| ParseError {
        hint: None,
        code: "USAGE_ERROR",
        message,
        mode,
    };
    let mut leaf = &matches;
    let mut command = &definition;
    let mut path = Vec::new();
    let mut chain = vec![&matches];
    while let Some((name, submatches)) = leaf.subcommand() {
        path.push(name);
        command = command
            .find_subcommand(name)
            .expect("parsed command belongs to grammar");
        leaf = submatches;
        chain.push(leaf);
    }
    if supplied(leaf, "wait") {
        return Err(fail("The --wait option is retired. talk waits for a durable reply by default; use --timeout or --detach.".into()));
    }
    validate_options(command, &chain, &path).map_err(fail)?;
    if path.first() == Some(&"team") || text(leaf, "team").is_some() {
        return Err(ParseError {
            hint: None,
            code: "UNSUPPORTED_TEAM",
            message: "Team workflows are not supported.".into(),
            mode,
        });
    }
    let invocation = translate(&path, leaf).map_err(fail)?;
    let mut parsed = finish_parse(invocation, mode)?;
    parsed.start_here = path.is_empty();
    // Launch settings bake the root name first. Global-option variants still
    // forward identically, but need no advisory based on guessed argv positions.
    parsed.legacy_hook = matches!(parsed.invocation, Invocation::DigestHook { .. })
        && argv.first().is_some_and(|name| name == "__focus-hook");
    Ok(parsed)
}

fn finish_parse(invocation: Invocation, mode: OutputMode) -> Result<Parsed, ParseError> {
    if mode.json
        && matches!(
            invocation,
            Invocation::Help(_)
                | Invocation::Version
                | Invocation::CompletionScript(_)
                | Invocation::Complete(_)
                | Invocation::Mcp { .. }
                | Invocation::Learn { .. }
                | Invocation::Run { .. }
                | Invocation::Resume { .. }
                | Invocation::Attach { .. }
        )
    {
        return Err(ParseError {
            hint: None,
            code: "JSON_UNSUPPORTED",
            message: "This command does not support --json.".into(),
            mode,
        });
    }
    Ok(Parsed {
        invocation,
        mode,
        start_here: false,
        legacy_hook: false,
    })
}

fn validate_options(command: &Command, chain: &[&ArgMatches], path: &[&str]) -> Result<(), String> {
    for matches in chain {
        for id in matches.ids() {
            if !supplied(matches, id.as_str()) {
                continue;
            }
            let allowed = if path.is_empty() {
                crate::grammar::root_allowed(id.as_str())
            } else {
                command.get_arguments().any(|arg| arg.get_id() == id)
                    || command.get_groups().any(|group| group.get_id() == id)
            };
            // Parent subcommand IDs are not options.
            if !allowed && matches.subcommand_name() != Some(id.as_str()) {
                let selected = path
                    .iter()
                    .map(|name| (*name).to_owned())
                    .collect::<Vec<_>>();
                let message = format!(
                    "Unknown option or argument '{id}' for {}.",
                    command.get_name()
                );
                if let Ok(mut public) = crate::grammar::help_command(&selected) {
                    let example = if path.is_empty() {
                        "tmt help".to_owned()
                    } else {
                        format!("tmt help {}", path.join(" "))
                    };
                    return Err(format!(
                        "{message}\n{}\nTry `{example}` for supported options.",
                        public.render_usage()
                    ));
                }
                return Err(message);
            }
        }
    }
    Ok(())
}

fn help(path: Vec<String>, mode: OutputMode) -> Result<Parsed, ParseError> {
    crate::grammar::help_command(&path).map_err(|message| ParseError {
        hint: None,
        code: "USAGE_ERROR",
        message,
        mode,
    })?;
    finish_parse(Invocation::Help(path), mode)
}

fn mode(matches: &ArgMatches) -> OutputMode {
    let mut leaf = matches;
    while let Some((_, child)) = leaf.subcommand() {
        leaf = child;
    }
    OutputMode {
        json: flag(leaf, "json"),
    }
}

fn supplied(matches: &ArgMatches, id: &str) -> bool {
    matches.try_contains_id(id).unwrap_or(false)
        && matches.value_source(id) == Some(ValueSource::CommandLine)
}

fn flag(matches: &ArgMatches, id: &str) -> bool {
    matches
        .try_get_one::<bool>(id)
        .ok()
        .flatten()
        .copied()
        .unwrap_or(false)
}

fn channel(matches: &ArgMatches) -> Option<tmt_core::native_install::Channel> {
    text(matches, "channel").map(|value| {
        tmt_core::native_install::Channel::parse(&value).expect("channel was validated by grammar")
    })
}

fn text(matches: &ArgMatches, id: &str) -> Option<String> {
    matches.try_get_one::<String>(id).ok().flatten().cloned()
}

fn required(matches: &ArgMatches, id: &str) -> String {
    text(matches, id).expect("required grammar operand was validated")
}

fn texts(matches: &ArgMatches, id: &str) -> Vec<String> {
    matches
        .try_get_many::<String>(id)
        .ok()
        .flatten()
        .map(|values| values.cloned().collect())
        .unwrap_or_default()
}

fn translate(path: &[&str], m: &ArgMatches) -> Result<Invocation, String> {
    Ok(match path {
        ["tick"] => Invocation::Tick(TickOperation::Once),
        ["tick", "run"] => Invocation::Tick(TickOperation::Run),
        ["tick", "status"] => Invocation::Tick(TickOperation::Status),
        ["tick", "timer"] | ["tick", "timer", "preview"] => Invocation::Tick(TickOperation::Timer {action:TickTimerAction::Preview,yes:false}),
        ["tick", "timer", "status"] => Invocation::Tick(TickOperation::Timer {action:TickTimerAction::Status,yes:false}),
        ["tick", "timer", "install"] => Invocation::Tick(TickOperation::Timer {action:TickTimerAction::Install,yes:flag(m,"yes")}),
        ["tick", "timer", "remove"] => Invocation::Tick(TickOperation::Timer {action:TickTimerAction::Remove,yes:flag(m,"yes")}),
        ["api"] => if flag(m, "session") { Invocation::ApiSession } else { Invocation::Api },
        ["workspace", "restore"] => Invocation::WorkspaceRestore {
            socket: text(m, "socket"),
            builtin: text(m, "host").is_some(),
            name: m.get_one::<tmt_core::workspace::SnapshotSelector>("name").cloned(),
            expect: text(m, "expect"),
            layout_only: flag(m, "layout-only"),
            fresh: flag(m, "fresh"),
        },
        ["workspace", "show"] => Invocation::WorkspaceShow {
            socket: text(m, "socket"),
            builtin: text(m, "host").is_some(),
            name: m.get_one::<tmt_core::workspace::SnapshotSelector>("name").cloned(),
        },
        ["workspace", "save"] => Invocation::WorkspaceSave {
            socket: text(m, "socket"),
            builtin: text(m, "host").is_some(),
            name: m.get_one::<tmt_core::workspace::SnapshotName>("name").expect("required name").clone(),
        },
        ["workspace", "ls"] => Invocation::WorkspaceList { socket: text(m, "socket"), builtin: text(m, "host").is_some() },
        ["workspace", "rm"] => Invocation::WorkspaceRemove {
            socket: text(m, "socket"),
            builtin: text(m, "host").is_some(),
            name: m.get_one::<tmt_core::workspace::SnapshotName>("name").expect("required name").clone(),
        },
        ["mcp"] => Invocation::Mcp {
            identity: required(m, "identity"),
        },
        [] if flag(m, "version") => Invocation::Version,
        [] | ["team"] => Invocation::Help(Vec::new()),
        ["help"] => {
            let path = texts(m, "command-path");
            crate::grammar::help_command(&path)?;
            Invocation::Help(path)
        }
        ["setup"] => Invocation::Setup {
            provider: text(m, "provider"),
            status: flag(m, "status"),
            remove: flag(m, "remove"),
            usage: if flag(m, "usage") {
                tmt_core::driver::descriptor::UsageHook::Install
            } else if flag(m, "no-usage") {
                tmt_core::driver::descriptor::UsageHook::Remove
            } else {
                tmt_core::driver::descriptor::UsageHook::Default
            },
            yes: flag(m, "yes"),
        },
        ["__flush"] => Invocation::HookFlush { log_id:required(m,"log-id") },
        ["__consumption-sample"] => Invocation::ConsumptionSample,
        ["__allowance"] => Invocation::AllowancePush {
            provider: text(m, "provider").expect("required provider"),
        },
        ["__digest-hook"] => Invocation::DigestHook {
            provider: text(m, "provider").expect("required provider"),
            launch: text(m, "launch"),
            worker: flag(m, "worker"),
            work_budget_ms: m.get_one::<u64>("work-budget-ms").copied(),
        },
        ["__hook"] => Invocation::ProviderHook {
            caller_session: flag(m, "caller-session"),
            activity_only: flag(m, "activity-only"),
            provider: text(m, "provider").expect("required provider"),
            worker: flag(m, "worker"),
            work_budget_ms: m.get_one::<u64>("work-budget-ms").copied(),
        },
        ["__channel-server"] => Invocation::ChannelServer {
            harness: text(m, "harness").expect("required harness"),
            binding_id: text(m, "binding-id").expect("required binding ID"),
            generation: text(m, "generation").expect("required generation"),
            directory: text(m, "directory").expect("required directory").into(),
        },
        ["__pty-serve"] => Invocation::PtyServe {
            directory: text(m, "directory").expect("required directory").into(),
            id: text(m, "id").expect("required id"),
            cols: *m.get_one::<u16>("cols").expect("required columns"),
            rows: *m.get_one::<u16>("rows").expect("required rows"),
            program: m
                .get_many::<OsString>("program")
                .expect("required program")
                .cloned()
                .collect(),
            terminal: text(m, "terminal-owner").map(|owner| crate::invocation::PtyTerminal {
                owner,
                member_pid: m.get_one::<u64>("member-pid").copied().unwrap_or(0),
                member_start: text(m, "member-start").unwrap_or_default(),
                created_ms: m.get_one::<u64>("created-ms").copied().unwrap_or(0),
                directory: m
                    .get_one::<std::path::PathBuf>("terminal-directory")
                    .cloned()
                    .unwrap_or_default(),
            }),
        },
        ["__reply-notice-worker"] => Invocation::ReplyNoticeWorker {
            batch_id: text(m, "batch-id").expect("required batch ID"),
            log_id: text(m, "log-id").expect("required log ID"),
        },
        ["__request-observer"] => Invocation::RequestObserver {
            request_id: text(m, "request-id").expect("required request ID"),
        },
        ["completion"] => Invocation::Completion {
            shell: text(m, "shell"),
        },
        ["__completion-script"] => Invocation::CompletionScript(required(m, "shell")),
        ["__complete"] => Invocation::Complete(
            m.get_many::<OsString>("words")
                .map(|values| values.cloned().collect())
                .unwrap_or_default(),
        ),
        ["learn"] => {
            let skill = text(m, "skill");
            let reference = learn_reference(skill.as_deref(), text(m, "topic"), flag(m, "topics"))?;
            Invocation::Learn { skill, reference }
        }
        ["init"] => Invocation::Init,
        ["run"] => {
            let values = m
                .get_many::<OsString>("run-argv")
                .expect("required run operands")
                .cloned()
                .collect::<Vec<_>>();
            let name = values[0]
                .to_str()
                .ok_or("Identity name must be valid UTF-8.")?
                .to_owned();
            let resume = flag(m, "resume");
            let command = values[1..].to_vec();
            if !tmt_core::driver::ALL
                .iter()
                .any(|driver| driver.executables.contains(&name.as_str()))
                && command
                    .first()
                    .is_some_and(|word| word.as_encoded_bytes().starts_with(b"-"))
            {
                return Err("The command must not start with '-'. TMT options go before the name: tmt run -s Alice <command>.".into());
            }
            if resume && !command.is_empty() {
                return Err("Use `tmt run --resume <name>` to resume, or pass the command's own flags after the name; do not combine both forms.".into());
            }
            Invocation::Run {
                host: text(m, "host"),
                name,
                command,
                resume,
                save: flag(m, "save"),
                model: text(m, "model"),
                effort: text(m, "effort"),
                channel: channel_mode(m),
            }
        }
        ["resume"] => Invocation::Resume {
            host: text(m, "host"),
            name: text(m, "name"),
            driver: text(m, "driver"),
            move_running: flag(m, "move") || text(m, "driver").is_some(),
            fresh: flag(m, "new"),
            show: flag(m, "show"),
            forget_launch: flag(m, "forget-launch"),
            model: text(m, "model"),
            effort: text(m, "effort"),
            forget: flag(m, "forget"),
            retry: flag(m, "retry"),
            channel: channel_mode(m),
        },
        ["channel", action @ ("inspect" | "recover")] => {
            let selector = match text(m, "binding") {
                Some(binding) => EnrollmentSelector::Binding(binding),
                None => EnrollmentSelector::Target(required(m, "target")),
            };
            let recover = (*action == "recover").then(|| required(m, "generation"));
            Invocation::Channel(ChannelRequest { selector, recover })
        }
        ["whoami"] if flag(m, "context") => Invocation::WhoamiContext,
        ["whoami"] => Invocation::Whoami,
        ["unbind"] => Invocation::Unbind,
        ["upgrade"] => Invocation::Upgrade {
            channel: text(m, "channel")
                .and_then(|value| tmt_core::native_install::Channel::parse(&value)),
            exact: text(m, "to"),
            unpin: flag(m, "unpin"),
            yes: flag(m, "yes"),
            allow_schema_ahead: flag(m, "allow-schema-ahead"),
        },
        ["__native-refresh-skills"] => Invocation::NativeRefreshSkills {
            managed: flag(m, "managed"),
        },
        ["__native-rename-database"] => Invocation::NativeRenameDatabase,
        ["__native-compact-database"] => Invocation::NativeCompactDatabase,
        ["storage"] => Invocation::Storage,
        ["__native-refresh-integrations"] => Invocation::NativeRefreshIntegrations,
        ["__native-upgrade-extensions"] => Invocation::NativeUpgradeExtensions {
            plan: flag(m, "plan"),
            progress: flag(m, "progress"),
            complete: flag(m, "complete"),
        },
        ["uninstall"] => Invocation::Uninstall {
            purge: flag(m, "purge"),
            yes: flag(m, "yes"),
            prefix: text(m, "prefix"),
        },
        ["__native-schema"] => Invocation::NativeSchema {
            source_sha: required(m, "source-sha"),
        },
        ["__native-install"] if text(m, "handoff-version").is_some() => {
            Invocation::NativeInstallHandoff {
                probe: flag(m, "probe"),
                version: required(m, "handoff-version")
                    .parse()
                    .expect("typed handoff version"),
            }
        }
        ["__native-install"] => Invocation::NativeInstall {
            product: tmt_core::native_install::Product::parse(&required(m, "product"))
                .expect("product was validated by grammar"),
            archive: required(m, "archive"),
            manifest: required(m, "manifest"),
            prefix: required(m, "prefix"),
            channel: tmt_core::native_install::Channel::parse(&required(m, "channel"))
                .expect("channel was validated by grammar"),
            pin: if flag(m, "pin") {
                tmt_core::native_install::PinAction::PinCandidate
            } else if flag(m, "unpin") {
                tmt_core::native_install::PinAction::Clear
            } else {
                tmt_core::native_install::PinAction::Preserve
            },
        },
        ["ls"] => Invocation::List {
            target: text(m, "target"),
            room: text(m, "room"),
            scope: crate::invocation::ListScope {
                lifetime: if flag(m, "saved") {
                    Some(tmt_core::identity::Lifetime::Saved)
                } else if flag(m, "temp") {
                    Some(tmt_core::identity::Lifetime::Temporary)
                } else {
                    None
                },
                here: flag(m, "here"),
                all: flag(m, "all"),
                detected: flag(m, "detected").then(|| crate::invocation::DetectedScope {
                    host: text(m, "host"),
                    socket: text(m, "socket"),
                }),
            },
        },
        ["orch"] => Invocation::Orch(OrchOperation::Overview {
            range_days: orch_days(m),
            at: text(m, "at"),
            plan: text(m, "plan"),
            member_query: text(m, "member"),
        }),
        ["orch","job","import"]=>Invocation::Orch(OrchOperation::ImportJobs { file:required(m,"file").into(),source_id:required(m,"source-id"),digest:required(m,"digest"),yes:flag(m,"yes") }),
        ["orch","job","import-receipt"]=>Invocation::Orch(OrchOperation::ImportReceipt { source_id:required(m,"source-id") }),
        ["orch","job","send"]=>Invocation::Orch(OrchOperation::SendJob {job:required(m,"job"),identity:text(m,"identity"),operation_id:text(m,"operation-id"),yes:flag(m,"yes")}),
        ["orch","job","ls"]=>Invocation::Orch(OrchOperation::Jobs {owner:text(m,"owner"),room:text(m,"squad-room"),limit:*m.get_one::<u16>("limit").expect("default limit"),cursor:text(m,"cursor")}),
        ["orch","job","show"]=>Invocation::Orch(OrchOperation::ShowJob {job:required(m,"job")}),
        ["orch","job","add"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::AddJob {file:required(m,"file").into()},yes:flag(m,"yes")}),
        ["orch","job","edit"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::EditJob {job:required(m,"job"),file:required(m,"file").into()},yes:flag(m,"yes")}),
        ["orch","job","pause"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::PauseJob {job:required(m,"job")},yes:flag(m,"yes")}),
        ["orch","job","resume"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::ResumeJob {job:required(m,"job")},yes:flag(m,"yes")}),
        ["orch","job","rm"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::RemoveJob {job:required(m,"job")},yes:flag(m,"yes")}),
        ["orch","job","reassign"]=>Invocation::Orch(OrchOperation::Write {operation:OrchWriteOperation::ReassignJob {job:required(m,"job"),member:required(m,"member-name")},yes:flag(m,"yes")}),
        ["orch", "plan", "ls"] => Invocation::Orch(OrchOperation::Plans { plan: None }),
        ["orch", "plan", "show"] => Invocation::Orch(OrchOperation::Plans {
            plan: Some(required(m, "plan-name")),
        }),
        ["orch","plan","add"] => Invocation::Orch(OrchOperation::Write { operation:OrchWriteOperation::AddPlan {file:required(m,"file").into()},yes:flag(m,"yes") }),
        ["orch","plan","set"] => Invocation::Orch(OrchOperation::Write { operation:OrchWriteOperation::SetPlan {plan:required(m,"plan-name"),file:required(m,"file").into()},yes:flag(m,"yes") }),
        ["orch","plan","rm"] => Invocation::Orch(OrchOperation::Write { operation:OrchWriteOperation::RemovePlan {plan:required(m,"plan-name")},yes:flag(m,"yes") }),
        ["orch", "leads", "set"] => Invocation::Orch(OrchOperation::Write {
            operation: OrchWriteOperation::SetLeads {
                members: m
                    .get_many::<String>("member-name")
                    .map(|v| v.cloned().collect())
                    .unwrap_or_default(),
                identity: text(m, "identity"),
            },
            yes: flag(m, "yes"),
        }),
        ["orch", "route", "allow"] => Invocation::Orch(OrchOperation::Write {
            operation: OrchWriteOperation::AllowRoute {
                from: required(m, "from-name"),
                to: required(m, "to-name"),
                duration_ms: text(m, "until").map(|v| grant_duration(&v)).transpose()?,
                identity: text(m, "identity"),
            },
            yes: flag(m, "yes"),
        }),
        ["orch", "talks"] => Invocation::Orch(OrchOperation::Talks {
            member_query: text(m, "member"),
            limit: m.get_one::<u16>("limit").copied(),
            after: text(m, "after"),
        }),
        ["orch", "talks", "resume"] => Invocation::Orch(OrchOperation::Write {
            operation: OrchWriteOperation::ResumeTalks {
                first: required(m, "member-name"),
                second: required(m, "other-name"),
                identity: text(m, "identity"),
            },
            yes: flag(m, "yes"),
        }),
        ["orch", "routes"] => Invocation::Orch(OrchOperation::Routes {
            at: text(m, "at"),
            member_query: text(m, "member"),
            limit: m.get_one::<u16>("limit").copied(),
            after: text(m, "after"),
        }),
        ["orch","focus"] => Invocation::Orch(OrchOperation::Write { operation:OrchWriteOperation::Focus {member:required(m,"member-name"),duration_ms:focus_duration(&required(m,"focus-duration"))?},yes:flag(m,"yes") }),
        ["orch", "preview"] => Invocation::Orch(OrchOperation::Preview {
            file: required(m, "file").into(),
            range_days: orch_days(m),
            at: text(m, "at"),
            plan: text(m, "plan"),
            member_query: text(m, "member"),
        }),
        ["orch", "why"] => Invocation::Orch(OrchOperation::Why {
            subject: required(m, "subject"),
            before: m.get_one::<u64>("before").copied(),
            limit: *m.get_one::<u16>("limit").expect("default limit"),
        }),
        ["room", "create"] => Invocation::Room(RoomOperation::Create(required(m, "name"))),
        ["room", "ls"] => Invocation::Room(RoomOperation::List),
        ["room", "show"] => Invocation::Room(RoomOperation::Show(required(m, "room"))),
        ["room", "rm"] => Invocation::Room(RoomOperation::Retire(required(m, "room"))),
        ["room", action @ ("send" | "broadcast")] => Invocation::Room(RoomOperation::Dispatch {
            room: required(m, "room"),
            message: required(m, "message"),
            identity: text(m, "identity"),
            operation_id: text(m, "operation-id"),
            kind: if *action == "send" {
                tmt_core::request::RequestKind::Request
            } else {
                tmt_core::request::RequestKind::Announcement
            },
        }),
        ["room", action @ ("join" | "leave")] => Invocation::Room(RoomOperation::Membership {
            room: required(m, "room"),
            identity: text(m, "identity"),
            change: if *action == "join" {
                tmt_core::room::MembershipChange::Join
            } else {
                tmt_core::room::MembershipChange::Leave
            },
        }),
        ["discover"]=>Invocation::Discover {host:text(m,"host"),socket:text(m,"socket")},
        ["add"] if text(m,"expect").is_some()=>{
            let expect=required(m,"expect");
            if !tmt_core::content_digest::is_sha256(&expect) {return Err("--expect requires a lowercase SHA-256 digest.".into());}
            let pane=required(m,"pane-target");
            // Driver syntax is registered after parsing; the command checks it.
            if !tmt_core::host::HostKind::Tmux.is_pane_id(&pane) && !tmt_core::host::has_pane_id_shape(&pane) {return Err("Guarded add requires an exact pane ID.".into());}
            let identity=text(m,"identity");
            if identity.as_ref().is_some_and(|id|!tmt_core::endpoint::valid_server_id(id) || *id!=id.to_ascii_lowercase()) {return Err("--identity requires a canonical UUID.".into());}
            let name=text(m,"name");
            if let Some(name)=&name {tmt_core::names::validate_name(name).map_err(|e|e.to_string())?;}
            Invocation::GuardedBind {pane,name,identity,expect,socket:text(m,"socket"),save:flag(m,"save")}
        },
        ["name"] | ["add"] => Invocation::Bind {
            pane: text(m, "pane-target"),
            name: required(m, "name"),
            save: flag(m, "save"),
        },
        ["marked"] => Invocation::BindMarked {
            name: required(m, "name"),
            save: flag(m, "save"),
        },
        ["rm"] => Invocation::Remove {
            name: required(m, "name"),
            force: flag(m, "force"),
        },
        ["stop"] => Invocation::Stop {
            name: required(m, "name"),
            close: flag(m, "close"),
        },
        ["mv"] | ["identity", "mv"] => Invocation::Rename {
            old: required(m, "old"),
            new: required(m, "new"),
        },
        ["talk"] if text(m, "remote").is_some() => {
            if flag(m, "passthrough")
                || flag(m, "urgent")
                || flag(m, "no-preamble")
                || supplied(m, "timeout")
                || supplied(m, "delay")
                || supplied(m, "room")
                || supplied(m, "kind")
            {
                return Err("--remote sends one request through Remote and returns at once; it takes no --passthrough, --urgent, --no-preamble, --timeout, --delay, --room or --kind.".into());
            }
            let target = required(m, "target");
            let expect_name = text(m, "expect-name");
            if tmt_core::dispatch::canonical_id(&target) != expect_name.is_some() {
                return Err("A UUID target needs --expect-name <name>, and --expect-name is only for a UUID target.".into());
            }
            Invocation::TalkRemote {
                remote: required(m, "remote"),
                target,
                expect_name,
                message: required(m, "message"),
                originator: text(m, "identity"),
            }
        }
        ["talk"] if text(m, "expect-name").is_some() => {
            return Err("--expect-name pins a UUID target on a Remote peer and needs --remote.".into());
        }
        ["talk"] => {
            let timeout = text(m, "timeout")
                .map(|value| duration(&value))
                .transpose()?;
            let delay = text(m, "delay").map(|value| duration(&value)).transpose()?;
            if flag(m, "detach") && timeout.is_some() {
                return Err("Use either --timeout or --detach, not both.".into());
            }
            if flag(m, "passthrough")
                && (timeout.is_some() || text(m, "room").is_some() || flag(m, "no-preamble"))
            {
                return Err("--passthrough sends the message as typed and returns at once; it takes no --timeout, --room or --no-preamble.".into());
            }
            if timeout.is_some_and(|value| !is_valid_observer_timeout_seconds(value)) {
                return Err(
                    "Talk timeout must be finite, positive, and no greater than 24 hours.".into(),
                );
            }
            if delay.is_some_and(|value| !is_valid_timer_delay_ms(value * 1000.0)) {
                return Err("Talk delay exceeds the supported timer limit.".into());
            }
            Invocation::Talk {
                target: required(m, "target"),
                message: required(m, "message"),
                originator: text(m, "identity"),
                options: TalkOptions {
                    urgent: flag(m, "urgent"),
                    passthrough: flag(m, "passthrough"),
                    digest_kind: tmt_core::request::digest::DigestKind::parse(&required(m, "kind"))
                        .expect("validated purpose"),
                    room: text(m, "room"),
                    force: flag(m, "force"),
                    detach: flag(m, "detach"),
                    delay_seconds: delay,
                    timeout_seconds: timeout,
                    no_preamble: flag(m, "no-preamble"),
                },
            }
        }
        ["focus"] if flag(m, "client") => Invocation::FocusClient,
        ["attach"] => Invocation::Attach {
            target: required(m, "target"),
            detach_others: flag(m, "detach-others"),
        },
        ["focus"] => Invocation::Focus {
            target: required(m, "target"),
            into: text(m, "into").map(|direction| match direction.as_str() {
                "left" => tmt_core::host::SwapDirection::Left,
                "right" => tmt_core::host::SwapDirection::Right,
                "up" => tmt_core::host::SwapDirection::Up,
                "down" => tmt_core::host::SwapDirection::Down,
                _ => unreachable!("grammar validates the direction"),
            }),
        },
        ["check"] => {
            let target = required(m, "target");
            let capture_only = flag(m, "capture-only");
            let expect_name = text(m, "expect-name");
            if expect_name.is_some()
                && (!capture_only || !tmt_core::identity::canonical_identity_id(&target))
            {
                return Err("--expect-name needs --capture-only and the identity's canonical UUIDv4.".into());
            }
            let positional = text(m, "capture-lines")
                .map(|value| integer(&value, "lines", 0, MAX_CAPTURE_LINES))
                .transpose()?;
            let flagged = text(m, "lines")
                .map(|value| integer(&value, "lines", 0, MAX_CAPTURE_LINES))
                .transpose()?;
            Invocation::Check {
                target,
                lines: positional.or(flagged),
                capture_only,
                expect_name,
            }
        }
        ["extension", "hooks", "enable"] => {
            Invocation::ExtensionHooks(ExtensionHooksRequest::Enable(required(m, "name")))
        }
        ["extension", "hooks", "disable"] => {
            Invocation::ExtensionHooks(ExtensionHooksRequest::Disable(required(m, "name")))
        }
        ["extension", "hooks", "ls"] => Invocation::ExtensionHooks(ExtensionHooksRequest::List),
        ["driver", "install"] => Invocation::Driver(DriverRequest::Install {
            path: required(m, "path"),
            yes: flag(m, "yes"),
        }),
        ["driver", "ls"] => Invocation::Driver(DriverRequest::List),
        ["driver", "rm"] => Invocation::Driver(DriverRequest::Remove(required(m, "name"))),
        ["host", "templates"] => Invocation::Host(HostRequest::Templates),
        ["extension", "install"] => {
            Invocation::ExtensionInstall(ExtensionInstallRequest::Install {
                name: required(m, "name"),
                prefix: text(m, "prefix"),
                channel: channel(m),
                to: text(m, "to"),
                archive: text(m, "archive"),
                manifest: text(m, "manifest"),
                yes: flag(m, "yes"),
                skills: flag(m, "skills"),
                repair: flag(m, "repair"),
            })
        }
        ["extension", "upgrade"] => {
            Invocation::ExtensionInstall(ExtensionInstallRequest::Upgrade {
                name: required(m, "name"),
                prefix: text(m, "prefix"),
                channel: channel(m),
                to: text(m, "to"),
                unpin: flag(m, "unpin"),
                yes: flag(m, "yes"),
            })
        }
        ["extension", "rm"] => Invocation::ExtensionInstall(ExtensionInstallRequest::Uninstall {
            name: required(m, "name"),
            prefix: text(m, "prefix"),
            yes: flag(m, "yes"),
        }),
        ["extension", "ls"] => Invocation::ExtensionInstall(ExtensionInstallRequest::List {
            prefix: text(m, "prefix"),
            check: flag(m, "check"),
        }),
        ["config"] | ["config", "show"] => Invocation::Config(ConfigRequest::Show),
        ["config", "set"] => Invocation::Config(ConfigRequest::Set {
            key: required(m, "key"),
            value: required(m, "value"),
            global: flag(m, "global"),
        }),
        ["config", "rm"] => Invocation::Config(ConfigRequest::Clear {
            key: text(m, "key"),
        }),
        ["identity", "create"] => {
            Invocation::Identity(IdentityRequest::Create(required(m, "name")))
        }
        ["identity", "show"] => {
            let (name, expect_name) = (text(m, "name"), text(m, "expect-name"));
            if expect_name.is_some()
                && !name
                    .as_deref()
                    .is_some_and(tmt_core::dispatch::canonical_id)
            {
                return Err("--expect-name needs the identity's UUID.".into());
            }
            Invocation::Identity(IdentityRequest::Show { name, expect_name })
        }
        ["identity", "ls"] => {
            let mut filters = Vec::new();
            for expression in texts(m, "where") {
                let Some((key, value)) = expression.split_once('=') else {
                    return Err("--where requires KEY=VALUE.".into());
                };
                filters.push(IdentityFilterRequest::Equals {
                    key: key.into(),
                    value: value.into(),
                });
            }
            filters.extend(texts(m, "has").into_iter().map(IdentityFilterRequest::Has));
            Invocation::Identity(IdentityRequest::List(filters))
        }
        ["identity", "status", operation] => Invocation::Identity(IdentityRequest::Status {
            identity: text(m, "identity"),
            operation: match *operation {
                "show" => IdentityStatusRequest::Show,
                "rm" => IdentityStatusRequest::Clear,
                "set" => {
                    use tmt_core::identity_status::{
                        DEFAULT_STATUS_TTL_MS, MAX_STATUS_TTL_MS, MIN_STATUS_TTL_MS,
                    };
                    let millis = text(m, "for")
                        .map(|value| duration(&value).map(|seconds| seconds * 1000.0))
                        .transpose()?
                        .unwrap_or(DEFAULT_STATUS_TTL_MS as f64);
                    if !millis.is_finite()
                        || !(MIN_STATUS_TTL_MS as f64..=MAX_STATUS_TTL_MS as f64).contains(&millis)
                    {
                        return Err("Status duration must be 1 second through 24 hours.".into());
                    }
                    IdentityStatusRequest::Set {
                        activity: required(m, "activity"),
                        mood: text(m, "mood"),
                        ttl_ms: millis.round() as u64,
                    }
                }
                _ => unreachable!(),
            },
        }),
        ["identity", "meta", operation] => Invocation::Identity(IdentityRequest::Metadata {
            identity: text(m, "identity"),
            operation: match *operation {
                "apply" => IdentityMetadataRequest::Apply,
                "set" => IdentityMetadataRequest::Set {
                    key: required(m, "key"),
                    value: required(m, "value"),
                },
                "show" => IdentityMetadataRequest::Get {
                    key: required(m, "key"),
                },
                "ls" => IdentityMetadataRequest::List,
                "rm" => IdentityMetadataRequest::Remove {
                    key: required(m, "key"),
                },
                _ => unreachable!(),
            },
        }),
        ["notes", "path"] => Invocation::NotesPath {
            identity: text(m, "identity"),
        },
        ["preamble"] | ["preamble", "show"] => {
            Invocation::Preamble(PreambleRequest::Show(text(m, "agent")))
        }
        ["preamble", "rm"] => Invocation::Preamble(PreambleRequest::Clear(required(m, "agent"))),
        ["preamble", "set"] => Invocation::Preamble(PreambleRequest::Set {
            name: required(m, "agent"),
            content: m
                .get_many::<String>("content")
                .expect("required content")
                .cloned()
                .collect::<Vec<_>>()
                .join(" "),
        }),
        ["role", operation] => Invocation::Role {
            identity: text(m, "identity"),
            operation: match *operation {
                "show" => RoleOperation::Show,
                "rm" => RoleOperation::Clear,
                "set" => RoleOperation::Set(content(m, "content", false)?),
                _ => unreachable!(),
            },
        },
        ["x", "flow"] => Invocation::ExchangeFlow {
            window_ms: text(m, "since").map(|value| {
                tmt_core::request::flow::parse_window(&value)
                    .ok_or_else(|| "--since must be a positive integer duration no greater than 30d (ms/s/m/h/d).".to_owned())
            }).transpose()?.unwrap_or(tmt_core::request::flow::DEFAULT_WINDOW_MS),
            bucket_ms: text(m, "bucket").map(|value| {
                tmt_core::request::flow::parse_bucket(&value)
                    .ok_or_else(|| "--bucket must be a multiple of 30m, at most 30d (ms/s/m/h/d).".to_owned())
            }).transpose()?.unwrap_or(tmt_core::request::flow::BUCKET_MS),
        },
        ["x"] | ["x", "ls"] => Invocation::Exchange {
            identity: text(m, "identity"),
            operation: ExchangeOperation::List {
                limit: text(m, "limit")
                    .map(|value| {
                        integer(
                            &value,
                            "--limit",
                            1,
                            tmt_core::request::attention::MAX_LIST_LIMIT,
                        )
                    })
                    .transpose()?,
                after: text(m, "after")
                    .map(|value| integer(&value, "--after", 0, MAX_JS_SAFE_INTEGER))
                    .transpose()?,
            },
        },
        ["x", "show"] => Invocation::Exchange {
            identity: text(m, "identity"),
            operation: ExchangeOperation::Show {
                request_id: required(m, "request-id"),
                incoming: flag(m, "incoming"),
            },
        },
        ["x", "withdraw"] => Invocation::Exchange {
            identity: text(m, "identity"),
            operation: ExchangeOperation::Withdraw {
                request_id: required(m, "request-id"),
                reason: required(m, "reason"),
            },
        },
        ["x", "ackall"] => Invocation::Exchange {
            identity: text(m, "identity"),
            operation: ExchangeOperation::Ackall {
                incoming: flag(m, "incoming"),
            },
        },
        ["x", "ack"] => Invocation::Exchange {
            identity: text(m, "identity"),
            operation: ExchangeOperation::Ack {
                request_id: required(m, "request-id"),
                revision: integer(
                    &required(m, "revision"),
                    "--revision",
                    1,
                    MAX_JS_SAFE_INTEGER,
                )?,
                incoming: flag(m, "incoming"),
            },
        },
        ["x", "listen"] => {
            let timeout_seconds = text(m, "timeout")
                .map(|v| duration(&v))
                .transpose()?
                .unwrap_or(900.0);
            let debounce_seconds = text(m, "debounce")
                .map(|v| duration(&v))
                .transpose()?
                .unwrap_or(10.0);
            if !is_valid_observer_timeout_seconds(timeout_seconds)
                || !is_valid_observer_timeout_seconds(debounce_seconds)
            {
                return Err("Listen timeout and debounce must be finite, positive, and no greater than 24 hours.".into());
            }
            Invocation::Exchange {
                identity: text(m, "identity"),
                operation: ExchangeOperation::Listen {
                    room: text(m, "room"),
                    timeout_seconds,
                    debounce_seconds,
                },
            }
        }
        ["reply"] => Invocation::Reply {
            request_id: request_id(m)?,
            receipt: required(m, "receipt"),
            input: content(m, "message", true)?,
            quiet: flag(m, "quiet"),
        },
        ["result"] => Invocation::Result {
            request_id: request_id(m)?,
        },
        ["inbox"] => Invocation::Inbox {
            identity: text(m, "identity"),
            from: text(m, "from"),
            limit: text(m, "limit")
                .map(|value| {
                    integer(
                        &value,
                        "--limit",
                        1,
                        tmt_core::request::inbox::INBOX_MAX_LIMIT,
                    )
                })
                .transpose()?,
        },
        ["answer"] => answer(m)?,
        ["send-now"] => Invocation::SendNow {
            request_id: request_id(m)?,
            identity: text(m, "identity"),
        },
        ["install"] => {
            let target = text(m, "agent");
            let directory = text(m, "dir");
            if directory
                .as_ref()
                .is_some_and(|value| value.trim().is_empty())
            {
                return Err("Install directory must not be empty.".into());
            }
            if target.is_some() && directory.is_some() {
                return Err("The --dir option cannot be combined with an agent or all.".into());
            }
            Invocation::Install {
                target,
                directory,
                force: flag(m, "force"),
                extension: flag(m, "extension"),
                yes: flag(m, "yes"),
            }
        }
        _ => unreachable!("grammar and typed translation must agree"),
    })
}

/// Grammar makes a topic or `--topics` require `--skill`; the selected skill's
/// topics come from the one catalog (`tmt_core::skill_catalog`).
fn learn_reference(
    skill: Option<&str>,
    topic: Option<String>,
    list: bool,
) -> Result<Option<LearnReference>, String> {
    let Some(skill) = skill else {
        return Ok(None);
    };
    let topics = tmt_core::skill_catalog::topics(skill).expect("grammar validates skill name");
    if (topic.is_some() || list) && topics.is_empty() {
        return Err(format!("The {skill} skill has no reference topics."));
    }
    Ok(match topic {
        Some(topic) if topics.contains(&topic.as_str()) => Some(LearnReference::Topic(topic)),
        Some(topic) => {
            return Err(format!(
                "Unknown {skill} reference topic '{topic}'. Topics: {}.",
                topics.join(", ")
            ));
        }
        None => list.then_some(LearnReference::Topics),
    })
}

/// `answer <from> [<text>]`, or `answer --request <id> [<from>] [<text>]`:
/// with `--request` and one operand, the operand is the text unless `--file`
/// or `--stdin` supplies the body, in which case it names the sender.
fn answer(m: &ArgMatches) -> Result<Invocation, String> {
    let request = text(m, "request");
    let first = text(m, "from");
    let second = text(m, "content");
    let piped = text(m, "file").is_some() || flag(m, "stdin");
    let (from, inline) = match (&request, first, second) {
        (None, None, _) => {
            return Err(
                "Usage: name who is waiting (tmt answer <from> <text>) or choose --request <id>."
                    .into(),
            );
        }
        (Some(_), Some(only), None) if !piped => (None, Some(only)),
        (_, from, inline) => (from, inline),
    };
    Ok(Invocation::Answer {
        identity: text(m, "identity"),
        from,
        request,
        input: sources(m, inline, true)?,
    })
}

fn content(matches: &ArgMatches, inline: &str, stdin: bool) -> Result<ContentInput, String> {
    sources(matches, text(matches, inline), stdin)
}

fn sources(
    matches: &ArgMatches,
    inline: Option<String>,
    stdin: bool,
) -> Result<ContentInput, String> {
    let mut sources = Vec::new();
    if let Some(value) = inline {
        sources.push(ContentInput::Inline(value));
    }
    if let Some(value) = text(matches, "file") {
        sources.push(ContentInput::File(value));
    }
    if stdin && flag(matches, "stdin") {
        sources.push(ContentInput::Stdin);
    }
    if sources.len() != 1 {
        return Err(
            "Usage: select exactly one inline content, --file, or supported --stdin source.".into(),
        );
    }
    Ok(sources.remove(0))
}

fn request_id(matches: &ArgMatches) -> Result<String, String> {
    let value = required(matches, "request-id");
    if value.is_empty() || value.len() > 256 {
        return Err("Request ID must contain 1 through 256 UTF-8 bytes.".into());
    }
    Ok(value)
}

fn integer(value: &str, name: &str, minimum: u64, maximum: u64) -> Result<u64, String> {
    if !value.is_empty()
        && value.bytes().all(|byte| byte.is_ascii_digit())
        && let Ok(number) = value.parse::<u64>()
        && (minimum..=maximum).contains(&number)
    {
        return Ok(number);
    }
    Err(format!(
        "{name} must be a decimal integer between {minimum} and {maximum}."
    ))
}

fn duration(value: &str) -> Result<f64, String> {
    let lower = value.to_ascii_lowercase();
    let (digits, divisor) = if let Some(digits) = lower.strip_suffix("ms") {
        (digits, 1000.0)
    } else if let Some(digits) = lower.strip_suffix('m') {
        (digits, 1.0 / 60.0)
    } else {
        (lower.strip_suffix('s').unwrap_or(&lower), 1.0)
    };
    let parts = digits.split('.').collect::<Vec<_>>();
    if parts.len() <= 2
        && parts
            .iter()
            .all(|part| !part.is_empty() && part.bytes().all(|byte| byte.is_ascii_digit()))
        && let Ok(number) = digits.parse::<f64>()
        && number.is_finite()
    {
        return Ok(number / divisor);
    }
    Err(format!(
        "Invalid time format: {value}. Use number (seconds) or number with ms/s/m suffix."
    ))
}

/// Focus accepts exact milliseconds through days; no floating-point rounding
/// can turn a sub-millisecond or overflowing duration into consent to another end.
/// A route grant lasts a positive duration of at most 24 hours.
fn grant_duration(value: &str) -> Result<u64, String> {
    match focus_duration(value) {
        Ok(Some(ms)) if ms <= tmt_core::orchestration::sending::ORCH_MAX_GRANT_MS => Ok(ms),
        _ => Err("--until needs a positive ms/s/m/h duration of at most 24 hours.".to_owned()),
    }
}
fn focus_duration(value: &str) -> Result<Option<u64>, String> {
    if value == "off" {
        return Ok(None);
    }
    let fail = || {
        "Focus needs off or a positive ms/s/m/h/d duration of at most 30 days, in whole milliseconds.".to_owned()
    };
    let (number, unit) = [
        ("ms", 1_u64),
        ("s", 1000),
        ("m", 60_000),
        ("h", 3_600_000),
        ("d", 86_400_000),
    ]
    .into_iter()
    .find_map(|(suffix, unit)| value.strip_suffix(suffix).map(|n| (n, unit)))
    .unwrap_or((value, 1000));
    let (whole, fraction) = number.split_once('.').unwrap_or((number, ""));
    if whole.is_empty()
        || !whole.bytes().all(|b| b.is_ascii_digit())
        || !fraction.bytes().all(|b| b.is_ascii_digit())
        || (number.contains('.') && fraction.is_empty())
        || fraction.len() > 9
    {
        return Err(fail());
    }
    let scale = 10_u64.checked_pow(fraction.len() as u32).ok_or_else(fail)?;
    let whole = whole.parse::<u64>().map_err(|_| fail())?;
    let fraction = if fraction.is_empty() {
        0
    } else {
        fraction.parse::<u64>().map_err(|_| fail())?
    }
    .checked_mul(unit)
    .ok_or_else(fail)?;
    if fraction % scale != 0 {
        return Err(fail());
    }
    let ms = whole
        .checked_mul(unit)
        .and_then(|v| v.checked_add(fraction / scale))
        .filter(|v| *v > 0 && *v <= 30 * 86_400_000)
        .ok_or_else(fail)?;
    Ok(Some(ms))
}

fn channel_mode(matches: &ArgMatches) -> ChannelMode {
    if flag(matches, "channel") {
        ChannelMode::Required
    } else if flag(matches, "no-channel") {
        ChannelMode::Disabled
    } else {
        ChannelMode::Default
    }
}

// Source-checked command samples for the printed-command guard.
#[cfg(test)]
pub(crate) const PRINTED_HINTS: &[crate::cli_style_tests::HintSpec] = &[
    crate::cli_style_tests::HintSpec::core(
        "Run tmt help to see the commands and options.",
        &[" to see the commands and options."],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Run tmt help {} to see its options.",
        &[" to see its options."],
        &[("{}", "identity status show")],
    ),
    crate::cli_style_tests::HintSpec::core(
        "The command must not start with '-'. TMT options go before the name: tmt run -s Alice <command>.",
        &["."],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Usage: name who is waiting (tmt answer <from> <text>) or choose --request <id>.",
        &[")"],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core(
        "Use `tmt run --resume <name>` to resume, or pass the command's own flags after the name; do not combine both forms.",
        &["`"],
        &[],
    ),
    crate::cli_style_tests::HintSpec::core("tmt help", &[""], &[]),
    crate::cli_style_tests::HintSpec::core("tmt help {}", &[""], &[("{}", "talk")]),
];
fn orch_days(m: &ArgMatches) -> u8 {
    match m.get_one::<String>("range").map(String::as_str) {
        Some("7d") => 7,
        Some("30d") => 30,
        _ => 1,
    }
}
