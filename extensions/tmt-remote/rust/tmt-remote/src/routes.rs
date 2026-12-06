//! Remote binding routes on the door: `/pair` enrollment and the `session.open`
//! control on `/append`, plus signed subscribe/ack.
//! Application effects belong to the explicitly composed operation owner.
use crate::{
    canonical,
    error::RemoteError,
    http::{Handler, Head, Reply, Request},
    limits,
    message::MessageService,
    pairing::{Pairing, Submission},
    session::DoorSessions,
    transport::{Closed, Transport},
    wire::SignedMessage,
};
use serde_json::json;
use std::{
    net::TcpStream,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

/// The operation routes under the route prefix; backend declarations may not shadow them.
pub const ROUTES: [&str; 4] = ["/append", "/subscribe", "/ack", "/pair"];

pub struct Routes {
    prefix: String,
    /// Present while serve can pair; without it `/pair` refuses like any route.
    pairing: Option<Arc<Pairing>>,
    /// Present while serve can open door sessions.
    sessions: Option<Arc<DoorSessions>>,
    body_limit: usize,
    messages: Option<Arc<MessageService>>,
    attempts: Mutex<Attempts>,
}
struct Attempts {
    count: usize,
    reset: Instant,
}
impl Routes {
    /// `input_limit` is the core-advertised decoded input bound; `prefix` is the
    /// machine's stable `/r/<16 lowercase base32>` route prefix.
    pub fn new(input_limit: usize, prefix: String) -> Result<Self, RemoteError> {
        let prefix_valid = canonical::route_prefix(&prefix);
        if input_limit == 0 || input_limit > limits::CORE_INPUT_BYTES || !prefix_valid {
            return Err(RemoteError::new(
                "REMOTE_INPUT_INVALID",
                "Invalid remote input bound or route prefix.",
            ));
        }
        Ok(Self {
            prefix,
            pairing: None,
            sessions: None,
            body_limit: 4 * input_limit.div_ceil(3) + limits::METADATA_BYTES,
            messages: None,
            attempts: Mutex::new(Attempts {
                count: 0,
                reset: Instant::now() + Duration::from_secs(60),
            }),
        })
    }
    pub fn with_pairing(mut self, pairing: Arc<Pairing>) -> Self {
        self.pairing = Some(pairing);
        self
    }
    pub fn with_sessions(mut self, sessions: Arc<DoorSessions>) -> Self {
        self.sessions = Some(sessions);
        self
    }
    pub fn with_messages(mut self, messages: Arc<MessageService>) -> Self {
        self.messages = Some(messages);
        self
    }
    /// Route prefix; not a credential.
    pub fn prefix(&self) -> &str {
        &self.prefix
    }
    pub fn maintain(&self) -> Result<(), RemoteError> {
        self.sessions
            .as_ref()
            .map_or(Ok(()), |sessions| sessions.maintain())
    }
    pub fn shutdown(&self) {
        if let Some(sessions) = &self.sessions {
            sessions.shutdown();
        }
    }
    fn suffix<'a>(&self, path: &'a str) -> Option<&'a str> {
        path.strip_prefix(&self.prefix)
            .filter(|suffix| ROUTES.contains(suffix))
    }
    fn attempt(&self) -> bool {
        let Ok(mut attempts) = self.attempts.lock() else {
            return false;
        };
        let now = Instant::now();
        if now >= attempts.reset {
            attempts.count = 0;
            attempts.reset = now + Duration::from_secs(60);
        }
        attempts.count += 1;
        attempts.count <= limits::ATTEMPTS_PER_MINUTE
    }
}
impl Handler for Routes {
    fn maintain(&self) -> Result<(), RemoteError> {
        Routes::maintain(self)
    }
    fn shutdown(&self) {
        Routes::shutdown(self);
    }
    fn admit(&self, head: &Head<'_>) -> Result<usize, Reply> {
        let Some(suffix) = self.suffix(head.path) else {
            return Err(Reply::empty(404));
        };
        if head.method != "POST" || head.upgrade {
            return Err(Reply::empty(404));
        }
        // The door cookie is scoped to the mount space, so a cookie here is never a
        // session and a cookie alone can never reach an operation or pairing.
        if head.cookie.is_some()
            || head.content_type != Some("application/json")
            || head.content_length.is_none()
        {
            return Err(Reply::empty(400));
        }
        if suffix == "/pair" && !self.attempt() {
            return Err(Reply::empty(429));
        }
        Ok(if suffix == "/pair" {
            limits::PAIR_BODY_BYTES
        } else {
            self.body_limit
        })
    }
    fn handle(&self, request: Request, _: &mut TcpStream) -> Option<Reply> {
        let denied = match self.suffix(&request.path) {
            Some("/append") => match self.append_route(request.origin.as_deref(), &request.body) {
                Appended::Opened(opened) => {
                    let mut reply = Reply::empty(200);
                    reply.body = opened.response;
                    if let Some(cookie) = opened.cookie {
                        reply.headers.push(("set-cookie".into(), cookie));
                    }
                    return Some(reply);
                }
                Appended::Message(result) => result,
            },
            Some("/subscribe") => self.subscribe(request.origin.as_deref(), &request.body),
            Some("/ack") => self.ack(request.origin.as_deref(), &request.body),
            Some("/pair") => {
                let Some(pairing) = &self.pairing else {
                    return Some(Reply::empty(404));
                };
                return Some(
                    match pairing.submit(request.origin.as_deref(), &request.body) {
                        Submission::Receipt { receipt, proof } => {
                            let mut reply = Reply::empty(200);
                            reply.body = json!({
                                "receipt": canonical::base64url(&receipt),
                                "serverProof": canonical::base64url(&proof),
                            })
                            .to_string()
                            .into_bytes();
                            reply
                        }
                        Submission::Pending => {
                            let mut reply = Reply::empty(202);
                            reply.body = br#"{"state":"pending"}"#.to_vec();
                            reply
                        }
                        // Pre-auth refusals are generic and reveal nothing.
                        Submission::Refused => Reply::empty(404),
                        Submission::Cancelled => Reply::empty(204),
                    },
                );
            }
            _ => return Some(Reply::empty(404)),
        };
        Some(match denied {
            Ok(body) => {
                let mut reply = Reply::empty(200);
                reply.body = body;
                reply
            }
            Err(_) => Reply::empty(if self.attempt() { 404 } else { 429 }),
        })
    }
}

enum Appended {
    Opened(crate::session::Opened),
    Message(Result<Vec<u8>, Closed>),
}
impl Routes {
    /// One decode serves both readers of `/append`: the `session.open` control under
    /// `PAIR_BODY_BYTES` and the message owner under its input limit, each admitting
    /// exactly what its own decode of these bytes would admit.
    fn append_route(&self, origin: Option<&str>, body: &[u8]) -> Appended {
        let input_limit = self
            .messages
            .as_ref()
            .map(|messages| messages.input_limit());
        let limit = input_limit.map_or(limits::PAIR_BODY_BYTES, |input| {
            input.max(limits::PAIR_BODY_BYTES)
        });
        let Some(message) = SignedMessage::decode(body, limit) else {
            return Appended::Message(Err(Closed));
        };
        if message.within(body.len(), limits::PAIR_BODY_BYTES)
            && let Some(opened) = self
                .sessions
                .as_ref()
                .and_then(|sessions| sessions.open_message(origin, &message))
        {
            return Appended::Opened(opened);
        }
        Appended::Message(match (&self.messages, input_limit) {
            (Some(messages), Some(input)) if message.within(body.len(), input) => {
                messages.append_message(origin, message)
            }
            _ => Err(Closed),
        })
    }
}

impl Transport for Routes {
    fn append(&self, origin: Option<&str>, envelope: &[u8]) -> Result<Vec<u8>, Closed> {
        self.messages
            .as_ref()
            .ok_or(Closed)?
            .append(origin, envelope)
    }
    fn subscribe(&self, origin: Option<&str>, envelope: &[u8]) -> Result<Vec<u8>, Closed> {
        self.messages
            .as_ref()
            .ok_or(Closed)?
            .subscribe(origin, envelope)
    }
    fn ack(&self, origin: Option<&str>, envelope: &[u8]) -> Result<Vec<u8>, Closed> {
        self.messages.as_ref().ok_or(Closed)?.ack(origin, envelope)
    }
}
