//! Owner-local observations of Mermaid's draw. A report cannot modify a page or assert its source.
use super::{BlocksPage, Fault, current_token, hex};
use crate::{Result, keyring::Keyring, store::Store};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::collections::{BTreeMap, BTreeSet};
use tmt_colab_model::{crypto, values};

pub(crate) const REPORT_BYTES: usize = 128 * 1024;
const REPORT_ITEMS: usize = 32;
const REASON_BYTES: usize = 3072;

#[derive(Clone, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(tag = "status", rename_all = "kebab-case", deny_unknown_fields)]
pub(crate) enum Draw {
    Drawn {},
    Failed {
        reason: String,
        #[serde(skip_serializing_if = "Option::is_none")]
        line: Option<u32>,
    },
}

impl Draw {
    fn valid(&self) -> bool {
        match self {
            Self::Drawn {} => true,
            Self::Failed { reason, line } => {
                !reason.trim().is_empty()
                    && reason.len() <= REASON_BYTES
                    && !reason
                        .chars()
                        .any(|c| c.is_control() && !matches!(c, '\n' | '\t'))
                    && line.is_none_or(|line| (1..=16_384).contains(&line))
            }
        }
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub(crate) struct Report {
    pub page_id: String,
    observations: Vec<Observation>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Observation {
    block_id: String,
    source_sha256: String,
    draw: Draw,
}

impl Report {
    pub(crate) fn parse(body: &[u8]) -> Result<Self> {
        if body.len() > REPORT_BYTES {
            return Err(Fault::Capacity.into());
        }
        let report = serde_json::from_slice::<Self>(body).map_err(|_| Fault::Invalid)?;
        values::generated_id(&report.page_id)?;
        let mut seen = BTreeSet::new();
        if report.observations.is_empty() || report.observations.len() > REPORT_ITEMS {
            return Err(Fault::Invalid.into());
        }
        for item in &report.observations {
            values::generated_id(&item.block_id)?;
            if !seen.insert(&item.block_id)
                || item.source_sha256.len() != 64
                || !item
                    .source_sha256
                    .bytes()
                    .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
                || !item.draw.valid()
            {
                return Err(Fault::Invalid.into());
            }
        }
        Ok(report)
    }
}

fn sources(blocks: &Value) -> BTreeMap<&str, [u8; 32]> {
    blocks
        .as_object()
        .into_iter()
        .flatten()
        .filter_map(|(id, block)| {
            (block["type"] == "diagram" && block.get("deleted").is_none())
                .then(|| block["text"]["s"].as_str())
                .flatten()
                .map(|source| (id.as_str(), crypto::digest(source.as_bytes())))
        })
        .collect()
}

/// The caller has admitted a live owner device. The current-token check fences the verified
/// blocks read against a write committing between the fold and this owner-local transaction.
pub(crate) fn record(
    store: &mut Store,
    key: &Keyring,
    page: &BlocksPage,
    report: &Report,
) -> Result<usize> {
    if page.page_id != report.page_id {
        return Err(Fault::Invalid.into());
    }
    let current = sources(&page.blocks);
    store.project_transaction(&key.space_id, &key.owner_public(), |tx| {
        if current_token(tx, key, &page.page_id)? != page.revision {
            return Err(Fault::StaleBase.into());
        }
        tx.retain_diagram_draws(&page.page_id, &page.epoch, &current)?;
        let mut admitted = 0;
        for item in &report.observations {
            if let Some(digest) = current.get(item.block_id.as_str())
                && item.source_sha256 == hex(digest)
            {
                tx.put_diagram_draw(
                    &page.page_id,
                    &page.epoch,
                    &item.block_id,
                    digest,
                    &item.draw,
                )?;
                admitted += 1;
            }
        }
        Ok(admitted)
    })
}

/// Only live diagram IDs appear. A report for an older epoch or source reads as unobserved.
pub fn statuses(
    store: &Store,
    key: &Keyring,
    page: &BlocksPage,
) -> Result<BTreeMap<String, Value>> {
    let current = sources(&page.blocks);
    if current.is_empty() {
        return Ok(BTreeMap::new());
    }
    let saved = store.owner_read(&key.space_id, &key.owner_public(), |tx| {
        tx.diagram_draws(&page.page_id, &page.epoch)
    })?;
    Ok(current
        .into_iter()
        .map(|(id, digest)| {
            let status = saved
                .get(id)
                .filter(|(saved_digest, _)| saved_digest.as_slice() == digest)
                .map_or_else(|| json!({"status":"not-checked"}), |(_, draw)| json!(draw));
            (id.to_owned(), status)
        })
        .collect())
}

/// Human rendering keeps reason text on its own line only in the JSON report.
pub fn status_label(status: &Value) -> String {
    match status["status"].as_str() {
        Some("drawn") => "drawn".into(),
        Some("failed") => {
            let line = status["line"]
                .as_u64()
                .map_or_else(String::new, |n| format!(" at line {n}"));
            let reason = status["reason"]
                .as_str()
                .unwrap_or_default()
                .split_whitespace()
                .collect::<Vec<_>>()
                .join(" ");
            format!("draw failed{line}: {reason}")
        }
        _ => "not checked yet".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const PAGE: &str = "00000000-0000-4000-8000-000000000001";
    const BLOCK: &str = "00000000-0000-4000-8000-000000000002";

    fn report(observations: Vec<Value>) -> Result<Report> {
        Report::parse(&serde_json::to_vec(
            &json!({"pageId": PAGE, "observations": observations}),
        )?)
    }

    #[test]
    fn accepts_only_bounded_observations_for_distinct_block_ids() {
        let good = json!({"blockId":BLOCK, "sourceSha256":"ab".repeat(32),
          "draw":{"status":"failed","reason":"Unexpected token\nExpected a node","line":2}});
        assert!(report(vec![good.clone()]).is_ok());
        assert!(report(vec![good.clone(), good.clone()]).is_err());
        assert!(report(Vec::new()).is_err());

        for draw in [
            json!({"status":"not-checked"}),
            json!({"status":"drawn","reason":"unexpected"}),
            json!({"status":"failed","reason":"\u{1b}[0m"}),
            json!({"status":"failed","reason":"x".repeat(REASON_BYTES + 1)}),
            json!({"status":"failed","reason":"syntax","line":0}),
        ] {
            let mut invalid = good.clone();
            invalid["draw"] = draw;
            assert!(report(vec![invalid.clone()]).is_err(), "{invalid}");
        }
        let mut source_claim = good;
        source_claim["source"] = json!("a browser must never be able to send source");
        assert!(report(vec![source_claim]).is_err());
    }

    #[test]
    fn fingerprints_only_the_exact_source_of_live_diagram_blocks() {
        let mut blocks = json!({
            BLOCK: {"type":"diagram","text":{"s":"flowchart LR\n  A"}},
            "old": {"type":"diagram","deleted":true,"text":{"s":"flowchart LR\n  A"}},
            "quote": {"type":"text","text":{"s":"flowchart LR\n  A"}}
        });
        let digest = crypto::digest(b"flowchart LR\n  A");
        assert_eq!(sources(&blocks), BTreeMap::from([(BLOCK, digest)]));
        blocks[BLOCK]["text"]["s"] = json!("flowchart LR\n  B");
        assert_ne!(sources(&blocks)[BLOCK], digest);
    }
}
