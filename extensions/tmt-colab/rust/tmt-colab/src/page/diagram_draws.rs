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
#[serde(untagged)]
pub(crate) enum Request {
    Draw(Report),
    Claim(Claim),
}

impl Request {
    pub(crate) fn parse(body: &[u8]) -> Result<Self> {
        if body.len() > REPORT_BYTES {
            return Err(Fault::Capacity.into());
        }
        let request = serde_json::from_slice::<Self>(body).map_err(|_| Fault::Invalid)?;
        values::generated_id(request.page_id())?;
        match &request {
            Self::Draw(report) => report.validate()?,
            Self::Claim(claim) => {
                values::generated_id(&claim.block_id)?;
                values::generated_id(&claim.nonce)?;
                values::core_id(&claim.agent)?;
                if !valid_digest(&claim.source_sha256) {
                    return Err(Fault::Invalid.into());
                }
            }
        }
        Ok(request)
    }

    pub(crate) fn page_id(&self) -> &str {
        match self {
            Self::Draw(report) => &report.page_id,
            Self::Claim(claim) => &claim.page_id,
        }
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub(crate) struct Claim {
    page_id: String,
    block_id: String,
    source_sha256: String,
    agent: String,
    nonce: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct DrawResult {
    pub accepted: usize,
    notices: Vec<Notice>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
struct Notice {
    block_id: String,
    source_sha256: String,
    agent: String,
    operation_id: String,
    reason: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    line: Option<u32>,
}

fn valid_digest(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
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
    #[cfg(test)]
    pub(crate) fn parse(body: &[u8]) -> Result<Self> {
        match Request::parse(body)? {
            Request::Draw(report) => Ok(report),
            Request::Claim(_) => Err(Fault::Invalid.into()),
        }
    }

    fn validate(&self) -> Result<()> {
        let mut seen = BTreeSet::new();
        if self.observations.is_empty() || self.observations.len() > REPORT_ITEMS {
            return Err(Fault::Invalid.into());
        }
        for item in &self.observations {
            values::generated_id(&item.block_id)?;
            if !seen.insert(&item.block_id)
                || !valid_digest(&item.source_sha256)
                || !item.draw.valid()
            {
                return Err(Fault::Invalid.into());
            }
        }
        Ok(())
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

/// Prefer the trusted parent projection. Moving, deleting and restoring unchanged source,
/// changing a title, and dropped text hunks never attribute creation to another agent.
pub(crate) fn changed_sources(before: &Value, after: &Value) -> BTreeMap<String, String> {
    after
        .as_object()
        .into_iter()
        .flatten()
        .filter_map(|(id, next)| {
            let previous = &before[id];
            if next["type"] != "diagram"
                || next.get("deleted").is_some()
                || (previous["type"] == "diagram" && previous["text"]["s"] == next["text"]["s"])
            {
                return None;
            }
            next["text"]["s"]
                .as_str()
                .map(|source| (id.clone(), hex(&crypto::digest(source.as_bytes()))))
        })
        .collect()
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct WriterStamp {
    agent: Option<String>,
    sources: BTreeMap<String, String>,
    signature: String,
}

impl WriterStamp {
    fn input(&self, job: &crate::publication::SignedJob) -> tmt_colab_model::Result<Vec<u8>> {
        let sources = serde_json::to_vec(&self.sources).map_err(|_| tmt_colab_model::Invalid)?;
        tmt_colab_model::framing::frame(&[
            b"tmt-colab-diagram-writer-v1",
            job.signature.as_bytes(),
            self.agent.as_deref().unwrap_or_default().as_bytes(),
            &sources,
        ])
    }

    pub(crate) fn sign(
        key: &Keyring,
        job: &crate::publication::SignedJob,
        agent: Option<&str>,
        sources: BTreeMap<String, String>,
    ) -> Result<Option<Self>> {
        if sources.is_empty() {
            return Ok(None);
        }
        let mut stamp = Self {
            agent: agent.map(str::to_owned),
            sources,
            signature: String::new(),
        };
        stamp.signature = values::encode_binary(&key.sign_local_intent(&stamp.input(job)?)?);
        Ok(Some(stamp))
    }

    pub(crate) fn verify(
        &self,
        job: &crate::publication::SignedJob,
        author: &[u8],
    ) -> tmt_colab_model::Result<()> {
        if job.manifest.kind != crate::publication::PublicationKind::Content
            || self.sources.is_empty()
            || self.sources.len() > crate::limits::BLOCK_BATCH_OPS
            || self
                .agent
                .as_deref()
                .is_some_and(|agent| values::core_id(agent).is_err())
        {
            return Err(tmt_colab_model::Invalid);
        }
        for (block, digest) in &self.sources {
            values::generated_id(block)?;
            if !valid_digest(digest) {
                return Err(tmt_colab_model::Invalid);
            }
        }
        crypto::verify_signature(
            author,
            &self.input(job)?,
            &values::binary(&self.signature, 64)?,
        )
    }

    pub(crate) fn store(
        &self,
        tx: &mut crate::store::owner::OwnerTransaction<'_>,
        page: &str,
        epoch: &str,
    ) -> Result<()> {
        tx.put_diagram_writers(page, epoch, self.agent.as_deref(), &self.sources)
    }
}

/// The caller has admitted a live owner device. The current-token check fences the verified
/// blocks read against a write committing between the fold and this owner-local transaction.
pub(crate) fn record(
    store: &mut Store,
    key: &Keyring,
    page: &BlocksPage,
    report: &Report,
) -> Result<DrawResult> {
    if page.page_id != report.page_id {
        return Err(Fault::Invalid.into());
    }
    let current = sources(&page.blocks);
    store.project_transaction(&key.space_id, &key.owner_public(), |tx| {
        if current_token(tx, key, &page.page_id)? != page.revision {
            return Err(Fault::StaleBase.into());
        }
        tx.retain_diagram_draws(&page.page_id, &page.epoch, &current)?;
        let mut result = DrawResult {
            accepted: 0,
            notices: Vec::new(),
        };
        for item in &report.observations {
            let Some(digest) = current.get(item.block_id.as_str()) else {
                continue;
            };
            if item.source_sha256 != hex(digest) {
                continue;
            }
            tx.put_diagram_draw(
                &page.page_id,
                &page.epoch,
                &item.block_id,
                digest,
                &item.draw,
            )?;
            result.accepted += 1;
            if let Draw::Failed { reason, line } = &item.draw
                && tx
                    .diagram_notice(&page.page_id, &item.block_id, &item.source_sha256)?
                    .is_none()
                && let Some(agent) = tx.diagram_writer(
                    &page.page_id,
                    &page.epoch,
                    &item.block_id,
                    &item.source_sha256,
                )?
            {
                result.notices.push(Notice {
                    block_id: item.block_id.clone(),
                    source_sha256: item.source_sha256.clone(),
                    operation_id: operation_id(
                        &key.space_id,
                        &page.page_id,
                        &item.block_id,
                        &item.source_sha256,
                    )?,
                    agent,
                    reason: reason.clone(),
                    line: *line,
                });
            }
        }
        Ok(result)
    })
}

fn operation_id(space: &str, page: &str, block: &str, digest: &str) -> Result<String> {
    let hash = crypto::digest(&tmt_colab_model::framing::frame(&[
        b"tmt-colab-diagram-notice-v1",
        space.as_bytes(),
        page.as_bytes(),
        block.as_bytes(),
        digest.as_bytes(),
    ])?);
    let mut id: [u8; 16] = hash[..16].try_into().expect("128 bits of SHA-256");
    id[6] = (id[6] & 0x0f) | 0x40;
    id[8] = (id[8] & 0x3f) | 0x80;
    let text = hex(&id);
    Ok(format!(
        "{}-{}-{}-{}-{}",
        &text[..8],
        &text[8..12],
        &text[12..16],
        &text[16..20],
        &text[20..]
    ))
}

/// Only the first nonce on one admitting device can send. Re-reading the same claim after a lost
/// reply is safe, while a reload, a second tab, or a different browser cannot claim it again.
pub(crate) fn claim(
    store: &mut Store,
    key: &Keyring,
    page: &BlocksPage,
    device: &str,
    request: &Claim,
) -> Result<bool> {
    if page.page_id != request.page_id
        || sources(&page.blocks)
            .get(request.block_id.as_str())
            .is_none_or(|digest| hex(digest) != request.source_sha256)
    {
        return Ok(false);
    }
    store.project_transaction(&key.space_id, &key.owner_public(), |tx| {
        if current_token(tx, key, &page.page_id)? != page.revision {
            return Err(Fault::StaleBase.into());
        }
        if tx
            .diagram_writer(
                &page.page_id,
                &page.epoch,
                &request.block_id,
                &request.source_sha256,
            )?
            .as_deref()
            != Some(&request.agent)
        {
            return Ok(false);
        }
        let draws = tx.diagram_draws(&page.page_id, &page.epoch)?;
        if !draws.get(&request.block_id).is_some_and(|(digest, draw)| {
            hex(digest) == request.source_sha256 && matches!(draw, Draw::Failed { .. })
        }) {
            return Ok(false);
        }
        tx.claim_diagram_notice(
            &page.page_id,
            &request.block_id,
            &request.source_sha256,
            device,
            &request.nonce,
        )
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
    fn a_writer_stamp_covers_source_edits_but_not_unchanged_diagrams() {
        let before = json!({
            BLOCK: {"type":"diagram","text":{"s":"graph LR"},"props":{"title":"before"}},
            "restored": {"type":"diagram","text":{"s":"graph TD"},"deleted":true}
        });
        let mut after = before.clone();
        after[BLOCK]["props"]["title"] = json!("after");
        after["restored"].as_object_mut().unwrap().remove("deleted");
        assert!(changed_sources(&before, &after).is_empty());
        after[BLOCK]["text"]["s"] = json!("graph LR\n A --> B");
        assert_eq!(
            changed_sources(&before, &after),
            BTreeMap::from([(BLOCK.into(), hex(&crypto::digest(b"graph LR\n A --> B"))),])
        );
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
