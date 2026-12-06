//! Metadata for resources projected from a page's admitted conversations.
use crate::closed;
use serde_json::{Value, json};

const MAX_ENTRIES: usize = 512;
const MAX_TITLE_BYTES: usize = 128;
pub const STATUSES: [&str; 5] = ["open", "in-progress", "ci-running", "merged", "closed"];
const MAX_MAP_BYTES: usize = 64 * 1024;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Fault {
    Invalid,
    Capacity,
}

impl From<Fault> for crate::page::Fault {
    fn from(fault: Fault) -> Self {
        match fault {
            Fault::Invalid => Self::Invalid,
            Fault::Capacity => Self::Capacity,
        }
    }
}

enum Action<'a> {
    Rename(&'a str),
    ClearTitle,
    Pin,
    Unpin,
    Remove,
    Restore,
    AgentUpdate {
        title: Option<&'a str>,
        status: Option<&'a str>,
        agent: &'a Value,
    },
}

fn valid_key(key: &str) -> bool {
    key.split_once(':').is_some_and(|(kind, digest)| {
        matches!(kind, "url" | "colab" | "attachment")
            && digest.len() == 64
            && digest
                .bytes()
                .all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'))
    })
}

fn title(value: &Value) -> closed::Result<&str> {
    let title = closed::nonempty(value, MAX_TITLE_BYTES)?;
    closed::require(title.trim() == title)?;
    Ok(title)
}

fn action_title(value: &Value) -> Result<&str, Fault> {
    title(value).map_err(|_| {
        if value
            .as_str()
            .is_some_and(|title| title.len() > MAX_TITLE_BYTES)
        {
            Fault::Capacity
        } else {
            Fault::Invalid
        }
    })
}

fn status(value: &Value) -> closed::Result<&str> {
    let value = closed::text(value)?;
    closed::require(STATUSES.contains(&value))?;
    Ok(value)
}

fn action<'a>(body: &'a Value, agent: Option<&'a Value>) -> Result<(&'a str, Action<'a>), Fault> {
    let key = body["key"]
        .as_str()
        .filter(|key| valid_key(key))
        .ok_or(Fault::Invalid)?;
    let name = body["op"].as_str().ok_or(Fault::Invalid)?;
    if name == "rename" {
        closed::keys(body, &["key", "op", "title"], &[]).map_err(|_| Fault::Invalid)?;
        return Ok((key, Action::Rename(action_title(&body["title"])?)));
    }
    if name == "agentUpdate" {
        let agent = agent.ok_or(Fault::Invalid)?;
        crate::question_registry::validate_agent(agent).map_err(|_| Fault::Invalid)?;
        closed::keys(body, &["key", "op"], &["title", "status"]).map_err(|_| Fault::Invalid)?;
        let title = body.get("title").map(action_title).transpose()?;
        let status = body
            .get("status")
            .map(status)
            .transpose()
            .map_err(|_| Fault::Invalid)?;
        if title.is_none() && status.is_none() {
            return Err(Fault::Invalid);
        }
        return Ok((
            key,
            Action::AgentUpdate {
                title,
                status,
                agent,
            },
        ));
    }
    closed::keys(body, &["key", "op"], &[]).map_err(|_| Fault::Invalid)?;
    let action = match name {
        "clearTitle" => Action::ClearTitle,
        "pin" => Action::Pin,
        "unpin" => Action::Unpin,
        "remove" => Action::Remove,
        "restore" => Action::Restore,
        _ => return Err(Fault::Invalid),
    };
    Ok((key, action))
}

pub(crate) fn validate_action(body: &Value) -> Result<(), Fault> {
    action(body, None).map(|_| ())
}

pub(crate) fn valid(value: &Value) -> bool {
    closed::keys(value, &["version", "entries"], &[]).is_ok()
        && closed::integer(&value["version"]) == Ok(1)
        && value["entries"].as_object().is_some_and(|entries| {
            !entries.is_empty()
                && entries.len() <= MAX_ENTRIES
                && entries.iter().all(|(key, entry)| {
                    valid_key(key)
                        && closed::keys(
                            entry,
                            &[],
                            &["title", "pinned", "removed", "agentTitle", "status"],
                        )
                        .is_ok()
                        && entry
                            .get("agentTitle")
                            .is_none_or(|value| valid_agent_field(value, title))
                        && entry
                            .get("status")
                            .is_none_or(|value| valid_agent_field(value, status))
                        && entry.as_object().is_some_and(|fields| !fields.is_empty())
                        && entry.get("title").is_none_or(|value| title(value).is_ok())
                        && ["pinned", "removed"].iter().all(|field| {
                            entry
                                .get(field)
                                .is_none_or(|value| value.as_bool() == Some(true))
                        })
                })
        })
        && within_size(value)
}

fn valid_agent_field(value: &Value, validate: fn(&Value) -> closed::Result<&str>) -> bool {
    closed::keys(value, &["value", "agent"], &[]).is_ok()
        && validate(&value["value"]).is_ok()
        && crate::question_registry::validate_agent(&value["agent"]).is_ok()
}

fn within_size(value: &Value) -> bool {
    closed::canonical(value).is_ok_and(|bytes| bytes.len() <= MAX_MAP_BYTES)
}

/// Apply a single action to a validated snapshot. Only Restore clears a removal, even when the
/// target appears in a newer conversation record or another owner device changes its flags.
pub(crate) fn apply(
    current: Option<&Value>,
    body: &Value,
    attribution: &Value,
) -> Result<Option<Value>, Fault> {
    let (key, action) = action(body, attribution.get("displayAgent"))?;
    let mut next = current
        .cloned()
        .unwrap_or_else(|| json!({"version": 1, "entries": {}}));
    let entries = next["entries"].as_object_mut().ok_or(Fault::Invalid)?;
    let mut entry = entries
        .get(key)
        .and_then(Value::as_object)
        .cloned()
        .unwrap_or_default();
    match action {
        Action::AgentUpdate {
            title,
            status,
            agent,
        } => {
            for (field, value) in [("agentTitle", title), ("status", status)] {
                if let Some(value) = value {
                    entry.insert(field.into(), json!({"value": value, "agent": agent}));
                }
            }
        }
        Action::Rename(title) => {
            entry.insert("title".into(), json!(title));
        }
        Action::ClearTitle => {
            entry.remove("title");
        }
        Action::Pin => {
            entry.insert("pinned".into(), json!(true));
        }
        Action::Unpin => {
            entry.remove("pinned");
        }
        Action::Remove => {
            entry.remove("agentTitle");
            entry.remove("status");
            entry.insert("removed".into(), json!(true));
        }
        Action::Restore => {
            entry.remove("removed");
        }
    }
    if entry.is_empty() {
        entries.remove(key);
    } else {
        entries.insert(key.into(), Value::Object(entry));
    }
    if entries.is_empty() {
        return Ok(None);
    }
    if entries.len() > MAX_ENTRIES || !within_size(&next) {
        return Err(Fault::Capacity);
    }
    Ok(Some(next))
}

#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Listing {
    pub page_id: String,
    pub revision: String,
    pub resources: Vec<Resource>,
}

#[derive(Clone, serde::Serialize)]
#[serde(rename_all = "camelCase")]
struct Occurrence {
    chat: bool,
    record_key: String,
    author: String,
    at: u64,
}

#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Resource {
    pub key: String,
    pub title: String,
    pub group: &'static str,
    pub target: Value,
    first: Occurrence,
    latest: Occurrence,
    #[serde(skip_serializing_if = "Option::is_none")]
    metadata: Option<Value>,
}

impl Occurrence {
    fn order(&self) -> (u64, &str) {
        (self.at, &self.record_key)
    }
}

fn key_for(kind: &str, identity: &str) -> String {
    let digest = tmt_colab_model::crypto::digest(identity.as_bytes());
    let digest: String = digest.iter().map(|byte| format!("{byte:02x}")).collect();
    format!("{kind}:{digest}")
}

struct Destination {
    key: String,
    title: String,
    group: &'static str,
    target: Value,
}

fn colab_destination(
    space: &str,
    current: &str,
    prefix: &str,
    anchor: &str,
) -> Option<Destination> {
    if !crate::short_links::valid_prefix(prefix)
        || (!anchor.is_empty() && !crate::shell::valid_anchor(anchor))
    {
        return None;
    }
    let page = if current.starts_with(prefix) {
        current
    } else {
        prefix
    };
    let identity = json!([space, page, anchor]).to_string();
    let suffix = if anchor.is_empty() {
        String::new()
    } else {
        format!("#{anchor}")
    };
    Some(Destination {
        key: key_for("colab", &identity),
        title: format!("/p/{prefix}{suffix}"),
        group: "colab",
        target: json!({"kind": "colab", "page": page, "anchor": anchor}),
    })
}

/// An authored web destination. The standard library handles IP spelling and Colab owns
/// the remaining ASCII authority and path checks. The value is never fetched.
struct WebUrl<'a> {
    scheme: &'static str,
    host: String,
    ordinary_host: bool,
    port: Option<u16>,
    path: String,
    query: Option<&'a str>,
    fragment: Option<&'a str>,
}

impl<'a> WebUrl<'a> {
    fn parse(raw: &'a str) -> Option<Self> {
        let (scheme, rest) = raw.split_once("://")?;
        let scheme = match scheme.to_ascii_lowercase().as_str() {
            "https" => "https",
            "http" => "http",
            _ => return None,
        };
        let end = rest.find(['/', '?', '#']).unwrap_or(rest.len());
        let (authority, tail) = rest.split_at(end);
        let (host, port, ordinary_host) = if let Some(ip) = authority.strip_prefix('[') {
            let (ip, suffix) = ip.split_once(']')?;
            let addr: std::net::Ipv6Addr = ip.parse().ok()?;
            let port = if suffix.is_empty() {
                ""
            } else {
                suffix.strip_prefix(':')?
            };
            (format!("[{addr}]"), port, false)
        } else {
            let (authored, port) = authority.split_once(':').unwrap_or((authority, ""));
            let host = decode_url_part(authored)?.to_lowercase();
            if host.is_empty()
                || host
                    .chars()
                    .any(|c| !c.is_alphanumeric() && !matches!(c, '.' | '_' | '-'))
            {
                return None;
            }
            let ordinary =
                ordinary_dns_host(authored) && (authority == authored || !port.is_empty());
            (host, port, ordinary)
        };
        if scheme == "http" {
            // The browser only permits literal loopback HTTP.
            let raw_host = authority.to_ascii_lowercase();
            let exact = matches!(host.as_str(), "localhost" | "127.0.0.1" | "[::1]")
                && (raw_host == host
                    || raw_host
                        .strip_prefix(&host)
                        .is_some_and(|suffix| suffix.starts_with(':')));
            if !exact {
                return None;
            }
        }
        let port = if port.is_empty() {
            None
        } else {
            if !port.bytes().all(|byte| byte.is_ascii_digit()) {
                return None;
            }
            let port = port.parse().ok()?;
            (port != if scheme == "https" { 443 } else { 80 }).then_some(port)
        };
        let (tail, fragment) = tail
            .split_once('#')
            .map_or((tail, None), |(path, hash)| (path, Some(hash)));
        let (raw_path, query) = tail
            .split_once('?')
            .map_or((tail, None), |(path, query)| (path, Some(query)));
        let mut segments = Vec::new();
        let mut parts = raw_path
            .strip_prefix('/')
            .unwrap_or(raw_path)
            .split('/')
            .peekable();
        while let Some(segment) = parts.next() {
            let dotted = segment.to_ascii_lowercase().replace("%2e", ".");
            match dotted.as_str() {
                "." => {
                    if parts.peek().is_none() {
                        segments.push("");
                    }
                }
                ".." => {
                    segments.pop();
                    if parts.peek().is_none() {
                        segments.push("");
                    }
                }
                _ => segments.push(segment),
            }
        }
        Some(Self {
            scheme,
            host,
            ordinary_host,
            port,
            path: format!("/{}", segments.join("/")),
            query,
            fragment,
        })
    }

    fn origin(&self) -> (&str, &str, Option<u16>) {
        (self.scheme, &self.host, self.port)
    }

    fn authority(&self) -> String {
        let mut authority = format!("{}://{}", self.scheme, self.host);
        if let Some(port) = self.port {
            authority.push_str(&format!(":{port}"));
        }
        authority
    }

    fn key_input(&self) -> String {
        let mut identity = self.authority();
        identity.push_str(&self.path);
        if let Some(query) = self.query {
            identity.push('?');
            identity.push_str(query);
        }
        if let Some(fragment) = self.fragment {
            identity.push('#');
            identity.push_str(fragment);
        }
        identity
    }

    fn href(&self) -> String {
        let mut href = self.authority();
        href.push_str(&encode_url_part(&self.path, b"\"<>`{}"));
        for (delimiter, part, escaped) in [
            ('?', self.query, b"\"<>#'".as_slice()),
            ('#', self.fragment, b"\"<>`".as_slice()),
        ] {
            if let Some(part) = part {
                href.push(delimiter);
                href.push_str(&encode_url_part(part, escaped));
            }
        }
        href
    }
}

/// Mirrors the browser's resource key rule. Numeric and internationalized spellings are
/// admissible web destinations, but their identity is the exact authored string.
fn ordinary_dns_host(host: &str) -> bool {
    let ascii = host.to_ascii_lowercase();
    let mut parts = ascii.strip_suffix('.').unwrap_or(&ascii).rsplit('.');
    let Some(last) = parts.next() else {
        return false;
    };
    let numeric = last.bytes().all(|b| b.is_ascii_digit())
        || last
            .strip_prefix("0x")
            .is_some_and(|hex| hex.bytes().all(|b| b.is_ascii_hexdigit()));
    !numeric
        && std::iter::once(last).chain(parts).all(|label| {
            !label.is_empty()
                && !label.starts_with("xn--")
                && label
                    .bytes()
                    .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-')
        })
}

fn encode_url_part(value: &str, escaped: &[u8]) -> String {
    let mut output = String::new();
    for byte in value.bytes() {
        if !byte.is_ascii() || escaped.contains(&byte) {
            output.push_str(&format!("%{byte:02X}"));
        } else {
            output.push(char::from(byte));
        }
    }
    output
}

fn decode_url_part(value: &str) -> Option<String> {
    let mut output = Vec::with_capacity(value.len());
    let mut bytes = value.as_bytes().iter().copied();
    while let Some(byte) = bytes.next() {
        if byte == b'%' {
            let high = char::from(bytes.next()?).to_digit(16)?;
            let low = char::from(bytes.next()?).to_digit(16)?;
            output.push((high * 16 + low) as u8);
        } else {
            output.push(byte);
        }
    }
    String::from_utf8(output).ok()
}

fn destination(
    space: &str,
    page: &str,
    origin: Option<&WebUrl<'_>>,
    raw: &str,
) -> Option<Destination> {
    if raw.len() > 8192
        || raw
            .chars()
            .any(|c| c.is_control() || c.is_whitespace() || matches!(c, '\u{feff}' | '\\'))
    {
        return None;
    }
    if let Some(id) = raw.strip_prefix("colab://page/") {
        tmt_colab_model::values::generated_id(id).ok()?;
        return colab_destination(space, page, id, "");
    }
    if let Some(reference) = raw.strip_prefix("colab://block/") {
        let (id, block) = reference.split_once('/')?;
        tmt_colab_model::values::generated_id(id).ok()?;
        tmt_colab_model::values::generated_id(block).ok()?;
        return colab_destination(space, page, id, &format!("block-{block}"));
    }
    let shell = origin.is_some_and(|base| {
        crate::short_links::mounted_root(Some(&base.path)).is_some()
            || base
                .path
                .strip_prefix("/colab/pages/")
                .is_some_and(|id| tmt_colab_model::values::generated_id(id).is_ok())
    });
    let short = |raw: &str| {
        raw.strip_prefix("/p/")
            .or_else(|| shell.then(|| raw.strip_prefix("/colab/p/")).flatten())
            .map(str::to_owned)
    };
    let short_destination = |prefix: &str, fragment: &str| {
        let anchor = decode_url_part(fragment)?;
        let anchor = anchor.strip_prefix("anchor=").unwrap_or(&anchor);
        if !fragment.is_empty() && anchor.is_empty() {
            return None;
        }
        colab_destination(space, page, prefix, anchor)
    };
    if let Some(relative) = short(raw) {
        let (prefix, fragment) = relative.split_once('#').unwrap_or((&relative, ""));
        return short_destination(prefix, fragment);
    }
    let url = WebUrl::parse(raw)?;
    if let Some(base) = origin.filter(|base| base.origin() == url.origin()) {
        if url.query.is_some_and(|query| !query.is_empty()) {
            return None;
        }
        if let Some(prefix) = short(&url.path) {
            return short_destination(&prefix, url.fragment.unwrap_or_default());
        }
        if shell && let Some(id) = url.path.strip_prefix("/colab/pages/") {
            tmt_colab_model::values::generated_id(id).ok()?;
            let anchor = decode_url_part(url.fragment.unwrap_or_default())?;
            return colab_destination(space, page, id, &anchor);
        }
        if url.path == base.path {
            let mut fields = std::collections::BTreeMap::new();
            for field in url.fragment?.split('&') {
                let (key, value) = field.split_once('=')?;
                if fields
                    .insert(decode_url_part(key)?, decode_url_part(value)?)
                    .is_some()
                {
                    return None;
                }
            }
            if !(fields.len() == 2 || fields.len() == 3 && fields.contains_key("anchor"))
                || fields.get("space")? != space
            {
                return None;
            }
            let (kind, prefix) = fields.get("path")?.strip_prefix('/')?.split_once('/')?;
            if !matches!(kind, "pages" | "short")
                || (kind == "pages" && tmt_colab_model::values::generated_id(prefix).is_err())
                || fields.get("anchor").is_some_and(String::is_empty)
            {
                return None;
            }
            return colab_destination(
                space,
                page,
                prefix,
                fields.get("anchor").map_or("", String::as_str),
            );
        }
        return None;
    }
    let href = url.href();
    let github = url.host == "github.com" && {
        let mut path = url.path.strip_prefix('/')?.split('/');
        let (owner, repo, kind, number) = (path.next(), path.next(), path.next(), path.next());
        crate::work_facts::PullLink::parse(href.split(['?', '#']).next()?).is_some()
            || owner.is_some_and(|part| !part.is_empty())
                && repo.is_some_and(|part| !part.is_empty())
                && matches!(kind, Some("pull" | "issues"))
                && number
                    .is_some_and(|num| !num.is_empty() && num.bytes().all(|b| b.is_ascii_digit()))
    };
    let key = if url.ordinary_host {
        key_for("url", &url.key_input())
    } else {
        key_for("url", raw)
    };
    Some(Destination {
        key,
        title: href.clone(),
        group: if github { "github" } else { "other" },
        target: json!({"kind": "url", "href": href}),
    })
}

fn message_links(
    space: &str,
    page: &str,
    origin: Option<&WebUrl<'_>>,
    body: &str,
    mut add: impl FnMut(Destination),
) {
    use crate::blocks::text::RichText;
    let mut fence: Option<(char, usize)> = None;
    for line in body.lines() {
        let line = line.trim_start_matches([' ', '\t', '>']);
        let marker = line.chars().next();
        if let Some(mark @ ('`' | '~')) = marker {
            let width = line.chars().take_while(|&char| char == mark).count();
            if let Some((open, required)) = fence {
                if mark == open && width >= required && line[width..].trim().is_empty() {
                    fence = None;
                }
            } else if width >= 3 {
                fence = Some((mark, width));
            }
            if width >= 3 {
                continue;
            }
        }
        if fence.is_some() {
            continue;
        }
        let chars: Vec<_> = line.chars().collect();
        let markdown = crate::blocks::markdown::convert_with_links(
            &chars,
            &|_| false,
            &[(0, chars.len())],
            &|url| {
                url.encode_utf16().count() <= 2048
                    && ["http://", "https://", "/p/", "/colab/p/"]
                        .iter()
                        .any(|prefix| url.to_ascii_lowercase().starts_with(prefix))
                    && destination(space, page, origin, url).is_some()
            },
        );
        let mut visible = chars;
        for &(start, end) in markdown.removed.iter().rev() {
            visible.drain(start..end);
        }
        let mut links = Vec::new();
        let mut text = RichText::plain(&visible.iter().collect::<String>());
        for &(start, end, mark, ref value) in &markdown.marks {
            if mark == "link"
                && let Some(mut link) = value
                    .as_deref()
                    .and_then(|href| destination(space, page, origin, href))
            {
                let label = visible[start..end].iter().collect::<String>();
                if !label.trim().is_empty() {
                    link.title = label.trim().to_owned();
                }
                links.push((start, link));
            }
            if matches!(mark, "link" | "code") {
                // Both kinds of span are inert to the plain-text URL scan.
                text.format(start, end, "code", Some("true"))
                    .expect("converted range");
            }
        }
        for (start, _, href) in text.autolinks() {
            if let Some(link) = destination(space, page, origin, &href) {
                links.push((start, link));
            }
        }
        let line = text.string();
        for (offset, _) in line.match_indices("colab://") {
            if offset != 0 && !line[..offset].ends_with(|c: char| c.is_whitespace() || c == '(') {
                continue;
            }
            let raw = line[offset..]
                .split(|c: char| {
                    c.is_whitespace() || matches!(c, ')' | '.' | ',' | ';' | '!' | '?')
                })
                .next()
                .unwrap_or_default();
            let position = line[..offset].chars().count();
            if markdown.marks.iter().any(|(start, end, mark, _)| {
                matches!(*mark, "link" | "code") && (*start..*end).contains(&position)
            }) {
                continue;
            }
            if let Some(link) = destination(space, page, origin, raw) {
                links.push((position, link));
            }
        }
        links.sort_by_key(|(position, _)| *position);
        for (_, link) in links {
            add(link);
        }
    }
}

pub fn read(
    store: &crate::store::Store,
    key: &crate::keyring::Keyring,
    page: &str,
    decoder: &mut crate::decoder::Decoder,
    base: &str,
) -> crate::Result<Listing> {
    let origin = WebUrl::parse(base)
        .filter(|url| crate::short_links::mounted_root(Some(&url.path)).is_some())
        .ok_or(crate::page::Fault::Unavailable)?;
    let snapshot = crate::page::snapshot(store, key, page, false)?;
    let revision = crate::page::token(
        &key.space_id,
        page,
        &snapshot.authority.head,
        snapshot.epoch,
        &snapshot.cuts,
    )?;
    let folded = snapshot.materialize(key, page, decoder)?;
    let view = crate::discussion::project(key, page, &snapshot, &folded);
    let overrides = &folded.meta["resources"]["entries"];
    let mut rows = std::collections::BTreeMap::<String, Resource>::new();
    let mut add = |destination: Destination, occurrence: &Occurrence| {
        let key = &destination.key;
        let metadata = overrides.get(key);
        if metadata.is_some_and(|entry| entry["removed"] == true) {
            return;
        }
        let previous = rows.get(key);
        let first = previous
            .map(|row| &row.first)
            .filter(|first| first.order() <= occurrence.order())
            .unwrap_or(occurrence)
            .clone();
        if let Some(row) = rows.get_mut(key)
            && row.latest.order() >= occurrence.order()
        {
            row.first = first;
            return;
        }
        let title = metadata
            .and_then(|entry| {
                entry["title"]
                    .as_str()
                    .or_else(|| entry["agentTitle"]["value"].as_str())
            })
            .map_or(destination.title, str::to_owned);
        rows.insert(
            key.clone(),
            Resource {
                key: destination.key,
                title,
                group: if metadata.is_some_and(|entry| entry["pinned"] == true) {
                    "pinned"
                } else {
                    destination.group
                },
                target: destination.target,
                first,
                latest: occurrence.clone(),
                metadata: metadata.cloned(),
            },
        );
    };
    let scope =
        |body: &str, occurrence: &Occurrence, add: &mut dyn FnMut(Destination, &Occurrence)| {
            message_links(&key.space_id, page, Some(&origin), body, |link| {
                add(link, occurrence)
            });
        };
    for thread in view.threads.iter().filter(|thread| !thread.deleted) {
        let chat = thread.id == thread.writer && thread.anchor.is_none();
        for comment in thread.comments.iter().filter(|comment| !comment.deleted) {
            let occurrence = Occurrence {
                chat,
                record_key: format!("comment:{}:{}", comment.writer, comment.id),
                author: comment.device_name.clone(),
                at: comment.at.parse().unwrap_or(0),
            };
            scope(&comment.body, &occurrence, &mut add);
            for file in &comment.attachments {
                add(
                    Destination {
                        key: key_for("attachment", &file.id),
                        group: "attachment",
                        title: file.name.clone(),
                        target: json!({
                            "kind": "attachment",
                            "attachmentId": file.id,
                            "filename": file.name,
                            "message": {"writer": comment.writer, "id": comment.id},
                            "revision": comment.revision,
                        }),
                    },
                    &occurrence,
                );
            }
        }
        for ask in view.asks.iter().filter(|ask| ask.thread == thread.id) {
            if let Some(reply) = &ask.reply
                && thread
                    .comments
                    .iter()
                    .any(|comment| !comment.deleted && ask.message_ids.contains(&comment.id))
            {
                scope(&reply.body, &ask_occurrence(ask, chat, true), &mut add);
            }
        }
    }
    for ask in view
        .asks
        .iter()
        .filter(|ask| ask.thread.is_empty() && !ask.intent_only)
    {
        let body = format!("[remote: {}]\n{}", ask.device_name, ask.message);
        scope(&body, &ask_occurrence(ask, true, false), &mut add);
        if let Some(reply) = &ask.reply {
            scope(&reply.body, &ask_occurrence(ask, true, true), &mut add);
        }
    }
    let mut resources: Vec<_> = rows.into_values().collect();
    resources.sort_by(|a, b| b.latest.order().cmp(&a.latest.order()));
    Ok(Listing {
        page_id: page.into(),
        revision,
        resources,
    })
}

fn ask_occurrence(ask: &crate::export::conversations::Ask, chat: bool, reply: bool) -> Occurrence {
    let kind = if reply { "reply" } else { "ask" };
    Occurrence {
        chat,
        record_key: format!("{kind}:{}:{}", ask.writer, ask.operation_id),
        author: if reply {
            ask.agent_name.clone()
        } else {
            ask.device_name.clone()
        },
        at: ask.issued_at,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn apply(current: Option<&Value>, body: &Value) -> Result<Option<Value>, Fault> {
        super::apply(current, body, &Value::Null)
    }

    #[test]
    fn mounted_and_native_share_resource_key_vectors() {
        let vectors: Value = serde_json::from_str(include_str!(
            "../../../contracts/vectors/resource-keys-v1.json"
        ))
        .unwrap();
        assert_eq!(vectors["format"], "tmt-colab-resource-keys");
        assert_eq!(vectors["version"], 1);
        let space = vectors["space"].as_str().unwrap();
        let page = vectors["page"].as_str().unwrap();
        let origin = WebUrl::parse(vectors["base"].as_str().unwrap()).unwrap();
        for vector in vectors["cases"].as_array().unwrap() {
            let authored = vector["authored"].as_str().unwrap();
            let body = format!("[Resource label]({authored})");
            let mut observed = Vec::new();
            message_links(space, page, Some(&origin), &body, |link| {
                observed.push(link)
            });
            assert_eq!(observed.len(), 1, "{vector}");
            assert_eq!(observed[0].key, vector["key"].as_str().unwrap(), "{vector}");
            assert_eq!(observed[0].title, "Resource label", "{vector}");
        }
        for raw in vectors["refused"].as_array().unwrap() {
            let raw = raw.as_str().unwrap();
            assert!(
                destination(space, page, Some(&origin), raw).is_none(),
                "{raw:?}"
            );
        }
    }

    #[test]
    fn external_url_refusals_remain_closed() {
        for refused in [
            "http://example.org/",
            "http://127.1:2217/",
            "https://user:secret@example.org/",
        ] {
            assert!(destination("space", "page", None, refused).is_none());
        }
    }

    #[test]
    fn message_links_preserve_labels_and_exclude_code() {
        let mut links = Vec::new();
        message_links(
            "space",
            "page",
            None,
            "[Issue](https://github.com/example/project/issues/12) `https://code.example`

```
https://fence.example
```

> https://example.org/guide",
            |link| links.push(link),
        );
        assert_eq!(
            links
                .iter()
                .map(|link| (link.title.as_str(), link.group))
                .collect::<Vec<_>>(),
            vec![("Issue", "github"), ("https://example.org/guide", "other")]
        );
    }

    #[test]
    fn relative_page_link_keeps_its_label() {
        let page = "20000000-0000-4000-8000-000000000002";
        let mut links = Vec::new();
        message_links(
            "space",
            page,
            None,
            "[Current page](/p/20000000#item)",
            |link| {
                links.push((link.key, link.title));
            },
        );
        assert_eq!(
            links,
            vec![(
                key_for("colab", &json!(["space", page, "item"]).to_string()),
                "Current page".into(),
            )]
        );
    }

    #[test]
    fn agent_edits_preserve_owner_title_pin_and_tombstone() {
        let key = key(1);
        let base = json!({"version": 1, "entries": {(&key): {
            "title": "Owner title", "pinned": true, "removed": true
        }}});
        let agent = json!({"id":"50000000-0000-1000-8000-000000000001", "name":"Agent"});
        let attribution = json!({"displayAgent": agent});
        let body = json!({"key": key, "op": "agentUpdate", "title": "Agent title", "status": "ci-running"});
        assert_eq!(validate_action(&body), Err(Fault::Invalid));
        let edited = super::apply(Some(&base), &body, &attribution)
            .unwrap()
            .unwrap();
        assert!(valid(&edited));
        assert_eq!(
            edited["entries"][&key],
            json!({
                "title": "Owner title", "pinned": true, "removed": true,
                "agentTitle": {"value": "Agent title", "agent": agent},
                "status": {"value": "ci-running", "agent": agent}
            })
        );
        let other = json!({"id":"50000000-0000-1000-8000-000000000002", "name":"Other"});
        let updated = super::apply(
            Some(&edited),
            &json!({"key": key, "op": "agentUpdate", "status": "merged"}),
            &json!({"displayAgent": other}),
        )
        .unwrap()
        .unwrap();
        assert_eq!(
            updated["entries"][&key]["agentTitle"],
            edited["entries"][&key]["agentTitle"]
        );
        assert_eq!(
            updated["entries"][&key]["status"],
            json!({"value":"merged", "agent":other})
        );
        for extra in [
            json!({"status": "unknown"}),
            json!({"status": "merged", "agent": other}),
            json!({}),
        ] {
            let mut invalid = json!({"key": key, "op": "agentUpdate"});
            invalid
                .as_object_mut()
                .unwrap()
                .extend(extra.as_object().unwrap().clone());
            assert_eq!(
                super::apply(Some(&base), &invalid, &attribution),
                Err(Fault::Invalid)
            );
        }
    }

    fn key(index: usize) -> String {
        format!("url:{index:064x}")
    }

    #[test]
    fn only_restore_clears_a_removal() {
        let key = key(1);
        let body = |op| json!({"key": key, "op": op});
        let removed = apply(None, &body("remove")).unwrap().unwrap();
        let renamed = apply(
            Some(&removed),
            &json!({"key": key, "op": "rename", "title": "A title"}),
        )
        .unwrap()
        .unwrap();
        let pinned = apply(Some(&renamed), &body("pin")).unwrap().unwrap();
        assert_eq!(
            pinned["entries"][&key],
            json!({"title": "A title", "pinned": true, "removed": true})
        );
        let restored = apply(Some(&pinned), &body("restore")).unwrap().unwrap();
        assert_eq!(
            restored["entries"][&key],
            json!({"title": "A title", "pinned": true})
        );
        assert_eq!(apply(Some(&removed), &body("restore")), Ok(None));
    }

    #[test]
    fn removing_a_resource_discards_agent_fields_without_losing_owner_overrides() {
        let key = key(1);
        let agent = json!({"id": "50000000-0000-1000-8000-000000000001", "name": "Agent"});
        let base = json!({"version": 1, "entries": {(&key): {
            "title": "Owner title", "pinned": true,
            "agentTitle": {"value": "Agent title", "agent": agent},
            "status": {"value": "merged", "agent": agent}
        }}});
        let removed = apply(Some(&base), &json!({"key": key, "op": "remove"}))
            .unwrap()
            .unwrap();
        assert_eq!(
            removed["entries"][&key],
            json!({"title": "Owner title", "pinned": true, "removed": true})
        );
        assert!(
            closed::canonical(&removed).unwrap().len() < closed::canonical(&base).unwrap().len()
        );
        let restored = apply(Some(&removed), &json!({"key": key, "op": "restore"}))
            .unwrap()
            .unwrap();
        assert_eq!(
            restored["entries"][&key],
            json!({"title": "Owner title", "pinned": true})
        );
    }

    #[test]
    fn capacity_refuses_new_entries_and_allows_restoration() {
        let mut entries = serde_json::Map::new();
        for index in 0..MAX_ENTRIES {
            entries.insert(key(index), json!({"removed": true}));
        }
        let full = json!({"version": 1, "entries": entries});
        assert!(valid(&full));
        let new = json!({"key": key(MAX_ENTRIES), "op": "remove"});
        assert_eq!(apply(Some(&full), &new), Err(Fault::Capacity));
        let shrunk = apply(Some(&full), &json!({"key": key(0), "op": "restore"}))
            .unwrap()
            .unwrap();
        assert!(apply(Some(&shrunk), &new).is_ok());
        assert_eq!(
            apply(
                None,
                &json!({"key": key(0), "op": "rename", "title": "é".repeat(65)})
            ),
            Err(Fault::Capacity)
        );
    }

    #[test]
    fn version_keys_and_sparse_records_are_closed() {
        let key = key(1);
        for value in [
            json!({"version": 2, "entries": {(&key): {"removed": true}}}),
            json!({"version": 1, "entries": {(&key): {}}}),
            json!({"version": 1, "entries": {(&key): {"pinned": false}}}),
            json!({"version": 1, "entries": {(&key): {"title": "   "}}}),
            json!({"version": 1, "entries": {(&key): {"other": true}}}),
            json!({"version": 1, "entries": {"raw-url": {"removed": true}}}),
            json!({"version": 1, "entries": {}}),
        ] {
            assert!(!valid(&value), "{value}");
        }
        assert_eq!(
            validate_action(&json!({"key": key, "op": "pin", "removed": false})),
            Err(Fault::Invalid)
        );
        let entries: serde_json::Map<_, _> = (0..MAX_ENTRIES)
            .map(|index| {
                (
                    self::key(index),
                    json!({"title": "a".repeat(MAX_TITLE_BYTES)}),
                )
            })
            .collect();
        assert!(!valid(&json!({"version": 1, "entries": entries})));
    }
}
