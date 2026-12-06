//! Digest-owned evidence: a tick collects; status reads; neither grants delivery.

mod collect;
mod decision;
mod model;
mod store;
mod usage;

pub use collect::collect;
pub use decision::{Decision, Rule};
pub use model::{ChecklistSettlement, Window};
pub use store::{Coverage, Store};
pub use usage::collect as collect_usage;

pub const MAX: u64 = 9_007_199_254_740_991;
pub const METHOD: &str = "context-input-avoided-v1";
const DAY: u64 = 86_400_000;
const RETENTION: u64 = 30 * DAY;
/// Core's rollup ends a window above an hour at the last completed five minutes.
const FIVE_MINUTES: u64 = 300_000;
/// The most `status --max-buckets` admits, Core's `maxBuckets` bound.
pub const MAX_BUCKETS: u64 = 720;

fn invalid(message: impl Into<String>) -> crate::core::Error {
    crate::core::Error::new("DIGEST_HISTORY_INVALID", message)
}
