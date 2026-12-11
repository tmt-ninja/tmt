//! User templates (#5066): a page of the space saved as a template, chosen by `page create`, and
//! independent of the template from then on. Native command scenarios on the CLI suite's isolated
//! root and immutable Core fixtures.
use super::*;
const AGENT: &str = "50000000-0000-1000-8000-000000000001";
const QUESTION: &str = "00000000-0000-4000-8000-0000000000a1";
const TEMPLATE_SOURCE: &str = "<!-- Header: week number and one-line status -->\n<h1>Week</h1>\n<!-- Shipped: one row per merged item -->\n<p>Shipped</p>\n<!-- Keep the section order -->\n<p>Next</p>";

fn text(output: &std::process::Output) -> String {
    assert!(output.status.success(), "{output:?}");
    String::from_utf8(output.stdout.clone()).unwrap()
}
/// A command that must refuse: its JSON error, whose hint is the fix.
fn refused(pilot: &Pilot, args: &[&str], code: &str) -> Value {
    let output = pilot.command().args(args).output().unwrap();
    assert!(!output.status.success(), "{args:?}: {output:?}");
    let value: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(value["error"]["code"], code, "{value}");
    value
}
fn write(pilot: &Pilot, page: &str, source: &str) {
    let file = pilot.root.join(format!("{page}.html"));
    fs::write(&file, source).unwrap();
    pilot.patch_call(page, &["--file", file.to_str().unwrap(), "--json"]);
}
/// A column page holding `source`.
fn page(pilot: &Pilot, title: &str, source: &str) -> String {
    let id = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        title,
        "--layout",
        "column",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .to_owned();
    write(pilot, &id, source);
    id
}
fn save(pilot: &Pilot, page: &str, name: &str) -> Value {
    pilot.call(&[
        "template",
        "save",
        page,
        "--name",
        name,
        "--description",
        "Shipped, open, risks, next week",
        "--json",
    ])
}
fn source_of(pilot: &Pilot, page: &str) -> String {
    pilot.call(&["page", "read", page, "--json"])["source"]
        .as_str()
        .unwrap()
        .to_owned()
}
fn listed(pilot: &Pilot) -> Value {
    pilot.call(&["template", "ls", "--json"])
}
fn entry<'a>(listing: &'a Value, name: &str) -> &'a Value {
    listing["templates"]
        .as_array()
        .unwrap()
        .iter()
        .find(|entry| entry["name"] == name)
        .unwrap_or_else(|| panic!("no template {name} in {listing}"))
}
fn settings(pilot: &Pilot) -> Value {
    serde_json::from_str(
        &fs::read_to_string(pilot.root.join("selected/colab/settings.json")).unwrap(),
    )
    .unwrap()
}

#[test]
fn a_page_is_saved_listed_shown_chosen_as_the_default_and_removed() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let id = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
        if serving {
            pilot.start();
        }
        let saved = save(&pilot, &id, "weekly-review");
        assert_eq!(saved["pageId"], id.as_str());
        assert_eq!(saved["name"], "weekly-review");
        assert_eq!(saved["layout"], "column");
        assert_eq!(saved["rules"], 3, "{saved}");
        assert_eq!(saved["changed"], true);
        // The same name again changes nothing.
        assert_eq!(save(&pilot, &id, "weekly-review")["changed"], false);
        // The page stays an ordinary page, marked.
        let read = pilot.call(&["page", "read", &id, "--json"]);
        assert_eq!(read["template"]["name"], "weekly-review");
        assert_eq!(
            read["template"]["description"],
            "Shipped, open, risks, next week"
        );
        assert_eq!(read["source"], TEMPLATE_SOURCE);

        let listing = listed(&pilot);
        assert_eq!(listing["default"], "starter");
        let user = entry(&listing, "weekly-review");
        assert_eq!(user["id"], id.as_str());
        assert_eq!(user["source"], "space");
        assert_eq!(user["layout"], "column");
        assert_eq!(user["summary"], "Shipped, open, risks, next week");
        assert_eq!(user["default"], false);
        assert_eq!(user["usedBy"], 0);
        assert_eq!(entry(&listing, "starter")["default"], true);
        assert_eq!(entry(&listing, "starter")["source"], "builtIn");

        let human = text(&pilot.command().args(["template", "ls"]).output().unwrap());
        assert!(human.contains("BUILT-IN 6"), "{human}");
        assert!(human.contains("THIS SPACE 1"), "{human}");
        assert!(human.contains(&id[..8]), "{human}");
        let hint = r#"tmt colab page create --html --reason "<why HTML>""#;
        assert!(human.contains(hint), "{human}");
        for args in [
            vec!["template", "show", "starter"],
            vec![
                "template",
                "save",
                &id,
                "--name",
                "weekly-review",
                "--description",
                "Shipped, open, risks, next week",
            ],
        ] {
            let output = text(&pilot.command().args(args).output().unwrap());
            assert!(output.contains(hint), "{output}");
        }

        let shown = pilot.call(&["template", "show", "weekly-review", "--json"]);
        assert_eq!(shown["id"], id.as_str());
        assert_eq!(shown["usedBy"], 0);
        assert_eq!(
            shown["rules"],
            json!([
                "Header: week number and one-line status",
                "Shipped: one row per merged item",
                "Keep the section order"
            ])
        );
        // A page ID, or a prefix of one, names the same template.
        assert_eq!(
            pilot.call(&["template", "show", &id[..8], "--json"])["name"],
            "weekly-review"
        );
        let human = text(
            &pilot
                .command()
                .args(["template", "show", "weekly-review"])
                .output()
                .unwrap(),
        );
        assert!(human.starts_with("weekly-review\n"), "{human}");
        let fields: Vec<Vec<&str>> = human
            .lines()
            .map(|line| line.split_whitespace().collect())
            .collect();
        assert!(fields.contains(&vec!["id", &id[..8]]), "{human}");
        assert!(fields.contains(&vec!["layout", "column"]), "{human}");
        assert!(
            fields.contains(&vec!["used", "by", "0", "pages"]),
            "{human}"
        );
        assert!(
            fields.contains(&vec![
                "rules", "1", "Header:", "week", "number", "and", "one-line", "status"
            ]),
            "{human}"
        );
        assert!(
            fields.contains(&vec!["3", "Keep", "the", "section", "order"]),
            "{human}"
        );
        assert!(human.contains("hint: tmt colab page read"), "{human}");

        // Choose it as the default, and go back.
        let set = pilot.call(&["template", "default", "weekly-review", "--json"]);
        assert_eq!(set["default"], "weekly-review");
        assert_eq!(settings(&pilot)["defaultTemplate"], id.as_str());
        let listing = listed(&pilot);
        assert_eq!(listing["default"], "weekly-review");
        assert_eq!(entry(&listing, "weekly-review")["default"], true);
        assert_eq!(entry(&listing, "starter")["default"], false);
        assert_eq!(
            pilot.call(&["template", "default", "--json"])["default"],
            "weekly-review"
        );
        let human = text(
            &pilot
                .command()
                .args(["template", "default", "--reset"])
                .output()
                .unwrap(),
        );
        assert!(
            human.contains("✓ Set the space default template to starter (TMT)"),
            "{human}"
        );
        assert!(settings(&pilot).get("defaultTemplate").is_none());
        assert_eq!(listed(&pilot)["default"], "starter");

        // Remove it: the page stays, now an ordinary page.
        let human = text(
            &pilot
                .command()
                .args(["template", "remove", "weekly-review"])
                .output()
                .unwrap(),
        );
        assert!(
            human.contains(&format!(
                "✓ Removed template weekly-review; page {} stays as a page",
                &id[..8]
            )),
            "{human}"
        );
        assert!(human.contains("pages created from it"), "{human}");
        assert!(human.contains("0, unchanged"), "{human}");
        assert!(
            pilot
                .call(&["page", "read", &id, "--json"])
                .get("template")
                .is_none()
        );
        assert!(
            listed(&pilot)["templates"]
                .as_array()
                .unwrap()
                .iter()
                .all(|entry| entry["name"] != "weekly-review")
        );
        assert_eq!(source_of(&pilot, &id), TEMPLATE_SOURCE);
    }
}

#[test]
fn a_page_created_from_a_user_template_copies_its_current_content_and_then_stands_alone() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let id = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
        if serving {
            pilot.start();
        }
        save(&pilot, &id, "weekly-review");
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Week 43",
            "--template",
            "weekly-review",
            "--json",
        ]);
        assert_eq!(created["template"], "weekly-review");
        assert_eq!(created["layout"], "column");
        assert_eq!(created["read"][0], "tmt colab template show weekly-review");
        assert!(created["read"].as_array().unwrap().len() > 1, "{created}");
        assert!(created.get("templateDefault").is_none());
        let first = created["pageId"].as_str().unwrap().to_owned();
        assert_eq!(source_of(&pilot, &first), TEMPLATE_SOURCE);
        // The new page records where it came from, with the template's revision, and is no template.
        let read = pilot.call(&["page", "read", &first, "--json"]);
        assert!(read.get("template").is_none(), "{read}");
        assert_eq!(read["fromTemplate"]["name"], "weekly-review");
        // The revision is the digest of the content that was copied, which `template show` prints
        // for the template as it is now.
        let at = pilot.call(&["template", "show", "weekly-review", "--json"])["revision"].clone();
        assert_eq!(read["fromTemplate"]["revision"], at);
        assert_eq!(
            pilot.call(&["template", "show", "weekly-review", "--json"])["usedBy"],
            1
        );
        // The ID names it too.
        let by_id = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Copy the saved HTML template",
            "--title",
            "Week 44",
            "--template",
            &id[..8],
            "--json",
        ]);
        assert_eq!(by_id["template"], "weekly-review");
        assert_eq!(
            pilot.call(&["template", "show", "weekly-review", "--json"])["usedBy"],
            2
        );

        // The template changes: the page already created does not, the next one does.
        write(
            &pilot,
            &id,
            &format!("{TEMPLATE_SOURCE}\n<p>New section</p>"),
        );
        assert_eq!(source_of(&pilot, &first), TEMPLATE_SOURCE);
        let next = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Week 45",
            "--template",
            "weekly-review",
            "--json",
        ]);
        assert!(
            source_of(&pilot, next["pageId"].as_str().unwrap()).ends_with("<p>New section</p>")
        );
        // Writing the page does not write the template; the page keeps its source and its mark.
        write(&pilot, &first, "<p>Mine</p>");
        assert!(source_of(&pilot, &id).ends_with("<p>New section</p>"));
        assert_eq!(
            pilot.call(&["page", "read", &first, "--json"])["fromTemplate"]["name"],
            "weekly-review"
        );
        // Removing and deleting the template change nothing about the pages created from it.
        pilot.call(&["template", "remove", "weekly-review", "--json"]);
        assert_eq!(source_of(&pilot, &first), "<p>Mine</p>");
        assert_eq!(
            pilot.call(&["page", "read", &first, "--json"])["fromTemplate"]["name"],
            "weekly-review"
        );
        let human = text(
            &pilot
                .command()
                .args([
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    "Human",
                    "--template",
                    "starter",
                ])
                .output()
                .unwrap(),
        );
        assert!(
            human.contains("tmt colab template show starter · tmt colab skill layout"),
            "{human}"
        );
    }
}

#[test]
fn the_questions_of_a_template_are_registered_and_open_for_every_copy() {
    let pilot = Pilot::new(None);
    let id = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Review",
        "--layout",
        "column",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .to_owned();
    pilot.call(&[
        "question", "add", &id, "--id", QUESTION, "--agent", AGENT, "--title", "Ship it?", "--json",
    ]);
    let source = format!(
        "<p>Intro</p>\n<tmt-question data-id=\"{QUESTION}\" data-kind=\"short\"><p data-question>Ship it?</p></tmt-question>"
    );
    write(&pilot, &id, &source);
    // Handled in the template: a copy starts open, with no task.
    pilot.call(&["question", "handle", &id, QUESTION, "--json"]);
    save(&pilot, &id, "release-review");
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Release 9",
        "--template",
        "release-review",
        "--json",
    ]);
    let copy = created["pageId"].as_str().unwrap();
    let questions = pilot.call(&["question", "ls", copy, "--json"]);
    let entries = questions["questions"].as_array().unwrap();
    assert_eq!(entries.len(), 1, "{questions}");
    assert_eq!(entries[0]["id"], QUESTION);
    assert_eq!(entries[0]["state"], "open", "{questions}");
    assert_eq!(entries[0]["title"], "Ship it?");
    assert_eq!(entries[0]["agent"]["name"], "Fixture agent");
    // The blocks name the creator, and nothing else of the source changed.
    let copied = source_of(&pilot, copy);
    assert!(copied.contains("data-agent=\"Fixture agent\""), "{copied}");
    assert!(copied.starts_with("<p>Intro</p>"), "{copied}");
    // The template's own registry is untouched.
    assert_eq!(
        pilot.call(&["question", "ls", &id, "--json"])["questions"][0]["state"],
        "handled"
    );
}

#[test]
fn an_anonymous_copy_registers_its_questions_with_no_agent_and_names_none_in_its_blocks() {
    let pilot = Pilot::new(None);
    let id = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Review",
        "--layout",
        "column",
        "--json",
    ])["pageId"]
        .as_str()
        .unwrap()
        .to_owned();
    pilot.call(&[
        "question", "add", &id, "--id", QUESTION, "--agent", AGENT, "--title", "Ship it?", "--json",
    ]);
    // The template's block names its author; a copy made by nobody names nobody.
    write(
        &pilot,
        &id,
        &format!(
            "<p>Intro</p>\n<tmt-question data-id=\"{QUESTION}\" data-agent=\"{AGENT}\" data-kind=\"short\"><p data-question>Ship it?</p></tmt-question>"
        ),
    );
    save(&pilot, &id, "release-review");
    fs::remove_file(pilot.root.join("publisher")).unwrap();
    let created = pilot.call(&[
        "page",
        "create",
        "--html",
        "--reason",
        "Exercise the HTML source path",
        "--title",
        "Release 9",
        "--template",
        "release-review",
        "--json",
    ]);
    let copy = created["pageId"].as_str().unwrap();
    let read = pilot.call(&["page", "read", copy, "--json"]);
    assert!(read.get("creator").is_none(), "{read}");
    let entries = read["questions"].as_array().unwrap();
    assert_eq!(entries.len(), 1, "{read}");
    assert_eq!(entries[0]["id"], QUESTION);
    assert_eq!(entries[0]["state"], "open");
    assert_eq!(entries[0]["title"], "Ship it?");
    assert!(entries[0].get("agent").is_none(), "{read}");
    let source = read["source"].as_str().unwrap();
    assert!(!source.contains("data-agent"), "{source}");
    assert!(source.contains(QUESTION), "{source}");
    // The page records where it came from, as any copy does.
    assert_eq!(read["fromTemplate"]["name"], "release-review");
}

#[test]
fn the_default_is_what_a_bare_create_starts_from_and_returns_to_starter_when_it_is_gone() {
    for deleted in [false, true] {
        let pilot = Pilot::new(None);
        let id = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
        save(&pilot, &id, "weekly-review");
        // No default is set: a create naming nothing starts from starter.
        let first = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Notes",
            "--json",
        ]);
        assert_eq!(first["template"], "starter");
        assert_eq!(first["templateDefault"], true);
        assert_eq!(first["layout"], "column");
        pilot.call(&["template", "default", "weekly-review", "--json"]);
        let second = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Week",
            "--json",
        ]);
        assert_eq!(second["template"], "weekly-review");
        assert_eq!(second["templateDefault"], true);
        assert_eq!(
            source_of(&pilot, second["pageId"].as_str().unwrap()),
            TEMPLATE_SOURCE
        );
        let human = text(
            &pilot
                .command()
                .args([
                    "page",
                    "create",
                    "--html",
                    "--reason",
                    "Exercise the HTML source path",
                    "--title",
                    "Human",
                ])
                .output()
                .unwrap(),
        );
        assert!(human.contains("weekly-review (space default)"), "{human}");
        // A layout or a file keeps its own meaning: the default is not consulted.
        let plain = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Plain",
            "--layout",
            "full",
            "--json",
        ]);
        assert!(plain.get("template").is_none());
        assert_eq!(plain["layout"], "full");

        if deleted {
            // Deleting the page returns the default to starter, which the CLI does itself.
            let deleted = pilot.call(&["delete", &id, "--yes", "--json"]);
            assert_eq!(deleted["templateDefaultReset"], true, "{deleted}");
            assert!(settings(&pilot).get("defaultTemplate").is_none());
        } else {
            let human = text(
                &pilot
                    .command()
                    .args(["template", "remove", "weekly-review"])
                    .output()
                    .unwrap(),
            );
            assert!(
                human.contains(
                    "warning: weekly-review was the space default; the default is now starter"
                ),
                "{human}"
            );
            assert!(settings(&pilot).get("defaultTemplate").is_none());
        }
        let after = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "After",
            "--json",
        ]);
        assert_eq!(after["template"], "starter");
        assert_eq!(listed(&pilot)["default"], "starter");
    }
}

#[test]
fn a_default_that_names_a_template_that_is_gone_falls_back_to_starter_and_says_so() {
    let pilot = Pilot::new(None);
    let id = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
    save(&pilot, &id, "weekly-review");
    pilot.call(&["template", "default", "weekly-review", "--json"]);
    // The mark goes through a path that does not know the setting: the page's template mark is
    // cleared by the owner while the setting stays.
    let settings_file = pilot.root.join("selected/colab/settings.json");
    pilot.call(&["template", "remove", "weekly-review", "--json"]);
    fs::write(&settings_file, json!({"defaultTemplate": id}).to_string()).unwrap();
    let output = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Notes",
            "--json",
        ])
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    let created: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(created["template"], "starter");
    let warning = String::from_utf8_lossy(&output.stderr);
    assert!(warning.contains("warning:"), "{warning}");
    assert!(warning.contains("no longer exists"), "{warning}");
    assert!(warning.contains("page create uses starter"), "{warning}");
}

#[test]
fn every_refusal_names_its_fix() {
    let pilot = Pilot::new(None);
    // The seeded page is written into a space with no other page.
    let legacy = seed_legacy_page(&pilot);
    let id = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
    let other = page(&pilot, "Other", "<p>Other</p>");
    save(&pilot, &id, "weekly-review");
    let short = &other[..8];

    let unknown = refused(
        &pilot,
        &[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Notes",
            "--template",
            "weekly",
            "--json",
        ],
        "COLAB_TEMPLATE_UNKNOWN",
    );
    assert_eq!(unknown["error"]["message"], "No template named weekly");
    assert_eq!(unknown["error"]["hint"], "tmt colab template ls");
    let human = pilot
        .command()
        .args([
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Notes",
            "--template",
            "weekly",
        ])
        .output()
        .unwrap();
    assert_eq!(
        String::from_utf8_lossy(&human.stderr),
        "error: No template named weekly\nhint: tmt colab template ls\n"
    );

    let reserved = refused(
        &pilot,
        &["template", "save", &other, "--name", "report", "--json"],
        "COLAB_TEMPLATE_NAME_RESERVED",
    );
    assert_eq!(
        reserved["error"]["message"],
        "report is a built-in template name"
    );
    assert_eq!(
        reserved["error"]["hint"],
        format!("tmt colab template save {short} --name report-ops")
    );

    let taken = refused(
        &pilot,
        &[
            "template",
            "save",
            &other,
            "--name",
            "weekly-review",
            "--json",
        ],
        "COLAB_TEMPLATE_NAME_TAKEN",
    );
    assert_eq!(
        taken["error"]["message"],
        format!("weekly-review is already page {}'s template", &id[..8])
    );
    assert_eq!(
        taken["error"]["hint"],
        "tmt colab template remove weekly-review, or choose another --name"
    );

    for name in ["Weekly", "", &"x".repeat(41), "has space"] {
        refused(
            &pilot,
            &["template", "save", &other, "--name", name, "--json"],
            "COLAB_TEMPLATE_NAME_INVALID",
        );
    }
    refused(
        &pilot,
        &[
            "template",
            "save",
            &other,
            "--name",
            "other",
            "--description",
            " padded ",
            "--json",
        ],
        "COLAB_TEMPLATE_DESCRIPTION_INVALID",
    );
    refused(
        &pilot,
        &["template", "remove", "starter", "--json"],
        "COLAB_TEMPLATE_BUILT_IN",
    );
    refused(
        &pilot,
        &["template", "remove", short, "--json"],
        "COLAB_TEMPLATE_UNKNOWN",
    );
    refused(
        &pilot,
        &["template", "show", "nothing", "--json"],
        "COLAB_TEMPLATE_UNKNOWN",
    );
    refused(
        &pilot,
        &["template", "default", "nothing", "--json"],
        "COLAB_TEMPLATE_UNKNOWN",
    );
    // A dashboard is not a page to copy.
    let dashboard = pilot.call(&["dashboard", "create", "--title", "Board", "--json"])["pageId"]
        .as_str()
        .unwrap()
        .to_owned();
    refused(
        &pilot,
        &[
            "template", "save", &dashboard, "--name", "board-2", "--json",
        ],
        "COLAB_TEMPLATE_UNSUPPORTED",
    );
    // A page written before templates existed has neither mark and is no template.
    let read = pilot.call(&["page", "read", &legacy, "--json"]);
    assert!(
        read.get("template").is_none() && read.get("fromTemplate").is_none(),
        "{read}"
    );
    assert!(
        listed(&pilot)["templates"]
            .as_array()
            .unwrap()
            .iter()
            .all(|entry| entry["id"] != legacy.as_str())
    );
    // A page that never named a layout would create pages without one.
    let layout = refused(
        &pilot,
        &["template", "save", &legacy, "--name", "legacy", "--json"],
        "COLAB_TEMPLATE_NEEDS_LAYOUT",
    );
    assert!(
        layout["error"]["hint"]
            .as_str()
            .unwrap()
            .contains("tmt colab page layout"),
        "{layout}"
    );
    // Nothing above made another template.
    assert_eq!(
        listed(&pilot)["templates"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|entry| entry["source"] == "space")
            .count(),
        1
    );
}

#[test]
fn a_copied_template_preserves_question_lookalikes_in_attributes_and_scripts() {
    for serving in [false, true] {
        let mut pilot = Pilot::new(None);
        let source = format!(
            "<div title=\"<tmt-question data-agent='kept'>\">Literal</div>\n<script>const literal = \"<tmt-question data-agent='kept'>\";</script>\n{TEMPLATE_SOURCE}"
        );
        let template = page(&pilot, "Literal template", &source);
        save(&pilot, &template, "literal-template");
        if serving {
            pilot.start();
        }
        let created = pilot.call(&[
            "page",
            "create",
            "--html",
            "--reason",
            "Exercise the HTML source path",
            "--title",
            "Literal copy",
            "--template",
            "literal-template",
            "--json",
        ]);
        assert_eq!(
            source_of(&pilot, created["pageId"].as_str().unwrap()),
            source
        );
        assert_eq!(source_of(&pilot, &template), source);
    }
}

/// The caller snapshot happens after template resolution and before create reads the owner head.
/// Mutate through the real native CLI at that existing process boundary, not a production hook.
#[test]
fn a_template_changed_between_source_read_and_create_is_named_before_any_write() {
    let page_ids = |catalog: &Value| {
        catalog["pages"]
            .as_array()
            .unwrap()
            .iter()
            .map(|page| page["pageId"].as_str().unwrap().to_owned())
            .collect::<std::collections::BTreeSet<_>>()
    };
    for serving in [false, true] {
        for json_output in [false, true] {
            let mut pilot = Pilot::new(None);
            let id = page(&pilot, "Race template", TEMPLATE_SOURCE);
            save(&pilot, &id, "race-template");
            if serving {
                pilot.start();
            }
            let before = page_ids(&pilot.call(&["ls", "--json"]));
            let changed = TEMPLATE_SOURCE.replace("<p>Next</p>", "<p>Next changed</p>");
            let next = pilot.root.join("changed-template.html");
            fs::write(&next, &changed).unwrap();
            let patch = pilot.patch_args(&id, &["--file", next.to_str().unwrap(), "--json"]);
            let patch = std::iter::once(BINARY)
                .chain(patch.iter().map(String::as_str))
                .map(quote)
                .collect::<Vec<_>>()
                .join(" ");
            let core = quote(pilot.root.join("core").to_str().unwrap());
            let gate = pilot.root.join("template-mutated");
            let mutation = pilot.root.join("template-mutation.json");
            let wrapper = pilot.root.join("core-template-race");
            let script = format!(
                r#"#!/bin/sh
set -eu
if [ "${{1-}}" = identity ] && [ "${{2-}}" = show ] && [ ! -f {gate} ]; then
    : > {gate}
    TMT_EXECUTABLE={core} {patch} > {mutation}
fi
exec {core} "$@"
"#,
                gate = quote(gate.to_str().unwrap()),
                mutation = quote(mutation.to_str().unwrap()),
            );
            tmt_test_support::write_executable(&wrapper, script.as_bytes(), 0o700).unwrap();
            let mut command = pilot.command();
            command.env("TMT_EXECUTABLE", &wrapper).args([
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Copied",
                "--template",
                "race-template",
            ]);
            if json_output {
                command.arg("--json");
            }
            let output = command.output().unwrap();
            assert!(gate.exists(), "the read/create interleave was not reached");
            let mutation: Value = serde_json::from_slice(&fs::read(&mutation).unwrap()).unwrap();
            assert!(mutation.get("error").is_none(), "{mutation}");
            assert_eq!(mutation["pageId"], id, "{mutation}");
            assert_eq!(mutation["changed"], true, "{mutation}");
            assert_eq!(source_of(&pilot, &id), changed);
            assert!(!output.status.success(), "{output:?}");
            if json_output {
                let error: Value = serde_json::from_slice(&output.stdout).unwrap();
                assert_eq!(error["error"]["code"], "COLAB_TEMPLATE_CHANGED", "{error}");
                assert_eq!(
                    error["error"]["hint"],
                    "Retry the same page create command to use the current template."
                );
            } else {
                assert!(output.stdout.is_empty());
                assert_eq!(
                    String::from_utf8(output.stderr).unwrap(),
                    "error: The template changed while the page was being created; nothing was created\nhint: Retry the same page create command to use the current template\n"
                );
            }
            // The patch receipt captures the signed head without a second CLI invocation inside
            // the caller snapshot's deadline. A refused create must leave that head intact.
            let after = pilot.call(&["ls", "--json"]);
            let patched_head = &mutation["membershipHead"];
            let listed_head = &after["membershipHead"];
            assert_eq!(
                listed_head["revision"].as_str().unwrap(),
                patched_head["revision"].as_str().unwrap(),
                "refusal changed the owner revision"
            );
            // The catalog uses base64url for the statement hash and the patch receipt uses hex.
            let listed_hash =
                tmt_colab_model::values::binary(listed_head["statementHash"].as_str().unwrap(), 32)
                    .unwrap();
            assert_eq!(listed_hash.len(), 32);
            let listed_hex: String = listed_hash
                .iter()
                .map(|byte| format!("{byte:02x}"))
                .collect();
            assert_eq!(
                listed_hex,
                patched_head["statementHash"].as_str().unwrap(),
                "refusal changed the signed owner head"
            );
            assert_eq!(page_ids(&after), before, "refusal changed the page IDs");
            // The named fix is a deliberate new create, using a fresh read. The original failed
            // command has not retried itself or registered a partial page.
            let created = pilot.call(&[
                "page",
                "create",
                "--html",
                "--reason",
                "Exercise the HTML source path",
                "--title",
                "Copied",
                "--template",
                "race-template",
                "--json",
            ]);
            assert_eq!(
                source_of(&pilot, created["pageId"].as_str().unwrap()),
                changed
            );
        }
    }
}

#[test]
fn a_space_that_does_not_exist_yet_lists_only_the_compiled_templates() {
    let pilot = Pilot::new(None);
    let listing = listed(&pilot);
    assert_eq!(listing["templates"].as_array().unwrap().len(), 6);
    assert_eq!(listing["default"], "starter");
    assert!(!pilot.root.join("selected/colab").exists());
    let shown = pilot.call(&["template", "show", "board", "--json"]);
    assert_eq!(shown["layout"], "full");
    assert_eq!(shown["source"], "builtIn");
    assert!(!shown["rules"].as_array().unwrap().is_empty());
    assert!(!pilot.root.join("selected/colab").exists());
}

/// A page written before layouts existed: no layout in its metadata.
fn seed_legacy_page(pilot: &Pilot) -> String {
    seed_page(pilot);
    PAGE.to_owned()
}

/// The browser's Save as template, Remove template and default (#5077) go through the rules the CLI
/// uses, so both paths refuse the same names with the same codes, and the owner's template list
/// (`GET /api/templates`) is `template ls --json` after each step.
#[test]
fn the_browser_and_the_cli_share_one_owner_per_template_rule() {
    use tmt_colab::page::{metadata, save};
    let pilot = Pilot::new(None);
    let data_root = pilot.root.join("selected");
    let template = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
    let other = page(&pilot, "Notes", "<p>Notes</p>");
    let open: save::SourceOpener = {
        let root = data_root.clone();
        std::sync::Arc::new(move || {
            save::open_source(&root, support::decoder_config(BINARY.into()))
        })
    };
    let listing = || tmt_colab::registration::Registration::templates(&open).unwrap();
    let agrees = |pilot: &Pilot| {
        assert_eq!(
            serde_json::from_slice::<Value>(&listing()).unwrap(),
            listed(pilot)
        );
    };
    let browser = |page: &str, action: &str, body: Value| {
        let revision = pilot.call(&["page", "read", page, "--json"])["revision"]
            .as_str()
            .unwrap()
            .to_owned();
        metadata::prepare(
            &open,
            &metadata::MetadataEdit {
                page: page.to_owned(),
                operation_id: "40000000-0000-4000-8000-0000000000d1".into(),
                expected_revision: revision,
                action: action.into(),
                body,
            },
            &|| Ok(1_800_000_000_000),
        )
    };
    let code = |error: Box<dyn std::error::Error + Send + Sync>| {
        error
            .downcast_ref::<tmt_colab::template_catalog::Refusal>()
            .map(|refusal| refusal.code().to_owned())
            .unwrap_or_else(|| format!("{error}"))
    };
    agrees(&pilot);
    save(&pilot, &template, "weekly-review");
    agrees(&pilot);

    // A name another page carries, and a compiled name: the same refusal on both paths.
    for (name, expected) in [
        ("weekly-review", "COLAB_TEMPLATE_NAME_TAKEN"),
        ("report", "COLAB_TEMPLATE_NAME_RESERVED"),
        ("Weekly Review", "COLAB_TEMPLATE_NAME_INVALID"),
    ] {
        refused(
            &pilot,
            &["template", "save", &other, "--name", name, "--json"],
            expected,
        );
        let error = browser(&other, "template.set", json!({"name": name}))
            .err()
            .unwrap();
        assert_eq!(code(error), expected, "{name}");
    }
    // A page that is not a template cannot be removed, on either path.
    refused(
        &pilot,
        &["template", "remove", &other, "--json"],
        "COLAB_TEMPLATE_UNKNOWN",
    );
    let error = browser(&other, "template.clear", json!({})).err().unwrap();
    assert_eq!(code(error), "COLAB_TEMPLATE_UNKNOWN");
    // An admitted name prepares the same structured write the CLI commits.
    assert!(matches!(
        browser(
            &other,
            "template.set",
            json!({"name":"notes","description":"Notes"})
        )
        .unwrap()
        .prepared,
        save::Prepared::Write(_)
    ));
    agrees(&pilot);

    // Removing the default template returns the serving machine's default to starter, as the CLI's
    // remove does, but only once the clear commits: a browser clear that is prepared and never
    // committed leaves the default where it was.
    pilot.call(&["template", "default", "weekly-review", "--json"]);
    agrees(&pilot);
    let default = settings(&pilot)["defaultTemplate"].clone();
    let clear = browser(&template, "template.clear", json!({})).unwrap();
    assert!(matches!(clear.prepared, save::Prepared::Write(_)));
    assert!(clear.removes.is_some());
    assert_eq!(settings(&pilot)["defaultTemplate"], default);
    agrees(&pilot);
    pilot.call(&["template", "remove", "weekly-review", "--json"]);
    assert!(settings(&pilot).get("defaultTemplate").is_none());
    agrees(&pilot);
}

/// A name is unique in the space, so saves are ordered by one lock across pages and processes: a
/// save waits while another holds it, and of two pages saving one name back to back the second is
/// refused.
#[test]
fn two_pages_saving_one_name_back_to_back_keep_it_unique() {
    let pilot = Pilot::new(None);
    let first = page(&pilot, "Weekly review", TEMPLATE_SOURCE);
    let second = page(&pilot, "Weekly copy", TEMPLATE_SOURCE);
    let layout = tmt_colab::keyring::Layout::existing(&pilot.root.join("selected"))
        .unwrap()
        .unwrap();
    let held = tmt_colab::template_catalog::save_lock(&layout).unwrap();
    let mut waiting = pilot
        .command()
        .args([
            "template",
            "save",
            &first,
            "--name",
            "weekly-review",
            "--json",
        ])
        .stdout(std::process::Stdio::piped())
        .spawn()
        .unwrap();
    // While the lock is held the save cannot finish.
    let deadline = Instant::now() + Duration::from_millis(1500);
    while Instant::now() < deadline {
        assert!(
            waiting.try_wait().unwrap().is_none(),
            "the save did not wait"
        );
        std::thread::sleep(Duration::from_millis(50));
    }
    drop(held);
    assert!(waiting.wait_with_output().unwrap().status.success());
    refused(
        &pilot,
        &[
            "template",
            "save",
            &second,
            "--name",
            "weekly-review",
            "--json",
        ],
        "COLAB_TEMPLATE_NAME_TAKEN",
    );
    assert_eq!(
        listed(&pilot)["templates"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|t| t["name"] == "weekly-review")
            .count(),
        1
    );
}
