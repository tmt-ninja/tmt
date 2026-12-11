//! Native command scenarios, using the CLI suite's isolated root and immutable Core fixtures.
use super::*;
const AGENT: &str = "50000000-0000-1000-8000-000000000001";
const OTHER: &str = "50000000-0000-1000-8000-000000000002";
const QUESTION: &str = "00000000-0000-0000-0000-000000000001";
fn refused(pilot: &Pilot, args: &[&str], code: &str) -> Value {
    let output = pilot.command().args(args).output().unwrap();
    assert!(!output.status.success(), "{output:?}");
    let value: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(value["error"]["code"], code, "{value}");
    value
}
fn new_page(pilot: &Pilot) -> String {
    pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Metadata",
        "--layout",
        "column",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .into()
}
fn add(pilot: &Pilot, page: &str) -> Value {
    pilot.call(&[
        "question",
        "add",
        page,
        "--id",
        QUESTION,
        "--agent",
        AGENT,
        "--title",
        "First question",
        "--json",
    ])
}
#[test]
fn metadata_registry_lifecycle_is_conditional_and_preserves_source_and_original_author() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let page = new_page(&pilot);
        if serving {
            pilot.start();
        }
        let before = pilot.call(&["page", "read", &page, "--json"]);
        let registered = add(&pilot, &page);
        assert_eq!(registered["changed"], true);
        assert_eq!(
            registered["identityVerified"], false,
            "stored reference reused while lookup is unavailable"
        );
        let repeated = add(&pilot, &page);
        assert_eq!(repeated["changed"], false);
        let source = format!(
            "<p>Intro</p>\n<tmt-question data-id=\"{QUESTION}\" data-kind=\"short\"><p data-question>First question</p></tmt-question>"
        );
        let file = pilot.root.join("question.html");
        fs::write(&file, &source).unwrap();
        pilot.patch_call(&page, &["--file", file.to_str().unwrap(), "--json"]);
        let read = pilot.call(&["page", "read", &page, "--json"]);
        assert_eq!(read["source"], source);
        assert_eq!(read["questions"][0]["state"], "open");
        assert_eq!(read["questionStates"][0]["state"], "open");
        refused(
            &pilot,
            &[
                "question", "handle", &page, QUESTION, "--task", "T-99", "--json",
            ],
            "COLAB_INPUT_INVALID",
        );
        pilot.call(&["question", "handle", &page, QUESTION, "--json"]);
        assert_eq!(
            pilot.call(&["question", "ls", &page, "--json"])["questions"][0]["state"],
            "handled"
        );
        pilot.call(&["question", "reopen", &page, QUESTION, "--json"]);
        assert_eq!(
            pilot.call(&["question", "ls", &page, "--json"])["questions"][0]["state"],
            "open"
        );
        fs::write(
            pilot.root.join("selected-identity"),
            json!({"identity":{"id":OTHER,"name":"New creator"}}).to_string(),
        )
        .unwrap();
        pilot.call(&["page", "creator", &page, "New creator", "--json"]);
        let changed = pilot.call(&["page", "read", &page, "--json"]);
        assert_eq!(
            changed["creator"]["agent"],
            json!({"id":OTHER,"name":"New creator"})
        );
        assert!(changed["creator"]["attribution"]["writerId"].is_string());
        assert_eq!(changed["originalAuthor"], before["originalAuthor"]);
        assert_eq!(changed["source"], source);
        // Creator changes seed new drafts; this question keeps its registered agent even
        // without an explicit data-agent in its source, through both local and served Save.
        pilot.patch_call(&page, &["--file", file.to_str().unwrap(), "--json"]);
        let rewritten = pilot.call(&["page", "read", &page, "--json"]);
        assert_eq!(rewritten["revision"], changed["revision"]);
        assert_eq!(rewritten["questions"], changed["questions"]);
        assert_eq!(rewritten["creator"], changed["creator"]);
        let destination = pilot.root.join("metadata-export");
        fs::create_dir(&destination).unwrap();
        let exported = pilot.call(&[
            "export",
            &page,
            "--dir",
            destination.to_str().unwrap(),
            "--json",
        ]);
        let manifest: Value = serde_json::from_slice(
            &fs::read(PathBuf::from(exported["directory"].as_str().unwrap()).join("manifest.json"))
                .unwrap(),
        )
        .unwrap();
        assert_eq!(manifest["creator"], changed["creator"]);
        assert_eq!(manifest["questions"], changed["questions"]);
        assert_eq!(manifest["originalAuthor"], before["originalAuthor"]);
        assert!(manifest.get("questionStates").is_none());
        // A malformed selected-ID reply must not bind a different identity to an explicit UUID.
        add(&pilot, &page);
        assert_eq!(
            pilot.call(&["question", "ls", &page, "--json"])["questions"][0]["agent"]["id"],
            AGENT
        );

        refused(
            &pilot,
            &[
                "page",
                "creator",
                &page,
                "New creator",
                "--expected-revision",
                before["revision"].as_str().unwrap(),
                "--json",
            ],
            "COLAB_STALE_BASE",
        );
        let registry = pilot.call(&["question", "ls", &page, "--json"])["questions"].clone();
        pilot.call(&["page", "convert", &page, "--yes", "--json"]);
        assert_eq!(
            pilot.call(&["page", "read", &page, "--legacy", "--json"])["source"],
            source
        );
        assert_eq!(
            pilot.call(&["question", "ls", &page, "--json"])["questions"],
            registry
        );
        let reverted = pilot
            .command()
            .args(["page", "convert", &page, "--revert", "--json"])
            .output()
            .unwrap();
        assert!(reverted.status.success(), "{reverted:?}");
        let restored = pilot.call(&["page", "read", &page, "--json"]);
        assert_eq!(restored["source"], source);
        assert_eq!(restored["questions"], changed["questions"]);
        assert_eq!(restored["creator"], changed["creator"]);
    }
}
#[test]
fn authored_file_mismatches_refuse_before_create_and_before_write_without_partial_state() {
    let pilot = Pilot::new(None);
    let file = pilot.root.join("authored.html");
    let source = format!(
        "<p>Intro</p>\n<tmt-question data-id=\"{QUESTION}\" data-kind=\"short\" data-agent=\"Fixture agent\"><p data-question>First question</p></tmt-question>"
    );
    fs::write(&file, &source).unwrap();
    let refusal = refused(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Authored",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--json",
        ],
        "COLAB_QUESTION_UNREGISTERED",
    );
    let message = refusal["error"]["message"].as_str().unwrap();
    assert!(
        message.contains("page create")
            && message.contains("question add PAGE")
            && message.contains("--title 'First question'")
            && message.contains("page patch PAGE")
    );
    assert!(!pilot.root.join("selected/colab").exists());
    refused(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Strict authored",
            "--layout",
            "column",
            "--file",
            file.to_str().unwrap(),
            "--strict",
            "--json",
        ],
        "COLAB_QUESTION_UNREGISTERED",
    );
    assert!(!pilot.root.join("selected/colab").exists());
    let page = new_page(&pilot);
    let before = pilot.call(&["page", "read", &page, "--json"]);
    for (body, code) in [
        (source.clone(), "COLAB_QUESTION_UNREGISTERED"),
        (
            source.replace("Fixture agent", "Someone else"),
            "COLAB_QUESTION_AGENT_MISMATCH",
        ),
    ] {
        if code.ends_with("MISMATCH") {
            add(&pilot, &page);
        }
        fs::write(&file, body).unwrap();
        let refusal = refused(
            &pilot,
            &borrowed(&pilot.patch_args(&page, &["--file", file.to_str().unwrap(), "--json"])),
            code,
        );
        assert_eq!(refusal["findings"][0]["line"], 2);
        assert_eq!(refusal["findings"][0]["severity"], "blocking");
        assert!(
            refusal["findings"][0]["fix"]
                .as_str()
                .unwrap()
                .contains("question add")
        );
        let checked = refused(
            &pilot,
            &[
                "page",
                "check",
                file.to_str().unwrap(),
                "--page",
                &page,
                "--json",
            ],
            code,
        );
        assert_eq!(checked["findings"][0]["line"], 2);
        assert_eq!(checked["findings"][0]["severity"], "blocking");
        assert_eq!(
            pilot.call(&["page", "read", &page, "--json"])["source"],
            before["source"]
        );
    }
    // A markup-only check needs neither a root nor Core identity discovery.
    let offline = pilot
        .command()
        .env_remove("TMT_EXECUTABLE")
        .args(["page", "check", file.to_str().unwrap(), "--json"])
        .output()
        .unwrap();
    assert!(offline.status.success(), "{offline:?}");
}
#[test]
fn anonymous_creation_including_question_templates_keeps_unassigned_questions_on_page() {
    for template in [
        None,
        Some("report"),
        Some("board"),
        Some("gallery"),
        Some("review"),
        Some("compare"),
    ] {
        let pilot = Pilot::new(None);
        fs::remove_file(pilot.root.join("publisher")).unwrap();
        let mut args = vec![
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Anonymous",
            "--json",
        ];
        if let Some(template) = template {
            args.extend(["--template", template]);
        } else {
            args.extend(["--layout", "column"]);
        }
        let created = pilot.call(&args);
        assert!(created.get("identityVerified").is_none());
        let page = created["pageId"].as_str().unwrap();
        let before = pilot.call(&["page", "read", page, "--json"]);
        assert!(before.get("creator").is_none());
        assert!(before.get("creationRecipient").is_none());
        assert!(before.get("originalAuthor").is_none());
        if let Some(questions) = before["questions"].as_array() {
            assert!(!questions.is_empty());
            assert!(
                questions
                    .iter()
                    .all(|question| question.get("agent").is_none() && question["state"] == "open")
            );
            assert!(
                !before["source"]
                    .as_str()
                    .unwrap()
                    .contains("data-agent=\"Your agent name\"")
            );
        }
        pilot.call(&[
            "question",
            "add",
            page,
            "--id",
            QUESTION,
            "--title",
            "Unassigned",
            "--json",
        ]);
        let registered = pilot.call(&["page", "read", page, "--json"]);
        let file = pilot.root.join("unassigned-question.html");
        let source = format!(
            "<tmt-question data-id=\"{QUESTION}\" data-kind=\"short\"><p data-question>Choose</p></tmt-question>"
        );
        fs::write(&file, &source).unwrap();
        pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
        let after = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(after["source"], source);
        assert_eq!(after["questions"], registered["questions"]);
        assert!(after.get("creator").is_none());
        assert!(
            after["questionStates"]
                .as_array()
                .unwrap()
                .iter()
                .all(|question| question["state"] == "open" && question.get("agent").is_none())
        );
        fs::write(
            &file,
            source.replace(
                "data-kind=\"short\"",
                "data-kind=\"short\" data-agent=\"unregistered agent\"",
            ),
        )
        .unwrap();
        refused(
            &pilot,
            &borrowed(&pilot.patch_args(page, &["--file", file.to_str().unwrap(), "--json"])),
            "COLAB_QUESTION_AGENT_MISMATCH",
        );
        assert_eq!(
            pilot.call(&["page", "read", page, "--json"])["revision"],
            after["revision"]
        );
        pilot.call(&["page", "creator", page, AGENT, "--json"]);
        let with_creator = pilot.call(&["page", "read", page, "--json"]);
        assert_eq!(with_creator["creator"]["agent"]["id"], AGENT);
        assert_eq!(with_creator["questions"], registered["questions"]);
        assert!(
            pilot.call(&["threads", page, "--json"])["threads"]
                .as_array()
                .unwrap()
                .is_empty()
        );
    }
}

#[test]
fn an_explicit_unavailable_creator_name_offers_repairs_before_local_initialization() {
    let pilot = Pilot::new(None);
    fs::remove_file(pilot.root.join("publisher")).unwrap();
    let refusal = refused(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "No identity",
            "--layout",
            "column",
            "--creator",
            "new name",
            "--json",
        ],
        "COLAB_IDENTITY_UNVERIFIED",
    );
    let message = refusal["error"]["message"].as_str().unwrap();
    assert!(message.contains("--creator UUID") && message.contains("--creator 'new name'"));
    assert!(!pilot.root.join("selected/colab").exists());
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Explicit ID",
        "--layout",
        "column",
        "--creator",
        AGENT,
        "--json",
    ]);
    assert_eq!(created["identityVerified"], false);
    let read = pilot.call(&[
        "page",
        "read",
        created["pageId"].as_str().unwrap(),
        "--json",
    ]);
    assert_eq!(read["creator"]["agent"]["id"], AGENT);
    assert!(read.get("originalAuthor").is_none());
}
#[test]
fn compiled_templates_create_their_questions_and_creator_in_one_commit() {
    for template in ["review", "compare"] {
        let pilot = Pilot::new(None);
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "First party",
            "--template",
            template,
            "--json",
        ]);
        let read = pilot.call(&[
            "page",
            "read",
            created["pageId"].as_str().unwrap(),
            "--json",
        ]);
        let source = read["source"].as_str().unwrap();
        let report = tmt_colab::page_check::check(source).unwrap();
        assert!(!report.questions.is_empty());
        let registry = read["questions"].as_array().unwrap();
        assert_eq!(registry.len(), report.questions.len());
        for question in report.questions {
            assert_eq!(question.agent, "Fixture agent");
            assert!(registry.iter().any(|entry| entry["id"] == question.id
                && entry["title"] == question.title
                && entry["agent"]["id"] == AGENT
                && entry["state"] == "open"));
        }
        assert_eq!(created["membershipHead"]["revision"], "2");
    }
}

#[test]
fn verified_own_answers_change_registry_state_without_content_or_ask_publication() {
    use tmt_colab::{
        decoder::OwnRecord,
        keyring::{Keyring, Layout},
        store::Store,
    };
    let mut pilot = Pilot::new(None);
    let id = new_page(&pilot);
    add(&pilot, &id);
    let initial = pilot.call(&["page", "read", &id, "--json"]);
    let thread = "10000000-0000-4000-8000-000000000002";
    let message = "10000000-0000-4000-8000-000000000003";
    // A genuine paired-device own publication exercises signatures, fold provenance and the
    // production read projection. No Ask/intents/replies record is supplied.
    let mut browser = None;
    let mut answer = |pilot: &Pilot, revision: &str, body: &str, deleted: bool| {
        let layout = Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let writer = support::BrowserDiscussion::ID;
        let mut store = Store::write_existing(&layout).unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        let scope = json!({"version":1,"spaceId":key.space_id,"pageId":id,"epoch":initial["epoch"],"senderDevice":writer,"revision":revision,"deleted":deleted,"deviceName":"Fixture person","at":now.to_string()});
        let mut comment = scope.clone();
        comment["kind"] = json!("comment");
        comment["messageId"] = json!(message);
        comment["thread"] = json!({"writer":writer,"id":thread});
        comment["questionId"] = json!(QUESTION);
        comment["body"] = json!(body);
        comment["sequence"] = json!("1");
        let mut records = vec![];
        if revision == "1" {
            let mut thread_record = scope;
            thread_record["kind"] = json!("thread");
            thread_record["threadId"] = json!(thread);
            thread_record["anchor"] = Value::Null;
            thread_record["resolved"] = json!(false);
            records.push(OwnRecord {
                root: "threads".into(),
                key: format!("{thread}:1"),
                value: thread_record,
            });
        }
        records.push(OwnRecord {
            root: "messages".into(),
            key: format!("{message}:{revision}"),
            value: comment,
        });
        browser
            .get_or_insert_with(|| support::BrowserDiscussion::new(&layout, &store, &key, now))
            .append(&mut store, &key, &id, &records);
        store.close().unwrap();
    };
    answer(&pilot, "1", "The first answer", false);
    let first = pilot.call(&["page", "read", &id, "--json"]);
    assert_eq!(first["source"], initial["source"]);
    assert_eq!(first["questions"], initial["questions"]);
    assert_eq!(first["questionStates"][0]["state"], "answered");
    assert_eq!(first["questionStates"][0]["answer"], "The first answer");
    assert_eq!(first["questionStates"][0]["answerRef"]["id"], message);
    let db = pilot.root.join("selected/colab/space.db");
    let detail = || format!("/api/pages/{id}/summary-details/answer-bindings");
    // Observe a newly published answer on a current store before repeating the upgrade case.
    let new_answer_start = Instant::now();
    pilot.start();
    let deadline = new_answer_start + Duration::from_secs(15);
    loop {
        let reply = owner_list_request(&pilot, "GET", &detail(), &owner_list_context(&pilot));
        let value: Value = serde_json::from_str(reply.split_once("\r\n\r\n").unwrap().1).unwrap();
        if value["state"] == "ready" {
            assert_eq!(value["answerBindings"][0][1], message);
            let original = owner_list_request(
                &pilot,
                "GET",
                &format!("/api/pages/{id}/summary-details"),
                &owner_list_context(&pilot),
            );
            let plain: Value =
                serde_json::from_str(original.split_once("\r\n\r\n").unwrap().1).unwrap();
            assert_eq!(plain["state"], "ready");
            assert!(plain.get("answerBindings").is_none());
            let binding: Option<String> = rusqlite::Connection::open(&db)
                .unwrap()
                .query_row(
                    "SELECT form FROM answer_forms WHERE page=?1 AND message=?2",
                    [&id[..], message],
                    |row| row.get(0),
                )
                .unwrap();
            assert!(
                binding.is_none(),
                "the question is absent on the first fold"
            );
            eprintln!(
                "publication already committed; serve startup to first bound summary: {:?}",
                new_answer_start.elapsed()
            );
            break;
        }
        assert!(Instant::now() < deadline, "{value}");
        thread::sleep(Duration::from_millis(20));
    }
    pilot.stop();
    rusqlite::Connection::open(&db)
        .unwrap()
        // A real schema-27 store has neither table: later steps must replay too (#6739).
        .execute_batch(
            "DROP TABLE recovery_operations; ALTER TABLE pages DROP COLUMN history_reclaimed_at_ms; DROP TABLE page_deletions; DROP TABLE answer_forms; PRAGMA user_version=27;",
        )
        .unwrap();
    pilot.start();
    let deadline = Instant::now() + Duration::from_secs(15);
    loop {
        let reply = owner_list_request(&pilot, "GET", &detail(), &owner_list_context(&pilot));
        let value: Value = serde_json::from_str(reply.split_once("\r\n\r\n").unwrap().1).unwrap();
        if value["state"] == "ready" {
            assert_eq!(value["summary"]["needsYou"], 0);
            assert_eq!(value["answerBindings"][0][1], message);
            assert!(value["answerBindings"][0][2].is_null());
            break;
        }
        assert!(Instant::now() < deadline, "{value}");
        thread::sleep(Duration::from_millis(20));
    }
    pilot.stop();
    pilot.start();
    assert_eq!(
        pilot.call(&["question", "ls", &id, "--json"])["questions"][0]["state"],
        "answered"
    );
    let file = pilot.root.join("introduced.html");
    fs::write(&file,format!(r#"<tmt-question data-id="{QUESTION}" data-kind="short"><p data-question>First question</p></tmt-question>"#)).unwrap();
    let edit = pilot.patch_call(&id, &["--file", file.to_str().unwrap(), "--json"]);
    assert_eq!(edit["reopenedQuestions"], json!([QUESTION]));
    let questions = pilot.call(&["question", "ls", &id, "--json"]);
    assert_eq!(questions["questions"][0]["state"], "open");
    assert!(questions["questions"][0]["earlierAnswer"]["prompt"].is_null());
    fs::write(&file, initial["source"].as_str().unwrap()).unwrap();
    pilot.patch_call(&id, &["--file", file.to_str().unwrap(), "--json"]);
    pilot.stop();
    answer(&pilot, "2", "The changed answer", false);
    let changed = pilot.call(&["question", "ls", &id, "--json"]);
    assert_eq!(changed["questions"][0]["answer"], "The changed answer");
    assert_eq!(changed["questions"][0]["answerRef"]["revision"], "2");
    pilot.call(&["question", "handle", &id, QUESTION, "--json"]);
    answer(&pilot, "3", "", true);
    assert_eq!(
        pilot.call(&["question", "ls", &id, "--json"])["questions"][0]["state"],
        "handled"
    );
    pilot.call(&["question", "reopen", &id, QUESTION, "--json"]);
    let reopened = pilot.call(&["question", "ls", &id, "--json"]);
    assert_eq!(reopened["questions"][0]["state"], "open");
    assert!(reopened["questions"][0].get("answerRef").is_none());
    assert_eq!(
        pilot.call(&["page", "read", &id, "--json"])["source"],
        initial["source"]
    );
}

#[test]
fn registry_repairs_preserve_leading_hyphen_names_and_titles_as_cli_values() {
    let pilot = Pilot::new(None);
    let page = new_page(&pilot);
    let file = pilot.root.join("hyphen.html");
    let source = format!(
        "<tmt-question data-id=\"{QUESTION}\" data-kind=\"short\" data-agent=\"-Agent\"><p data-question>-Title</p></tmt-question>"
    );
    fs::write(&file, &source).unwrap();
    let error = refused(
        &pilot,
        &borrowed(&pilot.patch_args(&page, &["--file", file.to_str().unwrap(), "--json"])),
        "COLAB_QUESTION_UNREGISTERED",
    );
    let fix = error["findings"][0]["fix"].as_str().unwrap();
    assert!(
        fix.contains("--agent=-Agent") && fix.contains("--title=-Title"),
        "{fix}"
    );
    fs::write(
        pilot.root.join("selected-identity"),
        json!({"identity":{"id":OTHER,"name":"-Agent"}}).to_string(),
    )
    .unwrap();
    // Use the repaired option syntax as structured argv, never execute a repair string.
    pilot.call(&[
        "question",
        "add",
        &page,
        "--id",
        QUESTION,
        "--agent=-Agent",
        "--title=-Title",
        "--json",
    ]);
    pilot.patch_call(&page, &["--file", file.to_str().unwrap(), "--json"]);
    pilot.call(&["page", "creator", &page, "--json", "--", "-Agent"]);
    assert_eq!(
        pilot.call(&["page", "read", &page, "--json"])["source"],
        source
    );
    fs::remove_file(pilot.root.join("selected-identity")).unwrap();
    let unavailable = refused(
        &pilot,
        &["page", "creator", &page, "--json", "--", "-New"],
        "COLAB_IDENTITY_UNVERIFIED",
    );
    assert!(
        unavailable["error"]["message"]
            .as_str()
            .unwrap()
            .contains(" -- -New")
    );
}

#[test]
fn an_answered_question_is_asked_again_in_its_block_and_keeps_each_round_with_its_answer() {
    // #7452: question reask writes the next round; question ls reads every round with its answer.
    use tmt_colab::{
        decoder::OwnRecord,
        keyring::{Keyring, Layout},
        store::Store,
    };
    fn args(owned: &[String]) -> Vec<&str> {
        owned.iter().map(String::as_str).collect()
    }
    let pilot = Pilot::new(None);
    let page: String = pilot.call(&["page", "create", "--title", "Rounds", "--json"])["pageId"]
        .as_str()
        .unwrap()
        .into();
    let block = "74520000-0000-4000-8000-000000000001";
    let file = pilot.root.join("ops.json");
    fs::write(
        &file,
        json!([{"op": "insert", "id": block, "type": "question", "text": "Which layout?",
            "props": {"kind": "single", "choices": ["List", "Grid"], "other": true,
                "description": "Both pass review."}}])
        .to_string(),
    )
    .unwrap();
    pilot.call(&[
        "block",
        "batch",
        &page,
        "--file",
        file.to_str().unwrap(),
        "--json",
    ]);
    let round = pilot.root.join("round.json");
    let reask = |body: Value| {
        fs::write(&round, body.to_string()).unwrap();
        vec![
            "question".to_owned(),
            "reask".into(),
            page.clone(),
            block.into(),
            "--file".into(),
            round.to_str().unwrap().into(),
            "--json".into(),
        ]
    };
    // An open question is changed in place, not asked again.
    let open = reask(json!({"choices": ["List", "Grid", "Both"]}));
    let refusal = refused(&pilot, &args(&open), "COLAB_INPUT_INVALID");
    assert!(
        refusal["error"]["message"]
            .as_str()
            .unwrap()
            .contains("still open")
    );
    let bad = reask(json!({"agent": "someone"}));
    refused(&pilot, &args(&bad), "COLAB_INPUT_INVALID");

    // A verified answer to round 1, bound to round 1's form as the owner's first projection binds it.
    let db = pilot.root.join("selected/colab/space.db");
    // What the owner serve records on its first projection of an answer: the form it answered.
    let bind = |message: &str, form: Value| {
        rusqlite::Connection::open(&db)
            .unwrap()
            .execute(
                "INSERT INTO answer_forms(page,writer,message,form) VALUES (?1,?2,?3,?4)",
                rusqlite::params![
                    page,
                    support::BrowserDiscussion::ID,
                    message,
                    form.to_string()
                ],
            )
            .unwrap();
    };
    let mut browser = None;
    let mut answer = |message: &str, body: &str, form: Option<Value>| {
        let layout = Layout::existing(&pilot.root.join("selected"))
            .unwrap()
            .unwrap();
        let _lock = layout.serve_lock().unwrap();
        let key = Keyring::read(&layout).unwrap();
        let writer = support::BrowserDiscussion::ID;
        let mut store = Store::write_existing(&layout).unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis() as u64;
        let thread = "74520000-0000-4000-8000-0000000000aa";
        let scope = json!({"version":1,"spaceId":key.space_id,"pageId":page,"epoch":"1","senderDevice":writer,"revision":"1","deleted":false,"deviceName":"Fixture person","at":now.to_string()});
        let mut records = vec![];
        if browser.is_none() {
            let mut thread_record = scope.clone();
            thread_record["kind"] = json!("thread");
            thread_record["threadId"] = json!(thread);
            thread_record["anchor"] = Value::Null;
            thread_record["resolved"] = json!(false);
            records.push(OwnRecord {
                root: "threads".into(),
                key: format!("{thread}:1"),
                value: thread_record,
            });
        }
        let mut comment = scope;
        comment["kind"] = json!("comment");
        comment["messageId"] = json!(message);
        comment["thread"] = json!({"writer":writer,"id":thread});
        comment["questionId"] = json!(block);
        comment["body"] = json!(body);
        comment["sequence"] = json!(if records.is_empty() { "2" } else { "1" });
        records.push(OwnRecord {
            root: "messages".into(),
            key: format!("{message}:1"),
            value: comment,
        });
        browser
            .get_or_insert_with(|| support::BrowserDiscussion::new(&layout, &store, &key, now))
            .append(&mut store, &key, &page, &records);
        store.close().unwrap();
        if let Some(form) = form {
            bind(message, form);
        }
    };
    let first = "74520000-0000-4000-8000-0000000000b1";
    answer(first, "Answer to “Which layout?”: Grid\nPage: Rounds", None);
    // Not recorded yet: it would count for round 2, so asking again waits for the serve.
    let early = reask(json!({"choices": ["List", "Grid", "Both"]}));
    let refusal = refused(&pilot, &args(&early), "COLAB_INPUT_INVALID");
    assert!(
        refusal["error"]["message"]
            .as_str()
            .unwrap()
            .contains("not recorded")
    );
    bind(
        first,
        json!([
            1,
            "Which layout?",
            "single",
            [["List", null], ["Grid", null]]
        ]),
    );
    let listed = pilot.call(&["question", "ls", &page, "--json"]);
    assert_eq!(listed["questions"][0]["state"], "answered", "{listed}");
    assert!(listed["questions"][0].get("rounds").is_none());

    // Asked again with the same title and one more choice: round 2, open, round 1 kept with its
    // answer.
    let next = reask(json!({"choices": ["List", "Grid", "Both"]}));
    pilot.call(&args(&next));
    let listed = pilot.call(&["question", "ls", &page, "--json"]);
    let entry = &listed["questions"][0];
    assert_eq!(entry["state"], "open", "{listed}");
    assert_eq!(entry["round"], 2);
    assert_eq!(entry["rounds"][0]["round"], 1);
    assert_eq!(entry["rounds"][0]["title"], "Which layout?");
    assert_eq!(entry["rounds"][0]["choices"], json!(["List", "Grid"]));
    assert_eq!(entry["rounds"][0]["answer"], "Grid");
    assert_eq!(entry["rounds"][0]["answerRef"]["id"], first);
    let got = pilot.call(&["block", "get", &page, block, "--json"]);
    assert_eq!(got["block"]["props"]["round"], 2);
    assert_eq!(
        got["block"]["props"]["choices"],
        json!(["List", "Grid", "Both"])
    );
    assert_eq!(got["block"]["props"]["rounds"].as_array().unwrap().len(), 1);

    // The round-2 answer carries its marker, read as display text: the form says which round.
    let second = "74520000-0000-4000-8000-0000000000b2";
    answer(
        second,
        "Answer to “Which layout?” (round 2): Both\nPage: Rounds",
        Some(json!([
            2,
            2,
            "Which layout?",
            "single",
            [["List", null], ["Grid", null], ["Both", null]]
        ])),
    );
    let listed = pilot.call(&["question", "ls", &page, "--json"]);
    assert_eq!(listed["questions"][0]["state"], "answered", "{listed}");
    assert_eq!(listed["questions"][0]["answer"], "Both");
    assert_eq!(listed["questions"][0]["rounds"][0]["answer"], "Grid");

    // A handled question is asked again too, and opens; ten rounds at most.
    for expected in 3..=10 {
        pilot.call(&["question", "handle", &page, block, "--json"]);
        let next = reask(json!({"description": format!("Round {expected}.")}));
        pilot.call(&args(&next));
        let listed = pilot.call(&["question", "ls", &page, "--json"]);
        assert_eq!(listed["questions"][0]["state"], "open");
        assert_eq!(listed["questions"][0]["round"], expected);
    }
    pilot.call(&["question", "handle", &page, block, "--json"]);
    let past = reask(json!({"description": "Round 11."}));
    refused(&pilot, &args(&past), "COLAB_INPUT_INVALID");
    // The serve writes the rounds: no batch sets or clears them.
    fs::write(
        &file,
        json!([{"op": "props", "id": block, "set": {"round": 3}}]).to_string(),
    )
    .unwrap();
    refused(
        &pilot,
        &[
            "block",
            "batch",
            &page,
            "--file",
            file.to_str().unwrap(),
            "--json",
        ],
        "COLAB_INPUT_INVALID",
    );
}
