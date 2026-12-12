//! All production yrs decoding lives here, reached only by the private child entry.
use super::*;
use crate::edit_scale::content_hunks;
use std::io::{Read, Write};
use yrs::{
    Any, Doc, GetString, Map, MapRef, Out, ReadTxn, Root, StateVector, Text, TextRef, Transact,
    TransactionMut, Update, updates::decoder::Decode,
};

// The only Yjs mutation for conversion lives inside the isolated decoder child.
mod conversion_doc {
    use super::{Any, DecodeFault, Doc, Map, Out, Transact};

    pub(super) fn apply(doc: &Doc, converted_at: u64) -> Result<Vec<u8>, DecodeFault> {
        tmt_colab_model::values::time(converted_at).map_err(|_| DecodeFault::InvalidInput)?;
        let meta = doc.get_or_insert_map("meta");
        let mut txn = doc.transact_mut();
        if let Some(Out::Any(Any::String(layout))) = meta.get(&txn, "layout") {
            let mut legacy = serde_json::json!({"layout": layout.as_ref()});
            if let Some(Out::Any(Any::String(reason))) = meta.get(&txn, "layoutReason") {
                legacy["layoutReason"] = serde_json::json!(reason.as_ref());
            }
            let value =
                Any::from_json(&legacy.to_string()).map_err(|_| DecodeFault::InvalidInput)?;
            meta.insert(&mut txn, "legacyLayout", value);
        }
        meta.remove(&mut txn, "layout");
        meta.remove(&mut txn, "layoutReason");
        meta.insert(&mut txn, "pageType", "blocks");
        meta.insert(&mut txn, "convertedAt", converted_at as f64);
        Ok(txn.encode_update_v1())
    }

    pub(super) fn revert(doc: &Doc) -> Vec<u8> {
        let meta = doc.get_or_insert_map("meta");
        let blocks = doc.get_or_insert_map("blocks");
        let mut txn = doc.transact_mut();
        let keys: Vec<String> = blocks.keys(&txn).map(str::to_owned).collect();
        for key in keys {
            blocks.remove(&mut txn, &key);
        }
        meta.remove(&mut txn, "pageType");
        meta.remove(&mut txn, "convertedAt");
        if let Some(Out::Any(Any::Map(legacy))) = meta.get(&txn, "legacyLayout") {
            for key in ["layout", "layoutReason"] {
                if let Some(Any::String(value)) = legacy.get(key) {
                    meta.insert(&mut txn, key, value.as_ref());
                }
            }
        }
        meta.remove(&mut txn, "legacyLayout");
        txn.encode_update_v1()
    }
}

#[cfg(test)]
mod conversion_tests {
    use super::*;

    #[test]
    fn conversion_is_one_replayable_transaction_preserving_metadata() {
        let converted_at = 123;
        let doc = Doc::with_client_id(923);
        let html = doc.get_or_insert_text("html");
        let meta = doc.get_or_insert_map("meta");
        {
            let mut txn = doc.transact_mut();
            html.insert(&mut txn, 0, "<p>café 🐈</p>\r\n");
            meta.insert(&mut txn, "title", "Planning");
            meta.insert(&mut txn, "layout", "canvas");
            meta.insert(&mut txn, "layoutReason", "A custom frame");
        }
        let before = project(&doc, Namespace::Content).unwrap();
        let initial = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let update = conversion_doc::apply(&doc, converted_at).unwrap();
        let expected =
            crate::conversion::project(&before, &serde_json::json!({"convertedAt":converted_at}))
                .unwrap();
        assert_eq!(project(&doc, Namespace::Content).unwrap(), expected);
        let replica = Doc::new();
        {
            let mut txn = replica.transact_mut();
            txn.apply_update(Update::decode_v1(&initial).unwrap())
                .unwrap();
            txn.apply_update(Update::decode_v1(&update).unwrap())
                .unwrap();
        }
        assert_eq!(project(&replica, Namespace::Content).unwrap(), expected);
        let revert = conversion_doc::revert(&doc);
        let restored = project(&doc, Namespace::Content).unwrap();
        assert_eq!(restored["meta"]["layout"], "canvas");
        assert_eq!(restored["meta"]["layoutReason"], "A custom frame");
        assert!(restored["meta"].get("legacyLayout").is_none());
        replica
            .transact_mut()
            .apply_update(Update::decode_v1(&revert).unwrap())
            .unwrap();
        assert_eq!(project(&replica, Namespace::Content).unwrap(), restored);
    }

    #[test]
    fn revert_clears_live_blocks_and_preserves_exact_legacy_html() {
        let doc = Doc::new();
        let html = doc.get_or_insert_text("html");
        let meta = doc.get_or_insert_map("meta");
        let blocks = doc.get_or_insert_map("blocks");
        {
            let mut txn = doc.transact_mut();
            html.insert(&mut txn, 0, "<p>café 🐈</p>\r\n");
            meta.insert(&mut txn, "title", "Planning");
            meta.insert(&mut txn, "pageType", "blocks");
            meta.insert(&mut txn, "convertedAt", 123.0_f64);
            blocks.insert(&mut txn, "one", "discarded");
            blocks.insert(&mut txn, "two", "discarded");
        }
        let initial = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let update = conversion_doc::revert(&doc);
        let expected = project(&doc, Namespace::Content).unwrap();
        assert_eq!(expected["html"], "<p>café 🐈</p>\r\n");
        assert!(expected.get("blocks").is_none());
        assert!(expected["meta"].get("convertedAt").is_none());
        let replica = Doc::new();
        {
            let mut txn = replica.transact_mut();
            txn.apply_update(Update::decode_v1(&initial).unwrap())
                .unwrap();
            txn.apply_update(Update::decode_v1(&update).unwrap())
                .unwrap();
        }
        assert_eq!(project(&replica, Namespace::Content).unwrap(), expected);
    }
}

pub(super) fn run() -> std::process::ExitCode {
    if !initialize() {
        return std::process::ExitCode::FAILURE;
    }
    match execute() {
        Ok(()) => std::process::ExitCode::SUCCESS,
        Err(_) => {
            diagnostic("decoder rejected");
            std::process::ExitCode::FAILURE
        }
    }
}
fn initialize() -> bool {
    // Linux enforces RLIMIT_AS. macOS accepts it without enforcing it, so report
    // unavailable rather than claiming memory containment or refusing to run.
    #[cfg(target_os = "linux")]
    {
        use nix::sys::resource::{Resource, getrlimit, setrlimit};
        if setrlimit(Resource::RLIMIT_AS, MEMORY_BYTES, MEMORY_BYTES).is_err()
            || getrlimit(Resource::RLIMIT_AS).ok() != Some((MEMORY_BYTES, MEMORY_BYTES))
        {
            diagnostic("decoder memory limit failed");
            return false;
        }
    }
    if memory_limit() == MemoryLimit::Unavailable {
        diagnostic("memory limit unavailable");
    }
    std::panic::set_hook(Box::new(|_| diagnostic("decoder panic")));
    true
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Stage {
    #[cfg(test)]
    Memory,
    Input,
    Json,
    Binary,
    Decode,
    Apply,
    OwnValidation,
    Project,
    Merge,
    Edit,
    Generation,
    Bounds,
    Replay,
    Prefix,
    ReplyBuild,
    ReplySerialize,
    ReplyWrite,
}
impl Stage {
    #[cfg(test)]
    pub(super) fn label(self) -> &'static str {
        match self {
            Self::Memory => "memory",
            Self::Input => "input",
            Self::Json => "json",
            Self::Binary => "binary",
            Self::Decode => "decode",
            Self::Apply => "apply",
            Self::OwnValidation => "own",
            Self::Project => "project",
            Self::Merge => "merge",
            Self::Edit => "edit",
            Self::Generation => "generation",
            Self::Bounds => "bounds",
            Self::Replay => "replay",
            Self::Prefix => "prefix",
            Self::ReplyBuild => "reply-build",
            Self::ReplySerialize => "reply-json",
            Self::ReplyWrite => "reply-write",
        }
    }
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum CheckpointBoundary {
    Enter,
    Leave,
}
type Checkpoint<'a> = dyn FnMut(Stage, CheckpointBoundary, usize) + 'a;
fn noop(_: Stage, _: CheckpointBoundary, _: usize) {}

#[cfg(test)]
pub(super) fn observed_request(
    reader: impl Read,
    command: Option<&str>,
    writer: &mut impl Write,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    checkpoint(Stage::Memory, CheckpointBoundary::Enter, 0);
    if !initialize() {
        return Err(DecodeFault::InvalidInput);
    }
    checkpoint(Stage::Memory, CheckpointBoundary::Leave, 0);
    // Baseline composition remains production-only; this helper observes the two reached paths.
    if command == Some("baseline") {
        return Err(DecodeFault::InvalidInput);
    }
    execute_with(reader, command, writer, checkpoint)
}
#[cfg(test)]
pub(super) fn request_for_test(
    reader: impl Read,
    command: Option<&str>,
    writer: &mut impl Write,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    execute_with(reader, command, writer, checkpoint)
}
fn execute() -> Result<(), DecodeFault> {
    execute_with(
        std::io::stdin(),
        std::env::args().nth(2).as_deref(),
        &mut ProductionReply,
        &mut noop,
    )
}
fn execute_with(
    reader: impl Read,
    command: Option<&str>,
    writer: &mut impl Write,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    checkpoint(Stage::Input, CheckpointBoundary::Enter, 0);
    let mut input = Vec::new();
    reader
        .take((STREAM_BYTES + 1) as u64)
        .read_to_end(&mut input)
        .map_err(|_| DecodeFault::InvalidInput)?;
    if input.len() > STREAM_BYTES {
        return Err(DecodeFault::InvalidInput);
    }
    checkpoint(Stage::Input, CheckpointBoundary::Leave, input.len());
    if command == Some("baseline") {
        return baseline(&input);
    }
    if command == Some("prepare-content") {
        return prepare_content(&input, writer, checkpoint);
    }
    checkpoint(Stage::Json, CheckpointBoundary::Enter, 0);
    let wire: WireBatch<BorrowedWireText<'_>> =
        serde_json::from_slice(&input).map_err(|_| DecodeFault::InvalidInput)?;
    checkpoint(Stage::Json, CheckpointBoundary::Leave, 0);
    if wire.version != 1
        || wire.updates.len() > UPDATES
        || (wire.records.is_some() && wire.namespace != Namespace::Own)
        || (wire.rebuild
            && (!wire.merge_only || wire.namespace != Namespace::Content || wire.records.is_some()))
    {
        return Err(DecodeFault::InvalidInput);
    }
    if let Some(records) = &wire.records {
        validate_own_records(records)?;
    }
    checkpoint(Stage::Binary, CheckpointBoundary::Enter, 0);
    let baseline = binary(&wire.baseline, STATE_BYTES)?;
    if wire.rebuild && !baseline.is_empty() {
        return Err(DecodeFault::InvalidInput);
    }
    let updates: Vec<_> = wire
        .updates
        .iter()
        .map(|v| binary(v, STATE_BYTES))
        .collect::<Result<_, _>>()?;
    if baseline.len() + updates.iter().map(Vec::len).sum::<usize>() > STATE_BYTES {
        return Err(DecodeFault::InvalidInput);
    }
    checkpoint(Stage::Binary, CheckpointBoundary::Leave, updates.len());
    let doc = Doc::new();
    let names: &[&str] = match wire.namespace {
        Namespace::Content => &["html", "meta"],
        Namespace::Own => &["threads", "messages", "intents", "replies"],
    };
    for name in names {
        if *name == "html" {
            doc.get_or_insert_text(*name);
        } else {
            doc.get_or_insert_map(*name);
        }
    }
    let mut discussion: std::collections::BTreeMap<(String, String), Value> =
        std::collections::BTreeMap::new();
    for (index, bytes) in std::iter::once(&baseline)
        .filter(|v| !v.is_empty())
        .chain(updates.iter())
        .enumerate()
    {
        checkpoint(Stage::Decode, CheckpointBoundary::Enter, index);
        let update = Update::decode_v1(bytes).map_err(|_| DecodeFault::Rejected)?;
        checkpoint(Stage::Decode, CheckpointBoundary::Leave, index + 1);
        checkpoint(Stage::Apply, CheckpointBoundary::Enter, index);
        doc.transact_mut()
            .apply_update(update)
            .map_err(|_| DecodeFault::Rejected)?;
        checkpoint(Stage::Apply, CheckpointBoundary::Leave, index + 1);
        if wire.namespace == Namespace::Own {
            checkpoint(Stage::OwnValidation, CheckpointBoundary::Enter, index);
            let next = protected_own_records(&doc)?;
            if discussion.iter().any(|((root, key), value)| {
                next.get(&(root.clone(), key.clone())) != Some(value)
                    && !next
                        .get(&(root.clone(), key.clone()))
                        .is_some_and(|next| crate::edit_lock::advances(value, next, root, key))
            }) {
                return Err(DecodeFault::Rejected);
            }
            discussion = next;
            checkpoint(Stage::OwnValidation, CheckpointBoundary::Leave, index + 1);
        }
    }
    if wire.merge_only {
        checkpoint(Stage::Merge, CheckpointBoundary::Enter, 0);
        let incomplete = {
            let txn = doc.transact();
            txn.store().pending_update().is_some() || txn.store().pending_ds().is_some()
        };
        let merged = if wire.rebuild && !incomplete {
            rebuild_content(&doc)?
        } else if wire.namespace == Namespace::Own && !incomplete {
            // Complete own documents reclaim replaced cells; pending own steps retain raw bytes.
            project(&doc, Namespace::Own)?;
            doc.transact()
                .encode_state_as_update_v1(&StateVector::default())
        } else {
            // Content streams and incomplete own steps retain all raw structs/delete sets.
            yrs::merge_updates_v1(updates.iter().map(Vec::as_slice))
                .map_err(|_| DecodeFault::Rejected)?
        };
        if merged.len() > STATE_BYTES {
            return Err(DecodeFault::Rejected);
        }
        checkpoint(Stage::Merge, CheckpointBoundary::Leave, 0);
        checkpoint(Stage::ReplyBuild, CheckpointBoundary::Enter, 0);
        let reply = WireResult {
            version: 1,
            namespace: wire.namespace,
            input_hash: URL_SAFE_NO_PAD.encode(Sha256::digest(&input)),
            merged: EncodedBytes(&merged),
            projection: if wire.rebuild && incomplete {
                Value::String("pending-dependencies".into())
            } else {
                Value::Null
            },
            memory_limit: memory_limit(),
            pid: std::process::id(),
        };
        checkpoint(Stage::ReplyBuild, CheckpointBoundary::Leave, 0);
        return write_reply_with(&reply, writer, checkpoint);
    }
    checkpoint(Stage::Project, CheckpointBoundary::Enter, 0);
    let before = project(&doc, wire.namespace)?;
    checkpoint(Stage::Project, CheckpointBoundary::Leave, 0);
    // Edit only the admitted structs. The delta never reattributes foreign content.
    let (merged, projection) = if let Some(records) = &wire.records {
        checkpoint(Stage::Edit, CheckpointBoundary::Enter, 0);
        let vector = doc.transact().state_vector();
        let mut tx = doc.transact_mut();
        for record in records {
            let map = Root::<MapRef>::new(record.root.as_str())
                .get(&tx)
                .ok_or(DecodeFault::Rejected)?;
            let visible = before
                .get(&record.root)
                .and_then(|root| root.get(&record.key));
            // A retired record is omitted from the projection, not free space for a new write.
            if visible.is_none() && map.get(&tx, record.key.as_str()).is_some() {
                return Err(DecodeFault::Rejected);
            }
            if let Some(existing) = visible {
                if existing == &record.value {
                    continue;
                }
                if !crate::edit_lock::advances(existing, &record.value, &record.root, &record.key) {
                    return Err(DecodeFault::Rejected);
                }
            }
            map.insert(
                &mut tx,
                record.key.as_str(),
                Any::from_json(&record.value.to_string()).map_err(|_| DecodeFault::Rejected)?,
            );
        }
        let merged = tx.encode_state_as_update_v1(&vector);
        drop(tx);
        checkpoint(Stage::Edit, CheckpointBoundary::Leave, 0);
        checkpoint(Stage::Project, CheckpointBoundary::Enter, 1);
        let projection = project(&doc, wire.namespace)?;
        checkpoint(Stage::Project, CheckpointBoundary::Leave, 1);
        (merged, projection)
    } else {
        // Merge the author's updates, never encode the shared document.
        checkpoint(Stage::Merge, CheckpointBoundary::Enter, 0);
        let merged = yrs::merge_updates_v1(updates.iter().map(Vec::as_slice))
            .map_err(|_| DecodeFault::Rejected)?;
        checkpoint(Stage::Merge, CheckpointBoundary::Leave, 0);
        (merged, before)
    };
    // A prepared edit is one update; a read's merged tail may be the whole state.
    if merged.len()
        > if wire.records.is_some() {
            UPDATE_BYTES
        } else {
            STATE_BYTES
        }
    {
        return Err(DecodeFault::Rejected);
    }
    checkpoint(Stage::ReplyBuild, CheckpointBoundary::Enter, 0);
    let reply = WireResult {
        version: 1,
        namespace: wire.namespace,
        input_hash: URL_SAFE_NO_PAD.encode(Sha256::digest(&input)),
        merged: EncodedBytes(&merged),
        projection,
        memory_limit: memory_limit(),
        pid: std::process::id(),
    };
    checkpoint(Stage::ReplyBuild, CheckpointBoundary::Leave, 0);
    write_reply_with(&reply, writer, checkpoint)
}
fn content_document(
    baseline: &[u8],
    updates: &[Vec<u8>],
    checkpoint: &mut Checkpoint<'_>,
) -> Result<Doc, DecodeFault> {
    let doc = Doc::new();
    doc.get_or_insert_text("html");
    doc.get_or_insert_map("meta");
    for (index, bytes) in std::iter::once(baseline)
        .filter(|v| !v.is_empty())
        .chain(updates.iter().map(Vec::as_slice))
        .enumerate()
    {
        let mut tx = doc.transact_mut();
        checkpoint(Stage::Decode, CheckpointBoundary::Enter, index);
        let update = Update::decode_v1(bytes).map_err(|_| DecodeFault::Rejected)?;
        checkpoint(Stage::Decode, CheckpointBoundary::Leave, index + 1);
        checkpoint(Stage::Apply, CheckpointBoundary::Enter, index);
        tx.apply_update(update).map_err(|_| DecodeFault::Rejected)?;
        drop(tx);
        checkpoint(Stage::Apply, CheckpointBoundary::Leave, index + 1);
    }
    Ok(doc)
}
#[cfg(test)]
fn replay_content(
    baseline: &[u8],
    admitted: &[Vec<u8>],
    updates: &[Vec<u8>],
    expected: &Value,
) -> Result<(), DecodeFault> {
    replay_content_with(baseline, admitted, updates, expected, &mut noop)
}
fn replay_content_with(
    baseline: &[u8],
    admitted: &[Vec<u8>],
    updates: &[Vec<u8>],
    expected: &Value,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    checkpoint(Stage::Replay, CheckpointBoundary::Enter, 0);
    let replay = content_document(baseline, admitted, checkpoint)?;
    for (index, bytes) in updates.iter().enumerate() {
        let mut tx = replay.transact_mut();
        checkpoint(Stage::Decode, CheckpointBoundary::Enter, index);
        let update = Update::decode_v1(bytes).map_err(|_| DecodeFault::Rejected)?;
        checkpoint(Stage::Decode, CheckpointBoundary::Leave, index + 1);
        checkpoint(Stage::Apply, CheckpointBoundary::Enter, index);
        tx.apply_update(update).map_err(|_| DecodeFault::Rejected)?;
        drop(tx);
        checkpoint(Stage::Apply, CheckpointBoundary::Leave, index + 1);
        checkpoint(Stage::Prefix, CheckpointBoundary::Enter, index);
        project(&replay, Namespace::Content)?; // Reject unresolved causal prefixes, not only the final state.
        checkpoint(Stage::Prefix, CheckpointBoundary::Leave, index + 1);
    }
    checkpoint(Stage::Project, CheckpointBoundary::Enter, updates.len());
    if project(&replay, Namespace::Content)? != *expected {
        return Err(DecodeFault::Rejected);
    }
    checkpoint(Stage::Project, CheckpointBoundary::Leave, updates.len());
    checkpoint(Stage::Replay, CheckpointBoundary::Leave, updates.len());
    Ok(())
}
fn prepare_content(
    input: &[u8],
    writer: &mut impl Write,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    checkpoint(Stage::Json, CheckpointBoundary::Enter, 0);
    let wire: WireContentPreparation<BorrowedWireText<'_>, Value, BorrowedWireText<'_>> =
        serde_json::from_slice(input).map_err(|_| DecodeFault::InvalidInput)?;
    checkpoint(Stage::Json, CheckpointBoundary::Leave, 0);
    if wire.version != 1
        || wire.source.len() > BASELINE_BYTES
        || wire.updates.len() > UPDATES
        || wire
            .publisher_agent
            .as_deref()
            .is_some_and(|v| !valid_publisher_agent(v))
    {
        return Err(DecodeFault::InvalidInput);
    }
    checkpoint(Stage::Binary, CheckpointBoundary::Enter, 0);
    let baseline = binary(&wire.baseline, STATE_BYTES)?;
    let admitted = wire
        .updates
        .iter()
        .map(|v| binary(v, STATE_BYTES))
        .collect::<Result<Vec<_>, _>>()?;
    if baseline.len() + admitted.iter().map(Vec::len).sum::<usize>() > STATE_BYTES {
        return Err(DecodeFault::InvalidInput);
    }
    checkpoint(Stage::Binary, CheckpointBoundary::Leave, admitted.len());
    let doc = content_document(&baseline, &admitted, checkpoint)?;
    checkpoint(Stage::Project, CheckpointBoundary::Enter, 0);
    let before = project(&doc, Namespace::Content)?;
    checkpoint(Stage::Project, CheckpointBoundary::Leave, 0);
    if before != wire.expected_base {
        return Err(DecodeFault::Rejected);
    }
    let edit = ContentEdit {
        source: &wire.source,
        publisher_agent: wire.publisher_agent.as_deref(),
        layout: wire.layout.as_ref(),
        attachments: wire.attachments.as_ref(),
    };
    if wire.layout.as_ref().is_some_and(|layout| !layout.valid()) {
        return Err(DecodeFault::InvalidInput);
    }
    if let Some(change) = edit.attachments {
        // The parent already checked this; the isolated child never trusts its caller's reading.
        change
            .validate(&tmt_colab_model::crypto::digest(wire.source.as_bytes()))
            .map_err(|_| DecodeFault::InvalidInput)?;
    }
    let (expected, block_steps) = if let Some(structured) = &wire.structured {
        if !wire.source.is_empty()
            || wire.publisher_agent.is_some()
            || wire.layout.is_some()
            || wire.attachments.is_some()
        {
            return Err(DecodeFault::InvalidInput);
        }
        let prepared = edited_structured_projection(&before, structured)?;
        (prepared.projection, prepared.block_steps)
    } else {
        (edited_projection(&before, edit)?, None)
    };
    checkpoint(Stage::Generation, CheckpointBoundary::Enter, 0);
    let mut updates = Vec::new();
    if expected != before {
        if let Some(structured) = wire
            .structured
            .as_ref()
            .filter(|s| s.kind == StructuredKind::Conversion)
        {
            if structured.action == "page.revert" {
                updates.push(conversion_doc::revert(&doc));
            } else {
                let converted_at = structured.body["convertedAt"]
                    .as_u64()
                    .ok_or(DecodeFault::InvalidInput)?;
                updates.push(conversion_doc::apply(&doc, converted_at)?);
            }
        } else if let Some(steps) = block_steps {
            let blocks = doc.get_or_insert_map("blocks");
            let meta = doc.get_or_insert_map("meta");
            let mut tx = doc.transact_mut();
            blocks_doc::apply(&mut tx, &blocks, &steps)?;
            // The registry entry of a new question block lands in the same update.
            if expected["meta"].get("questions") != before["meta"].get("questions")
                && let Some(questions) = expected["meta"].get("questions")
            {
                meta.insert(
                    &mut tx,
                    "questions",
                    Any::from_json(&questions.to_string()).map_err(|_| DecodeFault::Rejected)?,
                );
            }
            // So does an attach or detach: the descriptor list changes with the blocks.
            if expected["meta"].get("attachments") != before["meta"].get("attachments") {
                match expected["meta"].get("attachments") {
                    Some(list) => {
                        meta.insert(
                            &mut tx,
                            "attachments",
                            Any::from_json(&list.to_string()).map_err(|_| DecodeFault::Rejected)?,
                        );
                    }
                    None => {
                        meta.remove(&mut tx, "attachments");
                    }
                }
            }
            updates.push(tx.encode_update_v1());
        } else if let Some(structured) = &wire.structured {
            let key = structured.kind.key();
            let meta = doc.get_or_insert_map("meta");
            let mut tx = doc.transact_mut();
            let keys: Vec<&str> = if structured.kind == StructuredKind::WorkFields {
                crate::page_state::WORK_FIELDS
                    .into_iter()
                    .filter(|key| structured.body.get(*key).is_some())
                    .collect()
            } else {
                vec![key]
            };
            for key in keys {
                match expected["meta"].get(key) {
                    Some(value) => {
                        meta.insert(
                            &mut tx,
                            key,
                            Any::from_json(&value.to_string())
                                .map_err(|_| DecodeFault::Rejected)?,
                        );
                    }
                    None => {
                        meta.remove(&mut tx, key);
                    }
                }
            }
            updates.push(tx.encode_update_v1());
        } else {
            let old = before["html"].as_str().ok_or(DecodeFault::Rejected)?;
            let html = doc.get_or_insert_text("html");
            let meta = doc.get_or_insert_map("meta");
            // One step per changed region, last to first so that an edit never moves the offset
            // of a region before it. A region's new text is cut into steps of at most
            // CREATE_CHUNK_BYTES, the first of which removes the old text.
            let mut steps: Vec<(usize, usize, &str)> = Vec::new();
            for hunk in content_hunks(old, &wire.source).iter().rev() {
                let (mut at, mut remove, mut rest) = (hunk.start, hunk.remove, hunk.insert);
                loop {
                    let mut cut = rest.len().min(CREATE_CHUNK_BYTES);
                    while !rest.is_char_boundary(cut) {
                        cut -= 1;
                    }
                    let (piece, tail) = rest.split_at(cut);
                    steps.push((at, remove, piece));
                    (at, remove, rest) = (at + piece.len(), 0, tail);
                    if rest.is_empty() {
                        break;
                    }
                }
            }
            // Steps share an update until their new text would pass the chunk size. A change that
            // touches only metadata is one update with no step.
            let mut groups: Vec<Vec<(usize, usize, &str)>> = vec![Vec::new()];
            let mut inserted = 0;
            for step in steps {
                if inserted + step.2.len() > CREATE_CHUNK_BYTES
                    && !groups[groups.len() - 1].is_empty()
                {
                    groups.push(Vec::new());
                    inserted = 0;
                }
                inserted += step.2.len();
                let last = groups.len() - 1;
                groups[last].push(step);
            }
            for (index, group) in groups.iter().enumerate() {
                let mut tx = doc.transact_mut();
                if index == 0 {
                    if before["meta"]["publisherAgent"].as_str() != edit.publisher_agent {
                        if let Some(agent) = edit.publisher_agent {
                            meta.insert(&mut tx, "publisherAgent", agent);
                        } else {
                            meta.remove(&mut tx, "publisherAgent");
                        }
                    }
                    for key in ["layout", "layoutReason"] {
                        if before["meta"].get(key) != expected["meta"].get(key) {
                            if let Some(value) = expected["meta"].get(key).and_then(Value::as_str) {
                                meta.insert(&mut tx, key, value);
                            } else {
                                meta.remove(&mut tx, key);
                            }
                        }
                    }
                    if before["meta"]["attachments"] != expected["meta"]["attachments"] {
                        if let Some(list) = expected["meta"].get("attachments") {
                            meta.insert(
                                &mut tx,
                                "attachments",
                                Any::from_json(&list.to_string())
                                    .map_err(|_| DecodeFault::Rejected)?,
                            );
                        } else {
                            meta.remove(&mut tx, "attachments");
                        }
                    }
                }
                for &(at, remove, piece) in group {
                    if remove > 0 {
                        html.remove_range(&mut tx, at as u32, remove as u32);
                    }
                    if !piece.is_empty() {
                        html.insert(&mut tx, at as u32, piece);
                    }
                }
                updates.push(tx.encode_update_v1());
            }
        }
        if updates.len() > WRITE_TAIL_UPDATES
            || updates.iter().any(|v| v.len() > UPDATE_BYTES)
            || updates.iter().map(Vec::len).sum::<usize>() > WRITE_TAIL_BYTES
        {
            return Err(DecodeFault::Rejected);
        }
    }
    checkpoint(Stage::Generation, CheckpointBoundary::Leave, updates.len());
    checkpoint(Stage::Project, CheckpointBoundary::Enter, 1);
    let projection = project(&doc, Namespace::Content)?;
    checkpoint(Stage::Project, CheckpointBoundary::Leave, 1);
    checkpoint(Stage::Bounds, CheckpointBoundary::Enter, 0);
    if projection != expected
        || doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default())
            .len()
            > STATE_BYTES
        || serde_json::to_vec(&projection)
            .map_err(|_| DecodeFault::Rejected)?
            .len()
            > STATE_BYTES
    {
        return Err(DecodeFault::Rejected);
    }
    checkpoint(Stage::Bounds, CheckpointBoundary::Leave, 0);
    replay_content_with(&baseline, &admitted, &updates, &expected, checkpoint)?;
    checkpoint(Stage::ReplyBuild, CheckpointBoundary::Enter, 0);
    let reply = WirePreparedContent {
        version: 1,
        input_hash: URL_SAFE_NO_PAD.encode(Sha256::digest(input)),
        batch: if updates.is_empty() {
            WireContentBatch::Noop
        } else {
            WireContentBatch::Updates {
                updates: updates.iter().map(|v| EncodedBytes(v)).collect(),
            }
        },
        projection,
        memory_limit: memory_limit(),
        pid: std::process::id(),
    };
    checkpoint(Stage::ReplyBuild, CheckpointBoundary::Leave, 0);
    write_reply_with(&reply, writer, checkpoint)
}
// Capture only materialized typed records, allowing existing checkpoint steps
// with pending dependencies. Records cannot disappear; only a typed lock cell may advance.
fn protected_own_records(
    doc: &Doc,
) -> Result<std::collections::BTreeMap<(String, String), Value>, DecodeFault> {
    let txn = doc.transact();
    let mut records = std::collections::BTreeMap::new();
    for root in ["threads", "intents", "messages"] {
        let map = Root::<MapRef>::new(root)
            .get(&txn)
            .ok_or(DecodeFault::Rejected)?;
        for (key, value) in map.iter(&txn) {
            if let Out::Any(Any::Map(fields)) = value
                && matches!(fields.get("kind"), Some(Any::String(kind)) if matches!(kind.as_ref(), "thread" | "comment" | "thread-status" | "thread-notification" | "proposal-decision" | "needs-you-handled" | "attachment-publication" | "edit-request" | "edit-result" | "edit-lock"))
            {
                records.insert(
                    (root.into(), key.into()),
                    serde_json::to_value(Any::Map(fields)).map_err(|_| DecodeFault::Rejected)?,
                );
            }
        }
    }
    Ok(records)
}

struct ProductionReply;
impl Write for ProductionReply {
    fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
        tmt_cli_style::stream::stdout(true).write(bytes)
    }
    fn write_all(&mut self, bytes: &[u8]) -> std::io::Result<()> {
        tmt_cli_style::stream::stdout(true).write_all(bytes)
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}
fn write_reply(reply: &impl Serialize) -> Result<(), DecodeFault> {
    write_reply_with(reply, &mut ProductionReply, &mut noop)
}
fn write_reply_with(
    reply: &impl Serialize,
    writer: &mut impl Write,
    checkpoint: &mut Checkpoint<'_>,
) -> Result<(), DecodeFault> {
    checkpoint(Stage::ReplySerialize, CheckpointBoundary::Enter, 0);
    let output = serde_json::to_vec(reply).map_err(|_| DecodeFault::InvalidOutput)?;
    if output.len() > STREAM_BYTES {
        return Err(DecodeFault::InvalidOutput);
    }
    checkpoint(
        Stage::ReplySerialize,
        CheckpointBoundary::Leave,
        output.len(),
    );
    checkpoint(Stage::ReplyWrite, CheckpointBoundary::Enter, 0);
    writer
        .write_all(&output)
        .map_err(|_| DecodeFault::InvalidOutput)?;
    checkpoint(Stage::ReplyWrite, CheckpointBoundary::Leave, output.len());
    Ok(())
}

fn diagnostic(message: &str) {
    let _ = writeln!(tmt_cli_style::stream::stderr(), "{message}");
}

fn rebuild_content(doc: &Doc) -> Result<Vec<u8>, DecodeFault> {
    let before = project(doc, Namespace::Content)?;
    let txn = doc.transact();
    let vector = txn.state_vector();
    let encoded = txn.encode_state_as_update_v1(&StateVector::default());
    drop(txn);
    let candidate = Doc::new();
    candidate.get_or_insert_text("html");
    candidate.get_or_insert_map("meta");
    candidate
        .transact_mut()
        .apply_update(Update::decode_v1(&encoded).map_err(|_| DecodeFault::Rejected)?)
        .map_err(|_| DecodeFault::Rejected)?;
    if project(&candidate, Namespace::Content)? != before {
        return Err(DecodeFault::Rejected);
    }
    let txn = candidate.transact();
    if txn.state_vector() != vector {
        return Err(DecodeFault::Rejected);
    }
    let replayed = txn.encode_state_as_update_v1(&StateVector::default());
    equivalent_update(&encoded, &replayed)?;
    comparison::canonical_update(&encoded)
}

/// The Yjs side of a structured page's `blocks` root (#6004), reached only from the decoder child:
/// reading it into the projection `blocks::schema` validates, replaying the validator's steps on it,
/// and creating the empty root. A block is a nested `Y.Map` (`type`, `parent`, `pos`, `props` as a
/// `Y.Map`, `text` as a `Y.Text`, a row's `cells` as a `Y.Map` of `Y.Text`, `deleted`); marks are
/// `Y.Text` attributes. The child compares what it reads back with what the validator expected, so
/// a difference between the two models is a refusal, never a silent divergence.
mod blocks_doc {
    use super::DecodeFault;
    use crate::blocks::{
        ops::Step,
        schema::ROW,
        text::{MARKS, RichText, is_flag},
    };
    use serde_json::{Map as JsonMap, Value};
    use std::{collections::HashMap, sync::Arc};
    use yrs::{
        Any, GetString, In, Map, MapPrelim, MapRef, Out, ReadTxn, Text, TextPrelim, TextRef,
        TransactionMut, types::Attrs,
    };

    fn any(value: &Value) -> Result<Any, DecodeFault> {
        Any::from_json(&value.to_string()).map_err(|_| DecodeFault::Rejected)
    }
    fn json(value: &Any) -> Result<Value, DecodeFault> {
        serde_json::to_value(value).map_err(|_| DecodeFault::Rejected)
    }
    fn string_of(out: Out) -> Result<String, DecodeFault> {
        match out {
            Out::Any(Any::String(s)) => Ok(s.to_string()),
            _ => Err(DecodeFault::Rejected),
        }
    }

    /// One `Y.Text` as `{"s","marks"}`. Only plain string runs are text; an embed or a mark outside
    /// the closed set is a rejection.
    fn read_text<T: ReadTxn>(txn: &T, text: &TextRef, rich: bool) -> Result<Value, DecodeFault> {
        let mut runs: Vec<crate::blocks::text::Run> = Vec::new();
        for chunk in text.diff(txn, yrs::types::text::YChange::identity) {
            let Out::Any(Any::String(piece)) = chunk.insert else {
                return Err(DecodeFault::Rejected);
            };
            let mut marks = Vec::new();
            for (name, value) in chunk.attributes.iter().flat_map(|a| a.iter()) {
                let known = MARKS.contains(&name.as_ref());
                marks.push(match value {
                    Any::Bool(true) if known && is_flag(name) => (name.to_string(), None),
                    Any::String(v) if known && !is_flag(name) => {
                        (name.to_string(), Some(v.to_string()))
                    }
                    _ => return Err(DecodeFault::Rejected),
                });
            }
            runs.push((piece.to_string(), marks));
        }
        if let [(piece, marks)] = runs.as_slice()
            && marks.is_empty()
        {
            return Ok(crate::blocks::text::plain_value(piece));
        }
        let text = RichText::from_runs(&runs).map_err(|_| DecodeFault::Rejected)?;
        let value = text.to_value();
        if !rich && !value["marks"].as_array().is_some_and(Vec::is_empty) {
            return Err(DecodeFault::Rejected);
        }
        Ok(value)
    }

    /// The `blocks` root as the projection `blocks::schema::validate` takes.
    pub(super) fn project<T: ReadTxn>(txn: &T, blocks: &MapRef) -> Result<Value, DecodeFault> {
        let mut out = JsonMap::new();
        for (id, entry) in blocks.iter(txn) {
            let Out::YMap(block) = entry else {
                return Err(DecodeFault::Rejected);
            };
            let block_type = string_of(block.get(txn, "type").ok_or(DecodeFault::Rejected)?)?;
            let mut value = JsonMap::new();
            for (key, field) in block.iter(txn) {
                let projected = match (key, field) {
                    ("type" | "parent" | "pos", Out::Any(Any::String(s))) => {
                        Value::String(s.to_string())
                    }
                    ("deleted", Out::Any(any)) => json(&any)?,
                    ("props", Out::YMap(props)) => {
                        let mut map = JsonMap::new();
                        for (name, prop) in props.iter(txn) {
                            let Out::Any(prop) = prop else {
                                return Err(DecodeFault::Rejected);
                            };
                            map.insert(name.into(), json(&prop)?);
                        }
                        Value::Object(map)
                    }
                    ("text", Out::YText(text)) => {
                        read_text(txn, &text, crate::blocks::schema::rich(&block_type))?
                    }
                    ("cells", Out::YMap(cells)) if block_type == ROW => {
                        let mut map = JsonMap::new();
                        for (column, cell) in cells.iter(txn) {
                            let Out::YText(cell) = cell else {
                                return Err(DecodeFault::Rejected);
                            };
                            map.insert(column.into(), read_text(txn, &cell, true)?);
                        }
                        Value::Object(map)
                    }
                    _ => return Err(DecodeFault::Rejected),
                };
                value.insert(key.into(), projected);
            }
            out.insert(id.into(), Value::Object(value));
        }
        Ok(Value::Object(out))
    }

    fn prelim(block: &Value) -> Result<MapPrelim, DecodeFault> {
        let mut map: HashMap<Arc<str>, In> = HashMap::new();
        for key in ["type", "parent", "pos"] {
            let value = block[key].as_str().ok_or(DecodeFault::Rejected)?;
            map.insert(key.into(), In::Any(Any::String(value.into())));
        }
        map.insert(
            "props".into(),
            In::Map(props_prelim(
                block["props"].as_object().ok_or(DecodeFault::Rejected)?,
            )?),
        );
        if let Some(text) = block.get("text") {
            // A new block's text is plain: marks come only from later `format` steps.
            let s = text["s"].as_str().ok_or(DecodeFault::Rejected)?;
            map.insert("text".into(), TextPrelim::new(s).into());
        }
        if let Some(cells) = block.get("cells") {
            let cells: HashMap<Arc<str>, In> = cells
                .as_object()
                .ok_or(DecodeFault::Rejected)?
                .iter()
                .map(|(k, v)| {
                    let s = v["s"].as_str().ok_or(DecodeFault::Rejected)?;
                    Ok((Arc::from(k.as_str()), TextPrelim::new(s).into()))
                })
                .collect::<Result<_, DecodeFault>>()?;
            map.insert("cells".into(), In::Map(MapPrelim::from_iter(cells)));
        }
        Ok(MapPrelim::from_iter(map))
    }

    fn props_prelim(props: &serde_json::Map<String, Value>) -> Result<MapPrelim, DecodeFault> {
        let props: HashMap<Arc<str>, In> = props
            .iter()
            .map(|(k, v)| Ok((Arc::from(k.as_str()), In::Any(any(v)?))))
            .collect::<Result<_, DecodeFault>>()?;
        Ok(MapPrelim::from_iter(props))
    }

    fn block_map(txn: &TransactionMut, blocks: &MapRef, id: &str) -> Result<MapRef, DecodeFault> {
        match blocks.get(txn, id) {
            Some(Out::YMap(block)) => Ok(block),
            _ => Err(DecodeFault::Rejected),
        }
    }
    fn sub_map(txn: &TransactionMut, block: &MapRef, key: &str) -> Result<MapRef, DecodeFault> {
        match block.get(txn, key) {
            Some(Out::YMap(map)) => Ok(map),
            _ => Err(DecodeFault::Rejected),
        }
    }
    fn text_ref(
        txn: &TransactionMut,
        blocks: &MapRef,
        id: &str,
        column: Option<&str>,
    ) -> Result<TextRef, DecodeFault> {
        let block = block_map(txn, blocks, id)?;
        let found = match column {
            Some(column) => sub_map(txn, &block, "cells")?.get(txn, column),
            None => block.get(txn, "text"),
        };
        match found {
            Some(Out::YText(text)) => Ok(text),
            _ => Err(DecodeFault::Rejected),
        }
    }
    /// The byte offset of a scalar-value index (the document counts bytes).
    fn bytes_at(text: &str, index: usize) -> Result<u32, DecodeFault> {
        let at = text
            .char_indices()
            .nth(index)
            .map_or(text.len(), |(at, _)| at);
        if index > text.chars().count() {
            return Err(DecodeFault::Rejected);
        }
        u32::try_from(at).map_err(|_| DecodeFault::Rejected)
    }
    fn marks_cleared() -> Attrs {
        MARKS.iter().map(|m| (Arc::from(*m), Any::Null)).collect()
    }

    /// The steps that build the given blocks from nothing: each block, its marks, its tombstone.
    pub(super) fn rebuild(blocks: &Value) -> Vec<Step> {
        let mut steps = Vec::new();
        let Some(all) = blocks.as_object() else {
            return steps;
        };
        let marks_of = |id: &str, column: Option<&str>, text: &Value, steps: &mut Vec<Step>| {
            for mark in text["marks"].as_array().into_iter().flatten() {
                let (Some(from), Some(to), Some(name)) = (
                    mark["from"].as_u64(),
                    mark["to"].as_u64(),
                    mark["mark"].as_str(),
                ) else {
                    continue;
                };
                steps.push(Step::Format {
                    id: id.into(),
                    column: column.map(str::to_owned),
                    from: from as usize,
                    to: to as usize,
                    mark: name.into(),
                    value: Some(mark["value"].as_str().unwrap_or("true").to_owned()),
                });
            }
        };
        for (id, block) in all {
            steps.push(Step::Put {
                id: id.clone(),
                block: block.clone(),
            });
        }
        for (id, block) in all {
            if let Some(text) = block.get("text") {
                marks_of(id, None, text, &mut steps);
            }
            for (column, cell) in block
                .get("cells")
                .and_then(Value::as_object)
                .into_iter()
                .flatten()
            {
                marks_of(id, Some(column), cell, &mut steps);
            }
            if let Some(at) = block.get("deleted").and_then(Value::as_u64) {
                steps.push(Step::Delete { id: id.clone(), at });
            }
        }
        steps
    }

    /// Replay the validator's steps in one transaction.
    pub(super) fn apply(
        txn: &mut TransactionMut,
        blocks: &MapRef,
        steps: &[Step],
    ) -> Result<(), DecodeFault> {
        for step in steps {
            match step {
                Step::Put { id, block } => {
                    blocks.insert(txn, id.as_str(), prelim(block)?);
                }
                Step::Move { id, parent, pos } => {
                    let block = block_map(txn, blocks, id)?;
                    block.insert(txn, "parent", parent.as_str());
                    block.insert(txn, "pos", pos.as_str());
                }
                Step::Prop { id, key, value } => {
                    let props = sub_map(txn, &block_map(txn, blocks, id)?, "props")?;
                    match value {
                        Some(value) => {
                            props.insert(txn, key.as_str(), any(value)?);
                        }
                        None => {
                            props.remove(txn, key);
                        }
                    }
                }
                Step::Cell { id, column } => {
                    let cells = sub_map(txn, &block_map(txn, blocks, id)?, "cells")?;
                    cells.insert(txn, column.as_str(), TextPrelim::new(""));
                }
                Step::Splice {
                    id,
                    column,
                    from,
                    to,
                    text,
                } => {
                    let target = text_ref(txn, blocks, id, column.as_deref())?;
                    let current = target.get_string(txn);
                    let (start, end) = (bytes_at(&current, *from)?, bytes_at(&current, *to)?);
                    if end > start {
                        target.remove_range(txn, start, end - start);
                    }
                    // The new text carries no mark, whatever surrounds it.
                    target.insert_with_attributes(txn, start, text, marks_cleared());
                }
                Step::Format {
                    id,
                    column,
                    from,
                    to,
                    mark,
                    value,
                } => {
                    let target = text_ref(txn, blocks, id, column.as_deref())?;
                    let current = target.get_string(txn);
                    let (start, end) = (bytes_at(&current, *from)?, bytes_at(&current, *to)?);
                    let set = match value {
                        Some(_) if is_flag(mark) => Any::Bool(true),
                        Some(v) => Any::String(v.as_str().into()),
                        None => Any::Null,
                    };
                    let mut attrs = Attrs::new();
                    attrs.insert(Arc::from(mark.as_str()), set);
                    target.format(txn, start, end - start, attrs);
                }
                Step::Delete { id, at } => {
                    block_map(txn, blocks, id)?.insert(txn, "deleted", any(&Value::from(*at))?);
                }
                Step::Restore { id } => {
                    block_map(txn, blocks, id)?.remove(txn, "deleted");
                }
                Step::Retype {
                    id,
                    block_type,
                    props,
                    text,
                } => {
                    // The type, new props and (into code) new plain text as one change: a prop or
                    // mark another writer sets on the old objects at the same time never shows,
                    // and two retypes at once resolve to one writer's type and props (#6742).
                    let block = block_map(txn, blocks, id)?;
                    block.insert(txn, "type", block_type.as_str());
                    block.insert(txn, "props", props_prelim(props)?);
                    if let Some(text) = text {
                        block.insert(txn, "text", TextPrelim::new(text.as_str()));
                    }
                }
            }
        }
        Ok(())
    }

    #[cfg(test)]
    mod tests {
        use super::*;
        use crate::{
            blocks::{ops, schema},
            decoder::{
                Namespace, StructuredEdit, StructuredKind, URL_SAFE_NO_PAD, WireContentBatch,
                WireContentPreparation, WirePreparedContent, child, edited_structured_projection,
                validate_projection,
            },
        };
        use base64::Engine as _;
        use serde_json::json;
        use yrs::{StateVector, Transact, Update, updates::decoder::Decode};

        fn bid(n: u32) -> String {
            format!("10000000-0000-4000-8000-{n:012}")
        }
        fn page() -> yrs::Doc {
            let doc = yrs::Doc::new();
            doc.get_or_insert_text("html");
            let meta = doc.get_or_insert_map("meta");
            let mut tx = doc.transact_mut();
            meta.insert(&mut tx, "title", "T");
            meta.insert(&mut tx, "pageType", "blocks");
            drop(tx);
            doc
        }
        fn blocks_of(doc: &yrs::Doc) -> Value {
            child::project(doc, Namespace::Content).unwrap()["blocks"].clone()
        }
        /// Validate the batch against what the document projects, replay it, and demand the document
        /// then projects exactly what the validator expected. Returns the update it produced.
        fn run(doc: &yrs::Doc, ops: Value) -> Vec<u8> {
            let before = blocks_of(doc);
            let applied = ops::apply(
                &before,
                &json!({"ops": ops}),
                &json!({"timeMs": 1_700_000_000_000_u64}),
            )
            .unwrap();
            let blocks = doc.get_or_insert_map("blocks");
            let mut tx = doc.transact_mut();
            apply(&mut tx, &blocks, &applied.steps).unwrap();
            let update = tx.encode_update_v1();
            drop(tx);
            let after = child::project(doc, Namespace::Content).unwrap();
            assert_eq!(after["blocks"], applied.next);
            schema::validate(&after["blocks"]).unwrap();
            update
        }

        #[test]
        fn an_empty_page_of_blocks_projects_an_empty_value() {
            let doc = page();
            assert_eq!(
                child::project(&doc, Namespace::Content).unwrap()["blocks"],
                json!({})
            );
        }

        #[test]
        fn every_step_replays_to_what_the_validator_expected() {
            let doc = page();
            run(
                &doc,
                json!([
                    {"op": "insert", "id": bid(1), "type": "heading", "props": {"level": 3}, "text": "Plan 🐈"},
                    {"op": "insert", "id": bid(2), "type": "paragraph", "text": "hello world"},
                    {"op": "insert", "id": bid(3), "type": "card", "props": {"title": "Notes"}},
                    {"op": "insert", "id": bid(4), "type": "todo", "parent": bid(3), "text": "ship"},
                    {"op": "insert", "id": bid(5), "type": "table", "props": {"columns": [{"id": "a", "name": "A"}]}},
                ]),
            );
            run(
                &doc,
                json!([
                    {"op": "text", "id": bid(2), "format": {"from": 0, "to": 5, "mark": "bold", "value": true}},
                    {"op": "text", "id": bid(2), "format": {"from": 6, "to": 11, "mark": "link", "value": "https://example.com/x"}},
                    {"op": "props", "id": bid(4), "set": {"checked": true, "due": "2026-12-01"}},
                    {"op": "move", "id": bid(2), "parent": bid(3), "after": null},
                ]),
            );
            // Typing inside a marked run, astral text before it, and a whole-text set.
            run(
                &doc,
                json!([
                    {"op": "text", "id": bid(2), "replace": {"find": "ell", "with": "ELL🐈"}},
                    {"op": "text", "id": bid(1), "replace": {"find": "Plan", "with": "Roadmap"}},
                    {"op": "text", "id": bid(4), "base": "ship", "set": "ship it"},
                ]),
            );
            run(
                &doc,
                json!([
                    {"op": "table", "id": bid(5), "action": "add-row", "row": bid(6), "cells": {"a": "one"}},
                    {"op": "table", "id": bid(5), "action": "set-cell", "row": bid(6), "column": "a", "text": "one 🐈"},
                    {"op": "table", "id": bid(5), "action": "add-column", "column": {"id": "b", "name": "B"}},
                    {"op": "table", "id": bid(5), "action": "add-row", "row": bid(7)},
                    {"op": "table", "id": bid(5), "action": "set-cell", "row": bid(7), "column": "b", "text": "late"},
                    {"op": "props", "id": bid(5), "unset": ["columns"]},
                ]),
            );
            run(
                &doc,
                json!([
                    {"op": "delete", "id": bid(3)},
                    {"op": "table", "id": bid(5), "action": "remove-row", "row": bid(6)},
                ]),
            );
            run(&doc, json!([{"op": "restore", "id": bid(3)}]));
            let value = blocks_of(&doc);
            assert!(value[bid(3)].get("deleted").is_none());
            assert_eq!(value[bid(7)]["cells"]["b"]["s"], "late");
        }

        #[test]
        fn prepare_mixed_text_matches_the_independent_block_application() {
            let doc = page();
            run(
                &doc,
                json!([
                    {"op": "insert", "id": bid(1), "type": "paragraph", "text": "plain 🐈"},
                    {"op": "insert", "id": bid(2), "type": "paragraph", "text": "bold plain"},
                    {"op": "text", "id": bid(2), "format": {"from": 0, "to": 4, "mark": "bold", "value": true}},
                    {"op": "insert", "id": bid(3), "type": "paragraph", "text": "linked"},
                    {"op": "text", "id": bid(3), "format": {"from": 0, "to": 6, "mark": "link", "value": "https://example.com"}},
                ]),
            );
            let baseline = doc
                .transact()
                .encode_state_as_update_v1(&StateVector::default());
            let before = child::project(&doc, Namespace::Content).unwrap();
            let edit = StructuredEdit {
                kind: StructuredKind::Blocks,
                action: crate::page::blocks::ACTION.into(),
                body: json!({"ops": [
                    {"op": "text", "id": bid(1), "replace": {"find": "plain", "with": "still plain"}},
                    {"op": "text", "id": bid(2), "replace": {"find": "plain", "with": "unmarked"}},
                    {"op": "text", "id": bid(3), "replace": {"find": "linked", "with": "now plain"}},
                ]}),
                attribution: json!({"timeMs": 1_700_000_000_000_u64}),
            };

            // Previously the child ran the batch again to get steps, independently of the
            // application that computed the projection the parent expects.
            let steps = ops::apply(&before["blocks"], &edit.body, &edit.attribution)
                .unwrap()
                .steps;
            let blocks = doc.get_or_insert_map("blocks");
            apply(&mut doc.transact_mut(), &blocks, &steps).unwrap();
            let previous = child::project(&doc, Namespace::Content).unwrap();
            assert_eq!(
                previous["blocks"][bid(1)]["text"],
                json!({"s": "still plain 🐈", "marks": []})
            );
            assert_eq!(
                previous["blocks"][bid(2)]["text"],
                json!({"s": "bold unmarked", "marks": [{"from": 0, "to": 4, "mark": "bold"}]})
            );
            assert_eq!(
                previous["blocks"][bid(3)]["text"],
                json!({"s": "now plain", "marks": []})
            );
            validate_projection(Namespace::Content, &previous).unwrap();
            let parent = edited_structured_projection(&before, &edit).unwrap();
            assert_eq!(parent.projection, previous);
            assert_eq!(parent.block_steps.unwrap(), steps);

            let input = serde_json::to_vec(&WireContentPreparation {
                version: 1,
                baseline: URL_SAFE_NO_PAD.encode(&baseline),
                updates: Vec::<String>::new(),
                expected_base: before,
                source: "",
                publisher_agent: None::<&str>,
                layout: None,
                attachments: None::<()>,
                structured: Some(edit),
            })
            .unwrap();
            let mut output = Vec::new();
            child::prepare_content(&input, &mut output, &mut child::noop).unwrap();
            let reply: WirePreparedContent = serde_json::from_slice(&output).unwrap();
            assert_eq!(reply.projection, previous);
            assert!(
                matches!(reply.batch, WireContentBatch::Updates { updates } if updates.len() == 1)
            );
        }

        /// Two writers diverge from one page; each runs its ops; both merge the other's update, in
        /// opposite orders. Returns both projections, which must agree.
        fn diverge(base_ops: Value, one_ops: Value, two_ops: Value) -> (Value, Value) {
            let one = page();
            run(&one, base_ops);
            let base = one
                .transact()
                .encode_state_as_update_v1(&StateVector::default());
            let two = yrs::Doc::new();
            two.get_or_insert_text("html");
            two.get_or_insert_map("meta");
            two.transact_mut()
                .apply_update(Update::decode_v1(&base).unwrap())
                .unwrap();
            let from_one = run(&one, one_ops);
            let from_two = run(&two, two_ops);
            one.transact_mut()
                .apply_update(Update::decode_v1(&from_two).unwrap())
                .unwrap();
            two.transact_mut()
                .apply_update(Update::decode_v1(&from_one).unwrap())
                .unwrap();
            (blocks_of(&one), blocks_of(&two))
        }

        /// A retype racing another writer (#6742) merges, in either order, into a block that
        /// `validate` admits as it is: the reader of a build from before retype, which knows no rule
        /// for such races, opens the page. The other writer's change to the old props or marks
        /// stays with the objects the retype replaced.
        #[test]
        fn a_retype_racing_another_writer_merges_to_a_block_every_reader_admits() {
            let insert = |block_type: &str, props: Value| json!([{"op": "insert", "id": bid(1), "type": block_type, "props": props, "text": "Ship it"}]);
            let bold = json!({"op": "text", "id": bid(1), "format": {"from": 0, "to": 4, "mark": "bold", "value": true}});
            let cases = [
                // A heading turned into a paragraph while the other sets its level.
                (
                    insert("heading", json!({"level": 2})),
                    json!([{"op": "retype", "id": bid(1), "type": "paragraph"}]),
                    json!([{"op": "props", "id": bid(1), "set": {"level": 3}}]),
                    json!({"type": "paragraph", "props": {}}),
                ),
                // A to-do turned into a heading while the other checks it.
                (
                    insert("todo", json!({})),
                    json!([{"op": "retype", "id": bid(1), "type": "heading", "level": 2}]),
                    json!([{"op": "props", "id": bid(1), "set": {"checked": true}}]),
                    json!({"type": "heading", "props": {"level": 2}}),
                ),
                // A paragraph turned into code while the other mutes it and bolds a word.
                (
                    insert("paragraph", json!({})),
                    json!([{"op": "retype", "id": bid(1), "type": "code"}]),
                    json!([{"op": "props", "id": bid(1), "set": {"tone": "muted"}}, bold]),
                    json!({"type": "code", "props": {}, "text": {"s": "Ship it", "marks": []}}),
                ),
            ];
            for (base, retype, other, expect) in cases {
                for (one, two) in [(&retype, &other), (&other, &retype)] {
                    let (a, b) = diverge(base.clone(), one.clone(), two.clone());
                    assert_eq!(a, b);
                    schema::validate(&a).unwrap();
                    for (key, value) in expect.as_object().unwrap() {
                        assert_eq!(&a[bid(1)][key], value, "{key} in {a}");
                    }
                    assert_eq!(a[bid(1)]["text"]["s"], "Ship it");
                }
            }
            // Two writers turn one to-do into different types: one writer's type wins with its own
            // props, never a mix.
            let base = insert("todo", json!({"checked": true, "indent": 1}));
            let heading = json!([{"op": "retype", "id": bid(1), "type": "heading", "level": 3}]);
            let list = json!([{"op": "retype", "id": bid(1), "type": "list", "props": {"style": "number"}}]);
            for (one, two) in [(&heading, &list), (&list, &heading)] {
                let (a, b) = diverge(base.clone(), one.clone(), two.clone());
                assert_eq!(a, b);
                schema::validate(&a).unwrap();
                let expected = match a[bid(1)]["type"].as_str().unwrap() {
                    "heading" => json!({"level": 3}),
                    "list" => json!({"style": "number"}),
                    other => panic!("{other} won"),
                };
                assert_eq!(a[bid(1)]["props"], expected, "{a}");
            }
        }

        #[test]
        fn paragraph_divider_markdown_converges_against_a_text_retype() {
            let id = bid(1);
            let base = json!([{"op":"insert","id":id,"type":"paragraph","text":"Old text"}]);
            let divider = json!([{"op":"text","id":id,"replace":{"find":"Old text","with":"---"},"markdown":true}]);
            let heading = json!([{"op":"retype","id":id,"type":"heading","level":3}]);
            for (one, two) in [(&divider, &heading), (&heading, &divider)] {
                let (a, b) = diverge(base.clone(), one.clone(), two.clone());
                assert_eq!(a, b);
                schema::validate(&a).unwrap();
                assert_eq!(a[&id]["type"], "divider");
                assert!(a[&id].get("text").is_none());
            }
        }

        #[test]
        fn two_writers_converge_and_each_update_replays_alone() {
            let one = page();
            run(
                &one,
                json!([
                    {"op": "insert", "id": bid(1), "type": "paragraph", "text": "The quick brown fox jumps"},
                    {"op": "insert", "id": bid(2), "type": "paragraph", "text": "second"},
                ]),
            );
            // The page as both writers hold it before they diverge: its metadata and two blocks.
            let base = one
                .transact()
                .encode_state_as_update_v1(&StateVector::default());
            let two = yrs::Doc::new();
            two.get_or_insert_text("html");
            two.get_or_insert_map("meta");
            two.transact_mut()
                .apply_update(Update::decode_v1(&base).unwrap())
                .unwrap();
            // Concurrently: one edits a word and moves a block, the other edits another word, inserts and deletes.
            let from_one = run(
                &one,
                json!([
                    {"op": "text", "id": bid(1), "replace": {"find": "brown", "with": "red"}},
                    {"op": "move", "id": bid(2), "after": null},
                ]),
            );
            let from_two = run(
                &two,
                json!([
                    {"op": "text", "id": bid(1), "replace": {"find": "jumps", "with": "leaps"}},
                    {"op": "insert", "id": bid(3), "type": "heading", "text": "New"},
                    {"op": "delete", "id": bid(2)},
                ]),
            );
            one.transact_mut()
                .apply_update(Update::decode_v1(&from_two).unwrap())
                .unwrap();
            two.transact_mut()
                .apply_update(Update::decode_v1(&from_one).unwrap())
                .unwrap();
            let (a, b) = (blocks_of(&one), blocks_of(&two));
            assert_eq!(a, b);
            assert_eq!(a[bid(1)]["text"]["s"], "The quick red fox leaps");
            assert!(a[bid(2)].get("deleted").is_some());
            schema::validate(&a).unwrap();
            // A fresh reader that gets only the updates in order projects the same page.
            let reader = yrs::Doc::new();
            reader.get_or_insert_text("html");
            reader.get_or_insert_map("meta");
            for bytes in [&base, &from_one, &from_two] {
                reader
                    .transact_mut()
                    .apply_update(Update::decode_v1(bytes).unwrap())
                    .unwrap();
            }
            assert_eq!(
                child::project(&reader, Namespace::Content).unwrap()["blocks"],
                a
            );
        }

        #[test]
        fn rebuilding_a_projection_gives_the_same_projection() {
            let doc = page();
            run(
                &doc,
                json!([
                    {"op": "insert", "id": bid(1), "type": "paragraph", "text": "hello 🐈 world"},
                    {"op": "insert", "id": bid(2), "type": "table", "props": {"columns": [{"id": "a", "name": "A"}]}},
                    {"op": "table", "id": bid(2), "action": "add-row", "row": bid(3), "cells": {"a": "cell text"}},
                    {"op": "text", "id": bid(1), "format": {"from": 0, "to": 5, "mark": "bold", "value": true}},
                    {"op": "text", "id": bid(1), "format": {"from": 6, "to": 7, "mark": "link", "value": "https://example.com/z"}},
                    {"op": "table", "id": bid(2), "action": "set-cell", "row": bid(3), "column": "a", "text": "cell text!"},
                    {"op": "text", "id": bid(3), "cell": "a", "format": {"from": 0, "to": 4, "mark": "italic", "value": true}},
                    {"op": "insert", "id": bid(4), "type": "code", "text": "let x = 1;"},
                    {"op": "delete", "id": bid(4)},
                ]),
            );
            let original = blocks_of(&doc);
            let fresh = page();
            let map = fresh.get_or_insert_map("blocks");
            let mut tx = fresh.transact_mut();
            apply(&mut tx, &map, &rebuild(&original)).unwrap();
            drop(tx);
            assert_eq!(blocks_of(&fresh), original);
        }

        #[test]
        fn a_hand_built_wrong_shape_is_rejected() {
            let wrong: [fn(&yrs::Doc, &MapRef); 5] = [
                |doc, blocks| {
                    let mut tx = doc.transact_mut();
                    blocks.insert(&mut tx, "x", "not a map");
                },
                |doc, blocks| {
                    let mut tx = doc.transact_mut();
                    blocks.insert(
                        &mut tx,
                        "x",
                        MapPrelim::from_iter([("type", In::Any(Any::from("paragraph")))]),
                    );
                    blocks.insert(&mut tx, "y", TextPrelim::new("t"));
                },
                |doc, blocks| {
                    let mut tx = doc.transact_mut();
                    let block = blocks.insert(
                        &mut tx,
                        "x",
                        MapPrelim::from_iter([("type", In::Any(Any::from("paragraph")))]),
                    );
                    block.insert(&mut tx, "props", 5);
                },
                |doc, blocks| {
                    let mut tx = doc.transact_mut();
                    let block = blocks.insert(
                        &mut tx,
                        "x",
                        MapPrelim::from_iter([("type", In::Any(Any::from("paragraph")))]),
                    );
                    block.insert(&mut tx, "text", TextPrelim::new("t"));
                    let text = match block.get(&tx, "text") {
                        Some(Out::YText(text)) => text,
                        _ => unreachable!(),
                    };
                    let mut attrs = Attrs::new();
                    attrs.insert(Arc::from("underline"), Any::Bool(true));
                    text.format(&mut tx, 0, 1, attrs);
                },
                |doc, blocks| {
                    let mut tx = doc.transact_mut();
                    let block = blocks.insert(
                        &mut tx,
                        "x",
                        MapPrelim::from_iter([("type", In::Any(Any::from("row")))]),
                    );
                    block.insert(
                        &mut tx,
                        "cells",
                        MapPrelim::from_iter([("a", In::Any(Any::from("plain")))]),
                    );
                },
            ];
            for build in wrong {
                let doc = page();
                let blocks = doc.get_or_insert_map("blocks");
                build(&doc, &blocks);
                let txn = doc.transact();
                assert!(
                    project(&txn, &blocks).is_err()
                        || schema::validate(&project(&txn, &blocks).unwrap()).is_err()
                );
            }
            // A `blocks` root on a page without `pageType` holds nothing a page has: the emptied root
            // of a reverted page is admitted and left out of the projection, a live block is not,
            // and neither is any root on a dashboard.
            let ordinary = yrs::Doc::new();
            ordinary.get_or_insert_text("html");
            ordinary.get_or_insert_map("meta");
            let stray = ordinary.get_or_insert_map("blocks");
            let emptied = child::project(&ordinary, Namespace::Content).unwrap();
            assert!(emptied.get("blocks").is_none());
            stray.insert(&mut ordinary.transact_mut(), "x", MapPrelim::default());
            assert!(child::project(&ordinary, Namespace::Content).is_err());
            let dashboard = yrs::Doc::new();
            dashboard.get_or_insert_text("html");
            let meta = dashboard.get_or_insert_map("meta");
            dashboard.get_or_insert_map("blocks");
            meta.insert(&mut dashboard.transact_mut(), "pageType", "shell");
            assert!(child::project(&dashboard, Namespace::Content).is_err());
        }
    }
}

mod comparison {
    use super::{Any, DecodeFault, Update};
    use yrs::updates::decoder::Decode;
    /// yrs sorts update structs but writes Any maps in hash order. Sort nested map keys while
    /// preserving every encoded struct, field and delete-set entry, so two independently rebuilt
    /// checkpoints have the same compressed size. Update::PartialEq compares Item IDs only.
    struct CanonicalEncoder(yrs::updates::encoder::EncoderV1);
    impl yrs::encoding::write::Write for CanonicalEncoder {
        fn write_all(&mut self, bytes: &[u8]) {
            yrs::encoding::write::Write::write_all(&mut self.0, bytes);
        }
    }
    impl yrs::updates::encoder::Encoder for CanonicalEncoder {
        fn to_vec(self) -> Vec<u8> {
            yrs::updates::encoder::Encoder::to_vec(self.0)
        }
        fn reset_ds_cur_val(&mut self) {
            self.0.reset_ds_cur_val();
        }
        fn write_ds_clock(&mut self, clock: u32) {
            self.0.write_ds_clock(clock);
        }
        fn write_ds_len(&mut self, len: u32) {
            self.0.write_ds_len(len);
        }
        fn write_left_id(&mut self, id: &yrs::ID) {
            self.0.write_left_id(id);
        }
        fn write_right_id(&mut self, id: &yrs::ID) {
            self.0.write_right_id(id);
        }
        fn write_client(&mut self, client: yrs::ClientID) {
            self.0.write_client(client);
        }
        fn write_info(&mut self, info: u8) {
            self.0.write_info(info);
        }
        fn write_parent_info(&mut self, is_key: bool) {
            self.0.write_parent_info(is_key);
        }
        fn write_type_ref(&mut self, info: u8) {
            self.0.write_type_ref(info);
        }
        fn write_len(&mut self, len: u32) {
            self.0.write_len(len);
        }
        fn write_any(&mut self, any: &Any) {
            comparison_any(&mut self.0, any);
        }
        fn write_json(&mut self, any: &Any) {
            // Preserve EncoderV1's JSON encoding. Its map order can still differ, causing a
            // conservative false rejection; a rejected rebuild publishes nothing.
            self.0.write_json(any);
        }
        fn write_key(&mut self, key: &str) {
            self.0.write_key(key);
        }
    }
    fn comparison_any(encoder: &mut yrs::updates::encoder::EncoderV1, value: &Any) {
        use yrs::encoding::write::Write as YWrite;
        match value {
            Any::Map(map) => {
                encoder.write_u8(118);
                encoder.write_var(map.len() as u64);
                let mut entries = map.iter().collect::<Vec<_>>();
                entries.sort_unstable_by_key(|(key, _)| *key);
                for (key, value) in entries {
                    encoder.write_string(key);
                    comparison_any(encoder, value);
                }
            }
            Any::Array(items) => {
                encoder.write_u8(117);
                encoder.write_var(items.len() as u64);
                for value in items.iter() {
                    comparison_any(encoder, value);
                }
            }
            other => other.encode(encoder),
        }
    }
    pub(super) fn canonical_update(bytes: &[u8]) -> Result<Vec<u8>, DecodeFault> {
        use yrs::updates::encoder::{Encode, Encoder, EncoderV1};
        let update = Update::decode_v1(bytes).map_err(|_| DecodeFault::Rejected)?;
        let mut encoder = CanonicalEncoder(EncoderV1::new());
        update.encode(&mut encoder);
        Ok(encoder.to_vec())
    }
    pub(super) fn equivalent_update(expected: &[u8], actual: &[u8]) -> Result<(), DecodeFault> {
        if canonical_update(expected)? != canonical_update(actual)? {
            return Err(DecodeFault::Rejected);
        }
        Ok(())
    }
}
use comparison::equivalent_update;

pub(super) fn project(doc: &Doc, namespace: Namespace) -> Result<Value, DecodeFault> {
    let txn = doc.transact();
    // A page of blocks has a `blocks` root; it is absent from the document until its first block.
    let blocks_page = namespace == Namespace::Content
        && Root::<MapRef>::new("meta")
            .get(&txn)
            .and_then(|meta| meta.get(&txn, "pageType"))
            .is_some_and(|v| matches!(v, Out::Any(Any::String(s)) if &*s == "blocks"));
    let names: &[&str] = match namespace {
        Namespace::Content if blocks_page => &["html", "meta", "blocks"],
        Namespace::Content => &["html", "meta"],
        Namespace::Own => &["threads", "messages", "intents", "replies"],
    };
    // A page reverted from blocks to HTML keeps an emptied `blocks` root: a Yjs root type cannot be
    // dropped, only emptied. It is admitted on a page with no `pageType` while it holds nothing,
    // and is not part of the projection; the next epoch baseline leaves it out.
    let emptied_blocks = namespace == Namespace::Content
        && !blocks_page
        && Root::<MapRef>::new("meta")
            .get(&txn)
            .is_some_and(|meta| meta.get(&txn, "pageType").is_none())
        && Root::<MapRef>::new("blocks")
            .get(&txn)
            .is_some_and(|map| map.len(&txn) == 0)
        && Root::<TextRef>::new("blocks")
            .get(&txn)
            .is_none_or(|text| text.len(&txn) == 0);
    if txn.store().pending_update().is_some()
        || txn.store().pending_ds().is_some()
        || txn
            .root_refs()
            .any(|(name, _)| !names.contains(&name) && !(emptied_blocks && name == "blocks"))
    {
        return Err(DecodeFault::Rejected);
    }
    let mut roots = serde_json::Map::new();
    for name in names {
        if *name == "blocks" {
            let value = match Root::<MapRef>::new("blocks").get(&txn) {
                Some(map) => {
                    if Root::<TextRef>::new("blocks")
                        .get(&txn)
                        .is_some_and(|text| text.len(&txn) != 0)
                    {
                        return Err(DecodeFault::Rejected);
                    }
                    blocks_doc::project(&txn, &map)?
                }
                None => Value::Object(serde_json::Map::new()),
            };
            roots.insert("blocks".into(), value);
            continue;
        }
        // Named roots do not carry a wire-level type declaration. Inspect both
        // list and map aspects to reject mixed-type mutations of declared roots.
        let map = Root::<MapRef>::new(*name)
            .get(&txn)
            .ok_or(DecodeFault::Rejected)?;
        let text = Root::<TextRef>::new(*name)
            .get(&txn)
            .ok_or(DecodeFault::Rejected)?;
        if *name == "html" {
            if map.len(&txn) != 0
                || text.diff(&txn, |_| ()).iter().any(|d| {
                    d.attributes.is_some() || !matches!(&d.insert, Out::Any(Any::String(_)))
                })
            {
                return Err(DecodeFault::Rejected);
            }
            let source = text.get_string(&txn);
            if text.len(&txn) as usize != source.len() {
                return Err(DecodeFault::Rejected);
            }
            roots.insert((*name).into(), Value::String(source));
        } else {
            if text.len(&txn) != 0 {
                return Err(DecodeFault::Rejected);
            }
            let mut values = serde_json::Map::new();
            for (key, value) in map.iter(&txn) {
                let Out::Any(value) = value else {
                    return Err(DecodeFault::Rejected);
                };
                let value = serde_json::to_value(value).map_err(|_| DecodeFault::Rejected)?;
                if namespace == Namespace::Own && crate::threads::retired_record(name, &value) {
                    continue;
                }
                values.insert(key.into(), value);
            }
            roots.insert((*name).into(), Value::Object(values));
        }
    }
    let projection = Value::Object(roots);
    validate_projection(namespace, &projection)?;
    Ok(projection)
}
fn baseline(input: &[u8]) -> Result<(), DecodeFault> {
    let wire: WireBaseline =
        serde_json::from_slice(input).map_err(|_| DecodeFault::InvalidInput)?;
    if wire.version != 1
        || wire.work_fields.as_ref().is_some_and(|v| {
            crate::page_state::validate_work_edit(v).is_err()
                || v.as_object()
                    .is_some_and(|fields| fields.values().any(Value::is_null))
        })
        || wire
            .page_state
            .as_ref()
            .is_some_and(|v| !valid_page_state(v))
        || wire
            .icon
            .as_ref()
            .is_some_and(|v| !crate::page_state::valid_icon(v))
        || wire
            .resources
            .as_ref()
            .is_some_and(|v| !crate::resources::valid(v))
        || wire
            .creator
            .as_ref()
            .is_some_and(|v| crate::question_registry::validate_creator(v).is_err())
        || wire
            .questions
            .as_ref()
            .is_some_and(|v| crate::question_registry::validate(v).is_err())
        || wire
            .template
            .as_ref()
            .is_some_and(|v| crate::template_marks::validate_template(v).is_err())
        || wire
            .from_template
            .as_ref()
            .is_some_and(|v| crate::template_marks::validate_from(v).is_err())
        || wire.creation_recipient.as_ref().is_some_and(|v| !v.valid())
        || wire
            .original_author
            .as_deref()
            .is_some_and(|v| !valid_publisher_agent(v))
        || wire
            .publisher_agent
            .as_deref()
            .is_some_and(|v| !valid_publisher_agent(v))
    {
        return Err(DecodeFault::InvalidInput);
    }
    let digest = binary(&wire.source_digest, 32)?;
    if digest.len() != 32 || wire.title.len() > BASELINE_TITLE_BYTES {
        return Err(DecodeFault::InvalidInput);
    }
    let producing = matches!(wire.action, BaselineAction::Produce { .. });
    let expected_shell = match &wire.action {
        BaselineAction::Produce { shell, .. } => shell.clone(),
        _ => None,
    };
    let expected_blocks = match &wire.action {
        BaselineAction::Produce { blocks, .. } => blocks.clone(),
        _ => None,
    };
    let mut chunks = Vec::new();
    let (update, expected_source, expected_commitment) = match wire.action {
        BaselineAction::Produce {
            chunk_bytes,
            shell,
            blocks,
        } => {
            let source = binary(&wire.source, BASELINE_BYTES)?;
            validate_view(&source, &wire.title, &digest)?;
            let source_text =
                std::str::from_utf8(&source).map_err(|_| DecodeFault::InvalidInput)?;
            let creation = BaselineMeta {
                creator: wire.creator.as_ref(),
                questions: wire.questions.as_ref(),
                template: wire.template.as_ref(),
                from_template: wire.from_template.as_ref(),
                publisher_agent: wire.publisher_agent.as_deref(),
                original_author: wire.original_author.as_deref(),
                creation_recipient: wire.creation_recipient.as_ref(),
                layout: wire.layout.as_ref(),
                attachments: wire.attachments.as_ref(),
                work: wire.work.as_ref(),
                page_state: wire.page_state.as_ref(),
                icon: wire.icon.as_ref(),
                resources: wire.resources.as_ref(),
                work_fields: wire.work_fields.as_ref(),
                converted_at: wire.converted_at.as_ref(),
                legacy_layout: wire.legacy_layout.as_ref(),
            };
            if creation.layout.is_some_and(|layout| !layout.valid()) {
                return Err(DecodeFault::InvalidInput);
            }
            // Only team, owner and agent may be seeded on an ordinary page's first update.
            // Shells never carry work fields. Epoch copies retain the entire projection.
            if ((wire.page_state.is_some() || wire.resources.is_some())
                && (shell.is_some() || chunk_bytes.is_some()))
                || wire.work_fields.as_ref().is_some_and(|fields| {
                    shell.is_some()
                        || (chunk_bytes.is_some()
                            && fields.as_object().is_some_and(|map| {
                                map.keys()
                                    .any(|key| !matches!(key.as_str(), "team" | "owner" | "agent"))
                            }))
                })
            {
                return Err(DecodeFault::InvalidInput);
            }
            if let Some(work) = &wire.work {
                crate::work::validate(work).map_err(|_| DecodeFault::InvalidInput)?;
                if shell.is_some() || chunk_bytes.is_some() {
                    return Err(DecodeFault::InvalidInput);
                }
            }
            let update = if let Some(blocks) = &blocks {
                if shell.is_some() {
                    return Err(DecodeFault::InvalidInput);
                }
                crate::blocks::schema::validate(blocks).map_err(|_| DecodeFault::InvalidInput)?;
                let doc = Doc::new();
                let initial = fresh_baseline(Doc::new(), source_text, &wire.title, &creation);
                doc.get_or_insert_text("html");
                let meta = doc.get_or_insert_map("meta");
                // The root is made before the transaction: making it takes the doc's own.
                let map = blocks
                    .as_object()
                    .is_some_and(|all| !all.is_empty())
                    .then(|| doc.get_or_insert_map("blocks"));
                let mut tx = doc.transact_mut();
                tx.apply_update(Update::decode_v1(&initial).map_err(|_| DecodeFault::Rejected)?)
                    .map_err(|_| DecodeFault::Rejected)?;
                meta.insert(&mut tx, "pageType", "blocks");
                if let Some(map) = &map {
                    blocks_doc::apply(&mut tx, map, &blocks_doc::rebuild(blocks))?;
                }
                let update = tx.encode_state_as_update_v1(&StateVector::default());
                // A new page's first state is also its first update, as a dashboard's is.
                if chunk_bytes.is_some() {
                    if update.len() > UPDATE_BYTES {
                        return Err(DecodeFault::Rejected);
                    }
                    chunks.push(update.clone());
                }
                update
            } else if let Some(shell) = shell {
                crate::shell::validate(&shell).map_err(|_| DecodeFault::InvalidInput)?;
                if !source.is_empty() || wire.attachments.is_some() || wire.layout.is_some() {
                    return Err(DecodeFault::InvalidInput);
                }
                let doc = Doc::new();
                let initial = fresh_baseline(Doc::new(), source_text, &wire.title, &creation);
                doc.get_or_insert_text("html");
                let meta = doc.get_or_insert_map("meta");
                let mut tx = doc.transact_mut();
                tx.apply_update(Update::decode_v1(&initial).map_err(|_| DecodeFault::Rejected)?)
                    .map_err(|_| DecodeFault::Rejected)?;
                meta.insert(&mut tx, "pageType", "shell");
                meta.insert(
                    &mut tx,
                    "shell",
                    Any::from_json(&shell.to_string()).map_err(|_| DecodeFault::Rejected)?,
                );
                let update = tx.encode_state_as_update_v1(&StateVector::default());
                if chunk_bytes.is_some() {
                    if update.len() > UPDATE_BYTES {
                        return Err(DecodeFault::Rejected);
                    }
                    chunks.push(update.clone());
                }
                update
            } else {
                match chunk_bytes {
                    Some(size) if (1024..=UPDATE_BYTES - 1024).contains(&size) => {
                        let doc = Doc::new();
                        chunks = chunked_baseline(&doc, source_text, &wire.title, &creation, size);
                        doc.transact()
                            .encode_state_as_update_v1(&StateVector::default())
                    }
                    Some(_) => return Err(DecodeFault::InvalidInput),
                    None => fresh_baseline(Doc::new(), source_text, &wire.title, &creation),
                }
            };
            (update, Some(source), None)
        }
        BaselineAction::Verify { update, commitment } => {
            // Verification transmits the update once. Materialized source must
            // match the authenticated fold's digest before commitment admission.
            if !wire.source.is_empty() {
                return Err(DecodeFault::InvalidInput);
            }
            (
                binary(&update, BASELINE_UPDATE_BYTES)?,
                None,
                Some(binary(&commitment, 32)?),
            )
        }
    };
    if update.len() > BASELINE_UPDATE_BYTES {
        return Err(DecodeFault::Rejected);
    }
    // Decode into a second fresh document. Exact text, title, roots, types and
    // absence of pending dependencies must agree before returning any result.
    let doc = Doc::new();
    doc.get_or_insert_text("html");
    doc.get_or_insert_map("meta");
    doc.transact_mut()
        .apply_update(Update::decode_v1(&update).map_err(|_| DecodeFault::Rejected)?)
        .map_err(|_| DecodeFault::Rejected)?;
    let projection = project(&doc, Namespace::Content)?;
    if producing && projection["meta"].get("shell") != expected_shell.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing && projection.get("blocks") != expected_blocks.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing && projection["meta"].get("pageState") != wire.page_state.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing
        && (projection["meta"].get("icon") != wire.icon.as_ref()
            || projection["meta"].get("resources") != wire.resources.as_ref())
    {
        return Err(DecodeFault::Rejected);
    }
    if producing
        && crate::page_state::WORK_FIELDS.into_iter().any(|key| {
            projection["meta"].get(key)
                != wire.work_fields.as_ref().and_then(|fields| fields.get(key))
        })
    {
        return Err(DecodeFault::Rejected);
    }
    if producing && projection["meta"].get("convertedAt") != wire.converted_at.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing && projection["meta"].get("legacyLayout") != wire.legacy_layout.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing && projection["meta"].get("work") != wire.work.as_ref() {
        return Err(DecodeFault::Rejected);
    }
    if producing
        && (projection["meta"].get("creator") != wire.creator.as_ref()
            || projection["meta"].get("questions") != wire.questions.as_ref()
            || projection["meta"].get("template") != wire.template.as_ref()
            || projection["meta"].get("fromTemplate") != wire.from_template.as_ref())
    {
        return Err(DecodeFault::Rejected);
    }
    let source_text = projection["html"].as_str().ok_or(DecodeFault::Rejected)?;
    validate_view(source_text.as_bytes(), &wire.title, &digest)?;
    if projection["meta"]["title"].as_str() != Some(wire.title.as_str())
        || (producing
            && (projection["meta"]["publisherAgent"].as_str() != wire.publisher_agent.as_deref()
                || projection["meta"]["originalAuthor"].as_str()
                    != wire.original_author.as_deref()))
        || (producing
            && (projection["meta"].get("layout").and_then(Value::as_str)
                != wire.layout.as_ref().map(|v| v.kind.as_str())
                || projection["meta"]
                    .get("layoutReason")
                    .and_then(Value::as_str)
                    != wire.layout.as_ref().and_then(|v| v.reason.as_deref())))
        || (producing
            && projection["meta"].get("creationRecipient")
                != wire
                    .creation_recipient
                    .as_ref()
                    .map(|v| serde_json::to_value(v).expect("typed recipient"))
                    .as_ref())
        || expected_source.is_some_and(|source| source != source_text.as_bytes())
        || (producing
            && projection["meta"].get("attachments")
                != wire
                    .attachments
                    .as_ref()
                    .map(|v| serde_json::to_value(v).expect("typed attachments"))
                    .as_ref())
    {
        return Err(DecodeFault::Rejected);
    }
    if !chunks.is_empty() {
        // The ordered updates alone must rebuild the same page.
        let replay = Doc::new();
        replay.get_or_insert_text("html");
        replay.get_or_insert_map("meta");
        for chunk in &chunks {
            if chunk.len() > UPDATE_BYTES {
                return Err(DecodeFault::Rejected);
            }
            replay
                .transact_mut()
                .apply_update(Update::decode_v1(chunk).map_err(|_| DecodeFault::Rejected)?)
                .map_err(|_| DecodeFault::Rejected)?;
        }
        if project(&replay, Namespace::Content)? != projection {
            return Err(DecodeFault::Rejected);
        }
    }
    let commitment = baseline_commitment(source_text.as_bytes(), &update)?;
    if expected_commitment.is_some_and(|expected| expected.as_slice() != commitment) {
        return Err(DecodeFault::Rejected);
    }
    write_reply(&WireBaselineResult {
        version: 1,
        input_hash: URL_SAFE_NO_PAD.encode(Sha256::digest(input)),
        source_digest: URL_SAFE_NO_PAD.encode(digest),
        commitment: URL_SAFE_NO_PAD.encode(commitment),
        update: URL_SAFE_NO_PAD.encode(update),
        chunks: chunks
            .iter()
            .map(|chunk| URL_SAFE_NO_PAD.encode(chunk))
            .collect(),
        memory_limit: memory_limit(),
        pid: std::process::id(),
    })
}
/// The page as ordered updates, each inserting at most `size` bytes of text, so that none exceeds
/// the update limit. The first also sets the title and the publisher label.
fn chunked_baseline(
    doc: &Doc,
    source: &str,
    title: &str,
    creation: &BaselineMeta,
    size: usize,
) -> Vec<Vec<u8>> {
    let html = doc.get_or_insert_text("html");
    let meta = doc.get_or_insert_map("meta");
    let mut updates = Vec::new();
    let mut rest = source;
    let mut first = true;
    while first || !rest.is_empty() {
        let mut cut = rest.len().min(size);
        while !rest.is_char_boundary(cut) {
            cut -= 1;
        }
        let (piece, tail) = rest.split_at(cut);
        let mut txn = doc.transact_mut();
        let end = html.len(&txn);
        html.insert(&mut txn, end, piece);
        if first {
            meta.insert(&mut txn, "title", title);
            creation.insert(&meta, &mut txn);
        }
        updates.push(txn.encode_update_v1());
        rest = tail;
        first = false;
    }
    updates
}
/// The optional metadata a creation baseline carries beside its title.
struct BaselineMeta<'a> {
    creator: Option<&'a Value>,
    questions: Option<&'a Value>,
    template: Option<&'a Value>,
    from_template: Option<&'a Value>,
    publisher_agent: Option<&'a str>,
    original_author: Option<&'a str>,
    creation_recipient: Option<&'a CreationRecipient>,
    layout: Option<&'a crate::decoder::PageLayout>,
    attachments: Option<&'a tmt_colab_model::attachment::DocumentAttachments>,
    work: Option<&'a Value>,
    page_state: Option<&'a Value>,
    icon: Option<&'a Value>,
    resources: Option<&'a Value>,
    work_fields: Option<&'a Value>,
    converted_at: Option<&'a Value>,
    legacy_layout: Option<&'a Value>,
}
impl BaselineMeta<'_> {
    fn insert(&self, meta: &MapRef, txn: &mut TransactionMut) {
        if let Some(fields) = self.work_fields.and_then(Value::as_object) {
            for (key, value) in fields {
                meta.insert(
                    txn,
                    key.as_str(),
                    Any::from_json(&value.to_string()).expect("validated work field"),
                );
            }
        }
        for (key, value) in [
            ("creator", self.creator),
            ("questions", self.questions),
            ("template", self.template),
            ("fromTemplate", self.from_template),
            ("pageState", self.page_state),
            ("icon", self.icon),
            ("resources", self.resources),
            ("convertedAt", self.converted_at),
            ("legacyLayout", self.legacy_layout),
        ] {
            if let Some(value) = value {
                meta.insert(
                    txn,
                    key,
                    Any::from_json(&value.to_string()).expect("validated metadata"),
                );
            }
        }
        if let Some(agent) = self.publisher_agent {
            meta.insert(txn, "publisherAgent", agent);
        }
        if let Some(author) = self.original_author {
            meta.insert(txn, "originalAuthor", author);
        }
        if let Some(recipient) = self.creation_recipient {
            meta.insert(txn, "creationRecipient", recipient_any(recipient));
        }
        if let Some(layout) = self.layout {
            meta.insert(txn, "layout", layout.kind.as_str());
            if let Some(reason) = &layout.reason {
                meta.insert(txn, "layoutReason", reason.as_str());
            }
        }
        if let Some(attachments) = self.attachments {
            meta.insert(
                txn,
                "attachments",
                Any::from_json(&serde_json::to_string(attachments).expect("typed attachments"))
                    .expect("inert attachments"),
            );
        }
        if let Some(work) = self.work {
            meta.insert(
                txn,
                "work",
                Any::from_json(&work.to_string()).expect("inert work"),
            );
        }
    }
}
fn fresh_baseline(doc: Doc, source: &str, title: &str, creation: &BaselineMeta) -> Vec<u8> {
    let html = doc.get_or_insert_text("html");
    let meta = doc.get_or_insert_map("meta");
    let mut txn = doc.transact_mut();
    html.insert(&mut txn, 0, source);
    meta.insert(&mut txn, "title", title);
    creation.insert(&meta, &mut txn);
    txn.encode_state_as_update_v1(&StateVector::default())
}
fn recipient_any(recipient: &CreationRecipient) -> Any {
    Any::Map(std::sync::Arc::new(std::collections::HashMap::from([
        (
            "machineId".to_owned(),
            Any::String(recipient.machine_id.clone().into()),
        ),
        (
            "agentId".to_owned(),
            Any::String(recipient.agent_id.clone().into()),
        ),
    ])))
}

#[cfg(test)]
mod baseline_tests {
    use super::*;
    #[test]
    fn fresh_baseline_matches_independent_update_v1_vectors() {
        let vectors: Value = serde_json::from_str(include_str!(
            "../../../../contracts/vectors/baseline-v1.json"
        ))
        .unwrap();
        for vector in vectors.as_array().unwrap() {
            let source = vector["source"].as_str().unwrap();
            let title = vector["title"].as_str().unwrap();
            let recipient = vector
                .get("creationRecipient")
                .map(|v| serde_json::from_value::<CreationRecipient>(v.clone()).unwrap());
            let layout = vector["layout"]
                .as_str()
                .map(|kind| crate::decoder::PageLayout {
                    kind: crate::decoder::LayoutKind::parse(kind).unwrap(),
                    reason: vector["layoutReason"].as_str().map(str::to_owned),
                });
            let update = fresh_baseline(
                Doc::with_client_id(1159),
                source,
                title,
                &BaselineMeta {
                    page_state: None,
                    icon: None,
                    resources: None,
                    work_fields: None,
                    converted_at: None,
                    legacy_layout: None,
                    creator: None,
                    questions: None,
                    template: None,
                    from_template: None,
                    publisher_agent: vector["publisherAgent"].as_str(),
                    original_author: vector["originalAuthor"].as_str(),
                    creation_recipient: recipient.as_ref(),
                    layout: layout.as_ref(),
                    attachments: None,
                    work: None,
                },
            );
            let encoded = URL_SAFE_NO_PAD.encode(&update);
            let expected_commitment = if encoded == vector["update"] {
                &vector["commitment"]
            } else {
                assert_eq!(encoded, vector["alternateUpdate"]);
                &vector["alternateCommitment"]
            };
            assert_eq!(
                URL_SAFE_NO_PAD.encode(Sha256::digest(source.as_bytes())),
                vector["sourceDigest"]
            );
            assert_eq!(
                URL_SAFE_NO_PAD.encode(baseline_commitment(source.as_bytes(), &update).unwrap()),
                *expected_commitment
            );
        }
    }
}

#[cfg(test)]
mod content_preparation_tests {
    use super::*;
    #[test]
    fn causal_replay_rejects_unordered_unresolved_and_wrong_projection_with_a_positive_control() {
        let doc = Doc::with_client_id(123);
        let html = doc.get_or_insert_text("html");
        doc.get_or_insert_map("meta")
            .insert(&mut doc.transact_mut(), "title", "T");
        html.insert(&mut doc.transact_mut(), 0, "old");
        let baseline = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let mut first = doc.transact_mut();
        html.remove_range(&mut first, 0, 3);
        html.insert(&mut first, 0, "A");
        let a = first.encode_update_v1();
        drop(first);
        let mut second = doc.transact_mut();
        html.insert(&mut second, 1, "B");
        let b = second.encode_update_v1();
        drop(second);
        let expected = serde_json::json!({"html":"AB","meta":{"title":"T"}});
        replay_content(&baseline, &[], &[a.clone(), b.clone()], &expected).unwrap();
        assert!(replay_content(&baseline, &[], &[b.clone(), a.clone()], &expected).is_err());
        assert!(replay_content(&baseline, &[], &[b], &expected).is_err());
        assert!(replay_content(&baseline, &[], &[a], &expected).is_err());
    }

    #[test]
    fn reply_final_cap_precedes_output_and_serialization_failure_discards_partial_bytes() {
        struct Ascii(usize);
        impl std::fmt::Display for Ascii {
            fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                const CHUNK: &str = concat!(
                    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
                );
                for _ in 0..self.0 / CHUNK.len() {
                    f.write_str(CHUNK)?;
                }
                f.write_str(&CHUNK[..self.0 % CHUNK.len()])
            }
        }
        impl Serialize for Ascii {
            fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                serializer.collect_str(self)
            }
        }
        #[derive(Default)]
        struct Count(usize);
        impl Write for Count {
            fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
                self.0 += bytes.len();
                Ok(bytes.len())
            }
            fn flush(&mut self) -> std::io::Result<()> {
                Ok(())
            }
        }
        // Only the unchanged production Vec holds the large serialized reply.
        // Quotes contribute two bytes; the oracle and destination allocate none.
        for (characters, accepted) in [(STREAM_BYTES - 2, true), (STREAM_BYTES - 1, false)] {
            let mut writer = Count::default();
            let mut events = Vec::new();
            let result = write_reply_with(&Ascii(characters), &mut writer, &mut |s, e, n| {
                events.push((s, e, n));
            });
            assert_eq!(result.is_ok(), accepted);
            assert_eq!(writer.0, if accepted { STREAM_BYTES } else { 0 });
            assert_eq!(
                events.last(),
                Some(&if accepted {
                    (Stage::ReplyWrite, CheckpointBoundary::Leave, STREAM_BYTES)
                } else {
                    (Stage::ReplySerialize, CheckpointBoundary::Enter, 0)
                })
            );
            if !accepted {
                assert!(matches!(result, Err(DecodeFault::InvalidOutput)));
            }
        }
        struct Broken;
        impl Serialize for Broken {
            fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                use serde::ser::SerializeSeq;
                let mut seq = serializer.serialize_seq(Some(2))?;
                seq.serialize_element("private partial reply")?;
                Err(serde::ser::Error::custom("serialization failed"))
            }
        }
        let mut writer = Count::default();
        let mut events = Vec::new();
        assert!(matches!(
            write_reply_with(&Broken, &mut writer, &mut |s, e, n| events.push((s, e, n))),
            Err(DecodeFault::InvalidOutput)
        ));
        assert_eq!(writer.0, 0);
        assert_eq!(
            events,
            [(Stage::ReplySerialize, CheckpointBoundary::Enter, 0)]
        );
    }

    #[test]
    fn reply_write_failure_preserves_original_error_and_has_no_completed_write_checkpoint() {
        struct Partial(usize);
        impl Write for Partial {
            fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
                if self.0 == 0 {
                    self.0 = bytes.len().min(3);
                    Ok(self.0)
                } else {
                    Err(std::io::Error::other("private writer failure"))
                }
            }
            fn flush(&mut self) -> std::io::Result<()> {
                Ok(())
            }
        }
        let mut writer = Partial(0);
        let mut events = Vec::new();
        assert!(matches!(
            write_reply_with(&"abcdef", &mut writer, &mut |s, e, n| events
                .push((s, e, n))),
            Err(DecodeFault::InvalidOutput)
        ));
        assert_eq!(writer.0, 3);
        assert_eq!(
            events.last(),
            Some(&(Stage::ReplyWrite, CheckpointBoundary::Enter, 0))
        );
        assert!(
            !events
                .iter()
                .any(|v| v.0 == Stage::ReplyWrite && v.1 == CheckpointBoundary::Leave)
        );
    }
}

#[cfg(test)]
mod projection_reuse_tests {
    use super::*;

    #[test]
    fn unchanged_content_and_own_projection_matches_independent_values_after_merge() {
        for namespace in [Namespace::Content, Namespace::Own] {
            let doc = Doc::with_client_id(818);
            let expected = match namespace {
                Namespace::Content => {
                    doc.get_or_insert_text("html")
                        .insert(&mut doc.transact_mut(), 0, "old 🐈\n");
                    let meta = doc.get_or_insert_map("meta");
                    meta.insert(&mut doc.transact_mut(), "title", "T");
                    meta.insert(&mut doc.transact_mut(), "publisherAgent", "agent");
                    serde_json::json!({"html":"old 🐈\n","meta":{"title":"T","publisherAgent":"agent"}})
                }
                Namespace::Own => {
                    for name in ["threads", "messages", "intents", "replies"] {
                        doc.get_or_insert_map(name);
                    }
                    doc.get_or_insert_map("threads").insert(
                        &mut doc.transact_mut(),
                        "legacy",
                        "retained 🐈",
                    );
                    serde_json::json!({"threads":{"legacy":"retained 🐈"},"messages":{},"intents":{},"replies":{}})
                }
            };
            let original = doc
                .transact()
                .encode_state_as_update_v1(&StateVector::default());
            let admitted = project(&doc, namespace).unwrap();
            let merged = yrs::merge_updates_v1([original.as_slice()]).unwrap();
            assert_eq!(admitted, expected);
            assert_eq!(project(&doc, namespace).unwrap(), admitted);
            let reader = Doc::new();
            match namespace {
                Namespace::Content => {
                    reader.get_or_insert_text("html");
                    reader.get_or_insert_map("meta");
                }
                Namespace::Own => {
                    for name in ["threads", "messages", "intents", "replies"] {
                        reader.get_or_insert_map(name);
                    }
                }
            }
            reader
                .transact_mut()
                .apply_update(Update::decode_v1(&merged).unwrap())
                .unwrap();
            assert_eq!(project(&reader, namespace).unwrap(), admitted);
            assert_eq!(
                doc.transact()
                    .encode_state_as_update_v1(&StateVector::default()),
                original
            );
        }
    }

    #[test]
    fn replay_update_guard_accepts_a_different_any_map_key_order() {
        use std::{collections::HashMap, sync::Arc};
        use yrs::encoding::write::Write as YWrite;
        fn map_bytes(entries: &[(&str, &str)]) -> Vec<u8> {
            let mut bytes = Vec::new();
            bytes.write_u8(118);
            bytes.write_var(entries.len() as u64);
            for (key, value) in entries {
                bytes.write_string(key);
                Any::from(*value).encode(&mut bytes);
            }
            bytes
        }
        let doc = Doc::with_client_id(54560);
        let mut fields = HashMap::new();
        fields.insert("a".to_owned(), Any::from("one"));
        fields.insert("b".to_owned(), Any::from("two"));
        doc.get_or_insert_map("meta").insert(
            &mut doc.transact_mut(),
            "info",
            Any::Map(Arc::new(fields)),
        );
        let first = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let ascending = map_bytes(&[("a", "one"), ("b", "two")]);
        let descending = map_bytes(&[("b", "two"), ("a", "one")]);
        let (position, replacement) =
            if let Some(pos) = first.windows(ascending.len()).position(|v| v == ascending) {
                (pos, &descending)
            } else {
                (
                    first
                        .windows(descending.len())
                        .position(|v| v == descending)
                        .expect("encoded map"),
                    &ascending,
                )
            };
        let mut second = first.clone();
        second[position..position + replacement.len()].copy_from_slice(replacement);
        assert_ne!(first, second);
        assert!(Update::decode_v1(&second).is_ok());
        assert!(equivalent_update(&first, &second).is_ok());
    }

    #[test]
    fn replay_update_guard_rejects_a_different_struct_identity() {
        let encode = |client| {
            let doc = Doc::with_client_id(client);
            doc.get_or_insert_text("html")
                .insert(&mut doc.transact_mut(), 0, "same");
            let txn = doc.transact();
            txn.encode_state_as_update_v1(&StateVector::default())
        };
        assert!(matches!(
            equivalent_update(&encode(54563), &encode(54564)),
            Err(DecodeFault::Rejected)
        ));
    }

    #[test]
    fn replay_update_guard_rejects_a_dropped_delete_set() {
        let mut options = yrs::Options::with_client_id(yrs::ClientID::new(54561));
        options.skip_gc = true;
        let doc = Doc::with_options(options);
        let html = doc.get_or_insert_text("html");
        html.insert(&mut doc.transact_mut(), 0, "abcd");
        let no_delete = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        html.remove_range(&mut doc.transact_mut(), 0, 4);
        let deleted = doc
            .transact()
            .encode_state_as_update_v1(&StateVector::default());
        let before = Update::decode_v1(&no_delete).unwrap();
        let after = Update::decode_v1(&deleted).unwrap();
        assert_eq!(before.state_vector(), after.state_vector());
        assert_eq!(before.insertions(true), after.insertions(true));
        assert_ne!(before.delete_set(), after.delete_set());
        assert!(equivalent_update(&deleted, &deleted).is_ok());
        assert!(matches!(
            equivalent_update(&deleted, &no_delete),
            Err(DecodeFault::Rejected)
        ));
    }

    #[test]
    fn replay_update_guard_rejects_changed_struct_at_the_same_clocks() {
        let encode = |text: &str| {
            let doc = Doc::with_client_id(54562);
            doc.get_or_insert_text("html")
                .insert(&mut doc.transact_mut(), 0, text);
            let txn = doc.transact();
            txn.encode_state_as_update_v1(&StateVector::default())
        };
        let expected = encode("abcd");
        let changed = encode("wxyz");
        let left = Update::decode_v1(&expected).unwrap();
        let right = Update::decode_v1(&changed).unwrap();
        assert_eq!(left.state_vector(), right.state_vector());
        assert_eq!(left.delete_set(), right.delete_set());
        assert!(matches!(
            equivalent_update(&expected, &changed),
            Err(DecodeFault::Rejected)
        ));
    }

    #[test]
    fn projection_rejects_foreign_and_mixed_roots_and_is_fresh_after_edit() {
        let doc = Doc::with_client_id(819);
        let html = doc.get_or_insert_text("html");
        html.insert(&mut doc.transact_mut(), 0, "old");
        doc.get_or_insert_map("meta")
            .insert(&mut doc.transact_mut(), "title", "T");
        let before = project(&doc, Namespace::Content).unwrap();
        html.insert(&mut doc.transact_mut(), 3, " new");
        let after = project(&doc, Namespace::Content).unwrap();
        assert_eq!(before["html"], "old");
        assert_eq!(after["html"], "old new");
        assert_eq!(before["meta"], after["meta"]);
        doc.get_or_insert_map("html")
            .insert(&mut doc.transact_mut(), "mixed", "bad");
        assert!(matches!(
            project(&doc, Namespace::Content),
            Err(DecodeFault::Rejected)
        ));
        let own = Doc::new();
        for name in ["threads", "messages", "intents", "replies"] {
            own.get_or_insert_map(name);
        }
        assert!(project(&own, Namespace::Own).is_ok());
        own.get_or_insert_map("foreign")
            .insert(&mut own.transact_mut(), "x", "bad");
        assert!(matches!(
            project(&own, Namespace::Own),
            Err(DecodeFault::Rejected)
        ));
    }
}
