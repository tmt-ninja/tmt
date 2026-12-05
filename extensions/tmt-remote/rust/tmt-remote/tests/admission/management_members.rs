//! Public signed member flows, original outcomes and disclosure through the actual Session owner.
use super::*;

fn other(owner: &OwnerDoor) -> tmt_remote::store::Grant {
    let mut grant = owner.grant.clone();
    grant.client_id = uuid_v4().unwrap();
    grant.public_key = ed25519_dalek::SigningKey::from_bytes(&[17; 32])
        .verifying_key()
        .to_bytes();
    grant.name = "Other machine".into();
    owner.store.lock().unwrap().insert_grant(&grant).unwrap();
    grant
}
fn target(owner: &OwnerDoor, client: &str) -> Value {
    let member = owner
        .store
        .lock()
        .unwrap()
        .member_for_client(client)
        .unwrap()
        .unwrap();
    json!({"operationId":uuid_v4().unwrap(),"remoteId":member.remote_id,"memberId":member.member_id,"memberRevision":member.revision})
}
#[test]
fn member_reads_are_self_only_and_person_rename_has_read_only_original_recovery() {
    let owner = OwnerDoor::browser();
    let core = core_fixture::Core::new();
    let app = app(&owner, &core);
    let other = other(&owner);
    let session = owner.open();
    let roster = request(
        &owner,
        app.clone(),
        &session,
        1,
        "remote.members.list",
        json!({"cursor":null,"limit":50}),
    );
    assert_eq!(roster["administrator"], false);
    assert_eq!(roster["members"].as_array().unwrap().len(), 1);
    let member = roster["members"][0]["memberId"].as_str().unwrap();
    let machines = request(
        &owner,
        app.clone(),
        &session,
        2,
        "remote.members.machines",
        json!({"memberId":member,"cursor":null,"limit":50}),
    );
    assert_eq!(machines["machines"].as_array().unwrap().len(), 1);
    assert_eq!(machines["machines"][0]["liveSessionCount"], 1);
    assert!(machines["machines"][0]["lastActivityAtMs"].is_number());
    let old = request(
        &owner,
        app.clone(),
        &session,
        3,
        "remote.devices.list",
        json!({"cursor":null,"limit":50}),
    );
    assert_eq!(old["devices"].as_array().unwrap().len(), 1);
    let mut change = target(&owner, &owner.grant.client_id);
    change["name"] = json!("Person one");
    let saved = request(
        &owner,
        app.clone(),
        &session,
        4,
        "remote.members.rename",
        change.clone(),
    );
    assert_eq!(saved["state"], "committed");
    assert_eq!(saved["result"]["member"]["displayName"], "Person one");
    assert_eq!(saved["sessionEnded"], false);
    assert_eq!(
        owner
            .store
            .lock()
            .unwrap()
            .grant(&owner.grant.client_id)
            .unwrap()
            .unwrap()
            .name,
        owner.grant.name
    );
    let mut next = target(&owner, &owner.grant.client_id);
    next["name"] = json!("Person two");
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            5,
            "remote.members.rename",
            next
        )["state"],
        "committed"
    );
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            6,
            "remote.members.rename",
            change.clone()
        ),
        saved
    );
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            7,
            "remote.management.operation",
            json!({"operationId":change["operationId"]})
        ),
        saved
    );
    assert_eq!(
        owner
            .store
            .lock()
            .unwrap()
            .member_for_client(&owner.grant.client_id)
            .unwrap()
            .unwrap()
            .display_name,
        "Person two"
    );
    let mut denied = target(&owner, &other.client_id);
    denied["name"] = json!("Not mine");
    let id = denied["operationId"].clone();
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            8,
            "remote.members.rename",
            denied
        )["error"]["code"],
        "REMOTE_MEMBER_OWNER_REQUIRED"
    );
    assert_eq!(
        request(
            &owner,
            app,
            &session,
            9,
            "remote.management.operation",
            json!({"operationId":id})
        )["error"]["code"],
        "REMOTE_MANAGEMENT_UNAVAILABLE"
    );
    assert_eq!(core.sends(), 0);
}
#[test]
fn administrator_names_remote_and_any_member_without_giving_members_administration() {
    let owner = OwnerDoor::browser();
    let core = core_fixture::Core::new();
    let app = app(&owner, &core);
    let other = other(&owner);
    let session = owner.open();
    let rename =
        json!({"operationId":uuid_v4().unwrap(),"remoteId":owner.machine,"name":"Shared Remote"});
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            1,
            "remote.name.set",
            rename.clone()
        )["error"]["code"],
        "REMOTE_MEMBER_OWNER_REQUIRED"
    );
    assert!(!owner._root.0.join("remote/settings.json").exists());
    owner
        .store
        .lock()
        .unwrap()
        .designate(
            &owner.grant.client_id,
            &owner.grant.origin,
            now_ms().unwrap(),
        )
        .unwrap();
    let saved = request(
        &owner,
        app.clone(),
        &session,
        2,
        "remote.name.set",
        rename.clone(),
    );
    assert_eq!(saved["state"], "committed");
    assert_eq!(saved["result"]["remote"]["displayName"], "Shared Remote");
    let roster = request(
        &owner,
        app.clone(),
        &session,
        3,
        "remote.members.list",
        json!({"cursor":null,"limit":50}),
    );
    assert_eq!(roster["administrator"], true);
    assert_eq!(roster["displayName"], "Shared Remote");
    assert_eq!(roster["members"].as_array().unwrap().len(), 2);
    let mut person = target(&owner, &other.client_id);
    person["name"] = json!("Other person");
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            4,
            "remote.members.rename",
            person
        )["state"],
        "committed"
    );
    assert_eq!(
        owner
            .store
            .lock()
            .unwrap()
            .grant(&other.client_id)
            .unwrap()
            .unwrap()
            .name,
        "Other machine"
    );
    owner.store.lock().unwrap().undesignate().unwrap();
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            5,
            "remote.management.operation",
            json!({"operationId":rename["operationId"]})
        ),
        saved
    );
    let private = request(
        &owner,
        app.clone(),
        &session,
        6,
        "remote.members.list",
        json!({"cursor":null,"limit":50}),
    );
    assert_eq!(private["administrator"], false);
    assert_eq!(private["members"].as_array().unwrap().len(), 1);
    let id = target(&owner, &other.client_id)["memberId"].clone();
    assert_eq!(
        request(
            &owner,
            app,
            &session,
            7,
            "remote.members.machines",
            json!({"memberId":id,"cursor":null,"limit":50})
        )["error"]["code"],
        "REMOTE_MEMBER_OWNER_REQUIRED"
    );
    assert_eq!(core.sends(), 0);
}

#[test]
fn signed_member_sending_and_revoke_keep_policy_and_original_outcomes_in_one_journal() {
    let owner = OwnerDoor::browser();
    let core = core_fixture::Core::new();
    let app = app(&owner, &core);
    let other = other(&owner);
    let session = owner.open();
    let mut sending = target(&owner, &other.client_id);
    sending["enabled"] = json!(true);
    let denied_id = sending["operationId"].as_str().unwrap().to_owned();
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            1,
            "remote.members.sending",
            sending.clone()
        )["error"]["code"],
        "REMOTE_MEMBER_OWNER_REQUIRED"
    );
    assert_eq!(
        request(
            &owner,
            app.clone(),
            &session,
            2,
            "remote.management.operation",
            json!({"operationId":denied_id})
        )["error"]["code"],
        "REMOTE_MANAGEMENT_UNAVAILABLE"
    );
    owner
        .store
        .lock()
        .unwrap()
        .designate(
            &owner.grant.client_id,
            &owner.grant.origin,
            now_ms().unwrap(),
        )
        .unwrap();
    sending["operationId"] = json!(uuid_v4().unwrap());
    let saved = request(
        &owner,
        app.clone(),
        &session,
        3,
        "remote.members.sending",
        sending.clone(),
    );
    assert_eq!(saved["state"], "committed");
    assert_eq!(saved["result"]["member"]["sendingEnabled"], true);
    assert_eq!(saved["sessionEnded"], false);
    assert!(
        owner
            .store
            .lock()
            .unwrap()
            .grant(&other.client_id)
            .unwrap()
            .unwrap()
            .permits_scope("talk")
    );
    let revoke = target(&owner, &other.client_id);
    let removed = request(
        &owner,
        app.clone(),
        &session,
        4,
        "remote.members.revoke",
        revoke.clone(),
    );
    assert_eq!(removed["state"], "committed");
    assert_eq!(removed["result"]["member"]["sendingEnabled"], false);
    assert!(removed["result"]["member"]["revokedAtMs"].is_number());
    assert!(
        owner
            .store
            .lock()
            .unwrap()
            .grant(&other.client_id)
            .unwrap()
            .unwrap()
            .disabled
    );
    let original = request(
        &owner,
        app.clone(),
        &session,
        5,
        "remote.management.operation",
        json!({"operationId":sending["operationId"]}),
    );
    assert_eq!(
        original, saved,
        "the sending receipt remains historical after the target is revoked"
    );
    assert_eq!(
        request(&owner, app, &session, 6, "remote.members.revoke", revoke),
        removed
    );
    assert_eq!(core.sends(), 0);
}

#[test]
fn member_summary_is_signed_browser_only_null_without_designation_and_never_a_mutation() {
    let owner = OwnerDoor::browser();
    assert!(owner._root.0.is_absolute());
    assert!(owner._root.0.to_string_lossy().starts_with("/tmp/t1055-"));
    let database = owner._serving.layout().directory.join("remote.db");
    let private_root = owner._root.0.canonicalize().unwrap();
    assert!(private_root.starts_with(std::fs::canonicalize("/tmp").unwrap()));
    assert!(database.canonicalize().unwrap().starts_with(&private_root));
    let observer =
        rusqlite::Connection::open_with_flags(database, rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY)
            .unwrap();
    let core = core_fixture::Core::new();
    let app = app(&owner, &core);
    let _other = other(&owner);
    let session = owner.open();
    let unknown = request(
        &owner,
        app.clone(),
        &session,
        1,
        "remote.members.summary",
        json!({}),
    );
    assert_eq!(
        unknown,
        json!({"remoteId":owner.machine,"memberCount":null,"lastActiveAtMs":null})
    );
    owner
        .store
        .lock()
        .unwrap()
        .designate(
            &owner.grant.client_id,
            &owner.grant.origin,
            now_ms().unwrap(),
        )
        .unwrap();
    let view = request(
        &owner,
        app.clone(),
        &session,
        2,
        "remote.members.summary",
        json!({}),
    );
    assert_eq!(view.as_object().unwrap().len(), 3);
    assert_eq!(view["remoteId"], owner.machine);
    assert_eq!(view["memberCount"], 2);
    assert!(view["lastActiveAtMs"].as_u64().unwrap() > 0);
    let replay = request(
        &owner,
        app.clone(),
        &session,
        2,
        "remote.members.summary",
        json!({}),
    );
    assert_eq!(replay["error"]["code"], "REMOTE_REPLAY");
    let invalid = request(
        &owner,
        app.clone(),
        &session,
        3,
        "remote.members.summary",
        json!({"remoteId":uuid_v4().unwrap()}),
    );
    assert_eq!(invalid["error"]["code"], "REMOTE_INPUT_INVALID");
    owner.store.lock().unwrap().undesignate().unwrap();
    let private = request(
        &owner,
        app,
        &session,
        4,
        "remote.members.summary",
        json!({}),
    );
    assert_eq!(private, unknown);
    let devices = Devices::new(owner.store.clone(), Some(owner.sessions.clone()));
    assert!(
        tmt_remote::members::reads::local(&devices, "remote.members.summary", &json!({})).is_err()
    );
    for table in ["operations", "management_receipts"] {
        assert_eq!(
            observer
                .query_row(&format!("SELECT COUNT(*) FROM {table}"), [], |row| row
                    .get::<_, i64>(0))
                .unwrap(),
            0
        );
    }
    assert!(core.calls().is_empty());
    let cli = OwnerDoor::new();
    let session = cli.open();
    let denied = request(
        &cli,
        super::app(&cli, &core),
        &session,
        1,
        "remote.members.summary",
        json!({}),
    );
    assert_eq!(denied["error"]["code"], "REMOTE_INPUT_INVALID");
}
