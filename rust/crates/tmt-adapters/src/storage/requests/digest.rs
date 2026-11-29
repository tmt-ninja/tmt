//! Digest row admission and bounded SQL inside the canonical request transaction.
use super::*;
use tmt_core::request::digest::{
    DeliveryMode, DeliveryPolicy, DigestChecklist, DigestItem, DigestKind, DigestPolicy,
    DigestProjection, DigestSelection, DigestSource, DigestState,
};

pub(super) fn policy(db: &Connection, id: &str) -> Result<Option<DigestPolicy>, StorageError> {
    db.query_row("SELECT revision,until_ms,owner_identity_id,setter_identity_id,max_hold_ms FROM focus_policies WHERE identity_id=?", [id], |r| {
        Ok(DigestPolicy {identity_id:id.into(),revision:rows::u64_at(r,0)?,until_ms:rows::u64_at(r,1)?,owner_identity_id:r.get(2)?,setter_identity_id:r.get(3)?,max_hold_ms:r.get::<_,Option<i64>>(4)?.map(|hold|u64::try_from(hold).map_err(|_|rusqlite::Error::InvalidQuery)).transpose()?})
    }).optional().map_err(|e| classify(e,"Read digest policy"))
}
pub(super) fn write_policy(db: &Connection, p: &DigestPolicy) -> Result<(), StorageError> {
    db.execute("INSERT INTO focus_policies(identity_id,revision,until_ms,owner_identity_id,setter_identity_id,max_hold_ms) VALUES(?1,?2,?3,?4,?5,?6)
        ON CONFLICT(identity_id) DO UPDATE SET revision=excluded.revision,until_ms=excluded.until_ms,owner_identity_id=excluded.owner_identity_id,setter_identity_id=excluded.setter_identity_id,max_hold_ms=excluded.max_hold_ms",
        params![p.identity_id,checked_i64(p.revision,"Digest revision")?,checked_i64(p.until_ms,"Digest expiry")?,p.owner_identity_id,p.setter_identity_id,p.max_hold_ms.map(|hold|checked_i64(hold,"Digest hold")).transpose()?])
        .map_err(|e|classify(e,"Write digest policy"))?;
    Ok(())
}
pub(super) fn delivery_policy(db: &Connection, id: &str) -> Result<DeliveryPolicy, StorageError> {
    Ok(db
        .query_row(
            "SELECT urgent,kind,automatic,mode FROM request_delivery_policies WHERE request_id=?",
            [id],
            |r| {
                let urgent: i64 = r.get(0)?;
                let automatic: i64 = r.get(2)?;
                let kind = DigestKind::parse(&r.get::<_, String>(1)?)
                    .filter(|k| *k != DigestKind::Result)
                    .ok_or(rusqlite::Error::InvalidQuery)?;
                let mode = DeliveryMode::parse(&r.get::<_, String>(3)?)
                    .ok_or(rusqlite::Error::InvalidQuery)?;
                if ![0, 1].contains(&urgent) || ![0, 1].contains(&automatic) {
                    return Err(rusqlite::Error::InvalidQuery);
                }
                Ok(DeliveryPolicy {
                    urgent: urgent == 1,
                    kind,
                    automatic: automatic == 1,
                    mode,
                })
            },
        )
        .optional()
        .map_err(|e| classify(e, "Read request delivery policy"))?
        .unwrap_or_default())
}
pub(super) fn write_delivery_policy(
    db: &Connection,
    id: &str,
    p: &DeliveryPolicy,
) -> Result<(), StorageError> {
    db.execute("INSERT INTO request_delivery_policies(request_id,urgent,kind,automatic,mode) VALUES(?1,?2,?3,?4,?5)
        ON CONFLICT(request_id) DO UPDATE SET urgent=excluded.urgent,kind=excluded.kind,automatic=excluded.automatic,mode=excluded.mode",
        params![id,i64::from(p.urgent),p.kind.as_str(),i64::from(p.automatic),p.mode.as_str()]).map_err(|e|classify(e,"Write request delivery policy"))?;
    Ok(())
}
pub(super) fn hold(
    db: &Connection,
    identity: &str,
    request: &str,
    kind: DigestKind,
    source: DigestSource,
    now: u64,
) -> Result<bool, StorageError> {
    // Read the stored observation through its driver owner, without refreshing or
    // doing process/filesystem I/O inside the canonical request transaction.
    use tmt_core::binding::BindingRecords;
    let preferences = crate::storage::bindings::BindingRows(db).session_preferences(identity)?;
    let usage = preferences
        .remembered
        .as_ref()
        .filter(|session| session.stale_at_ms.is_none() && session.resume_pending_at_ms.is_none())
        .and_then(|session| {
            crate::runtime::RuntimeRegistry::first_party().remembered_usage(session)
        })
        .filter(|usage| usage.observed_at_ms <= now);
    // A held message that arrived while its recipient was working would have joined that turn.
    let phase = super::delivery::activity(db, identity)?.map(|activity| activity.phase.as_str());
    let inserted=db.execute("INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,context_tokens_at_arrival,context_observed_at_ms,phase_at_arrival) VALUES(?1,?2,?3,?4,?5,?6,?7,?8)
        ON CONFLICT(identity_id,request_id,source) DO NOTHING",params![identity,request,kind.as_str(),source.as_str(),checked_now(now,"Digest item clock")?,usage.map(|u|u.tokens as i64),usage.map(|u|u.observed_at_ms as i64),phase])
        .map_err(|e|classify(e,"Hold digest item"))?;
    if source == DigestSource::Result {
        // These frames have no external attempt. Their canonical result hint
        // and the Digest reference move under the same request transaction.
        db.execute(
            "DELETE FROM reply_notices WHERE request_id=? AND attempted=0",
            [request],
        )
        .map_err(|e| classify(e, "Move unattempted reply notice to Digest"))?;
    }
    Ok(inserted == 1)
}

// DigestItem visibility follows canonical metadata retention. A reference never
// extends the prompt, final or response-acceptance horizon.
const ITEM_SCOPE: &str =
    "i.identity_id=?1 AND ((?2 IS NULL AND i.checklist_id IS NULL) OR i.checklist_id=?2)
    AND a.retention_expires_at_ms>?3 AND i.sequence>?4";
pub(super) fn inventory(
    db: &Connection,
    identity: &str,
    batch: Option<&str>,
    after: u64,
    now: u64,
) -> Result<(u64, u64), StorageError> {
    db.query_row(&format!("SELECT COUNT(*),COALESCE(MAX(i.sequence),0) FROM focus_items i JOIN request_attempts a USING(request_id) WHERE {ITEM_SCOPE}"),
        params![identity,batch,checked_now(now,"Digest read clock")?,checked_i64(after,"Digest cursor")?],|r|Ok((rows::u64_at(r,0)?,rows::u64_at(r,1)?)))
        .map_err(|e|classify(e,"Read digest inventory"))
}
pub(super) fn counters(
    db: &Connection,
    identity: &str,
) -> Result<tmt_core::request::digest::DigestCounters, StorageError> {
    db.query_row(
        "SELECT due_through_sequence,delivered_digests FROM digest_counters WHERE identity_id=?",
        [identity],
        |row| {
            Ok(tmt_core::request::digest::DigestCounters {
                due_through_sequence: rows::u64_at(row, 0)?,
                delivered_digests: rows::u64_at(row, 1)?,
            })
        },
    )
    .optional()
    .map(|value| value.unwrap_or_default())
    .map_err(|e| classify(e, "Read digest counters"))
}

pub(super) fn mark_due(db: &Connection, identity: &str, through: u64) -> Result<(), StorageError> {
    db.execute("INSERT INTO digest_counters(identity_id,due_through_sequence) VALUES(?1,?2)
        ON CONFLICT(identity_id) DO UPDATE SET due_through_sequence=MAX(digest_counters.due_through_sequence,excluded.due_through_sequence)",
        params![identity,checked_i64(through,"Digest due watermark")?]).map_err(|e| classify(e,"Mark held digest range due"))?;
    Ok(())
}

pub(super) fn due_inventory(
    db: &Connection,
    identity: &str,
    through: u64,
    now: u64,
) -> Result<(u64, u64), StorageError> {
    db.query_row("SELECT COUNT(*),COALESCE(MAX(i.sequence),0) FROM focus_items i JOIN request_attempts a USING(request_id)
        WHERE i.identity_id=?1 AND i.checklist_id IS NULL AND i.sequence<=?2 AND a.retention_expires_at_ms>?3",
        params![identity,checked_i64(through,"Digest due watermark")?,checked_now(now,"Digest due clock")?],
        |r| Ok((rows::u64_at(r,0)?,rows::u64_at(r,1)?))).map_err(|e| classify(e,"Read due digest inventory"))
}

/// Drops a reference no checklist has sealed. A sealed one stays: it is already in a hand-off.
pub(super) fn release_item(
    db: &Connection,
    identity: &str,
    request: &str,
    source: DigestSource,
) -> Result<bool, StorageError> {
    db.execute(
        "DELETE FROM focus_items WHERE identity_id=?1 AND request_id=?2 AND source=?3 AND checklist_id IS NULL",
        params![identity, request, source.as_str()],
    )
    .map(|changed| changed > 0)
    .map_err(|e| classify(e, "Release a held digest reference"))
}

/// The identity's oldest held item: unsealed, or sealed into its one claimed checklist. Two index
/// lookups whose cost never grows with the delivered backlog (#5862).
pub(super) const OLDEST_HELD: &str = "SELECT MIN(held) FROM (
    SELECT MIN(i.created_at_ms) AS held FROM focus_items i JOIN request_attempts a USING(request_id)
    WHERE i.identity_id=?1 AND i.checklist_id IS NULL AND a.retention_expires_at_ms>?2
    UNION ALL
    SELECT MIN(i.created_at_ms) FROM focus_checklists c JOIN focus_items i ON i.checklist_id=c.id
    JOIN request_attempts a USING(request_id)
    WHERE c.identity_id=?1 AND c.state='claimed' AND i.identity_id=?1 AND a.retention_expires_at_ms>?2)";

pub(super) fn oldest_held(
    db: &Connection,
    identity: &str,
    now: u64,
) -> Result<Option<u64>, StorageError> {
    db.query_row(
        OLDEST_HELD,
        params![identity, checked_now(now, "Digest age clock")?],
        |row| {
            row.get::<_, Option<i64>>(0)?
                .map(|n| u64::try_from(n).map_err(|_| rusqlite::Error::InvalidQuery))
                .transpose()
        },
    )
    .map_err(|e| classify(e, "Read oldest held digest timestamp"))
}

fn item_row(r: &rusqlite::Row<'_>, identity: &str) -> rusqlite::Result<DigestItem> {
    Ok(DigestItem {
        sequence: rows::u64_at(r, 0)?,
        identity_id: identity.into(),
        request_id: r.get(1)?,
        kind: DigestKind::parse(&r.get::<_, String>(2)?).ok_or(rusqlite::Error::InvalidQuery)?,
        created_at_ms: rows::u64_at(r, 3)?,
        checklist_id: r.get(4)?,
        source: DigestSource::parse(&r.get::<_, String>(5)?)
            .ok_or(rusqlite::Error::InvalidQuery)?,
        context_tokens_at_arrival: r
            .get::<_, Option<i64>>(6)?
            .map(|n| u64::try_from(n).map_err(|_| rusqlite::Error::InvalidQuery))
            .transpose()?,
        context_observed_at_ms: r
            .get::<_, Option<i64>>(7)?
            .map(|n| u64::try_from(n).map_err(|_| rusqlite::Error::InvalidQuery))
            .transpose()?,
        phase_at_arrival: r
            .get::<_, Option<String>>(8)?
            .map(|text| {
                tmt_core::binding::session::activity::ActivityPhase::parse(&text)
                    .ok_or(rusqlite::Error::InvalidQuery)
            })
            .transpose()?,
    })
}

pub(super) fn items(
    db: &Connection,
    identity: &str,
    batch: Option<&str>,
    after: u64,
    limit: u64,
    now: u64,
) -> Result<Vec<DigestItem>, StorageError> {
    let mut q=db.prepare(&format!("SELECT i.sequence,i.request_id,i.kind,i.created_at_ms,i.checklist_id,i.source,i.context_tokens_at_arrival,i.context_observed_at_ms,i.phase_at_arrival FROM focus_items i
        JOIN request_attempts a USING(request_id) WHERE {ITEM_SCOPE} ORDER BY i.sequence LIMIT ?5"))
        .map_err(|e|classify(e,"Prepare digest checklist read"))?;
    q.query_map(
        params![
            identity,
            batch,
            checked_now(now, "Digest read clock")?,
            checked_i64(after, "Digest cursor")?,
            checked_limit(limit)?
        ],
        |r| item_row(r, identity),
    )
    .and_then(|r| r.collect())
    .map_err(|e| classify(e, "Read digest items"))
}
fn selection_clause(selection: DigestSelection) -> &'static str {
    match selection {
        DigestSelection::All => "1",
        DigestSelection::Incoming => "source='incoming'",
        DigestSelection::Notices => "source!='incoming'",
        DigestSelection::None => "0",
        DigestSelection::UrgentIncoming => {
            "source='incoming' AND EXISTS(SELECT 1 FROM request_delivery_policies p WHERE p.request_id=focus_items.request_id AND p.urgent=1)"
        }
    }
}
pub(super) fn selected_inventory(
    db: &Connection,
    identity: &str,
    through: u64,
    selection: DigestSelection,
    now: u64,
) -> Result<(u64, u64), StorageError> {
    db.query_row(&format!("SELECT COUNT(*),COALESCE(MAX(sequence),0) FROM focus_items WHERE identity_id=?1 AND checklist_id IS NULL AND sequence<=?2 AND {} AND EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=focus_items.request_id AND a.retention_expires_at_ms>?3)",selection_clause(selection)),
        params![identity,checked_i64(through,"Digest selected watermark")?,checked_now(now,"Digest selected clock")?],
        |r|Ok((rows::u64_at(r,0)?,rows::u64_at(r,1)?)))
        .map_err(|e|classify(e,"Read selected Digest inventory"))
}
pub(super) fn selected_items(
    db: &Connection,
    identity: &str,
    limit: u64,
    selection: DigestSelection,
    now: u64,
) -> Result<Vec<DigestItem>, StorageError> {
    let mut q=db.prepare(&format!("SELECT sequence,request_id,kind,created_at_ms,checklist_id,source,context_tokens_at_arrival,context_observed_at_ms,phase_at_arrival FROM focus_items WHERE identity_id=?1 AND checklist_id IS NULL AND {} AND EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=focus_items.request_id AND a.retention_expires_at_ms>?2) ORDER BY sequence LIMIT ?3",selection_clause(selection)))
        .map_err(|e|classify(e,"Prepare selected Digest items"))?;
    q.query_map(
        params![
            identity,
            checked_now(now, "Digest selected clock")?,
            checked_limit(limit)?
        ],
        |r| item_row(r, identity),
    )
    .and_then(|r| r.collect())
    .map_err(|e| classify(e, "Read selected Digest items"))
}
fn checklist_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<DigestChecklist> {
    Ok(DigestChecklist {
        id: r.get(0)?,
        identity_id: r.get(1)?,
        attempt_token: r.get(2)?,
        through_sequence: rows::u64_at(r, 3)?,
        state: DigestState::parse(&r.get::<_, String>(4)?).ok_or(rusqlite::Error::InvalidQuery)?,
        created_at_ms: rows::u64_at(r, 5)?,
        projection: match r.get::<_, String>(6)?.as_str() {
            "full" => DigestProjection::Full,
            "incoming_summary" => DigestProjection::IncomingSummary {
                incoming_count: rows::u64_at(r, 7)?,
                urgent_count: rows::u64_at(r, 8)?,
            },
            _ => return Err(rusqlite::Error::InvalidQuery),
        },
    })
}
const CHECKLIST_COLUMNS: &str = "id,identity_id,attempt_token,through_sequence,state,created_at_ms,projection,sealed_count,summary_urgent_count";
pub(super) fn checklist(
    db: &Connection,
    id: &str,
) -> Result<Option<DigestChecklist>, StorageError> {
    db.query_row(
        &format!("SELECT {CHECKLIST_COLUMNS} FROM focus_checklists WHERE id=?"),
        [id],
        checklist_row,
    )
    .optional()
    .map_err(|e| classify(e, "Read digest checklist attempt"))
}
pub(super) fn active(
    db: &Connection,
    identity: &str,
) -> Result<Option<DigestChecklist>, StorageError> {
    db.query_row(&format!("SELECT {CHECKLIST_COLUMNS} FROM focus_checklists WHERE identity_id=? AND state='claimed'"),[identity],checklist_row)
        .optional().map_err(|e|classify(e,"Read active digest checklist"))
}
pub(super) fn create_checklist(
    db: &Connection,
    b: &DigestChecklist,
    now: u64,
    opportunity: tmt_core::request::digest::DigestOpportunity,
    sealed_count: u64,
    selection: DigestSelection,
    members: Option<&[u64]>,
) -> Result<(), StorageError> {
    let input_opportunity = opportunity;
    let opportunity = match opportunity {
        tmt_core::request::digest::DigestOpportunity::Idle => "idle",
        tmt_core::request::digest::DigestOpportunity::TurnBoundary => "turn_boundary",
    };
    let (projection, urgent) = match b.projection {
        DigestProjection::Full if members.is_none() => ("full", None),
        DigestProjection::Full => {
            return Err(StorageError::new(
                StorageErrorCode::Unknown,
                "Full checklist cannot seal summary membership",
            ));
        }
        DigestProjection::IncomingSummary {
            incoming_count,
            urgent_count,
        } => {
            if members.is_none_or(|items| items.len() as u64 != incoming_count)
                || sealed_count != incoming_count
                || urgent_count > incoming_count
            {
                return Err(StorageError::new(
                    StorageErrorCode::Unknown,
                    "Invalid summary membership",
                ));
            }
            ("incoming_summary", Some(urgent_count as i64))
        }
    };
    db.execute("INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms,opportunity,sealed_count,projection,summary_urgent_count) VALUES(?1,?2,?3,?4,'claimed',?5,?6,?7,?8,?9)",
        params![b.id,b.identity_id,b.attempt_token,checked_i64(b.through_sequence,"Digest snapshot sequence")?,checked_now(b.created_at_ms,"Digest claim clock")?,opportunity,checked_i64(sealed_count,"Digest sealed count")?,projection,urgent])
        .map_err(|e|classify(e,"Claim digest checklist"))?;
    if let Some(members) = members {
        let document = serde_json::to_string(members).expect("sequences serialize");
        let changed = db.execute("UPDATE focus_items SET checklist_id=?1 WHERE identity_id=?2 AND checklist_id IS NULL AND source='incoming' AND sequence IN (SELECT value FROM json_each(?3))", params![b.id,b.identity_id,document])
            .map_err(|e|classify(e,"Seal eligible Incoming summary membership"))?;
        if changed as u64 != sealed_count {
            return Err(StorageError::new(
                StorageErrorCode::Unknown,
                "Summary membership changed",
            ));
        }
        return Ok(());
    }
    db.execute(&format!("UPDATE focus_items SET checklist_id=?1 WHERE identity_id=?2 AND checklist_id IS NULL AND sequence<=?3
        AND {} AND EXISTS(SELECT 1 FROM request_attempts a WHERE a.request_id=focus_items.request_id AND a.retention_expires_at_ms>?4)",selection_clause(selection)),
        params![b.id,b.identity_id,checked_i64(b.through_sequence,"Digest snapshot sequence")?,checked_now(now,"Digest claim clock")?])
        .map_err(|e|classify(e,"Seal digest checklist membership"))?;
    super::super::capture_batches::reserve_checklist(
        db,
        &b.identity_id,
        &b.id,
        now,
        input_opportunity,
    )?;
    Ok(())
}
pub(super) fn settle(
    db: &Connection,
    b: &DigestChecklist,
    state: DigestState,
    now: u64,
    carry: tmt_core::request::digest::DigestCarry,
) -> Result<(), StorageError> {
    let message_started = carry.message_started();
    // The existing writer transaction serializes allocation with every Core change.
    // A delivered checklist waits on later evidence (#4858): `confirmed_at_ms` stays null until it
    // comes (a prompt that carries an idle paste, the end of the continuation a Stop hook started).
    let changed=db.execute("UPDATE focus_checklists SET state=?1,settled_at_ms=?5,confirmed_at_ms=CASE WHEN projection='incoming_summary' THEN ?5 ELSE confirmed_at_ms END,settlement_sequence=(SELECT value+1 FROM change_cursor WHERE id=1) WHERE id=?2 AND identity_id=?3 AND attempt_token=?4 AND state='claimed'",
        params![state.as_str(),b.id,b.identity_id,b.attempt_token,checked_now(now,"Digest settlement clock")?]).map_err(|e|classify(e,"Settle digest checklist"))?;
    if changed != 1 {
        return Err(StorageError::new(
            StorageErrorCode::Unknown,
            "Digest checklist claim changed",
        ));
    }
    super::super::capture_batches::settle_checklist(
        db,
        &b.id,
        match state {
            DigestState::Delivered => Some("delivered"),
            DigestState::Uncertain => Some("uncertain"),
            _ => None,
        },
    )?;
    // An idle paste typed into a running turn reaches the model with no prompt to confirm it, so
    // it is confirmed here and never offered again at that turn's Stop (#5869). A wake line
    // carries no checklist text: only its prompt hook confirms it (#6985).
    if state == DigestState::Delivered
        && carry != tmt_core::request::digest::DigestCarry::WakeLine
        && b.projection == DigestProjection::Full
        && (message_started || super::delivery::folds_typed_text_now(db, &b.identity_id)?)
    {
        let carried = db
            .execute(
                "UPDATE focus_checklists SET confirmed_at_ms=?2 WHERE id=?1 AND (?3 OR opportunity='idle')
                 AND confirmed_at_ms IS NULL",
                params![b.id, checked_now(now, "Digest carried clock")?,message_started],
            )
            .map_err(|e| classify(e, "Confirm a carried digest checklist"))?;
        if carried == 1 {
            super::super::capture_batches::confirm_checklist_batch(db, &b.identity_id, &b.id)?;
        }
    }
    if state == DigestState::Delivered {
        db.execute("INSERT INTO digest_counters(identity_id,delivered_digests) VALUES(?1,1)
            ON CONFLICT(identity_id) DO UPDATE SET delivered_digests=digest_counters.delivered_digests+1", [&b.identity_id])
            .map_err(|e| classify(e,"Count successful digest delivery"))?;
    }
    if state == DigestState::Unsent {
        // A prompt hook may already have handed this claim over and confirmed it (#6985): its
        // items reached the model, so a failed paste afterwards never releases them. Only a
        // hook confirms a full checklist before an unsent settlement; a summary's confirmation
        // comes from this settlement itself.
        db.execute(
            "UPDATE focus_items SET checklist_id=NULL WHERE checklist_id=?1 AND NOT EXISTS(
             SELECT 1 FROM focus_checklists WHERE id=?1 AND projection='full' AND confirmed_at_ms IS NOT NULL)",
            [&b.id],
        )
        .map_err(|e| classify(e, "Release definitely-unsent digest membership"))?;
    }
    Ok(())
}

/// The scope of an idle checklist that was typed and no prompt has carried yet.
const UNCONFIRMED: &str = "c.identity_id=?1 AND c.projection='full' AND c.state='delivered' AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL";

pub(super) fn unconfirmed_items(
    db: &Connection,
    identity: &str,
    limit: u64,
    now: u64,
) -> Result<Vec<DigestItem>, StorageError> {
    let mut q = db
        .prepare(&format!(
            "SELECT i.sequence,i.request_id,i.kind,i.created_at_ms,i.checklist_id,i.source,i.context_tokens_at_arrival,i.context_observed_at_ms,i.phase_at_arrival
             FROM focus_items i JOIN focus_checklists c ON c.id=i.checklist_id JOIN request_attempts a USING(request_id)
             WHERE {UNCONFIRMED} AND a.retention_expires_at_ms>?2 ORDER BY i.sequence LIMIT ?3"
        ))
        .map_err(|e| classify(e, "Prepare unconfirmed digest read"))?;
    q.query_map(
        params![
            identity,
            checked_now(now, "Digest read clock")?,
            checked_limit(limit)?
        ],
        |r| item_row(r, identity),
    )
    .and_then(|r| r.collect())
    .map_err(|e| classify(e, "Read unconfirmed digest items"))
}

/// Returns the named unconfirmed items to the held pool. The checklist keeps its settlement; only
/// the membership moves, so a later claim seals each request again.
pub(super) fn release_unconfirmed(
    db: &Connection,
    identity: &str,
    sequences: &[u64],
) -> Result<u64, StorageError> {
    let mut released = 0;
    for sequence in sequences {
        released += db
            .execute(
                &format!(
                    "UPDATE focus_items SET checklist_id=NULL WHERE identity_id=?1 AND sequence=?2 AND checklist_id IN
                     (SELECT c.id FROM focus_checklists c WHERE {UNCONFIRMED})"
                ),
                params![identity, checked_i64(*sequence, "Digest release sequence")?],
            )
            .map_err(|e| classify(e, "Release unconfirmed digest members"))? as u64;
    }
    Ok(released)
}

/// Confirms the unconfirmed idle checklists that hold nothing left to offer: no member among the
/// `open` sequences and none past `scanned_through`. Their closed members stop being rescanned.
pub(super) fn retire_unconfirmed(
    db: &Connection,
    identity: &str,
    open: &[u64],
    scanned_through: u64,
    now: u64,
) -> Result<u64, StorageError> {
    let open = serde_json::to_string(open).expect("sequences serialize");
    db.execute(
        &format!(
            "UPDATE focus_checklists AS c SET confirmed_at_ms=?2 WHERE {UNCONFIRMED}
             AND NOT EXISTS (SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id
                 AND (i.sequence>?3 OR i.sequence IN (SELECT value FROM json_each(?4))))"
        ),
        params![
            identity,
            checked_now(now, "Digest retirement clock")?,
            checked_i64(scanned_through, "Digest scan bound")?,
            open
        ],
    )
    .map(|changed| changed as u64)
    .map_err(|e| classify(e, "Retire unconfirmed digest checklists"))
}

/// The identity's turn-boundary claim made at or before `claimed_before`, still claimed.
pub(super) fn stale_turn_boundary_claim(
    db: &Connection,
    identity: &str,
    claimed_before: u64,
) -> Result<Option<DigestChecklist>, StorageError> {
    db.query_row(
        &format!(
            "SELECT {CHECKLIST_COLUMNS} FROM focus_checklists WHERE identity_id=?1 AND state='claimed'
             AND opportunity='turn_boundary' AND created_at_ms<=?2"
        ),
        params![identity, checked_now(claimed_before, "Digest stale claim bound")?],
        checklist_row,
    )
    .optional()
    .map_err(|e| classify(e, "Read stranded digest claim"))
}

/// Settles a stranded claim `uncertain` and confirmed, and returns `release` to the held pool.
pub(super) fn reap_claim(
    db: &Connection,
    b: &DigestChecklist,
    release: &[u64],
    now: u64,
) -> Result<(), StorageError> {
    let now = checked_now(now, "Digest reap clock")?;
    let changed = db
        .execute(
            "UPDATE focus_checklists SET state='uncertain',settled_at_ms=?3,confirmed_at_ms=?3,
             settlement_sequence=(SELECT value+1 FROM change_cursor WHERE id=1)
             WHERE id=?1 AND identity_id=?2 AND state='claimed'",
            params![b.id, b.identity_id, now],
        )
        .map_err(|e| classify(e, "Reap stranded digest claim"))?;
    if changed != 1 {
        return Err(StorageError::new(
            StorageErrorCode::Unknown,
            "Digest checklist claim changed",
        ));
    }
    for sequence in release {
        db.execute(
            "UPDATE focus_items SET checklist_id=NULL WHERE checklist_id=?1 AND sequence=?2",
            params![b.id, checked_i64(*sequence, "Digest release sequence")?],
        )
        .map_err(|e| classify(e, "Release stranded digest members"))?;
    }
    Ok(())
}

/// Whether a Stop hook handed this identity a checklist and the continuation that follows has not
/// ended: the provider is working although its activity reads idle.
pub(super) fn continuation_open(db: &Connection, identity: &str) -> Result<bool, StorageError> {
    db.query_row(
        "SELECT EXISTS(SELECT 1 FROM focus_checklists WHERE identity_id=?1 AND projection='full' AND opportunity='turn_boundary'
         AND state IN ('delivered','uncertain') AND confirmed_at_ms IS NULL)",
        [identity],
        |row| row.get(0),
    )
    .map_err(|e| classify(e, "Read an open Stop continuation"))
}

/// The continuation ended or a prompt arrived: the Stop that was blocked is over.
pub(super) fn end_continuation(
    db: &Connection,
    identity: &str,
    now: u64,
) -> Result<u64, StorageError> {
    db.execute(
        "UPDATE focus_checklists SET confirmed_at_ms=?2 WHERE identity_id=?1 AND projection='full' AND opportunity='turn_boundary'
         AND state IN ('delivered','uncertain') AND confirmed_at_ms IS NULL",
        params![identity, checked_now(now, "Digest continuation clock")?],
    )
    .map(|changed| changed as u64)
    .map_err(|e| classify(e, "End a Stop continuation"))
}

/// The idle checklist a wake line's prompt hook may hand over: still claimed or delivered, so a
/// provider that submits the typed line before the paste settles still finds it (#6985).
const PROMPT_HANDOFF: &str = "c.identity_id=?1 AND c.projection='full' AND c.state IN ('claimed','delivered') AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL";

/// Whether `id` is this identity's own idle checklist, claimed or delivered, still unconfirmed
/// and still holding its items: the only checklist a wake line's prompt hook may hand over
/// (#6985). Once a turn boundary offered its items again they left it, so a late line names
/// nothing.
pub(super) fn prompt_handoff_open(
    db: &Connection,
    identity: &str,
    id: &str,
) -> Result<bool, StorageError> {
    db.query_row(
        &format!(
            "SELECT EXISTS(SELECT 1 FROM focus_checklists c WHERE {PROMPT_HANDOFF} AND c.id=?2
             AND EXISTS(SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id))"
        ),
        params![identity, id],
        |row| row.get(0),
    )
    .map_err(|e| classify(e, "Read a prompt-hook checklist"))
}

/// Confirms the checklist a prompt hook handed over; `false` when it was no longer open.
pub(super) fn confirm_prompt_handoff(
    db: &Connection,
    identity: &str,
    id: &str,
    now: u64,
) -> Result<bool, StorageError> {
    let changed = db
        .execute(
            &format!("UPDATE focus_checklists AS c SET confirmed_at_ms=?3 WHERE {PROMPT_HANDOFF} AND c.id=?2"),
            params![identity, id, checked_now(now, "Digest confirmation clock")?],
        )
        .map_err(|e| classify(e, "Confirm a prompt-hook checklist"))?;
    if changed == 1 {
        super::super::capture_batches::confirm_checklist_batch(db, identity, id)?;
    }
    Ok(changed == 1)
}

/// A prompt that names a request of an unconfirmed idle checklist confirms that checklist.
pub(super) fn confirm_by_prompt(
    db: &Connection,
    identity: &str,
    prompt: &str,
    now: u64,
) -> Result<u64, StorageError> {
    let ids = {
        let mut statement=db.prepare(&format!("UPDATE focus_checklists AS c SET confirmed_at_ms=?3 WHERE {UNCONFIRMED}
            AND EXISTS(SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id AND instr(?2,i.request_id)>0) RETURNING id"))
            .map_err(|e|classify(e,"Prepare typed checklist confirmation"))?;
        statement
            .query_map(
                params![
                    identity,
                    prompt,
                    checked_now(now, "Digest confirmation clock")?
                ],
                |row| row.get::<_, String>(0),
            )
            .map_err(|e| classify(e, "Confirm typed checklist"))?
            .collect::<Result<Vec<_>, _>>()
            .map_err(|e| classify(e, "Read confirmed checklists"))?
    };
    for id in &ids {
        super::super::capture_batches::confirm_checklist_batch(db, identity, id)?;
    }
    Ok(ids.len() as u64)
}

pub(super) fn has_item(
    db: &Connection,
    identity: &str,
    request: &str,
    source: DigestSource,
) -> Result<bool, StorageError> {
    db.query_row("SELECT EXISTS(SELECT 1 FROM focus_items WHERE identity_id=?1 AND request_id=?2 AND source=?3)",params![identity,request,source.as_str()],|r|r.get(0)).map_err(|e|classify(e,"Read held digest reference"))
}

pub(super) fn prune_settled(db: &Connection, cutoff: u64, limit: u64) -> Result<(), StorageError> {
    // Canonical request cleanup cascades expired member links. Definite-unsent
    // settlement already released its members. Keep claimed/uncertain records
    // discoverable even after their members expire: age is no replay lease.
    db.execute(
        "DELETE FROM focus_checklists WHERE id IN (
            SELECT id FROM focus_checklists INDEXED BY focus_checklists_settled_cleanup
            WHERE state IN ('delivered','definitely_unsent') AND created_at_ms<=?1
              AND NOT EXISTS (SELECT 1 FROM focus_items WHERE checklist_id=focus_checklists.id)
            ORDER BY created_at_ms,id LIMIT ?2
        )",
        params![
            checked_i64(cutoff, "Digest bookkeeping cutoff")?,
            checked_limit(limit)?
        ],
    )
    .map_err(|error| classify(error, "Prune settled Digest checklists"))?;
    Ok(())
}

pub(super) fn history(
    db: &Connection,
    identity: &str,
    checklist: Option<&str>,
    after: u64,
    limit: u64,
) -> Result<tmt_core::request::digest::DigestHistoryPage, StorageError> {
    use tmt_core::request::digest::{DigestHistoryChecklist, DigestHistoryPage, DigestOpportunity};
    let through_sequence = db
        .query_row("SELECT value FROM change_cursor WHERE id=1", [], |r| {
            rows::u64_at(r, 0)
        })
        .map_err(|e| classify(e, "Read checklist history watermark"))?;
    let (retained_from_sequence, legacy_settled_count) = db.query_row(
        "SELECT MIN(settlement_sequence),COUNT(CASE WHEN settlement_sequence IS NULL AND state!='claimed' THEN 1 END)
         FROM focus_checklists WHERE identity_id=?", [identity], |r| Ok((rows::optional_u64_at(r, 0)?, rows::u64_at(r, 1)?)))
        .map_err(|e| classify(e, "Read retained checklist history evidence"))?;
    let mut query = db
        .prepare(&format!(
            "SELECT {CHECKLIST_COLUMNS},settlement_sequence,settled_at_ms,opportunity,sealed_count
         FROM focus_checklists WHERE identity_id=?1 AND settlement_sequence IS NOT NULL
         AND ((?2 IS NULL AND settlement_sequence>?3) OR id=?2)
         ORDER BY settlement_sequence LIMIT ?4"
        ))
        .map_err(|e| classify(e, "Prepare checklist history"))?;
    let checklists = query
        .query_map(
            params![
                identity,
                checklist,
                checked_i64(after, "History cursor")?,
                checked_limit(limit)?
            ],
            |r| {
                let opportunity = match r.get::<_, Option<String>>(11)?.as_deref() {
                    None => None,
                    Some("idle") => Some(DigestOpportunity::Idle),
                    Some("turn_boundary") => Some(DigestOpportunity::TurnBoundary),
                    _ => return Err(rusqlite::Error::InvalidQuery),
                };
                Ok(DigestHistoryChecklist {
                    checklist: checklist_row(r)?,
                    settlement_sequence: rows::u64_at(r, 9)?,
                    settled_at_ms: rows::optional_u64_at(r, 10)?,
                    opportunity,
                    sealed_count: rows::optional_u64_at(r, 12)?,
                })
            },
        )
        .and_then(|rows| rows.collect())
        .map_err(|e| classify(e, "Read checklist history"))?;
    Ok(DigestHistoryPage {
        checklists,
        through_sequence,
        retained_from_sequence,
        legacy_settled_count,
    })
}
