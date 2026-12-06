use super::*;
use crate::cron::ScheduleInput;

fn job(squad: &str) -> Job {
    Job::new(
        (if squad == "infra" {
            "55555555-5555-4555-8555-555555555555"
        } else {
            "44444444-4444-4444-8444-444444444444"
        })
        .into(),
        "owner-uuid".into(),
        "literal {time}\n!\0 message".into(),
        Schedule::parse(
            ScheduleInput::Every {
                duration: "30m",
                from: None,
            },
            "UTC",
            123,
        )
        .unwrap(),
    )
}

#[test]
fn room_identity_scopes_counters_even_when_a_squad_name_is_reused() {
    let mut jobs = Jobs::default();
    let mut first = job("product");
    first.room_id = "11111111-1111-4111-8111-111111111111".into();
    let mut replacement = job("product");
    replacement.room_id = "22222222-2222-4222-8222-222222222222".into();
    assert_eq!(jobs.insert(first).unwrap(), "c1");
    assert_eq!(jobs.insert(replacement).unwrap(), "c1");
}

#[test]
fn room_counter_survives_rename_and_removing_the_last_job() {
    let mut jobs = Jobs::default();
    let room = "11111111-1111-4111-8111-111111111111";
    let mut first = job("product");
    first.room_id = room.into();
    assert_eq!(jobs.insert(first).unwrap(), "c1");
    assert!(jobs.remove(room, "c1").is_some(), "remove by room UUID");
    let mut renamed = job("platform");
    renamed.room_id = room.into();
    assert_eq!(jobs.insert(renamed).unwrap(), "c2");
}

#[test]
fn room_uuid_store_accepts_an_empty_v2_document() {
    let decoded = Jobs::from_document(&json!({"version":2,"counters":{},"jobs":[]}));
    assert!(decoded.is_ok(), "a valid v2 document must be readable");
}

#[test]
fn room_uuid_store_refuses_a_non_uuid_counter_key() {
    let document = json!({"version": 2, "counters": {"not-a-room-uuid": 3}, "jobs": []});
    assert!(
        Jobs::from_document(&document).is_err(),
        "v2 counter keys must be room UUIDs"
    );
}

#[test]
fn room_uuid_store_allows_the_same_id_in_different_rooms() {
    let room_a = "11111111-1111-4111-8111-111111111111";
    let room_b = "22222222-2222-4222-8222-222222222222";
    let document = json!({
        "version": 2,
        "counters": {(room_a): 1, (room_b): 1},
        "jobs": [
            {"id":"c1", "roomId":room_a, "ownerId":"owner-uuid", "message":"a",
             "revision":1, "state":"on", "pause":null,
             "schedule":{"kind":"every", "zone":"UTC", "seconds":1800, "anchorMs":0, "from":null}},
            {"id":"c1", "roomId":room_b, "ownerId":"owner-uuid", "message":"b",
             "revision":1, "state":"on", "pause":null,
             "schedule":{"kind":"every", "zone":"UTC", "seconds":1800, "anchorMs":0, "from":null}}
        ]
    });
    let decoded = Jobs::from_document(&document);
    assert!(decoded.is_ok(), "distinct rooms may each have a c1");
    assert_eq!(decoded.unwrap().jobs().len(), 2);
}
