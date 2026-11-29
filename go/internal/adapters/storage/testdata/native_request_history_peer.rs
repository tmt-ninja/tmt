//! Reproduce the native request-detail contract on a private SQLite fixture.
use rusqlite::{Connection, params};
use std::path::Path;
use tmt_adapters::{request_history::encode_history_detail, storage::Storage};
use tmt_core::request::{RequestError, RequestService};

fn main() {
    let path = std::env::args().nth(1).unwrap();
    let path = Path::new(&path);
    assert!(path.is_absolute() && path.parent().unwrap().read_dir().unwrap().next().is_none());
    let mut storage = Storage::open(path).unwrap();
    let db = Connection::open(path).unwrap();
    db.execute_batch(
        "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES
         ('sender','sender','sender','saved','1000','1000'),('receiver','receiver','receiver','saved','1000','1000');
         INSERT INTO request_recipient_attention_identities VALUES ('receiver',1,1);",
    ).unwrap();
    let prompt = "prompt 😺\0\r\n ";
    let body = "exact answer 🐈\0\n ";
    for (id, attempt, reply, retention) in [
        ("history-detail", "a_history-detail", Some(10000), 86420000),
        ("history-typed", "a_history-typed", None, 86411000),
    ] {
        db.execute(
            "INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
                originator_kind,originator_identity_id,wait_active,status,inject_preamble,
                cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
                message_text,message_bytes,message_expires_at_ms,response_submitted_at_ms,
                recipient_attention_revision,thread_root_request_id,retention_days)
             VALUES (?1,?2,'inbox','receiver','explicit','sender',0,'queued',0,0,10000,11000,?3,?4,?5,20000,?6,1,'parent',1)",
            params![attempt, id, retention, prompt, prompt.len() as i64, reply],
        ).unwrap();
    }
    db.execute(
        "UPDATE request_attempts SET keep_reply=1,keep_removed=1 WHERE request_id='history-detail'",
        [],
    )
    .unwrap();
    db.execute(
        "INSERT INTO request_responses(request_id,attempt_id,route_kind,route_recipient_identity_id,
            body,body_bytes,submitted_at_ms,response_expires_at_ms)
         VALUES ('history-detail','a_history-detail','inbox','receiver',?1,?2,10000,86410000)",
        params![body, body.len() as i64],
    ).unwrap();
    db.execute_batch(
        "INSERT INTO request_delivery_policies(request_id,urgent,kind,automatic,mode)
         VALUES('history-typed',0,'fyi',1,'passthrough');
         INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
         VALUES('history-typed',10000,'pending');",
    )
    .unwrap();
    let show = |storage: &mut Storage, id: &str, now| {
        let mut service = RequestService::new(storage, || now);
        match service.request_detail(id) {
            Ok(detail) => {
                let mark = db
                    .query_row(
                        "SELECT keep_reply=1 FROM request_attempts WHERE request_id=?1",
                        [id],
                        |row| row.get(0),
                    )
                    .unwrap();
                println!(
                    "{}",
                    std::str::from_utf8(&encode_history_detail(&detail, mark)).unwrap()
                );
            }
            Err(RequestError::NotFound) => println!("missing"),
            Err(err) => panic!("history fixture: {err:?}"),
        }
    };
    for now in [19999, 20000, 86410000, 86420000] {
        show(&mut storage, "history-detail", now);
    }
    show(&mut storage, "history-typed", 610000);
    show(&mut storage, "history-typed", 610001);
    db.execute_batch(
        "UPDATE request_passthrough SET state='bound',bound_session='pi-one',bound_at_ms=12000,folded=1
           WHERE request_id='history-typed';",
    ).unwrap();
    show(&mut storage, "history-typed", 21612000);
    show(&mut storage, "history-typed", 21612001);
    db.execute_batch(
        "INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
           VALUES('input-batch','receiver','binding','pi','pi-one',12,'start',12000);
         INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,created_ms)
           VALUES('receiver','input-batch','input','history-typed',12000);
         UPDATE request_passthrough SET state='answered',answer_text='turn answer',answer_provider='pi',
           answer_truncated=1,answer_ended_ms=13000,settled_at_ms=13000,answer_response=42
           WHERE request_id='history-typed';",
    ).unwrap();
    show(&mut storage, "history-typed", 13000);
    storage.close().unwrap();
}
