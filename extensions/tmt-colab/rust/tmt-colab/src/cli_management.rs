//! CLI adaptation to the existing root-local service; no transition policy here.
use clap::ArgMatches;
use serde_json::{Value, json};
use std::{
    fs::OpenOptions,
    io::{Read, Write},
    os::{
        fd::AsFd,
        unix::{
            fs::{FileTypeExt, MetadataExt, OpenOptionsExt},
            net::UnixStream,
        },
    },
    path::Path,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use tmt_colab::{
    Result, inspection,
    keyring::{Keyring, Layout, StateFault},
    management, page_check,
    registration::Registration,
    store::Store,
};
use tmt_colab_model::values;

#[derive(Debug)]
pub struct ManagementFault {
    pub code: &'static str,
    pub message: String,
    pub correlation: Value,
    pub source: Option<Box<dyn std::error::Error + Send + Sync>>,
}
impl std::fmt::Display for ManagementFault {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.message)
    }
}
impl std::error::Error for ManagementFault {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        self.source.as_ref().map(|error| error.as_ref() as _)
    }
}
pub(crate) fn fail(code: &'static str, message: &str) -> Box<dyn std::error::Error + Send + Sync> {
    Box::new(ManagementFault {
        code,
        message: message.into(),
        correlation: json!({}),
        source: None,
    })
}
/// What a command that needs `--yes` is about to do, in the words the refusal prints.
#[derive(Clone, PartialEq, Eq)]
struct Confirmation {
    consequence: String,
    action: &'static str,
}
fn confirm(consequence: String, action: &'static str) -> Option<Confirmation> {
    Some(Confirmation {
        consequence,
        action,
    })
}
fn input(message: &str) -> Box<dyn std::error::Error + Send + Sync> {
    fail("COLAB_INPUT_INVALID", message)
}
fn text<'a>(args: &'a ArgMatches, name: &str) -> &'a str {
    args.get_one::<String>(name)
        .expect("required typed argument")
}
fn uuid(value: &str) -> Result<String> {
    values::generated_id(value).map_err(|_| input("Expected a canonical non-nil UUIDv4."))?;
    Ok(value.into())
}
/// CLI admission only: domain operations always receive a full canonical page ID.
pub fn resolve_page(store: &Store, key: &Keyring, operand: &str) -> Result<String> {
    resolve_catalog_page(
        store,
        key,
        &inspection::catalog(store, key)?,
        operand,
        false,
    )
}
fn resolve_catalog_page(
    store: &Store,
    key: &Keyring,
    catalog: &Value,
    operand: &str,
    delete_retry: bool,
) -> Result<String> {
    let ids = catalog_ids(catalog);
    let matches = tmt_colab::short_links::matches(operand, &ids);
    let id = match matches.as_slice() {
        [] => return Err(fail("COLAB_PAGE_NOT_FOUND", "Local page is not available.")),
        [id] => *id,
        _ => {
            let mut candidates = Vec::new();
            for id in matches {
                let mut page = catalog["pages"]
                    .as_array()
                    .and_then(|pages| pages.iter().find(|p| p["pageId"] == id))
                    .cloned();
                if let Some(page) = page.as_mut() {
                    title_or_error(store, key, page)?;
                }
                let title = match page.as_ref() {
                    None => "Deleted page",
                    Some(page) if page["archived"] == true => "Archived page (title unavailable)",
                    Some(page) => match page["title"].as_str() {
                        Some(title) if title.trim().is_empty() => "Untitled page",
                        Some(title) => title,
                        None => "title unavailable",
                    },
                };
                candidates.push(json!({"pageId":id,
                    "shortId":tmt_colab::short_links::shortest_id(id, &ids),
                    "title":title,"deleted":page.is_none()}));
            }
            let current = inspection::catalog(store, key)?;
            if current["membershipHead"] != catalog["membershipHead"]
                || current["pageIds"] != catalog["pageIds"]
            {
                return Err(management_error("STALE_HEAD"));
            }
            let names = candidates
                .iter()
                .map(|page| {
                    format!(
                        "{} ({})",
                        page["shortId"].as_str().unwrap_or_default(),
                        tmt_cli_style::table::escape(page["title"].as_str().unwrap_or_default())
                    )
                })
                .collect::<Vec<_>>()
                .join(", ");
            return Err(Box::new(ManagementFault {
                code: "COLAB_PAGE_AMBIGUOUS",
                message: format!(
                    "Page prefix {operand} matches {} pages: {names}",
                    candidates.len()
                ),
                correlation: json!({"candidates":candidates}),
                source: None,
            }));
        }
    };
    let deleted = catalog["pageIds"]
        .as_array()
        .into_iter()
        .flatten()
        .any(|page| page["pageId"] == id && page["deleted"] == true);
    if deleted && !delete_retry {
        return Err(Box::new(ManagementFault {
            code: "COLAB_PAGE_DELETED",
            message: format!("Page {id} was deleted."),
            correlation: json!({"pageId":id}),
            source: None,
        }));
    }
    uuid(id)
}
pub(crate) fn fresh_id() -> Result<String> {
    let mut b = [0u8; 16];
    getrandom::fill(&mut b).map_err(|_| input("Could not generate operation identity."))?;
    b[6] = (b[6] & 15) | 64;
    b[8] = (b[8] & 63) | 128;
    let h: String = b.iter().map(|v| format!("{v:02x}")).collect();
    Ok(format!(
        "{}-{}-{}-{}-{}",
        &h[..8],
        &h[8..12],
        &h[12..16],
        &h[16..20],
        &h[20..]
    ))
}
fn source(path: &str) -> Result<Vec<u8>> {
    let mut bytes = Vec::new();
    if path == "-" {
        let stdin = std::io::stdin();
        let deadline = Instant::now() + Duration::from_secs(5);
        loop {
            let remaining = deadline
                .checked_duration_since(Instant::now())
                .ok_or_else(|| input("Input deadline exceeded."))?;
            let ms = u16::try_from(remaining.as_millis())
                .unwrap_or(u16::MAX)
                .max(1);
            let mut fds = [nix::poll::PollFd::new(
                stdin.as_fd(),
                nix::poll::PollFlags::POLLIN,
            )];
            if nix::poll::poll(&mut fds, ms)? == 0 {
                return Err(input("Input deadline exceeded."));
            }
            let mut buffer = [0; 4096];
            let n = nix::unistd::read(&stdin, &mut buffer)?;
            if n == 0 {
                break;
            }
            bytes.extend_from_slice(&buffer[..n]);
            if bytes.len() > 16 * 1024 {
                return Err(input("Input exceeds 16 KiB."));
            }
        }
    } else {
        let file = OpenOptions::new()
            .read(true)
            .custom_flags((nix::fcntl::OFlag::O_NOFOLLOW | nix::fcntl::OFlag::O_NONBLOCK).bits())
            .open(path)?;
        let m = file.metadata()?;
        if !m.is_file()
            || m.uid() != nix::unistd::Uid::effective().as_raw()
            || m.mode() & 0o777 != 0o600
        {
            return Err(input(
                "Seed input must be an owned regular 0600 file; input symlinks are refused.",
            ));
        }
        file.take(16 * 1024 + 1).read_to_end(&mut bytes)?;
        if bytes.len() > 16 * 1024 {
            return Err(input("Input exceeds 16 KiB."));
        }
    }
    Ok(bytes)
}
/// A caller-held seed from `--seed-file`, or a fresh one from the OS RNG when the flag is absent.
fn seed(args: &ArgMatches) -> Result<String> {
    let Some(path) = args.get_one::<String>("seed-file") else {
        let mut fresh = [0u8; 32];
        getrandom::fill(&mut fresh).map_err(|_| input("Could not generate a sharing seed."))?;
        let encoded = values::encode_binary(&fresh);
        fresh.fill(0);
        return Ok(encoded);
    };
    let mut raw = source(path)?;
    let result = (|| {
        let value = std::str::from_utf8(&raw)
            .map_err(|_| input("Seed must be canonical base64url seed32."))?
            .trim_end_matches(['\r', '\n']);
        let mut decoded = values::binary(value, 32)
            .map_err(|_| input("Seed must be canonical base64url seed32."))?;
        let valid = decoded.len() == 32;
        decoded.fill(0);
        if !valid {
            return Err(input("Seed must be canonical base64url seed32."));
        }
        Ok(value.to_owned())
    })();
    raw.fill(0);
    result
}
fn principal<'a>(detail: &'a Value, kind: &str, id: &str) -> Result<&'a Value> {
    detail[kind]
        .as_array()
        .and_then(|rows| rows.iter().find(|r| r["id"] == id))
        .ok_or_else(|| {
            fail(
                "COLAB_PAGE_NOT_FOUND",
                "Principal has no assignment on this page.",
            )
        })
}
const HISTORY_SCOPE: &str =
    " The shared history includes deleted text, snapshots, comments and agent replies.";
fn selection(
    command: &str,
    args: &ArgMatches,
    page: &Value,
    detail: &Value,
) -> Result<Option<(&'static str, Value, Option<Confirmation>)>> {
    let id = &page["pageId"];
    let page_id = id.as_str().unwrap_or_default();
    Ok(Some(match command {
        "share" => {
            let (action, selected) = args.subcommand().expect("required share action");
            match action {
                "mode" => {
                    let mode = text(selected, "mode");
                    let rank = |v: &str| match v {
                        "public" => 2,
                        "link" => 1,
                        _ => 0,
                    };
                    let widening = rank(mode) > rank(page["sharing"].as_str().unwrap_or("private"));
                    let confirmation = if !widening {
                        None
                    } else if mode == "public" {
                        let mut consequence = format!(
                            "Making page {page_id} public lets anyone with the link read it, and copies can't be recalled later."
                        );
                        if page["history"] == "shared" {
                            consequence.push_str(HISTORY_SCOPE);
                        }
                        confirm(consequence, "make it public")
                    } else {
                        let mut consequence = format!(
                            "Sharing page {page_id} by link lets anyone with a link read it, and copies can't be recalled later."
                        );
                        if page["history"] == "shared" {
                            consequence.push_str(HISTORY_SCOPE);
                        }
                        confirm(consequence, "share it by link")
                    };
                    ("page.share", json!({"pageId":id,"mode":mode}), confirmation)
                }
                "history" => {
                    let mode = text(selected, "mode");
                    let confirmation = (mode == "shared" && page["history"] == "current")
                        .then(|| {
                            confirm(
                                format!(
                                    "Sharing the full history of page {page_id} lets readers see deleted text, snapshots, comments and agent replies, and copies can't be recalled later."
                                ),
                                "share the history",
                            )
                        })
                        .flatten();
                    (
                        "page.history",
                        json!({"pageId":id,"mode":mode}),
                        confirmation,
                    )
                }
                "member" => {
                    let (action, selected) = selected.subcommand().expect("required member action");
                    let member = uuid(text(selected, "member"))?;
                    match action {
                        "add" => {
                            let payload = json!({"memberId":member,"role":text(selected,"role"),
                                "signKey":text(selected,"sign-key"),"encKey":text(selected,"enc-key"),"pages":[id]});
                            tmt_colab_model::payload::decode("member.add", &serde_json::to_vec(&payload)?)
                                .map_err(|_| input("Expected canonical member ID, role and valid Ed25519/X25519 public keys."))?;
                            if values::binary(text(selected, "enc-key"), 32)?
                                .iter()
                                .all(|v| *v == 0)
                            {
                                return Err(input("Encryption public key cannot be all zero."));
                            }
                            let consequence = format!(
                                "Adding member {member} as {} gives them access to page {page_id}, and copies they make can't be recalled later.",
                                text(selected, "role")
                            );
                            (
                                "member.add",
                                payload,
                                confirm(consequence, "add the member"),
                            )
                        }
                        "remove" | "role" => {
                            let old = principal(detail, "members", &member)?;
                            let mut payload = json!({"memberId":member,"pages":old["pages"]});
                            if action == "remove" {
                                ("member.remove", payload, None)
                            } else {
                                let role = text(selected, "role");
                                let rank = |v: &str| match v {
                                    "editor" => 2,
                                    "commenter" => 1,
                                    _ => 0,
                                };
                                let widening =
                                    rank(role) > rank(old["role"].as_str().unwrap_or("viewer"));
                                payload["role"] = json!(role);
                                let confirmation = widening
                                    .then(|| {
                                        let (noun, verb) = if role == "editor" {
                                            ("an editor", "edit")
                                        } else {
                                            ("a commenter", "comment on")
                                        };
                                        confirm(
                                            format!(
                                                "Making member {member} {noun} lets them {verb} page {page_id}."
                                            ),
                                            "change the role",
                                        )
                                    })
                                    .flatten();
                                ("member.role", payload, confirmation)
                            }
                        }
                        _ => return Err(input("Unsupported member action.")),
                    }
                }
                "link" => {
                    let (action, selected) = selected.subcommand().expect("required link action");
                    if action == "ls" {
                        return Ok(None);
                    }
                    let old = if action != "add" {
                        Some(principal(detail, "links", &uuid(text(selected, "link"))?)?)
                    } else {
                        None
                    };
                    let pages = old
                        .map(|r| r["pages"].clone())
                        .unwrap_or_else(|| json!([id]));
                    if action == "remove" {
                        (
                            "link.remove",
                            json!({"linkId":text(selected,"link"),"pages":pages,"replacement":null}),
                            None,
                        )
                    } else {
                        let link_id = selected
                            .get_one::<String>("link-id")
                            .map(|v| uuid(v))
                            .transpose()?
                            .map_or_else(fresh_id, Ok)?;
                        // A reset keeps the role of the link it replaces; only an add chooses one.
                        let role = match old {
                            Some(link) => link["role"].as_str().unwrap_or("viewer"),
                            None => selected
                                .get_one::<String>("role")
                                .map_or("viewer", String::as_str),
                        };
                        let (adjective, grant) = match role {
                            "editor" => ("editing", "read and edit"),
                            "commenter" => ("commenting", "read and comment on"),
                            _ => ("read-only", "read"),
                        };
                        let article = if adjective == "editing" { "an" } else { "a" };
                        let new = json!({"linkId":link_id,"role":role,"pages":pages,"seed":seed(selected)?});
                        if action == "add" {
                            let consequence = format!(
                                "Adding {article} {adjective} link to page {page_id} lets anyone who has it {grant} the page, and copies can't be recalled later."
                            );
                            ("link.add", new, confirm(consequence, "add the link"))
                        } else {
                            (
                                "link.remove",
                                json!({"linkId":text(selected,"link"),"pages":pages,"replacement":new}),
                                confirm(
                                    format!(
                                        "Resetting link {} turns off the old link and creates a new {} one; anyone with the new link can {grant} page {page_id}.",
                                        text(selected, "link"),
                                        adjective
                                    ),
                                    "reset the link",
                                ),
                            )
                        }
                    }
                }
                _ => return Err(input("Unsupported sharing action.")),
            }
        }
        "retention" => {
            let Some(days) = args.get_one::<String>("days") else {
                return Ok(None);
            };
            let days = if days == "forever" {
                Value::Null
            } else {
                let count = values::decimal(days, false).map_err(|_| {
                    input("Expected a positive canonical safe-integer day count or forever.")
                })?;
                values::time(count)
                    .map_err(|_| input("Day count exceeds the safe-integer bound."))?;
                json!(count)
            };
            ("retention.set", json!({"pageId":id,"days":days}), None)
        }
        "unarchive" => ("page.unarchive", json!({"pageId":id}), None),
        "archive" => ("page.archive", json!({"pageId":id}), None),
        "delete" => (
            "page.delete",
            json!({"pageId":id}),
            confirm(
                format!(
                    "Deleting page {page_id} is permanent; copied text and earlier public history can't be recalled."
                ),
                "delete",
            ),
        ),
        _ => return Err(input("Unsupported management command.")),
    }))
}
#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Acknowledgment {
    operation_id: String,
    membership_head: AcknowledgedHead,
    #[serde(default)]
    storage: Option<management::Storage>,
    #[serde(default)]
    storage_hint: Option<String>,
}
#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct AcknowledgedHead {
    revision: String,
    statement_hash: String,
}
/// The reader link grammar is owned by the colab-v1 contract. The path is relative to the
/// Remote door address, like `page create`'s `path`; everything secret is in the fragment.
fn reader_path(key: &Keyring, page: &str, link: &Value, head: &AcknowledgedHead) -> String {
    format!(
        "/read/{}#v=1&space={}&page={page}&link={}&rev={}&st={}&seed={}&root={}&role={}",
        link["linkId"].as_str().unwrap_or_default(),
        key.space_id,
        link["linkId"].as_str().unwrap_or_default(),
        head.revision,
        head.statement_hash,
        link["seed"].as_str().unwrap_or_default(),
        values::encode_binary(&key.owner_public()),
        link["role"].as_str().unwrap_or_default(),
    )
}
fn remaining(deadline: Instant) -> Result<Duration> {
    deadline.checked_duration_since(Instant::now()).filter(|d|!d.is_zero()).ok_or_else(||fail("COLAB_OUTCOME_UNKNOWN","Management IPC deadline expired; effects may have committed. Inspect state before an exact retry."))
}
fn ready(socket: &UnixStream, flags: nix::poll::PollFlags, deadline: Instant) -> Result<()> {
    loop {
        let ms = u16::try_from(remaining(deadline)?.as_millis())
            .unwrap_or(u16::MAX)
            .max(1);
        let mut fds = [nix::poll::PollFd::new(socket.as_fd(), flags)];
        match nix::poll::poll(&mut fds, ms) {
            Ok(0) => return Err(input("IPC deadline exceeded.")),
            Ok(_) => return Ok(()),
            Err(nix::errno::Errno::EINTR) => continue,
            Err(e) => return Err(e.into()),
        }
    }
}
fn ipc(layout: &Layout, body: &[u8]) -> Result<Vec<u8>> {
    ipc_post(
        layout,
        management::LOCAL_PATH,
        body,
        crate::IPC_RESPONSE_BYTES,
    )
}
fn ipc_post(layout: &Layout, route: &str, body: &[u8], response_limit: usize) -> Result<Vec<u8>> {
    let path = layout.directory.join(tmt_colab::socket::SOCKET);
    let m = std::fs::symlink_metadata(&path)?;
    if !m.file_type().is_socket()
        || m.uid() != nix::unistd::Uid::effective().as_raw()
        || m.mode() & 0o777 != 0o600
    {
        return Err(StateFault::UnsafeFile.into());
    }
    // The exchange deadline begins after this blocking local-path connect.
    // A full listener backlog can stall connect if serve stops accepting; that
    // failure needs diagnosis, never a fallback to an independent offline writer.
    let mut socket = UnixStream::connect(path)?;
    let deadline = Instant::now() + Duration::from_secs(4);
    let header = format!(
        "POST {route} HTTP/1.1\r\nHost: localhost\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
        body.len()
    );
    socket.set_nonblocking(true)?;
    // After the first write, any transport failure is potentially committed.
    let exchange = (|| -> Result<Vec<u8>> {
        for mut bytes in [header.as_bytes(), body] {
            while !bytes.is_empty() {
                ready(&socket, nix::poll::PollFlags::POLLOUT, deadline)?;
                match socket.write(bytes) {
                    Ok(0) => return Err(input("IPC write stopped.")),
                    Ok(n) => bytes = &bytes[n..],
                    Err(e) if matches!(e.kind(), std::io::ErrorKind::WouldBlock | std::io::ErrorKind::Interrupted) => continue,
                    Err(e) => return Err(e.into()),
                }
            }
        }
        socket.shutdown(std::net::Shutdown::Write)?;
        let mut response = Vec::new();
        loop {
            ready(&socket, nix::poll::PollFlags::POLLIN, deadline)?;
            let mut buffer = [0;4096];
            match socket.read(&mut buffer) {
                Ok(0) => break,
                Ok(n) => response.extend_from_slice(&buffer[..n]),
                Err(e) if matches!(e.kind(), std::io::ErrorKind::WouldBlock | std::io::ErrorKind::Interrupted) => continue,
                Err(e) => return Err(e.into()),
            }
            if response.len() > response_limit { return Err(input("IPC response exceeds its bound.")); }
        }
        Ok(response)
    })().map_err(|cause| fail("COLAB_OUTCOME_UNKNOWN", &format!("Management IPC interrupted ({cause}); effects may have committed. Inspect state before retrying the same ID, revision and selections.")))?;
    let mut headers = [httparse::EMPTY_HEADER; 32];
    let mut parsed = httparse::Response::new(&mut headers);
    let offset = match parsed.parse(&exchange) {
        Ok(httparse::Status::Complete(n)) => n,
        _ => {
            return Err(fail(
                "COLAB_OUTCOME_UNKNOWN",
                "Invalid management IPC response; effects may have committed.",
            ));
        }
    };
    let length = parsed
        .headers
        .iter()
        .find(|h| h.name.eq_ignore_ascii_case("Content-Length"))
        .and_then(|h| std::str::from_utf8(h.value).ok())
        .and_then(|v| v.parse::<usize>().ok());
    if length != Some(exchange.len() - offset) {
        return Err(fail(
            "COLAB_OUTCOME_UNKNOWN",
            "Incomplete management IPC response; effects may have committed.",
        ));
    }
    if parsed.code != Some(200) {
        // The management socket's error body is the exact textual Code, not JSON.
        let code = match &exchange[offset..] {
            b"INVALID" => management::Code::Invalid,
            b"DENIED" => management::Code::Denied,
            b"EXPIRED" => management::Code::Expired,
            b"CONFLICT" => management::Code::Conflict,
            b"STALE_HEAD" => management::Code::StaleHead,
            b"PROJECT_PREFIX_ISSUED" => management::Code::PrefixIssued,
            b"TEMPLATE_CHANGED" => management::Code::TemplateChanged,
            b"CAPACITY" => management::Code::Capacity,
            b"UNAVAILABLE" => management::Code::Unavailable,
            _ => {
                return Err(fail(
                    "COLAB_OUTCOME_UNKNOWN",
                    "Unrecognized management reply.",
                ));
            }
        };
        if parsed.code != Some(management::status(code)) {
            return Err(fail(
                "COLAB_OUTCOME_UNKNOWN",
                "Mismatched management reply status.",
            ));
        }
        return Err(management_error(code.text()));
    }
    Ok(exchange[offset..].to_vec())
}
const WORK_HOME_IPC_RESPONSE_BYTES: usize =
    tmt_colab::limits::DISCOVERY_BYTES + crate::IPC_RESPONSE_BYTES;

fn work_home_summaries(root: &Path, layout: &Layout, catalog: &mut Value) -> Result<()> {
    let bytes = match layout.serve_lock() {
        Ok(_lock) => {
            let program = std::env::current_exe()?;
            let source = tmt_colab::page::save::open_source(
                root,
                tmt_colab::decoder::Config::new(program.clone()),
            )?;
            Registration::offline_pages(source, program)?
        }
        Err(error) if error.downcast_ref::<StateFault>() == Some(&StateFault::AlreadyServing) => {
            ipc_post(
                layout,
                tmt_colab::registration::ipc::PAGE_LIST_PATH,
                &[],
                WORK_HOME_IPC_RESPONSE_BYTES,
            )?
        }
        Err(error) => return Err(error),
    };
    let mut projected: Value = serde_json::from_slice(&bytes)?;
    let revision = catalog["membershipHead"]["revision"]
        .as_str()
        .unwrap_or("0");
    if projected["revision"] != revision || projected["spaceId"] != catalog["spaceId"] {
        return Err(management_error("STALE_HEAD"));
    }
    for field in ["projectOrders", "projectOrdersOmitted"] {
        if let Some(value) = projected.get_mut(field) {
            catalog[field] = value.take();
        }
    }
    let mut summaries: std::collections::BTreeMap<_, _> = projected["pages"]
        .as_array()
        .ok_or_else(|| input("Invalid owner page list."))?
        .iter()
        .filter_map(|page| Some((page["pageId"].as_str()?, page.get("summary")?)))
        .collect();
    for page in catalog["pages"].as_array_mut().into_iter().flatten() {
        if let Some(summary) = page["pageId"].as_str().and_then(|id| summaries.remove(id)) {
            page["summary"] = summary.clone();
        }
    }
    Ok(())
}
fn management_error(code: &str) -> Box<dyn std::error::Error + Send + Sync> {
    if code == "TEMPLATE_CHANGED" {
        return tmt_colab::template_catalog::changed();
    }
    let (code, message) = match code {
        "INVALID" => ("COLAB_INVALID", "Management selections are invalid."),
        "DENIED" => ("COLAB_DENIED", "Management request denied."),
        "EXPIRED" => ("COLAB_EXPIRED", "Management request expired."),
        "CONFLICT" => (
            "COLAB_CONFLICT",
            "Operation ID conflicts with previously committed selections.",
        ),
        "PROJECT_PREFIX_ISSUED" => (
            "COLAB_PROJECT_PREFIX_ISSUED",
            "This prefix is fixed because a work number has been issued.",
        ),
        "STALE_HEAD" => (
            "COLAB_STALE_HEAD",
            "Owner state changed; review it before creating a new operation.",
        ),
        "CAPACITY" => (
            "COLAB_CAPACITY",
            "Management capacity exceeded; nothing is silently truncated.",
        ),
        _ => ("COLAB_UNAVAILABLE", "Management operation is unavailable."),
    };
    fail(code, message)
}
fn offline(
    layout: &Layout,
    store: Store,
    key: Keyring,
    space: &str,
    body: &[u8],
) -> Result<Vec<u8>> {
    let program = std::env::current_exe()?;
    let root = layout
        .directory
        .parent()
        .ok_or_else(|| input("Missing Colab data root."))?
        .to_path_buf();
    let open: tmt_colab::page::save::SourceOpener = std::sync::Arc::new(move || {
        tmt_colab::page::save::open_source(&root, tmt_colab::decoder::Config::new(program.clone()))
    });
    // An agent page's local creation (#7522) admits its agent, team and parent from a snapshot.
    let mut service = Registration::new(store, key, std::env::current_exe()?)?
        .with_order_source(open.clone())
        .with_save_source(open);
    let now = u64::try_from(SystemTime::now().duration_since(UNIX_EPOCH)?.as_millis())?;
    let result =
        management::local(&mut service, space, body, now).map_err(|c| management_error(c.text()));
    let closed = service.close();
    // The service call may have committed before close failed.
    let bytes = result?.body;
    closed.map_err(|_| {
        fail(
            "COLAB_OUTCOME_UNKNOWN",
            "State close failed after management; inspect state before retrying.",
        )
    })?;
    Ok(bytes)
}
pub(crate) fn mutate(layout: &Layout, space: &str, body: &[u8]) -> Result<Vec<u8>> {
    mutate_with_limit(layout, space, body, crate::IPC_RESPONSE_BYTES)
}

pub(crate) fn mutate_with_limit(
    layout: &Layout,
    space: &str,
    body: &[u8],
    response_limit: usize,
) -> Result<Vec<u8>> {
    match layout.serve_lock() {
        Ok(_lock) => {
            let key = Keyring::read(layout)?;
            let store = Store::open(layout)?;
            offline(layout, store, key, space, body)
        }
        Err(e) if e.downcast_ref::<StateFault>() == Some(&StateFault::AlreadyServing) => {
            ipc_post(layout, management::LOCAL_PATH, body, response_limit)
        }
        Err(e) => Err(e),
    }
}
/// Creation is the only CLI command that initializes missing local state.
pub fn create_page(
    root: &Path,
    args: &ArgMatches,
    source: String,
    page_layout: &tmt_colab::decoder::PageLayout,
    checks: &[page_check::Finding],
    hints: &[page_check::Hint],
    metadata: crate::cli_metadata::CreateMetadata,
) -> Result<()> {
    create_page_kind(
        root,
        args,
        source,
        CreateKind::Page {
            layout: page_layout,
            metadata,
        },
        checks,
        hints,
    )
}
pub fn create_dashboard(root: &Path, args: &ArgMatches) -> Result<()> {
    create_page_kind(root, args, String::new(), CreateKind::Dashboard, &[], &[])
}
/// `page create --structured`: a page of blocks, empty until `tmt colab block` fills it.
pub fn create_blocks_page(root: &Path, args: &ArgMatches) -> Result<()> {
    create_page_kind(root, args, String::new(), CreateKind::Blocks, &[], &[])
}
/// A page committed through ordinary creation, and what was observed of the machine while it was.
pub(crate) struct Created {
    pub page_id: String,
    /// The creation result: space, page, title, path, operation and membership head.
    pub result: Value,
    pub observation: crate::door::CreationObservation,
}
/// Commit one new page, the effect of `page create`, without opening or printing anything.
pub(crate) fn commit_creation(
    root: &Path,
    title: &str,
    source: String,
    page_layout: Option<&tmt_colab::decoder::PageLayout>,
    shell: bool,
) -> Result<Created> {
    commit_creation_with(root, title, source, page_layout, shell, false, (None, None))
}
/// A new empty blocks page for a sub-page create, without opening or printing it.
pub(crate) fn commit_blocks_creation(root: &Path, title: &str) -> Result<Created> {
    commit_creation_with(root, title, String::new(), None, false, true, (None, None))
}
fn commit_creation_with(
    root: &Path,
    title: &str,
    source: String,
    page_layout: Option<&tmt_colab::decoder::PageLayout>,
    shell: bool,
    blocks: bool,
    context: (Option<crate::cli_metadata::CreateMetadata>, Option<&str>),
) -> Result<Created> {
    let (metadata, project) = context;
    if title.is_empty() {
        return Err(input("Page title cannot be empty."));
    }
    if title.len() > tmt_colab::decoder::BASELINE_TITLE_BYTES {
        return Err(management_error("CAPACITY"));
    }
    let (caller, selected, template, template_page) = match metadata {
        Some(metadata) => (
            metadata.caller,
            metadata.selected,
            metadata.template,
            metadata.template_page,
        ),
        None => {
            let caller = crate::core::caller_snapshot();
            let selected = if shell || blocks {
                None
            } else {
                crate::cli_metadata::default_creator(caller.as_ref())
            };
            (caller, selected, None, None)
        }
    };
    let observation = crate::door::creation_observation();
    let machine = observation.machine_id.clone();
    let creation_recipient = caller.as_ref().and_then(|caller| {
        Some(tmt_colab::decoder::CreationRecipient {
            machine_id: machine?,
            agent_id: caller.agent_id.clone()?,
        })
    });
    let publisher_agent = caller.map(|caller| caller.name);
    let operation_id = fresh_id()?;
    let page_id = fresh_id()?;
    let layout = Layout::open(root)?;
    let correlation = json!({"operationId":operation_id,"pageId":page_id});
    let mut payload = json!({"pageId":page_id,"title":title,"source":source});
    if let Some(project) = project {
        if shell || !tmt_colab::projects::valid(project) {
            return Err(input("Invalid project name."));
        }
        payload["project"] = json!(project);
    }
    if let Some(selected) = &selected {
        let mut creator = json!({"agent":selected.agent});
        if let Some(machine) = &observation.machine_id {
            creator["machineId"] = json!(machine);
        }
        payload["creator"] = creator;
    }
    if let Some(template) = &template {
        payload["template"] = json!(template);
    }
    if let Some(template_page) = &template_page {
        payload["templatePage"] = json!(template_page);
    }
    if shell || blocks {
        payload["pageType"] = json!(if shell { "shell" } else { "blocks" });
    }
    if let Some(layout) = page_layout {
        payload["layout"] = serde_json::to_value(layout)?;
    }
    if let Some(agent) = publisher_agent {
        payload["publisherAgent"] = json!(agent);
    }
    if let Some(recipient) = creation_recipient {
        payload["creationRecipient"] = serde_json::to_value(recipient)?;
    }
    let request = |key: &Keyring, store: &Store| -> Result<Vec<u8>> {
        let revision = store
            .owner_head(&key.space_id, &key.owner_public())?
            .map_or(0, |h| h.revision)
            .to_string();
        Ok(serde_json::to_vec(
            &json!({"space":key.space_id,"page":page_id,
            "expectedRevision":revision,"operationId":operation_id,"operation":"page.create",
            "payload":values::encode_binary(&serde_json::to_vec(&payload)?)}),
        )?)
    };
    let mut result = (|| -> Result<Value> {
        let (space, bytes) = match layout.serve_lock() {
            Ok(_lock) => {
                let key = Keyring::open(&layout)?;
                let store = Store::open(&layout)?;
                let body = request(&key, &store)?;
                let space = key.space_id.clone();
                let bytes = offline(&layout, store, key, &space, &body)?;
                (space, bytes)
            }
            Err(error) if error.downcast_ref::<StateFault>() == Some(&StateFault::AlreadyServing) => {
                let key = Keyring::read(&layout)?;
                let store = Store::read(&layout)?;
                store.require_current_schema()?;
                let body = request(&key, &store)?;
                store.close()?;
                (key.space_id.clone(), ipc(&layout, &body)?)
            }
            Err(error) => return Err(error),
        };
        let ack: Acknowledgment = serde_json::from_slice(&bytes)
            .map_err(|_| fail("COLAB_OUTCOME_UNKNOWN", "Invalid creation acknowledgment; inspect pages before retrying."))?;
        if ack.operation_id != operation_id
            || values::decimal(&ack.membership_head.revision, false).is_err()
            || values::binary(&ack.membership_head.statement_hash, 32).map_or(true, |hash| hash.len() != 32) {
            return Err(fail("COLAB_OUTCOME_UNKNOWN", "Mismatched creation acknowledgment; inspect pages before retrying."));
        }
        Ok(json!({"spaceId":space,"pageId":page_id,"title":title,
            "path":format!("x/colab/#space={space}&path=%2Fpages%2F{page_id}"),
            "operationId":operation_id,"membershipHead":{
                "revision":ack.membership_head.revision,"statementHash":ack.membership_head.statement_hash
            }}))
    })().map_err(|error| {
        Box::new(ManagementFault {
            code:crate::error_code(error.as_ref()),message:error.to_string(),correlation:correlation.clone(),source:Some(error),
        }) as Box<dyn std::error::Error + Send + Sync>
    })?;
    if let Some(selected) = selected {
        result["identityVerified"] = json!(!selected.unverified);
    }
    Ok(Created {
        page_id,
        result,
        observation,
    })
}
enum CreateKind<'a> {
    Page {
        layout: &'a tmt_colab::decoder::PageLayout,
        metadata: crate::cli_metadata::CreateMetadata,
    },
    Dashboard,
    Blocks,
}
fn create_page_kind(
    root: &Path,
    args: &ArgMatches,
    source: String,
    kind: CreateKind<'_>,
    checks: &[page_check::Finding],
    hints: &[page_check::Hint],
) -> Result<()> {
    let (page_layout, shell, blocks, metadata) = match kind {
        CreateKind::Page { layout, metadata } => (Some(layout), false, false, Some(metadata)),
        CreateKind::Dashboard => (None, true, false, None),
        CreateKind::Blocks => (None, false, true, None),
    };
    // The receipt names the template the page started from, as resolved: a name typed as an ID, or
    // the space default, is the template's name.
    let template = metadata.as_ref().and_then(|m| m.template.clone());
    let template_default = metadata.as_ref().is_some_and(|m| m.template_default);
    let title = text(args, "title");
    let mut read = if blocks {
        vec!["tmt colab skill blocks".to_owned()]
    } else {
        crate::cli_layout::read_first(shell, page_layout, &source)
    };
    // A page from a template starts by reading the template's rules.
    if let Some(name) = &template {
        read.insert(0, format!("tmt colab template show {name}"));
    }
    let Created {
        page_id,
        result,
        observation,
    } = commit_creation_with(
        root,
        title,
        source,
        page_layout,
        shell,
        blocks,
        (
            metadata,
            args.try_get_one::<String>("project")
                .ok()
                .flatten()
                .map(String::as_str),
        ),
    )?;
    // The effect is already committed. A catalog-read failure must not turn it into a failed create;
    // the full UUID alias remains safe when uniqueness cannot be observed.
    let ids = (|| -> Result<Vec<String>> {
        let layout = Layout::existing(root)?.ok_or_else(|| input("Missing local space."))?;
        let key = Keyring::read(&layout)?;
        let store = Store::read(&layout)?;
        Ok(catalog_ids(&inspection::catalog(&store, &key)?))
    })()
    .unwrap_or_default();
    let mut result = result;
    let relative = result["path"]
        .as_str()
        .ok_or_else(|| input("Missing created page path."))?
        .to_owned();
    let reach = crate::reach::Reach::from_creation(observation).with_pages(&ids);
    result["opened"] = json!(false);
    // The page opens in the browser unless the setting, a flag or the environment says not to.
    let mut shown = reach.text(&relative);
    let mut warnings = Vec::new();
    if !shell && let Some(link) = reach.short_link(&relative) {
        // The page is committed: unreadable settings are the defaults, never a failed command.
        let settings = tmt_colab::settings::read_or_default(root);
        let outcome =
            crate::open::open_created_link(&link, crate::open::flag(args), settings.open());
        result["opened"] = json!(matches!(outcome, crate::open::Outcome::Opened));
        let (text, failed) = crate::open::describe(&outcome, &link);
        shown = text;
        warnings.extend(failed);
        if settings.malformed {
            warnings.push(tmt_colab::settings::UNREADABLE.to_owned());
        }
    }
    if let Some(layout) = page_layout
        && let Some(fields) = crate::cli_layout::json_fields(layout).as_object()
    {
        result
            .as_object_mut()
            .expect("creation result")
            .extend(fields.clone());
    }
    result["read"] = json!(read);
    let template = template.as_ref();
    if let Some(name) = template {
        result["template"] = json!(name);
        if template_default {
            result["templateDefault"] = json!(true);
        }
    }
    if args.get_flag("json") {
        reach.annotate(&mut result, &relative);
        result["warnings"] = crate::cli_page_check::warnings_json(checks);
        result["hints"] = crate::cli_page_check::hints_json(hints);
        return output(&result, true);
    }
    let mut out = tmt_cli_style::stream::stdout(false);
    let terminal = out.terminal();
    let mut rows = vec![
        ("page", page_id),
        ("title", title.to_owned()),
        ("open", shown),
    ];
    if let Some(name) = template {
        rows.push((
            "template",
            if template_default {
                format!("{name} (space default)")
            } else {
                name.clone()
            },
        ));
    }
    if let Some(layout) = page_layout {
        rows.push(("layout", crate::cli_layout::describe(layout)));
        if let Some(reason) = &layout.reason {
            rows.push(("reason", tmt_cli_style::table::escape(reason)));
        }
    }
    rows.push(("read first", read.join(" · ")));
    rows.extend(reach.step().map(|step| ("pair", step.to_owned())));
    tmt_cli_style::detail::write(&mut out, terminal, "PAGE CREATED", &rows)?;
    for what in &warnings {
        let mut err = tmt_cli_style::stream::stderr();
        let terminal = err.terminal();
        tmt_cli_style::message::warning(&mut err, terminal, what, None)?;
    }
    crate::cli_page_check::print_warnings(checks)?;
    crate::cli_page_check::print_hints(hints)?;
    Ok(())
}
/// Names a page's title, or, when that page cannot be opened, records why on that page alone so
/// the other pages stay listed and shown (#1627).
fn title_or_error(store: &Store, key: &Keyring, page: &mut Value) -> Result<()> {
    if let Err(error) = inspection::title(store, key, page, std::env::current_exe()?) {
        page["layout"] = Value::Null;
        title_error(page, error.as_ref());
    }
    Ok(())
}
fn title_error(page: &mut Value, error: &(dyn std::error::Error + Send + Sync + 'static)) {
    page["title"] = Value::Null;
    page["error"] = json!({
        "code": crate::error_code(error),
        "message": error.to_string(),
    });
    if let Some(warnings) = page["warnings"].as_array_mut() {
        warnings.push(json!("page-unavailable"));
    }
}
/// Compare what was authorized, excluding the new capability material generated for an intent.
fn confirmation_scope(
    operation: &'static str,
    payload: &Value,
    confirmation: &Option<Confirmation>,
) -> (&'static str, Value, Option<Confirmation>) {
    let mut scope = payload.clone();
    let capability = match operation {
        "link.add" => Some(&mut scope),
        "link.remove" => scope.get_mut("replacement").filter(|v| !v.is_null()),
        _ => None,
    };
    if let Some(Value::Object(capability)) = capability {
        capability.remove("seed");
        capability.remove("linkId");
    }
    (operation, scope, confirmation.clone())
}

/// Diagnostics and manual progress use the same freshly scanned graph.
fn attach_hierarchy_warnings(graph: &tmt_colab::work_links::Graph<'_>, page: &mut Value) {
    let id = page["pageId"].as_str().unwrap_or_default();
    let warnings = graph.warnings(id);
    if let Some(shown) = page["warnings"].as_array_mut() {
        shown.extend(warnings.into_iter().map(|warning| json!(warning)));
    }
    attach_migration_warning(graph, page);
}
/// A page whose task-era work the serve has not migrated yet says so; the serve tries again at
/// its next open and names why in its own log (#5825).
fn attach_migration_warning(graph: &tmt_colab::work_links::Graph<'_>, page: &mut Value) {
    let id = page["pageId"].as_str().unwrap_or_default();
    if graph.legacy(id)
        && let Some(shown) = page["warnings"].as_array_mut()
    {
        shown.push(json!("work-not-migrated"));
    }
}

pub fn run(command: &str, args: &ArgMatches, root: &Path, json_output: bool) -> Result<()> {
    let include_work = command == "ls" && json_output && args.get_flag("work");
    let result = run_once(command, args, root, json_output, include_work);
    if include_work
        && result.as_ref().err().is_some_and(|error| {
            error
                .downcast_ref::<ManagementFault>()
                .is_some_and(|fault| fault.code == "COLAB_STALE_HEAD")
        })
    {
        return run_once(command, args, root, json_output, include_work);
    }
    result
}

pub(crate) fn is_work_reference(value: &str) -> bool {
    value.starts_with("tmt/")
        || value.split_once('-').is_some_and(|(prefix, suffix)| {
            (1..=6).contains(&prefix.len())
                && prefix.bytes().all(|b| b.is_ascii_alphabetic())
                && suffix.as_bytes().first().is_some_and(u8::is_ascii_digit)
        })
}

fn parse_work_reference(value: &str) -> Result<(&str, i64)> {
    let invalid = || {
        fail(
            "COLAB_WORK_REFERENCE_INVALID",
            "Use an exact Colab work number such as COLAB-119 or tmt/colab/COLAB-119.",
        )
    };
    let value = value.strip_prefix("tmt/colab/").unwrap_or(value);
    let (prefix, digits) = value.split_once('-').ok_or_else(invalid)?;
    if !(1..=6).contains(&prefix.len())
        || !prefix.bytes().all(|b| b.is_ascii_uppercase())
        || digits.starts_with('0')
        || !digits.bytes().all(|b| b.is_ascii_digit())
    {
        return Err(invalid());
    }
    let number = digits.parse::<i64>().map_err(|_| invalid())?;
    Ok((prefix, number))
}

fn unavailable_work_item() -> Box<dyn std::error::Error + Send + Sync> {
    fail(
        "COLAB_WORK_ITEM_UNAVAILABLE",
        "This work number was issued, but its page or to-do is no longer available to read.",
    )
}

fn run_once(
    command: &str,
    args: &ArgMatches,
    root: &Path,
    json_output: bool,
    include_work: bool,
) -> Result<()> {
    let work_reference = (command == "show")
        .then(|| text(args, "page"))
        .filter(|operand| is_work_reference(operand))
        .map(parse_work_reference)
        .transpose()?;
    let missing = || {
        if work_reference.is_some() {
            fail(
                "COLAB_WORK_ITEM_NOT_FOUND",
                "No local owner space holds this work number.",
            )
        } else {
            fail("COLAB_PAGE_NOT_FOUND", "Local page is not available.")
        }
    };
    let layout = Layout::existing(root)?;
    let Some(layout) = layout else {
        if command == "ls" {
            return output(
                &json!({"spaceId":null,"membershipHead":null,"pages":[]}),
                json_output,
            );
        }
        return Err(missing());
    };
    let exists = |name: &str| -> Result<bool> {
        match std::fs::symlink_metadata(layout.directory.join(name)) {
            Ok(_) => Ok(true),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(false),
            Err(e) => Err(e.into()),
        }
    };
    if !exists("owner.key")? || !exists("space.db")? {
        if command == "ls" {
            return output(
                &json!({"spaceId":null,"membershipHead":null,"pages":[]}),
                json_output,
            );
        }
        return Err(missing());
    }
    let key = Keyring::read(&layout)?;
    let store = Store::read(&layout)?;
    store.require_current_schema()?;
    if command == "ls" && args.get_flag("deleted") {
        let mut deleted = inspection::deleted(&store, &key)?;
        deleted["spaceId"] = json!(key.space_id);
        return output(&deleted, json_output);
    }
    let space_expiry = tmt_colab::settings::read_or_default(root).page_expiry();
    let mut catalog = inspection::catalog_for(&store, &key, space_expiry)?;
    // Taken before `ls` drops archived rows: an archived sub-page is never counted (#5867).
    let archived = inspection::catalog_archived_ids(&catalog);
    let ids = catalog_ids(&catalog);
    if command == "open" {
        let id = args
            .get_one::<String>("page")
            .map(|operand| resolve_catalog_page(&store, &key, &catalog, operand, false))
            .transpose()?;
        let block = args.get_one::<String>("block").map(String::as_str);
        if let (Some(page), Some(block)) = (id.as_deref(), block) {
            let mut decoder = tmt_colab::decoder::Decoder::new(std::env::current_exe()?)?;
            let read = tmt_colab::page::read_blocks(&store, &key, page, &mut decoder).map_err(
                |error| {
                    if error.downcast_ref::<tmt_colab::page::Fault>()
                        == Some(&tmt_colab::page::Fault::NotStructured)
                    {
                        return fail(
                            "COLAB_NOT_STRUCTURED",
                            "Only pages of blocks have block anchors. HTML section IDs are outline positions. Open the page without --block.",
                        );
                    }
                    error
                },
            )?;
            if !crate::cli_block::linkable_block(&read.blocks, block) {
                return Err(fail(
                    "COLAB_BLOCK_NOT_FOUND",
                    "No live block with that ID can be opened on this page. List the page's block IDs with tmt colab block ls PAGE --json.",
                ));
            }
        }
        // With no page, the root address opens Work. The browser handoff uses verified catalog
        // and link facts; it never starts
        // a service, pairs a browser or mutates a page.
        let path = match &id {
            Some(id) => crate::reach::Reach::path(&key.space_id, id),
            None => format!("x/colab/#space={}", key.space_id),
        };
        let reach = crate::reach::Reach::gather()
            .with_pages(&ids)
            .with_block(block);
        let running = layout.running()?;
        let mut facts =
            json!({"spaceId":key.space_id,"pageId":id,"running":running,"opened":false});
        reach.annotate(&mut facts, &path);
        if !running {
            facts["next"]
                .as_array_mut()
                .expect("annotated next steps")
                .push(json!("tmt colab serve"));
        }
        if json_output {
            return output(&facts, true);
        }
        let mut shown = reach.text(&path);
        let mut warning = None;
        if running && let Some(link) = reach.short_link(&path).or_else(|| reach.link(&path)) {
            let agent = std::env::var_os("TMT_AGENT").is_some_and(|value| !value.is_empty());
            let flag = crate::open::explicit_flag(args, agent);
            let outcome = crate::open::open_link(&link, flag, true, false);
            (shown, warning) = crate::open::describe(&outcome, &link);
        }
        let mut rows = vec![("open", shown)];
        rows.extend(id.map(|id| ("page", id)));
        rows.extend(reach.step().map(|step| ("pair", step.to_owned())));
        if !running {
            rows.push(("next", "tmt colab serve".to_owned()));
        }
        let mut out = tmt_cli_style::stream::stdout(false);
        let terminal = out.terminal();
        tmt_cli_style::detail::write(&mut out, terminal, "OPEN COLAB", &rows)?;
        if let Some(what) = warning {
            let mut err = tmt_cli_style::stream::stderr();
            let terminal = err.terminal();
            tmt_cli_style::message::warning(&mut err, terminal, &what, None)?;
        }
        return Ok(());
    }
    if command == "ls" {
        let project = args.get_one::<String>("project");
        if let Some(project) = project
            && !catalog["projects"]
                .as_array()
                .is_some_and(|all| all.iter().any(|name| name == project.as_str()))
        {
            return Err(crate::cli_projects::not_found(project));
        }
        let pages = catalog["pages"]
            .as_array_mut()
            .ok_or_else(|| input("Invalid local page catalog."))?;
        pages.retain(|p| args.get_flag("archived") || p["archived"] != true);
        if args.get_flag("expiring") {
            let now_ms = u64::try_from(SystemTime::now().duration_since(UNIX_EPOCH)?.as_millis())
                .map_err(|_| input("Local clock is beyond the supported range."))?;
            pages.retain(|p| {
                p["archiveAtMs"]
                    .as_u64()
                    .is_some_and(|at| at <= now_ms.saturating_add(7 * DAY_MS))
            });
        }
        if let Some(project) = project {
            pages.retain(|p| {
                p["projects"]
                    .as_array()
                    .is_some_and(|held| held.iter().any(|name| name == project.as_str()))
            });
        }
        let mut titles = inspection::ListTitles::new(&layout, &store, &key)?;
        let program = std::env::current_exe()?;
        for page in pages {
            if let Err(error) = titles.attach(page, program.clone()) {
                title_error(page, error.as_ref());
            }
        }
        if catalog["membershipHead"] != inspection::catalog(&store, &key)?["membershipHead"] {
            return Err(management_error("STALE_HEAD"));
        }
        // Work is an optional derived display: ls reads only current entries, never folds for it.
        let listed: Vec<String> = catalog["pages"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(|page| page["pageId"].as_str().map(str::to_owned))
            .collect();
        if let Ok(found) = tmt_colab::work_index::cached(&layout, &store, &key, &listed) {
            // A page with sub-pages shows its stage and progress; a sub-page names its parent, so
            // the list says it is part of another page's work.
            let graph = tmt_colab::work_links::Graph(&found);
            let parents = graph.parents();
            for page in catalog["pages"].as_array_mut().into_iter().flatten() {
                let id = page["pageId"].as_str().unwrap_or_default().to_owned();
                // The CLI has no fold cache: it counts sub-pages by their manual state.
                if let Some(work) = graph.row(&id, &archived, &|_| None) {
                    page["work"] = work;
                }
                if let Some((parent, index)) = parents.get(&id) {
                    page["parent"] = json!({"page":parent,"index":index});
                }
                attach_migration_warning(&graph, page);
            }
        }
        let state_found = state_index(&layout, &store, &key, &ids).unwrap_or_default();
        let state_graph = tmt_colab::work_links::Graph(&state_found);
        let status_fingerprints = store.work_status_fingerprints(&key).unwrap_or_default();
        for page in catalog["pages"].as_array_mut().into_iter().flatten() {
            attach_state_progress(page, &state_graph, &archived);
            attach_computed_status(page, &store, &key, Some(&status_fingerprints));
            page.as_object_mut()
                .expect("page catalog row")
                .remove("progress");
        }
        if let Some(state) = args.get_one::<String>("state") {
            let rows = catalog["pages"].as_array_mut().expect("page catalog");
            let unavailable: Vec<_> = rows
                .iter()
                .filter(|page| page.get("stateError").is_some())
                .filter_map(|page| page["pageId"].as_str().map(str::to_owned))
                .collect();
            rows.retain(|page| page["state"] == *state);
            catalog["stateUnavailable"] = json!(unavailable);
        }
        // One door lookup for the whole listing; each page carries its own path and link.
        let reach = crate::reach::Reach::gather().with_pages(&ids);
        for page in catalog["pages"].as_array_mut().into_iter().flatten() {
            let path =
                crate::reach::Reach::path(&key.space_id, page["pageId"].as_str().unwrap_or(""));
            if json_output {
                reach.annotate_link(page, &path);
            } else {
                // Human-only: the text under each row, which JSON replaces with `path` and `link`.
                page["linkText"] = json!(reach.text(&path));
            }
        }
        let listed = catalog["pages"].as_array().is_some_and(|p| !p.is_empty());
        if json_output {
            if include_work {
                work_home_summaries(root, &layout, &mut catalog)?;
            }
            let mut facts = json!({});
            reach.annotate(&mut facts, "");
            catalog["paired"] = facts["paired"].take();
            catalog["next"] = facts["next"].take();
        } else if let (true, Some(step)) = (listed, reach.step()) {
            catalog["pairStep"] = json!(step);
        }
        return output(&catalog, json_output);
    }
    let mut page_args = args;
    while let Some((_, next)) = page_args.subcommand() {
        page_args = next;
    }
    // Deletion removes the visible catalog row, not its operation receipt. Only
    // an explicit frozen retry may reach the engine without a current page view.
    let delete_retry = command == "delete"
        && args.get_one::<String>("operation-id").is_some()
        && args.get_one::<String>("expected-revision").is_some();
    let item = work_reference
        .map(|(prefix, number)| {
            store.item_for_work_number(prefix, number)?.ok_or_else(|| {
                fail(
                    "COLAB_WORK_ITEM_NOT_FOUND",
                    "No numbered Colab work item matches this reference.",
                )
            })
        })
        .transpose()?;
    let (id, block) = match item.as_deref() {
        Some(item) => match item.split_once(':') {
            Some((page, block)) => (page.to_owned(), Some(block)),
            None => (item.to_owned(), None),
        },
        None => (
            resolve_catalog_page(
                &store,
                &key,
                &catalog,
                text(page_args, "page"),
                delete_retry,
            )?,
            None,
        ),
    };
    let selected_page = catalog["pages"]
        .as_array()
        .and_then(|rows| rows.iter().find(|p| p["pageId"] == id))
        .cloned();
    let (mut page, detail) = match selected_page {
        Some(page) => {
            if let Some(block) = block {
                let (prefix, number) = work_reference.expect("numbered to-do");
                if page["archived"] == true || values::generated_id(block).is_err() {
                    return Err(unavailable_work_item());
                }
                let mut decoder = tmt_colab::decoder::Decoder::new(std::env::current_exe()?)?;
                let read = tmt_colab::page::read_blocks(&store, &key, &id, &mut decoder)?;
                let todo = &read.blocks[block];
                if todo["type"] != "todo" || !crate::cli_block::linkable_block(&read.blocks, block)
                {
                    return Err(unavailable_work_item());
                }
                if catalog["membershipHead"] != inspection::catalog(&store, &key)?["membershipHead"]
                {
                    return Err(management_error("STALE_HEAD"));
                }
                let work_number = format!("{prefix}-{number}");
                let reach = crate::reach::Reach::gather()
                    .with_pages(&ids)
                    .with_block(Some(block));
                let path = crate::reach::Reach::path(&key.space_id, &id);
                if json_output {
                    let mut value = json!({
                        "kind": "todo", "workNumber": work_number, "pageId": id, "blockId": block,
                        "revision": read.revision, "block": todo,
                    });
                    reach.annotate(&mut value, &path);
                    return output(&value, true);
                }
                let mut out = tmt_cli_style::stream::stdout(false);
                let terminal = out.terminal();
                let rows = [
                    ("number", work_number),
                    (
                        "text",
                        todo["text"]["s"].as_str().unwrap_or_default().to_owned(),
                    ),
                    ("checked", (todo["props"]["checked"] == true).to_string()),
                    ("page", id),
                    ("block", block.to_owned()),
                    ("open", reach.text(&path)),
                ];
                tmt_cli_style::detail::write(&mut out, terminal, "TO-DO", &rows)?;
                return Ok(());
            }
            let detail = inspection::detail(&store, &key, &page)?;
            (page, detail)
        }
        None if item.is_some() => return Err(unavailable_work_item()),
        None if delete_retry => (
            json!({"pageId":id}),
            json!({"membershipHead":catalog["membershipHead"]}),
        ),
        None => return Err(fail("COLAB_PAGE_NOT_FOUND", "Local page is not available.")),
    };
    if catalog["membershipHead"] != detail["membershipHead"] {
        return Err(management_error("STALE_HEAD"));
    }
    if command == "show" {
        title_or_error(&store, &key, &mut page)?;
        let pages = inspection::all_page_ids(&store, &key)?;
        let found = state_index(&layout, &store, &key, &pages)?;
        let graph = tmt_colab::work_links::Graph(&found);
        attach_hierarchy_warnings(&graph, &mut page);
        attach_state_progress(&mut page, &graph, &archived);
        if json_output {
            let mut source = tmt_colab::page::save::open_source(
                root,
                tmt_colab::decoder::Config::new(std::env::current_exe()?),
            )?;
            let now = u64::try_from(SystemTime::now().duration_since(UNIX_EPOCH)?.as_millis())
                .map_err(|_| input("Local clock is beyond the supported range."))?;
            if let Ok(projection) = tmt_colab::summary::summarize_details(&mut source, &id)
                && let Some(progress) = tmt_colab::sections::progress(&projection.sections, now)
            {
                page["sectionProgress"] = json!(progress);
            }
        }
        attach_computed_status(&mut page, &store, &key, None);
        if catalog["membershipHead"] != inspection::catalog(&store, &key)?["membershipHead"] {
            return Err(management_error("STALE_HEAD"));
        }
        let mut detail = detail;
        let reach = crate::reach::Reach::gather().with_pages(&ids);
        let path = crate::reach::Reach::path(&key.space_id, &id);
        detail["page"] = page;
        if json_output {
            reach.annotate(&mut detail, &path);
            return output(&detail, true);
        }
        return output_with(&detail, false, &page_rows(&reach, &path));
    }
    let Some((mut operation, mut payload, confirmation)) =
        selection(command, args, &page, &detail)?
    else {
        if command == "retention" {
            return output(
                &json!({"membershipHead":detail["membershipHead"],"page":{
                "pageId":id,"retentionDays":page["retentionDays"],"lastUpdateAtMs":page["lastUpdateAtMs"],
                "lastActivityAtMs":page["lastActivityAtMs"],"archiveAfterDays":page["archiveAfterDays"],
                "archiveAtMs":page["archiveAtMs"],
                "expiresAtMs":page["expiresAtMs"],"warnings":page["warnings"]}}),
                json_output,
            );
        }
        return output(
            &json!({"pageId":id,"membershipHead":detail["membershipHead"],"links":detail["links"]}),
            json_output,
        );
    };
    if let Some(Confirmation {
        consequence,
        action,
    }) = confirmation.as_ref().filter(|_| !args.get_flag("yes"))
    {
        return Err(Box::new(ManagementFault {
            code: "COLAB_CONFIRMATION_REQUIRED",
            message: if command == "share"
                && (std::env::var_os("TMT_AGENT").is_some_and(|v| !v.is_empty())
                    || crate::core::caller_snapshot()
                        .is_some_and(|caller| caller.agent_id.is_some()))
            {
                let words = std::env::args()
                    .skip(1)
                    .map(|word| tmt_colab::repair::argument(&word))
                    .collect::<Vec<_>>()
                    .join(" ");
                format!(
                    "{consequence} Changing access is the person's action. Ask them to run this in their own terminal: tmt colab {words} --yes"
                )
            } else {
                format!("{consequence} Run again with --yes to {action}.")
            },
            correlation: json!({"pageId":id}),
            source: None,
        }));
    }
    let authorized_scope = confirmation_scope(operation, &payload, &confirmation);
    let frozen = args.get_one::<String>("operation-id").is_some()
        || args.get_one::<String>("expected-revision").is_some();
    let mut operation_id = args
        .get_one::<String>("operation-id")
        .map(|v| uuid(v))
        .transpose()?
        .map_or_else(fresh_id, Ok)?;
    let mut revision = args
        .get_one::<String>("expected-revision")
        .map(String::as_str)
        .unwrap_or_else(|| detail["membershipHead"]["revision"].as_str().unwrap_or("0"))
        .to_owned();
    values::decimal(&revision, false)
        .map_err(|_| input("Expected a positive canonical owner revision."))?;
    if command == "unarchive"
        && args.get_one::<String>("operation-id").is_none()
        && detail["membershipHead"]["revision"] == revision
        && page["archived"] == false
    {
        return output(
            &json!({"pageId":id,"membershipHead":detail["membershipHead"],"changed":false}),
            json_output,
        );
    }
    store.close()?;
    let mut rebuilt = false;
    // A delete names the TMT caller it ran as, the same source as a page's publisher agent, so the
    // owner can later see who deleted the page (#6739). A serve from before #6739 refuses a body
    // with `actor` (its local body is closed); this send relies on the schema gate: the store this
    // command already checked with `require_current_schema` is at the version that records deletes
    // (schema 29), which only a serve that accepts `actor` migrates to. A management test pins that.
    let actor = (operation == "page.delete")
        .then(crate::core::caller_snapshot)
        .flatten()
        .map(|caller| caller.name)
        .filter(|name| tmt_colab::decoder::valid_publisher_agent(name));
    let outcome = loop {
        let mut correlation =
            json!({"pageId":id,"operationId":operation_id,"expectedRevision":revision});
        let link_id = match operation {
            "link.add" => payload.get("linkId"),
            "link.remove" => payload["replacement"].get("linkId"),
            _ => None,
        };
        if let Some(id) = link_id {
            correlation["linkId"] = id.clone();
        }
        let mut request = json!({"space":key.space_id,"page":id,"expectedRevision":revision,
            "operationId":operation_id,"operation":operation,
            "payload":values::encode_binary(&serde_json::to_vec(&payload)?)});
        if let Some(name) = &actor {
            request["actor"] = json!(name);
        }
        let body = serde_json::to_vec(&request)?;
        let outcome = (|| -> Result<Value> {
        let bytes = mutate(&layout, &key.space_id, &body)?;
        let ack: Acknowledgment = serde_json::from_slice(&bytes).map_err(|_| fail(
            "COLAB_OUTCOME_UNKNOWN", "Invalid management acknowledgment; effects may have committed."))?;
        if ack.operation_id != operation_id
            || values::decimal(&ack.membership_head.revision, false).is_err()
            || values::binary(&ack.membership_head.statement_hash, 32).is_err()
            || values::binary(&ack.membership_head.statement_hash, 32)?.len()!=32 {
            return Err(fail("COLAB_OUTCOME_UNKNOWN", "Mismatched management acknowledgment; inspect state."));
        }
        let mut value = json!({"pageId":id,"operationId":ack.operation_id,
            "membershipHead":{"revision":ack.membership_head.revision,"statementHash":ack.membership_head.statement_hash}});
        value["expectedRevision"] = json!(revision);
        if operation == "page.unarchive" { value["changed"] = json!(true); }
        if operation == "page.delete" {
            value["storage"] = json!(ack.storage.unwrap_or(management::Storage::Unknown));
            if let Some(hint) = ack.storage_hint { value["storageHint"] = json!(hint); }
        }
        if let Some(id) = link_id { value["linkId"] = id.clone(); }
        // The one place a seed leaves the CLI: inside the reader link's fragment.
        let created = match operation {
            "link.add" => Some(&payload),
            "link.remove" => payload.get("replacement").filter(|r| !r.is_null()),
            _ => None,
        };
        if let Some(created) = created {
            value["readerPath"] = json!(reader_path(&key, &id, created, &ack.membership_head));
        }
        Ok(value)
    })()
    .map_err(|e| {
        if let Some(f) = e.downcast_ref::<ManagementFault>() {
            Box::new(ManagementFault {
                code: f.code,
                message: f.message.clone(),
                correlation: correlation.clone(),
                source: Some(e),
            }) as Box<dyn std::error::Error + Send + Sync>
        } else {
            Box::new(ManagementFault {
                code: crate::error_code(e.as_ref()),
                message: e.to_string(),
                correlation: correlation.clone(),
                source: Some(e),
            }) as Box<dyn std::error::Error + Send + Sync>
        }
    });
        match outcome {
            Ok(value) => break value,
            Err(error)
                if !frozen
                    && !rebuilt
                    && error
                        .downcast_ref::<ManagementFault>()
                        .is_some_and(|f| f.code == "COLAB_STALE_HEAD") =>
            {
                // Only a verified pre-effect refusal permits a new intent. Unknown outcomes
                // retain the original correlation and are never submitted again here.
                rebuilt = true;
                let fresh = Store::read(&layout)?;
                fresh.require_current_schema()?;
                let catalog = inspection::catalog_for(&fresh, &key, space_expiry)?;
                let target = resolve_catalog_page(&fresh, &key, &catalog, &id, false)?;
                let page = catalog["pages"]
                    .as_array()
                    .and_then(|rows| rows.iter().find(|p| p["pageId"] == target))
                    .ok_or_else(|| fail("COLAB_PAGE_NOT_FOUND", "Local page is not available."))?;
                let detail = inspection::detail(&fresh, &key, page)?;
                if catalog["membershipHead"] != detail["membershipHead"] {
                    return Err(management_error("STALE_HEAD"));
                }
                if command == "unarchive" && page["archived"] == false {
                    return output(
                        &json!({"pageId":id,"membershipHead":detail["membershipHead"],"changed":false}),
                        json_output,
                    );
                }
                let selected = selection(command, args, page, &detail)?
                    .ok_or_else(|| input("Management intent is no longer available."))?;
                if confirmation_scope(selected.0, &selected.1, &selected.2) != authorized_scope {
                    return Err(fail(
                        "COLAB_CONFIRMATION_CHANGED",
                        "Owner state changed the confirmed scope; review it and run a new command.",
                    ));
                }
                revision = detail["membershipHead"]["revision"]
                    .as_str()
                    .ok_or_else(|| input("Invalid owner revision."))?
                    .to_owned();
                values::decimal(&revision, false)
                    .map_err(|_| input("Expected a positive canonical owner revision."))?;
                fresh.close()?;
                operation = selected.0;
                payload = selected.1;
                operation_id = fresh_id()?;
            }
            Err(error) => return Err(error),
        }
    };
    // A deleted page that was the space's default template is no longer one: the default returns to
    // starter (a delete from the browser leaves it to the fallback of the next `page create`).
    let default_reset = command == "delete"
        && crate::cli_template::forget_default(
            root,
            outcome["pageId"].as_str().unwrap_or_default(),
        );
    // The door is looked up after the commit, so a slow answer never delays the effect.
    let reach = crate::reach::Reach::gather().with_pages(&ids);
    let path = crate::reach::Reach::path(&key.space_id, &id);
    let mut outcome = outcome;
    if default_reset {
        outcome["templateDefaultReset"] = json!(true);
    }
    if let Some(url) = outcome["readerPath"]
        .as_str()
        .and_then(|reader| reach.link(reader))
    {
        outcome["readerUrl"] = json!(url);
    }
    if json_output {
        reach.annotate(&mut outcome, &path);
        return output(&outcome, true);
    }
    let mut rows = page_rows(&reach, &path);
    if default_reset {
        rows.push(("template default", "was this page; now starter".to_owned()));
    }
    if let Ok(storage) = serde_json::from_value::<management::Storage>(outcome["storage"].clone()) {
        rows.push(("storage", storage.message()));
    }
    if let Some(reader) = outcome["readerPath"].as_str() {
        rows.push(("reader link", reach.text(reader)));
    }
    output_with(&outcome, false, &rows)
}
/// Capture all IDs before presentation filters; archived pages still make a prefix ambiguous.
fn catalog_ids(catalog: &Value) -> Vec<String> {
    catalog["pageIds"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|page| page["pageId"].as_str().map(str::to_owned))
        .collect()
}
/// Refresh the existing per-page projection before returning manual state or progress.
fn state_index(
    layout: &tmt_colab::keyring::Layout,
    store: &tmt_colab::store::Store,
    key: &tmt_colab::keyring::Keyring,
    ids: &[String],
) -> Result<tmt_colab::work_index::Found> {
    let mut decoder = tmt_colab::decoder::Decoder::new(std::env::current_exe()?)?;
    tmt_colab::work_index::scan_with_live(layout, store, key, &mut decoder, ids, Some(ids))
}

fn attach_state_progress(
    page: &mut Value,
    graph: &tmt_colab::work_links::Graph<'_>,
    archived: &std::collections::BTreeSet<String>,
) {
    let id = page["pageId"].as_str().unwrap_or_default().to_owned();
    if let Some(Some(work)) = graph.0.get(&id)
        && let (Some(page), Some(fields)) = (page.as_object_mut(), work.fields.as_object())
    {
        page.extend(fields.clone());
    }
    match (graph.page_state(&id), graph.progress(&id, archived)) {
        (Some(state), Some(progress)) => {
            page["state"] = json!(state);
            page["progress"] = json!(progress);
        }
        _ => {
            page["state"] = Value::Null;
            page["progress"] = Value::Null;
            // A freshly folded shell has no state by design; an absent index entry is unknown.
            if !matches!(graph.0.get(&id), Some(None)) {
                page["stateError"] =
                    json!({"code":"COLAB_UNAVAILABLE", "message":"Page state is unavailable."});
            }
        }
    }
}

/// CLI reads only the owner's retained display observation; it never starts a GitHub read.
fn attach_computed_status(
    page: &mut Value,
    store: &Store,
    key: &Keyring,
    fingerprints: Option<&std::collections::BTreeMap<String, String>>,
) {
    let Some(id) = page["pageId"].as_str() else {
        return;
    };
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .ok()
        .and_then(|duration| u64::try_from(duration.as_millis()).ok());
    let cached = now.and_then(|now| {
        store
            .cached_work_status_with_fingerprints(key, id, now, fingerprints)
            .ok()
            .flatten()
    });
    page["computedStatus"] = cached.unwrap_or_else(|| json!({"state":"unknown"}));
}

/// A page's work on one dim line: its stage and how many of its direct sub-pages are done.
fn work_line(work: &Value) -> String {
    format!(
        "work {} · {}/{} done",
        work["stage"].as_str().unwrap_or_default(),
        work["done"],
        work["total"]
    )
}
/// The rows every page-naming command shares: where to open the page, and the pairing step.
fn page_rows(reach: &crate::reach::Reach, path: &str) -> Vec<(&'static str, String)> {
    let mut rows = vec![("link", reach.text(path))];
    rows.extend(reach.step().map(|step| ("pair", step.to_owned())));
    rows
}
const LOCAL_COPY_NOTE: &str = "Expiry never deletes your local copy.";
const DAY_MS: u64 = 86_400_000;

/// Whole elapsed units, matching the browser's retention interval (not UTC calendar days).
fn retention_interval(duration_ms: u64) -> String {
    let days = duration_ms / DAY_MS;
    if days >= 1 {
        format!("{days} {}", if days == 1 { "day" } else { "days" })
    } else if duration_ms >= 3_600_000 {
        format!("{} h", duration_ms / 3_600_000)
    } else {
        "less than an hour".into()
    }
}
/// When the page is archived for lack of activity, from the fields of the local catalog: `None`
/// where the value carries none (a result that is not a page read) and for a page already archived.
fn archive_text(page: &Value, now_ms: u64) -> Option<String> {
    if page["archived"] == true || page.get("archiveAfterDays").is_none() {
        return None;
    }
    let Some(days) = page["archiveAfterDays"].as_u64() else {
        return Some("never".into());
    };
    let Some(at) = page["archiveAtMs"].as_u64() else {
        return Some(format!(
            "{days} {} after last activity (none recorded yet)",
            if days == 1 { "day" } else { "days" }
        ));
    };
    Some(if at <= now_ms {
        "due now".into()
    } else {
        let mark = if at - now_ms <= 7 * DAY_MS {
            "◷ "
        } else {
            ""
        };
        format!("{mark}in {}", retention_interval(at - now_ms))
    })
}
pub(crate) fn last_edit_text(updated_ms: u64, now_ms: u64) -> String {
    let duration = updated_ms.abs_diff(now_ms);
    if duration < 60_000 {
        return if updated_ms > now_ms {
            "in less than a minute".into()
        } else {
            "just now".into()
        };
    }
    let interval = if duration < 3_600_000 {
        format!("{} min", duration / 60_000)
    } else {
        retention_interval(duration)
    };
    if updated_ms > now_ms {
        format!("in {interval}")
    } else {
        format!("{interval} ago")
    }
}
/// CLI display values named by UX; retention intervals match browser expiryText.
/// List/detail/warning callers share this copy owner, without final periods.
fn expiry_text(page: &Value, now_ms: u64, listing: bool) -> String {
    if page["retentionDays"].is_null() {
        // A confirmed cloud copy of a locally forever page still has a deadline worth naming.
        return match page["expiresAtMs"].as_u64() {
            None => "kept forever".into(),
            Some(ms) if ms <= now_ms => "kept forever here · not in the cloud".into(),
            Some(ms) => format!(
                "kept forever here · {}cloud copy expires in {}",
                if ms - now_ms <= 7 * DAY_MS {
                    "◷ "
                } else {
                    ""
                },
                retention_interval(ms - now_ms)
            ),
        };
    }
    let missing = page["warnings"]
        .as_array()
        .is_some_and(|w| w.iter().any(|v| v == "not-in-cloud"));
    let Some(ms) = page["expiresAtMs"].as_u64() else {
        return if missing {
            "not in the cloud"
        } else {
            "local only"
        }
        .into();
    };
    let interval = retention_interval(ms.abs_diff(now_ms));
    if ms <= now_ms {
        "not in the cloud".into()
    } else {
        let mark = if ms - now_ms <= 7 * DAY_MS {
            "◷ "
        } else {
            ""
        };
        let verb = if listing { "expires " } else { "" };
        format!("{mark}{verb}in {interval}")
    }
}
/// One stderr line for a page that needs attention: its cloud copy ends within seven days, or it
/// was in the cloud and its confirmed expiry has passed. A page not put in the cloud yet reads
/// `not in the cloud` in the list but is no cause for a line on every read.
fn warn_expiry(page: &Value, now_ms: u64) -> Result<()> {
    let warned = |name: &str| {
        page["warnings"]
            .as_array()
            .is_some_and(|w| w.iter().any(|v| v == name))
    };
    if warned("expires-soon") || (warned("not-in-cloud") && page["expiresAtMs"].is_u64()) {
        let mut out = tmt_cli_style::stream::stderr();
        let terminal = out.terminal();
        tmt_cli_style::message::warning(
            &mut out,
            terminal,
            &format!(
                "{}: {} · {LOCAL_COPY_NOTE}",
                page["pageId"].as_str().unwrap_or("Page"),
                expiry_text(page, now_ms, false)
            ),
            None,
        )?;
    }
    Ok(())
}
/// Readable lines for a management result: no raw JSON blobs, full IDs where a command needs them.
fn human_fields(value: &Value, now_ms: u64) -> Result<Vec<(String, String)>> {
    let object = value
        .as_object()
        .ok_or_else(|| input("Invalid CLI result."))?;
    let text = |v: &Value| {
        v.as_str()
            .map(str::to_owned)
            .unwrap_or_else(|| v.to_string())
    };
    let principals = |rows: &Value| match rows.as_array() {
        Some(rows) if !rows.is_empty() => rows
            .iter()
            .map(|row| {
                let mut line = text(&row["id"]);
                if let Some(role) = row["role"].as_str() {
                    line = format!("{line} {role}");
                }
                if row["revoked"] == true {
                    line.push_str(" (revoked)");
                }
                line
            })
            .collect::<Vec<_>>()
            .join(", "),
        _ => "–".to_owned(),
    };
    let mut fields = Vec::new();
    for (key, v) in object {
        match key.as_str() {
            "page" if v.is_object() => {
                if let Some(title) = v["title"].as_str() {
                    fields.push(("title".to_owned(), title.to_owned()));
                }
                fields.push(("page".to_owned(), text(&v["pageId"])));
                if let Some(layout) = v["layout"].as_str() {
                    fields.push(("layout".to_owned(), crate::cli_layout::label(layout)));
                    if let Some(reason) = v["layoutReason"].as_str() {
                        fields.push(("reason".to_owned(), reason.to_owned()));
                    }
                }
                if let (Some(sharing), Some(history)) =
                    (v["sharing"].as_str(), v["history"].as_str())
                {
                    fields.push((
                        "audience".to_owned(),
                        format!("{sharing} · {history} history"),
                    ));
                }
                if let Some(epoch) = v["epoch"].as_str() {
                    fields.push(("epoch".to_owned(), epoch.to_owned()));
                }
                if let Some(days) = v.get("retentionDays") {
                    fields.push((
                        "retention".to_owned(),
                        if days.is_null() {
                            "forever".to_owned()
                        } else {
                            format!("{} days", text(days))
                        },
                    ));
                }
                if let Some(updated) = v["lastUpdateAtMs"].as_u64() {
                    fields.push(("last edit".to_owned(), last_edit_text(updated, now_ms)));
                }
                fields.push(("expiry".to_owned(), expiry_text(v, now_ms, false)));
                if let Some(active) = v["lastActivityAtMs"].as_u64() {
                    fields.push(("last activity".to_owned(), last_edit_text(active, now_ms)));
                }
                if let Some(archive) = archive_text(v, now_ms) {
                    fields.push(("auto-archive".to_owned(), archive));
                }
                if v["archived"] == true {
                    fields.push(("archived".to_owned(), "yes".to_owned()));
                }
                if let Some(message) = v["error"]["message"].as_str() {
                    fields.push(("unavailable".to_owned(), message.to_owned()));
                }
            }
            "membershipHead" if v.is_object() => {
                let hash = v["statementHash"].as_str().unwrap_or_default();
                fields.push((
                    "membership".to_owned(),
                    format!(
                        "revision {} · {}",
                        text(&v["revision"]),
                        hash.get(..12).unwrap_or(hash)
                    ),
                ));
            }
            // The link rows carry the space; the reader link is added by the caller.
            "spaceId" | "readerUrl" | "readerPath" => {}
            "operationId" => fields.push(("operation".to_owned(), text(v))),
            "pageId" => fields.push(("page".to_owned(), text(v))),
            "expectedRevision" => fields.push(("expected revision".to_owned(), text(v))),
            "linkId" => fields.push(("link".to_owned(), text(v))),
            // An unavailable value is a missing one, written like the other missing values.
            "discussions" if v == "not-available" => fields.push((key.clone(), "–".to_owned())),
            "members" => fields.push(("members".to_owned(), principals(v))),
            "links" => fields.push(("links".to_owned(), principals(v))),
            _ => fields.push((key.clone(), text(v))),
        }
    }
    Ok(fields)
}
fn output(value: &Value, json_output: bool) -> Result<()> {
    output_with(value, json_output, &[])
}
/// Human output for a result; `extra` rows (the page link, the pairing step) follow the title,
/// or the other rows when the result has none.
fn output_with(value: &Value, json_output: bool, extra: &[(&str, String)]) -> Result<()> {
    let mut out = tmt_cli_style::stream::stdout(json_output);
    if json_output {
        writeln!(out, "{value}")?;
        return Ok(());
    }
    // One clock for every page, detail and warning in this human result. JSON is untouched.
    let now_ms = u64::try_from(SystemTime::now().duration_since(UNIX_EPOCH)?.as_millis())
        .map_err(|_| input("Local clock is beyond the supported range."))?;
    let terminal = out.terminal();
    if let Some(pages) = value["pages"].as_array() {
        use tmt_cli_style::{
            palette::Token,
            table::{Cell, Column, Table, escape},
        };
        writeln!(
            out,
            "{} {}",
            terminal.paint(Token::Title, "PAGES"),
            terminal.paint(Token::Dim, &pages.len().to_string())
        )?;
        // The audience column is padded to one width so separate rows still line up. Under each
        // row sit the link and the expiry line: titles truncate, links never do.
        let audience = |page: &Value| {
            format!(
                "{} / {}{}",
                page["sharing"].as_str().unwrap_or(""),
                page["history"].as_str().unwrap_or(""),
                if page["archived"] == true {
                    " / archived"
                } else {
                    ""
                }
            )
        };
        let width = pages
            .iter()
            .map(|p| audience(p).chars().count())
            .max()
            .unwrap_or(0);
        let ids = catalog_ids(value);
        for page in pages {
            let mut rows = Table::new(&[Column::Name, Column::Fixed, Column::Fixed]);
            rows.row([
                match (page["title"].as_str(), page["error"]["code"].as_str()) {
                    (Some(title), _) => Cell::from(if title.trim().is_empty() {
                        "Untitled page"
                    } else {
                        title
                    }),
                    // The page is intact but too big to open; the code stays in --json and on stderr.
                    (None, Some("COLAB_CAPACITY")) => Cell::styled("too large to open", Token::Dim),
                    (None, Some(code)) => Cell::from(format!("unavailable ({code})")),
                    (None, None) => Cell::from("title unavailable"),
                },
                Cell::from(tmt_colab::short_links::shortest_id(
                    page["pageId"].as_str().unwrap_or(""),
                    &ids,
                )),
                Cell::from(format!("{:<width$}", audience(page))),
            ]);
            rows.write(&mut out, terminal)?;
            if let Some(text) = page["linkText"].as_str() {
                writeln!(out, "    {}", escape(text))?;
            }
            if page["work"].is_object() {
                writeln!(
                    out,
                    "    {}",
                    terminal.paint(Token::Dim, &escape(&work_line(&page["work"])))
                )?;
            }
            if let Some(parent) = page["parent"]["page"].as_str() {
                writeln!(
                    out,
                    "    {}",
                    terminal.paint(
                        Token::Dim,
                        &escape(&format!(
                            "sub-page of {}",
                            parent.get(..8).unwrap_or(parent)
                        ))
                    )
                )?;
            }
            writeln!(
                out,
                "    {}",
                terminal.paint(Token::Dim, &escape(&expiry_text(page, now_ms, true)))
            )?;
        }
        // A footer, set off from the rows at the list indent: what to do, then the standing note.
        writeln!(out)?;
        if let Some(unavailable) = value["stateUnavailable"].as_array()
            && !unavailable.is_empty()
        {
            writeln!(out, "  State unavailable; these pages may match:")?;
            for page in unavailable.iter().filter_map(Value::as_str) {
                writeln!(out, "    {}", escape(page))?;
            }
        }
        if let Some(step) = value["pairStep"].as_str() {
            writeln!(out, "  {}", terminal.paint(Token::Dim, &escape(step)))?;
        }
        writeln!(out, "  {}", terminal.paint(Token::Dim, LOCAL_COPY_NOTE))?;
        for page in pages {
            warn_expiry(page, now_ms)?;
        }
        // Each unavailable page explains itself; the others above are unaffected.
        for page in pages {
            if let Some(message) = page["error"]["message"].as_str() {
                let mut stderr = tmt_cli_style::stream::stderr();
                let terminal = stderr.terminal();
                tmt_cli_style::message::warning(&mut stderr, terminal, message, None)?;
            }
        }
    } else {
        let mut fields = human_fields(value, now_ms)?;
        // The title leads, then where to open it.
        if let Some(at) = fields.iter().position(|(key, _)| key == "title") {
            let title = fields.remove(at);
            fields.insert(0, title);
        }
        let at = fields
            .iter()
            .position(|(key, _)| key == "title")
            .map_or(fields.len(), |at| at + 1);
        let extra = extra.iter().map(|(k, v)| (k.to_string(), v.clone()));
        fields.splice(at..at, extra);
        let fields = fields
            .iter()
            .map(|(k, v)| (k.as_str(), v.clone()))
            .collect::<Vec<_>>();
        tmt_cli_style::detail::write(&mut out, terminal, "COLAB", &fields)?;
        if let Some(page) = value.get("page") {
            writeln!(
                out,
                "\n  {}",
                terminal.paint(tmt_cli_style::palette::Token::Dim, LOCAL_COPY_NOTE)
            )?;
            warn_expiry(page, now_ms)?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod expiry_tests {
    use super::{DAY_MS, expiry_text, human_fields, last_edit_text};
    use serde_json::{Value, json};

    fn page(expires: Option<u64>, warnings: &[&str]) -> Value {
        json!({"retentionDays":30,"expiresAtMs":expires,"warnings":warnings})
    }
    #[test]
    fn expiry_uses_browser_intervals_and_cli_values_at_boundaries() {
        let now = 30 * DAY_MS;
        for (expires, detail, list) in [
            (now + 30 * DAY_MS, "in 30 days", "expires in 30 days"),
            (now + 7 * DAY_MS + 1, "in 7 days", "expires in 7 days"),
            (now + 7 * DAY_MS, "◷ in 7 days", "◷ expires in 7 days"),
            (now + DAY_MS, "◷ in 1 day", "◷ expires in 1 day"),
            (now + DAY_MS - 1, "◷ in 23 h", "◷ expires in 23 h"),
            (now + 3_600_000, "◷ in 1 h", "◷ expires in 1 h"),
            (
                now + 3_599_999,
                "◷ in less than an hour",
                "◷ expires in less than an hour",
            ),
            (
                now + 1,
                "◷ in less than an hour",
                "◷ expires in less than an hour",
            ),
            (now, "not in the cloud", "not in the cloud"),
            (now - 2 * DAY_MS, "not in the cloud", "not in the cloud"),
        ] {
            assert_eq!(expiry_text(&page(Some(expires), &[]), now, false), detail);
            assert_eq!(expiry_text(&page(Some(expires), &[]), now, true), list);
        }
    }
    #[test]
    fn states_without_a_cloud_expiry_use_ux_display_values_and_forever_has_no_warning() {
        for listing in [false, true] {
            // A machine that never put a page in the cloud has nothing to warn about.
            assert_eq!(expiry_text(&page(None, &[]), 0, listing), "local only");
            assert_eq!(
                expiry_text(&page(None, &["not-in-cloud"]), 0, listing),
                "not in the cloud"
            );
            let mut forever = page(None, &[]);
            forever["retentionDays"] = Value::Null;
            assert_eq!(expiry_text(&forever, 0, listing), "kept forever");
        }
    }
    #[test]
    fn a_locally_forever_page_with_a_confirmed_cloud_row_names_both_facts() {
        let now = 30 * DAY_MS;
        let forever = |expires: u64, warnings: &[&str]| {
            let mut value = page(Some(expires), warnings);
            value["retentionDays"] = Value::Null;
            value
        };
        let soon = forever(now + 6 * DAY_MS, &["expires-soon"]);
        assert_eq!(
            expiry_text(&soon, now, true),
            "kept forever here · ◷ cloud copy expires in 6 days"
        );
        assert_eq!(
            expiry_text(&soon, now, false),
            "kept forever here · ◷ cloud copy expires in 6 days"
        );
        assert_eq!(
            expiry_text(&forever(now + 300 * DAY_MS, &[]), now, true),
            "kept forever here · cloud copy expires in 300 days"
        );
        assert_eq!(
            expiry_text(&forever(now, &["not-in-cloud"]), now, true),
            "kept forever here · not in the cloud"
        );
    }
    #[test]
    fn last_edit_handles_whole_units_and_clock_rollback_without_overflow() {
        let now = 30 * DAY_MS;
        for (updated, expected) in [
            (now, "just now"),
            (now - 59_999, "just now"),
            (now - 60_000, "1 min ago"),
            (now - 120_999, "2 min ago"),
            (now - 3_600_000, "1 h ago"),
            (now - DAY_MS, "1 day ago"),
            (now + 1, "in less than a minute"),
            (now + 120_000, "in 2 min"),
        ] {
            assert_eq!(last_edit_text(updated, now), expected);
        }
        assert_eq!(last_edit_text(0, u64::MAX), "213503982334 days ago");
        assert_eq!(last_edit_text(u64::MAX, 0), "in 213503982334 days");
        assert_eq!(
            expiry_text(&page(Some(u64::MAX), &[]), 0, false),
            "in 213503982334 days"
        );
        assert_eq!(
            expiry_text(&page(Some(0), &[]), u64::MAX, false),
            "not in the cloud"
        );
    }
    #[test]
    fn details_use_the_supplied_clock_and_leave_the_projection_exact() {
        let source = json!({"page":{"pageId":"page", "retentionDays":30,"lastUpdateAtMs":1_000,"expiresAtMs":30 * DAY_MS + 1_000,"warnings":[]}});
        let before = source.clone();
        let fields = human_fields(&source, 121_000).unwrap();
        assert!(fields.contains(&("last edit".into(), "2 min ago".into())));
        assert!(fields.contains(&("expiry".into(), "in 29 days".into())));
        assert_eq!(source, before);
    }
}
