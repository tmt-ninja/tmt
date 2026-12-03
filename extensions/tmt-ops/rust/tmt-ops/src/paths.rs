//! Where Ops keeps its files: `ops.toml` beside the global config that Core
//! reports, and state under `<dataRoot>/ops`. Core alone discovers both roots.
use crate::core::{Core, SquadError};
use serde_json::{Value, json};
use std::{
    path::{Path, PathBuf},
    sync::{
        Mutex,
        atomic::{AtomicBool, Ordering},
    },
};

fn invalid(message: &str) -> SquadError {
    SquadError::new("SQUAD_CORE_INVALID", message)
}

/// The invocation's config path, read from Core once, and the notices the
/// board shows instead of writing them to stderr.
#[derive(Default)]
pub(crate) struct Paths {
    config: Mutex<Option<Result<PathBuf, SquadError>>>,
    board_notices: AtomicBool,
    cron_notice: Mutex<Option<String>>,
}

impl Paths {
    /// The admitted board displays notices through its existing model;
    /// stderr writes would leave cells outside the renderer's ownership.
    pub fn use_board_notices(&self) {
        self.board_notices.store(true, Ordering::Release);
    }

    pub fn cron_notice(&self, text: String) {
        *self.cron_notice.lock().unwrap() = Some(text);
    }

    pub fn take_cron_notice(&self) -> Option<String> {
        self.cron_notice.lock().unwrap().take()
    }

    pub fn is_board(&self) -> bool {
        self.board_notices.load(Ordering::Acquire)
    }
}

/// `ops.toml` in the directory of Core's global config. `shown` is a
/// `config show` result the caller already holds.
pub(crate) fn config(core: &Core, shown: Option<&Value>) -> Result<PathBuf, SquadError> {
    core.paths
        .config
        .lock()
        .unwrap()
        .get_or_insert_with(|| {
            let owned;
            let shown = match shown {
                Some(shown) => shown,
                None => {
                    owned = core.config_show()?;
                    &owned
                }
            };
            shown["paths"]["global"]
                .as_str()
                .and_then(|path| Path::new(path).parent())
                .filter(|path| path.is_absolute())
                .map(|directory| directory.join("ops.toml"))
                .ok_or_else(|| invalid("Core reported no absolute global config directory."))
        })
        .clone()
}

pub(crate) fn data_root(core: &Core) -> Result<PathBuf, SquadError> {
    let value = core.api("storage.root", json!({}))?;
    value["dataRoot"]
        .as_str()
        .map(PathBuf::from)
        .filter(|path| path.is_absolute())
        .ok_or_else(|| invalid("storage.root returned no absolute dataRoot."))
}

pub(crate) fn state_root(core: &Core) -> Result<PathBuf, SquadError> {
    Ok(data_root(core)?.join("ops"))
}
