//! Cron job values and local schedule previews. Job and scheduling authority
//! belongs to the public Core ports.
mod clock;
mod job;
mod schedule;

pub use clock::{ClockStatus, Holder};
pub use job::{Job, Jobs, Pause};
pub use schedule::{Schedule, ScheduleInput};

/// Expected input/persistence failures, mapped to CLI output by the caller.
#[derive(Debug)]
pub struct Error {
    pub code: String,
    pub message: String,
}

impl Error {
    fn new(code: &'static str, message: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
        }
    }
}

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: {}", self.code, self.message)
    }
}

impl std::error::Error for Error {}
