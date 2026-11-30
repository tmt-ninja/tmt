use super::test_support::*;
use super::*;
use crate::test_support::{replace_stored_jobs, stored_jobs};
use std::fs;

#[test]
fn legacy_cron_migration_drops_only_a_missing_counter_and_retains_live_jobs() {
    let f = Fixture::new();
    let legacy = json!({
        "version": 1,
        "counters": {"product": 7, "retired": 4},
        "jobs": [{
            "id": "c3", "squad": "product", "roomId": ROOM, "ownerId": WORKER,
            "message": "legacy exact text", "revision": 2, "state": "on", "pause": null,
            "schedule": {"kind": "every", "seconds": 1800, "anchorMs": 0, "from": null, "zone": "UTC"}
        }]
    });
    f.seed_legacy(legacy.to_string().as_bytes());
    let listed = list_jobs(&f.core, &f.config, None, 100).unwrap();
    assert_eq!(listed.jobs.len(), 1);
    assert_eq!(listed.jobs[0].job.message, "legacy exact text");
    let migrated: Value = serde_json::from_slice(
        &Store::new(&f.directory.join("ops"))
            .unwrap()
            .frozen_for_core()
            .unwrap()
            .unwrap()
            .bytes,
    )
    .unwrap();
    assert_eq!(migrated["version"], 2, "the retained import source is v2");
    assert_eq!(migrated["counters"][ROOM], 7);
    assert_eq!(migrated["counters"].as_object().unwrap().len(), 1);
    assert!(migrated["jobs"][0].get("squad").is_none());
}

#[test]
fn legacy_jobs_keep_their_room_after_a_name_is_reused() {
    let f = Fixture::new();
    let retired = "55555555-5555-4555-8555-555555555555";
    let legacy = json!({"version": 1, "counters": {"product": 7}, "jobs": [{
        "id":"c1", "squad":"product", "roomId":retired, "ownerId":WORKER,
        "message":"original room", "revision":1, "state":"on", "pause":null,
        "schedule":{"kind":"every", "seconds":1800, "anchorMs":0, "from":null, "zone":"UTC"}
    }]});
    f.seed_legacy(legacy.to_string().as_bytes());
    let listed = list_jobs(&f.core, &f.config, None, 100).unwrap();
    assert!(
        listed.jobs.is_empty(),
        "replacement room must not inherit the old job"
    );
    let migrated: Value = serde_json::from_slice(
        &Store::new(&f.directory.join("ops"))
            .unwrap()
            .frozen_for_core()
            .unwrap()
            .unwrap()
            .bytes,
    )
    .unwrap();
    assert_eq!(migrated["jobs"][0]["roomId"], retired);
    assert_eq!(migrated["counters"][retired], 7);
}

#[test]
fn conflict_export_warns_once_per_cli_and_board_channel() {
    let f = Fixture::new();
    let make = |id: &str, squad: &str| {
        json!({
            "id":id,"squad":squad,"roomId":ROOM,"ownerId":WORKER,
            "message":squad,"revision":1,"state":"on","pause":null,
            "schedule":{"kind":"every","seconds":1800,"anchorMs":0,"from":null,"zone":"UTC"}
        })
    };
    let legacy = json!({"version":1,"counters":{"product":7,"old-name":12},
        "jobs":[make("c1","product"),make("c1","old-name"),make("c2","product")]});
    let bytes = serde_json::to_vec(&legacy).unwrap();
    f.seed_legacy(&bytes);
    ready(&f.core).unwrap();
    ready(&f.core).unwrap();
    let first = list_jobs(&f.core, &f.config, None, 100).unwrap();
    assert_eq!(first.jobs.len(), 1);
    assert_eq!(first.jobs[0].job.id(), "c2");
    assert_eq!(first.warnings.len(), 1);
    let message = &first.warnings[0].message;
    let exports: Vec<_> = fs::read_dir(f.directory.join("ops/cron"))
        .unwrap()
        .map(|entry| entry.unwrap().path())
        .filter(|path| {
            path.file_name()
                .unwrap()
                .to_string_lossy()
                .starts_with("jobs-conflict-")
        })
        .collect();
    assert_eq!(exports.len(), 1);
    assert!(message.contains(exports[0].to_str().unwrap()));
    assert_eq!(fs::read(&exports[0]).unwrap(), bytes);
    let migrated: Value = serde_json::from_slice(
        &Store::new(&f.directory.join("ops"))
            .unwrap()
            .frozen_for_core()
            .unwrap()
            .unwrap()
            .bytes,
    )
    .unwrap();
    assert_eq!(migrated["counters"][ROOM], 12);
    assert!(
        list_jobs(&f.core, &f.config, None, 100)
            .unwrap()
            .warnings
            .is_empty()
    );
    f.core.paths.use_board_notices();
    assert!(
        list_jobs(&f.core, &f.config, None, 100)
            .unwrap()
            .warnings
            .is_empty()
    );
    assert!(
        f.core
            .paths
            .take_cron_notice()
            .unwrap()
            .contains(exports[0].to_str().unwrap())
    );
    assert!(
        list_jobs(&f.core, &f.config, None, 100)
            .unwrap()
            .warnings
            .is_empty()
    );
}

#[test]
fn missing_squad_owner_is_listed_paused_and_readding_it_does_not_resume() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    f.change_model(|model| model["rosterWithout"] = json!([WORKER]));
    let listed = list_jobs(&f.core, &f.config, Some("product"), 100).unwrap();
    assert_eq!(listed.jobs.len(), 1);
    let missing = &listed.jobs[0];
    assert!(missing.owner_missing);
    assert_eq!(missing.state_label(), "paused · owner missing");
    assert_eq!(missing.job.owner_id.as_deref(), Some(WORKER));
    assert_eq!(missing.job.pause.as_ref().unwrap().at_ms, 100);
    assert!(missing.next_ms.is_empty());
    assert_eq!(missing.job.revision, job.revision + 1);
    assert_eq!(missing.document()["ownerMissing"], true);
    f.change_model(|model| model["rosterWithout"] = json!([]));
    let restored = show_job(&f.core, &f.config, &JobKey::of(&job), 200).unwrap();
    assert!(!restored.owner_missing);
    assert_eq!(restored.job.pause, missing.job.pause);
    assert_eq!(restored.job.revision, missing.job.revision);
    assert_eq!(f.current_jobs().jobs()[0].state(), "paused");
    assert!(
        f.mutate(&user, &restored.job, Mutation::Resume)
            .unwrap()
            .job
            .job
            .pause
            .is_none()
    );
}

#[test]
fn manual_admission_and_explicit_resume_persist_missing_owner_pause_before_refusing() {
    for resume in [false, true] {
        let f = Fixture::new();
        let user = f.actor(USER);
        let job = f.add(&user, WORKER).unwrap().job.job;
        f.change_model(|model| model["rosterWithout"] = json!([WORKER]));
        let error = if resume {
            f.mutate(&user, &job, Mutation::Resume).err().unwrap()
        } else {
            authorize_write(&f.core, &JobKey::of(&job), &f.actor(USER), job.revision).unwrap_err()
        };
        assert_eq!(error.code, "SQUAD_NOT_A_MEMBER");
        let stored = f.current_jobs();
        let paused = &stored.jobs()[0];
        assert!(paused.pause.is_some());
        assert_eq!(paused.revision, job.revision + 1);
        let reassigned = f
            .mutate(
                &user,
                paused,
                Mutation::Reassign {
                    owner_id: LEAD.into(),
                },
            )
            .unwrap()
            .job
            .job;
        assert_eq!(reassigned.pause, paused.pause);
        assert_eq!(reassigned.owner_id.as_deref(), Some(LEAD));
    }
}

#[test]
fn direct_reassignment_of_a_missing_owner_keeps_a_pause_until_explicit_resume() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    f.change_model(|model| model["rosterWithout"] = json!([WORKER]));
    let reassigned = f
        .mutate(
            &user,
            &job,
            Mutation::Reassign {
                owner_id: LEAD.into(),
            },
        )
        .unwrap()
        .job
        .job;
    assert!(reassigned.pause.is_some());
    // A missing-owner pause may be durably published before reassignment.
    // The new revision must advance; neither operation may clear that pause.
    assert!(reassigned.revision > job.revision);
    assert!(
        f.mutate(&user, &reassigned, Mutation::Resume)
            .unwrap()
            .job
            .job
            .pause
            .is_none()
    );
}

#[test]
fn failed_or_incomplete_owner_observation_never_claims_missing_or_changes_jobs() {
    for malformed in [false, true] {
        let f = Fixture::new();
        let job = f.add(&f.actor(USER), WORKER).unwrap().job.job;
        let before = stored_jobs(&f.directory);
        let before_jobs = f.current_jobs();
        f.change_model(|model| {
            if malformed {
                model["malformedReferences"] = json!(true);
            } else {
                model["failOperation"] = json!("rooms.roster");
            }
        });
        assert!(list_jobs(&f.core, &f.config, Some("product"), 100).is_err());
        assert!(authorize_write(&f.core, &JobKey::of(&job), &f.actor(USER), job.revision).is_err());
        assert_eq!(stored_jobs(&f.directory), before);
        assert_eq!(f.current_jobs(), before_jobs);
    }
}

#[test]
fn reads_are_unrestricted_and_actor_admission_never_falls_back_from_a_member() {
    let f = Fixture::new();
    assert!(
        list_jobs(&f.core, &f.config, None, 0)
            .unwrap()
            .jobs
            .is_empty()
    );
    assert!(f.current_jobs().jobs().is_empty());
    assert!(
        f.model()["jobCounters"].as_object().unwrap().is_empty(),
        "empty-source adoption allocates no job selector"
    );
    let bytes = fs::read(f.config.path()).unwrap();
    f.change_model(|m| m["caller"] = json!(WORKER));
    let member = actor(&f.core, None).unwrap();
    assert_eq!(member.id, WORKER);
    assert_eq!(
        f.add(&member, WORKER).err().unwrap().code,
        "SQUAD_CRON_PERMISSION_DENIED"
    );
    f.change_model(|m| m["caller"] = json!("ambiguous"));
    assert_eq!(
        actor(&f.core, None).unwrap_err().code,
        "CALLER_IDENTITY_AMBIGUOUS"
    );
    let job = f.add(&f.actor(LEAD), WORKER).unwrap().job.job;
    assert_eq!(
        show_job(&f.core, &f.config, &JobKey::of(&job), 0)
            .unwrap()
            .next_ms
            .len(),
        3
    );
    assert_eq!(fs::read(f.config.path()).unwrap(), bytes);
}

#[test]
fn locked_revision_room_and_membership_guards_preserve_the_published_job() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    let paused = f.mutate(&user, &job, Mutation::Pause).unwrap().job.job;
    let before = stored_jobs(&f.directory);
    let before_jobs = f.current_jobs();
    assert_eq!(
        f.mutate(&user, &job, Mutation::Resume).err().unwrap().code,
        "SQUAD_CRON_REVISION_CONFLICT"
    );
    assert_eq!(
        authorize_write(&f.core, &JobKey::of(&job), &user, job.revision)
            .unwrap_err()
            .code,
        "SQUAD_CRON_REVISION_CONFLICT"
    );
    assert_eq!(f.current_jobs().jobs()[0].state(), "paused");
    f.change_model(|m| m["room"] = json!("55555555-5555-4555-8555-555555555555"));
    assert_eq!(
        f.mutate(&user, &paused, Mutation::Resume)
            .err()
            .unwrap()
            .code,
        "ROOM_NOT_FOUND"
    );
    assert_eq!(f.add(&user, WORKER).err().unwrap().code, "ROOM_NOT_FOUND");
    assert_eq!(stored_jobs(&f.directory), before);
    assert_eq!(f.current_jobs(), before_jobs);
    let calls = f.model()["calls"].as_array().unwrap().clone();
    // Final admission is Core's writer fence. Ops must never hold its private
    // writer across a public Core observation or effect.
    assert!(
        calls
            .iter()
            .any(|call| call["request"]["operation"] == "rooms.roster")
    );
    assert!(calls.iter().all(|call| call["locked"] != true));
}

#[test]
fn notices_target_owners_suppress_actor_and_never_undo_a_committed_change() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let lead = f.actor(LEAD);
    let job = f.add(&user, WORKER).unwrap().job.job;
    let paused = f.mutate(&user, &job, Mutation::Pause).unwrap().job.job;
    let resumed = f.mutate(&user, &paused, Mutation::Resume).unwrap().job.job;
    let reassigned = f
        .mutate(
            &user,
            &resumed,
            Mutation::Reassign {
                owner_id: LEAD.into(),
            },
        )
        .unwrap()
        .job
        .job;
    let notices = f.model()["notices"].as_array().unwrap().clone();
    assert_eq!(notices.len(), 5);
    assert_eq!(notices[3]["input"]["recipientIds"], json!([WORKER]));
    assert_eq!(notices[4]["input"]["recipientIds"], json!([LEAD]));
    assert!(
        notices[4]["input"]["message"]
            .as_str()
            .unwrap()
            .contains("literal {time}\\n!\\u{0} message")
    );
    for notice in &notices {
        assert_eq!(notice["input"]["kind"], "announcement");
        assert!(
            notice["input"]["message"]
                .as_str()
                .unwrap()
                .starts_with("▚ ⏱")
        );
        assert!(!notice["input"]["message"].as_str().unwrap().contains('\n'));
    }
    let paused = f
        .mutate(&lead, &reassigned, Mutation::Pause)
        .unwrap()
        .job
        .job;
    assert_eq!(f.model()["notices"].as_array().unwrap().len(), 5);
    assert!(!f.mutate(&lead, &paused, Mutation::Pause).unwrap().changed);
    f.change_model(|m| m["noticeFailure"] = json!(true));
    let applied = f.mutate(&user, &paused, Mutation::Resume).unwrap();
    assert_eq!(applied.job.job.state(), "on");
    assert_eq!(applied.warnings[0].code, "DISPATCH_FAILURE");
    assert_eq!(f.current_jobs().jobs()[0], applied.job.job);
}

#[test]
fn change_announcements_declare_automation_and_only_that_refusal_is_retried() {
    let dispatches = |f: &Fixture| {
        f.model()["calls"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|call| call["request"]["operation"] == "dispatch.create")
            .count()
    };
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    let model = f.model();
    assert_eq!(model["notices"].as_array().unwrap().len(), 1);
    assert_eq!(model["notices"][0]["input"]["origin"], "automation");

    // A Core from before origins refuses the field; the notice is sent again without it.
    f.change_model(|m| m["rejectOrigin"] = json!(true));
    let paused = f.mutate(&user, &job, Mutation::Pause).unwrap();
    assert!(paused.warnings.is_empty());
    let model = f.model();
    assert_eq!(model["notices"].as_array().unwrap().len(), 2);
    assert!(model["notices"][1]["input"].get("origin").is_none());

    // Any other refusal is reported once, not retried.
    f.change_model(|m| {
        m["rejectOrigin"] = json!(false);
        m["noticeFailure"] = json!(true);
    });
    let before = dispatches(&f);
    let resumed = f.mutate(&user, &paused.job.job, Mutation::Resume).unwrap();
    assert_eq!(resumed.warnings[0].code, "DISPATCH_FAILURE");
    assert_eq!(dispatches(&f), before + 1);
}

#[test]
fn legacy_and_current_retirement_hooks_follow_room_after_rename_only_once() {
    let f = Fixture::new();
    let original = f.add(&f.actor(USER), WORKER).unwrap().job.job;
    f.change_model(|model| {
        model["roomName"] = json!("squad-renamed");
        model["hooks"].as_array_mut().unwrap().push(json!({
            "consumer": "squad-cron", "identityId": WORKER,
            "reference": format!("{}:product:{}", ROOM, original.id())
        }));
        model["retired"] = json!([WORKER]);
    });
    drain_retired(&f.core, &f.config, 200).unwrap();
    let stored = f.current_jobs();
    let job = &stored.jobs()[0];
    assert_eq!(job.owner_id, None);
    assert_eq!(
        job.revision,
        original.revision + 1,
        "duplicate hooks change the job once"
    );
    assert!(f.model()["hooks"].as_array().unwrap().is_empty());
}

#[test]
fn retirement_is_durable_before_ack_and_obsolete_hooks_cannot_clear_a_new_owner() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let original = f.add(&user, WORKER).unwrap().job.job;
    let new = f
        .mutate(
            &user,
            &original,
            Mutation::Reassign {
                owner_id: LEAD.into(),
            },
        )
        .unwrap()
        .job
        .job;
    f.change_model(|m| m["retired"] = json!([WORKER]));
    assert!(drain_retired(&f.core, &f.config, 200).unwrap().is_empty());
    assert_eq!(f.current_jobs().jobs()[0], new);
    let f = Fixture::new();
    let user = f.actor(USER);
    let owned = f.add(&user, WORKER).unwrap().job.job;
    f.change_model(|m| m["retired"] = json!([WORKER]));
    f.change_model(|m| m["nowMs"] = json!(300));
    let view = show_job(&f.core, &f.config, &JobKey::of(&owned), 300).unwrap();
    assert_eq!(view.job.state(), "no owner");
    assert_eq!(view.job.revision, owned.revision + 1);
    assert_eq!(view.job.pause.as_ref().unwrap().at_ms, 300);
    assert!(f.model()["hooks"].as_array().unwrap().is_empty());
    let notices = f.model()["notices"].as_array().unwrap().clone();
    assert_eq!(
        notices.last().unwrap()["input"]["recipientIds"],
        json!([LEAD])
    );
    assert_eq!(notices.last().unwrap()["originator"], "anonymous");
    assert!(drain_retired(&f.core, &f.config, 400).unwrap().is_empty());
    assert_eq!(
        f.model()["notices"].as_array().unwrap().len(),
        notices.len()
    );
    assert_eq!(
        f.mutate(&user, &view.job, Mutation::Resume)
            .err()
            .unwrap()
            .code,
        "SQUAD_CRON_NO_OWNER"
    );
}

#[test]
fn failed_hook_registration_rolls_back_and_non_members_cannot_own_jobs() {
    let f = Fixture::new();
    let user = f.actor(USER);
    f.change_model(|m| m["hookFailure"] = json!(true));
    assert_eq!(f.add(&user, WORKER).err().unwrap().code, "HOOK_FAILURE");
    assert!(f.current_jobs().jobs().is_empty());
    f.change_model(|m| m["hookFailure"] = json!(false));
    let job = f.add(&user, WORKER).unwrap().job.job;
    assert_eq!(job.id(), "c1");
    f.change_model(|m| m["rosterWithout"] = json!([WORKER]));
    assert_eq!(
        authorize_write(&f.core, &JobKey::of(&job), &f.actor(USER), job.revision)
            .unwrap_err()
            .code,
        "SQUAD_NOT_A_MEMBER"
    );
    let paused = f.current_jobs().jobs()[0].clone();
    assert_eq!(paused.revision, job.revision + 1);
    assert!(paused.pause.is_some());
    let empty = f.mutate(
        &user,
        &paused,
        Mutation::Edit {
            message: Some(" \n".into()),
            schedule: None,
        },
    );
    assert_eq!(empty.err().unwrap().code, "SQUAD_CRON_MESSAGE_INVALID");
    assert_eq!(f.current_jobs().jobs()[0].owner_id.as_deref(), Some(WORKER));
}

#[test]
fn schedule_text_round_trips_through_the_editor_grammar() {
    let now = 1_700_000_000_000;
    for text in [
        "every 30m",
        "every 3h from 09:00",
        "daily 23:00",
        "weekdays 09:00",
        "mon,thu 10:00",
        "cron 0 */3 * * *",
    ] {
        let parsed = parse_schedule_text(text, "Asia/Tokyo", now).unwrap();
        assert_eq!(schedule_text(&parsed), text, "{text}");
    }
    // A bare five-field expression is the same schedule as the shown `cron …` form.
    assert_eq!(
        parse_schedule_text(" 0  */3 * * * ", "Asia/Tokyo", now).unwrap(),
        parse_schedule_text("cron 0 */3 * * *", "Asia/Tokyo", now).unwrap()
    );
    for text in [
        "",
        "soon",
        "every",
        "every 0m",
        "daily",
        "daily 25:00",
        "0 0 *",
    ] {
        assert_eq!(
            parse_schedule_text(text, "Asia/Tokyo", now)
                .unwrap_err()
                .code,
            "SQUAD_CRON_SCHEDULE_INVALID",
            "{text:?}"
        );
    }
}

#[test]
fn departure_pause_survives_readd_and_reassign_until_explicit_resume() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    assert_eq!(
        with_departure_pause(&f.core, ROOM, WORKER, 500, || ())
            .unwrap()
            .0,
        [job.id()]
    );
    f.change_model(|model| model["rosterWithout"] = json!([WORKER]));
    let stored = f.current_jobs().jobs()[0].clone();
    assert_eq!(stored.state(), "paused");
    f.change_model(|model| model["rosterWithout"] = json!([]));
    let seen = show_job(&f.core, &f.config, &JobKey::of(&stored), 600).unwrap();
    assert_eq!(seen.job.state(), "paused");
    assert!(seen.next_ms.is_empty());
    let reassigned = f
        .mutate(
            &user,
            &stored,
            Mutation::Reassign {
                owner_id: LEAD.into(),
            },
        )
        .unwrap()
        .job
        .job;
    assert_eq!(reassigned.pause, stored.pause);
    assert_eq!(reassigned.state(), "paused");
    let resumed = f
        .mutate(&user, &reassigned, Mutation::Resume)
        .unwrap()
        .job
        .job;
    assert_eq!(resumed.state(), "on");
}

#[test]
fn membership_service_pauses_before_leave_and_keeps_other_metadata() {
    let f = Fixture::new();
    let user = f.actor(USER);
    f.add(&user, WORKER).unwrap();
    f.change_model(|model| {
        model["members"][2]["metadata"] = json!({"squad.product.state":"working", "squad.other.task":"kept", "task":"identity field"});
    });
    let selected = Squad::resolve(&f.core, Some("product")).unwrap();
    let result = crate::membership::remove(&f.core, &selected, WORKER).unwrap();
    assert!(result.complete);
    assert_eq!(result.document["pausedTimers"], json!(["c1"]));
    assert_eq!(f.model()["jobsAtLeave"]["jobs"][0]["state"], "paused");
    assert_eq!(result.document["cleared"], json!(["state"]));
    assert_eq!(f.current_jobs().jobs()[0].state(), "paused");
    assert_eq!(
        f.model()["members"][2]["metadata"],
        json!({"squad.other.task":"kept", "task":"identity field"})
    );
}

#[test]
fn failed_pause_publication_refuses_membership_leave() {
    let f = Fixture::new();
    f.add(&f.actor(USER), WORKER).unwrap();
    // A real store failure must happen before the public leave command.
    replace_stored_jobs(&f.directory, b"not a cron document");
    let selected = Squad {
        name: "product".into(),
        room_id: ROOM.into(),
    };
    let error = crate::membership::remove(&f.core, &selected, WORKER)
        .err()
        .unwrap();
    assert_eq!(error.code, "SQUAD_CRON_STORE_INVALID");
    assert!(f.model()["rosterWithout"].as_array().unwrap().is_empty());
    assert!(
        !f.model()["calls"]
            .as_array()
            .unwrap()
            .iter()
            .any(|call| call["command"][0] == "room" && call["command"][1] == "leave")
    );
}

#[test]
fn a_busy_store_names_its_cause_and_the_one_retry() {
    let what =
        "Another Ops process still holds the cron store lock after 5 s, so nothing was saved.";
    let error = SquadError::from(cron::Error {
        code: cron::STORE_BUSY.into(),
        message: what.into(),
    });
    assert_eq!(error.code, "SQUAD_CRON_STORE_BUSY");
    assert_eq!(error.human(), (what, Some("Run the same command again.")));
    assert_eq!(error.message, format!("{what} Run the same command again."));
}

#[test]
fn lost_leave_response_keeps_pause_and_reports_unknown_without_replaying() {
    let f = Fixture::new();
    f.add(&f.actor(USER), WORKER).unwrap();
    f.change_model(|model| model["loseLeaveResponse"] = json!(true));
    let selected = Squad {
        name: "product".into(),
        room_id: ROOM.into(),
    };
    let outcome = crate::membership::remove(&f.core, &selected, WORKER).unwrap();
    assert!(!outcome.complete);
    assert_eq!(outcome.document["failed"]["status"], "Unknown");
    assert!(outcome.document["removed"].is_null());
    assert_eq!(outcome.document["pausedTimers"], json!(["c1"]));
    assert_eq!(
        f.model()["calls"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|call| call["command"][0] == "room" && call["command"][1] == "leave")
            .count(),
        1
    );
    assert_eq!(f.current_jobs().jobs()[0].state(), "paused");
}

#[test]
fn metadata_failure_after_leave_reports_the_confirmed_removal_and_retained_pause() {
    let f = Fixture::new();
    f.add(&f.actor(USER), WORKER).unwrap();
    f.change_model(|model| {
        model["members"][2]["metadata"] = json!({"squad.product.state":"working"});
        model["metaRemoveFailure"] = json!("STORAGE_UNAVAILABLE");
    });
    let selected = Squad {
        name: "product".into(),
        room_id: ROOM.into(),
    };
    let outcome = crate::membership::remove(&f.core, &selected, WORKER).unwrap();
    assert!(!outcome.complete);
    assert_eq!(outcome.document["removed"]["id"], WORKER);
    assert_eq!(outcome.document["failed"]["stage"], "metadata clear");
    assert_eq!(outcome.document["failed"]["status"], "Unknown");
    assert_eq!(outcome.document["pausedTimers"], json!(["c1"]));
    assert_eq!(f.model()["rosterWithout"], json!([WORKER]));
}

#[test]
fn member_display_rename_refreshes_owner_name_without_moving_timer_state() {
    let f = Fixture::new();
    let user = f.actor(USER);
    let job = f.add(&user, WORKER).unwrap().job.job;
    let before = stored_jobs(&f.directory);
    let before_jobs = f.current_jobs();
    f.change_model(|model| {
        let member = model["members"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|member| member["id"] == WORKER)
            .unwrap();
        member["name"] = json!("renamed-worker");
    });
    let listed = list_jobs(&f.core, &f.config, Some("product"), 100).unwrap();
    assert_eq!(listed.jobs.len(), 1);
    let current = &listed.jobs[0];
    assert_eq!(current.owner_name.as_deref(), Some("renamed-worker"));
    assert_eq!(current.job, job);
    assert!(!current.owner_missing);
    assert_eq!(stored_jobs(&f.directory), before);
    assert_eq!(f.current_jobs(), before_jobs);
    let next = f.add(&user, WORKER).unwrap().job.job;
    assert_eq!(next.id(), "c2");
    assert_eq!(next.owner_id.as_deref(), Some(WORKER));
    assert_eq!(next.room_id, job.room_id);
}

#[test]
fn deferred_legacy_reads_keep_jobs_and_holder_without_core_adoption() {
    for version in [1, 2] {
        let f = Fixture::new();
        let mut document = json!({"version":2,"counters":{ROOM:1},"jobs":[{
            "id":"c1","roomId":ROOM,"ownerId":WORKER,"message":"legacy exact text",
            "revision":1,"state":"on","pause":null,
            "schedule":{"kind":"every","seconds":60,"anchorMs":0,"from":null,"zone":"UTC"}
        }]});
        if version == 1 {
            document["version"] = json!(1);
            document["counters"] = json!({"product":1});
            document["jobs"][0]["squad"] = json!("product");
        }
        let source = document.to_string().into_bytes();
        crate::migration::paths(&f.core, None).unwrap();
        f.seed_legacy(&source);
        fs::rename(f.directory.join("ops"), f.directory.join("squad")).unwrap();
        fs::rename(f.directory.join("ops.toml"), f.directory.join("squad.toml")).unwrap();
        for name in [".ops-paths-v1", ".ops-paths-cutover-v1"] {
            fs::remove_file(f.directory.join(name)).unwrap();
        }
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as i64;
        let lease = tmt_ops::cron::Clock::new(&f.directory.join("squad"))
            .unwrap()
            .acquire(now, 123, Some("%41".into()), "0.1.0")
            .unwrap()
            .unwrap();
        let held = fs::read(f.directory.join("squad/cron/clock.json")).unwrap();
        let core = Core::at(f.core.executable().into());
        let config = Config::load(&core).unwrap();
        let listed = list_jobs(&core, &config, Some("product"), now + 1)
            .expect("a deferred legacy list remains readable without adoption");
        assert_eq!(listed.jobs.len(), 1);
        assert_eq!(listed.jobs[0].job.message, "legacy exact text");
        let shown = show_job(
            &core,
            &config,
            &JobKey {
                room_id: ROOM.into(),
                id: "c1".into(),
            },
            now + 1,
        )
        .unwrap();
        assert_eq!(shown.job, listed.jobs[0].job);
        assert_eq!(
            fs::read(f.directory.join("squad/cron/clock.json")).unwrap(),
            held
        );
        assert!(!f.directory.join("ops").exists());
        assert!(
            f.current_jobs().jobs().is_empty(),
            "read-only legacy projection cannot import a job"
        );
        let old = Store::new(&f.directory.join("squad")).unwrap();
        assert!(old.frozen_for_core().unwrap().is_none());
        let db = rusqlite::Connection::open_with_flags(
            f.directory.join("squad/ops.db"),
            rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY,
        )
        .unwrap();
        let retained: Vec<u8> = db
            .query_row(
                "SELECT body FROM documents WHERE kind='cron' AND key=''",
                [],
                |row| row.get(0),
            )
            .unwrap();
        assert_eq!(
            retained, source,
            "deferred projection must preserve the exact source bytes"
        );
        lease.release().unwrap();
    }
}

#[test]
fn a_superseded_load_leaves_the_source_frozen_for_the_next_load() {
    let f = Fixture::new();
    f.seed_legacy(
        json!({"version":2,"counters":{ROOM:1},"jobs":[{
            "id":"c1","roomId":ROOM,"ownerId":WORKER,"message":"retained source",
            "revision":1,"state":"on","pause":null,
            "schedule":{"kind":"every","seconds":1800,"anchorMs":0,"from":null,"zone":"UTC"}
        }]})
        .to_string()
        .as_bytes(),
    );
    f.change_model(|m| m["importFailure"] = json!(true));
    assert!(list_jobs(&f.core, &f.config, None, 100).is_err());
    let store = Store::new(&f.directory.join("ops")).unwrap();
    let frozen = store.frozen_for_core().unwrap().unwrap();
    f.change_model(|m| m["importFailure"] = json!(false));

    let cancellation = crate::runner::Cancellation::default();
    cancellation.cancel();
    let cancelled = f
        .core
        .cancellable(cancellation)
        .api("tick.status", json!({}))
        .unwrap_err();
    assert!(cancelled.was_cancelled());
    let surfaced = adoption::recovery(&frozen, cancelled);
    assert!(surfaced.was_cancelled(), "{surfaced}");
    assert_ne!(surfaced.code, "SQUAD_CRON_CUTOVER_UNCONFIRMED");
    assert_eq!(store.frozen_for_core().unwrap().unwrap(), frozen);
    assert!(store.core_redirect().unwrap().is_none());

    let listed = list_jobs(&f.core, &f.config, None, 100).unwrap();
    assert_eq!(listed.jobs.len(), 1);
    assert_eq!(listed.jobs[0].job.message, "retained source");
}

#[test]
fn a_frozen_import_recovers_after_publication_or_readback_failure_without_new_jobs() {
    for fault in ["importFailure", "importReadbackFailure"] {
        let f = Fixture::new();
        let source = json!({"version":2,"counters":{ROOM:1},"jobs":[{
            "id":"c1","roomId":ROOM,"ownerId":WORKER,"message":"retained source",
            "revision":1,"state":"on","pause":null,
            "schedule":{"kind":"every","seconds":1800,"anchorMs":0,"from":null,"zone":"UTC"}
        }]});
        f.seed_legacy(source.to_string().as_bytes());
        f.change_model(|m| m[fault] = json!(true));
        assert!(matches!(list_jobs(&f.core, &f.config, None, 100),
            Err(error) if error.code == "SQUAD_CRON_CUTOVER_UNCONFIRMED"));
        let store = Store::new(&f.directory.join("ops")).unwrap();
        let frozen = store.frozen_for_core().unwrap().unwrap();
        assert!(store.core_redirect().unwrap().is_none());
        let accepted = f.model()["jobs"].as_object().map_or(0, |jobs| jobs.len());
        assert_eq!(accepted, usize::from(fault == "importReadbackFailure"));
        // An uncertain read is not absence and cannot trigger another apply.
        if fault == "importReadbackFailure" {
            assert!(list_jobs(&f.core, &f.config, None, 100).is_err());
        }
        f.change_model(|m| m[fault] = json!(false));
        let listed = list_jobs(&f.core, &f.config, None, 100).unwrap();
        assert_eq!(listed.jobs.len(), 1);
        assert_eq!(listed.jobs[0].job.message, "retained source");
        assert_eq!(store.frozen_for_core().unwrap().unwrap(), frozen);
        assert!(store.core_redirect().unwrap().is_some());
        let model = f.model();
        assert_eq!(model["jobImports"].as_object().unwrap().len(), 1);
        assert_eq!(model["jobs"].as_object().unwrap().len(), 1);
        let applies = model["importCommands"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|args| args.as_array().unwrap().iter().any(|arg| arg == "--yes"))
            .collect::<Vec<_>>();
        assert_eq!(applies.len(), if fault == "importFailure" { 2 } else { 1 });
        for args in applies {
            let args = args.as_array().unwrap();
            let source_id = args.iter().position(|arg| arg == "--source-id").unwrap();
            let digest = args.iter().position(|arg| arg == "--digest").unwrap();
            assert_eq!(args[source_id + 1], frozen.source_id);
            assert_eq!(args[digest + 1], frozen.source_digest);
        }
    }
}

fn delete_product(f: &Fixture) -> crate::membership::Outcome {
    crate::membership::workspace::apply(
        &f.core,
        &mut f.config.clone(),
        crate::membership::workspace::Operation::DeleteSquad {
            room: crate::membership::workspace::RoomTarget {
                id: ROOM.into(),
                name: "product".into(),
                revision: 1,
            },
            members: vec![LEAD.into(), WORKER.into(), USER.into()],
            lead: true,
        },
    )
    .unwrap()
}

fn commands(f: &Fixture) -> Vec<String> {
    f.model()["calls"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|call| call["command"].as_array())
        .filter(|command| command[0] == "room")
        .map(|command| {
            let words: Vec<_> = command.iter().filter_map(|word| word.as_str()).collect();
            let target = words
                .iter()
                .position(|word| *word == "--identity")
                .map_or(words[2], |at| words[at + 1]);
            format!("{} {target}", words[1])
        })
        .collect()
}

#[test]
fn deleting_a_squad_moves_every_agent_before_the_room_retires() {
    let f = Fixture::new();
    f.add(&f.actor(USER), WORKER).unwrap();
    let outcome = delete_product(&f);
    assert!(outcome.complete);
    assert_eq!(outcome.document["closed"], true);
    assert_eq!(
        commands(&f),
        [
            format!("leave {LEAD}"),
            format!("leave {WORKER}"),
            format!("leave {USER}"),
            format!("rm {ROOM}")
        ]
    );
    assert_eq!(
        f.model()["members"][1]["metadata"],
        json!({}),
        "lead marker cleared"
    );
    assert_eq!(f.current_jobs().jobs()[0].state(), "paused");
}

#[test]
fn a_failed_move_stops_the_deletion_and_keeps_the_room() {
    let f = Fixture::new();
    f.change_model(|model| model["leaveFailureFor"] = json!(WORKER));
    let outcome = delete_product(&f);
    assert!(!outcome.complete);
    assert_eq!(outcome.document["moved"][0]["id"], LEAD);
    assert_eq!(outcome.document["failed"]["id"], WORKER);
    assert_eq!(
        commands(&f),
        [format!("leave {LEAD}"), format!("leave {WORKER}")]
    );
    assert!(f.model()["roomRetired"].is_null());
}
