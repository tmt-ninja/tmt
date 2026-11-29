//! A typed wake line whose recipient's prompt hook hands the checklist over (#6985).
use super::digest::{checklist_row, claim_at_stop, policy, request, start};
use super::support::{Fixture, service};
use crate::digest::{
    PromptBudget, claim_for_prompt, confirm_prompt_handoff, prompt_handoff, wake_checklist,
    wake_line,
};
/// Claude Code's bound; the bound is the driver's, and these tests only need one.
const PROMPT_DIGEST_CHARS: PromptBudget = PromptBudget::Chars(9_000);

use tmt_core::request::digest::{DeliveryPolicy, DigestCarry, DigestChecklist, DigestState};

/// A seat with a Digest that is due, on the wall clock the delivery path reads.
fn due() -> (Fixture, String, String, String) {
    let (mut f, target, owner, sender) = start();
    f.set_now(crate::request_runtime::wall_time_ms());
    service(&mut f)
        .write_digest(policy(
            &target,
            &owner,
            1,
            tmt_core::limits::MAX_JS_SAFE_INTEGER,
        ))
        .unwrap();
    (f, target, owner, sender)
}

fn held(f: &mut Fixture, target: &str, sender: &str, id: &str, size: usize) {
    let mut prepared = request(target, Some(sender), id);
    prepared.message = format!("{id} {}", "x".repeat(size));
    prepared.expires_at_ms = crate::request_runtime::wall_time_ms() + 3_600_000;
    service(f)
        .prepare_delivery(
            prepared,
            format!("attempt-{id}"),
            7,
            DeliveryPolicy::default(),
            None,
        )
        .unwrap();
}

/// Claims what a prompt hook can carry, types its wake line and settles it delivered.
fn type_wake_line(f: &mut Fixture, target: &str) -> (DigestChecklist, String) {
    service(f).make_digest_due(target).unwrap();
    let (batch, line) = claim_for_prompt(&mut f.storage, target, PROMPT_DIGEST_CHARS)
        .unwrap()
        .expect("a held item fits a prompt hook");
    assert!(
        service(f)
            .settle_digest_handoff(
                target,
                &batch.id,
                &batch.attempt_token,
                DigestState::Delivered,
                DigestCarry::WakeLine,
            )
            .unwrap()
    );
    (batch, line)
}

#[test]
fn a_wake_line_names_its_checklist_and_nothing_else_does() {
    let id = tmt_core::operation::new_operation_id();
    let batch = DigestChecklist {
        id: id.clone(),
        identity_id: "seat".into(),
        attempt_token: "token".into(),
        through_sequence: 1,
        state: DigestState::Delivered,
        created_at_ms: 1,
        projection: tmt_core::request::digest::DigestProjection::Full,
    };
    let line = wake_line(&batch, 2);
    assert_eq!(line, format!("▚ TMT Digest · 2 items waiting · {id}"));
    assert_eq!(wake_checklist(&line), Some(id.as_str()));
    assert_eq!(
        wake_checklist(&wake_line(&batch, 1)),
        Some(id.as_str()),
        "{}",
        wake_line(&batch, 1)
    );
    for other in [
        format!("▚ TMT Digest · 0 items waiting · {id}"),
        format!("▚ TMT Digest · 2 items waiting · {id} and more"),
        format!("please read ▚ TMT Digest · 2 items waiting · {id}"),
        "▚ TMT Digest · 2 items waiting · not-an-id".to_owned(),
        "an ordinary prompt".to_owned(),
    ] {
        assert_eq!(wake_checklist(&other), None, "{other}");
    }
}

/// Only the recipient's own hook expands its line, once; a typed copy elsewhere names nothing.
#[test]
fn a_wake_line_hands_its_checklist_to_its_own_recipient_once() {
    let (mut f, target, owner, sender) = due();
    held(&mut f, &target, &sender, "req-first", 100);
    held(&mut f, &target, &sender, "req-second", 100);
    let (batch, line) = type_wake_line(&mut f, &target);
    assert_eq!(line, wake_line(&batch, 2));
    // Typing the line settles it delivered but confirms nothing: no checklist text was typed.
    assert_eq!(checklist_row(&f, &batch.id), ("delivered".into(), false));

    for seat in [&owner, &sender] {
        assert!(
            prompt_handoff(&mut f.storage, seat, &line, PROMPT_DIGEST_CHARS)
                .unwrap()
                .is_none(),
            "another seat's copy of the line pulls nothing"
        );
    }
    assert!(
        prompt_handoff(
            &mut f.storage,
            &target,
            "an ordinary prompt",
            PROMPT_DIGEST_CHARS
        )
        .unwrap()
        .is_none()
    );
    let (handed, text) = prompt_handoff(&mut f.storage, &target, &line, PROMPT_DIGEST_CHARS)
        .unwrap()
        .expect("the recipient's own hook hands its checklist over");
    assert_eq!(handed.id, batch.id);
    assert!(
        text.contains("req-first") && text.contains("req-second"),
        "{text}"
    );
    assert!(text.chars().count() <= 9_000);

    assert!(confirm_prompt_handoff(&mut f.storage, &handed).unwrap());
    assert_eq!(checklist_row(&f, &batch.id), ("delivered".into(), true));
    assert!(
        prompt_handoff(&mut f.storage, &target, &line, PROMPT_DIGEST_CHARS)
            .unwrap()
            .is_none(),
        "a repeated line hands nothing over again"
    );
    assert!(!confirm_prompt_handoff(&mut f.storage, &handed).unwrap());
    assert!(
        claim_at_stop(&mut f, &target).is_none(),
        "a handed-over checklist is not offered again"
    );
    f.storage.close().unwrap();
}

/// A hook that never ran or never claimed leaves the checklist unconfirmed: the next turn
/// boundary offers its items again, and the stale line then names nothing.
#[test]
fn a_wake_line_no_hook_expanded_is_offered_again_at_the_next_stop() {
    let (mut f, target, _, sender) = due();
    held(&mut f, &target, &sender, "req-first", 100);
    held(&mut f, &target, &sender, "req-second", 100);
    let (_, line) = type_wake_line(&mut f, &target);

    let offered = claim_at_stop(&mut f, &target).expect("the items are offered again");
    let (items, count) = service(&mut f)
        .digest_checklist_items(&target, Some(&offered.id), 0, 128)
        .unwrap();
    assert_eq!(count, 2);
    assert_eq!(
        items
            .iter()
            .map(|i| i.request_id.as_str())
            .collect::<Vec<_>>(),
        ["req-first", "req-second"]
    );
    assert!(
        prompt_handoff(&mut f.storage, &target, &line, PROMPT_DIGEST_CHARS)
            .unwrap()
            .is_none(),
        "a late line cannot hand the items over a second time"
    );
    f.storage.close().unwrap();
}

/// The claim behind a wake line stays within what a prompt hook keeps whole; the rest waits.
#[test]
fn a_wake_line_claim_fits_the_prompt_hook_bound() {
    let (mut f, target, _, sender) = due();
    // Three 4,000-character requests: two fit the bound, the third waits.
    let held_count = 3;
    for n in 0..held_count {
        held(&mut f, &target, &sender, &format!("req-bound-{n}"), 4_000);
    }
    let (batch, _) = type_wake_line(&mut f, &target);
    let (_, claimed) = service(&mut f)
        .digest_checklist_items(&target, Some(&batch.id), 0, 128)
        .unwrap();
    let (_, text) = prompt_handoff(
        &mut f.storage,
        &target,
        &wake_line(&batch, claimed as usize),
        PROMPT_DIGEST_CHARS,
    )
    .unwrap()
    .expect("the bounded claim is handed over");
    assert!(
        text.chars().count() <= 9_000,
        "{} chars",
        text.chars().count()
    );
    assert_eq!(claimed, 2, "{claimed} of {held_count} items");
    f.storage.close().unwrap();
}

/// Each provider's bound stays under what its hook keeps whole; a checklist over the
/// reading hook's bound is never handed over cut, it waits for the next boundary.
#[test]
fn a_prompt_hook_hands_over_only_what_its_provider_keeps_whole() {
    let registry = crate::runtime::RuntimeRegistry::first_party();
    let bound = |name: &str| {
        registry
            .lifecycle(&tmt_core::binding::session::HarnessId::new(name).unwrap())
            .and_then(|driver| driver.prompt_budget())
    };
    assert_eq!(bound("claude"), Some(PromptBudget::Chars(9_000)));
    assert_eq!(bound("codex"), Some(PromptBudget::Tokens(2_000)));

    let (mut f, target, _, sender) = due();
    for n in 0..2 {
        held(&mut f, &target, &sender, &format!("req-wide-{n}"), 3_000);
    }
    let (batch, line) = type_wake_line(&mut f, &target);
    assert!(
        prompt_handoff(&mut f.storage, &target, &line, PromptBudget::Chars(4_000))
            .unwrap()
            .is_none()
    );
    assert_eq!(checklist_row(&f, &batch.id), ("delivered".into(), false));
    assert!(claim_at_stop(&mut f, &target).is_some(), "offered again");
    f.storage.close().unwrap();
}

/// Codex limits tokens, not characters: a CJK-heavy checklist that fits Claude's character
/// bound is claimed for Codex only up to the conservative token estimate (#6985).
#[test]
fn a_cjk_checklist_fits_the_codex_token_estimate() {
    use crate::digest::PromptBudget;
    let codex = PromptBudget::Tokens(2_000);
    // Each CJK character counts as a token; ASCII as one per three characters.
    assert_eq!(codex.measure("審查合併"), 4);
    assert_eq!(codex.measure("abcdefg"), 3);
    assert_eq!(codex.measure("審查 ok"), 3);

    let (mut f, target, _, sender) = due();
    for n in 0..3 {
        let mut prepared = request(&target, Some(&sender), &format!("req-cjk-{n}"));
        prepared.message = "請審查這個變更並回報結果。".repeat(60); // 780 CJK characters
        prepared.expires_at_ms = crate::request_runtime::wall_time_ms() + 3_600_000;
        service(&mut f)
            .prepare_delivery(
                prepared,
                format!("attempt-cjk-{n}"),
                7,
                DeliveryPolicy::default(),
                None,
            )
            .unwrap();
    }
    service(&mut f).make_digest_due(&target).unwrap();
    let (batch, _) = claim_for_prompt(&mut f.storage, &target, codex)
        .unwrap()
        .expect("one CJK item fits");
    let (_, claimed) = service(&mut f)
        .digest_checklist_items(&target, Some(&batch.id), 0, 128)
        .unwrap();
    let text = crate::digest::text(&mut f.storage, &batch).unwrap();
    // Three such items stay under 4,000 characters, so a character bound would have taken
    // all three; the token estimate stops before 2,000 would be passed.
    assert!(
        text.chars().count() * 3 / 2 < 4_000,
        "{} chars",
        text.chars().count()
    );
    assert!(
        codex.measure(&text) <= 2_000,
        "{} tokens",
        codex.measure(&text)
    );
    assert_eq!(claimed, 2, "{} of 3 items", claimed);
    f.storage.close().unwrap();
}

/// A provider can submit the typed line before the paste settles: the hook still hands the
/// still-claimed checklist over, and the later settlement keeps it confirmed (#6985).
#[test]
fn a_wake_line_submitted_before_its_paste_settles_is_handed_over() {
    let (mut f, target, _, sender) = due();
    held(&mut f, &target, &sender, "req-early", 100);
    service(&mut f).make_digest_due(&target).unwrap();
    let (batch, line) = claim_for_prompt(&mut f.storage, &target, PROMPT_DIGEST_CHARS)
        .unwrap()
        .expect("a held item fits a prompt hook");
    assert_eq!(checklist_row(&f, &batch.id), ("claimed".into(), false));
    let (handed, text) = prompt_handoff(&mut f.storage, &target, &line, PROMPT_DIGEST_CHARS)
        .unwrap()
        .expect("the claimed checklist is handed over");
    assert!(text.contains("req-early"), "{text}");
    assert!(confirm_prompt_handoff(&mut f.storage, &handed).unwrap());
    assert!(
        service(&mut f)
            .settle_digest_handoff(
                &target,
                &batch.id,
                &batch.attempt_token,
                DigestState::Delivered,
                DigestCarry::WakeLine,
            )
            .unwrap()
    );
    assert_eq!(checklist_row(&f, &batch.id), ("delivered".into(), true));
    assert!(
        claim_at_stop(&mut f, &target).is_none(),
        "nothing offered twice"
    );
    f.storage.close().unwrap();
}

/// The hook may hand a still-claimed checklist over before the paste reports failure or an
/// uncertain outcome. Its items reached the model, so they stay confirmed and are never
/// offered or typed again (#6985).
#[test]
fn a_handed_over_checklist_stays_confirmed_when_its_paste_then_fails() {
    for outcome in [DigestState::Unsent, DigestState::Uncertain] {
        let (mut f, target, _, sender) = due();
        held(&mut f, &target, &sender, "req-handed", 100);
        service(&mut f).make_digest_due(&target).unwrap();
        let (batch, line) = claim_for_prompt(&mut f.storage, &target, PROMPT_DIGEST_CHARS)
            .unwrap()
            .expect("a held item fits a prompt hook");
        let (handed, _) = prompt_handoff(&mut f.storage, &target, &line, PROMPT_DIGEST_CHARS)
            .unwrap()
            .expect("the claimed checklist is handed over");
        assert!(confirm_prompt_handoff(&mut f.storage, &handed).unwrap());
        service(&mut f)
            .settle_digest_handoff(
                &target,
                &batch.id,
                &batch.attempt_token,
                outcome,
                DigestCarry::WakeLine,
            )
            .unwrap();
        let (state, confirmed) = checklist_row(&f, &batch.id);
        assert!(confirmed, "{outcome:?}: still confirmed");
        assert_eq!(state, outcome.as_str(), "{outcome:?}");
        let (items, _) = service(&mut f)
            .digest_checklist_items(&target, Some(&batch.id), 0, 128)
            .unwrap();
        assert_eq!(
            items
                .iter()
                .map(|i| i.request_id.as_str())
                .collect::<Vec<_>>(),
            ["req-handed"],
            "{outcome:?}: the item stays with the handed-over checklist"
        );
        assert!(
            claim_at_stop(&mut f, &target).is_none(),
            "{outcome:?}: not offered again at the next Stop"
        );
        assert!(
            claim_for_prompt(&mut f.storage, &target, PROMPT_DIGEST_CHARS)
                .unwrap()
                .is_none(),
            "{outcome:?}: not typed again at the next idle opportunity"
        );
        f.storage.close().unwrap();
    }
}
