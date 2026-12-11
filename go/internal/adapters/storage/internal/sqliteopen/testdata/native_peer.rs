//! Peer for the opt-in mixed SQLite check. Link against the native build's rusqlite.

use rusqlite::{Connection, Error, ErrorCode, OpenFlags, TransactionBehavior};
use std::{env, path::PathBuf, time::Duration};

fn main() {
    let mut args = env::args_os().skip(1);
    let path = PathBuf::from(args.next().expect("private database path"));
    let phase = args.next().expect("probe phase");
    assert!(args.next().is_none());
    let flags = OpenFlags::SQLITE_OPEN_NOFOLLOW;
    let reader = Connection::open_with_flags(&path, flags | OpenFlags::SQLITE_OPEN_READ_ONLY)
        .expect("open native reader");
    let sum: i64 = reader
        .query_row("SELECT SUM(value) FROM proof", [], |row| row.get(0))
        .expect("read native snapshot");
    drop(reader);
    if phase == "after-close" {
        assert_eq!(sum, 51);
        println!("after-close snapshot={sum}");
        return;
    }

    let mut writer = Connection::open_with_flags(&path, flags | OpenFlags::SQLITE_OPEN_READ_WRITE)
        .expect("open native writer");
    writer
        .busy_timeout(Duration::ZERO)
        .expect("zero writer wait");
    if phase == "before-commit" {
        assert_eq!(sum, 37);
        match writer.transaction_with_behavior(TransactionBehavior::Immediate) {
            Err(Error::SqliteFailure(failure, _)) if failure.code == ErrorCode::DatabaseBusy => (),
            other => panic!("expected SQLITE_BUSY, got {other:?}"),
        }
        println!("before-commit snapshot={sum} writer=busy");
    } else {
        assert_eq!(phase, "after-commit");
        assert_eq!(sum, 42);
        let inserted = writer.execute("INSERT INTO proof VALUES(9)", []).unwrap();
        assert_eq!(inserted, 1);
        println!("after-commit snapshot={sum} inserted={inserted}");
    }
}
