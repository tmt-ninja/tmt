use std::{
    env,
    path::{Component, Path, PathBuf},
};

use super::ConfigError;
use tmt_core::identity::NotesIdentityId;

/// The Core database's basename and the one it had before #2292. A directory
/// that holds only the former name keeps using it until `tmt upgrade` renames it.
pub(crate) const DATABASE: &str = "tmt.db";
pub(crate) const FORMER_DATABASE: &str = "tmux-team.db";

fn present(path: &Path) -> bool {
    std::fs::symlink_metadata(path).is_ok()
}

/// `tmt.db` when it exists, else the former name when only that exists, else
/// `tmt.db` (a new store). It never selects a name that would make a reader
/// create an empty database beside an existing one.
pub(crate) fn database_in(directory: &Path) -> PathBuf {
    let current = directory.join(DATABASE);
    let former = directory.join(FORMER_DATABASE);
    normalize(if !present(&current) && present(&former) {
        &former
    } else {
        &current
    })
}

#[derive(Debug, Clone)]
pub struct ConfigPaths {
    pub global_dir: PathBuf,
    pub global_config: PathBuf,
    pub local_config: PathBuf,
    pub database: PathBuf,
}

struct ResolvedEnvironment {
    paths: ConfigPaths,
    home: PathBuf,
    explicit: Option<PathBuf>,
    xdg: Option<PathBuf>,
}

impl ConfigPaths {
    /// Per-member built-in host sockets and startup diagnostics.
    pub fn pty_directory(&self) -> PathBuf {
        self.global_dir.join("pty")
    }

    /// Private recovery snapshots; never identity or presence authority.
    pub fn workspace_directory(&self, socket: &str) -> PathBuf {
        self.global_dir
            .join("workspace")
            .join(tmt_core::content_digest::sha256(socket.as_bytes()))
    }

    /// The built-in host's recovery store. Its fixed name never collides with a
    /// socket directory, which is always 64 hexadecimal digits.
    pub fn builtin_workspace_directory(&self) -> PathBuf {
        self.global_dir.join("workspace").join("pty")
    }

    /// Disposable, private per-provider session restart advisory markers.
    pub fn hook_notice_directory(&self) -> PathBuf {
        self.global_dir.join("hook-notices")
    }

    /// Endpoint records and sockets of provider channel servers, keyed by binding.
    pub fn channel_directory(&self) -> PathBuf {
        Self::channel_directory_in(&self.global_dir)
    }

    /// The same directory, absolute, for a caller that holds only the global
    /// directory. Every enrollment and every evidence lookup uses this one path.
    pub fn channel_directory_in(global_dir: &Path) -> PathBuf {
        let directory = global_dir.join("channels");
        std::path::absolute(&directory).unwrap_or(directory)
    }

    pub(crate) fn notes_layout(
        &self,
        identity_id: &NotesIdentityId,
    ) -> std::io::Result<(PathBuf, PathBuf, PathBuf)> {
        let global_dir = if self.global_dir.is_absolute() {
            normalize(&self.global_dir)
        } else {
            normalize(&env::current_dir()?.join(&self.global_dir))
        };
        let identity_dir = global_dir.join("notes").join(identity_id.as_str());
        let notes_file = identity_dir.join("notes.md");
        Ok((global_dir, identity_dir, notes_file))
    }

    /// Startup file selected by the shell's own conventional environment.
    #[cfg(unix)]
    pub fn shell_startup(shell: crate::completion_install::Shell) -> Result<PathBuf, ConfigError> {
        #[cfg(any(test, feature = "test-isolation"))]
        let _root = super::test_isolation::process_root()?;
        use crate::completion_install::Shell;
        let home = env::home_dir()
            .ok_or_else(|| ConfigError::internal("Cannot determine the home directory"))?;
        let variable = |name| {
            env::var_os(name)
                .filter(|value| !value.is_empty())
                .map(PathBuf::from)
        };
        let path = match shell {
            Shell::Bash => home.join(".bashrc"),
            Shell::Zsh => variable("ZDOTDIR").unwrap_or(home).join(".zshrc"),
            Shell::Fish => variable("XDG_CONFIG_HOME")
                .unwrap_or_else(|| home.join(".config"))
                .join("fish/config.fish"),
        };
        std::path::absolute(path).map_err(|error| ConfigError::internal(error.to_string()))
    }

    pub fn discover() -> Result<Self, ConfigError> {
        Self::discover_with_move_report(|former, current| {
            eprintln!("tmt: moved Core data directory {former:?} to {current:?}");
        })
    }

    /// Protocol callers own their output; resolution, admission and cutover stay
    /// identical while the caller chooses how to report its successful move.
    pub fn discover_with_move_report(
        report: impl FnOnce(&Path, &Path),
    ) -> Result<Self, ConfigError> {
        let ResolvedEnvironment {
            mut paths,
            home,
            explicit,
            xdg,
        } = Self::resolved_environment()?;
        super::rename::prepare(
            &paths.global_dir,
            &home,
            explicit.as_deref(),
            xdg.as_deref(),
            report,
        )?;
        // The directory move may have brought the database with it.
        paths.database = database_in(&paths.global_dir);
        Ok(paths)
    }

    /// Resolve and check the configured paths without performing a data move.
    pub fn discover_read_only() -> Result<Self, ConfigError> {
        Self::resolved_environment().map(|resolved| resolved.paths)
    }

    fn resolved_environment() -> Result<ResolvedEnvironment, ConfigError> {
        #[cfg(any(test, feature = "test-isolation"))]
        let root = super::test_isolation::process_root()?;
        let cwd = env::current_dir().map_err(|error| ConfigError::internal(error.to_string()))?;
        #[cfg(any(test, feature = "test-isolation"))]
        let cwd =
            std::fs::canonicalize(cwd).map_err(|error| ConfigError::internal(error.to_string()))?;
        let home = env::home_dir()
            .ok_or_else(|| ConfigError::internal("Cannot determine the home directory"))?;
        let explicit = env::var_os("TMT_HOME")
            .filter(|value| !value.is_empty())
            .map(PathBuf::from);
        let xdg = env::var_os("XDG_CONFIG_HOME")
            .filter(|value| !value.is_empty())
            .map(PathBuf::from);
        #[cfg(not(any(test, feature = "test-isolation")))]
        let boundary = None;
        #[cfg(any(test, feature = "test-isolation"))]
        let boundary = Some(root.as_path());
        let paths =
            Self::resolve_bounded(&cwd, &home, explicit.as_deref(), xdg.as_deref(), boundary);
        #[cfg(any(test, feature = "test-isolation"))]
        for path in [
            &paths.global_dir,
            &paths.global_config,
            &paths.database,
            &paths.local_config,
        ] {
            super::test_isolation::check_path(path, &root)?;
        }
        Ok(ResolvedEnvironment {
            paths,
            home,
            explicit,
            xdg,
        })
    }

    /// Inputs are invocation-owned; tests need not mutate process-wide variables.
    pub fn resolve(cwd: &Path, home: &Path, explicit: Option<&Path>, xdg: Option<&Path>) -> Self {
        Self::resolve_bounded(cwd, home, explicit, xdg, None)
    }

    fn resolve_bounded(
        cwd: &Path,
        home: &Path,
        explicit: Option<&Path>,
        xdg: Option<&Path>,
        boundary: Option<&Path>,
    ) -> Self {
        let global_dir = if let Some(explicit) = explicit {
            explicit.to_path_buf()
        } else if let Some(xdg) = xdg {
            normalize(&xdg.join("tmt"))
        } else {
            normalize(&home.join(".config/tmt"))
        };
        let local_config = cwd
            .ancestors()
            .take_while(|directory| boundary.is_none_or(|root| directory.starts_with(root)))
            .map(|directory| directory.join("tmt.json"))
            .find(|candidate| candidate.exists())
            .unwrap_or_else(|| cwd.join("tmt.json"));
        Self {
            global_config: normalize(&global_dir.join("config.json")),
            database: database_in(&global_dir),
            global_dir,
            local_config,
        }
    }
}

/// Lexical normalization matches path.join without requiring the destination
/// (or a discarded parent component) to exist. Do not canonicalize symlinks.
pub(crate) fn normalize(path: &Path) -> PathBuf {
    let mut result = PathBuf::new();
    for component in path.components() {
        match component {
            Component::CurDir => {}
            Component::ParentDir => {
                if matches!(result.components().next_back(), Some(Component::Normal(_))) {
                    result.pop();
                } else if !result.has_root() {
                    result.push("..");
                }
            }
            component => result.push(component.as_os_str()),
        }
    }
    if result.as_os_str().is_empty() {
        result.push(".");
    }
    result
}
