//! A mounted read permit retains the exact admitted attachment capture.
//! Confirmation reuses that capture and never asks Remote to read or mint again.
use super::admission::RequestCapture;
use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::Instant,
};
use tmt_extension_objects::Uuid4;

type Permit = (Uuid4, Arc<RequestCapture>);

#[derive(Clone, Default)]
pub(super) struct HttpReads(Arc<Mutex<HashMap<Uuid4, Permit>>>);

impl HttpReads {
    pub(super) fn insert(&self, id: Uuid4, proof: Uuid4, capture: Arc<RequestCapture>) -> bool {
        let Ok(mut permits) = self.0.lock() else {
            return false;
        };
        let now = Instant::now();
        permits.retain(|_, (_, old)| old.deadline > now && old.peer.standing());
        if permits.len() >= crate::limits::OBJECT_HTTP_PERMITS || permits.contains_key(&id) {
            return false;
        }
        permits.insert(id, (proof, capture));
        true
    }

    pub(super) fn confirm(&self, id: Uuid4, proof: Uuid4) -> bool {
        let capture = self.0.lock().ok().and_then(|permits| {
            let (expected, capture) = permits.get(&id)?;
            (*expected == proof && capture.deadline > Instant::now()).then(|| Arc::clone(capture))
        });
        capture.is_some_and(|capture| capture.current().is_ok())
    }

    pub(super) fn clear(&self) {
        if let Ok(mut permits) = self.0.lock() {
            permits.clear();
        }
    }
}
