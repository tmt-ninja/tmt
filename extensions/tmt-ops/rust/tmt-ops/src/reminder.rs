//! Optional next-turn context. The cache-only gate precedes all core calls;
//! current config, room and leadership are revalidated before claiming.

use crate::{
    config::Config,
    core::Core,
    observe,
    squad::{Member, Squad},
    staleness, status,
};
use nix::{
    sys::signal::{Signal, killpg},
    unistd::{getpgrp, getpid},
};
use std::{
    io::Write,
    sync::{Arc, Condvar, Mutex},
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};

const BUDGET: Duration = Duration::from_millis(300);

#[derive(Clone, Copy, Default)]
pub(crate) struct Trace(bool);

impl Trace {
    pub fn from_env() -> Self {
        Self(std::env::var_os("TMT_OPS_REMINDER_DEBUG").is_some_and(|value| value == "1"))
    }

    pub fn enabled(self) -> bool {
        self.0
    }

    pub fn gate(self, gate: &str, cache_age_ms: Option<u64>, claim: &str) {
        if self.enabled() {
            let age = cache_age_ms.map_or_else(|| "unknown".into(), |age| age.to_string());
            let _ = writeln!(
                tmt_cli_style::stream::stderr(),
                "ops reminder gate={gate} cache_age_ms={age} claim={claim}"
            );
        }
    }

    fn checked<T, E>(self, result: Result<T, E>, gate: &str, age: Option<u64>) -> Option<T> {
        result.inspect_err(|_| self.gate(gate, age, "unknown")).ok()
    }
}

/// Core starts this hook in its own process group. Keep every nested call in
/// it, so core's earlier deadline also kills descendants. The local deadline
/// covers input, cache reads, publication and stdout, not just subprocesses.
pub struct Budget {
    pub deadline: Instant,
    done: Arc<(Mutex<bool>, Condvar)>,
    timer: Option<JoinHandle<()>>,
}

impl Budget {
    pub fn start(trace: Trace) -> Option<Self> {
        let owner = getpid();
        if getpgrp() != owner {
            trace.gate("process-group", None, "not-attempted");
            return None; // Never signal a direct caller's interactive group.
        }
        let deadline = Instant::now() + BUDGET;
        let done = Arc::new((Mutex::new(false), Condvar::new()));
        let waiting = Arc::clone(&done);
        let timer = thread::Builder::new()
            .name("squad-context-budget".into())
            .spawn(move || {
                let (lock, wake) = &*waiting;
                let (done, _) = wake
                    .wait_timeout_while(
                        lock.lock().expect("budget lock"),
                        deadline.saturating_duration_since(Instant::now()),
                        |done| !*done,
                    )
                    .expect("budget wait");
                if !*done {
                    // The owner is still alive and cannot have a recycled PID.
                    // This group contains only this hook and its nested calls.
                    let _ = killpg(owner, Signal::SIGKILL);
                }
            })
            .inspect_err(|_| trace.gate("budget-thread", None, "not-attempted"))
            .ok()?;
        Some(Self {
            deadline,
            done,
            timer: Some(timer),
        })
    }
}

impl Drop for Budget {
    fn drop(&mut self) {
        let (lock, wake) = &*self.done;
        *lock.lock().expect("budget lock") = true;
        wake.notify_one();
        if let Some(timer) = self.timer.take() {
            let _ = timer.join();
        }
    }
}

pub fn summary(lead: &str, deadline: Instant, trace: Trace) -> Option<String> {
    let candidates = staleness::candidates(lead, status::now_ms(), deadline, trace);
    if Instant::now() >= deadline {
        trace.gate("after-cache-deadline", None, "not-attempted");
        return None;
    }
    let Some(first) = candidates.first() else {
        trace.gate("no-cache-candidate", None, "not-attempted");
        return None;
    };
    let age = Some(first.cache_age_ms);
    let core = trace
        .checked(Core::discover(), "core-discovery", age)?
        .until(deadline);
    let config = trace.checked(Config::load(&core), "config-load", age)?;
    for candidate in candidates {
        let age = Some(candidate.cache_age_ms);
        if Instant::now() >= deadline {
            trace.gate("candidate-deadline", age, "not-attempted");
            return None;
        }
        if candidate.config != config.path() {
            trace.gate("config-changed", age, "not-attempted");
            continue;
        }
        let settings = trace.checked(config.reminders(&candidate.squad.name), "settings", age)?;
        if !settings.enabled {
            trace.gate("disabled", age, "not-attempted");
            continue;
        }
        let squad = trace.checked(
            Squad::resolve(&core, Some(&candidate.squad.name)),
            "squad-resolve",
            age,
        )?;
        if squad.room_id != candidate.squad.room_id {
            trace.gate("room-changed", age, "not-attempted");
            continue;
        }
        let providers = trace.checked(config.providers(&squad.name), "providers", age)?;
        trace.gate("observation-start", age, "not-attempted");
        let observed = trace.checked(
            observe::observe(
                &core,
                config.path(),
                &squad,
                settings,
                &providers,
                observe::Mode::Reminder { lead },
            ),
            "observation",
            age,
        )?;
        if let Some(claim) = observed.reminder {
            // Every claimed item is represented by a name or the remainder
            // count. Never truncate a line after committing its claims.
            if Instant::now() >= deadline {
                trace.gate("after-claim-deadline", age, "committed");
                return None;
            }
            trace.gate("summary-ready", age, "committed");
            return Some(line(&squad.name, &claim, &observed.members));
        }
        trace.gate("no-claim", age, "none");
    }
    None
}

fn line(squad: &str, claim: &staleness::Reminder, members: &[Member]) -> String {
    let mut parts = Vec::new();
    if claim.notes {
        parts.push("stale lead notes".to_owned());
    }
    if !claim.members.is_empty() {
        let names = claim
            .members
            .iter()
            .take(2)
            .map(|id| {
                let name = members
                    .iter()
                    .find(|member| &member.id == id)
                    .map_or(id.as_str(), |member| member.name.as_str());
                sanitized(name)
            })
            .collect::<Vec<_>>()
            .join(", ");
        let more = claim.members.len().saturating_sub(2);
        parts.push(format!(
            "{} stale member rows: {names}{}",
            claim.members.len(),
            if more == 0 {
                String::new()
            } else {
                format!(" (+{more} others)")
            }
        ));
    }
    format!(
        "Squad {squad}: {}. Review notes/task/state.",
        parts.join("; ")
    )
}

fn sanitized(text: &str) -> String {
    let name = one_line(text, 40);
    if name.is_empty() {
        "unnamed member".into()
    } else {
        name
    }
}

/// Free text as one visible line of at most `limit` characters: control, bidirectional and
/// zero-width characters become spaces, and runs of whitespace one space.
pub(crate) fn one_line(text: &str, limit: usize) -> String {
    let text: String = text.chars().map(|ch| {
        if ch.is_control() || matches!(ch, '\u{200b}'..='\u{200f}' | '\u{202a}'..='\u{202e}' | '\u{2060}'..='\u{206f}' | '\u{feff}') {
            ' '
        } else { ch }
    }).collect();
    let visible = text.split_whitespace().collect::<Vec<_>>().join(" ");
    visible.chars().take(limit).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn line_represents_every_claim_and_sanitizes_unicode_names_within_the_bound() {
        let members = Vec::new();
        let claim = staleness::Reminder {
            members: vec![
                "悪\n\u{1b}[0m\u{202e}".repeat(80),
                "β".repeat(80),
                "third".into(),
            ],
            notes: true,
        };
        let result = line(&"s".repeat(24), &claim, &members);
        assert!(result.chars().count() <= 240);
        assert!(!result.chars().any(char::is_control));
        assert!(!result.contains('\u{202e}'));
        assert!(result.contains("stale lead notes"));
        assert!(result.contains("3 stale member rows"));
        assert!(result.contains("+1 others"));
        assert_eq!(sanitized("\n\u{202e}"), "unnamed member");
    }
}
