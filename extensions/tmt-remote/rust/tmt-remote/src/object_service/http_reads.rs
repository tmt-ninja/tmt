//! Volatile read permits for the mounted HTTP door. The registry owns no new
//! authority: it pins the committed original and checks both owners before disclosure.
use super::{Origins, dispatch::Hub};
use crate::{
    http::{self, ByteRange, Reply, Request},
    limits,
    mount::{Mounts, Sessions},
    objects::{IoBudget, LocalObjectReader, Receipt},
};
use std::{
    collections::HashMap,
    io,
    net::TcpStream,
    os::unix::fs::FileExt,
    sync::{Arc, Mutex, atomic::AtomicBool},
    time::Instant,
};
use tmt_extension_objects::{Context, Sha256Hex, Uuid4};

#[derive(Clone, Default)]
pub(crate) struct HttpReads(Arc<Mutex<HashMap<Uuid4, Permit>>>);

#[derive(Clone)]
struct Permit {
    proof: Uuid4,
    origin: Uuid4,
    generation: Uuid4,
    extension: String,
    context: Context,
    expires: Instant,
    origins: Origins,
    sessions: Arc<dyn Sessions>,
    backend: Arc<LocalObjectReader>,
    receipt: Receipt,
}

impl Permit {
    fn current(&self) -> bool {
        if Instant::now() >= self.expires {
            return false;
        }
        let Some(standing) =
            self.origins
                .established(self.origin, &self.extension, self.generation)
        else {
            return false;
        };
        match (self.context, standing.owner) {
            (Context::Mounted { origin_id }, None) => origin_id == self.origin,
            (
                Context::OwnerSession {
                    origin_id,
                    device_id,
                    grant_revision,
                },
                Some(owner),
            ) => {
                origin_id == self.origin
                    && Uuid4::parse(&owner.device_id).ok() == Some(device_id)
                    && owner.grant_revision == grant_revision
                    && self.sessions.current(&owner)
            }
            _ => false,
        }
    }
}

impl HttpReads {
    pub(super) fn insert(
        &self,
        hub: &Hub,
        context: Context,
        id: Uuid4,
        proof: Uuid4,
        receipt: Receipt,
    ) -> bool {
        let origin = match context {
            Context::Mounted { origin_id } | Context::OwnerSession { origin_id, .. } => origin_id,
            Context::LocalExtension => return false,
        };
        let permit = Permit {
            proof,
            origin,
            generation: hub.generation,
            extension: hub.extension.clone(),
            context,
            expires: Instant::now() + limits::OBJECT_FETCH_TTL,
            origins: hub.origins.clone(),
            sessions: Arc::clone(&hub.sessions),
            backend: Arc::clone(&hub.backend),
            receipt,
        };
        if !permit.current() {
            return false;
        }
        let Ok(mut permits) = self.0.lock() else {
            return false;
        };
        let now = Instant::now();
        permits.retain(|_, old| old.expires > now);
        if permits.len() >= limits::OBJECT_FETCH_PERMITS || permits.contains_key(&id) {
            return false;
        }
        permits.insert(id, permit);
        true
    }

    pub(crate) fn clear(&self) {
        if let Ok(mut permits) = self.0.lock() {
            permits.clear();
        }
    }

    fn permit(&self, id: Uuid4) -> Result<Permit, Reply> {
        let permits = self.0.lock().map_err(|_| Reply::empty(404))?;
        permits.get(&id).cloned().ok_or_else(|| Reply::empty(404))
    }

    pub(crate) fn serve(
        &self,
        mounts: &Mounts,
        extension: &str,
        token: &str,
        request: &Request,
        client: &mut TcpStream,
    ) -> Option<Reply> {
        let hidden = || Some(Reply::empty(404));
        let Ok(id) = Uuid4::parse(token) else {
            return hidden();
        };
        let Ok(Some(proof)) = header(request, "tmt-object-proof") else {
            return hidden();
        };
        let Ok(proof) = Uuid4::parse(proof) else {
            return hidden();
        };
        let permit = match self.permit(id) {
            Ok(permit) => permit,
            Err(reply) => return Some(reply),
        };
        if permit.proof != proof || permit.extension != extension || !permit.current() {
            return hidden();
        }
        let deadline = permit.expires.min(Instant::now() + limits::MOUNT_RESPONSE);
        let id = id.to_string();
        let proof = proof.to_string();
        let authorized = || {
            permit.current()
                && mounts.confirm_object_read(extension, &id, &proof, deadline)
                && permit.current()
        };
        if !authorized() {
            return hidden();
        }
        let stop = AtomicBool::new(false);
        let io = IoBudget {
            deadline,
            cancelled: &stop,
        };
        let Ok(file) = permit.backend.open_committed(&permit.receipt, &io) else {
            return hidden();
        };
        let total = permit.receipt.payload_bytes;
        let etag = format!(
            "\"{}\"",
            Sha256Hex::from_bytes(permit.receipt.payload_sha256)
        );
        let mut headers = vec![
            ("content-type".into(), "application/octet-stream".into()),
            ("cache-control".into(), "private, no-cache".into()),
            ("accept-ranges".into(), "bytes".into()),
            ("etag".into(), etag.clone()),
        ];
        let (Ok(if_none_match), Ok(if_range), Ok(requested)) = (
            header(request, "if-none-match"),
            header(request, "if-range"),
            header(request, "range"),
        ) else {
            return Some(Reply::empty(400));
        };
        if !permit.current() {
            return hidden();
        }
        if if_none_match == Some(etag.as_str()) {
            return Some(Reply {
                status: 304,
                headers,
                body: Vec::new(),
            });
        }
        let (status, range) = if let Some(requested) =
            requested.filter(|_| if_range.is_none_or(|validator| validator == etag))
        {
            let Some(range) = http::byte_range(requested, total) else {
                headers.push(("content-range".into(), format!("bytes */{total}")));
                return Some(Reply {
                    status: 416,
                    headers,
                    body: Vec::new(),
                });
            };
            headers.push((
                "content-range".into(),
                format!(
                    "bytes {}-{}/{total}",
                    range.offset,
                    range.offset + range.len - 1
                ),
            ));
            (206, range)
        } else {
            (
                200,
                ByteRange {
                    offset: 0,
                    len: total,
                },
            )
        };
        let mut authorized_end = range
            .offset
            .saturating_add(limits::OBJECT_FETCH_WINDOW_BYTES);
        let result = http::stream_response(
            client,
            status,
            &headers,
            range,
            deadline,
            || permit.current(),
            |offset, bytes| {
                if offset.saturating_add(bytes.len() as u64) > authorized_end {
                    if !authorized() {
                        return Err(io::ErrorKind::PermissionDenied.into());
                    }
                    authorized_end = offset.saturating_add(limits::OBJECT_FETCH_WINDOW_BYTES);
                }
                file.read_exact_at(bytes, offset)
            },
        );
        if result.is_err() {
            let _ = client.shutdown(std::net::Shutdown::Both);
        }
        None
    }
}

fn header<'a>(request: &'a Request, name: &str) -> Result<Option<&'a str>, ()> {
    let mut values = request.headers.iter().filter(|(key, _)| key == name);
    let value = values.next().map(|(_, value)| value.as_str());
    if values.next().is_some() {
        Err(())
    } else {
        Ok(value)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn poisoned_registry_returns_the_same_404_as_a_missing_permit() {
        let reads = HttpReads::default();
        let id = Uuid4::parse("8e822a12-cd0e-4950-bd10-cc34c18ed140").unwrap();
        assert!(matches!(reads.permit(id), Err(Reply { status: 404, .. })));
        let registry = Arc::clone(&reads.0);
        let _ = std::thread::spawn(move || {
            let _guard = registry.lock().unwrap();
            panic!("poison the private fixture registry");
        })
        .join();
        assert!(matches!(reads.permit(id), Err(Reply { status: 404, .. })));
    }
}
