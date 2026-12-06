//! Each member's stored Digest setting as the report read it, and the commands an owner copies
//! to try an interval and to put the setting back (#7347). Nothing here writes a setting.

use crate::settings::{DigestConfig, MemberSetting, Mode, wait_text};
use serde_json::{Value, json};

/// The member's stored setting: its own mode or the inherited global one, and the auto caps it
/// stores itself. Null when the settings cannot be read.
pub fn member(config: Option<&DigestConfig>, id: &str) -> Value {
    let Some(config) = config else {
        return Value::Null;
    };
    let (Ok(setting), Ok(caps)) = (config.member_setting(id), config.own_caps(id)) else {
        return Value::Null;
    };
    let (mode, inherited) = match &setting {
        MemberSetting::Default => (config.default.text().to_owned(), true),
        MemberSetting::Override(mode) => (mode.text().to_owned(), false),
    };
    let mut value = json!({"mode": mode, "inherited": inherited});
    // Caps only mean something on an auto override; elsewhere a setting change drops them.
    if setting == MemberSetting::Override(Mode::Auto) {
        if let Some(ms) = caps.max_wait_ms {
            value["maxWaitMs"] = json!(ms);
        }
        if let Some(count) = caps.max_count {
            value["maxCount"] = json!(count);
        }
    }
    value
}

/// The global setting every member without its own inherits, and whether Digest is on.
pub fn global(config: Option<&DigestConfig>) -> Value {
    match config {
        Some(config) => json!({"mode": config.default.text(), "enabled": config.enabled()}),
        None => Value::Null,
    }
}

/// `restore` puts the member's setting back as `setting` shows it; `set` (with a recomputed
/// interval only) tries that interval. Null when the setting is unknown.
pub fn commands(setting: &Value, id: &str, name: Option<&str>, interval_ms: Option<u64>) -> Value {
    let Some(mode) = setting["mode"].as_str() else {
        return Value::Null;
    };
    let member = name.filter(|name| shell_safe(name)).unwrap_or(id);
    let mut restore = if setting["inherited"] == true {
        format!("tmt digest {member} default")
    } else {
        format!("tmt digest {member} {mode}")
    };
    if let Some(ms) = setting["maxWaitMs"].as_u64() {
        restore.push_str(&format!(" --max-wait {}", wait_text(ms)));
    }
    if let Some(count) = setting["maxCount"].as_u64() {
        restore.push_str(&format!(" --max-count {count}"));
    }
    let mut value = json!({"restore": restore});
    if let Some(ms) = interval_ms {
        value["set"] = json!(format!("tmt digest {member} {}", interval_text(ms)));
    }
    value
}

/// A name the shell passes through unquoted; any other name is replaced by the UUID.
fn shell_safe(name: &str) -> bool {
    !name.is_empty()
        && !name.starts_with('-')
        && name
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'_' | b'-'))
}

/// An interval in the largest whole unit the CLI accepts.
pub fn interval_text(ms: u64) -> String {
    if ms > 0 && ms.is_multiple_of(3_600_000) {
        format!("{}h", ms / 3_600_000)
    } else if ms > 0 && ms.is_multiple_of(60_000) {
        format!("{}m", ms / 60_000)
    } else {
        wait_text(ms)
    }
}
