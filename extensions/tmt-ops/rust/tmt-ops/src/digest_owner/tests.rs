use super::*;

const OWNER: &str = "11111111-1111-4111-8111-111111111111";
const OTHER: &str = "22222222-2222-4222-8222-222222222222";
const PERSON: &str = "33333333-3333-4333-8333-333333333333";

struct Root(std::path::PathBuf);
impl Root {
    fn new() -> Self {
        let base =
            std::env::temp_dir().join(format!("ops-digest-owner-{}", crate::id::new_v4().unwrap()));
        std::fs::create_dir(&base).unwrap();
        Self(base.join("ops"))
    }
}
impl Drop for Root {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(self.0.parent().unwrap());
    }
}

fn card(id: &str, by: &str) -> Suggestion {
    Suggestion {
        id: id.into(),
        by: by.into(),
        by_name: "owner".into(),
        created_at_ms: 1,
        note: Some("go-* keep getting interrupted".into()),
        plan_id: "plan".into(),
        plan_name: "Codex saver".into(),
        plan_revision: 3,
        mutation: json!({"kind": "plan.set", "plan": "plan", "candidate": {"fields": {"talkLimit": 12}}}),
        changes: vec![Change {
            field: "talkLimit".into(),
            from: json!(20),
            to: json!(12),
        }],
        affects: vec![(OTHER.into(), "go-1".into())],
        state: State::Open,
        settled_at_ms: None,
        settled_by: None,
        applied_revision: None,
    }
}
fn add(root: &Root, card: Suggestion) {
    update(&root.0, |document| {
        admit(document.owner.as_ref(), &card.by)?;
        document.suggestions.push(card);
        document.trim(5);
        Ok(())
    })
    .unwrap();
}

#[test]
fn an_absent_store_reads_empty_and_creates_nothing() {
    let root = Root::new();
    assert_eq!(read_at(&root.0).unwrap(), Document::default());
    assert!(!root.0.exists());
}

#[test]
fn an_applied_card_keeps_who_suggested_and_who_applied_across_a_reread() {
    let root = Root::new();
    assign(&root.0, 0, Some((OWNER.into(), "owner".into())), PERSON, 2).unwrap();
    add(&root, card("a", OWNER));
    let document = settle(&root.0, "a", State::Applied, PERSON, Some(9), 7).unwrap();
    assert_eq!(read_at(&root.0).unwrap(), document);
    let applied = &document.suggestions[0];
    assert_eq!(
        (
            applied.by.as_str(),
            applied.state,
            applied.settled_by.as_deref(),
            applied.applied_revision
        ),
        (OWNER, State::Applied, Some(PERSON), Some(9))
    );
    let error = settle(&root.0, "a", State::Dismissed, PERSON, None, 8).unwrap_err();
    assert_eq!(error.code, "SQUAD_DIGEST_SUGGESTION_SETTLED");
}

#[test]
fn only_the_current_owner_suggests_and_a_new_owner_retires_the_old_cards() {
    let root = Root::new();
    assert_eq!(
        admit(None, OWNER).unwrap_err().code,
        "SQUAD_DIGEST_PERMISSION_DENIED"
    );
    let document = assign(&root.0, 0, Some((OWNER.into(), "owner".into())), PERSON, 2).unwrap();
    assert_eq!(
        admit(document.owner.as_ref(), OTHER).unwrap_err().code,
        "SQUAD_DIGEST_PERMISSION_DENIED"
    );
    add(&root, card("a", OWNER));
    let stale = assign(
        &root.0,
        document.revision,
        Some((OTHER.into(), "other".into())),
        PERSON,
        3,
    );
    assert_eq!(stale.unwrap_err().code, "SQUAD_DIGEST_OWNER_CONFLICT");
    let current = read_at(&root.0).unwrap().revision;
    let document = assign(
        &root.0,
        current,
        Some((OTHER.into(), "other".into())),
        PERSON,
        3,
    )
    .unwrap();
    assert_eq!(document.suggestions[0].state, State::Superseded);
    assert_eq!(document.open().count(), 0);
}

#[test]
fn open_and_settled_cards_stay_bounded() {
    let root = Root::new();
    assign(&root.0, 0, Some((OWNER.into(), "owner".into())), PERSON, 2).unwrap();
    for index in 0..MAX_OPEN + MAX_SETTLED + 5 {
        add(&root, card(&index.to_string(), OWNER));
    }
    let document = read_at(&root.0).unwrap();
    assert_eq!(document.open().count(), MAX_OPEN);
    assert_eq!(document.suggestions.len(), MAX_OPEN + MAX_SETTLED);
    let newest = document.open().last().unwrap();
    assert_eq!(newest.id, (MAX_OPEN + MAX_SETTLED + 4).to_string());
}

#[test]
fn an_unknown_version_is_refused_not_repaired() {
    let mut value = Document::default().encode();
    value["version"] = json!(2);
    assert_eq!(
        Document::decode(&value).unwrap_err().code,
        "SQUAD_DIGEST_OWNER_INVALID"
    );
}
