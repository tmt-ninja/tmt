//! Closed owner-browser metadata commands. They use the existing structured publisher and
//! save operation/status lifetime; they grant no link editor or commenter content authority.
use super::{
    StructuredAction,
    save::{Prepared, SourceOpener},
};
use crate::decoder::StructuredKind;
use serde_json::Value;

/// A prepared metadata edit and what its commit must do afterwards.
pub struct PreparedEdit {
    pub prepared: Prepared,
    /// A Remove template: the template it removes, whose default returns to starter only once the
    /// clear commits (`Removal::reset_default`), as `template remove` does.
    pub removes: Option<Removal>,
}

/// The template a Remove template takes away, and the data root whose settings name the default.
pub struct Removal {
    root: std::path::PathBuf,
    template: crate::template_catalog::User,
}
impl Removal {
    /// After the clear committed: a default that names the removed template returns to starter. A
    /// default changed meanwhile to another template stays.
    pub fn reset_default(&self) -> crate::Result<()> {
        let settings = crate::settings::read_or_default(&self.root);
        if crate::template_catalog::is_default(settings.default_template(), &self.template) {
            crate::settings::set_default_template(&self.root, None)?;
        }
        Ok(())
    }
}

pub struct MetadataEdit {
    pub page: String,
    pub operation_id: String,
    pub expected_revision: String,
    pub action: String,
    pub body: Value,
}

/// Reject unknown actions and excess fields before opening a native source.
pub fn validate(action: &str, body: &Value) -> crate::Result<Option<StructuredKind>> {
    let invalid = || super::Fault::Invalid;
    match action {
        "html.checkbox" => {
            crate::closed::keys(body, &["input", "checked"], &[]).map_err(|_| invalid())?;
            if !body["input"]
                .as_u64()
                .is_some_and(|input| input < (crate::decoder::BASELINE_BYTES as u64 / 6))
                || !body["checked"].is_boolean()
            {
                return Err(invalid().into());
            }
            Ok(None)
        }
        "page.convert" | "page.revert" => {
            crate::closed::keys(body, &[], &[]).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::Conversion))
        }
        "page.state" => {
            crate::page_state::validate_action(action, body).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::PageState))
        }
        "page.title" => {
            crate::page_state::validate_title(action, body).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::Title))
        }
        "page.icon" => {
            crate::page_state::validate_icon(action, body).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::Icon))
        }
        "page.resource" => {
            crate::resources::validate_action(body).map_err(super::Fault::from)?;
            Ok(Some(StructuredKind::Resources))
        }
        "page.set" => {
            // An agent's own page is bound by the owner's CLI and agent-page sync (#7522), never by
            // a browser.
            if body.get("agent").is_some() {
                return Err(invalid().into());
            }
            let mut checked = body.clone();
            if let Some(owner) = body.get("owner") {
                if !owner.is_null() && !owner.as_str().is_some_and(valid_selector) {
                    return Err(invalid().into());
                }
                checked["owner"] = Value::Null;
            }
            crate::page_state::validate_work_edit(&checked).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::WorkFields))
        }
        "creator.set" => {
            crate::question_registry::validate_creator_selection(body).map_err(|_| invalid())?;
            // A browser never chooses the editor's machine attribution.
            if body.get("machineId").is_some() {
                return Err(invalid().into());
            }
            Ok(Some(StructuredKind::Creator))
        }
        // Save as template and Remove template (#5077): the serve admits the name and the page
        // with the rules `template save` and `template remove` use (`prepare`).
        "template.set" => {
            crate::closed::keys(body, &["name"], &["description"]).map_err(|_| invalid())?;
            if !body["name"].is_string()
                || body
                    .get("description")
                    .is_some_and(|value| !value.is_string())
            {
                return Err(invalid().into());
            }
            Ok(Some(StructuredKind::Template))
        }
        "template.clear" => {
            crate::closed::keys(body, &[], &[]).map_err(|_| invalid())?;
            Ok(Some(StructuredKind::Template))
        }
        "question.handle" | "question.reopen" => {
            crate::closed::keys(body, &["id"], &[]).map_err(|_| invalid())?;
            if !body["id"]
                .as_str()
                .is_some_and(crate::page_check::valid_question_id)
            {
                return Err(invalid().into());
            }
            Ok(Some(StructuredKind::Questions))
        }
        "question.agent" => {
            // A browser names the recipient with a `selector` and never supplies a label; the
            // serve resolves it (`prepare`). No `selector` follows the page's creator again.
            crate::closed::keys(body, &["id"], &["selector"]).map_err(|_| invalid())?;
            if !body["id"]
                .as_str()
                .is_some_and(crate::page_check::valid_question_id)
                || body
                    .get("selector")
                    .is_some_and(|selector| !selector.as_str().is_some_and(valid_selector))
            {
                return Err(invalid().into());
            }
            Ok(Some(StructuredKind::Questions))
        }
        _ => Err(invalid().into()),
    }
}

/// A name or canonical ID a browser selects an identity by: at most 256 bytes, no control
/// character, no surrounding whitespace. The one grammar of `creator.set` and `question.agent`.
pub fn valid_selector(selector: &str) -> bool {
    !selector.is_empty()
        && selector.len() <= 256
        && selector.trim() == selector
        && !selector.chars().any(char::is_control)
}

/// The registry's own body for a validated `question.agent`: the selector resolved to the
/// identity the owner's directory knows (`COLAB_IDENTITY_UNKNOWN` / `COLAB_IDENTITY_UNVERIFIED`
/// otherwise), never a label the browser sent.
fn resolve_question_agent(body: &Value) -> crate::Result<Value> {
    resolve_question_agent_with(body, crate::core::identity_lookup)
}
fn resolve_question_agent_with(
    body: &Value,
    lookup: impl Fn(&str) -> crate::core::IdentityLookup,
) -> crate::Result<Value> {
    let mut resolved = serde_json::json!({"id": body["id"]});
    if let Some(selector) = body.get("selector").and_then(Value::as_str) {
        resolved["agent"] =
            crate::edit_request::metadata::resolve_selection(lookup(selector))?["agent"].clone();
    }
    Ok(resolved)
}

pub fn prepare(
    open: &SourceOpener,
    edit: &MetadataEdit,
    clock: &dyn Fn() -> crate::Result<u64>,
) -> crate::Result<PreparedEdit> {
    let Some(kind) = validate(&edit.action, &edit.body)? else {
        return prepare_checkbox(open, edit, clock);
    };
    let body = if edit.action == "question.agent" {
        resolve_question_agent(&edit.body)?
    } else if edit.action == "page.set" {
        let mut body = edit.body.clone();
        if let Some(selector) = edit.body.get("owner").and_then(Value::as_str) {
            body["owner"] = crate::edit_request::metadata::resolve_selection(
                crate::core::identity_lookup(selector),
            )?["agent"]
                .clone();
        }
        body
    } else {
        edit.body.clone()
    };
    let mut source = open()?;
    // A team has one Work page (#7314).
    if edit.action == "page.set"
        && let Some(team) = body.get("team").and_then(Value::as_str)
    {
        crate::work_admission::admit_team(
            &source.layout,
            &source.store,
            &source.keyring,
            &mut source.decoder,
            &edit.page,
            team,
        )?;
    }
    let mut removed = None;
    let body = match edit.action.as_str() {
        "page.convert" => serde_json::json!({"convertedAt": clock()?}),
        "template.set" | "template.clear" => {
            use crate::template_catalog;
            let catalog = template_catalog::catalog(
                &source.layout,
                &source.store,
                &source.keyring,
                &mut source.decoder,
            )?;
            if edit.action == "template.clear" {
                removed = Some(template_catalog::removable(&catalog, &edit.page)?);
                body
            } else {
                let content = template_catalog::read_page(
                    &source.store,
                    &source.keyring,
                    &mut source.decoder,
                    &edit.page,
                )?;
                template_catalog::admit_save(
                    &catalog,
                    &edit.page,
                    body["name"].as_str().unwrap_or_default(),
                    body.get("description").and_then(Value::as_str),
                    &content,
                )?
            }
        }
        _ => body,
    };
    let prepared = super::prepare_structured_publication(
        &source.store,
        &source.keyring,
        &edit.page,
        StructuredAction {
            kind,
            action: &edit.action,
            body: &body,
            expected_revision: Some(&edit.expected_revision),
            display_agent: None,
            operation_id: Some(&edit.operation_id),
        },
        &mut source.decoder,
        clock,
    )?;
    Ok(PreparedEdit {
        prepared: super::save::structured(&source, &edit.page, &edit.operation_id, prepared)?,
        removes: removed.map(|template| Removal {
            root: source.root.clone(),
            template,
        }),
    })
}

/// Set the one checkbox in the source the owner saw. A stale operation is never rebased.
fn prepare_checkbox(
    open: &SourceOpener,
    edit: &MetadataEdit,
    clock: &dyn Fn() -> crate::Result<u64>,
) -> crate::Result<PreparedEdit> {
    let mut source = open()?;
    let (current, base) = super::read_for_patch(
        &source.store,
        &source.keyring,
        &edit.page,
        &mut source.decoder,
    )?;
    if current.revision != edit.expected_revision {
        return Err(super::Fault::StaleBase.into());
    }
    let input = edit.body["input"].as_u64().ok_or(super::Fault::Invalid)? as usize;
    let checked = edit.body["checked"]
        .as_bool()
        .ok_or(super::Fault::Invalid)?;
    let next = crate::page_check::set_checkbox(&current.source, input, checked)
        .ok_or(super::Fault::Invalid)?;
    let prepared = super::prepare_publication_with_clock(
        &source.store,
        &source.keyring,
        &edit.page,
        crate::decoder::ContentEdit {
            source: &next,
            publisher_agent: None,
            layout: None,
            attachments: None,
        },
        super::PublishOptions {
            expected_revision: Some(&edit.expected_revision),
            operation_id: Some(&edit.operation_id),
            base: Some(&base),
            ..Default::default()
        },
        &mut source.decoder,
        clock,
    )?;
    let super::PublicationPreparation::Write(frozen) = prepared else {
        return Err(super::Fault::Invalid.into());
    };
    Ok(PreparedEdit {
        prepared: Prepared::Write(frozen),
        removes: None,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    #[test]
    fn a_checkbox_frame_names_one_input_and_cannot_supply_source() {
        assert!(validate("html.checkbox", &json!({"input":0,"checked":true})).is_ok());
        for body in [
            json!({"input":0,"checked":true,"source":"<input>"}),
            json!({"input":-1,"checked":true}),
            json!({"input":0,"checked":1}),
            json!({"input":u64::MAX,"checked":false}),
        ] {
            assert!(validate("html.checkbox", &body).is_err(), "{body}");
        }
    }

    #[test]
    fn browser_metadata_is_closed_and_cannot_register_or_forge_attribution() {
        let id = "10000000-0000-4000-8000-000000000001";
        for action in ["page.convert", "page.revert"] {
            assert!(validate(action, &json!({})).is_ok());
            assert!(validate(action, &json!({"convertedAt":1})).is_err());
        }
        for action in ["question.handle", "question.reopen"] {
            assert!(validate(action, &json!({"id":id})).is_ok());
            for body in [
                json!({"id":id,"task":"T-1"}),
                json!({"id":"bad"}),
                json!({"id":id,"attribution":{}}),
            ] {
                assert!(validate(action, &body).is_err());
            }
        }
        let body = json!({"agent":{"id":id,"name":"A creator"}});
        assert!(validate("creator.set", &body).is_ok());
        assert!(
            validate(
                "creator.set",
                &json!({"agent":body["agent"],"machineId":id})
            )
            .is_err()
        );
        for action in [
            "question.add",
            "task.add",
            "creator.clear",
            "question.answered",
        ] {
            assert!(validate(action, &body).is_err());
        }
    }

    #[test]
    fn question_agent_names_a_recipient_by_selector_and_never_carries_a_label() {
        let id = "10000000-0000-4000-8000-000000000001";
        let agent = "30000000-0000-4000-8000-000000000001";
        for body in [
            json!({"id":id}),
            json!({"id":id,"selector":"reviewer"}),
            json!({"id":id,"selector":agent}),
        ] {
            assert!(validate("question.agent", &body).is_ok(), "{body}");
        }
        for body in [
            json!({"selector":"reviewer"}),
            json!({"id":"bad","selector":"reviewer"}),
            json!({"id":id,"selector":""}),
            json!({"id":id,"selector":" reviewer"}),
            json!({"id":id,"selector":"a\nb"}),
            json!({"id":id,"selector":"x".repeat(257)}),
            json!({"id":id,"selector":7}),
            json!({"id":id,"selector":null}),
            // The browser never sends a label or a registration.
            json!({"id":id,"agent":{"id":agent,"name":"A creator"}}),
            json!({"id":id,"selector":"reviewer","title":"New"}),
            json!({"id":id,"selector":"reviewer","group":id}),
        ] {
            assert!(validate("question.agent", &body).is_err(), "{body}");
        }
    }

    #[test]
    fn the_serve_resolves_the_selector_and_only_the_resolved_identity_enters_the_body() {
        use crate::core::{CallerSnapshot, IdentityLookup};
        let id = "10000000-0000-4000-8000-000000000001";
        let agent = "30000000-0000-4000-8000-000000000001";
        let found = |_: &str| {
            IdentityLookup::Found(CallerSnapshot {
                agent_id: Some(agent.into()),
                name: "reviewer".into(),
            })
        };
        assert_eq!(
            resolve_question_agent_with(&json!({"id":id,"selector":"rev"}), found).unwrap(),
            json!({"id":id,"agent":{"id":agent,"name":"reviewer"}})
        );
        // No selector follows the page's creator again, with no lookup at all.
        assert_eq!(
            resolve_question_agent_with(&json!({"id":id}), |_| unreachable!("no lookup")).unwrap(),
            json!({"id":id})
        );
        for (lookup, code) in [
            (IdentityLookup::NotFound, "COLAB_IDENTITY_UNKNOWN"),
            (IdentityLookup::Unavailable, "COLAB_IDENTITY_UNVERIFIED"),
            (
                // A reply that names no ID binds nothing.
                IdentityLookup::Found(CallerSnapshot {
                    agent_id: None,
                    name: "reviewer".into(),
                }),
                "COLAB_IDENTITY_UNVERIFIED",
            ),
        ] {
            let lookup = std::cell::Cell::new(Some(lookup));
            let error = resolve_question_agent_with(&json!({"id":id,"selector":"rev"}), |_| {
                lookup.take().unwrap()
            })
            .unwrap_err();
            let refused = error
                .downcast_ref::<crate::edit_request::metadata::IdentityRefused>()
                .expect("an identity refusal");
            assert_eq!(refused.0, code);
        }
    }
}
