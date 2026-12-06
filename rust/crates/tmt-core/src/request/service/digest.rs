use super::super::digest::{
    self, DigestChecklist, DigestOpportunity, DigestPolicy, DigestPolicyView, DigestPolicyWrite,
    DigestRejection, DigestState,
};
use super::*;
mod summary;

fn digest_error<E>(reason: DigestRejection) -> RequestError<E> {
    RequestError::Digest(reason)
}

fn digest_identity<E>(
    records: &dyn RequestRecords<Error = E>,
    id: &str,
) -> Result<(), RequestError<E>> {
    if !crate::dispatch::canonical_id(id) {
        return Err(digest_error(DigestRejection::Invalid));
    }
    if !records.identity_is_active(id)? {
        return Err(digest_error(DigestRejection::IdentityUnavailable));
    }
    Ok(())
}

/// How many unconfirmed items one claim looks through, so a pile of closed requests cannot hide
/// an open one behind the caller's own limit.
const MAX_UNCONFIRMED_SCAN: u64 = 512;

/// Whether an item is worth offering again. A request that no longer admits a first final
/// (answered, withdrawn or expired) has nothing left to ask, so a paste the seat saw or answered
/// from its inbox is not offered twice. A result or timeout notice names a final the seat may not
/// have read, so it stays (#4858).
fn worth_offering<E>(
    records: &mut dyn RequestRecords<Error = E>,
    item: &digest::DigestItem,
    now: u64,
) -> Result<bool, RequestError<E>> {
    if item.source == digest::DigestSource::Incoming {
        return Ok(
            context(records, &item.request_id, now)?.is_some_and(|context| {
                responses::first_final_refusal(&context.attempt, now).is_none()
            }),
        );
    }
    // A notice its originator already acknowledged with `x ack` needs no second look (#5869).
    Ok(records
        .find_attention(&item.identity_id, &item.request_id)?
        .is_none_or(|record| {
            record.acknowledged_revision < record.revision
                && record.acknowledged_through < record.revision
        }))
}

/// The unconfirmed items one claim looked through: those worth offering again, oldest first, and
/// how far the scan reached (`MAX_JS_SAFE_INTEGER` when it saw them all).
struct Unconfirmed {
    open: Vec<digest::DigestItem>,
    scanned_through: u64,
}

fn unconfirmed<E>(
    records: &mut dyn RequestRecords<Error = E>,
    identity: &str,
    now: u64,
) -> Result<Unconfirmed, RequestError<E>> {
    let scanned = records.digest_unconfirmed_items(identity, MAX_UNCONFIRMED_SCAN, now)?;
    let scanned_through = match scanned.last() {
        Some(last) if scanned.len() as u64 == MAX_UNCONFIRMED_SCAN => last.sequence,
        _ => MAX_JS_SAFE_INTEGER,
    };
    let mut open = Vec::new();
    for item in scanned {
        if worth_offering(records, &item, now)? {
            open.push(item);
        }
    }
    Ok(Unconfirmed {
        open,
        scanned_through,
    })
}

/// The unconfirmed items worth offering again, at most `limit`, oldest first.
fn reofferable<E>(
    records: &mut dyn RequestRecords<Error = E>,
    identity: &str,
    limit: u64,
    now: u64,
    selection: digest::DigestSelection,
) -> Result<Vec<digest::DigestItem>, RequestError<E>> {
    let open = unconfirmed(records, identity, now)?.open;
    let mut open = selected_items(records, open, selection)?;
    open.truncate(limit as usize);
    Ok(open)
}
fn selected_items<E>(
    records: &dyn RequestRecords<Error = E>,
    items: Vec<digest::DigestItem>,
    selection: digest::DigestSelection,
) -> Result<Vec<digest::DigestItem>, RequestError<E>> {
    if selection == digest::DigestSelection::All {
        return Ok(items);
    }
    let mut admitted = Vec::new();
    for item in items {
        if (selection == digest::DigestSelection::Notices
            && item.source != digest::DigestSource::Incoming)
            || (item.source == digest::DigestSource::Incoming
                && (selection == digest::DigestSelection::Incoming
                    || (selection == digest::DigestSelection::UrgentIncoming
                        && records.delivery_policy(&item.request_id)?.urgent)))
        {
            admitted.push(item);
        }
    }
    Ok(admitted)
}

/// Settles the identity's stranded turn-boundary claim, if it has one: `uncertain`, never typed
/// again, with no continuation to wait for, and its items that are still worth offering back in
/// the held pool (they are offered again by request id, as any unconfirmed item is). An idle
/// claim is never reaped: nothing bounds how long the foreground takes to type it.
fn reap_stranded_claim<E>(
    records: &mut dyn RequestRecords<Error = E>,
    identity: &str,
    now: u64,
) -> Result<bool, RequestError<E>> {
    let Some(stale) = records
        .stale_turn_boundary_claim(identity, now.saturating_sub(digest::STALE_HOOK_CLAIM_MS))?
    else {
        return Ok(false);
    };
    if stale.projection != digest::DigestProjection::Full {
        records.settle_digest_checklist(
            &stale,
            DigestState::Uncertain,
            now,
            digest::DigestCarry::Text {
                message_started: false,
            },
        )?;
        summary::settled_marker(records, &stale, now)?;
        return Ok(true);
    }
    let release: Vec<u64> = stranded_open_items(records, &stale, now)?
        .into_iter()
        .map(|item| item.sequence)
        .collect();
    records.reap_digest_claim(&stale, &release, now)?;
    Ok(true)
}

/// The items of a stranded turn-boundary claim that are worth offering again.
fn stranded_open_items<E>(
    records: &mut dyn RequestRecords<Error = E>,
    stale: &DigestChecklist,
    now: u64,
) -> Result<Vec<digest::DigestItem>, RequestError<E>> {
    if stale.projection != digest::DigestProjection::Full {
        return Ok(Vec::new());
    }
    let mut open = Vec::new();
    let mut after = 0;
    loop {
        let page = records.digest_items(&stale.identity_id, Some(&stale.id), after, 128, now)?;
        let Some(last) = page.last() else { break };
        after = last.sequence;
        let full = page.len() == 128;
        for item in page {
            if worth_offering(records, &item, now)? {
                open.push(item);
            }
        }
        if !full {
            break;
        }
    }
    Ok(open)
}

impl<R: RequestRepository, C: Fn() -> u64> RequestService<'_, R, C> {
    /// Inspect a checklist's projection within its identity's retained records.
    pub fn digest_projection(
        &mut self,
        identity: &str,
        checklist: &str,
    ) -> Result<Option<digest::DigestProjection>, RequestError<R::Error>> {
        self.repository.with_request_observation(|records| {
            digest_identity(records, identity)?;
            Ok(records
                .digest_checklist(checklist)?
                .filter(|b| b.identity_id == identity)
                .map(|b| b.projection))
        })
    }
    /// Uses the same first-final eligibility as reply admission, without renewing
    /// retention or acknowledging attention.
    pub fn digest_reply_context(
        &mut self,
        id: &str,
    ) -> Result<Option<(RequestContext, bool)>, RequestError<R::Error>> {
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            Ok(context(records, id, now)?.map(|context| {
                let replyable = responses::first_final_refusal(&context.attempt, now).is_none();
                (context, replyable)
            }))
        })
    }

    pub fn digest_result_context(
        &mut self,
        id: &str,
    ) -> Result<Option<FinalResponse>, RequestError<R::Error>> {
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            Ok(records
                .find_response(id)?
                .filter(|r| now < r.response_expires_at_ms))
        })
    }
    pub fn write_digest(
        &mut self,
        input: DigestPolicyWrite,
    ) -> Result<DigestPolicyView, RequestError<R::Error>> {
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let now = positive(clock())?;
            digest_identity(records, &input.identity_id)?;
            digest_identity(records, &input.owner_identity_id)?;
            digest_identity(records, &input.setter_identity_id)?;
            if input.until_ms > MAX_JS_SAFE_INTEGER
                || (input.until_ms != 0 && input.until_ms <= now)
                || input.max_hold_ms.is_some_and(|hold| {
                    input.until_ms == 0 || !(1..=MAX_JS_SAFE_INTEGER).contains(&hold)
                })
            {
                return Err(digest_error(DigestRejection::Invalid));
            }
            let old = records.digest_policy(&input.identity_id)?;
            let revision = old.as_ref().map_or(0, |p| p.revision);
            if revision != input.expected_revision {
                return Err(digest_error(DigestRejection::Conflict));
            }
            if revision >= MAX_JS_SAFE_INTEGER {
                return Err(RequestError::RevisionExhausted);
            }
            let policy = DigestPolicy {
                identity_id: input.identity_id,
                revision: revision + 1,
                until_ms: input.until_ms,
                owner_identity_id: input.owner_identity_id,
                setter_identity_id: input.setter_identity_id,
                max_hold_ms: input.max_hold_ms,
            };
            records.write_digest_policy(&policy)?;
            policy_view(records, &policy.identity_id.clone(), Some(policy), now)
        })
    }

    pub fn digest_policies(
        &mut self,
        ids: &[String],
    ) -> Result<Vec<DigestPolicyView>, RequestError<R::Error>> {
        if ids.is_empty() || ids.len() > 256 {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            ids.iter()
                .map(|id| {
                    digest_identity(records, id)?;
                    let policy = records.digest_policy(id)?;
                    policy_view(records, id, policy, now)
                })
                .collect()
        })
    }

    /// Add idle eligibility for this call's retained, unsealed range only.
    pub fn make_digest_due(
        &mut self,
        identity: &str,
    ) -> Result<digest::DigestDue, RequestError<R::Error>> {
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            let (held_count, through_sequence) =
                records.digest_inventory(identity, None, 0, now)?;
            if held_count > 0 {
                records.mark_digest_due(identity, through_sequence)?;
            }
            Ok(digest::DigestDue {
                held_count,
                through_sequence,
            })
        })
    }

    pub fn digest_stats(
        &mut self,
        ids: &[String],
    ) -> Result<Vec<digest::DigestStats>, RequestError<R::Error>> {
        if ids.is_empty() || ids.len() > 256 {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            ids.iter()
                .map(|identity| {
                    digest_identity(records, identity)?;
                    let policy = records.digest_policy(identity)?;
                    let view = policy_view(records, identity, policy, now)?;
                    let counters = records.digest_counters(identity)?;
                    let pending = records.digest_inventory(identity, None, 0, now)?.0;
                    let due_count = if view.active_checklist.is_some() {
                        0
                    } else {
                        records
                            .digest_selected_inventory(
                                identity,
                                claim_bound(records, identity, DigestOpportunity::Idle, now)?,
                                receiving_selection(records, identity, now)?,
                                now,
                            )?
                            .0
                    };
                    let next_eligible_at_ms = if view.active_checklist.is_some() || pending == 0 {
                        None
                    } else if due_count > 0 {
                        Some(now)
                    } else {
                        let expiry = view.policy.as_ref().map(|p| p.until_ms);
                        let change = records
                            .orchestration_receiving_policy(identity, now)?
                            .and_then(|p| p.next_change_at_ms);
                        expiry
                            .into_iter()
                            .chain(change)
                            .filter(|at| *at > now)
                            .min()
                    };
                    Ok(digest::DigestStats {
                        identity_id: identity.clone(),
                        held_count: view.held_count,
                        oldest_held_age_ms: records
                            .digest_oldest_held(identity, now)?
                            .map(|at| now.saturating_sub(at)),
                        delivered_digests: counters.delivered_digests,
                        due_count,
                        next_eligible_at_ms,
                        observed_at_ms: now,
                    })
                })
                .collect()
        })
    }

    pub fn digest_checklist_items(
        &mut self,
        identity: &str,
        checklist: Option<&str>,
        after: u64,
        limit: u64,
    ) -> Result<(Vec<digest::DigestItem>, u64), RequestError<R::Error>> {
        if after > MAX_JS_SAFE_INTEGER || !(1..=128).contains(&limit) {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            if let Some(id) = checklist {
                let batch = records
                    .digest_checklist(id)?
                    .ok_or_else(|| digest_error(DigestRejection::StateInvalid))?;
                if batch.identity_id != identity {
                    return Err(digest_error(DigestRejection::AttemptMismatch));
                }
            }
            // Old references remain auditable, but a person has no agent checklist.
            if records.identity_is_user(identity)? {
                return Ok((Vec::new(), 0));
            }
            let (count, _) = records.digest_inventory(identity, checklist, after, now)?;
            let items = records.digest_items(identity, checklist, after, limit, now)?;
            Ok((items, count))
        })
    }

    /// Storage-only evidence; a page contains at most 128 member inputs in total.
    pub fn digest_checklist_history(
        &mut self,
        identity: &str,
        checklist: Option<&str>,
        after: u64,
        limit: u64,
    ) -> Result<digest::DigestHistoryRead, RequestError<R::Error>> {
        if after > MAX_JS_SAFE_INTEGER || !(1..=128).contains(&limit) {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            if let Some(id) = checklist {
                let batch = records
                    .digest_checklist(id)?
                    .ok_or_else(|| digest_error(DigestRejection::StateInvalid))?;
                if batch.identity_id != identity {
                    return Err(digest_error(DigestRejection::AttemptMismatch));
                }
            }
            let page = records.digest_history(
                identity,
                checklist,
                after,
                if checklist.is_some() { 1 } else { limit + 1 },
            )?;
            let mut checklists = Vec::new();
            let mut budget = if checklist.is_some() { limit } else { 128 };
            let mut next_after = None;
            for evidence in page.checklists {
                let item_after = if checklist.is_some() { after } else { 0 };
                let retained_count = records
                    .digest_inventory(identity, Some(&evidence.checklist.id), 0, now)?
                    .0;
                let remaining = if item_after == 0 {
                    retained_count
                } else {
                    records
                        .digest_inventory(identity, Some(&evidence.checklist.id), item_after, now)?
                        .0
                };
                // Keep ordinary batches inline and move the next batch to another page.
                // A batch larger than the entire input budget uses exact-checklist continuation.
                if checklist.is_none()
                    && !checklists.is_empty()
                    && (checklists.len() >= limit as usize || remaining > budget)
                {
                    next_after = checklists
                        .last()
                        .map(|r: &digest::DigestHistoryRecord| r.evidence.settlement_sequence);
                    break;
                }
                let items = if budget == 0 {
                    Vec::new()
                } else {
                    records.digest_items(
                        identity,
                        Some(&evidence.checklist.id),
                        item_after,
                        budget,
                        now,
                    )?
                };
                let next_item_after = if remaining > items.len() as u64 {
                    items.last().map(|item| item.sequence)
                } else {
                    None
                };
                budget -= items.len() as u64;
                checklists.push(digest::DigestHistoryRecord {
                    evidence,
                    retained_count,
                    items,
                    next_item_after,
                });
            }
            Ok(digest::DigestHistoryRead {
                observed_at_ms: now,
                through_sequence: page.through_sequence,
                retained_from_sequence: page.retained_from_sequence,
                legacy_settled_count: page.legacy_settled_count,
                delivered_digests: records.digest_counters(identity)?.delivered_digests,
                checklists,
                next_after,
            })
        })
    }

    /// The held items a claim for `opportunity` may seal, in order and with the same
    /// eligibility as the claim itself. Nothing is claimed or marked read.
    pub fn digest_claimable_items(
        &mut self,
        identity: &str,
        opportunity: DigestOpportunity,
        limit: u64,
    ) -> Result<Vec<digest::DigestItem>, RequestError<R::Error>> {
        if !(1..=128).contains(&limit) {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            let bound = claim_bound(records, identity, opportunity, now)?;
            let selection = receiving_selection(records, identity, now)?;
            let mut items = records.digest_selected_items(identity, limit, selection, now)?;
            if opportunity == DigestOpportunity::TurnBoundary {
                // The provider's own hook output is a different channel from the paste
                // that may have been lost, so it may offer those items again (#4858).
                items.extend(reofferable(records, identity, limit, now, selection)?);
                // A stranded claim is settled by the next claim, which returns its open items
                // to the pool; the fit measured here must already see them (#4871).
                if let Some(stale) = records.stale_turn_boundary_claim(
                    identity,
                    now.saturating_sub(digest::STALE_HOOK_CLAIM_MS),
                )? {
                    items.extend(stranded_open_items(records, &stale, now)?);
                }
                items.sort_by_key(|item| item.sequence);
                items.truncate(limit as usize);
            }
            items.retain(|item| item.sequence <= bound);
            let items = selected_items(records, items, selection)?;
            Ok(items)
        })
    }

    /// The caller admits an opportunity; policy and sealed membership are rechecked
    /// in the writer transaction. A claimed record is never a replay lease.
    /// `through_limit` seals only the items up to that sequence, so the caller can
    /// claim exactly the prefix it can deliver; the rest stays held in order.
    pub fn claim_digest_checklist(
        &mut self,
        identity: &str,
        id: String,
        token: String,
        opportunity: DigestOpportunity,
        through_limit: Option<u64>,
    ) -> Result<Option<DigestChecklist>, RequestError<R::Error>> {
        if !crate::dispatch::canonical_id(&id) || !crate::dispatch::canonical_id(&token) {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            if let Some(existing) = records.digest_checklist(&id)? {
                if existing.identity_id != identity || existing.attempt_token != token {
                    return Err(digest_error(DigestRejection::AttemptMismatch));
                }
                // Repeated claims return no transport permission, including a
                // crash whose external effect cannot be established.
                return Ok(None);
            }
            if records.active_digest_checklist(identity)?.is_some()
                && !reap_stranded_claim(records, identity, now)?
            {
                return Ok(None);
            }
            let bound = claim_bound(records, identity, opportunity, now)?
                .min(through_limit.unwrap_or(MAX_JS_SAFE_INTEGER));
            let selection = receiving_selection(records, identity, now)?;
            if opportunity == DigestOpportunity::TurnBoundary {
                let scan = unconfirmed(records, identity, now)?;
                let selected = selected_items(records, scan.open, selection)?;
                let (again, later): (Vec<u64>, Vec<u64>) = selected
                    .iter()
                    .map(|item| item.sequence)
                    .partition(|sequence| *sequence <= bound);
                records.release_unconfirmed_digest(identity, &again)?;
                // What was skipped as closed stays unconfirmed no longer: a checklist with no
                // item left to offer stops counting against the scan (#4871).
                if selection == digest::DigestSelection::All {
                    records.retire_unconfirmed_digest(
                        identity,
                        &later,
                        scan.scanned_through,
                        now,
                    )?;
                }
            }
            let (count, through_sequence) =
                records.digest_selected_inventory(identity, bound, selection, now)?;
            if count == 0 {
                return Ok(None);
            }
            let checklist = DigestChecklist {
                id,
                identity_id: identity.into(),
                attempt_token: token,
                through_sequence,
                state: DigestState::Claimed,
                created_at_ms: now,
                projection: digest::DigestProjection::Full,
            };
            records.create_digest_checklist(
                &checklist,
                now,
                opportunity,
                count,
                selection,
                None,
            )?;
            Ok(Some(checklist))
        })
    }

    pub fn settle_digest_checklist(
        &mut self,
        identity: &str,
        id: &str,
        token: &str,
        state: DigestState,
    ) -> Result<bool, RequestError<R::Error>> {
        self.settle_digest_handoff(
            identity,
            id,
            token,
            state,
            digest::DigestCarry::Text {
                message_started: false,
            },
        )
    }

    /// Exact provider message-start evidence confirms the sealed envelope in
    /// the same transaction as handoff. Its members still need their own replies.
    pub fn settle_digest_handoff(
        &mut self,
        identity: &str,
        id: &str,
        token: &str,
        state: DigestState,
        carry: digest::DigestCarry,
    ) -> Result<bool, RequestError<R::Error>> {
        if state == DigestState::Claimed
            || (carry.message_started() && state != DigestState::Delivered)
        {
            return Err(digest_error(DigestRejection::Invalid));
        }
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let now = positive(clock())?;
            digest_identity(records, identity)?;
            let batch = records
                .digest_checklist(id)?
                .ok_or_else(|| digest_error(DigestRejection::StateInvalid))?;
            if batch.identity_id != identity || batch.attempt_token != token {
                return Err(digest_error(DigestRejection::AttemptMismatch));
            }
            if batch.state == state {
                return Ok(false);
            }
            if batch.state != DigestState::Claimed {
                return Err(digest_error(DigestRejection::StateInvalid));
            }
            if state == DigestState::Delivered
                && records.digest_counters(identity)?.delivered_digests >= MAX_JS_SAFE_INTEGER
            {
                return Err(RequestError::RevisionExhausted);
            }
            records.settle_digest_checklist(&batch, state, now, carry)?;
            if batch.projection != digest::DigestProjection::Full {
                summary::settled_marker(records, &batch, now)?;
            }
            Ok(true)
        })
    }

    /// Whether this identity is a person (the reserved `user` metadata entry).
    pub fn identity_is_user(&mut self, id: &str) -> Result<bool, RequestError<R::Error>> {
        self.repository
            .with_request_observation(|records| records.identity_is_user(id).map_err(Into::into))
    }

    pub fn request_delivery_policy(
        &mut self,
        id: &str,
    ) -> Result<digest::DeliveryPolicy, RequestError<R::Error>> {
        self.repository
            .with_request_observation(|records| records.delivery_policy(id).map_err(Into::into))
    }
}

fn receiving_selection<E>(
    records: &dyn RequestRecords<Error = E>,
    identity: &str,
    now: u64,
) -> Result<digest::DigestSelection, RequestError<E>> {
    if records.digest_pending_wake(identity)?.is_some() {
        return Ok(
            if records
                .orchestration_receiving_policy(identity, now)?
                .is_some_and(|p| {
                    matches!(
                        p.receiving.value,
                        crate::orchestration::OrchReceiving::Hold
                            | crate::orchestration::OrchReceiving::Urgent
                    )
                })
            {
                digest::DigestSelection::None
            } else {
                digest::DigestSelection::Notices
            },
        );
    }
    Ok(
        if records
            .orchestration_receiving_policy(identity, now)?
            .is_some_and(|p| p.receiving.value == crate::orchestration::OrchReceiving::Urgent)
        {
            digest::DigestSelection::UrgentIncoming
        } else {
            digest::DigestSelection::All
        },
    )
}

/// The highest sequence a claim may seal. While Digest is active an idle
/// opportunity reaches only the range previously marked due; a turn boundary
/// keeps the broader eligibility.
fn claim_bound<E>(
    records: &dyn RequestRecords<Error = E>,
    identity: &str,
    opportunity: DigestOpportunity,
    now: u64,
) -> Result<u64, RequestError<E>> {
    if records.identity_is_user(identity)? {
        return Ok(0);
    }
    if let Some(policy) = records.orchestration_receiving_policy(identity, now)? {
        match policy.receiving.value {
            crate::orchestration::OrchReceiving::Hold => return Ok(0),
            crate::orchestration::OrchReceiving::Direct => return Ok(MAX_JS_SAFE_INTEGER),
            _ => {}
        }
    }
    if opportunity == DigestOpportunity::Idle
        && records
            .digest_policy(identity)?
            .is_some_and(|p| p.active(now))
    {
        Ok(records.digest_counters(identity)?.due_through_sequence)
    } else {
        Ok(MAX_JS_SAFE_INTEGER)
    }
}

pub(super) fn held_until<E>(
    records: &dyn RequestRecords<Error = E>,
    identity: Option<&str>,
    sender: Option<&str>,
    urgent: bool,
    now: u64,
) -> Result<Option<u64>, RequestError<E>> {
    let Some(id) = identity else {
        return Ok(None);
    };
    if !records.identity_is_active(id)? {
        return Ok(None);
    }
    // Neither side of a person's request is delayed by an agent Digest policy.
    if records.identity_is_user(id)? {
        return Ok(None);
    }
    if let Some(sender) = sender
        && records.identity_is_user(sender)?
    {
        return Ok(None);
    }
    // A driver and bound pane that can never report Idle (no hooks, or no startup_ready)
    // is never held by Digest: its talks take the ordinary non-Digest delivery path.
    if !records.digest_recipient_can_report_idle(id)? {
        return Ok(None);
    }
    if let Some(policy) = records.orchestration_receiving_policy(id, now)? {
        return policy.held_until(sender, urgent, now).map_err(|_| {
            RequestError::Invalid("Orchestration receiving deadline cannot be represented.")
        });
    }
    Ok(records
        .digest_policy(id)?
        .filter(|p| p.holds(sender, urgent, now))
        .map(|p| p.until_ms))
}

pub(super) fn hold_incoming<E>(
    records: &mut dyn RequestRecords<Error = E>,
    attempt: &RequestAttempt,
    now: u64,
) -> Result<Option<u64>, RequestError<E>> {
    let policy = records.delivery_policy(&attempt.request_id)?;
    if !policy.automatic || !matches!(attempt.route, RequestRoute::Inbox { .. }) {
        return Ok(None);
    }
    let until = held_until(
        records,
        attempt.recipient_identity_id.as_deref(),
        attempt.originator.identity_id(),
        policy.urgent,
        now,
    )?;
    if until.is_some()
        && let Some(identity) = &attempt.recipient_identity_id
    {
        let new_hold = !records.has_digest_item(
            identity,
            &attempt.request_id,
            digest::DigestSource::Incoming,
        )?;
        records.hold_digest_item(
            identity,
            &attempt.request_id,
            policy.kind,
            digest::DigestSource::Incoming,
            now,
        )?;
        if new_hold {
            summary::restricted_hold(records, identity, policy.urgent, now)?;
        }
    }
    Ok(until)
}

fn policy_view<E>(
    records: &dyn RequestRecords<Error = E>,
    identity: &str,
    policy: Option<DigestPolicy>,
    now: u64,
) -> Result<DigestPolicyView, RequestError<E>> {
    let (mut held_count, _) = records.digest_inventory(identity, None, 0, now)?;
    let active_checklist = records.active_digest_checklist(identity)?;
    if let Some(batch) = &active_checklist {
        held_count += records
            .digest_inventory(identity, Some(&batch.id), 0, now)?
            .0;
    }
    Ok(DigestPolicyView {
        policy,
        active_checklist,
        held_count,
        observed_at_ms: now,
    })
}
