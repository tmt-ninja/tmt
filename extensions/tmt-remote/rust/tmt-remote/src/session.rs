//! Door sessions (`session.open`). A paired device opens independent sessions per run
//! with a signed control envelope; a `browser` device on this door's origin
//! also receives the door cookie, of which serve keeps only the SHA-256.
//! Sessions live in serve's memory: they end on stop, authority loss,
//! optional-limit eviction or idle expiry. Transport close starts a reattach grace;
//! reopening an expired session is a silent
//! signed `session.open` from the device key.
use crate::{
    admission::{self, BindingAction, MessagePermit, MessageRefusal},
    canonical::{self, Envelope},
    crypto,
    error::RemoteError,
    mount::{Admitted, DeviceContext, IdleClock, OwnerBinding, SessionState, Sessions},
    pairing::now_ms,
    state::MachineKey,
    store::{Grant, Store, uuid_v4},
    wire::SignedMessage,
};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    sync::{
        Arc, Condvar, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    time::{Duration, Instant},
};

/// Cookie name; the value is the base64url of a 256-bit random token.
pub const COOKIE: &str = "tmt_door";
/// Accepted distance between a control's timestamp and machine time.
pub const CLOCK_SKEW: Duration = Duration::from_secs(60);
/// A session unused for this long ends; the page reopens it silently.
pub const IDLE: Duration = crate::limits::SESSION_IDLE;
/// How long a currentness check waits for the live-session fence before it fails closed.
const CURRENT_WAIT: Duration = Duration::from_millis(250);
/// Bound on remembered `session.open` nonces; beyond it opens refuse.
const NONCES: usize = 4096;

/// Private end policy: wire codes have one owner, including legacy ambiguous notices.
#[derive(Clone, Copy, PartialEq, Eq)]
enum EndReason {
    Idle,
    Evicted,
    GrantChanged,
    ServeStopped,
    Closed,
}
impl EndReason {
    const ALL: [Self; 5] = [
        Self::Idle,
        Self::Evicted,
        Self::GrantChanged,
        Self::ServeStopped,
        Self::Closed,
    ];
    fn code(self) -> &'static str {
        match self {
            Self::Idle => "REMOTE_SESSION_ENDED",
            Self::Evicted => "REMOTE_SESSION_EVICTED",
            Self::GrantChanged => "REMOTE_GRANT_CHANGED",
            Self::ServeStopped => "REMOTE_SERVE_STOPPED",
            Self::Closed => "REMOTE_CLOSED",
        }
    }
    fn stored(code: &str) -> Self {
        Self::ALL
            .into_iter()
            .find(|reason| reason.code() == code)
            .unwrap_or(Self::Closed)
    }
    fn authority(grant: Option<&Grant>, revision: u64, now: u64) -> Option<Self> {
        match grant {
            Some(grant) if grant.live_at(now) && grant.revision == revision => None,
            Some(grant) if grant.live_at(now) => Some(Self::GrantChanged),
            _ => Some(Self::Closed),
        }
    }
}

pub struct DoorSessions {
    machine_id: String,
    window_id: String,
    door_origin: String,
    /// `<prefix>/x/`: the cookie reaches mounted pages only.
    cookie_path: String,
    machine_key: MachineKey,
    store: Arc<Mutex<Store>>,
    idle: Duration,
    clock: IdleClock,
    live: Mutex<Live>,
    ready: Condvar,
}
#[derive(Default)]
struct Live {
    generation: u64,
    stopped: bool,
    last_maintenance: Option<Instant>,
    by_session: HashMap<String, Session>,
    /// Cookie token SHA-256 to session ID; cookies authenticate device context.
    by_token: HashMap<[u8; 32], String>,
    /// One latest-issued browser cookie per device; it can outlive its issuer Session.
    latest_token: HashMap<String, [u8; 32]>,
    /// `(clientId, clientNonce)` to the time it may be forgotten.
    nonces: HashMap<(String, String), u64>,
}
struct Session {
    id: String,
    client_id: String,
    busy: Arc<AtomicBool>,
    token: Option<[u8; 32]>,
    grant_revision: u64,
    state: Arc<SessionState>,
}
impl Live {
    fn issue_cookie(&mut self, client: &str, id: &str, hash: [u8; 32]) {
        if let Some(previous) = self.latest_token.insert(client.to_owned(), hash) {
            // Retain live Sessions' own tokens, but a superseded alias is dead weight.
            let own = self
                .by_token
                .get(&previous)
                .and_then(|id| self.by_session.get(id))
                .is_some_and(|session| session.token == Some(previous));
            if !own {
                self.by_token.remove(&previous);
            }
        }
        self.by_token.insert(hash, id.to_owned());
    }
    fn remove_cookie(&mut self, removed: &Session, survivor: Option<&str>) {
        let latest = self.latest_token.get(&removed.client_id).copied();
        let carried_latest =
            latest.is_some_and(|hash| self.by_token.get(&hash).is_some_and(|id| id == &removed.id));
        // Include aliases: Session.token alone does not own all mappings to this carrier.
        self.by_token.retain(|_, id| id != &removed.id);
        if let Some(id) = survivor {
            if carried_latest {
                self.by_token.insert(latest.unwrap(), id.to_owned());
            }
        } else {
            self.by_token.retain(|_, id| {
                self.by_session
                    .get(id)
                    .is_some_and(|session| session.client_id != removed.client_id)
            });
            self.latest_token.remove(&removed.client_id);
        }
    }
}
/// A machine-signed `session.open` response, and the `Set-Cookie` value for a
/// browser device on this door.
pub struct Opened {
    pub response: Vec<u8>,
    pub cookie: Option<String>,
}
/// The admitted parts of a `session.open` control.
struct Control {
    message: SignedMessage,
    grant: Grant,
    nonce: String,
}
pub(crate) type DeviceActivities = Vec<(usize, Option<u64>)>;

impl DoorSessions {
    pub fn new(
        machine_id: String,
        window_id: String,
        door_origin: String,
        cookie_path: String,
        machine_key: MachineKey,
        store: Arc<Mutex<Store>>,
        idle: Duration,
    ) -> Self {
        Self {
            machine_id,
            window_id,
            door_origin,
            cookie_path,
            machine_key,
            store,
            idle,
            clock: Arc::new(Instant::now),
            live: Mutex::default(),
            ready: Condvar::new(),
        }
    }
    /// Integration-test seam for advancing session idle time deterministically.
    /// Set before opening sessions. The clock must be monotonic; wall-clock
    /// admission checks are unchanged.
    pub fn with_clock(mut self, clock: IdleClock) -> Self {
        self.clock = clock;
        self
    }
    /// Admit one `session.open` control from `/append`. Unauthenticated failures
    /// are opaque; a verified fresh control can receive a signed rejected-open reply.
    pub fn open(&self, request_origin: Option<&str>, body: &[u8]) -> Option<Opened> {
        let message = SignedMessage::decode(body, crate::limits::PAIR_BODY_BYTES)?;
        self.open_message(request_origin, &message)
    }
    /// [`Self::open`] for a message the caller already decoded within `PAIR_BODY_BYTES`.
    pub fn open_message(
        &self,
        request_origin: Option<&str>,
        message: &SignedMessage,
    ) -> Option<Opened> {
        let now = now_ms().ok()?;
        let mut control = self.control(request_origin, message, now)?;
        let root = self.store.lock().ok()?.data_root.clone();
        let limit = crate::settings::read_or_default(&root).sessions_per_device();
        let (token, response) = {
            self.maintain().ok()?;
            let mut live = self.live.lock().ok()?;
            if live.stopped {
                return None;
            }
            let validity = 2 * CLOCK_SKEW.as_millis() as u64;
            live.nonces.retain(|_, forget| *forget > now);
            let key = (control.grant.client_id.clone(), control.nonce.clone());
            if live.nonces.contains_key(&key) || live.nonces.len() >= NONCES {
                return None;
            }
            {
                // Recheck under the existing live -> Store lock order before disclosure.
                // A key/identity replacement cannot inherit the verified signature.
                let mut store = self.store.lock().ok()?;
                let current = store.grant(&control.grant.client_id).ok()??;
                if current.public_key != control.grant.public_key
                    || current.kind != control.grant.kind
                    || current.origin != control.grant.origin
                    || current.authority().is_err()
                {
                    return None;
                }
                store.charge_call(&current.client_id, now).ok()?;
                live.nonces.insert(key, now + validity);
                let code = if current.disabled {
                    Some("REMOTE_DEVICE_REVOKED")
                } else if current.expires_at_ms.is_some_and(|expiry| now >= expiry) {
                    Some("REMOTE_GRANT_EXPIRED")
                } else {
                    None
                };
                if let Some(code) = code {
                    return self.rejected_open(
                        &control.message,
                        &json!({"error":{"code":code,"message":"Device authority ended; pair again."}}),
                        now,
                    ).ok();
                }
                control.grant = current;
            }
            // A configured limit is enforced at open, including a lowered limit.
            while limit.is_some_and(|limit| {
                live.by_session
                    .values()
                    .filter(|s| s.client_id == control.grant.client_id)
                    .count()
                    >= limit
            }) {
                let oldest = live
                    .by_session
                    .values()
                    .filter(|s| s.client_id == control.grant.client_id && !s.state.has_transport())
                    .max_by_key(|s| s.state.idle());
                let Some(oldest) = oldest else {
                    return self.rejected_open(
                        &control.message,
                        &json!({"error":{"code":"REMOTE_SESSION_LIMIT",
                            "message":"Device session limit reached; close another page or change the session limit.",
                            "limit":limit,"settingsUrl":format!("{}/remote/settings", self.door_origin)}}),
                        now,
                    ).ok();
                };
                // Attach uses this same transport lock. Either it wins and survives,
                // or the detached end wins and that late attach is refused.
                if !oldest.state.end_if_detached() {
                    continue;
                }
                let oldest = oldest.id.clone();
                self.remove(&mut live, &oldest, EndReason::Evicted, limit)
                    .ok()?;
            }
            let token = (control.grant.kind == "browser")
                .then(random::<32>)
                .transpose()
                .ok()?;
            let session_id = uuid_v4().ok()?;
            let payload = json!({"sessionId":session_id,"serverTimeMs":now,"grantRevision":control.grant.revision,"expiresAtMs":control.grant.expires_at_ms});
            let response = self
                .signed_response(control.message.envelope(), &session_id, 1, &payload, now)
                .ok()?;
            self.store
                .lock()
                .ok()?
                .start_session(&control.grant, &session_id, &self.window_id, now)
                .ok()?;
            let hash = token.map(|t| <[u8; 32]>::from(Sha256::digest(t)));
            if let Some(hash) = hash {
                live.issue_cookie(&control.grant.client_id, &session_id, hash);
            }
            live.by_session.insert(
                session_id.clone(),
                Session {
                    id: session_id.clone(),
                    client_id: control.grant.client_id.clone(),
                    busy: Arc::new(AtomicBool::new(false)),
                    token: hash,
                    grant_revision: control.grant.revision,
                    state: Arc::new(SessionState::with_clock(Arc::clone(&self.clock))),
                },
            );
            (token, response)
        };
        self.changed();
        Some(Opened {
            response,
            cookie: token.map(|token| {
                format!(
                    "{COOKIE}={}; Path={}; HttpOnly; SameSite=Strict",
                    canonical::base64url(&token),
                    self.cookie_path
                )
            }),
        })
    }

    /// Rejected fresh opens use no durable Session or response-sequence counter.
    /// Call only after verifying the nonce-bearing control under its stored device key.
    pub(crate) fn rejected_open(
        &self,
        request: &SignedMessage,
        payload: &Value,
        now: u64,
    ) -> Result<Opened, RemoteError> {
        Ok(Opened {
            response: self.signed_response(request.envelope(), "new", 1, payload, now)?,
            cookie: None,
        })
    }

    pub(crate) fn door_origin(&self) -> &str {
        &self.door_origin
    }
    /// Disposable per-page snapshot. Latest activity is machine wall time minus
    /// monotonic idle duration, or null when no live current-revision Session exists.
    pub(crate) fn management_activity(
        &self,
        grants: &[Grant],
        now: u64,
    ) -> Result<DeviceActivities, RemoteError> {
        let live = self.live.lock().map_err(crate::store::database)?;
        Ok(grants
            .iter()
            .map(|grant| {
                let mut count = 0usize;
                let mut latest = None;
                if grant.live_at(now) && !live.stopped {
                    for session in live.by_session.values().filter(|session| {
                        session.client_id == grant.client_id
                            && session.grant_revision == grant.revision
                            && !self.expired(session)
                    }) {
                        count += 1;
                        let time = now.saturating_sub(
                            u64::try_from(session.state.idle().as_millis()).unwrap_or(u64::MAX),
                        );
                        latest = Some(latest.map_or(time, |old: u64| old.max(time)));
                    }
                }
                (count, latest)
            })
            .collect())
    }
    /// End every device session and close its tunnels.
    pub fn end_device(&self, client_id: &str) {
        if let Ok(mut live) = self.live.lock() {
            if let Ok(mut store) = self.store.lock() {
                let _ = now_ms().and_then(|now| store.cancel_pending_holds(Some(client_id), now));
            }
            let ids = live
                .by_session
                .values()
                .filter(|s| s.client_id == client_id)
                .map(|s| s.id.clone())
                .collect::<Vec<_>>();
            for id in ids {
                let reason = live
                    .by_session
                    .get(&id)
                    .and_then(|session| {
                        self.store.lock().ok().and_then(|store| {
                            let grant = store.grant(client_id).ok().flatten();
                            EndReason::authority(
                                grant.as_ref(),
                                session.grant_revision,
                                now_ms().ok()?,
                            )
                        })
                    })
                    .unwrap_or(EndReason::Closed);
                let _ = self.remove(&mut live, &id, reason, None);
            }
            live.generation = live.generation.wrapping_add(1);
            self.ready.notify_all();
        }
    }
    /// Strict fresh-open admission under a retained valid grant's key, even after
    /// revocation/expiry. Nothing is recorded or disclosed before its signature verifies.
    fn control(
        &self,
        request_origin: Option<&str>,
        message: &SignedMessage,
        now: u64,
    ) -> Option<Control> {
        let envelope = message.envelope();
        if envelope.kind != "control" || envelope.operation != "session.open" {
            return None;
        }
        let grant = self.authenticate_key(request_origin, message, now)?;
        let nonce = client_nonce(&message.input)?;
        Some(Control {
            message: message.clone(),
            grant,
            nonce,
        })
    }
}
impl DoorSessions {
    fn authenticate(
        &self,
        request_origin: Option<&str>,
        message: &SignedMessage,
        now: u64,
    ) -> Option<Grant> {
        self.authenticate_key(request_origin, message, now)
            .filter(|grant| grant.live_at(now))
    }
    /// Stored-key proof alone grants no operation authority. Only fresh opens may
    /// classify retained revoked/expired authority after nonce and budget admission.
    fn authenticate_key(
        &self,
        request_origin: Option<&str>,
        message: &SignedMessage,
        now: u64,
    ) -> Option<Grant> {
        let envelope = message.envelope();
        if envelope.machine_id != self.machine_id
            || envelope.window_id != self.window_id
            || now.abs_diff(envelope.timestamp_ms) > CLOCK_SKEW.as_millis() as u64
        {
            return None;
        }
        let grant = self.store.lock().ok()?.grant(envelope.client_id).ok()??;
        if grant.authority().is_err() || envelope.origin != grant.origin {
            return None;
        }
        let origin_matches = match grant.kind.as_str() {
            "cli" => request_origin.is_none() && envelope.origin == "cli",
            "browser" => {
                envelope.origin == self.door_origin && request_origin == Some(envelope.origin)
            }
            "addon" => request_origin == Some(envelope.origin),
            _ => false,
        };
        if !origin_matches {
            return None;
        }
        crypto::verify_signature(
            &grant.public_key,
            message.signing_bytes(),
            &message.signature,
        )
        .ok()?;
        Some(grant)
    }
    /// Admit one signed message for the journal/application owner; bindings
    /// never obtain authority to invoke core themselves.
    pub fn admit(
        self: &Arc<Self>,
        action: BindingAction,
        request_origin: Option<&str>,
        bytes: &[u8],
        payload_limit: usize,
    ) -> Result<MessagePermit, MessageRefusal> {
        let message =
            SignedMessage::decode(bytes, payload_limit).ok_or(MessageRefusal::Unauthenticated)?;
        self.admit_message(action, request_origin, message)
    }
    fn message_policy(
        &self,
        action: BindingAction,
        grant: &Grant,
        message: &SignedMessage,
    ) -> Result<(), (&'static str, &'static str)> {
        if !action.matches(message) {
            return Err((
                "REMOTE_INPUT_INVALID",
                "Route and signed operation disagree.",
            ));
        }
        let Some(scope) = admission::scope(message.envelope().operation) else {
            return Err((
                "REMOTE_INPUT_INVALID",
                "Operation is not remotely callable.",
            ));
        };
        if scope.is_some_and(|scope| !grant.permits_scope(scope)) {
            return Err((
                "REMOTE_SCOPE_DENIED",
                if scope == Some("talk") {
                    "talk"
                } else {
                    "Device scope does not admit this operation."
                },
            ));
        }
        Ok(())
    }
    /// [`Self::admit`] for a message the caller already decoded within its payload limit.
    pub fn admit_message(
        self: &Arc<Self>,
        action: BindingAction,
        request_origin: Option<&str>,
        message: SignedMessage,
    ) -> Result<MessagePermit, MessageRefusal> {
        let now = now_ms().map_err(|_| MessageRefusal::Unauthenticated)?;
        let grant = self
            .authenticate(request_origin, &message, now)
            .ok_or(MessageRefusal::Unauthenticated)?;
        let (busy, state) = {
            let mut live = self
                .live
                .lock()
                .map_err(|_| MessageRefusal::Unauthenticated)?;
            let session = live.by_session.get(message.envelope().session_id);
            let Some(session) = session else {
                let reason = self.store.lock().ok().and_then(|store| {
                    store
                        .ended_reason(
                            &grant.client_id,
                            message.envelope().session_id,
                            &self.window_id,
                        )
                        .ok()
                        .flatten()
                });
                drop(live);
                return Err(
                    reason.map_or(MessageRefusal::Unauthenticated, |(code, limit)| {
                        admission::refusal_with_limit(
                            self,
                            &message,
                            EndReason::stored(&code).code(),
                            "Session ended; reopen to continue.",
                            limit,
                        )
                    }),
                );
            };
            if session.client_id != grant.client_id {
                return Err(MessageRefusal::Unauthenticated);
            }
            if live.stopped || session.grant_revision != grant.revision {
                let reason = if live.stopped {
                    EndReason::ServeStopped
                } else {
                    EndReason::GrantChanged
                };
                let id = session.id.clone();
                self.remove(&mut live, &id, reason, None)
                    .map_err(|_| MessageRefusal::Unauthenticated)?;
                drop(live);
                return Err(admission::refusal(
                    self,
                    &message,
                    reason.code(),
                    "Session ended; reopen to continue.",
                ));
            }
            if self.expired(session) {
                let id = session.id.clone();
                self.remove(&mut live, &id, EndReason::Idle, None)
                    .map_err(|_| MessageRefusal::Unauthenticated)?;
                drop(live);
                return Err(admission::refusal(
                    self,
                    &message,
                    EndReason::Idle.code(),
                    "Session ended; reopen to continue.",
                ));
            }
            (Arc::clone(&session.busy), Arc::clone(&session.state))
        };
        let charge = {
            self.store
                .lock()
                .map_err(|_| MessageRefusal::Unauthenticated)?
                .charge_call(&grant.client_id, now)
        };
        charge.map_err(|error| {
            admission::refusal(
                self,
                &message,
                &error.code,
                "Authenticated call budget exhausted.",
            )
        })?;
        let deny = |code, text| admission::refusal(self, &message, code, text);
        self.message_policy(action, &grant, &message)
            .map_err(|(code, text)| {
                if code == "REMOTE_SCOPE_DENIED" && text == "talk" {
                    admission::missing_talk(self, &message)
                } else {
                    deny(code, text)
                }
            })?;
        if busy
            .compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire)
            .is_err()
        {
            return Err(deny("REMOTE_REPLAY", "A message is already in flight."));
        }
        let consume = self
            .store
            .lock()
            .map_err(|_| {
                RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote state is unavailable.")
            })
            .and_then(|mut store| {
                let envelope = message.envelope();
                store.consume_sequence(
                    envelope.client_id,
                    envelope.session_id,
                    envelope.window_id,
                    envelope.sequence.parse().expect("canonical sequence"),
                    now,
                )
            });
        if let Err(error) = consume {
            busy.store(false, Ordering::Release);
            return Err(deny(&error.code, "Message sequence could not be admitted."));
        }
        let authority = grant.authority().map_err(|_| {
            busy.store(false, Ordering::Release);
            MessageRefusal::Unauthenticated
        })?;
        state.touch();
        Ok(MessagePermit {
            message,
            grant,
            authority,
            sessions: Arc::clone(self),
            busy,
        })
    }
    /// Hold the live-session and Store owners through the bounded durable fence.
    pub(crate) fn with_store<T>(
        &self,
        expected: &Grant,
        message: &SignedMessage,
        now: u64,
        action: impl FnOnce(&mut Store) -> Result<T, RemoteError>,
    ) -> Result<(T, u64), RemoteError> {
        self.with_live_store(expected, message, now, |store, _| action(store))
    }

    pub(crate) fn with_live_store<T>(
        &self,
        expected: &Grant,
        message: &SignedMessage,
        now: u64,
        action: impl FnOnce(&mut Store, &dyn Fn() -> bool) -> Result<T, RemoteError>,
    ) -> Result<(T, u64), RemoteError> {
        let live = self.live.lock().map_err(|_| {
            RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote session unavailable.")
        })?;
        if live.stopped
            || !live
                .by_session
                .get(message.envelope().session_id)
                .is_some_and(|session| {
                    session.client_id == expected.client_id && !self.expired(session)
                })
        {
            let code = self
                .store
                .lock()
                .ok()
                .and_then(|store| {
                    store
                        .ended_reason(
                            &expected.client_id,
                            message.envelope().session_id,
                            &self.window_id,
                        )
                        .ok()
                        .flatten()
                })
                .unwrap_or_else(|| {
                    (
                        if live.stopped {
                            EndReason::ServeStopped
                        } else {
                            EndReason::Idle
                        }
                        .code()
                        .into(),
                        None,
                    )
                });
            let mut error = RemoteError::new(
                EndReason::stored(&code.0).code(),
                "Device session ended; reopen to continue.",
            );
            error.limit = code.1;
            return Err(error);
        }
        let mut store = self.store.lock().map_err(|_| {
            RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote state unavailable.")
        })?;
        let grant = store.grant(&expected.client_id)?;
        if let Some(reason) = EndReason::authority(grant.as_ref(), expected.revision, now) {
            return Err(RemoteError::new(
                reason.code(),
                "Device authority changed or ended.",
            ));
        }
        let session = &live.by_session[message.envelope().session_id];
        Ok((
            action(&mut store, &|| !self.expired(session))?,
            live.generation,
        ))
    }
    pub(crate) fn with_operation_store<T>(
        &self,
        action: impl FnOnce(&mut Store) -> Result<T, RemoteError>,
    ) -> Result<T, RemoteError> {
        let live = self.live.lock().map_err(crate::store::database)?;
        if live.stopped {
            return Err(RemoteError::new(
                EndReason::ServeStopped.code(),
                "Door stopped.",
            ));
        }
        // claim_held and effect recheck the live grant under the durable authority fence.
        let mut store = self.store.lock().map_err(crate::store::database)?;
        action(&mut store)
    }
    pub(crate) fn changed(&self) {
        if let Ok(mut live) = self.live.lock() {
            live.generation = live.generation.wrapping_add(1);
            self.ready.notify_all();
        }
    }
    pub(crate) fn wait(&self, generation: u64, deadline: Instant) -> Result<(), RemoteError> {
        let live = self.live.lock().map_err(|_| {
            RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote session unavailable.")
        })?;
        let (live, _) = self
            .ready
            .wait_timeout_while(
                live,
                deadline.saturating_duration_since(Instant::now()),
                |live| live.generation == generation && !live.stopped,
            )
            .map_err(|_| {
                RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote session unavailable.")
            })?;
        if live.stopped {
            return Err(RemoteError::new(
                EndReason::ServeStopped.code(),
                "Door stopped.",
            ));
        }
        Ok(())
    }
    pub fn shutdown(&self) {
        if let Ok(mut live) = self.live.lock() {
            live.stopped = true;
            if let Ok(mut store) = self.store.lock() {
                let _ = now_ms().and_then(|now| store.cancel_pending_holds(None, now));
            }
            let ids = live.by_session.keys().cloned().collect::<Vec<_>>();
            for id in ids {
                let _ = self.remove(&mut live, &id, EndReason::ServeStopped, None);
            }
            live.by_token.clear();
            live.latest_token.clear();
            self.ready.notify_all();
        }
    }
    /// Lifecycle observation keeps live -> Store order and waits only until its caller
    /// bound for a brief observation, never for a full effect to finish. The caller sets the ordinary stop flag while held.
    pub(crate) fn while_idle(
        &self,
        deadline: std::time::Instant,
        action: impl FnOnce() -> Result<bool, RemoteError>,
    ) -> Result<bool, RemoteError> {
        let Some(live) = crate::control::idle_lock(&self.live, deadline)? else {
            return Ok(false);
        };
        if live.stopped
            || live
                .by_session
                .values()
                .any(|session| session.busy.load(Ordering::Acquire))
        {
            return Ok(false);
        }
        let Some(store) = crate::control::idle_lock(&self.store, deadline)? else {
            return Ok(false);
        };
        let held: bool = store
            .connection
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM operations WHERE phase='held')",
                [],
                |row| row.get(0),
            )
            .map_err(crate::store::database)?;
        if held {
            return Ok(false);
        }
        action()
    }
    /// Publish operation metadata under its original ID to the currently live session.
    pub(crate) fn operation_response(
        &self,
        grant: &Grant,
        id: &str,
        payload: &Value,
        response_session: Option<&str>,
    ) -> Result<Option<Vec<u8>>, RemoteError> {
        let live = self.live.lock().map_err(|_| {
            RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote session unavailable.")
        })?;
        let origin = self
            .store
            .lock()
            .map_err(crate::store::database)?
            .operation_session(&grant.client_id, id)?;
        if live.stopped {
            return Ok(None);
        }
        let available = |session: &&Session| {
            session.client_id == grant.client_id
                && session.grant_revision == grant.revision
                && !self.expired(session)
        };
        let session = response_session
            .and_then(|id| live.by_session.get(id))
            .filter(available)
            .or_else(|| {
                origin
                    .as_deref()
                    .and_then(|id| live.by_session.get(id))
                    .filter(available)
            })
            .or_else(|| live.by_session.values().find(available));
        let (session_id, sequence) = if let Some(session) = session {
            (
                session.id.clone(),
                self.store
                    .lock()
                    .map_err(crate::store::database)?
                    .response_sequence(&grant.client_id, &session.id, &self.window_id)?,
            )
        } else {
            // Historical metadata is ordered by the journal cursor; it creates no live authority.
            (uuid_v4()?, 1)
        };
        let now = now_ms()?;
        let input = Envelope {
            kind: "request",
            id,
            correlation_id: None,
            machine_id: &self.machine_id,
            window_id: &self.window_id,
            client_id: &grant.client_id,
            session_id: &session_id,
            sequence: "1",
            timestamp_ms: now,
            origin: &grant.origin,
            operation: "dispatch.create",
            payload: b"{}",
        };
        self.signed_response(input, &session_id, sequence, payload, now)
            .map(Some)
    }
    pub(crate) fn response(
        &self,
        request: &SignedMessage,
        payload: &Value,
    ) -> Result<Vec<u8>, RemoteError> {
        let input = request.envelope();
        let now = now_ms()?;
        let sequence = self
            .store
            .lock()
            .map_err(|_| {
                RemoteError::new("REMOTE_STATE_UNAVAILABLE", "Remote state is unavailable.")
            })?
            .response_sequence(input.client_id, input.session_id, &self.window_id)?;
        {
            let session_id = input.session_id;
            self.signed_response(input, session_id, sequence, payload, now)
        }
    }
    fn signed_response(
        &self,
        input: Envelope<'_>,
        session_id: &str,
        sequence: u64,
        payload: &Value,
        now: u64,
    ) -> Result<Vec<u8>, RemoteError> {
        let id = uuid_v4()?;
        let sequence = sequence.to_string();
        let payload = serde_json::to_vec(payload).expect("JSON value");
        let envelope = Envelope {
            kind: "response",
            id: &id,
            correlation_id: Some(input.id),
            machine_id: &self.machine_id,
            window_id: input.window_id,
            client_id: input.client_id,
            session_id,
            sequence: &sequence,
            timestamp_ms: now,
            origin: input.origin,
            operation: input.operation,
            payload: &payload,
        };
        let bytes = canonical::envelope(&envelope)
            .map_err(|_| RemoteError::new("REMOTE_INPUT_INVALID", "Invalid response envelope."))?;
        Ok(json!({"version":1,"profile":"local-v1","kind":"response","id":id,"correlationId":input.id,"machineId":self.machine_id,"windowId":input.window_id,"clientId":input.client_id,"sessionId":session_id,"sequence":sequence,"timestampMs":now,"origin":input.origin,"operation":input.operation,"payload":canonical::base64url(&payload),"signature":canonical::base64url(&self.machine_key.sign(&bytes))}).to_string().into_bytes())
    }
}
impl DoorSessions {
    fn expired(&self, session: &Session) -> bool {
        // Read the transport count before idle: last-close touches while holding
        // that count's lock, so a detached snapshot cannot use pre-close activity.
        let idle_limit = if session.state.has_transport() {
            self.idle
        } else {
            self.idle.min(crate::limits::SESSION_UNATTACHED_IDLE)
        };
        session.state.ended() || session.state.idle() >= idle_limit
    }
    fn remove(
        &self,
        live: &mut Live,
        id: &str,
        reason: EndReason,
        limit: Option<usize>,
    ) -> Result<(), RemoteError> {
        if let Some(session) = live.by_session.get(id) {
            // Close authority/tunnels even if persisting the end notice must be retried.
            session.state.end();
            self.store
                .lock()
                .map_err(crate::store::database)?
                .end_session(&session.client_id, id, reason.code(), limit, now_ms()?)?;
        }
        if let Some(session) = live.by_session.remove(id) {
            session.state.end();
            // A failed authority read deletes the carrier rather than keeping an unchecked alias.
            let grant = self
                .store
                .lock()
                .ok()
                .and_then(|store| store.grant(&session.client_id).ok().flatten());
            let valid = !live.stopped
                && matches!(reason, EndReason::Idle | EndReason::Evicted)
                && now_ms().ok().is_some_and(|now| {
                    grant.is_some_and(|grant| {
                        grant.live_at(now) && grant.revision == session.grant_revision
                    })
                });
            let survivor = valid
                .then(|| {
                    live.by_session
                        .values()
                        .filter(|candidate| {
                            candidate.client_id == session.client_id
                                && candidate.grant_revision == session.grant_revision
                                && !self.expired(candidate)
                        })
                        .min_by_key(|candidate| {
                            (
                                !candidate.state.has_transport(),
                                candidate.state.idle(),
                                &candidate.id,
                            )
                        })
                        .map(|candidate| candidate.id.clone())
                })
                .flatten();
            live.remove_cookie(&session, survivor.as_deref());
            live.generation = live.generation.wrapping_add(1);
            self.ready.notify_all();
        }
        Ok(())
    }
    /// Called by the door's existing bounded event loop, even when no request arrives.
    pub fn maintain(&self) -> Result<(), RemoteError> {
        // A core effect owns the live fence through its bounded call. Do not block the
        // listener's event loop; cleanup resumes as soon as that fence releases.
        let mut live = match self.live.try_lock() {
            Ok(live) => live,
            Err(std::sync::TryLockError::WouldBlock) => return Ok(()),
            Err(error) => return Err(crate::store::database(error)),
        };
        let tick = (self.clock)();
        if live.last_maintenance.is_some_and(|last| {
            tick.duration_since(last) < crate::limits::SESSION_MAINTENANCE_INTERVAL
        }) {
            return Ok(());
        }
        live.last_maintenance = Some(tick);
        let now = now_ms()?;
        let mut ended = Vec::new();
        {
            let store = self.store.lock().map_err(crate::store::database)?;
            // One grant read per device in this pass; each session keeps its own reason.
            let mut grants = std::collections::HashMap::new();
            for session in live.by_session.values() {
                let grant = match grants.entry(session.client_id.as_str()) {
                    std::collections::hash_map::Entry::Occupied(entry) => entry.into_mut(),
                    std::collections::hash_map::Entry::Vacant(entry) => {
                        entry.insert(store.grant(&session.client_id)?)
                    }
                };
                if let Some(reason) =
                    EndReason::authority(grant.as_ref(), session.grant_revision, now)
                        .or_else(|| self.expired(session).then_some(EndReason::Idle))
                {
                    ended.push((session.id.clone(), reason));
                }
            }
        }
        for (id, reason) in ended {
            self.remove(&mut live, &id, reason, None)?;
        }
        let mut store = self.store.lock().map_err(crate::store::database)?;
        store.cancel_invalid_holds(now)?;
        store.prune_sessions(&self.window_id, now)?;
        Ok(())
    }
}
impl Sessions for DoorSessions {
    fn current(&self, binding: &OwnerBinding) -> bool {
        // A core effect may hold the live fence through its own bounded call; wait for it
        // no longer than a short bound and fail closed.
        let limit = Instant::now() + CURRENT_WAIT;
        let live = loop {
            match self.live.try_lock() {
                Ok(live) => break live,
                Err(std::sync::TryLockError::WouldBlock) if Instant::now() < limit => {
                    std::thread::yield_now();
                }
                Err(_) => return false,
            }
        };
        if live.stopped {
            return false;
        }
        let Some(session) = live
            .by_session
            .values()
            .find(|session| Arc::ptr_eq(&session.state, &binding.session))
        else {
            return false;
        };
        if session.grant_revision != binding.grant_revision
            || session.client_id != binding.device_id
            || self.expired(session)
        {
            return false;
        }
        let Ok(now) = now_ms() else {
            return false;
        };
        self.store
            .lock()
            .ok()
            .and_then(|store| store.grant(&session.client_id).ok().flatten())
            .is_some_and(|grant| grant.live_at(now) && grant.revision == binding.grant_revision)
    }
    fn context(&self, cookie: Option<&str>) -> Option<Admitted> {
        self.context_for(cookie, None)
    }
    fn context_for(&self, cookie: Option<&str>, requested: Option<&str>) -> Option<Admitted> {
        self.mounted_context(cookie, requested, true, false)
            .map(|(admitted, _)| admitted)
    }

    fn shell_context(
        &self,
        cookie: Option<&str>,
    ) -> Option<(Admitted, Option<crate::members::Role>)> {
        self.mounted_context(cookie, None, true, true)
    }

    fn observation_context(&self, cookie: Option<&str>) -> Option<Admitted> {
        self.mounted_context(cookie, None, false, false)
            .map(|(admitted, _)| admitted)
    }
}

impl DoorSessions {
    fn mounted_context(
        &self,
        cookie: Option<&str>,
        requested: Option<&str>,
        touch: bool,
        include_role: bool,
    ) -> Option<(Admitted, Option<crate::members::Role>)> {
        let token = cookie_token(cookie?)?;
        let hash = <[u8; 32]>::from(Sha256::digest(token));
        let (client_id, revision, state) = {
            self.maintain().ok()?;
            let live = self.live.lock().ok()?;
            if live.stopped {
                return None;
            }
            let cookie_id = live.by_token.get(&hash)?.clone();
            let cookie_session = live.by_session.get(&cookie_id)?;
            let id = requested.unwrap_or(&cookie_id);
            let session = live.by_session.get(id)?;
            if session.client_id != cookie_session.client_id
                || session.grant_revision != cookie_session.grant_revision
            {
                return None;
            }
            if self.expired(session) || self.expired(cookie_session) {
                return None;
            }
            (
                session.client_id.clone(),
                session.grant_revision,
                Arc::clone(&session.state),
            )
        };
        let store = self.store.lock().ok()?;
        let grant = store.grant(&client_id).ok().flatten();
        let now = now_ms().ok()?;
        let Some(grant) = grant.filter(|grant| grant.live_at(now) && grant.revision == revision)
        else {
            drop(store);
            self.end_device(&client_id);
            return None;
        };
        let role = if include_role && grant.kind == "browser" {
            store
                .member_for_client(&client_id)
                .ok()
                .flatten()
                .filter(|member| member.revoked_at_ms.is_none())
                .map(|member| member.role)
        } else {
            None
        };
        drop(store);
        if touch {
            state.touch();
        }
        let admitted = Admitted {
            context: DeviceContext {
                device_id: grant.client_id,
                kind: grant.kind,
                origin: grant.origin,
                name: grant.name,
                public_key: grant.public_key,
                grant_revision: grant.revision,
            },
            session: state,
        };
        Some((admitted, role))
    }
}
/// Exactly `{"clientNonce":"<32 lowercase hex>"}`.
fn client_nonce(payload: &Value) -> Option<String> {
    let object = payload.as_object()?;
    let nonce = object.get("clientNonce")?.as_str()?;
    (object.len() == 1
        && nonce.len() == 32
        && nonce
            .bytes()
            .all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f')))
    .then(|| nonce.to_owned())
}

/// The single `tmt_door` value in a `Cookie` header; duplicates resolve to none.
fn cookie_token(header: &str) -> Option<Vec<u8>> {
    let mut values = header
        .split(';')
        .filter_map(|pair| pair.trim().split_once('='))
        .filter(|(name, _)| *name == COOKIE);
    let (_, value) = values.next()?;
    if values.next().is_some() {
        return None;
    }
    canonical::base64url_bytes(value, 32).ok()
}
fn random<const N: usize>() -> Result<[u8; N], ()> {
    let mut bytes = [0; N];
    getrandom::fill(&mut bytes).map_err(|_| ())?;
    Ok(bytes)
}

#[cfg(test)]
mod cookie_tests {
    use super::*;

    fn session(id: &str, client: &str, token: u8) -> Session {
        Session {
            id: id.into(),
            client_id: client.into(),
            busy: Arc::new(AtomicBool::new(false)),
            token: Some([token; 32]),
            grant_revision: 1,
            state: Arc::new(SessionState::default()),
        }
    }
    fn insert(live: &mut Live, session: Session) {
        live.issue_cookie(&session.client_id, &session.id, session.token.unwrap());
        live.by_session.insert(session.id.clone(), session);
    }
    #[test]
    fn hundred_cookie_issue_remove_cycles_keep_only_one_latest_alias() {
        let mut live = Live::default();
        insert(&mut live, session("survivor", "device", 0));
        insert(&mut live, session("other", "other-device", 255));
        let mut previous = None;
        for token in 1..=100 {
            insert(&mut live, session("temporary", "device", token));
            if let Some(old) = previous {
                assert!(!live.by_token.contains_key(&old));
            }
            let removed = live.by_session.remove("temporary").unwrap();
            live.remove_cookie(&removed, Some("survivor"));
            let hash = [token; 32];
            assert_eq!(live.by_token.get(&hash).unwrap(), "survivor");
            assert!(live.by_token.len() <= live.by_session.len() + 1);
            assert_eq!(live.by_token.len(), 3);
            previous = Some(hash);
        }
        let removed = live.by_session.remove("survivor").unwrap();
        live.remove_cookie(&removed, None);
        assert_eq!(live.by_token.len(), 1);
        assert_eq!(live.latest_token.len(), 1);
        assert_eq!(live.by_token.get(&[255; 32]).unwrap(), "other");
    }
    #[test]
    fn removal_cleans_all_nonlatest_aliases_and_carries_the_latest_pointer_again() {
        let mut live = Live::default();
        insert(&mut live, session("older", "device", 1));
        insert(&mut live, session("carrier", "device", 2));
        insert(&mut live, session("issuer", "device", 3));
        let issuer = live.by_session.remove("issuer").unwrap();
        live.remove_cookie(&issuer, Some("carrier"));
        // Extra stale aliases must not survive cleanup even if an earlier owner left them.
        live.by_token.insert([4; 32], "carrier".into());
        let carrier = live.by_session.remove("carrier").unwrap();
        live.remove_cookie(&carrier, Some("older"));
        assert_eq!(live.by_token.get(&[3; 32]).unwrap(), "older");
        assert!(!live.by_token.contains_key(&[2; 32]));
        assert!(!live.by_token.contains_key(&[4; 32]));
        assert_eq!(live.by_token.len(), 2);
    }
}

#[cfg(test)]
mod restart_tests {
    use super::*;
    use std::sync::mpsc;

    struct Scratch(std::path::PathBuf);
    impl Drop for Scratch {
        fn drop(&mut self) {
            std::fs::remove_dir_all(&self.0).unwrap();
        }
    }
    fn with_sessions(test: impl FnOnce(&DoorSessions)) {
        let root =
            Scratch(std::env::temp_dir().join(format!("tmt-restart-live-{}", uuid_v4().unwrap())));
        let layout = crate::state::Layout::open(&root.0).unwrap();
        let serving = layout.serve_lock().unwrap();
        let store = Arc::new(Mutex::new(Store::open(&serving).unwrap()));
        let sessions = DoorSessions::new(
            uuid_v4().unwrap(),
            uuid_v4().unwrap(),
            "http://127.0.0.1:12345".into(),
            "/r/test/".into(),
            MachineKey::open(&layout).unwrap(),
            store,
            IDLE,
        );
        test(&sessions);
    }
    fn contended<T: Send>(mutex: &Mutex<T>, admission: impl FnOnce() -> bool) {
        let (held, ready) = mpsc::channel();
        let (finished, result) = mpsc::channel();
        std::thread::scope(|scope| {
            scope.spawn(move || {
                let _owner = mutex.lock().unwrap();
                held.send(()).unwrap();
                let _ = result.recv_timeout(Duration::from_millis(50));
            });
            ready.recv_timeout(Duration::from_secs(5)).unwrap();
            let admitted = admission();
            finished.send(()).ok();
            assert!(
                admitted,
                "observation lock contention is not session activity"
            );
        });
    }
    #[test]
    fn restart_held_approval_still_defers_and_preserves_the_row() {
        with_sessions(|sessions| {
            let id = uuid_v4().unwrap();
            let grant = Grant {
                client_id: uuid_v4().unwrap(),
                public_key: [7; 32],
                kind: "cli".into(),
                origin: "cli".into(),
                name: "Held device".into(),
                agents: "all".into(),
                scopes: vec!["talk".into()],
                mode: "hold".into(),
                issued_at_ms: 1,
                expires_at_ms: None,
                revision: 1,
                disabled: false,
            };
            let frozen = serde_json::to_vec(&json!({
                "version":1,"operation":"dispatch.create","originator":"anonymous",
                "input":{"operationId":id,"recipientIds":[uuid_v4().unwrap()],"message":"Retain this held request","kind":"request"}
            })).unwrap();
            crate::operations::held_intent(&grant, &id, &frozen).unwrap();
            let receipt = json!({"state":"held","operationId":id}).to_string();
            {
                let mut store = sessions.store.lock().unwrap();
                store.insert_grant(&grant).unwrap();
                store.connection.execute(
                    "INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,grant_revision,member_id) VALUES(?1,?2,'dispatch.create',?3,?4,'held',?5,1,1,(SELECT member_id FROM member_machines WHERE client_id=?2))",
                    rusqlite::params![id, grant.client_id, Sha256::digest(&frozen).as_slice(), frozen, receipt],
                ).unwrap();
            }
            let snapshot = || {
                sessions
                    .store
                    .lock()
                    .unwrap()
                    .connection
                    .query_row(
                        "SELECT phase,frozen,receipt,updated_ms FROM operations WHERE id=?1",
                        [&id],
                        |row| {
                            Ok((
                                row.get::<_, String>(0)?,
                                row.get::<_, Vec<u8>>(1)?,
                                row.get::<_, String>(2)?,
                                row.get::<_, i64>(3)?,
                            ))
                        },
                    )
                    .unwrap()
            };
            let before = snapshot();
            assert!(
                !sessions
                    .while_idle(
                        Instant::now() + crate::limits::RESTART_IDLE_WAIT,
                        || panic!("a held approval must not stop")
                    )
                    .unwrap()
            );
            assert_eq!(snapshot(), before);
            assert_eq!(
                sessions
                    .store
                    .lock()
                    .unwrap()
                    .grant(&grant.client_id)
                    .unwrap()
                    .as_ref(),
                Some(&grant)
            );
            sessions
                .store
                .lock()
                .unwrap()
                .connection
                .execute("DELETE FROM operations WHERE id=?1", [&id])
                .unwrap();
            assert!(
                sessions
                    .while_idle(Instant::now() + crate::limits::RESTART_IDLE_WAIT, || Ok(
                        true
                    ))
                    .unwrap()
            );
        });
    }
    #[test]
    fn restart_active_session_effect_still_defers() {
        with_sessions(|sessions| {
            sessions.live.lock().unwrap().by_session.insert(
                "effect".into(),
                Session {
                    id: "effect".into(),
                    client_id: "device".into(),
                    busy: Arc::new(AtomicBool::new(true)),
                    token: None,
                    grant_revision: 1,
                    state: Arc::new(SessionState::default()),
                },
            );
            assert!(
                !sessions
                    .while_idle(
                        Instant::now() + crate::limits::RESTART_IDLE_WAIT,
                        || panic!("an effect must not stop")
                    )
                    .unwrap()
            );
            assert!(
                sessions.live.lock().unwrap().by_session["effect"]
                    .busy
                    .load(Ordering::Acquire)
            );
        });
    }
    #[test]
    fn restart_empty_live_contention_is_not_session_activity() {
        with_sessions(|sessions| {
            contended(&sessions.live, || {
                sessions
                    .while_idle(Instant::now() + crate::limits::RESTART_IDLE_WAIT, || {
                        Ok(true)
                    })
                    .unwrap()
            });
        });
    }
    #[test]
    fn restart_store_observation_contention_is_not_held_approval() {
        with_sessions(|sessions| {
            contended(&sessions.store, || {
                sessions
                    .while_idle(Instant::now() + crate::limits::RESTART_IDLE_WAIT, || {
                        Ok(true)
                    })
                    .unwrap()
            });
        });
    }
}

#[cfg(test)]
mod maintenance_tests {
    use super::*;
    use crate::state::{Layout, MachineKey};
    use crate::store::{Grant, SUPPORTED_SCOPES, uuid_v4};

    #[test]
    fn a_maintenance_pass_reads_each_device_grant_once_and_ends_only_that_devices_sessions() {
        let root = std::env::temp_dir().join(format!("t7227-m-{}", uuid_v4().unwrap()));
        let layout = Layout::open(&root).unwrap();
        let serving = layout.serve_lock().unwrap();
        let machine_key = MachineKey::open(&layout).unwrap();
        let mut store = Store::open(&serving).unwrap();
        let machine = store.machine().unwrap();
        let now = now_ms().unwrap();
        let devices: Vec<Grant> = (0..3u8)
            .map(|key| Grant {
                client_id: uuid_v4().unwrap(),
                public_key: [key; 32],
                kind: "cli".into(),
                origin: "cli".into(),
                name: "Test device".into(),
                agents: "all".into(),
                scopes: SUPPORTED_SCOPES.iter().map(|s| (*s).into()).collect(),
                mode: "direct".into(),
                issued_at_ms: now,
                expires_at_ms: None,
                revision: 1,
                disabled: false,
            })
            .collect();
        for device in &devices {
            store.insert_grant(device).unwrap();
        }
        let store = Arc::new(Mutex::new(store));
        let clock = Arc::new(Mutex::new(Instant::now()));
        let tick = Arc::clone(&clock);
        let sessions = DoorSessions::new(
            machine.id,
            uuid_v4().unwrap(),
            "http://127.0.0.1:32100".into(),
            format!("{}/x/", machine.route_prefix),
            machine_key,
            Arc::clone(&store),
            Duration::from_secs(43200),
        )
        .with_clock(Arc::new(move || *tick.lock().unwrap()));
        let reads = || {
            store
                .lock()
                .unwrap()
                .grant_reads
                .swap(0, std::sync::atomic::Ordering::Relaxed)
        };
        {
            let mut live = sessions.live.lock().unwrap();
            for device in &devices {
                for _ in 0..4 {
                    let id = uuid_v4().unwrap();
                    live.by_session.insert(
                        id.clone(),
                        Session {
                            id,
                            client_id: device.client_id.clone(),
                            busy: Arc::new(AtomicBool::new(false)),
                            token: None,
                            grant_revision: 1,
                            state: Arc::new(SessionState::default()),
                        },
                    );
                }
            }
        }
        // Twelve live sessions on three devices: the scan reads three grants.
        reads();
        sessions.maintain().unwrap();
        assert_eq!(reads(), devices.len());
        assert_eq!(sessions.live.lock().unwrap().by_session.len(), 12);
        // The first device is revoked: only its four sessions end at the next pass.
        store
            .lock()
            .unwrap()
            .connection
            .execute(
                "UPDATE grants SET disabled=1 WHERE client_id=?1",
                [&devices[0].client_id],
            )
            .unwrap();
        *clock.lock().unwrap() += crate::limits::SESSION_MAINTENANCE_INTERVAL;
        sessions.maintain().unwrap();
        let live = sessions.live.lock().unwrap();
        assert_eq!(live.by_session.len(), 8);
        assert!(
            live.by_session
                .values()
                .all(|session| session.client_id != devices[0].client_id)
        );
        drop(live);
        drop(sessions);
        drop(store);
        drop(serving);
        std::fs::remove_dir_all(&root).unwrap();
    }
}
