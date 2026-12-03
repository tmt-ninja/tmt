//! Private, bounded SQLite evidence; event and cursor changes share one transaction.

use super::{
    DAY, FIVE_MINUTES, MAX, METHOD, RETENTION, invalid,
    model::{ChecklistSettlement, Window},
};
use crate::{core::Error, pricing::Table};
use rusqlite::{Connection, OpenFlags, OptionalExtension, params};
use serde_json::{Value, json};
use std::{fs, os::unix::fs::OpenOptionsExt, path::Path};

/// Saved tokens, avoided deliveries and the first gap reason of one span.
type Figures = (Option<u64>, Option<u64>, Option<String>);
/// Checklists handed off back to back, at most this far apart, are one delivery turn.
const TURN_GAP_MS: u64 = 120_000;

mod decision;
mod settlement;
mod usage;

pub use settlement::Coverage;

// Reserve half the 64 MiB budget for SQLite's rollback journal. Raw payloads leave
// room for compact identity totals and indexes; exhausting that room fails closed.
// Journal page headers also fit within the reserved half.
const PAGES: u64 = 8160;
const RAW_LIMIT: u64 = 24 * 1024 * 1024;
pub struct Store(Access);
enum Access {
    Writer(tmt_extension_state::Store),
    Reader(Connection),
}
struct Snapshot {
    started: u64,
    through: u64,
    counter: u64,
    pending: u64,
    tokens: Option<u64>,
    avoided: Option<u64>,
    gap: Option<String>,
    raw_from: u64,
}
fn io(error: impl std::fmt::Display) -> Error {
    Error::new("DIGEST_HISTORY_IO", error.to_string())
}

fn update_error(error: tmt_extension_state::UpdateError<Error>) -> Error {
    match error {
        tmt_extension_state::UpdateError::Change(error) => error,
        tmt_extension_state::UpdateError::State(error) => io(error),
    }
}

fn number(row: &rusqlite::Row<'_>, index: usize) -> rusqlite::Result<u64> {
    let value: i64 = row.get(index)?;
    u64::try_from(value)
        .ok()
        .filter(|n| *n <= MAX)
        .ok_or_else(|| rusqlite::Error::IntegralValueOutOfRange(index, value))
}
fn optional_number(row: &rusqlite::Row<'_>, index: usize) -> rusqlite::Result<Option<u64>> {
    if matches!(row.get_ref(index)?, rusqlite::types::ValueRef::Null) {
        Ok(None)
    } else {
        number(row, index).map(Some)
    }
}
fn private(path: &Path, directory: bool) -> Result<(), Error> {
    if crate::private::is_private(path, directory).map_err(io)? {
        return Ok(());
    }
    Err(not_private())
}
fn not_private() -> Error {
    invalid("History paths must be private regular files/directories without symlinks")
}
impl Store {
    pub fn open(root: &Path, write: bool) -> Result<Option<Self>, Error> {
        // SQLite's NOFOLLOW refuses a link in any ancestor, such as macOS /var or an owner-linked
        // data root (#5711). Resolve only the root Core reported; what lies under it stays
        // refused when it is a link.
        let root = match fs::canonicalize(root) {
            Ok(root) => root,
            Err(e) if !write && e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(e) => return Err(io(e)),
        };
        let digest = root.join("digest");
        let directory = digest.join("history");
        if write {
            for path in [&digest, &directory] {
                if !crate::private::ensure_dir(path).map_err(io)? {
                    return Err(not_private());
                }
            }
        } else {
            for path in [&digest, &directory] {
                if !path.try_exists().map_err(io)? {
                    return Ok(None);
                }
                private(path, true)?;
            }
        }
        let path = directory.join("history.sqlite");
        if write {
            match fs::OpenOptions::new()
                .write(true)
                .create_new(true)
                .mode(0o600)
                .custom_flags(nix::libc::O_NOFOLLOW)
                .open(&path)
            {
                Ok(file) => file.sync_all().map_err(io)?,
                Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => {}
                Err(e) => return Err(io(e)),
            }
        } else if !path.try_exists().map_err(io)? {
            return Ok(None);
        }
        private(&path, false)?;
        if fs::metadata(&path).map_err(io)?.len() > 32 * 1024 * 1024 {
            return Err(invalid("History store exceeds its budget"));
        }
        let journal = directory.join("history.sqlite-journal");
        if fs::symlink_metadata(&journal).is_ok() {
            private(&journal, false)?;
            if fs::metadata(&journal).map_err(io)?.len() > 32 * 1024 * 1024 {
                return Err(invalid("History journal exceeds its budget"));
            }
        }
        // SQLite's own no-follow admission fences the final file after the metadata check.
        let flags = OpenFlags::SQLITE_OPEN_NOFOLLOW
            | if write {
                OpenFlags::SQLITE_OPEN_READ_WRITE
            } else {
                OpenFlags::SQLITE_OPEN_READ_ONLY
            };
        let connection = Connection::open_with_flags(&path, flags).map_err(io)?;
        connection
            .busy_timeout(std::time::Duration::from_millis(100))
            .map_err(io)?;
        if connection
            .pragma_query_value(None, "page_size", |row| number(row, 0))
            .map_err(io)?
            != 4096
        {
            return Err(invalid("Unsupported history page size"));
        }
        let version: u64 = connection
            .pragma_query_value(None, "user_version", |row| number(row, 0))
            .map_err(io)?;
        if version > 3 {
            return Err(invalid("Unsupported history schema"));
        }
        if version == 0
            && connection
                .query_row(
                    "SELECT COUNT(*) FROM sqlite_master WHERE type='table'",
                    [],
                    |r| number(r, 0),
                )
                .map_err(io)?
                > 0
        {
            return Err(invalid("Unrecognized history store"));
        }
        if write {
            connection.execute_batch(&format!("PRAGMA journal_mode=DELETE; PRAGMA page_size=4096; PRAGMA max_page_count={PAGES}; PRAGMA synchronous=FULL;")).map_err(io)?;
            let mut store = Self(Access::Writer(
                tmt_extension_state::Store::from_admitted_connection(connection, "tmt digest tick")
                    .map_err(io)?,
            ));
            store.write(|tx| {
                // Recheck after BEGIN IMMEDIATE: another writer may have migrated
                // this file between the initial admission and our write lock.
                let version: u64 = tx.pragma_query_value(None, "user_version", |r| number(r, 0)).map_err(io)?;
                if version > 3 {
                    return Err(invalid("Unsupported history schema"));
                }
                tx.execute_batch("\
                    CREATE TABLE IF NOT EXISTS members(id TEXT PRIMARY KEY, started INTEGER NOT NULL, through INTEGER NOT NULL, cursor INTEGER NOT NULL, counter INTEGER NOT NULL, pending INTEGER NOT NULL DEFAULT 0, tokens INTEGER, avoided INTEGER, gap TEXT, raw_from INTEGER NOT NULL);
                    CREATE TABLE IF NOT EXISTS events(identity_id TEXT NOT NULL, checklist_id TEXT NOT NULL, sequence INTEGER NOT NULL, settled INTEGER, collected INTEGER NOT NULL, delivered INTEGER NOT NULL, tokens INTEGER, avoided INTEGER, gap TEXT, method TEXT NOT NULL, decision TEXT, inputs TEXT NOT NULL, PRIMARY KEY(identity_id,checklist_id));
                    CREATE INDEX IF NOT EXISTS event_window ON events(identity_id,settled);
                    CREATE TABLE IF NOT EXISTS gaps(identity_id TEXT NOT NULL, from_ms INTEGER NOT NULL, through_ms INTEGER NOT NULL, reason TEXT NOT NULL, PRIMARY KEY(identity_id,reason));
                    ").map_err(io)?;
                tx.execute_batch(usage::SCHEMA).map_err(io)?;
                tx.execute_batch(decision::SCHEMA).map_err(io)?;
                tx.pragma_update(None, "user_version", 3).map_err(io)?;
                Ok(())
            })?;
            store.read(|tx| {
                if tx
                    .pragma_query_value(None, "max_page_count", |r| number(r, 0))
                    .map_err(io)?
                    > PAGES
                {
                    return Err(invalid("History store cannot fit its page budget"));
                }
                Ok(())
            })?;
            return Ok(Some(store));
        }
        if !matches!(version, 1..=3) {
            return Err(invalid("Unsupported history schema"));
        }
        Ok(Some(Self(Access::Reader(connection))))
    }
    fn write<T>(
        &mut self,
        change: impl FnOnce(&rusqlite::Transaction<'_>) -> Result<T, Error>,
    ) -> Result<T, Error> {
        let Access::Writer(store) = &mut self.0 else {
            return Err(invalid("History was opened read-only"));
        };
        store.write(change).map_err(update_error)
    }
    fn read<T>(
        &mut self,
        read: impl FnOnce(&rusqlite::Transaction<'_>) -> Result<T, Error>,
    ) -> Result<T, Error> {
        match &mut self.0 {
            Access::Writer(store) => store.read(read).map_err(update_error),
            Access::Reader(connection) => {
                let tx = connection.transaction().map_err(io)?;
                let value = read(&tx)?;
                tx.commit().map_err(io)?;
                Ok(value)
            }
        }
    }
    pub fn maintain(&mut self, now: u64) -> Result<(), Error> {
        if now > MAX {
            return Err(invalid("Unsafe collection timestamp"));
        }
        self.write(|tx| {
            prune(tx, now, RAW_LIMIT)?;
            Ok(())
        })
    }
    pub fn cursor(&mut self, id: &str) -> Result<Option<u64>, Error> {
        self.read(|tx| {
            tx.query_row("SELECT cursor FROM members WHERE id=?1", [id], |r| {
                number(r, 0)
            })
            .optional()
            .map_err(io)
        })
    }
    /// First collection takes an atomic Core watermark as baseline, not historical savings.
    pub fn baseline(
        &mut self,
        id: &str,
        now: u64,
        sequence: u64,
        counter: u64,
    ) -> Result<(), Error> {
        if [now, sequence, counter].into_iter().any(|n| n > MAX) {
            return Err(invalid("Unsafe history watermark"));
        }
        self.write(|tx| {
            tx.execute("INSERT OR IGNORE INTO members(id,started,through,cursor,counter,tokens,avoided,raw_from) VALUES(?1,?2,?2,?3,?4,0,0,?2)",params![id,now as i64,sequence as i64,counter as i64]).map_err(io)?;
            Ok(())
        })
    }
    pub fn record(&mut self, id: &str, event: &ChecklistSettlement, now: u64) -> Result<(), Error> {
        event.validate()?;
        if now > MAX {
            return Err(invalid("Unsafe collection timestamp"));
        }
        let inputs = serde_json::to_string(event).map_err(io)?;
        if inputs.len() > 1024 * 1024 {
            return Err(invalid("History event exceeds 1 MiB"));
        }
        self.write(|tx| {
            let (cursor, through, tokens, avoided): (u64, u64, Option<u64>, Option<u64>) = tx
                .query_row(
                    "SELECT cursor,through,tokens,avoided FROM members WHERE id=?1",
                    [id],
                    |r| {
                        Ok((
                            number(r, 0)?,
                            number(r, 1)?,
                            optional_number(r, 2)?,
                            optional_number(r, 3)?,
                        ))
                    },
                )
                .map_err(io)?;
            if event.settlement_sequence <= cursor {
                return Ok(());
            }
            let estimate = event.estimate();
            let clock_gap = event
                .settled_at_ms
                .is_none_or(|time| time < through || time > now || time < event.claimed_at_ms);
            let gap = if clock_gap {
                Some("clock_discontinuity")
            } else {
                estimate.gap
            };
            tx.execute("INSERT INTO events(identity_id,checklist_id,sequence,settled,collected,delivered,tokens,avoided,gap,method,decision,inputs) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,NULL,?11)", params![id,event.checklist_id,event.settlement_sequence as i64,event.settled_at_ms.map(|n|n as i64),now as i64,event.outcome=="delivered",estimate.tokens.map(|n|n as i64),estimate.avoided.map(|n|n as i64),gap,METHOD,inputs]).map_err(io)?;
            let sum = |a: Option<u64>, b: Option<u64>| {
                a.zip(b)
                    .and_then(|(a, b)| a.checked_add(b))
                    .filter(|n| *n <= MAX)
            };
            let tokens = sum(tokens, estimate.tokens);
            let avoided = sum(avoided, estimate.avoided);
            let gap = gap.or(if tokens.is_none() || avoided.is_none() {
                Some("unsafe_arithmetic")
            } else {
                None
            });
            tx.execute("UPDATE members SET cursor=?2,pending=pending+?3,tokens=?4,avoided=?5,gap=COALESCE(gap,?6) WHERE id=?1", params![id,event.settlement_sequence as i64,event.outcome=="delivered",tokens.map(|n|n as i64),avoided.map(|n|n as i64),gap]).map_err(io)?;
            if clock_gap {
                add_gap(tx, id, through, now.max(through), "clock_discontinuity")?;
            }
            prune(tx, now, RAW_LIMIT)?;
            Ok(())
        })
    }
    /// Checkpoint only after enumeration ends; the durable counter exposes missing deliveries.
    pub fn checkpoint(
        &mut self,
        id: &str,
        now: u64,
        sequence: u64,
        counter: u64,
    ) -> Result<(), Error> {
        if [now, sequence, counter].into_iter().any(|n| n > MAX) {
            return Err(invalid("Unsafe history watermark"));
        }
        self.write(|tx| {
            let (through, cursor, previous, pending): (u64, u64, u64, u64) = tx
                .query_row(
                    "SELECT through,cursor,counter,pending FROM members WHERE id=?1",
                    [id],
                    |r| Ok((number(r, 0)?, number(r, 1)?, number(r, 2)?, number(r, 3)?)),
                )
                .map_err(io)?;
            let gap = if now < through || sequence < cursor || counter < previous {
                Some("clock_or_store_discontinuity")
            } else if counter.checked_sub(previous) != Some(pending) {
                Some("missing_deliveries")
            } else {
                None
            };
            if let Some(reason) = gap {
                add_gap(tx, id, through.min(now), through.max(now), reason)?;
                tx.execute(
                    "UPDATE members SET tokens=NULL,avoided=NULL,gap=COALESCE(gap,?2) WHERE id=?1",
                    params![id, reason],
                )
                .map_err(io)?;
            }
            tx.execute("UPDATE members SET through=MAX(through,?2),cursor=MAX(cursor,?3),counter=?4,pending=0 WHERE id=?1",params![id,now as i64,sequence as i64,counter as i64]).map_err(io)?;
            prune(tx, now.max(through), RAW_LIMIT)?;
            Ok(())
        })
    }
    pub fn status(
        &mut self,
        id: &str,
        (window, buckets): (Window, Option<u64>),
        now: u64,
        observed_counter: Option<u64>,
        prices: &Table,
    ) -> Result<Value, Error> {
        self.read(|tx| {
            let meta: Option<Snapshot> = tx.query_row("SELECT started,through,counter,pending,tokens,avoided,gap,raw_from FROM members WHERE id=?1",[id], |r| Ok(Snapshot {started:number(r,0)?,through:number(r,1)?,counter:number(r,2)?,pending:number(r,3)?,tokens:optional_number(r,4)?,avoided:optional_number(r,5)?,gap:r.get(6)?,raw_from:number(r,7)?})).optional().map_err(io)?;
            let Some(Snapshot {
                started,
                through,
                counter,
                pending,
                mut tokens,
                mut avoided,
                mut gap,
                raw_from,
            }) = meta
            else {
                return Ok(Value::Null);
            };
            let from = window
                .duration()
                .map_or(started, |duration| through.saturating_sub(duration));
            if window.duration().is_some() {
                (tokens, avoided, gap) = Self::figures(tx, id, (from, through), (started, raw_from))?;
            }
            if now < through {
                gap = Some("clock_discontinuity".into());
            }
            if pending > 0 || observed_counter.is_some_and(|value| value != counter) {
                gap = Some("uncollected_deliveries".into());
            }
            if tokens.is_some_and(|n| n > MAX) || avoided.is_some_and(|n| n > MAX) {
                gap = Some("unsafe_arithmetic".into());
            }
            if gap.is_some() {
                tokens = None;
            }
            if matches!(
                gap.as_deref(),
                Some(
                    "missing_deliveries"
                        | "uncollected_deliveries"
                        | "before_collection"
                        | "history_evicted"
                        | "clock_or_store_discontinuity"
                        | "clock_discontinuity"
                )
            ) {
                avoided = None;
            }
            let (cost, percent) = Self::valuations(
                tx,
                prices,
                id,
                tokens,
                (from, through),
                now,
                window.duration().is_some(),
            );
            Ok(
                json!({"method":METHOD,"window":window.text(),"fromMs":from,"throughMs":through,"estimatedInputTokensAvoided":tokens,"avoidedSeparateDeliveries":avoided,"complete":gap.is_none() && tokens.is_some() && avoided.is_some(),"gap":gap,"cost":cost,"percent":percent,
                    "series":Self::series(tx, id, (window, buckets), now, (started, through, raw_from))?}),
            )
        })
    }
    /// The saved sums for deliveries settled in `(from, through]`, and the first reason
    /// they are not the whole story: evidence before collection or eviction, a recorded
    /// gap overlapping the span, or an event without an estimate.
    fn figures(
        tx: &rusqlite::Transaction<'_>,
        id: &str,
        (from, through): (u64, u64),
        (started, raw_from): (u64, u64),
    ) -> Result<Figures, Error> {
        let (tokens, avoided, mut gap): Figures = tx.query_row("SELECT CASE WHEN COUNT(tokens)=COUNT(*) THEN COALESCE(SUM(tokens),0) END, CASE WHEN COUNT(avoided)=COUNT(*) THEN COALESCE(SUM(avoided),0) END, MIN(gap) FROM events WHERE identity_id=?1 AND settled>?2 AND settled<=?3",params![id,from as i64,through as i64],|r| Ok((optional_number(r,0)?,optional_number(r,1)?,r.get(2)?))).map_err(io)?;
        if from < started {
            gap = Some("before_collection".into());
        } else if from < raw_from {
            gap = Some("history_evicted".into());
        }
        let missing: Option<String> = tx.query_row("SELECT reason FROM gaps WHERE identity_id=?1 AND from_ms<=?3 AND through_ms>=?2 ORDER BY reason LIMIT 1",params![id,from as i64,through as i64],|r| r.get(0)).optional().map_err(io)?;
        Ok((tokens, avoided, missing.or(gap)))
    }
    /// The window cut into `usage report`'s buckets, or Core's rollup grid for
    /// `buckets`: from the last completed five-minute boundary back, as Core's rollup
    /// ends those windows, so saved and used bars line up; the last bucket may be
    /// shorter. A bucket not wholly collected yet, or with any gap, has a null token
    /// figure. One grouped query reads every bucket's sums, and the member's gaps are
    /// read once, with the same rules [`Self::figures`] applies to one span.
    fn series(
        tx: &rusqlite::Transaction<'_>,
        id: &str,
        (window, buckets): (Window, Option<u64>),
        now: u64,
        (started, through, raw_from): (u64, u64, u64),
    ) -> Result<Value, Error> {
        let (Some(duration), Some(width)) = (window.duration(), window.bucket(buckets)) else {
            return Ok(Value::Null);
        };
        let end = now - now % FIVE_MINUTES;
        let first = end.saturating_sub(duration);
        let count = (end - first).div_ceil(width) as usize;
        let mut sums: Vec<Figures> = vec![(Some(0), Some(0), None); count];
        let mut rows = tx
            .prepare("SELECT (settled-?2-1)/?4, CASE WHEN COUNT(tokens)=COUNT(*) THEN COALESCE(SUM(tokens),0) END, CASE WHEN COUNT(avoided)=COUNT(*) THEN COALESCE(SUM(avoided),0) END, MIN(gap) FROM events WHERE identity_id=?1 AND settled>?2 AND settled<=?3 GROUP BY 1")
            .map_err(io)?;
        let grouped = rows
            .query_map(params![id, first as i64, end as i64, width as i64], |r| {
                Ok((
                    number(r, 0)?,
                    optional_number(r, 1)?,
                    optional_number(r, 2)?,
                    r.get(3)?,
                ))
            })
            .map_err(io)?;
        for row in grouped {
            let (index, tokens, avoided, gap) = row.map_err(io)?;
            if let Some(sum) = sums.get_mut(index as usize) {
                *sum = (tokens, avoided, gap);
            }
        }
        let mut stored = tx
            .prepare(
                "SELECT from_ms,through_ms,reason FROM gaps WHERE identity_id=?1 ORDER BY reason",
            )
            .map_err(io)?;
        let recorded = stored
            .query_map([id], |r| {
                Ok((number(r, 0)?, number(r, 1)?, r.get::<_, String>(2)?))
            })
            .map_err(io)?
            .collect::<Result<Vec<_>, _>>()
            .map_err(io)?;
        let buckets = sums
            .into_iter()
            .enumerate()
            .map(|(index, (tokens, avoided, events_gap))| {
                let start = first + index as u64 * width;
                let stop = (start + width).min(end);
                let coverage = if start < started {
                    Some("before_collection".to_owned())
                } else if start < raw_from {
                    Some("history_evicted".to_owned())
                } else {
                    events_gap
                };
                let missing = recorded
                    .iter()
                    .find(|(from, to, _)| *from <= stop && *to >= start)
                    .map(|(_, _, reason)| reason.clone());
                Self::bucket(
                    (start, stop),
                    (tokens, avoided, missing.or(coverage)),
                    through,
                )
            })
            .collect();
        Ok(Value::Array(buckets))
    }
    /// One series bucket from its span's [`Figures`]: a tail past the collection
    /// watermark is uncollected, and any gap nulls the token figure.
    fn bucket(
        (start, stop): (u64, u64),
        (mut tokens, mut avoided, mut gap): Figures,
        through: u64,
    ) -> Value {
        if gap.is_none() && stop > through {
            gap = Some("uncollected_deliveries".into());
        }
        if gap.is_some() {
            tokens = None;
        }
        if matches!(
            gap.as_deref(),
            Some("uncollected_deliveries" | "before_collection" | "history_evicted")
        ) {
            avoided = None;
        }
        json!({"fromMs":start,"toMs":stop,"estimatedInputTokensAvoided":tokens,
            "avoidedSeparateDeliveries":avoided,"complete":gap.is_none() && tokens.is_some() && avoided.is_some(),"gap":gap})
    }
    /// The latest delivery turn: the newest delivered checklist and the delivered ones
    /// handed off back to back before it, each settled within two minutes of the next
    /// one's claim. `messages` counts their sealed references, `batches` the checklists.
    pub fn last_delivery(&mut self, id: &str) -> Result<Value, Error> {
        self.read(|tx| {
            let mut rows = tx
                .prepare("SELECT inputs FROM events WHERE identity_id=?1 AND delivered=1 AND settled IS NOT NULL ORDER BY settled DESC, sequence DESC LIMIT 64")
                .map_err(io)?;
            let settlements = rows
                .query_map([id], |r| r.get::<_, String>(0))
                .map_err(io)?
                .filter_map(|row| row.ok())
                .filter_map(|text| serde_json::from_str::<ChecklistSettlement>(&text).ok());
            let mut turn: Option<(u64, u64, u64, u64)> = None;
            for settlement in settlements {
                let Some(settled) = settlement.settled_at_ms else { continue };
                let count = settlement.sealed_count.unwrap_or(settlement.items.len() as u64);
                turn = match turn {
                    None => Some((settled, settlement.claimed_at_ms, count, 1)),
                    Some((at, claim, messages, batches)) if settled.saturating_add(TURN_GAP_MS) >= claim => {
                        Some((at, settlement.claimed_at_ms.min(claim), messages.saturating_add(count), batches + 1))
                    }
                    Some(_) => break,
                };
            }
            Ok(turn.map_or(Value::Null, |(at, _, messages, batches)| {
                json!({"settledAtMs":at,"messages":messages.min(MAX),"batches":batches})
            }))
        })
    }
}
fn add_gap(
    tx: &rusqlite::Transaction<'_>,
    id: &str,
    from: u64,
    through: u64,
    reason: &str,
) -> Result<(), Error> {
    tx.execute("INSERT INTO gaps VALUES(?1,?2,?3,?4) ON CONFLICT(identity_id,reason) DO UPDATE SET from_ms=MIN(from_ms,excluded.from_ms),through_ms=MAX(through_ms,excluded.through_ms)",params![id,from as i64,through as i64,reason]).map_err(io)?;
    Ok(())
}
fn prune(tx: &rusqlite::Transaction<'_>, now: u64, raw_limit: u64) -> Result<(), Error> {
    tx.execute(
        "DELETE FROM usage_minutes WHERE minute<?1",
        [now.saturating_sub(RETENTION) as i64],
    )
    .map_err(io)?;
    tx.execute(
        "UPDATE members SET raw_from=MAX(raw_from,?1)",
        [now.saturating_sub(RETENTION) as i64],
    )
    .map_err(io)?;
    tx.execute(
        "DELETE FROM events WHERE collected<?1",
        [now.saturating_sub(RETENTION) as i64],
    )
    .map_err(io)?;
    tx.execute(
        "DELETE FROM decisions WHERE at_ms<?1",
        [now.saturating_sub(RETENTION) as i64],
    )
    .map_err(io)?;
    let mut bytes: u64 = tx
        .query_row(
            "SELECT COALESCE(SUM(length(inputs)),0) FROM events",
            [],
            |r| number(r, 0),
        )
        .map_err(io)?;
    let mut usage_bytes = tx
        .query_row("SELECT COUNT(*) FROM usage_minutes", [], |r| number(r, 0))
        .map_err(io)?
        * usage::ROW_BYTES;
    let decisions = tx
        .query_row("SELECT COUNT(*) FROM decisions", [], |r| number(r, 0))
        .map_err(io)?;
    if decisions > decision::MAX_ROWS {
        tx.execute(
            "DELETE FROM decisions WHERE id NOT IN (SELECT id FROM decisions ORDER BY at_ms DESC,id DESC LIMIT ?1)",
            [decision::MAX_ROWS as i64],
        )
        .map_err(io)?;
    }
    let mut decision_bytes = decisions.min(decision::MAX_ROWS) * decision::ROW_BYTES;
    while bytes + usage_bytes + decision_bytes > raw_limit {
        let usage_oldest: Option<(String, u64)> = tx
            .query_row(
                "SELECT identity_id,minute FROM usage_minutes ORDER BY minute LIMIT 1",
                [],
                |r| Ok((r.get(0)?, number(r, 1)?)),
            )
            .optional()
            .map_err(io)?;
        let event_oldest: Option<u64> = tx
            .query_row(
                "SELECT collected FROM events ORDER BY collected,sequence LIMIT 1",
                [],
                |r| number(r, 0),
            )
            .optional()
            .map_err(io)?;
        let decision_oldest: Option<u64> = tx
            .query_row(
                "SELECT at_ms FROM decisions ORDER BY at_ms,id LIMIT 1",
                [],
                |r| number(r, 0),
            )
            .optional()
            .map_err(io)?;
        // Oldest evidence goes first, whichever table holds it.
        if let Some(at) = decision_oldest
            && usage_oldest
                .as_ref()
                .is_none_or(|(_, minute)| at <= *minute)
            && event_oldest.is_none_or(|time| at <= time)
        {
            tx.execute(
                "DELETE FROM decisions WHERE id=(SELECT id FROM decisions ORDER BY at_ms,id LIMIT 1)",
                [],
            )
            .map_err(io)?;
            decision_bytes = decision_bytes.saturating_sub(decision::ROW_BYTES);
            continue;
        }
        if let Some((id, minute)) = usage_oldest
            && event_oldest.is_none_or(|time| minute <= time)
        {
            tx.execute(
                "DELETE FROM usage_minutes WHERE identity_id=?1 AND minute=?2",
                params![id, minute as i64],
            )
            .map_err(io)?;
            usage_bytes = usage_bytes.saturating_sub(usage::ROW_BYTES);
            continue;
        }
        let (id,checklist,settled,size): (String,String,Option<u64>,u64) = tx.query_row("SELECT identity_id,checklist_id,settled,length(inputs) FROM events ORDER BY collected,sequence LIMIT 1",[],|r| Ok((r.get(0)?,r.get(1)?,optional_number(r,2)?,number(r,3)?))).map_err(io)?;
        tx.execute(
            "DELETE FROM events WHERE identity_id=?1 AND checklist_id=?2",
            params![id, checklist],
        )
        .map_err(io)?;
        tx.execute(
            "UPDATE members SET raw_from=MAX(raw_from,?2) WHERE id=?1",
            params![id, settled.unwrap_or(now).saturating_add(1).min(MAX) as i64],
        )
        .map_err(io)?;
        bytes = bytes.saturating_sub(size);
    }
    tx.execute(
        "DELETE FROM gaps WHERE through_ms<(SELECT MAX(0,through-?1) FROM members WHERE id=gaps.identity_id)",
        [(7 * DAY) as i64],
    )
    .map_err(io)?;
    Ok(())
}

#[cfg(test)]
mod test_support;
#[cfg(test)]
#[path = "tests.rs"]
mod tests;
