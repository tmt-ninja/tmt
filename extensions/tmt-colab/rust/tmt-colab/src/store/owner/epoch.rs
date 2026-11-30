//! Transaction-local reads, cut capture/pinning and immutable baseline storage.
use super::*;
use crate::store::{Envelope, Namespace, StreamScope};
use std::collections::HashMap;
use tmt_colab_model::{object, stream_cut};

const RECOVERY_RETENTION_MS: u64 = 24 * 60 * 60 * 1000;
const RECOVERY_RECEIPTS: i64 = 256;

/// The most fold hashes one `device.revoke` lists (colab-v1, "Owner fold").
pub const MAX_REVOKE_FOLDS: usize = 512;

/// The most membership statements an append may have missed and still be admitted at the head
/// (colab-v1, "Append at an earlier membership revision"); a writer further behind catches up.
pub const MAX_UNRELATED_WINDOW: u64 = 256;
/// The payload of a stored membership statement. Statements were authenticated at append.
pub(in crate::store) fn decoded_payload(envelope: &[u8]) -> Result<payload::Payload> {
    let wire: serde_json::Value = serde_json::from_slice(envelope)?;
    let bytes = values::binary(wire["statement"].as_str().ok_or(OwnerFault::Invalid)?, 1024)?;
    let header = statement::decode(&bytes)?;
    let bytes = values::binary(
        wire["payload"].as_str().ok_or(OwnerFault::Invalid)?,
        payload::MAX_BYTES,
    )?;
    if crypto::digest(&bytes) != *header.payload_digest {
        return Err(OwnerFault::Invalid.into());
    }
    Ok(payload::decode(header.operation, &bytes)?)
}
/// What a read cache entry was filled at: the membership head hash, and SQLite's
/// `data_version`, which changes whenever another connection commits. This connection's own
/// membership writes move the head; any other write to the store refolds and reverifies.
pub(crate) type CacheKey = ([u8; 32], i64);
/// What read transactions reuse while the membership head stays the same (#5882).
#[derive(Default)]
pub(crate) struct ReadCache {
    pub(super) policies: PolicyCache,
    pub(super) log: VerifiedLog,
}
/// The payloads of the whole membership log, each verified against the chain once, for the head
/// they end at: the page catalog then reuses them instead of checking every signature again.
#[derive(Default)]
pub(crate) struct VerifiedLog(std::sync::Mutex<Option<(CacheKey, Payloads)>>);
type Payloads = std::sync::Arc<Vec<payload::Payload>>;
impl VerifiedLog {
    pub(super) fn get(&self, key: &CacheKey) -> Option<std::sync::Arc<Vec<payload::Payload>>> {
        let cache = self.0.lock().ok()?;
        let (at, log) = cache.as_ref()?;
        (at == key).then(|| log.clone())
    }
    pub(super) fn put(&self, key: &CacheKey, log: std::sync::Arc<Vec<payload::Payload>>) {
        if let Ok(mut cache) = self.0.lock() {
            *cache = Some((*key, log));
        }
    }
}
type Policies = HashMap<(String, u64), crate::fold::PagePolicy>;
/// Page policies folded by read transactions, kept while the membership head stays the same
/// (#5882). The log is append-only and its head hash names every statement up to it, so a
/// policy at or below that head is the same fold; any new head starts the cache again. Each
/// admission recheck then costs a lookup, not a decode of the whole log.
#[derive(Default)]
pub(crate) struct PolicyCache(std::sync::Mutex<Option<(CacheKey, Policies)>>);
impl PolicyCache {
    const PAGES: usize = 4096;
    fn get(&self, key: &CacheKey, page: &str, revision: u64) -> Option<crate::fold::PagePolicy> {
        let cache = self.0.lock().ok()?;
        let (at, policies) = cache.as_ref()?;
        (at == key)
            .then(|| policies.get(&(page.to_owned(), revision)).cloned())
            .flatten()
    }
    fn put(&self, key: &CacheKey, page: &str, revision: u64, policy: &crate::fold::PagePolicy) {
        let Ok(mut cache) = self.0.lock() else {
            return;
        };
        let (at, policies) = cache.get_or_insert_with(|| (*key, HashMap::new()));
        if at != key || policies.len() >= Self::PAGES {
            *at = *key;
            policies.clear();
        }
        policies.insert((page.to_owned(), revision), policy.clone());
    }
}
pub struct StoredBaseline {
    pub descriptor: Vec<u8>,
    pub envelope: Vec<u8>,
}
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Cut {
    pub page: String,
    pub epoch: u64,
    pub stream: String,
    pub namespace: String,
    pub checkpoint_seq: u64,
    pub checkpoint_hash: Option<[u8; 32]>,
    pub tail_seq: u64,
    pub tail_hash: [u8; 32],
}
impl Cut {
    pub fn payload(&self) -> Result<serde_json::Value> {
        Ok(
            serde_json::json!({"pageId":self.page,"epoch":self.epoch.to_string(),
            "namespace":self.namespace,"cut":values::encode_binary(&stream_cut::input(&stream_cut::StreamCut {
                stream_id:&self.stream, namespace:&self.namespace,
                checkpoint_hash:self.checkpoint_hash.as_ref(), checkpoint_seq:&self.checkpoint_seq.to_string(),
                tail_head_seq:&self.tail_seq.to_string(), tail_head_hash:&self.tail_hash,
            })?)}),
        )
    }
}
pub struct StoredObject {
    pub seq: u64,
    pub hash: [u8; 32],
    pub previous: [u8; 32],
    pub checkpoint: bool,
    pub bytes: Vec<u8>,
}
impl Store {
    /// A consistent SQLite snapshot, released before any decoder child runs.
    pub(crate) fn owner_read<T>(
        &self,
        space: &str,
        root: &[u8; 32],
        read: impl FnOnce(&OwnerTransaction<'_>) -> Result<T>,
    ) -> Result<T> {
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        let tx = self.connection.unchecked_transaction()?;
        let head = read_head(&tx, space, root)?;
        read(&OwnerTransaction {
            tx: &tx,
            space,
            root,
            head,
            clock: self.clock.as_ref(),
            cache: Some(&self.read_cache),
        })
    }
    /// Caller must admit page/history access before returning these bytes remotely.
    pub fn baseline(&self, page: &str, epoch: u64) -> Result<Option<StoredBaseline>> {
        values::generated_id(page)?;
        read_baseline(&self.connection, page, epoch)
    }
}
impl OwnerTransaction<'_> {
    /// Stored statements were authenticated at append. Reuse the fold's reducer
    /// without repeated signatures or a writer reservation on every sync check.
    pub(crate) fn page_policy_at(
        &self,
        page: &str,
        revision: u64,
    ) -> Result<crate::fold::PagePolicy> {
        let cache = match (self.cache, self.head.as_ref()) {
            (Some(cache), Some(head)) if revision <= head.revision => {
                Some((&cache.policies, self.cache_key(head)?))
            }
            _ => None,
        };
        if let Some(policy) = cache.and_then(|(cache, key)| cache.get(&key, page, revision)) {
            return Ok(policy);
        }
        let policy = self.read_page_policy(page, revision)?;
        if let Some((cache, key)) = cache {
            cache.put(&key, page, revision, &policy);
        }
        Ok(policy)
    }
    pub(super) fn cache_key(&self, head: &statement::Head) -> Result<CacheKey> {
        Ok((
            head.hash,
            self.tx
                .query_row("PRAGMA data_version", [], |row| row.get(0))?,
        ))
    }
    fn read_page_policy(&self, page: &str, revision: u64) -> Result<crate::fold::PagePolicy> {
        let mut policy = crate::fold::PagePolicy::default();
        let mut query = self
            .tx
            .prepare("SELECT envelope FROM membership_log WHERE revision<=? ORDER BY revision")?;
        for row in query.query_map([sequence(revision)], |r| r.get::<_, Vec<u8>>(0))? {
            policy.apply(&decoded_payload(&row?)?, page)?;
        }
        Ok(policy)
    }
    /// Whether every membership statement after `cited` up to `head` is scoped to a page other
    /// than `page`, so that none of them can change this page or any writer's authority for it
    /// (an append that cites `cited` is then as valid at `head`). A member, link, device or
    /// bridge statement, a statement naming `page`, a missing statement, or a window longer than
    /// `MAX_UNRELATED_WINDOW` is not unrelated.
    pub(crate) fn unrelated_since(&self, page: &str, cited: u64, head: u64) -> Result<bool> {
        if cited > head || head - cited > MAX_UNRELATED_WINDOW {
            return Ok(false);
        }
        let mut query = self.tx.prepare(
            "SELECT envelope FROM membership_log WHERE revision>? AND revision<=? ORDER BY revision",
        )?;
        let mut seen = 0;
        for row in query.query_map([sequence(cited), sequence(head)], |r| {
            r.get::<_, Vec<u8>>(0)
        })? {
            if decoded_payload(&row?)?
                .page()
                .is_none_or(|named| named == page)
            {
                return Ok(false);
            }
            seen += 1;
        }
        Ok(seen == head - cited)
    }
    pub(crate) fn delete_page_data(&mut self, page: &str) -> Result<()> {
        // Keep pages, signed policy and operation receipts as permanent tombstones.
        // The retained page primary key also prevents create_page from reviving it.
        for sql in [
            "DELETE FROM cloud_publications WHERE page=?",
            "DELETE FROM link_publications WHERE page=?",
            "DELETE FROM cloud_page_rows WHERE page=?",
            "DELETE FROM edit_decisions WHERE page=?",
            "DELETE FROM diagram_draws WHERE page=?",
            "DELETE FROM diagram_writers WHERE page=?",
            "DELETE FROM diagram_notices WHERE page=?",
            "DELETE FROM receipts WHERE page=?",
            "DELETE FROM checkpoints WHERE page=?",
            "DELETE FROM streams WHERE page=?",
            "DELETE FROM baselines WHERE page=?",
            "DELETE FROM wraps WHERE page=?",
            "DELETE FROM epoch_secrets WHERE page=?",
            "DELETE FROM page_projects WHERE page=?",
            "DELETE FROM page_titles WHERE page=?",
            "DELETE FROM page_pins WHERE page=?",
        ] {
            self.tx.execute(sql, [page])?;
        }
        // The page's own and its to-dos' work observations (#6474).
        self.tx.execute(
            "DELETE FROM work_observed WHERE item=?1 OR substr(item,1,length(?1)+1)=?1||':'",
            [page],
        )?;
        Ok(())
    }
    pub(crate) fn pages(&self) -> Result<Vec<String>> {
        let mut query = self.tx.prepare("SELECT page FROM pages ORDER BY page")?;
        Ok(query
            .query_map([], |r| r.get(0))?
            .collect::<std::result::Result<_, _>>()?)
    }
    /// Fold the catalog once at this transaction's head. Archive order follows the
    /// signed membership log, including a page restored and archived again.
    pub(crate) fn owner_wrap_pages(&self) -> Result<Vec<(String, crate::fold::PagePolicy)>> {
        let pages = self.pages()?;
        if pages.len() > crate::limits::PAGES {
            return Err(OwnerFault::Capacity.into());
        }
        let mut catalog: std::collections::BTreeMap<_, _> = pages
            .into_iter()
            .map(|page| (page, (crate::fold::PagePolicy::default(), 0usize)))
            .collect();
        let mut query = self
            .tx
            .prepare("SELECT envelope FROM membership_log ORDER BY revision")?;
        for (position, row) in query.query_map([], |r| r.get::<_, Vec<u8>>(0))?.enumerate() {
            let payload = decoded_payload(&row?)?;
            if let Some(page) = payload.page()
                && let Some((policy, archive_order)) = catalog.get_mut(page)
            {
                policy.apply(&payload, page)?;
                if matches!(payload, payload::Payload::Archive(_)) {
                    *archive_order = position;
                }
            }
        }
        let mut pages: Vec<_> = catalog
            .into_iter()
            .filter(|(_, (policy, _))| !policy.deleted)
            .collect();
        pages.sort_by_key(|(_, (policy, order))| {
            (
                policy.archived,
                std::cmp::Reverse(if policy.archived { *order } else { 0 }),
            )
        });
        Ok(pages
            .into_iter()
            .map(|(page, (policy, _))| (page, policy))
            .collect())
    }
    /// Fast read-only gate before taking the device writer transaction. The writer
    /// rechecks policy and verifies existing envelopes against the bound encryption key.
    pub(crate) fn missing_device_wrap(
        &self,
        page: &str,
        policy: &crate::fold::PagePolicy,
        device: &str,
    ) -> Result<bool> {
        let first = if policy.history_current {
            policy.epoch
        } else {
            policy.epoch.saturating_sub(63).max(1)
        };
        Ok(self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM epoch_secrets s WHERE s.page=?1 AND s.epoch BETWEEN ?2 AND ?3
             AND NOT EXISTS(SELECT 1 FROM wraps w WHERE w.page=s.page AND w.epoch=s.epoch AND w.kind='device' AND w.recipient=?4))",
            params![page, sequence(first), sequence(policy.epoch), device], |row| row.get(0))?)
    }
    pub(crate) fn recent_secrets(&self, page: &str, epoch: u64) -> Result<Vec<(u64, [u8; 32])>> {
        let mut query = self.tx.prepare("SELECT epoch,secret FROM epoch_secrets WHERE page=? AND epoch>=? AND epoch<=? ORDER BY epoch")?;
        let rows = query
            .query_map(
                params![
                    page,
                    sequence(epoch.saturating_sub(63).max(1)),
                    sequence(epoch)
                ],
                |r| Ok((r.get::<_, String>(0)?, r.get::<_, Vec<u8>>(1)?)),
            )?
            .collect::<std::result::Result<Vec<_>, _>>()?;
        if rows.len() > 64 {
            return Err(OwnerFault::Capacity.into());
        }
        rows.into_iter()
            .map(|(e, s)| Ok((e.parse()?, array(s)?)))
            .collect()
    }
    pub(crate) fn tombstone(&mut self, id: &str, revision: u64) -> Result<()> {
        values::generated_id(id)?;
        if revision == 0 {
            return Err(OwnerFault::Invalid.into());
        }
        self.tx.execute("INSERT INTO device_registrations VALUES (?,NULL,1,?) ON CONFLICT(device_id) DO UPDATE SET binding=NULL,revoked=1,grant_revision=excluded.grant_revision",
            params![id,sequence(revision)])?;
        if let Some(mut device) = self.device(id)? {
            device.revoked = true;
            self.put_device(&device)?;
        }
        Ok(())
    }
    pub(crate) fn current_epoch(&self, page: &str) -> Result<u64> {
        values::generated_id(page)?;
        let epoch: String =
            self.tx
                .query_row("SELECT epoch FROM pages WHERE page=?", [page], |r| r.get(0))?;
        Ok(values::decimal(&epoch, false)?)
    }
    pub(crate) fn log(&self) -> Result<Vec<statement::Envelope>> {
        let mut query = self
            .tx
            .prepare("SELECT envelope FROM membership_log ORDER BY revision")?;
        query
            .query_map([], |r| r.get::<_, Vec<u8>>(0))?
            .map(|row| Ok(statement::Envelope::from_json(&row?)?))
            .collect()
    }
    pub(crate) fn devices(&self) -> Result<Vec<Device>> {
        let mut query = self.tx.prepare("SELECT record FROM devices ORDER BY id")?;
        query
            .query_map([], |r| r.get::<_, Vec<u8>>(0))?
            .map(|row| Ok(serde_json::from_slice(&row?)?))
            .collect()
    }
    pub(crate) fn saved_operation(&self, id: &str, digest: &[u8; 32]) -> Result<Option<Vec<u8>>> {
        legacy_operation(self.tx, id, digest)
    }
    /// The original key of this operation if this writer's stream recorded it for this page. A
    /// caller that chose the ID learns the job digest here, which only the preparing side knew.
    pub(crate) fn publication_key_by_operation(
        &self,
        page: &str,
        stream: &str,
        operation_id: &str,
    ) -> Result<Option<crate::publication::JobKey>> {
        values::generated_id(operation_id)?;
        let row: Option<(Vec<u8>, String, String)> = self
            .tx
            .query_row(
                "SELECT digest,space,original_epoch FROM owner_operations
                 WHERE id=? AND publication_kind='content' AND page=? AND original_stream=?
                   AND typeof(digest)='blob' AND length(digest)=32
                   AND typeof(space)='text' AND typeof(original_epoch)='text'",
                params![operation_id, page, stream],
                |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
            )
            .optional()?;
        let Some((digest, space, epoch)) = row else {
            return Ok(None);
        };
        let key = crate::publication::JobKey {
            operation_id: operation_id.into(),
            job_digest: values::encode_binary(&digest),
            space_id: space,
            page_id: page.into(),
            original_epoch: epoch,
            stream_id: stream.into(),
        };
        key.validate().map_err(|_| OwnerFault::Invalid)?;
        Ok(Some(key))
    }
    /// A committed native content write beyond this stream's selected paired checkpoint.
    /// Creation has no publication outcome; own/status publications must not qualify.
    pub(crate) fn uncombined_content_write(
        &self,
        page: &str,
        epoch: u64,
        stream: &str,
        checkpoint: u64,
    ) -> Result<bool> {
        let through = super::super::sequence(checkpoint);
        let row: Option<(String, Vec<u8>)> = self
            .tx
            .query_row(
                "SELECT o.id,r.hash FROM owner_operations o JOIN receipts r
               ON r.page=o.page AND r.epoch=o.original_epoch AND r.stream=o.original_stream
              AND ltrim(r.seq,'0')=json_extract(CAST(o.outcome AS TEXT),'$.finalPosition.seq')
             WHERE o.publication_kind='content' AND o.space=?1 AND o.page=?2
               AND o.original_epoch=?3 AND o.original_stream=?4 AND r.namespace='content'
               AND json_valid(CAST(o.outcome AS TEXT))
               AND json_extract(CAST(o.outcome AS TEXT),'$.status')='committed'
               AND r.seq>?5
             LIMIT 1",
                params![self.space, page, epoch.to_string(), stream, through],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .optional()?;
        let Some((id, hash)) = row else {
            return Ok(false);
        };
        let original = self
            .publication_key_by_operation(page, stream, &id)?
            .ok_or(OwnerFault::Invalid)?;
        let bytes = self
            .saved_publication(&original, None)?
            .ok_or(OwnerFault::Invalid)?;
        let outcome = crate::publication::Outcome::from_json(&bytes, &original, None)?;
        Ok(
            matches!(outcome, crate::publication::Outcome::Committed { final_position, .. }
            if values::decimal(&final_position.seq, false)? > checkpoint
                && values::binary(&final_position.envelope_hash, 32)? == hash),
        )
    }
    pub(crate) fn saved_publication(
        &self,
        key: &crate::publication::JobKey,
        job: Option<&crate::publication::SignedJob>,
    ) -> Result<Option<Vec<u8>>> {
        key.validate()?;
        // Bound every value before copying it, including a colliding legacy row.
        let shape: Option<(bool, bool)> = self.tx.query_row(
            "SELECT publication_kind IS NULL AND space IS NULL AND page IS NULL
                AND original_epoch IS NULL AND original_stream IS NULL,
             COALESCE(typeof(digest)='blob' AND length(digest)=32
                AND publication_kind='content' AND typeof(publication_kind)='text'
                AND typeof(space)='text' AND length(CAST(space AS BLOB))=32
                AND typeof(page)='text' AND length(CAST(page AS BLOB))=36
                AND typeof(original_epoch)='text' AND length(CAST(original_epoch AS BLOB)) BETWEEN 1 AND 20
                AND typeof(original_stream)='text' AND length(CAST(original_stream AS BLOB))=36
                AND typeof(outcome)='blob' AND length(outcome) BETWEEN 1 AND ?2,0)
             FROM owner_operations WHERE id=?1",
            params![key.operation_id, crate::publication::JSON_BYTES as i64], |r| Ok((r.get(0)?,r.get(1)?)),
        ).optional()?;
        match shape {
            None => return Ok(None),
            Some((true, _)) => return Err(OwnerFault::Conflict.into()),
            Some((false, false)) => return Err(OwnerFault::Invalid.into()),
            Some((false, true)) => {}
        }
        let (digest, space, page, epoch, stream): (Vec<u8>, String, String, String, String) = self.tx.query_row(
            "SELECT digest,space,page,original_epoch,original_stream FROM owner_operations WHERE id=?",
            [key.operation_id.as_str()], |r| Ok((r.get(0)?,r.get(1)?,r.get(2)?,r.get(3)?,r.get(4)?)),
        )?;
        let stored = crate::publication::JobKey {
            operation_id: key.operation_id.clone(),
            job_digest: values::encode_binary(&digest),
            space_id: space,
            page_id: page,
            original_epoch: epoch,
            stream_id: stream,
        };
        stored.validate().map_err(|_| OwnerFault::Invalid)?;
        if &stored != key {
            return Err(OwnerFault::Conflict.into());
        }
        let bytes: Vec<u8> = self.tx.query_row(
            "SELECT outcome FROM owner_operations WHERE id=?",
            [key.operation_id.as_str()],
            |r| r.get(0),
        )?;
        let outcome = crate::publication::Outcome::from_json(&bytes, key, job)
            .map_err(|_| OwnerFault::Invalid)?;
        if matches!(
            outcome,
            crate::publication::Outcome::Unknown { .. }
                | crate::publication::Outcome::Committed {
                    native_evidence: None,
                    ..
                }
        ) {
            return Err(OwnerFault::Invalid.into());
        }
        Ok(Some(bytes))
    }
    pub(crate) fn baseline(&self, page: &str, epoch: u64) -> Result<Option<StoredBaseline>> {
        read_baseline(self.tx, page, epoch)
    }
    pub(crate) fn put_baseline(
        &mut self,
        descriptor: &[u8],
        envelope: &object::Envelope,
    ) -> Result<()> {
        let d = payload::decode_baseline(descriptor)?;
        let h = object::Header::decode(envelope.header())?;
        if h.context.page != d.page_id
            || h.context.epoch != d.epoch
            || h.context.space != self.space
            || h.context.kind != "html"
            || h.context.membership_revision != d.membership_revision
            || values::binary(&d.object_envelope_hash, 32)? != envelope.hash()?
        {
            return Err(OwnerFault::Invalid.into());
        }
        let bytes = envelope.to_bytes()?;
        let epoch = values::decimal(&d.epoch, false)?;
        if let Some(old) = self.baseline(&d.page_id, epoch)? {
            return if old.descriptor == descriptor && old.envelope == bytes {
                Ok(())
            } else {
                Err(OwnerFault::Conflict.into())
            };
        }
        super::super::capacity(self.tx, &d.page_id, bytes.len(), false)?;
        self.tx.execute(
            "INSERT INTO baselines VALUES (?,?,?,?)",
            params![d.page_id, sequence(epoch), descriptor, bytes],
        )?;
        Ok(())
    }
    pub(crate) fn cuts(&self, page: &str, epoch: u64) -> Result<Vec<Cut>> {
        if self.frozen(page, epoch)? {
            return Err(OwnerFault::Conflict.into());
        }
        self.read_cuts(page, epoch)
    }
    /// Whether an equivocating stream froze the epoch: it takes no more writes.
    pub(crate) fn write_generation(&self) -> Result<crate::store::WriteGeneration> {
        Ok((
            self.tx
                .query_row("PRAGMA data_version", [], |row| row.get(0))?,
            self.tx.total_changes(),
        ))
    }

    pub(crate) fn history_discard_size(
        &self,
        scope: crate::store::StreamScope<'_>,
        through: u64,
    ) -> Result<crate::page::compact::HistoryDiscard> {
        let count = |table| -> Result<(u64, u64)> {
            let (rows, bytes): (i64, i64) = self.tx.query_row(
                &format!(
                    "SELECT count(*),COALESCE(sum(length(payload)),0) FROM {table}
                     WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq<=?4
                       AND namespace='content' AND payload IS NOT NULL"
                ),
                params![
                    scope.page,
                    scope.epoch.to_string(),
                    scope.stream,
                    sequence(through)
                ],
                |row| Ok((row.get(0)?, row.get(1)?)),
            )?;
            Ok((rows.try_into()?, bytes.try_into()?))
        };
        let (checkpoints, checkpoint_bytes) = count("checkpoints")?;
        let (updates, update_bytes) = count("receipts")?;
        Ok(crate::page::compact::HistoryDiscard {
            checkpoints,
            checkpoint_bytes,
            updates,
            update_bytes,
        })
    }

    /// Install a fresh, complete cut and discard just the covered content. The caller
    /// verifies the captured owner head, projection and policy before reaching this write.
    pub(crate) fn has_other_page_device(&self, scope: StreamScope<'_>) -> Result<bool> {
        Ok(self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM wraps WHERE page=?1 AND epoch=?2 AND kind='device' AND recipient<>?3)
                 OR EXISTS(SELECT 1 FROM streams WHERE page=?1 AND epoch=?2 AND stream<>?3)",
            params![scope.page, scope.epoch.to_string(), scope.stream], |row| row.get(0),
        )?)
    }
    pub(crate) fn recovery_outcome(
        &self,
        id: &str,
        digest: &[u8; 32],
        now: u64,
    ) -> Result<Option<Vec<u8>>> {
        let saved: Option<(Vec<u8>, Vec<u8>)> = self
            .tx
            .query_row(
                "SELECT digest,outcome FROM recovery_operations WHERE id=? AND at_ms>=?",
                params![id, now.saturating_sub(RECOVERY_RETENTION_MS) as i64],
                |row| Ok((row.get(0)?, row.get(1)?)),
            )
            .optional()?;
        match saved {
            None => Ok(None),
            Some((hash, outcome)) if hash == *digest => Ok(Some(outcome)),
            Some(_) => Err(crate::page::Fault::Invalid.into()),
        }
    }
    pub(crate) fn save_recovery_outcome(
        &mut self,
        page: &str,
        id: &str,
        digest: &[u8; 32],
        now: u64,
        outcome: &[u8],
    ) -> Result<()> {
        self.tx.execute(
            "DELETE FROM recovery_operations WHERE at_ms<?",
            [now.saturating_sub(RECOVERY_RETENTION_MS) as i64],
        )?;
        self.tx.execute(
            "DELETE FROM recovery_operations WHERE id IN
                (SELECT id FROM recovery_operations ORDER BY at_ms DESC,id DESC LIMIT -1 OFFSET ?)",
            [RECOVERY_RECEIPTS - 1],
        )?;
        self.tx.execute(
            "INSERT INTO recovery_operations VALUES (?,?,?,?)",
            params![id, now as i64, digest.as_slice(), outcome],
        )?;
        self.tx.execute(
            "UPDATE pages SET history_reclaimed_at_ms=? WHERE page=?",
            params![now as i64, page],
        )?;
        Ok(())
    }
    pub(crate) fn stage_history_recovery(
        &mut self,
        anchor: &Envelope<'_>,
        checkpoints: &[Envelope<'_>],
    ) -> Result<()> {
        let scope = anchor.scope;
        let seq = sequence(anchor.seq);
        let epoch = scope.epoch.to_string();
        if anchor.namespace != Namespace::Content
            || checkpoints.first().map(|value| value.namespace) != Some(Namespace::Content)
            || checkpoints.len() > 2
            || checkpoints.get(1).is_some_and(|value| value.namespace != Namespace::Own)
            || checkpoints.iter().any(|value| {
                value.scope.page != scope.page || value.scope.epoch != scope.epoch
                    || value.scope.stream != scope.stream || value.seq != anchor.seq
                    || value.previous != anchor.hash
            })
            || self.tx.query_row(
                "SELECT EXISTS(SELECT 1 FROM checkpoints WHERE page=? AND namespace='content' AND pinned=1 AND payload IS NOT NULL)",
                [scope.page], |row| row.get(0),
            )?
        {
            return Err(OwnerFault::Invalid.into());
        }
        if super::super::append_in(self.tx, anchor, None, super::super::Equivocation::Refuse)?
            != Some(super::super::Accepted::New)
        {
            return Err(OwnerFault::Invalid.into());
        }
        for checkpoint in checkpoints {
            if super::super::checkpoint_in(self.tx, checkpoint, None)?
                != super::super::Accepted::New
            {
                return Err(OwnerFault::Invalid.into());
            }
        }
        let incomplete: bool = self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM receipts r WHERE r.page=?1 AND r.epoch=?2 AND r.stream=?3 AND r.seq<=?4
               AND NOT EXISTS(SELECT 1 FROM checkpoints c WHERE c.page=r.page AND c.epoch=r.epoch AND c.stream=r.stream
                 AND c.namespace=r.namespace AND c.seq=?4 AND c.payload IS NOT NULL))",
            params![scope.page, epoch, scope.stream, seq], |row| row.get(0),
        )?;
        if incomplete {
            return Err(OwnerFault::Invalid.into());
        }
        self.tx.execute(
            "UPDATE receipts SET payload=NULL WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq<?4 AND namespace='content'",
            params![scope.page, epoch, scope.stream, seq],
        )?;
        self.tx.execute(
            "UPDATE checkpoints SET payload=NULL WHERE page=?1 AND epoch=?2 AND stream=?3 AND seq<?4 AND namespace='content' AND pinned=0",
            params![scope.page, epoch, scope.stream, seq],
        )?;
        super::super::capacity(self.tx, scope.page, 0, false)?;
        Ok(())
    }
    pub(crate) fn frozen(&self, page: &str, epoch: u64) -> Result<bool> {
        Ok(self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM streams WHERE page=? AND epoch=? AND frozen=1)",
            params![page, epoch.to_string()],
            |r| r.get(0),
        )?)
    }
    /// Read-only frozen history. A writer still calls cuts(), which refuses a
    /// frozen epoch; retained old prefixes never become a new publication base.
    pub(crate) fn read_cuts(&self, page: &str, epoch: u64) -> Result<Vec<Cut>> {
        let mut query = self
            .tx
            .prepare("SELECT stream FROM streams WHERE page=? AND epoch=? ORDER BY stream")?;
        let streams = query
            .query_map(params![page, epoch.to_string()], |r| r.get::<_, String>(0))?
            .collect::<std::result::Result<Vec<_>, _>>()?;
        if streams.len() > 256 {
            return Err(OwnerFault::Capacity.into());
        }
        let mut result = Vec::new();
        for namespace in ["content", "own"] {
            for stream in &streams {
                values::generated_id(stream)?;
                let cp: Option<(String,Vec<u8>)> = self.tx.query_row(
                    "SELECT seq,hash FROM checkpoints WHERE page=? AND epoch=? AND stream=? AND namespace=? ORDER BY seq DESC LIMIT 1",
                    params![page,epoch.to_string(),stream,namespace], |r| Ok((r.get(0)?,r.get(1)?)),
                ).optional()?;
                let cp_seq = cp.as_ref().map_or(Ok(0), |(seq, _)| seq.parse::<u64>())?;
                let tail: Option<(String,Vec<u8>)> = self.tx.query_row(
                    "SELECT seq,hash FROM receipts WHERE page=? AND epoch=? AND stream=? AND (namespace=? OR seq=?) ORDER BY seq DESC LIMIT 1",
                    params![page,epoch.to_string(),stream,namespace,sequence(cp_seq)], |r| Ok((r.get(0)?,r.get(1)?)),
                ).optional()?;
                let (tail_seq, tail_hash) = match tail {
                    Some((seq, hash)) => (seq.parse()?, array(hash)?),
                    // A bootstrapped stream holds the checkpoint's head, not the update's receipt.
                    None if cp_seq != 0 => (
                        cp_seq,
                        hash_at(self.tx, page, &epoch.to_string(), stream, cp_seq)?
                            .ok_or(OwnerFault::Invalid)?,
                    ),
                    None => (0, [0; 32]),
                };
                result.push(Cut {
                    page: page.into(),
                    epoch,
                    stream: stream.clone(),
                    namespace: namespace.into(),
                    checkpoint_seq: cp_seq,
                    checkpoint_hash: cp.map(|(_, hash)| array(hash)).transpose()?,
                    tail_seq,
                    tail_hash,
                });
            }
        }
        Ok(result)
    }
    pub(crate) fn pin_cuts(&mut self, cuts: &[Cut]) -> Result<()> {
        for cut in cuts.iter().filter(|c| c.checkpoint_seq != 0) {
            if self.tx.execute("UPDATE checkpoints SET pinned=1 WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=? AND hash=? AND payload IS NOT NULL",
                params![cut.page,cut.epoch.to_string(),cut.stream,cut.namespace,sequence(cut.checkpoint_seq),cut.checkpoint_hash.as_ref().map(|h| h.as_slice())])? != 1 {
                return Err(OwnerFault::StaleHead.into());
            }
        }
        Ok(())
    }
    pub(crate) fn validate_retained_cut(&self, wrapper: &payload::Cut) -> Result<()> {
        let bytes = values::binary(&wrapper.cut, 1024)?;
        let cut = stream_cut::decode(&bytes)?;
        let tail = values::decimal(cut.tail_head_seq, true)?;
        if tail != 0 {
            let found = hash_at(
                self.tx,
                &wrapper.page_id,
                &wrapper.epoch,
                cut.stream_id,
                tail,
            )? == Some(*cut.tail_head_hash);
            if !found {
                return Err(OwnerFault::Invalid.into());
            }
        }
        if let Some(hash) = cut.checkpoint_hash {
            let seq = values::decimal(cut.checkpoint_seq, false)?;
            let found: bool=self.tx.query_row("SELECT EXISTS(SELECT 1 FROM checkpoints WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=? AND hash=? AND payload IS NOT NULL)",
                params![wrapper.page_id,wrapper.epoch,cut.stream_id,wrapper.namespace,sequence(seq),hash.as_slice()],|r|r.get(0))?;
            if !found {
                return Err(OwnerFault::Invalid.into());
            }
        }
        Ok(())
    }
    /// The anchor of every retained owner fold of the epoch, by covered stream and sequence: the
    /// update envelope the fold binds, which the store keeps past the prune of the prefix the fold
    /// covers. A fold whose anchor is gone has no entry, and is refused at admission.
    pub(crate) fn fold_anchors(
        &self,
        page: &str,
        epoch: u64,
    ) -> Result<std::collections::BTreeMap<(String, u64), Vec<u8>>> {
        let mut query = self.tx.prepare(
            "SELECT DISTINCT c.stream,c.seq,r.payload FROM checkpoints c JOIN receipts r
             ON r.page=c.page AND r.epoch=c.epoch AND r.stream=c.stream AND r.seq=c.seq
             WHERE c.page=? AND c.epoch=? AND c.signer IS NOT NULL
             AND c.payload IS NOT NULL AND r.payload IS NOT NULL",
        )?;
        let rows = query.query_map(params![page, epoch.to_string()], |r| {
            Ok((
                r.get::<_, String>(0)?,
                r.get::<_, String>(1)?,
                r.get::<_, Vec<u8>>(2)?,
            ))
        })?;
        let mut anchors = std::collections::BTreeMap::new();
        for row in rows {
            let (stream, seq, bytes) = row?;
            anchors.insert((stream, seq.parse()?), bytes);
        }
        Ok(anchors)
    }
    /// The folds `device` signed that the store still retains, over every page and epoch, as the
    /// sorted base64 list its `device.revoke` commits (colab-v1, "Owner fold"): a reader admits a
    /// fold of a revoked signer only when the revoke lists it. A device that signed more than
    /// [`MAX_REVOKE_FOLDS`] cannot be revoked until its folds are replaced under another device.
    pub(crate) fn committed_folds(&self, device: &str) -> Result<Vec<String>> {
        let mut query = self.tx.prepare(
            "SELECT hash FROM checkpoints WHERE signer=? AND payload IS NOT NULL ORDER BY hash LIMIT ?",
        )?;
        let rows = query.query_map(params![device, (MAX_REVOKE_FOLDS + 1) as i64], |r| {
            r.get::<_, Vec<u8>>(0)
        })?;
        let mut hashes = Vec::new();
        for row in rows {
            hashes.push(values::encode_binary(&array(row?)?));
        }
        if hashes.len() > MAX_REVOKE_FOLDS {
            return Err(OwnerFault::FoldList.into());
        }
        Ok(hashes)
    }
    pub(crate) fn cut_objects(&self, cut: &Cut) -> Result<Vec<StoredObject>> {
        let mut out = Vec::new();
        if cut.checkpoint_seq != 0 {
            let (hash, previous, bytes): (Vec<u8>,Vec<u8>,Option<Vec<u8>>) = self.tx.query_row(
                "SELECT hash,head,payload FROM checkpoints WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=?",
                params![cut.page,cut.epoch.to_string(),cut.stream,cut.namespace,sequence(cut.checkpoint_seq)],
                |r| Ok((r.get(0)?,r.get(1)?,r.get(2)?)),
            )?;
            out.push(StoredObject {
                seq: cut.checkpoint_seq,
                hash: array(hash)?,
                previous: array(previous)?,
                checkpoint: true,
                bytes: bytes.ok_or(OwnerFault::Invalid)?,
            });
        }
        let mut query = self.tx.prepare("SELECT seq,hash,payload FROM receipts WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq>? ORDER BY seq LIMIT ?")?;
        let rows = query.query_map(
            params![
                cut.page,
                cut.epoch.to_string(),
                cut.stream,
                cut.namespace,
                sequence(cut.checkpoint_seq),
                // One more than the cap, so an over-long tail is an error and never a truncation.
                (crate::decoder::UPDATES + 1) as i64
            ],
            |r| {
                Ok((
                    r.get::<_, String>(0)?,
                    r.get::<_, Vec<u8>>(1)?,
                    r.get::<_, Option<Vec<u8>>>(2)?,
                ))
            },
        )?;
        for row in rows {
            let (seq, hash, bytes) = row?;
            let seq: u64 = seq.parse()?;
            let previous = if seq == 1 {
                [0; 32]
            } else {
                hash_at(
                    self.tx,
                    &cut.page,
                    &cut.epoch.to_string(),
                    &cut.stream,
                    seq - 1,
                )?
                .ok_or(OwnerFault::Invalid)?
            };
            out.push(StoredObject {
                seq,
                hash: array(hash)?,
                previous,
                checkpoint: false,
                bytes: bytes.ok_or(OwnerFault::Invalid)?,
            });
        }
        if out.len() > crate::decoder::UPDATES {
            // The query stops one past the cap; count the real tail only to report it.
            let total: i64 = self.tx.query_row(
                "SELECT count(*) FROM receipts WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq>?",
                params![
                    cut.page,
                    cut.epoch.to_string(),
                    cut.stream,
                    cut.namespace,
                    sequence(cut.checkpoint_seq)
                ],
                |r| r.get(0),
            )?;
            return Err(OwnerFault::too_large(
                &cut.page,
                format!(
                    "it has {} changes since its last baseline (limit {})",
                    count(usize::try_from(total).unwrap_or(usize::MAX)),
                    count(crate::decoder::UPDATES)
                ),
            )
            .into());
        }
        Ok(out)
    }
}
fn array(bytes: Vec<u8>) -> Result<[u8; 32]> {
    bytes.try_into().map_err(|_| OwnerFault::Invalid.into())
}
fn read_baseline(c: &Connection, page: &str, epoch: u64) -> Result<Option<StoredBaseline>> {
    let sizes: Option<(i64, i64)> = c
        .query_row(
            "SELECT length(descriptor),length(envelope) FROM baselines WHERE page=? AND epoch=?",
            params![page, sequence(epoch)],
            |r| Ok((r.get(0)?, r.get(1)?)),
        )
        .optional()?;
    let Some((descriptor, envelope)) = sizes else {
        return Ok(None);
    };
    if descriptor <= 0
        || descriptor > payload::MAX_BYTES as i64
        || envelope <= 0
        || envelope > crate::limits::OBJECT_BYTES as i64
    {
        return Err(OwnerFault::Capacity.into());
    }
    Ok(c.query_row(
        "SELECT descriptor,envelope FROM baselines WHERE page=? AND epoch=?",
        params![page, sequence(epoch)],
        |r| {
            Ok(StoredBaseline {
                descriptor: r.get(0)?,
                envelope: r.get(1)?,
            })
        },
    )
    .optional()?)
}

#[cfg(test)]
mod policy_cache_tests {
    use super::PolicyCache;
    use crate::fold::PagePolicy;

    #[test]
    fn a_policy_is_reused_only_at_the_head_it_was_folded_at() {
        let cache = PolicyCache::default();
        let archived = PagePolicy {
            archived: true,
            ..PagePolicy::default()
        };
        assert!(cache.get(&([1; 32], 0), "page", 7).is_none());
        cache.put(&([1; 32], 0), "page", 7, &archived);
        assert!(cache.get(&([1; 32], 0), "page", 7).unwrap().archived);
        // Another revision or page is its own fold.
        assert!(cache.get(&([1; 32], 0), "page", 6).is_none());
        assert!(cache.get(&([1; 32], 0), "other", 7).is_none());
        // Another connection committed (a new data_version): the fold is read again.
        assert!(cache.get(&([1; 32], 1), "page", 7).is_none());
        // A new head (a statement was appended) forgets every earlier fold.
        assert!(cache.get(&([2; 32], 0), "page", 7).is_none());
        cache.put(&([2; 32], 0), "other", 8, &PagePolicy::default());
        assert!(cache.get(&([1; 32], 0), "page", 7).is_none());
        assert!(cache.get(&([2; 32], 0), "page", 7).is_none());
        assert!(!cache.get(&([2; 32], 0), "other", 8).unwrap().archived);
    }

    #[test]
    fn a_verified_log_is_reused_only_at_its_head() {
        let log = super::VerifiedLog::default();
        assert!(log.get(&([1; 32], 0)).is_none());
        log.put(&([1; 32], 0), std::sync::Arc::new(Vec::new()));
        assert!(log.get(&([1; 32], 0)).is_some());
        assert!(log.get(&([2; 32], 0)).is_none());
        log.put(&([2; 32], 0), std::sync::Arc::new(Vec::new()));
        assert!(log.get(&([1; 32], 0)).is_none());
    }

    #[test]
    fn the_cache_stays_bounded() {
        let cache = PolicyCache::default();
        for revision in 0..PolicyCache::PAGES as u64 + 10 {
            cache.put(&([3; 32], 0), "page", revision, &PagePolicy::default());
        }
        let held = cache.0.lock().unwrap().as_ref().unwrap().1.len();
        assert!(held <= PolicyCache::PAGES, "{held}");
        assert!(
            cache
                .get(&([3; 32], 0), "page", PolicyCache::PAGES as u64 + 9)
                .is_some()
        );
    }
}
