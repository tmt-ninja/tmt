//! Private hosted fixture: cross-reopen a Colab store without starting a service.
use std::path::Path;
use tmt_colab::keyring::Layout;
use tmt_colab::store::{Accepted, Envelope, Namespace, Store, StreamScope};

fn scope() -> StreamScope<'static> {
    StreamScope {
        page: "page",
        epoch: 1,
        stream: "device",
    }
}

fn update(seq: u8, namespace: Namespace) -> Envelope<'static> {
    Envelope {
        scope: scope(),
        namespace,
        seq: seq.into(),
        hash: [seq; 32],
        previous: [seq - 1; 32],
        bytes: b"opaque-ciphertext",
    }
}

fn main() -> tmt_colab::Result<()> {
    let mut args = std::env::args_os().skip(1);
    let path = args.next().ok_or("fixture requires a private state root")?;
    let mode = args
        .next()
        .ok_or("fixture requires write, read or replay")?;
    if args.next().is_some() || !Path::new(&path).is_absolute() {
        return Err("invalid Colab fixture arguments".into());
    }
    match mode.to_str() {
        Some("write") => {
            let layout = Layout::open(Path::new(&path))?;
            let _owner = layout.serve_lock()?;
            let mut store = Store::open(&layout)?;
            store.create_page("page")?;
            store.append(&update(1, Namespace::Content))?;
            store.append(&update(2, Namespace::Own))?;
            store.append(&update(3, Namespace::Content))?;
            for (namespace, hash) in [(Namespace::Content, 8), (Namespace::Own, 9)] {
                store.checkpoint(&Envelope {
                    previous: [2; 32],
                    hash: [hash; 32],
                    bytes: b"namespace-checkpoint",
                    ..update(2, namespace)
                })?;
            }
            store.close()?;
        }
        Some("read") => {
            let layout = Layout::existing(Path::new(&path))?.ok_or("missing fixture layout")?;
            let store = Store::read(&layout)?;
            store.require_current_schema()?;
            let mut payloads = Vec::new();
            for seq in 1..=3 {
                payloads.push(
                    store
                        .payload(scope(), seq)?
                        .map(String::from_utf8)
                        .transpose()?,
                );
            }
            println!("{}", serde_json::to_string(&payloads)?);
            store.close()?;
        }
        Some("replay") => {
            let layout = Layout::existing(Path::new(&path))?.ok_or("missing fixture layout")?;
            let _owner = layout.serve_lock()?;
            let mut store = Store::write_existing(&layout)?;
            if store.append(&update(1, Namespace::Content))? != Accepted::Replay {
                return Err("pruned receipt no longer replays".into());
            }
            println!("replay");
            store.close()?;
        }
        _ => return Err("invalid Colab fixture operation".into()),
    }
    Ok(())
}
