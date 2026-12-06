//! The holder of Core's scheduling clock, as Core's `tick.status` reports it.

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Holder {
    pub pane: Option<String>,
    pub pid: u32,
    pub since_ms: i64,
    pub expires_ms: i64,
    /// The Ops version that took the lease; a lease written before this field has none.
    pub build: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ClockStatus {
    Running(Holder),
    NoClock,
    Unknown,
}
