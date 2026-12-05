//! Read-only global provider launch defaults, shared by launch and inspection.

use super::RuntimeCommand;
use crate::bounded_file::{self, FileReadError};
use serde::Serialize;
use std::{
    collections::BTreeMap,
    ffi::{OsStr, OsString},
    fmt,
    io::ErrorKind,
    ops::Range,
    path::{Path, PathBuf},
};
use tmt_core::driver::descriptor::{ALL, DriverDescriptor};
use toml_edit::{Document, Item, TableLike};

const MAX_BYTES: usize = 64 * 1024;

#[derive(Debug)]
pub struct ProviderConfigError {
    path: PathBuf,
    location: Option<(usize, usize)>,
    reason: &'static str,
}

impl fmt::Display for ProviderConfigError {
    fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(out, "{}", self.path.display())?;
        if let Some((line, column)) = self.location {
            write!(out, ":{line}:{column}")?;
        }
        write!(out, ": {}", self.reason)
    }
}

#[derive(Default)]
pub struct ProviderConfig {
    overrides: BTreeMap<String, Overrides>,
}

#[derive(Default)]
struct Overrides {
    command: Option<Vec<String>>,
    env: BTreeMap<String, String>,
}

#[derive(Clone, Copy, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Source {
    Detected,
    File,
}

impl Source {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Detected => "detected",
            Self::File => "file",
        }
    }
}

#[derive(Serialize)]
pub struct Sourced<T> {
    pub value: T,
    pub source: Source,
}

#[derive(Serialize)]
pub struct ProviderDefaults {
    pub provider: String,
    pub command: Sourced<Vec<String>>,
    pub env: BTreeMap<String, Sourced<String>>,
}

impl ProviderConfig {
    pub fn read(directory: &Path) -> Result<Self, ProviderConfigError> {
        let path = directory.join("providers.toml");
        let error = |reason| ProviderConfigError {
            path: path.clone(),
            location: None,
            reason,
        };
        let bytes = match bounded_file::read_no_follow(&path, MAX_BYTES) {
            Ok(bytes) => bytes,
            Err(FileReadError::Io(io)) if io.kind() == ErrorKind::NotFound => {
                return Ok(Self::default());
            }
            Err(FileReadError::TooLarge) => return Err(error("file exceeds 64 KiB")),
            Err(FileReadError::Io(_)) => return Err(error("could not read a regular file")),
        };
        let text = std::str::from_utf8(&bytes).map_err(|invalid| {
            let prefix = &bytes[..invalid.valid_up_to()];
            let prefix = std::str::from_utf8(prefix).expect("valid UTF-8 prefix");
            ProviderConfigError {
                path: path.clone(),
                location: Some(line_column(prefix)),
                reason: "file must be UTF-8",
            }
        })?;
        Self::parse(&path, text)
    }

    fn parse(path: &Path, text: &str) -> Result<Self, ProviderConfigError> {
        let error = |span: Option<Range<usize>>, reason| {
            let end = text.floor_char_boundary(span.map_or(0, |span| span.start));
            ProviderConfigError {
                path: path.to_owned(),
                location: Some(line_column(&text[..end])),
                reason,
            }
        };
        let document =
            Document::parse(text).map_err(|invalid| error(invalid.span(), "invalid TOML"))?;
        let root = document.as_table();
        let mut overrides = BTreeMap::new();
        for (name, item) in root.iter() {
            if !ALL.iter().any(|known| known.name == name) {
                return Err(error(key_span(root, name), "unknown provider"));
            }
            let table = item
                .as_table_like()
                .ok_or_else(|| error(item.span(), "provider must be a table"))?;
            let mut entry = Overrides::default();
            for (key, item) in table.iter() {
                match key {
                    "command" => {
                        let words = item
                            .as_array()
                            .filter(|words| !words.is_empty())
                            .ok_or_else(|| {
                                error(item.span(), "command must be a nonempty array")
                            })?;
                        let mut command = Vec::with_capacity(words.len());
                        for word in words.iter() {
                            let value = word
                                .as_str()
                                .filter(|word| !word.contains('\0'))
                                .ok_or_else(|| {
                                    error(word.span(), "command words must be strings without NUL")
                                })?;
                            if command.is_empty()
                                && (value.is_empty()
                                    || value.starts_with('-')
                                    || value.chars().any(char::is_control))
                            {
                                return Err(error(word.span(), "invalid command executable"));
                            }
                            command.push(value.to_owned());
                        }
                        entry.command = Some(command);
                    }
                    "env" => {
                        let variables = item
                            .as_table_like()
                            .ok_or_else(|| error(item.span(), "env must be a table"))?;
                        for (name, item) in variables.iter() {
                            if !valid_env_name(name) {
                                return Err(error(
                                    key_span(variables, name),
                                    "invalid or reserved environment variable",
                                ));
                            }
                            let value = item
                                .as_str()
                                .filter(|value| !value.contains('\0'))
                                .ok_or_else(|| {
                                    error(
                                        item.span(),
                                        "environment values must be strings without NUL",
                                    )
                                })?;
                            entry.env.insert(name.to_owned(), value.to_owned());
                        }
                    }
                    _ => return Err(error(key_span(table, key), "unknown provider launch field")),
                }
            }
            overrides.insert(name.to_owned(), entry);
        }
        Ok(Self { overrides })
    }

    fn defaults(&self, provider: &DriverDescriptor) -> ProviderDefaults {
        let file = self.overrides.get(provider.name);
        let command = match file.and_then(|file| file.command.as_ref()) {
            Some(words) => Sourced {
                value: words.clone(),
                source: Source::File,
            },
            None => Sourced {
                value: vec![provider.executables[0].to_owned()],
                source: Source::Detected,
            },
        };
        // Runtime defaults currently inject no provider env. Unlisted variables
        // continue to come from the inherited process environment.
        let env = file
            .into_iter()
            .flat_map(|file| &file.env)
            .map(|(key, value)| {
                (
                    key.clone(),
                    Sourced {
                        value: value.clone(),
                        source: Source::File,
                    },
                )
            })
            .collect();
        ProviderDefaults {
            provider: provider.name.to_owned(),
            command,
            env,
        }
    }

    pub fn show(&self) -> Vec<ProviderDefaults> {
        let mut providers: Vec<_> = ALL.iter().map(|entry| self.defaults(entry)).collect();
        providers.sort_unstable_by(|a, b| a.provider.cmp(&b.provider));
        providers
    }

    /// Apply defaults to an already selected new provider launch. Returns true
    /// if file settings contributed to the effective invocation.
    pub fn apply(
        &self,
        provider: &DriverDescriptor,
        command: &mut RuntimeCommand,
        environment: &mut Vec<(OsString, OsString)>,
    ) -> bool {
        let defaults = self.defaults(provider);
        let mut from_file = !defaults.env.is_empty();
        if matches!(defaults.command.source, Source::File) {
            let mut words = defaults.command.value.into_iter();
            let program = words.next().expect("command has an executable");
            if Path::new(&command.executable).file_name() == Some(command.executable.as_os_str()) {
                command.executable = program.into();
                from_file = true;
            }
            if command.args.is_empty() && words.len() != 0 {
                command.args = words.map(OsString::from).collect();
                from_file = true;
            }
        }
        for (key, value) in defaults.env {
            environment.retain(|(existing, _)| existing != OsStr::new(&key));
            environment.push((key.into(), value.value.into()));
        }
        from_file
    }
}

fn key_span(table: &dyn TableLike, name: &str) -> Option<Range<usize>> {
    table
        .key(name)
        .and_then(toml_edit::Key::span)
        .or_else(|| table.get(name).and_then(Item::span))
}

fn line_column(prefix: &str) -> (usize, usize) {
    let line = prefix.bytes().filter(|byte| *byte == b'\n').count() + 1;
    let column = prefix
        .rsplit('\n')
        .next()
        .unwrap_or_default()
        .chars()
        .count()
        + 1;
    (line, column)
}

fn valid_env_name(name: &str) -> bool {
    let mut bytes = name.bytes();
    bytes
        .next()
        .is_some_and(|byte| byte.is_ascii_alphabetic() || byte == b'_')
        && bytes.all(|byte| byte.is_ascii_alphanumeric() || byte == b'_')
        && !name.starts_with("TMT_")
        && !matches!(name, "TMUX" | "TMUX_PANE")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn invalid_provider_documents_name_the_source_without_echoing_values() {
        let path = Path::new("/fixture/providers.toml");
        for (text, line, column, cause) in [
            ("[unknown]\ncommand = ['secret']", 1, 2, "unknown provider"),
            (
                "[agy]\nextra = 'secret'",
                2,
                1,
                "unknown provider launch field",
            ),
            (
                "[agy]\ncommand = 'secret'",
                2,
                11,
                "command must be a nonempty array",
            ),
            (
                "[agy]\ncommand = ['secret', 1]",
                2,
                22,
                "command words must be strings without NUL",
            ),
            (
                "[agy.env]\nTMT_HOME = 'secret'",
                2,
                1,
                "invalid or reserved environment variable",
            ),
            (
                "[agy.env]\nLIMIT = 42",
                2,
                9,
                "environment values must be strings without NUL",
            ),
        ] {
            let error = ProviderConfig::parse(path, text)
                .err()
                .expect("invalid file");
            assert_eq!(
                error.to_string(),
                format!("{}:{line}:{column}: {cause}", path.display())
            );
        }
        let error = ProviderConfig::parse(path, "[agy]\ncommand = ['secret'\n")
            .err()
            .expect("malformed TOML");
        assert!(error.to_string().ends_with(": invalid TOML"));
        assert!(error.location.is_some());
        assert!(!error.to_string().contains("secret"));
    }
}
