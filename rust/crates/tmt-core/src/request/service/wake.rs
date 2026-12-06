use super::*;

impl<R: RequestRepository, C: Fn() -> u64> RequestService<'_, R, C> {
    /// Claim exactly one advisory wake while leaving the inbox request queued.
    /// A retained claim is an unknown outcome after process loss, never a retry lease.
    pub fn claim_wake(&mut self, request_id: &str) -> Result<WakeClaim, RequestError<R::Error>> {
        self.claim_wake_until(request_id, None)
    }

    pub fn claim_wake_until(
        &mut self,
        request_id: &str,
        receipt_deadline_ms: Option<u64>,
    ) -> Result<WakeClaim, RequestError<R::Error>> {
        nonempty(request_id)?;
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let attempt = records
                .find_request(request_id)?
                .ok_or(RequestError::NotFound)?;
            let state = records
                .wake_state(request_id, positive(clock())?)?
                .ok_or(RequestError::NotFound)?;
            if state != WakeState::NotAttempted {
                return Ok(WakeClaim {
                    state,
                    claimed: false,
                    digest_until_ms: None,
                });
            }
            let RequestRoute::Inbox {
                recipient_identity_id,
            } = &attempt.route
            else {
                return Ok(WakeClaim {
                    state,
                    claimed: false,
                    digest_until_ms: None,
                });
            };
            if !records.delivery_policy(request_id)?.automatic
                || attempt.kind != RequestKind::Request
                || attempt.status != AttemptStatus::Queued
            {
                return Ok(WakeClaim {
                    state,
                    claimed: false,
                    digest_until_ms: None,
                });
            }
            let now = positive(clock())?;
            let digest_until_ms = if records.has_digest_item(
                recipient_identity_id,
                request_id,
                super::super::digest::DigestSource::Incoming,
            )? {
                Some(
                    records
                        .digest_policy(recipient_identity_id)?
                        .map_or(0, |p| p.until_ms),
                )
            } else {
                super::digest::hold_incoming(records, &attempt, now)?
            };
            if digest_until_ms.is_some() {
                refund_unsent_preamble(records, &attempt, now)?;
                return Ok(WakeClaim {
                    state,
                    claimed: false,
                    digest_until_ms,
                });
            }
            if !records.claim_wake(request_id, receipt_deadline_ms)? {
                return Err(RequestError::StateInvalid);
            }
            let eligible = attempt.response_submitted_at_ms.is_none()
                && records.identity_is_active(recipient_identity_id)?
                && match attempt.room_id.as_deref() {
                    Some(room) => records.room_has_recipient(room, recipient_identity_id)?,
                    None => true,
                };
            if !eligible {
                if !records.settle_wake(request_id, WakeState::Unavailable, now)? {
                    return Err(RequestError::StateInvalid);
                }
                refund_unsent_preamble(records, &attempt, positive(clock())?)?;
                return Ok(WakeClaim {
                    state: WakeState::Unavailable,
                    claimed: false,
                    digest_until_ms: None,
                });
            }
            if records.delivery_policy(request_id)?.mode
                == super::super::digest::DeliveryMode::Passthrough
            {
                // The capture exists before the paste: the provider may report the prompt the
                // text starts before this delivery's settlement commits (#6921).
                records.start_passthrough_capture(request_id, now)?;
            }
            Ok(WakeClaim {
                state: WakeState::Claimed,
                claimed: true,
                digest_until_ms: None,
            })
        })
    }

    /// A claimed wake to a driver that captures replies (#7126): starts the request's reply
    /// capture before `prompt`, the exact text, is typed. `false` when the request is no longer
    /// a claimed, unanswered ordinary request; nothing is typed then.
    pub fn start_reply_capture(
        &mut self,
        request_id: &str,
        prompt: &str,
    ) -> Result<bool, RequestError<R::Error>> {
        self.start_capture_for(request_id, prompt, true)
    }

    /// [`Self::start_reply_capture`] for the one replyable item of a Digest checklist typed to
    /// a driver that captures replies: the checklist, not the item's wake, was claimed.
    pub fn start_checklist_reply_capture(
        &mut self,
        request_id: &str,
        prompt: &str,
    ) -> Result<bool, RequestError<R::Error>> {
        self.start_capture_for(request_id, prompt, false)
    }

    fn start_capture_for(
        &mut self,
        request_id: &str,
        prompt: &str,
        wake_claimed: bool,
    ) -> Result<bool, RequestError<R::Error>> {
        nonempty(request_id)?;
        nonempty(prompt)?;
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let now = positive(clock())?;
            let Some(attempt) = records.find_request(request_id)? else {
                return Ok(false);
            };
            if attempt.kind != RequestKind::Request
                || attempt.response_submitted_at_ms.is_some()
                || (wake_claimed
                    && records.wake_state(request_id, now)? != Some(WakeState::Claimed))
                || records.delivery_policy(request_id)?.mode
                    != super::super::digest::DeliveryMode::Request
            {
                return Ok(false);
            }
            records.start_reply_capture(request_id, prompt, now)?;
            Ok(true)
        })
    }

    /// Recheck the accepted UUID and room after endpoint work, before pane input.
    pub fn wake_recipient_is_eligible(
        &mut self,
        request_id: &str,
        recipient_id: &str,
    ) -> Result<bool, RequestError<R::Error>> {
        nonempty(request_id)?;
        nonempty(recipient_id)?;
        let clock = &self.clock;
        self.repository.with_request_observation(|records| {
            let Some(attempt) = records.find_request(request_id)? else {
                return Ok(false);
            };
            if attempt.kind != RequestKind::Request
                || attempt.status != AttemptStatus::Queued
                || attempt.response_submitted_at_ms.is_some()
                || records.wake_state(request_id, positive(clock())?)? != Some(WakeState::Claimed)
                || !matches!(&attempt.route, RequestRoute::Inbox { recipient_identity_id } if recipient_identity_id == recipient_id)
                || !records.identity_is_active(recipient_id)?
            {
                return Ok(false);
            }
            match attempt.room_id.as_deref() {
                Some(room) => records.room_has_recipient(room, recipient_id).map_err(Into::into),
                None => Ok(true),
            }
        })
    }

    pub fn settle_wake(
        &mut self,
        request_id: &str,
        state: WakeState,
    ) -> Result<(), RequestError<R::Error>> {
        nonempty(request_id)?;
        if !matches!(
            state,
            WakeState::Sent | WakeState::Unavailable | WakeState::Uncertain
        ) {
            return Err(RequestError::StateInvalid);
        }
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            if records.settle_wake(request_id, state, positive(clock())?)? {
                Ok(())
            } else {
                Err(RequestError::StateInvalid)
            }
        })
    }

    /// A full request paste, unlike an advisory consumer wake, satisfies recipient
    /// attention. It does not acknowledge the originator's eventual response.
    pub fn settle_request_delivery(
        &mut self,
        request_id: &str,
        state: WakeState,
    ) -> Result<(), RequestError<R::Error>> {
        nonempty(request_id)?;
        if !matches!(
            state,
            WakeState::Sent | WakeState::Unavailable | WakeState::Uncertain
        ) {
            return Err(RequestError::StateInvalid);
        }
        let clock = &self.clock;
        self.repository.with_request_transaction(|records| {
            let attempt = records
                .find_request(request_id)?
                .ok_or(RequestError::NotFound)?;
            let RequestRoute::Inbox {
                recipient_identity_id,
            } = &attempt.route
            else {
                return Err(RequestError::StateInvalid);
            };
            if !records.settle_wake(request_id, state, positive(clock())?)? {
                return Err(RequestError::StateInvalid);
            }
            if state == WakeState::Sent {
                if records.delivery_policy(request_id)?.mode
                    == super::super::digest::DeliveryMode::Passthrough
                {
                    // It published no attention, so there is none to acknowledge; the
                    // typed text now in the pane answers the agent's oldest open request.
                    let now = positive(clock())?;
                    // A turn already running when the send began swallows the text: no prompt
                    // announces it, so it binds to that turn now (#4912).
                    let running = records.running_turn(recipient_identity_id)?.filter(|turn| {
                        turn.holds_text_typed_at(
                            attempt.sending_at_ms.unwrap_or(attempt.prepared_at_ms),
                        )
                    });
                    if let Some(turn) = running {
                        records.fold_passthrough_capture(request_id, &turn, now)?;
                    }
                    super::answers::answer_oldest_open(records, &attempt, now)?;
                } else {
                    let attention = records
                        .find_recipient_attention(recipient_identity_id, request_id)?
                        .ok_or(RequestError::StateInvalid)?;
                    records.acknowledge_recipient_revision(
                        recipient_identity_id,
                        request_id,
                        attention.revision,
                    )?;
                }
            } else if state == WakeState::Unavailable {
                records.withdraw_passthrough_capture(request_id)?;
                refund_unsent_preamble(records, &attempt, positive(clock())?)?;
            }
            Ok(())
        })
    }
}

fn refund_unsent_preamble<E>(
    records: &mut dyn RequestRecords<Error = E>,
    attempt: &RequestAttempt,
    now: u64,
) -> Result<(), RequestError<E>> {
    if attempt.cadence_reserved {
        if !records.update_state(attempt, AttemptStatus::Queued, false, now, None)? {
            return Err(RequestError::StateInvalid);
        }
        if let Some(id) = &attempt.identity_id {
            let count = records.preamble_count(id)?;
            records.set_preamble_count(id, count.saturating_sub(1), now)?;
        }
    }
    Ok(())
}
