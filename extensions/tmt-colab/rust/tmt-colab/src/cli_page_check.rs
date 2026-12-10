//! `tmt colab page check`, and the warnings `page create` and `page patch` print from the same
//! check. The rules live in `tmt_colab::page_check`; this is the command's adaptation to it.

use std::{
    io::Write,
    path::PathBuf,
    time::{Duration, Instant},
};

use clap::{Arg, ArgAction, ArgMatches, Command};
use serde_json::{Value, json};
use tmt_cli_style::{CommandSpec, Example, OutputModes};
use tmt_colab::{
    Result,
    decoder::Decoder,
    keyring::Keyring,
    limits::{
        ATTACHMENT_REFS, DATA_IMAGE_BYTES, DATA_IMAGES_TOTAL_BYTES, GROUP_LABEL_POINTS,
        GROUP_QUESTIONS, PAGE_DEPTH, QUESTION_AGENT_POINTS, QUESTION_CHOICE_DESCRIPTION_POINTS,
        QUESTION_CHOICE_POINTS, QUESTION_CHOICES, QUESTION_DESCRIPTION_POINTS, QUESTION_PAGE,
        QUESTION_TITLE_POINTS, READING_PAGE, REVIEW_PAGE,
    },
    page_check::{self, Finding, Hint, Report},
    store::Store,
};

use crate::cli_management::{ManagementFault, fail};

const CHECK: CommandSpec = CommandSpec {
    name: "check",
    summary: "Check page markup before publishing",
    examples: &[Example {
        command: "tmt colab page check page.html --json",
        note: "Report ignored question blocks and other markup problems with a line and a reason code",
    }],
    outputs: OutputModes::HumanAndJson,
    details: "Reads one file (or - for bounded UTF-8 stdin). Ordinary markup and built-in design components are checked offline. Space design components need a running owner serve; a hint names a skipped check. Reports every block the browser ignores (question blocks, with a reason code and line), data: images that make the page heavy and colab-attachment: references that cannot show. Exits 1 when it finds anything. With --page, references are resolved against current document attachments and authored questions are compared with the page registry and creator. Registry mismatches always refuse publication; --strict applies to ordinary markup findings. page create and page patch print ordinary markup findings as warnings; registry findings have blocking severity. Hints are advice that blocks nothing: they come in a separate hints array ({code, message}), never refuse under --strict and never change the exit code; page check and page create show them.",
};

/// Where `page check` and its siblings look for the attachments a reference names.
pub enum Attachments<'a> {
    /// Check the reference grammar and count only.
    Unchecked,
    /// A page being created has no attachments yet: every reference is unresolved.
    NewPage,
    /// Resolve against this page's current document attachments.
    Page {
        store: &'a Store,
        key: &'a Keyring,
        page: &'a str,
        decoder: &'a mut Decoder,
    },
}

pub fn command() -> Command {
    tmt_cli_style::command(&CHECK)
        .arg(
            Arg::new("file")
                .required(true)
                .index(1)
                .value_name("file|-")
                .value_parser(clap::value_parser!(PathBuf))
                .help("Page source to check"),
        )
        .arg(crate::cli_grammar::page_option().help(
            "Compare questions with this page registry and resolve its attachment references",
        ))
}

/// `--strict` on create and write: refuse, before anything is committed, when the check finds
/// anything.
pub fn strict() -> Arg {
    Arg::new("strict")
        .long("strict")
        .action(ArgAction::SetTrue)
        .help("Refuse to publish when the page markup check finds a problem")
}

fn kib(bytes: usize) -> usize {
    bytes / 1024
}

/// The sentence for one reason code. The code is the stable part; this wording may improve.
fn message(code: &str, tag: &str) -> String {
    if let Some(message) = tmt_colab::blocks::diagram::message(code, None) {
        return message;
    }
    if let Some(text) = tmt_colab::page_check::design_message(code, tag) {
        return text;
    }
    if let Some(reason) = tmt_colab::question_registry::reason(code) {
        return reason.into();
    }
    match code {
        "multiple-ds-pins" => "The page names more than one design system.".into(),
        "page-too-deep" => format!(
            "The page nests deeper than {PAGE_DEPTH} elements, where a browser stops nesting; nothing after this element was checked."
        ),
        "question-page-limit" => format!(
            "More than {QUESTION_PAGE} questions on the page: the browser shows none of them. Keep at most {QUESTION_PAGE}."
        ),
        "thread-ref-invalid" => "Use exactly data-writer and data-thread with canonical UUIDv4 values from threads --json.".into(),
        "question-id-invalid" => "data-id must be a lowercase UUID such as 10000000-0000-4000-8000-000000000001; this question is ignored.".into(),
        "question-id-duplicate" => "Another question or group uses the same data-id, so every holder is ignored. Give each its own UUID.".into(),
        "question-nested" => "A question inside another question is ignored. Put it beside the outer one.".into(),
        "question-heading-missing" => "No direct child has data-question to hold the question text, so this question is ignored.".into(),
        "question-heading-multiple" => "More than one direct child has data-question. Keep exactly one.".into(),
        "question-title-empty" => "The data-question text is empty.".into(),
        "question-title-too-long" => format!("The data-question text is over {QUESTION_TITLE_POINTS} characters."),
        "question-title-control" => "The data-question text contains a control character.".into(),
        "question-kind-invalid" => "data-kind must be single, multiple, short or long.".into(),
        "question-choices-too-many" => format!("More than {QUESTION_CHOICES} data-choice children."),
        "question-choice-empty" => "A data-choice is empty.".into(),
        "question-choice-too-long" => format!("A data-choice is over {QUESTION_CHOICE_POINTS} characters."),
        "question-choice-control" => "A data-choice contains a control character.".into(),
        "question-choice-description-invalid" => format!("A choice description must be one immediate span[data-choice-description], with non-empty plain text of at most {QUESTION_CHOICE_DESCRIPTION_POINTS} code points and no control characters. The description is dropped; the choice label is unchanged."),
        "question-description-invalid" => format!("A question description must be one immediate p[data-question-description], with non-empty plain text of at most {QUESTION_DESCRIPTION_POINTS} code points and no control characters. The description is dropped; the question is unchanged."),
        "question-description-required" => "A question block with a title needs props.description: the title is the decision in one line, the description is the background and what each choice means. The batch is refused as it is.".into(),
        "question-choice-duplicate" => "Two data-choice texts are the same once whitespace is normalized.".into(),
        "question-choices-missing" => "A single or multiple question needs at least one direct data-choice child.".into(),
        "question-choices-unexpected" => "A short or long question takes no data-choice children.".into(),
        "question-other-unexpected" => "data-other applies only to single and multiple questions.".into(),
        "question-agent-invalid" => format!("data-agent is over {QUESTION_AGENT_POINTS} characters or contains a control character."),
        "question-group-conflict" => "Remove data-group from a question inside tmt-questions. For a separate group, choose a group UUID not used as another element's data-id.".into(),
        "question-group-id-invalid" => "Use a canonical lowercase UUID for data-group.".into(),
        "question-group-limit" => format!("Give at most {GROUP_QUESTIONS} questions the same data-group; split the rest into another group."),
        "question-group-child-invalid" => "A question in a tmt-questions group must be a direct child of it; inside another element it is ignored and never becomes a lone question.".into(),
        "group-id-invalid" => "data-id must be a lowercase UUID; this group and everything in it is ignored.".into(),
        "group-id-duplicate" => "Another group or question uses the same data-id, so every holder is ignored. Give each its own UUID.".into(),
        "group-nested" => "A tmt-questions group inside another group or a question is ignored with everything in it. Put it beside the outer one.".into(),
        "group-title-missing" => "A group needs exactly one direct <p data-title> child; none was found, so the group is ignored.".into(),
        "group-title-multiple" => "A group needs exactly one direct <p data-title> child; more than one was found.".into(),
        "group-title-empty" => "The group's data-title text is empty.".into(),
        "group-title-too-long" => format!("The group's data-title text is over {QUESTION_TITLE_POINTS} characters."),
        "group-title-control" => "The group's data-title text contains a control character.".into(),
        "group-questions-too-many" => format!("More than {GROUP_QUESTIONS} direct tmt-question children; the group is ignored."),
        "group-empty" => "No question of this group is shown, so the group is ignored.".into(),
        "group-label-too-long" => format!("data-label is over {GROUP_LABEL_POINTS} characters; the tab shows Q<n> instead."),
        "group-label-control" => "data-label contains a control character; the tab shows Q<n> instead.".into(),
        "group-form-invalid" | "question-form-invalid" => "data-form has one value, chip (lowercase); the block is shown as the full block.".into(),
        "question-form-member" => "data-form on a question inside a group is ignored; put it on the tmt-questions group.".into(),
        "reading-page-limit" => format!("More than {READING_PAGE} reading anchors: none supplies reading controls. Keep at most {READING_PAGE}."),
        "reading-id-invalid" => "A reading data-id must be a canonical lowercase UUID.".into(),
        "reading-id-duplicate" => "Another reading, review, question or group holds this UUID; use a unique data-id.".into(),
        "reading-nested" => "A reading anchor cannot contain or sit inside another reading, review, question or question group.".into(),
        "reading-heading-missing" => "A reading anchor needs exactly one immediate data-title child.".into(),
        "reading-heading-multiple" => "A reading anchor has more than one immediate data-title child.".into(),
        "reading-title-empty" => "The reading title is empty.".into(),
        "reading-title-too-long" => format!("The reading title is over {QUESTION_TITLE_POINTS} code points."),
        "reading-title-control" => "The reading title contains a control character.".into(),
        "reading-agent-invalid" => format!("The reading data-agent is required, at most {QUESTION_AGENT_POINTS} code points, without control characters."),
        "reading-why-invalid" => format!("The reading data-why is required, at most {QUESTION_TITLE_POINTS} code points, without control characters."),
        "review-page-limit" => format!(
            "More than {REVIEW_PAGE} review sections on the page: the browser shows none of them. Keep at most {REVIEW_PAGE}."
        ),
        "review-id-invalid" => "data-id must be a lowercase UUID such as 10000000-0000-4000-8000-000000000301; this section is ignored.".into(),
        "review-id-duplicate" => "Another section, group or question uses the same data-id, so every holder is ignored. Give each its own UUID.".into(),
        "review-nested" => "A tmt-review inside another section, a question or a group is ignored. Put it beside the outer one.".into(),
        "review-heading-missing" => "No direct child has data-title to hold the section heading, so this section is ignored.".into(),
        "review-heading-multiple" => "More than one direct child has data-title. Keep exactly one.".into(),
        "review-title-empty" => "The section's data-title text is empty.".into(),
        "review-title-too-long" => format!("The section's data-title text is over {QUESTION_TITLE_POINTS} characters."),
        "review-title-control" => "The section's data-title text contains a control character.".into(),
        "review-agent-invalid" => format!("data-agent is over {QUESTION_AGENT_POINTS} characters or contains a control character."),
        "question-marker-misplaced" => "data-question and data-choice count only on direct children of a tmt-question; here the element is plain content.".into(),
        "image-data-oversized" => format!(
            "This data: image is over {} KiB. Attach the file and reference it with colab-attachment: instead.",
            kib(DATA_IMAGE_BYTES)
        ),
        "image-data-total" => format!(
            "The data: images on this page add up to more than {} KiB.",
            kib(DATA_IMAGES_TOTAL_BYTES)
        ),
        "attachment-ref-invalid" => "A colab-attachment: reference is the scheme plus 8 lowercase hex digits or a full attachment ID.".into(),
        "attachment-ref-too-many" => format!(
            "More than {ATTACHMENT_REFS} distinct colab-attachment: references; one render resolves at most {ATTACHMENT_REFS}."
        ),
        "attachment-ref-unresolved" => "No current document attachment of this page matches this reference, so a placeholder shows.".into(),
        "unknown-ui-class" => "A tmt-ui-* class the page frame does not know, so it styles nothing; see tmt colab skill components for the classes the design system documents.".into(),
        "unknown-icon" => "A tmt-icon whose name the page frame does not have, so it draws nothing; name an icon in lowercase kebab-case from the documented set.".into(),
        "attachment-ref-ambiguous" => "This reference matches more than one current document attachment; use the full attachment ID.".into(),
        _ => "See the reason code in the colab-v1 page markup check.".into(),
    }
}

/// The sentence for one hint code. The code is the stable part; this wording may improve. It names
/// the commands, not the templates or styles they list, which are the commands' to say.
fn hint_message(code: &str) -> &'static str {
    match code {
        "block-ops-input" => {
            "This command checks HTML. Apply block operations with tmt colab block batch PAGE --file FILE."
        }
        "list-marker-paragraph" => {
            "A paragraph begins with a list marker. Use a list block with style bullet or number; see tmt colab skill blocks."
        }
        "quote-marker-paragraph" => "Use a quote block for a quoted passage.",
        "divider-marker-paragraph" => "Use a divider block for a horizontal break.",
        "space-design-unchecked" => {
            "Component checks were skipped. Run tmt colab serve and make sure the pinned draft or release is readable."
        }
        "question-description-missing" => {
            "A question on this page has no description. Keep its title to the decision in one line and put the background in one <p data-question-description> child. New questions belong in question blocks (tmt colab skill questions)."
        }
        "block-question-description-missing" => {
            "A question this write touched has no description. Add one with tmt colab block props PAGE BLOCK --set description=TEXT: the title is the decision in one line, the description is the background and what each choice means."
        }
        "prose-question" => {
            "A paragraph or list item on this page ends in a question mark. If it asks the reader to decide, ask it with a tmt-question so the answer reaches you (tmt colab skill questions)."
        }
        "block-prose-question" => {
            "An inserted paragraph or list item ends in a question mark. If it asks the reader to decide, make it a question block so the answer reaches you (tmt colab skill questions)."
        }
        "own-style-only" => {
            "This page styles itself and carries neither the starter nor the design system. Start from a template (tmt colab template ls) or the starter (tmt colab skill page-style), and ask the reader to decide with tmt-question, not in prose (tmt colab skill questions)."
        }
        _ => "See the hint code in the colab-v1 page markup check.",
    }
}

fn hint_json(hint: &Hint) -> Value {
    json!({ "code": hint.code, "message": hint_message(hint.code) })
}

/// The `hints` member of a check or create result: always an array, empty when there is no advice.
/// Hints are separate from findings: they never ignore a block, never make `--strict` refuse and
/// never change an exit code.
pub fn hints_json(hints: &[Hint]) -> Value {
    Value::Array(hints.iter().map(hint_json).collect())
}

/// Hints on stderr in human mode, after the command's own output.
pub fn print_hints(hints: &[Hint]) -> Result<()> {
    for hint in hints {
        let mut err = tmt_cli_style::stream::stderr();
        let terminal = err.terminal();
        tmt_cli_style::message::hint(&mut err, terminal, hint_message(hint.code))?;
    }
    Ok(())
}

fn finding_json(finding: &Finding) -> Value {
    let mut value = json!({
        "code": finding.code,
        "severity": finding.severity.as_str(),
        "element": finding.element,
        "ordinal": finding.ordinal,
        "id": finding.id,
        "line": finding.line,
        "message": message(finding.code, &finding.element),
    });
    if let Some(skipped) = finding.questions_skipped {
        value["questionsSkipped"] = json!(skipped);
    }
    if let Some(fix) = &finding.fix {
        value["fix"] = json!(fix);
    }
    value
}

pub(crate) fn findings_json(findings: &[Finding]) -> Value {
    Value::Array(findings.iter().map(finding_json).collect())
}

fn report_json(report: &Report, bytes: usize) -> Value {
    json!({
        "format": "tmt-colab-page-check",
        "version": 1,
        "ok": report.findings.is_empty(),
        "bytes": bytes,
        "questions": {
            "admitted": report.questions.len(),
            "ignored": report.question_blocks.saturating_sub(report.questions.len()),
        },
        "readings": {
            "admitted": report.readings.len(),
            "ignored": report.reading_blocks.saturating_sub(report.readings.len()),
        },
        "reviews": {
            "admitted": report.reviews.len(),
            "ignored": report.review_blocks.saturating_sub(report.reviews.len()),
        },
        "findings": findings_json(&report.findings),
        "hints": hints_json(&report.hints),
    })
}

fn describe(finding: &Finding) -> String {
    let id = finding
        .id
        .as_deref()
        .map_or_else(String::new, |id| format!(" ({id})"));
    let skipped = finding.questions_skipped.map_or_else(String::new, |count| {
        let plural = if count == 1 { "" } else { "s" };
        format!(" {count} question{plural} skipped with it.")
    });
    let description = format!(
        "{} <{}> #{}{}: {}{}",
        finding.code,
        finding.element,
        finding.ordinal,
        id,
        message(finding.code, &finding.element),
        skipped
    );
    finding.fix.as_ref().map_or(description.clone(), |fix| {
        format!("{description} Fix: {fix}")
    })
}

fn refusal(report: &Report, bytes: usize, what: &str) -> Box<dyn std::error::Error + Send + Sync> {
    let count = report.findings.len();
    let plural = if count == 1 { "" } else { "s" };
    Box::new(ManagementFault {
        code: report
            .findings
            .iter()
            .find(|finding| finding.fix.is_some())
            .map_or("COLAB_PAGE_CHECK", |finding| finding.code),
        message: format!(
            "{what} has {count} markup problem{plural}; the first is on line {}.",
            report.findings[0].line
        ),
        correlation: report_json(report, bytes),
        source: None,
    })
}

/// The check of one source, refused by name when the source is over the page size cap.
pub fn checked(source: &str) -> Result<page_check::Checked<'_>> {
    page_check::Checked::new(source)
        .map_err(|_| fail("COLAB_CAPACITY", "Page source is over the page size cap."))
}

/// Run the check on one source, resolving references as `attachments` says.
pub fn inspect(source: &str, attachments: Attachments<'_>) -> Result<Report> {
    inspect_checked(&checked(source)?, attachments)
}

/// [`inspect`] from a check already made.
fn inspect_checked(
    checked: &page_check::Checked<'_>,
    attachments: Attachments<'_>,
) -> Result<Report> {
    let mut report = checked.report().clone();
    if let Ok(Some(pin)) = page_check::design_pin(checked.source()) {
        let pin = pin.trim();
        let system = pin.split('@').next().unwrap_or_default();
        if !system.is_empty() && system != "tmt-gui" {
            match crate::cli_design::rules_for_pin(pin) {
                Some(bundle) => report.findings.extend(page_check::space_findings(
                    checked.source(),
                    system,
                    &bundle,
                )),
                None => report.hints.push(Hint {
                    code: "space-design-unchecked",
                }),
            }
        }
    }
    let tokens: Vec<String> = report.references.iter().map(|r| r.token.clone()).collect();
    match attachments {
        Attachments::Unchecked => {}
        Attachments::NewPage => report.resolve_references(&vec![0; tokens.len()]),
        Attachments::Page {
            store,
            key,
            page,
            decoder,
        } => {
            if tokens.is_empty() {
                return Ok(report);
            }
            let tokens: Vec<&str> = tokens.iter().map(String::as_str).collect();
            let deadline = Instant::now() + Duration::from_secs(15);
            let matches = tmt_colab::attachments::document_matches(
                store, key, page, &tokens, decoder, deadline,
            )?;
            report.resolve_references(&matches);
        }
    }
    Ok(report)
}

/// The check `page create` and `page patch` run before publishing: under `--strict` any finding
/// refuses the command before anything is committed; otherwise the findings come back to be
/// printed as warnings after the page is published. `page patch` passes the same check on to its
/// write.
pub fn gate(
    checked: &page_check::Checked<'_>,
    args: &ArgMatches,
    attachments: Attachments<'_>,
) -> Result<(Vec<Finding>, Vec<Hint>)> {
    let report = inspect_checked(checked, attachments)?;
    refuse_strict(&report, checked.source(), args)?;
    Ok((
        report.findings,
        report
            .hints
            .into_iter()
            .filter(|hint| hint.code == "space-design-unchecked")
            .collect(),
    ))
}

fn refuse_strict(report: &Report, source: &str, args: &ArgMatches) -> Result<()> {
    if args.get_flag("strict") && !report.findings.is_empty() {
        return Err(refusal(report, source.len(), "The page"));
    }
    Ok(())
}

/// [`gate`], and the hints for a command that shows them (`page create`). Hints never refuse.
pub fn gate_with_hints(
    source: &str,
    args: &ArgMatches,
    attachments: Attachments<'_>,
) -> Result<(Vec<Finding>, Vec<Hint>)> {
    let report = inspect(source, attachments)?;
    refuse_strict(&report, source, args)?;
    Ok((report.findings, report.hints))
}

/// Warnings on stderr in human mode, for a command that already published.
pub fn print_warnings(findings: &[Finding]) -> Result<()> {
    for finding in findings {
        let mut err = tmt_cli_style::stream::stderr();
        let terminal = err.terminal();
        tmt_cli_style::message::warning(
            &mut err,
            terminal,
            &format!("line {}: {}", finding.line, describe(finding)),
            None,
        )?;
    }
    Ok(())
}

/// The `warnings` member of a create or write result: always an array, empty when clean.
pub fn warnings_json(findings: &[Finding]) -> Value {
    findings_json(findings)
}

fn block_batch(source: &str) -> Option<Value> {
    let mut value: Value = serde_json::from_str(source).ok()?;
    if !value.is_array() {
        value = value.get_mut("ops")?.take();
    }
    value
        .as_array()?
        .iter()
        .all(|op| op["op"].is_string())
        .then_some(value)
}

/// Advice for both an explicit check of a block batch and a successful CLI write.
pub(crate) fn block_batch_hints(ops: &Value) -> Vec<Hint> {
    let marked_paragraph = ops.as_array().into_iter().flatten().any(|op| {
        if op["op"] != "insert" || op["type"] != "paragraph" {
            return false;
        }
        let Some((marker, _)) = op["text"].as_str().and_then(|text| text.split_once(' ')) else {
            return false;
        };
        matches!(marker, "-" | "*" | "•")
            || marker.strip_suffix('.').is_some_and(|digits| {
                !digits.is_empty() && digits.bytes().all(|byte| byte.is_ascii_digit())
            })
            || marker.strip_suffix(')').is_some_and(|letter| {
                letter.len() == 1 && letter.as_bytes()[0].is_ascii_alphabetic()
            })
    });
    use tmt_colab::blocks::markdown::paragraph_marker_hint;
    // A paragraph or list item that asks in prose (#7452): advice, the write is kept as it is.
    let prose_question = ops.as_array().into_iter().flatten().any(|op| {
        op["op"] == "insert"
            && matches!(op["type"].as_str(), Some("paragraph" | "list"))
            && op["text"]
                .as_str()
                .is_some_and(tmt_colab::page_check::asks_in_prose)
    });

    let mut hints: Vec<_> = marked_paragraph
        .then_some(Hint {
            code: "list-marker-paragraph",
        })
        .into_iter()
        .collect();
    for op in ops.as_array().into_iter().flatten() {
        if op["op"] != "insert" || op["type"] != "paragraph" || op["markdown"] == true {
            continue;
        }
        let Some(source) = op["text"].as_str() else {
            continue;
        };
        let Some(code) = paragraph_marker_hint(source) else {
            continue;
        };
        if !hints.iter().any(|hint| hint.code == code) {
            hints.push(Hint { code });
        }
    }
    if prose_question {
        hints.push(Hint {
            code: "block-prose-question",
        });
    }
    hints
}

/// What the serve refuses in a block batch that a file shows without the page: a titled question
/// with no description (#7436). `line` is where the op's id is written.
fn block_batch_findings(ops: &Value, source: &str) -> Vec<Finding> {
    let mut questions = 0;
    let mut findings = Vec::new();
    for op in ops.as_array().into_iter().flatten() {
        if op["op"] != "insert" || op["type"] != "question" {
            continue;
        }
        questions += 1;
        if !tmt_colab::blocks::questions::asks_without_description(op) {
            continue;
        }
        let id = op["id"].as_str();
        let line = id
            .and_then(|id| source.find(&format!("\"{id}\"")))
            .map_or(1, |at| source[..at].matches('\n').count() as u64 + 1);
        findings.push(Finding {
            fix: None,
            element: "question".into(),
            ordinal: questions,
            id: id.map(str::to_owned),
            line,
            severity: page_check::Severity::Blocking,
            code: "question-description-required",
            questions_skipped: None,
        });
    }
    findings
}

/// `tmt colab page check`; `store` is the local state, present only when `--page` needs it.
pub fn run(state: Option<(&Store, &Keyring, &str, &mut Decoder)>, args: &ArgMatches) -> Result<()> {
    let file = args.get_one::<PathBuf>("file").expect("required file");
    let source = crate::page_source(file)?;
    let report = match (block_batch(&source), state) {
        (Some(ops), _) => {
            let mut hints = vec![Hint {
                code: "block-ops-input",
            }];
            hints.extend(block_batch_hints(&ops));
            Report {
                findings: block_batch_findings(&ops, &source),
                hints,
                ..Report::default()
            }
        }
        (None, Some((store, key, page, decoder))) => {
            let mut report = inspect(
                &source,
                Attachments::Page {
                    store,
                    key,
                    page,
                    decoder: &mut *decoder,
                },
            )?;
            // Supported writes perform this comparison at their final publication owner. The
            // explicit read-only check performs it here without adding another write preflight.
            if !report.question_sources.is_empty() {
                let metadata = tmt_colab::page::read_metadata(store, key, page, decoder)?;
                let mut meta = json!({});
                if let Some(creator) = &metadata.creator {
                    meta["creator"] = creator.clone();
                }
                if let Some(questions) = &metadata.questions {
                    meta["questions"] = questions.clone();
                }
                if let Some(recipient) = &metadata.creation_recipient {
                    meta["creationRecipient"] = serde_json::to_value(recipient)?;
                }
                if let Some(author) = &metadata.original_author {
                    meta["originalAuthor"] = json!(author);
                }
                let identities = tmt_colab::core::reference_names(
                    &tmt_colab::question_registry::identity_ids(&meta),
                );
                report.check_registry(&meta, page, identities.as_ref());
            }
            report
        }
        (None, None) => inspect(&source, Attachments::Unchecked)?,
    };
    let name = if file.as_os_str() == "-" {
        "stdin".to_owned()
    } else {
        file.display().to_string()
    };
    if args.get_flag("json") {
        if report.findings.is_empty() {
            let mut out = tmt_cli_style::stream::stdout(true);
            writeln!(out, "{}", report_json(&report, source.len()))?;
            return Ok(());
        }
        // The shared failure path prints this report with the error attached.
        return Err(refusal(&report, source.len(), &name));
    }
    let mut out = tmt_cli_style::stream::stdout(false);
    let terminal = out.terminal();
    let ignored = report
        .question_blocks
        .saturating_sub(report.questions.len());
    let mut rows = vec![
        ("file", name.clone()),
        (
            "questions",
            format!("{} shown, {} ignored", report.questions.len(), ignored),
        ),
    ];
    if report.reading_blocks > 0 {
        rows.push((
            "readings",
            format!(
                "{} shown, {} ignored",
                report.readings.len(),
                report.reading_blocks.saturating_sub(report.readings.len())
            ),
        ));
    }
    // Only a page that has sections mentions them, so a page without any reads as before.
    if report.review_blocks > 0 {
        rows.push((
            "reviews",
            format!(
                "{} shown, {} ignored",
                report.reviews.len(),
                report.review_blocks.saturating_sub(report.reviews.len())
            ),
        ));
    }
    let lines: Vec<String> = report
        .findings
        .iter()
        .map(|f| format!("line {}", f.line))
        .collect();
    for (finding, line) in report.findings.iter().zip(&lines) {
        rows.push((line.as_str(), describe(finding)));
    }
    tmt_cli_style::detail::write(&mut out, terminal, "PAGE CHECK", &rows)?;
    print_hints(&report.hints)?;
    if report.findings.is_empty() {
        Ok(())
    } else {
        Err(refusal(&report, source.len(), &name))
    }
}
