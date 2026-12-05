use std::{fmt, io};

/// Internal provenance only. Both cases retain the same unavailable wire refusal.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum OwnedReadFailure {
    Unavailable,
    Store,
}

#[derive(Debug, PartialEq, Eq)]
pub struct RemoteError {
    pub code: String,
    pub message: String,
    /// The next step, when there is one. Human output prints it as its own `hint:` line.
    pub hint: Option<String>,
    /// Active session cap for a signed eviction refusal.
    pub limit: Option<usize>,
    // These origins are mutually exclusive; keep one typed detail without growing every error.
    detail: Option<Box<ErrorDetail>>,
}
impl RemoteError {
    pub fn new(code: &str, message: &str) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
            hint: None,
            limit: None,
            detail: None,
        }
    }
    pub(crate) fn with_owned_read(mut self, failure: OwnedReadFailure) -> Self {
        self.detail = Some(Box::new(ErrorDetail::OwnedRead(failure)));
        self
    }
    pub fn json_value(&self) -> serde_json::Value {
        serde_json::json!({"error":{"code":self.code,"message":self.json_message()}})
    }
    #[cfg(test)]
    pub(crate) fn owned_read(&self) -> Option<OwnedReadFailure> {
        self.detail
            .as_deref()
            .map(|ErrorDetail::OwnedRead(failure)| *failure)
    }
    pub fn with_hint(mut self, hint: &str) -> Self {
        self.hint = Some(hint.into());
        self
    }
    /// The one-string `message` of JSON output, which has no hint field.
    pub fn json_message(&self) -> String {
        match &self.hint {
            Some(hint) => format!("{}: {hint}", self.message),
            None => self.message.clone(),
        }
    }
}
impl fmt::Display for RemoteError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{} ({})", self.message, self.code)
    }
}
impl std::error::Error for RemoteError {}
impl From<io::Error> for RemoteError {
    fn from(_: io::Error) -> Self {
        Self::new("REMOTE_IO", "Remote I/O failed; the door is closed.")
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
enum ErrorDetail {
    OwnedRead(OwnedReadFailure),
}
