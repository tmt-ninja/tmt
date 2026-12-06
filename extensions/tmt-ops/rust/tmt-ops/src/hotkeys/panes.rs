//! The live, disposable pane index used by Go to Ops.

use super::{failed, tmux};
use crate::{
    cache,
    core::{Core, SquadError},
    effects, runner,
};
use serde_json::{Value, json};
use std::{
    fs,
    path::{Path, PathBuf},
    time::Duration,
};

#[derive(Debug, PartialEq, Eq)]
struct BoardPane {
    server: String,
    pane: String,
    pid: u32,
    room: Option<String>,
    last_use: u64,
}

impl BoardPane {
    fn decode(value: &Value) -> Option<Self> {
        Some(Self {
            server: value["server"].as_str()?.to_owned(),
            pane: value["pane"].as_str()?.to_owned(),
            pid: u32::try_from(value["pid"].as_u64()?).ok()?,
            room: value["room"].as_str().map(str::to_owned),
            last_use: value["last_use"].as_u64()?,
        })
    }
}

/// Retired on normal exit. A process that exits without cleanup cannot win selection.
pub(crate) struct Registration {
    file: PathBuf,
    pane: BoardPane,
}

impl Registration {
    pub(crate) fn open(core: &Core, room: Option<String>, popup: bool) -> Option<Self> {
        if popup {
            return None;
        }
        let host = Host::current(core)?;
        let pane = host.invoking_pane()?;
        let pane = match host {
            Host::Herdr { .. } => herdr_pane(&pane)?["terminal_id"].as_str()?.to_owned(),
            Host::Tmux { .. } => pane,
        };
        let pid = std::process::id();
        let registration = Self {
            file: cache::directory("board-panes")?.join(format!("{pid}.json")),
            pane: BoardPane {
                server: host.server(),
                pane,
                pid,
                room,
                last_use: crate::status::now_ms(),
            },
        };
        host.live(&registration.pane).then_some(())?;
        registration.touch();
        Some(registration)
    }

    pub(crate) fn touch(&self) {
        let value = json!({
            "server": self.pane.server,
            "pane": self.pane.pane,
            "pid": self.pane.pid,
            "room": self.pane.room,
            "last_use": crate::status::now_ms(),
        });
        let _ = cache::replace(&self.file, value.to_string().as_bytes());
    }
}

impl Drop for Registration {
    fn drop(&mut self) {
        let _ = fs::remove_file(&self.file);
    }
}

enum Host {
    Tmux { socket: String, owner_pid: u32 },
    Herdr { server: String },
}

impl Host {
    fn current(core: &Core) -> Option<Self> {
        if let Some(socket) = effects::tmux_socket() {
            let owner_pid = tmux(&socket, &["display-message", "-p", "#{pid}"])
                .ok()?
                .trim()
                .parse()
                .ok()?;
            return Some(Self::Tmux { socket, owner_pid });
        }
        std::env::var_os("HERDR_SOCKET_PATH")?;
        let client = core.json(&["focus", "--client"]).ok()?;
        let server = client["client"].as_str()?.strip_prefix("herdr:")?;
        Some(Self::Herdr {
            server: format!("herdr:{server}"),
        })
    }

    fn server(&self) -> String {
        match self {
            Self::Tmux { socket, owner_pid } => format!("tmux:{owner_pid}@{socket}"),
            Self::Herdr { server } => server.clone(),
        }
    }

    fn invoking_pane(&self) -> Option<String> {
        match self {
            Self::Tmux { .. } => std::env::var("TMUX_PANE").ok(),
            Self::Herdr { .. } => std::env::var("HERDR_PANE_ID").ok(),
        }
    }

    /// A Herdr command pane has its own verified shell. Herdr separately
    /// reports which pane was selected when the user pressed the key.
    fn key_origin(&self) -> Option<Value> {
        if !matches!(self, Self::Herdr { .. }) {
            return None;
        }
        let source = std::env::var("HERDR_ACTIVE_PANE_ID").ok()?;
        let pane = herdr_pane(&source)?;
        (pane["pane_id"].as_str()? == source).then_some(pane)
    }

    fn live(&self, board: &BoardPane) -> bool {
        if board.pid <= 1 || board.pane.is_empty() {
            return false;
        }
        match self {
            Self::Tmux { socket, owner_pid } => {
                if !board.pane.strip_prefix('%').is_some_and(|id| {
                    !id.is_empty() && id.bytes().all(|byte| byte.is_ascii_digit())
                }) {
                    return false;
                }
                let Ok(pane) = tmux(
                    socket,
                    &[
                        "display-message",
                        "-p",
                        "-t",
                        &board.pane,
                        "#{pane_id}|#{pid}|#{pane_pid}|#{pane_dead}",
                    ],
                ) else {
                    return false;
                };
                let fields: Vec<_> = pane.trim().split('|').collect();
                let [pane, server, shell, "0"] = fields.as_slice() else {
                    return false;
                };
                *pane == board.pane
                    && server.parse::<u32>().ok() == Some(*owner_pid)
                    && shell
                        .parse::<u32>()
                        .ok()
                        .is_some_and(|shell| live_tmux_process(board.pid, shell))
            }
            Self::Herdr { .. } => herdr_pane(&board.pane).is_some_and(|pane| {
                let Some(target) = pane["pane_id"].as_str() else {
                    return false;
                };
                herdr(&["pane", "process-info", "--pane", target]).is_some_and(|result| {
                    let info = &result["process_info"];
                    info["pane_id"] == target
                        && info["foreground_processes"]
                            .as_array()
                            .is_some_and(|processes| {
                                processes.iter().any(|process| {
                                    process["pid"].as_u64() == Some(u64::from(board.pid))
                                        && process["name"].as_str().is_some_and(is_board)
                                })
                            })
                })
            }),
        }
    }
}

fn is_board(command: &str) -> bool {
    Path::new(command)
        .file_name()
        .is_some_and(|name| name == "tmt-ops")
}

fn live_tmux_process(board: u32, shell: u32) -> bool {
    let process = |pid: u32| {
        let pid = pid.to_string();
        read_command("ps", &["-p", &pid, "-o", "tty=,stat=,comm="])
    };
    let Some(board) = process(board) else {
        return false;
    };
    let Some((tty, rest)) = board.trim_start().split_once(char::is_whitespace) else {
        return false;
    };
    let Some((state, command)) = rest.trim_start().split_once(char::is_whitespace) else {
        return false;
    };
    tty != "?"
        && tty != "??"
        && state.contains('+')
        && is_board(command.trim())
        && process(shell).is_some_and(|shell| shell.split_whitespace().next() == Some(tty))
}

fn read_command(program: &str, args: &[&str]) -> Option<String> {
    let args = args
        .iter()
        .map(std::ffi::OsString::from)
        .collect::<Vec<_>>();
    let output = runner::run(
        Path::new(program),
        &args,
        b"",
        Duration::from_secs(2),
        128 * 1024,
    )
    .ok()?;
    output.success.then_some(())?;
    String::from_utf8(output.stdout).ok()
}

fn herdr(args: &[&str]) -> Option<Value> {
    let output = read_command("herdr", args)?;
    serde_json::from_str::<Value>(&output)
        .ok()?
        .get("result")
        .cloned()
}

// Herdr’s CLI targets the workspace pane name. Core focuses the stable
// terminal ID. Resolve either spelling on this server before calling the CLI.
fn herdr_pane(selector: &str) -> Option<Value> {
    let mut reply = herdr(&["pane", "list"])?;
    reply["panes"].as_array_mut()?.iter_mut().find_map(|pane| {
        (pane["pane_id"] == selector || pane["terminal_id"] == selector).then(|| pane.take())
    })
}

/// Herdr can swap a verified agent with a verified neighbour on this server.
pub(crate) fn swap_herdr(core: &Core, target: &str, direction: &str) -> Result<bool, SquadError> {
    let unavailable = || {
        failed(
            "SQUAD_ACTION_REFUSED",
            "Could not verify the agent and the pane beside this board in Herdr.",
        )
    };
    let Some(host @ Host::Herdr { .. }) = Host::current(core) else {
        return Err(unavailable());
    };
    let board = host.invoking_pane().ok_or_else(unavailable)?;
    let board_info = herdr_pane(&board).ok_or_else(unavailable)?;
    let board_target = board_info["pane_id"].as_str().ok_or_else(unavailable)?;
    let neighbour = herdr(&[
        "pane",
        "neighbor",
        "--pane",
        board_target,
        "--direction",
        direction,
    ])
    .ok_or_else(unavailable)?;
    let neighbour = neighbour["neighbor"]["neighbor_pane_id"]
        .as_str()
        .ok_or_else(unavailable)?;
    let member = core.json_with_operands(&["ls"], &[target])?;
    if member["identity"]["id"] != target
        || member["presence"] != "active"
        || member["pane"]["location"]["host"] != "herdr"
    {
        return Err(unavailable());
    }
    let pane = member["pane"]["id"].as_str().ok_or_else(unavailable)?;
    let member_pane = herdr_pane(pane).ok_or_else(unavailable)?;
    if member_pane["terminal_id"] != pane {
        return Err(unavailable());
    }
    let source = member_pane["pane_id"].as_str().ok_or_else(unavailable)?;
    if source == neighbour {
        return Ok(false);
    }
    if source == board_target {
        return Err(unavailable());
    }
    let applied = herdr(&[
        "pane",
        "swap",
        "--source-pane",
        source,
        "--target-pane",
        neighbour,
    ])
    .ok_or_else(unavailable)?;
    let applied = &applied["swap"];
    if applied["changed"] != true
        || applied["source_pane_id"] != source
        || applied["target_pane_id"] != neighbour
    {
        return Err(failed(
            "SQUAD_ACTION_FAILED",
            "Herdr could not swap those panes.",
        ));
    }
    Ok(true)
}

fn caller_rooms(core: &Core, host: &Host) -> Vec<String> {
    let identity = if let Some(origin) = host.key_origin() {
        origin["terminal_id"].as_str().and_then(|pane| {
            let listed = core.json(&["ls"]).ok()?;
            let mut matches = listed["identities"]
                .as_array()?
                .iter()
                .filter(|member| member["pane"] == pane && member["presence"] == "active");
            let identity = matches.next()?["id"].as_str()?.to_owned();
            matches.next().is_none().then_some(identity)
        })
    } else {
        crate::me::caller(core)
            .ok()
            .flatten()
            .map(|caller| caller.me.id)
    };
    let Some(identity) = identity else {
        return Vec::new();
    };
    crate::squad::Squad::list(core)
        .unwrap_or_default()
        .into_iter()
        .filter_map(|squad| {
            let members = squad.roster(core).ok()?;
            members
                .iter()
                .any(|member| member.id == identity)
                .then_some(squad.room_id)
        })
        .collect()
}

fn ranked(boards: &mut [BoardPane], rooms: &[String]) {
    boards.sort_by_key(|board| {
        std::cmp::Reverse((
            board.room.as_ref().is_some_and(|room| rooms.contains(room)),
            board.last_use,
            board.pid,
        ))
    });
}

pub(super) fn go(core: &Core) -> Result<Value, SquadError> {
    let host = Host::current(core).ok_or_else(|| {
        failed(
            "SQUAD_ACTION_REFUSED",
            "Run Go to Ops from a tmux or Herdr pane.",
        )
    })?;
    let server = host.server();
    let rooms = caller_rooms(core, &host);
    let mut candidates = cache::directory("board-panes")
        .and_then(|directory| fs::read_dir(directory).ok())
        .into_iter()
        .flatten()
        .take(256)
        .filter_map(Result::ok)
        .filter_map(|entry| {
            let path = entry.path();
            if path.extension().is_none_or(|extension| extension != "json") {
                return None;
            }
            let bytes = cache::read_regular(&path, 4096)?;
            let value = serde_json::from_slice::<Value>(&bytes).ok()?;
            let board = BoardPane::decode(&value)?;
            (board.server == server).then_some(board)
        })
        .collect::<Vec<_>>();
    ranked(&mut candidates, &rooms);
    if let Some(board) = candidates.into_iter().find(|board| host.live(board)) {
        let focused = effects::focus(core, &board.pane)?;
        if focused.pane != board.pane {
            return Err(failed(
                "SQUAD_ACTION_FAILED",
                "The Ops board pane changed before focus.",
            ));
        }
        return Ok(json!({"hotkeyAction":"go-to-board", "pane":board.pane}));
    }
    open(core, &host, true)
}

pub(super) fn open_board(core: &Core, popup: bool) -> Result<Value, SquadError> {
    let host = Host::current(core).ok_or_else(|| {
        failed(
            "SQUAD_ACTION_REFUSED",
            "Run this key from a tmux or Herdr pane.",
        )
    })?;
    open(core, &host, popup)
}

fn open(core: &Core, host: &Host, popup: bool) -> Result<Value, SquadError> {
    let launcher = super::launcher(core.executable(), std::env::var_os("PATH"));
    match host {
        Host::Tmux { socket, .. } => {
            if !popup {
                let pane = host
                    .invoking_pane()
                    .ok_or_else(|| failed("SQUAD_ACTION_REFUSED", "No tmux pane is available."))?;
                let command = format!("exec {} ops ui", super::quoted(&launcher)?);
                tmux(socket, &["split-window", "-h", "-t", &pane, &command])?;
                return Ok(json!({"hotkeyAction":"split"}));
            }
            let client = core.json(&["focus", "--client"])?;
            let client = client["client"]
                .as_str()
                .filter(|client| !client.is_empty())
                .ok_or_else(|| failed("SQUAD_ACTION_REFUSED", "No tmux client is available."))?;
            let command = format!("exec {} ops ui --popup", super::quoted(&launcher)?);
            let argv = [
                "tmux",
                "-S",
                socket,
                "display-popup",
                "-c",
                client,
                "-E",
                "-w",
                "90%",
                "-h",
                "85%",
                &command,
            ]
            .map(str::to_owned);
            effects::spawn(&argv).map_err(|error| failed("SQUAD_ACTION_FAILED", error))?;
        }
        Host::Herdr { .. } => {
            let pane = host
                .key_origin()
                .and_then(|origin| origin["pane_id"].as_str().map(str::to_owned))
                .or_else(|| host.invoking_pane())
                .ok_or_else(|| failed("SQUAD_ACTION_REFUSED", "No Herdr pane is available."))?;
            let pane = herdr_pane(&pane).ok_or_else(|| {
                failed(
                    "SQUAD_ACTION_REFUSED",
                    "Could not verify the calling Herdr pane.",
                )
            })?;
            let pane = pane["pane_id"].as_str().ok_or_else(|| {
                failed(
                    "SQUAD_ACTION_REFUSED",
                    "The calling Herdr pane has no name.",
                )
            })?;
            let split = herdr(&[
                "pane",
                "split",
                "--pane",
                pane,
                "--direction",
                "right",
                "--focus",
            ])
            .ok_or_else(|| {
                failed(
                    "SQUAD_ACTION_FAILED",
                    "Could not open a board split in Herdr.",
                )
            })?;
            let target = split["pane"]["pane_id"]
                .as_str()
                .or_else(|| split["pane_id"].as_str())
                .ok_or_else(|| failed("SQUAD_ACTION_FAILED", "Herdr returned no board pane."))?;
            // Keep the Herdr shell in Core's caller ancestry. The split may
            // have a different PATH, so launch the same Ops binary directly.
            let ops = std::env::current_exe().map_err(|_| {
                failed(
                    "SQUAD_ACTION_FAILED",
                    "Could not locate the Ops executable.",
                )
            })?;
            let command = format!(
                "TMT_EXECUTABLE={} {} ui",
                super::quoted(&launcher)?,
                super::quoted(&ops)?,
            );
            read_command("herdr", &["pane", "run", target, &command]).ok_or_else(|| {
                failed(
                    "SQUAD_ACTION_FAILED",
                    "Could not start Ops in the Herdr split.",
                )
            })?;
            if popup {
                herdr(&["pane", "zoom", "--pane", target, "--on"]).ok_or_else(|| {
                    failed(
                        "SQUAD_ACTION_FAILED",
                        "The board opened, but Herdr could not zoom it.",
                    )
                })?;
            }
        }
    }
    Ok(json!({"hotkeyAction":if popup { "popup" } else { "split" }}))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_callers_matching_board_takes_precedence_over_a_newer_unscoped_board() {
        let board = |pid, room: Option<&str>, last_use| BoardPane {
            server: "test".into(),
            pane: format!("%{pid}"),
            pid,
            room: room.map(str::to_owned),
            last_use,
        };
        let mut boards = [
            board(1, None, 40),
            board(2, Some("a"), 10),
            board(3, Some("b"), 30),
            board(4, Some("a"), 20),
        ];
        ranked(&mut boards, &["a".into()]);
        assert_eq!(boards.each_ref().map(|board| board.pid), [4, 2, 1, 3]);
        ranked(&mut boards, &[]);
        assert_eq!(boards.each_ref().map(|board| board.pid), [1, 3, 4, 2]);
    }
}
