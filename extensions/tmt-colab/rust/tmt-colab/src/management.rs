//! Strict local management inputs. Admission precedes the owner engine; DTOs never
//! carry machine-computed cuts, baselines, wraps or published epoch keys.
use serde::{Deserialize, Serialize};
use serde_json::Value;
use tmt_colab_model::{auth, bounded::List, crypto, framing, payload, values};

pub use crate::transitions::Code;
#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum Storage {
    Freed,
    Pending,
    Unsupported,
    Unknown,
}
impl Storage {
    pub fn message(self) -> String {
        match self {
            Self::Freed => "✓ File data freed. A small fixed record remains.".into(),
            Self::Pending => "… File data will be freed when Remote reconnects.".into(),
            Self::Unsupported => format!(
                "! File data not freed.\n{}",
                tmt_extension_objects::unsupported_hint()
            ),
            Self::Unknown => {
                "! File data not confirmed freed. Colab checks again when Remote reconnects.".into()
            }
        }
    }
}

pub const PATH: &str = "/api/management";
pub const LOCAL_PATH: &str = "/.tmt/colab/management";
const PAYLOAD_BYTES: usize = 16 * 1024;
/// A template selector is a name (at most 40 characters) or a page ID.
const TEMPLATE_SELECTOR_BYTES: usize = 64;
type Result<T> = std::result::Result<T, Code>;
type Syntax<T> = tmt_colab_model::Result<T>;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Envelope {
    request: String,
    payload: String,
    signature: String,
}
/// Root-authorized IPC input. Only the private socket admits this route; Remote
/// refuses its reserved subtree. No fabricated browser device or trusted header.
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Local {
    space: String,
    page: String,
    expected_revision: String,
    operation_id: String,
    operation: String,
    payload: String,
    /// The TMT caller a local command ran as, recorded beside a page delete (#6739).
    #[serde(default)]
    actor: Option<String>,
}

/// A fully parsed selection. Only the service's live authorization plus the
/// engine's atomic revision/receipt fence may turn this into owner statements.
struct Command {
    page: String,
    operation_id: String,
    expected_revision: u64,
    transport_digest: [u8; 32],
    action: Action,
    /// Who sent it: a browser's verified sender device, or a local command and its caller.
    sender: Sender,
}
enum Sender {
    Device(String),
    Local(Option<String>),
}
enum Action {
    Create(Create),
    Advance,
    Share(payload::ShareMode),
    History(payload::HistoryMode),
    Retention(payload::Days),
    /// Display-only projects, applied with no statement (contract: Projects): whole-set replacements
    /// of the named pages' projects, or one change to the space's projects.
    Projects(Vec<(String, Vec<String>)>),
    Project(crate::projects::Change),
    WorkOrder(WorkOrderMove),
    OrderShow(String),
    /// Display-only pin of the request's page (contract: Pins).
    Pin(bool),
    Archive,
    Unarchive,
    Delete,
    MemberAdd(payload::MemberAdd),
    MemberRemove(MemberScope),
    MemberRole(RoleScope),
    LinkAdd(Link),
    LinkRemove(Reset),
    /// The owner device's new page (#5076): the serve resolves the
    /// template, and its source and layout, itself.
    New(NewPage),
    /// The serving machine's default template (#5077): a selector, or none for `starter`.
    DefaultTemplate(Option<String>),
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct WorkOrderMove {
    action: String,
    name: String,
    revision: i64,
    item: String,
    position: crate::store::project_orders::Position,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct TemplateDefault {
    #[serde(deserialize_with = "nullable_text")]
    template: Option<String>,
}
fn nullable_text<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<String>, D::Error> {
    Option::<String>::deserialize(d)
}
fn optional_string<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<String>, D::Error> {
    String::deserialize(d).map(Some)
}
fn new_owner<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<Value>, D::Error> {
    let owner = Value::deserialize(d)?;
    crate::question_registry::validate_agent(&owner)
        .map_err(|_| serde::de::Error::custom("invalid owner"))?;
    Ok(Some(owner))
}
/// The payload of `page.new`: what the browser chooses, and nothing the template brings.
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct NewPage {
    #[serde(default, deserialize_with = "optional_string")]
    kind: Option<String>,
    #[serde(default, deserialize_with = "optional_string")]
    team: Option<String>,
    #[serde(default, deserialize_with = "optional_string")]
    parent_page_id: Option<String>,
    #[serde(default, deserialize_with = "new_owner")]
    owner: Option<Value>,
    /// The saved agent whose own page this is (#7522): only agent-page sync, a local command,
    /// names one.
    #[serde(default, deserialize_with = "new_owner")]
    agent: Option<Value>,
    page_id: String,
    title: String,
    /// A template selector: a compiled name, a user template's name, or a template page's ID.
    /// Absent, the page is a page of blocks, as `page create` makes by default (#6707).
    #[serde(default)]
    template: Option<String>,
    /// The project the page starts in: the page list's view of one project (#6707).
    #[serde(default)]
    project: Option<String>,
    #[serde(default, deserialize_with = "creator_selection")]
    creator: Option<Value>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct MemberScope {
    member_id: String,
    pages: List<String, 256>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct RoleScope {
    member_id: String,
    role: payload::Role,
    pages: List<String, 256>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Link {
    link_id: String,
    role: payload::Role,
    pages: List<String, 256>,
    seed: String,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Reset {
    link_id: String,
    pages: List<String, 256>,
    // Required even for removal: no omitted/null ambiguity in frozen requests.
    #[serde(deserialize_with = "required_option")]
    replacement: Option<Link>,
}
fn required_option<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<Link>, D::Error> {
    Option::deserialize(d)
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Create {
    #[serde(default, deserialize_with = "present_text")]
    project: Option<String>,
    #[serde(default, deserialize_with = "creator_selection")]
    creator: Option<Value>,
    #[serde(default, deserialize_with = "present_text")]
    template: Option<String>,
    /// The page of a user template that `template` names; absent for a compiled template.
    #[serde(default, deserialize_with = "present_text")]
    template_page: Option<String>,
    #[serde(default, deserialize_with = "present_text")]
    page_type: Option<String>,
    #[serde(default, deserialize_with = "creation_recipient")]
    creation_recipient: Option<crate::decoder::CreationRecipient>,
    #[serde(default, deserialize_with = "page_layout")]
    layout: Option<crate::decoder::PageLayout>,
    page_id: String,
    title: String,
    source: String,
    #[serde(default, deserialize_with = "present_text")]
    publisher_agent: Option<String>,
}
fn creator_selection<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<Value>, D::Error> {
    let value = Value::deserialize(d)?;
    // The actual owner stamps attribution only after admitting the create operation.
    crate::question_registry::validate_creator_selection(&value)
        .map_err(|_| serde::de::Error::custom("Invalid creator selection"))?;
    Ok(Some(value))
}
fn creation_recipient<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<crate::decoder::CreationRecipient>, D::Error> {
    let value = crate::decoder::CreationRecipient::deserialize(d)?;
    if !value.valid() {
        return Err(serde::de::Error::custom("Invalid creation recipient"));
    }
    Ok(Some(value))
}
fn page_layout<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<crate::decoder::PageLayout>, D::Error> {
    let value = crate::decoder::PageLayout::deserialize(d)?;
    if !value.valid() {
        return Err(serde::de::Error::custom("Invalid page layout"));
    }
    Ok(Some(value))
}
fn present_text<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<String>, D::Error> {
    // Missing is optional; a present null or wrong type is not text.
    String::deserialize(d).map(Some)
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct PageProjects {
    page_id: String,
    projects: Vec<String>,
}
/// The payload of `page.pin`: the page it names is the request's own.
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct PagePin {
    page_id: String,
    pinned: bool,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ProjectChanges {
    pages: List<PageProjects, { crate::limits::PROJECT_REQUEST_PAGES }>,
}
/// The action of a `project.manage` payload, read before the rest of it.
#[derive(Deserialize)]
struct ProjectAction {
    action: String,
}
/// The payload of `project.manage` with `action` `"pins"`: the owner's whole pinned-project list.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ProjectPins {
    #[allow(dead_code)]
    action: String,
    names: List<String, { crate::limits::SPACE_PROJECTS }>,
}
/// The payload of `project.manage`: `to` belongs to a rename and to nothing else.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ProjectManage {
    action: String,
    name: String,
    #[serde(default, deserialize_with = "present_text")]
    to: Option<String>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ProjectPrefix {
    action: String,
    name: String,
    prefix: String,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Share {
    page_id: String,
    mode: payload::ShareMode,
}
fn typed<T: serde::de::DeserializeOwned>(bytes: &[u8]) -> Syntax<T> {
    serde_json::from_slice(bytes).map_err(|_| tmt_colab_model::Invalid)
}
fn pages(pages: &[String], initiating: Option<&str>) -> Syntax<()> {
    framing::id_list(&pages.iter().map(String::as_str).collect::<Vec<_>>(), false)?;
    for page in pages {
        values::generated_id(page)?;
    }
    if pages.is_empty() || initiating.is_some_and(|id| !pages.iter().any(|p| p == id)) {
        return Err(tmt_colab_model::Invalid);
    }
    Ok(())
}
fn link(value: &Link, initiating: Option<&str>) -> Syntax<()> {
    values::generated_id(&value.link_id)?;
    pages(value.pages.as_slice(), initiating)?;
    let mut seed = values::binary(&value.seed, 32)?;
    let valid = seed.len() == 32;
    seed.fill(0);
    if !valid {
        return Err(tmt_colab_model::Invalid);
    }
    Ok(())
}
fn action(operation: &str, bytes: &[u8], page: &str) -> Syntax<Action> {
    if bytes.len() > PAYLOAD_BYTES {
        return Err(tmt_colab_model::Invalid);
    }
    Ok(match operation {
        "epoch.advance" | "page.archive" | "page.unarchive" | "page.delete" => {
            let value: payload::Page = typed(bytes)?;
            if value.page_id != page {
                return Err(tmt_colab_model::Invalid);
            }
            match operation {
                "epoch.advance" => Action::Advance,
                "page.archive" => Action::Archive,
                "page.unarchive" => Action::Unarchive,
                _ => Action::Delete,
            }
        }
        "page.share" => {
            let value: Share = typed(bytes)?;
            if value.page_id != page {
                return Err(tmt_colab_model::Invalid);
            }
            Action::Share(value.mode)
        }
        "page.history" => {
            let value: payload::PageHistory = typed(bytes)?;
            if value.page_id != page {
                return Err(tmt_colab_model::Invalid);
            }
            Action::History(value.mode)
        }
        "retention.set" => {
            let value: payload::RetentionSet = typed(bytes)?;
            if value.page_id != page {
                return Err(tmt_colab_model::Invalid);
            }
            if let payload::Days::Count(n) = value.days {
                values::time(n)?;
                if n == 0 {
                    return Err(tmt_colab_model::Invalid);
                }
            }
            Action::Retention(value.days)
        }
        "page.projects" => {
            let value: ProjectChanges = typed(bytes)?;
            let ids: Vec<String> = value
                .pages
                .as_slice()
                .iter()
                .map(|change| change.page_id.clone())
                .collect();
            pages(&ids, Some(page))?;
            if value
                .pages
                .as_slice()
                .iter()
                .flat_map(|change| &change.projects)
                .any(|name| !crate::projects::valid(name))
            {
                return Err(tmt_colab_model::Invalid);
            }
            Action::Projects(
                value
                    .pages
                    .as_slice()
                    .iter()
                    .map(|change| (change.page_id.clone(), change.projects.clone()))
                    .collect(),
            )
        }
        "page.pin" => {
            let value: PagePin = typed(bytes)?;
            if value.page_id != page {
                return Err(tmt_colab_model::Invalid);
            }
            Action::Pin(value.pinned)
        }
        "project.manage" => {
            use crate::projects::{Change, valid};
            if page != auth::SPACE_SCOPE_PAGE {
                return Err(tmt_colab_model::Invalid);
            }
            let tag: ProjectAction = typed(bytes)?;
            if tag.action == "order-show" {
                #[derive(Deserialize)]
                #[serde(deny_unknown_fields)]
                struct Show {
                    action: String,
                    name: String,
                }
                let value: Show = typed(bytes)?;
                if value.action != "order-show" || !valid(&value.name) {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::OrderShow(value.name));
            }
            if tag.action == "order-move" {
                let value: WorkOrderMove = typed(bytes)?;
                let valid_item = |item: &str| {
                    let (page, block) = item
                        .split_once(':')
                        .map_or((item, None), |(p, b)| (p, Some(b)));
                    values::generated_id(page).is_ok()
                        && block.is_none_or(|b| values::generated_id(b).is_ok())
                };
                if value.action != "order-move"
                    || !valid(&value.name)
                    || !(0..=9_007_199_254_740_991).contains(&value.revision)
                    || !valid_item(&value.item)
                    || matches!(&value.position, crate::store::project_orders::Position::Before(id) if !valid_item(id))
                {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::WorkOrder(value));
            }
            if tag.action == "pins" {
                let value: ProjectPins = typed(bytes)?;
                let names = value.names.as_slice();
                if names.iter().any(|name| !valid(name)) {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::Project(Change::Pins(names.to_vec())));
            }
            if tag.action == "create-with-prefix" {
                let value: ProjectPrefix = typed(bytes)?;
                if !valid(&value.name) {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::Project(Change::CreateWithPrefix {
                    name: value.name,
                    prefix: value.prefix,
                }));
            }
            if tag.action == "prefix" {
                let value: ProjectPrefix = typed(bytes)?;
                if value.action != "prefix" || !valid(&value.name) {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::Project(Change::Prefix {
                    name: value.name,
                    prefix: value.prefix,
                }));
            }
            if tag.action == "repository" {
                #[derive(Deserialize)]
                #[serde(deny_unknown_fields)]
                struct Repository {
                    action: String,
                    name: String,
                    repo: Option<String>,
                }
                let value: Repository = typed(bytes)?;
                if value.action != "repository"
                    || !valid(&value.name)
                    || value
                        .repo
                        .as_deref()
                        .is_some_and(|v| !crate::projects::valid_repository(v))
                {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::Project(Change::Repository {
                    name: value.name,
                    repo: value.repo,
                }));
            }
            if tag.action == "release-tag-prefix" {
                let value: ProjectPrefix = typed(bytes)?;
                if !valid(&value.name)
                    || (!value.prefix.is_empty()
                        && !crate::projects::valid_release_tag_prefix(&value.prefix))
                {
                    return Err(tmt_colab_model::Invalid);
                }
                return Ok(Action::Project(Change::ReleaseTagPrefix {
                    name: value.name,
                    prefix: (!value.prefix.is_empty()).then_some(value.prefix),
                }));
            }
            let value: ProjectManage = typed(bytes)?;
            let named = |name: &String| valid(name).then(|| name.clone());
            let name = named(&value.name).ok_or(tmt_colab_model::Invalid)?;
            Action::Project(match (value.action.as_str(), value.to.as_ref()) {
                ("create", None) => Change::Create(name),
                ("delete", None) => Change::Delete(name),
                ("rename", Some(to)) if *to != name => Change::Rename {
                    to: named(to).ok_or(tmt_colab_model::Invalid)?,
                    from: name,
                },
                _ => return Err(tmt_colab_model::Invalid),
            })
        }
        "member.add" => {
            let value: payload::MemberAdd = typed(bytes)?;
            values::generated_id(&value.member_id)?;
            pages(value.pages.as_slice(), Some(page))?;
            let sign: [u8; 32] = values::binary(&value.sign_key, 32)?
                .try_into()
                .map_err(|_| tmt_colab_model::Invalid)?;
            crypto::public_key(&sign)?;
            let enc = values::binary(&value.enc_key, 32)?;
            if enc.len() != 32 || enc.iter().all(|b| *b == 0) {
                return Err(tmt_colab_model::Invalid);
            }
            Action::MemberAdd(value)
        }
        "member.remove" => {
            let value: MemberScope = typed(bytes)?;
            values::generated_id(&value.member_id)?;
            pages(value.pages.as_slice(), Some(page))?;
            Action::MemberRemove(value)
        }
        "member.role" => {
            let value: RoleScope = typed(bytes)?;
            values::generated_id(&value.member_id)?;
            pages(value.pages.as_slice(), Some(page))?;
            Action::MemberRole(value)
        }
        "link.add" => {
            let value: Link = typed(bytes)?;
            link(&value, Some(page))?;
            Action::LinkAdd(value)
        }
        auth::PAGE_NEW => {
            if page != auth::SPACE_SCOPE_PAGE {
                return Err(tmt_colab_model::Invalid);
            }
            let mut value: NewPage = typed(bytes)?;
            values::generated_id(&value.page_id)?;
            value.title = crate::subpage_create::title(&Value::String(value.title))
                .map_err(|_| tmt_colab_model::Invalid)?
                .to_owned();
            if let Some(parent) = &value.parent_page_id {
                values::generated_id(parent)?;
            }
            if value
                .kind
                .as_deref()
                .is_some_and(|k| !matches!(k, "blocks" | "html") || value.template.is_some())
                || value.team.as_ref().is_some_and(|team| {
                    !crate::page_state::valid_team(&Value::String(team.clone()))
                })
                || value.title.len() > crate::decoder::BASELINE_TITLE_BYTES
                || value
                    .template
                    .as_ref()
                    .is_some_and(|t| t.is_empty() || t.len() > TEMPLATE_SELECTOR_BYTES)
                || value
                    .project
                    .as_deref()
                    .is_some_and(|name| !crate::projects::valid(name))
            {
                return Err(tmt_colab_model::Invalid);
            }
            Action::New(value)
        }
        auth::TEMPLATE_DEFAULT => {
            if page != auth::SPACE_SCOPE_PAGE {
                return Err(tmt_colab_model::Invalid);
            }
            let value: TemplateDefault = typed(bytes)?;
            if value
                .template
                .as_deref()
                .is_some_and(|t| t.is_empty() || t.len() > TEMPLATE_SELECTOR_BYTES)
            {
                return Err(tmt_colab_model::Invalid);
            }
            Action::DefaultTemplate(value.template)
        }
        "link.remove" => {
            let value: Reset = typed(bytes)?;
            values::generated_id(&value.link_id)?;
            pages(value.pages.as_slice(), Some(page))?;
            if let Some(replacement) = &value.replacement {
                link(replacement, None)?;
            }
            Action::LinkRemove(value)
        }
        _ => return Err(tmt_colab_model::Invalid),
    })
}
impl Command {
    /// The caller first obtains this key and sender from current Registration
    /// admission, never from the envelope or a browser-selected public key.
    fn browser(
        body: &[u8],
        space: &str,
        sender: &str,
        signer: &[u8; 32],
        now: u64,
    ) -> Result<Self> {
        let (request, payload, signature) = (|| -> Syntax<_> {
            if body.len() > crate::limits::HTTP_BODY_BYTES {
                return Err(tmt_colab_model::Invalid);
            }
            let value: Envelope = typed(body)?;
            let request = values::binary(&value.request, 1024)?;
            let payload = values::binary(&value.payload, PAYLOAD_BYTES)?;
            let signature: [u8; 64] = values::binary(&value.signature, 64)?
                .try_into()
                .map_err(|_| tmt_colab_model::Invalid)?;
            values::time(now)?;
            Ok((request, payload, signature))
        })()
        .map_err(|_| Code::Invalid)?;
        let decoded = auth::decode_management(&request, &payload).map_err(|_| Code::Invalid)?;
        if decoded.space != space || decoded.sender_device != sender {
            return Err(Code::Denied);
        }
        crypto::verify_signature(signer, &request, &signature).map_err(|_| Code::Denied)?;
        if now < decoded.issued_at || now >= decoded.expires_at {
            return Err(Code::Expired);
        }
        let selected =
            action(decoded.operation, &payload, decoded.page).map_err(|_| Code::Invalid)?;
        let digest = crypto::digest(
            &framing::frame(&[
                b"tmt-colab-management-transport-v1",
                &request,
                &payload,
                &signature,
            ])
            .map_err(|_| Code::Invalid)?,
        );
        Ok(Self {
            page: decoded.page.into(),
            operation_id: decoded.operation_id.into(),
            expected_revision: auth::management_revision(
                decoded.operation,
                decoded.expected_revision,
            )
            .map_err(|_| Code::Invalid)?
            .unwrap_or(0),
            transport_digest: digest,
            action: selected,
            sender: Sender::Device(sender.to_owned()),
        })
    }
    fn local(body: &[u8], space: &str) -> Result<Self> {
        let (selected_space, value) = (|| -> Syntax<_> {
            if body.len() > crate::limits::http_body_bytes(LOCAL_PATH) {
                return Err(tmt_colab_model::Invalid);
            }
            let value: Local = typed(body)?;
            values::space_id(&value.space)?;
            values::generated_id(&value.page)?;
            values::generated_id(&value.operation_id)?;
            if value
                .actor
                .as_deref()
                .is_some_and(|name| !crate::decoder::valid_publisher_agent(name))
            {
                return Err(tmt_colab_model::Invalid);
            }
            let creating = value.operation == "page.create";
            let revision = if matches!(
                value.operation.as_str(),
                "page.projects" | "project.manage" | "page.pin" | auth::PAGE_NEW
            ) {
                auth::management_revision(&value.operation, &value.expected_revision)?.unwrap_or(0)
            } else {
                values::decimal(&value.expected_revision, creating)?
            };
            let cap = if creating {
                crate::limits::LOCAL_CREATE_PAYLOAD_BYTES
            } else {
                PAYLOAD_BYTES
            };
            let payload = values::binary(&value.payload, cap)?;
            let selected = if creating {
                let create: Create = typed(&payload)?;
                if create.page_id != value.page
                    || create
                        .project
                        .as_deref()
                        .is_some_and(|name| !crate::projects::valid(name))
                    || (create.page_type.as_deref() == Some("shell") && create.project.is_some())
                    || create.title.is_empty()
                    || create.title.len() > crate::decoder::BASELINE_TITLE_BYTES
                    || create.source.len() > crate::decoder::BASELINE_BYTES
                    || create.page_type.as_deref().is_some_and(|kind| {
                        !matches!(kind, "shell" | "blocks") || !create.source.is_empty()
                    })
                    || create
                        .publisher_agent
                        .as_deref()
                        .is_some_and(|v| !crate::decoder::valid_publisher_agent(v))
                {
                    return Err(tmt_colab_model::Invalid);
                }
                Action::Create(create)
            } else {
                action(&value.operation, &payload, &value.page)?
            };
            let digest = crypto::digest(&framing::frame(&[
                b"tmt-colab-local-management-transport-v1",
                body,
            ])?);
            Ok((
                value.space,
                Self {
                    page: value.page,
                    operation_id: value.operation_id,
                    expected_revision: revision,
                    transport_digest: digest,
                    action: selected,
                    sender: Sender::Local(value.actor),
                },
            ))
        })()
        .map_err(|_| Code::Invalid)?;
        if selected_space != space {
            return Err(Code::Denied);
        }
        Ok(value)
    }
}
pub fn status(code: Code) -> u16 {
    match code {
        Code::Invalid => 400,
        Code::Denied | Code::Expired => 403,
        Code::TeamTaken
        | Code::Conflict
        | Code::StaleHead
        | Code::TemplateChanged
        | Code::PrefixIssued => 409,
        Code::Capacity | Code::Unavailable => 503,
    }
}

/// Committed management bytes and lifecycle work for the sync and object owners.
/// Replayed archive/restore operations must not end fresh peers; delete cleanup is idempotent.
pub struct Applied {
    pub body: Vec<u8>,
    pub resync_page: Option<String>,
    pub deleted_page: Option<String>,
    /// Pages whose authority this change moved, for the cloud worker to look at again. Empty for
    /// a replay and for a deletion.
    pub touched: Vec<String>,
}

pub fn browser(
    service: &mut crate::registration::Registration,
    space: &str,
    context: Option<&str>,
    body: &[u8],
    now: u64,
) -> Result<Applied> {
    let (sender, signer) = service
        .management_device(context, now)
        .map_err(|code| match code {
            crate::registration::Code::Invalid => Code::Invalid,
            crate::registration::Code::Denied => Code::Denied,
            crate::registration::Code::Expired => Code::Expired,
            crate::registration::Code::Conflict => Code::Conflict,
            crate::registration::Code::Unavailable | crate::registration::Code::Capacity => {
                Code::Unavailable
            }
        })?;
    apply(
        service,
        Command::browser(body, space, &sender, &signer, now)?,
        true,
        now,
    )
}
/// Offline callers use this same root-authorized service after taking the owner
/// lifecycle lock. Socket callers use it only on LOCAL_PATH under the sync lock.
pub fn local(
    service: &mut crate::registration::Registration,
    space: &str,
    body: &[u8],
    now: u64,
) -> Result<Applied> {
    apply(service, Command::local(body, space)?, false, now)
}
fn role(value: &payload::Role) -> &'static str {
    match value {
        payload::Role::Viewer => "viewer",
        payload::Role::Commenter => "commenter",
        payload::Role::Editor => "editor",
    }
}
fn link_spec<'a>(value: &'a Link, seed: &'a [u8; 32]) -> crate::transitions::LinkSpec<'a> {
    crate::transitions::LinkSpec {
        id: &value.link_id,
        seed,
        role: role(&value.role),
        pages: value.pages.as_slice().to_vec(),
    }
}
fn apply(
    service: &mut crate::registration::Registration,
    command: Command,
    scoped: bool,
    now: u64,
) -> Result<Applied> {
    use crate::transitions::{
        DeleteActor, HistoryMode, LinkAction, MemberAction, OwnerAction, OwnerRequest, Publication,
        RequestScope, ShareMode,
    };
    if let Action::New(new) = &command.action {
        return new_page(service, &command, new, now);
    }
    if let Action::DefaultTemplate(template) = &command.action {
        return default_template(service, &command, template.as_deref());
    }
    if let Action::OrderShow(name) = &command.action {
        let (order, labels) = service.show_work_order(name).map_err(|_| Code::Invalid)?;
        let mut reply =
            serde_json::json!({"operationId":command.operation_id,"projectOrder":order});
        if !scoped {
            reply["itemDetails"] = serde_json::Value::Array(labels);
        }
        let body = serde_json::to_vec(&reply).map_err(|_| Code::Unavailable)?;
        return Ok(Applied {
            body,
            resync_page: None,
            deleted_page: None,
            touched: Vec::new(),
        });
    }
    if let Action::WorkOrder(value) = &command.action {
        use crate::store::project_orders::MoveOutcome;
        let result = service
            .change_work_order(&value.name, value.revision, &value.item, &value.position)
            .map_err(|e| match e.downcast_ref::<crate::store::Fault>() {
                Some(crate::store::Fault::Invalid) => Code::Invalid,
                Some(crate::store::Fault::Capacity) => Code::Capacity,
                _ => Code::Unavailable,
            })?;
        let (conflict, order) = match result {
            MoveOutcome::Saved(order) => (false, order),
            MoveOutcome::Conflict(order) => (true, order),
        };
        return Ok(Applied {
            body: serde_json::to_vec(&serde_json::json!({"operationId":command.operation_id,"conflict":conflict,"projectOrder":order})).map_err(|_| Code::Unavailable)?,
            resync_page: None,
            deleted_page: None,
            touched: Vec::new(),
        });
    }
    // Projects are display-only owner-store state: no statement, no revision (the signed field is empty), no receipt.
    if let Some(head) = match &command.action {
        Action::Projects(changes) => Some(service.set_projects(changes)),
        Action::Project(change) => Some(service.manage_project(change)),
        Action::Pin(pinned) => Some(service.set_pinned(&command.page, *pinned)),
        _ => None,
    } {
        let head = head.map_err(|error| error.code)?;
        let reply = serde_json::json!({"operationId":command.operation_id,
            "membershipHead":{"revision":head.revision.to_string(),"statementHash":values::encode_binary(&head.hash)}});
        return Ok(Applied {
            body: serde_json::to_vec(&reply).map_err(|_| Code::Unavailable)?,
            resync_page: None,
            deleted_page: None,
            touched: Vec::new(),
        });
    }
    let selected_pages = match &command.action {
        Action::MemberAdd(v) => v.pages.as_slice(),
        Action::MemberRemove(v) => v.pages.as_slice(),
        Action::MemberRole(v) => v.pages.as_slice(),
        Action::LinkAdd(v) => v.pages.as_slice(),
        Action::LinkRemove(v) => v.pages.as_slice(),
        _ => std::slice::from_ref(&command.page),
    };
    let scope = scoped.then(|| RequestScope {
        initiating_page: command.page.clone(),
        affected_pages: selected_pages.to_vec(),
    });
    let seed_text = match &command.action {
        Action::LinkAdd(v) => Some(v.seed.as_str()),
        Action::LinkRemove(v) => v.replacement.as_ref().map(|r| r.seed.as_str()),
        _ => None,
    };
    let mut seed: [u8; 32] = if let Some(value) = seed_text {
        values::binary(value, 32)
            .map_err(|_| Code::Invalid)?
            .try_into()
            .map_err(|_| Code::Invalid)?
    } else {
        [0; 32]
    };

    let action = match &command.action {
        Action::Create(v) if v.page_type.is_some() => {
            if v.creator.is_some() || v.template.is_some() || v.template_page.is_some() {
                return Err(Code::Invalid);
            }
            if v.layout.is_some() {
                return Err(Code::Invalid);
            }
            let (page, title) = (&v.page_id, &v.title);
            let (publisher_agent, creation_recipient) =
                (v.publisher_agent.as_deref(), v.creation_recipient.as_ref());
            if v.page_type.as_deref() == Some("blocks") {
                OwnerAction::CreateBlocks {
                    work_fields: None,
                    creator: None,
                    page,
                    title,
                    project: v.project.as_deref(),
                    publisher_agent,
                    creation_recipient,
                }
            } else {
                OwnerAction::CreateShell {
                    page,
                    title,
                    publisher_agent,
                    creation_recipient,
                }
            }
        }
        Action::Create(v) => OwnerAction::Create {
            work_fields: None,
            page: &v.page_id,
            title: &v.title,
            project: v.project.as_deref(),
            source: &v.source,
            publisher_agent: v.publisher_agent.as_deref(),
            creation_recipient: v.creation_recipient.as_ref(),
            creator: v.creator.as_ref(),
            template: v.template.as_deref(),
            template_page: v.template_page.as_deref(),
            layout: v.layout.as_ref(),
        },
        Action::Advance => OwnerAction::EpochAdvance {
            page: &command.page,
        },
        Action::Archive => OwnerAction::Archive {
            page: &command.page,
        },
        Action::Unarchive => OwnerAction::Unarchive {
            page: &command.page,
        },
        Action::Delete => OwnerAction::Delete {
            page: &command.page,
            by: match &command.sender {
                Sender::Device(id) => DeleteActor::Device(id),
                Sender::Local(name) => DeleteActor::Cli(name.as_deref()),
            },
        },
        Action::Share(mode) => OwnerAction::Share {
            page: &command.page,
            mode: match mode {
                payload::ShareMode::Private => ShareMode::Private,
                payload::ShareMode::Link => ShareMode::Link,
                payload::ShareMode::Public => ShareMode::Public,
            },
            publication: Publication::Loopback,
        },
        Action::History(mode) => OwnerAction::History {
            page: &command.page,
            mode: match mode {
                payload::HistoryMode::Shared => HistoryMode::Shared,
                payload::HistoryMode::Current => HistoryMode::Current,
            },
        },
        Action::Retention(days) => OwnerAction::Retention {
            page: &command.page,
            days: match days {
                payload::Days::Forever => None,
                payload::Days::Count(n) => Some(*n),
            },
        },
        Action::Projects(_)
        | Action::Project(_)
        | Action::OrderShow(_)
        | Action::WorkOrder(_)
        | Action::Pin(_)
        | Action::New(_)
        | Action::DefaultTemplate(_) => {
            return Err(Code::Invalid);
        }
        Action::MemberAdd(v) => {
            OwnerAction::Member(MemberAction::Add(crate::store::owner::Recipient {
                kind: "member".into(),
                id: v.member_id.clone(),
                role: Some(role(&v.role).into()),
                signing_key: values::binary(&v.sign_key, 32)
                    .map_err(|_| Code::Invalid)?
                    .try_into()
                    .map_err(|_| Code::Invalid)?,
                encryption_key: values::binary(&v.enc_key, 32)
                    .map_err(|_| Code::Invalid)?
                    .try_into()
                    .map_err(|_| Code::Invalid)?,
                pages: v.pages.as_slice().to_vec(),
                revoked: false,
            }))
        }
        Action::MemberRemove(v) => OwnerAction::Member(MemberAction::Remove {
            member_id: v.member_id.clone(),
        }),
        Action::MemberRole(v) => OwnerAction::Member(MemberAction::Role {
            member_id: v.member_id.clone(),
            role: role(&v.role).into(),
        }),
        Action::LinkAdd(v) => OwnerAction::Link(LinkAction::Add(link_spec(v, &seed))),
        Action::LinkRemove(v) => OwnerAction::Link(if v.replacement.is_some() {
            LinkAction::Reset {
                link_id: &v.link_id,
                replacement: v.replacement.as_ref().map(|v| link_spec(v, &seed)),
            }
        } else {
            LinkAction::Remove {
                link_id: &v.link_id,
            }
        }),
    };
    let result = service.apply_owner(
        OwnerRequest {
            operation_id: &command.operation_id,
            expected_revision: command.expected_revision,
            action,
            transport_digest: Some(command.transport_digest),
            scope,
        },
        now,
    );
    seed.fill(0);
    let applied = result.map_err(|error| error.code)?;
    let mut reply = serde_json::json!({"operationId":command.operation_id,
        "membershipHead":{"revision":applied.head.revision.to_string(),"statementHash":values::encode_binary(&applied.head.hash)}});
    if matches!(command.action, Action::Delete) {
        reply["storage"] = serde_json::json!(Storage::Pending);
    }
    let touched = if applied.replayed || matches!(command.action, Action::Delete) {
        Vec::new()
    } else {
        selected_pages.to_vec()
    };
    Ok(Applied {
        body: serde_json::to_vec(&reply).map_err(|_| Code::Unavailable)?,
        resync_page: (!applied.replayed
            && matches!(command.action, Action::Archive | Action::Unarchive))
        .then(|| command.page.clone()),
        deleted_page: matches!(command.action, Action::Delete).then_some(command.page),
        touched,
    })
}

/// `page.new` (#5076): the page the operation names, made from the template the serve resolves. The
/// page ID is the name-based ID over the space and the operation, so a replay finds its page and is
/// answered with it, without reading the template again; a new operation makes a new page. The
/// template's source and layout come only from the template: a compiled one's, or a user
/// template's page as it is now, with its question agents set to the creator. Nothing is written
/// before the template resolves.
fn new_page(
    service: &mut crate::registration::Registration,
    command: &Command,
    new: &NewPage,
    now: u64,
) -> Result<Applied> {
    use crate::{
        template_catalog::{self, Found},
        transitions::{OwnerAction, OwnerRequest},
    };
    let space = service.space_id().to_owned();
    if new.page_id != crate::subpage_create::new_page_id(&space, &command.operation_id) {
        return Err(Code::Invalid);
    }
    let reply = |head: tmt_colab_model::statement::Head,
                 attached: bool,
                 changed: bool|
     -> Result<Applied> {
        let mut reply = serde_json::json!({"operationId":command.operation_id,"pageId":new.page_id,
            "membershipHead":{"revision":head.revision.to_string(),"statementHash":values::encode_binary(&head.hash)}});
        if new.parent_page_id.is_some() {
            reply["parentAttached"] = Value::Bool(attached);
        }
        Ok(Applied {
            body: serde_json::to_vec(&reply).map_err(|_| Code::Unavailable)?,
            resync_page: new.parent_page_id.clone().filter(|_| changed),
            deleted_page: None,
            touched: Vec::new(),
        })
    };
    // A space with no page yet has no owner head: its first page is made at revision zero.
    let head = service.owner_head().map_err(|_| Code::Unavailable)?;
    if service.page_epoch(&new.page_id).is_some() {
        let head = head.ok_or(Code::Unavailable)?;
        // A replay only observes the link. Never reattach a child moved since creation.
        let attached = new.parent_page_id.as_ref().is_some_and(|parent| {
            service
                .save_source()
                .and_then(|open| open().ok())
                .and_then(|mut src| {
                    crate::page::read_work(&src.store, &src.keyring, parent, &mut src.decoder).ok()
                })
                .is_some_and(|work| work.children.contains(&new.page_id))
        });
        return reply(head, attached, false);
    }
    if new.agent.is_some() && matches!(command.sender, Sender::Device(_)) {
        return Err(Code::Invalid);
    }
    let mut fields = serde_json::json!({});
    if let Some(owner) = &new.owner {
        fields["owner"] = owner.clone();
    }
    if new.team.is_some() || new.parent_page_id.is_some() || new.agent.is_some() {
        let open = service.save_source().ok_or(Code::Unavailable)?;
        let mut src = open().map_err(|_| Code::Unavailable)?;
        // An agent has one page of its own; a page bound since the sync read is a conflict.
        if let Some(agent) = &new.agent {
            crate::work_admission::admit_agent(
                &src.layout,
                &src.store,
                &src.keyring,
                &mut src.decoder,
                &new.page_id,
                agent,
            )
            .map_err(|error| {
                if crate::work_admission::reason(error.as_ref()) == Some("agent-taken") {
                    Code::Conflict
                } else {
                    Code::Unavailable
                }
            })?;
            fields["agent"] = agent.clone();
        }
        if let Some(team) = &new.team {
            crate::work_admission::admit_team(
                &src.layout,
                &src.store,
                &src.keyring,
                &mut src.decoder,
                &new.page_id,
                team,
            )
            .map_err(|error| {
                if crate::work_admission::reason(error.as_ref()) == Some("team-taken") {
                    Code::TeamTaken
                } else {
                    Code::Unavailable
                }
            })?;
            fields["team"] = Value::String(team.clone());
        }
        if let Some(parent) = &new.parent_page_id {
            let live = crate::inspection::active_page_ids(&src.store, &src.keyring)
                .map_err(|_| Code::Unavailable)?;
            if !live.contains(parent)
                || !crate::page::read_work(&src.store, &src.keyring, parent, &mut src.decoder)
                    .map_err(|_| Code::Unavailable)?
                    .fields["team"]
                    .is_string()
            {
                return Err(Code::Invalid);
            }
            crate::work_admission::admit_creation(
                &crate::work_admission::Space {
                    root: &src.root,
                    layout: &src.layout,
                    store: &src.store,
                    key: &src.keyring,
                },
                &mut src.decoder,
                parent,
            )
            .map_err(|_| Code::Conflict)?;
        }
    }
    let work_fields =
        (new.team.is_some() || new.owner.is_some() || new.agent.is_some()).then_some(&fields);
    let html;
    let selected;
    let action = if let Some(template_selector) = &new.template {
        let creator = new
            .creator
            .as_ref()
            .and_then(|creator| creator["agent"]["name"].as_str());
        let open = service.save_source().ok_or(Code::Unavailable)?;
        selected = {
            let mut space = open().map_err(|_| Code::Unavailable)?;
            let catalog = template_catalog::catalog(
                &space.layout,
                &space.store,
                &space.keyring,
                &mut space.decoder,
            )
            .map_err(|_| Code::Unavailable)?;
            let found = catalog.find(template_selector).map_err(find_refusal)?;
            match found {
                Found::BuiltIn(template) => (
                    template.name.to_owned(),
                    None,
                    crate::templates::source_for_creator(
                        &template.source().map_err(|_| Code::Unavailable)?,
                        creator,
                    ),
                    template.layout(),
                ),
                Found::User(user) => {
                    let content = template_catalog::read_user(
                        &space.store,
                        &space.keyring,
                        &mut space.decoder,
                        &user,
                    )
                    .map_err(|_| Code::TemplateChanged)?;
                    let layout = content.layout.ok_or(Code::Invalid)?;
                    let source =
                        crate::templates::rewrite_question_agents(&content.source, creator)
                            .ok_or(Code::Invalid)?;
                    (user.name, Some(user.page), source, layout)
                }
            }
        };
        let (template, template_page, source, layout) = &selected;
        OwnerAction::Create {
            work_fields,
            page: &new.page_id,
            title: &new.title,
            project: new.project.as_deref(),
            source,
            publisher_agent: None,
            creation_recipient: None,
            creator: new.creator.as_ref(),
            template: Some(template),
            template_page: template_page.as_deref(),
            layout: Some(layout),
        }
    } else if new.kind.as_deref() == Some("html") {
        html = crate::subpage_create::child_source(&new.title);
        OwnerAction::Create {
            work_fields,
            page: &new.page_id,
            title: &new.title,
            project: new.project.as_deref(),
            source: &html,
            publisher_agent: None,
            creation_recipient: None,
            creator: new.creator.as_ref(),
            template: None,
            template_page: None,
            layout: Some(&crate::decoder::PageLayout {
                kind: crate::decoder::LayoutKind::Column,
                reason: None,
            }),
        }
    } else {
        OwnerAction::CreateBlocks {
            work_fields,
            page: &new.page_id,
            title: &new.title,
            project: new.project.as_deref(),
            publisher_agent: None,
            creation_recipient: None,
            creator: new.creator.as_ref(),
        }
    };
    let applied = service
        .apply_owner(
            OwnerRequest {
                operation_id: &crate::subpage_create::new_page_create_id(
                    &space,
                    &command.operation_id,
                ),
                expected_revision: head.map_or(0, |head| head.revision),
                action,
                transport_digest: Some(command.transport_digest),
                scope: None,
            },
            now,
        )
        .map_err(|error| error.code)?;
    let Some(parent) = &new.parent_page_id else {
        return reply(applied.head, false, false);
    };
    // Creation is durable. Return its ID even if publishing the independent parent edit fails.
    let attached =
        attach_new_page(service, parent, &new.page_id, &command.operation_id, now).unwrap_or(false);
    reply(applied.head, attached, attached)
}

fn attach_new_page(
    service: &mut crate::registration::Registration,
    parent: &str,
    page: &str,
    operation: &str,
    now: u64,
) -> crate::Result<bool> {
    let open = service
        .save_source()
        .ok_or(crate::page::Fault::Unavailable)?;
    let edit = crate::page::subpage::SubpageEdit {
        page: parent.to_owned(),
        operation_id: crate::subpage_create::new_page_attach_id(service.space_id(), operation),
        action: "subpage.attach".into(),
        body: serde_json::json!({"pageId":page}),
    };
    let crate::page::save::Prepared::Write(write) =
        crate::page::subpage::prepare(&open, &edit, &|| Ok(now))?
    else {
        return Ok(false);
    };
    let commit = service.publish(
        write.job(),
        write.packet(),
        write.chain(),
        now,
        std::time::Instant::now() + crate::limits::PUBLISH_COMBINE,
    )?;
    Ok(matches!(
        commit.committed.record.outcome,
        crate::publication::Outcome::Committed { .. }
    ))
}
/// `template.default` (#5077): the serving machine's default template, written where `template
/// default` writes it. A selector that names no template writes nothing; `starter`, or none, clears
/// the setting. Setting it again is the same change, so a replay answers the same.
/// A template the request names that is unknown or ambiguous is the caller's `INVALID`; a store
/// that could not be read is `UNAVAILABLE`.
fn find_refusal(error: Box<dyn std::error::Error + Send + Sync>) -> Code {
    match error
        .downcast_ref::<crate::template_catalog::Refusal>()
        .map(|refusal| refusal.code())
    {
        Some("COLAB_TEMPLATE_UNKNOWN" | "COLAB_TEMPLATE_AMBIGUOUS") => Code::Invalid,
        _ => Code::Unavailable,
    }
}

fn default_template(
    service: &mut crate::registration::Registration,
    command: &Command,
    template: Option<&str>,
) -> Result<Applied> {
    use crate::template_catalog::{self, Found};
    let open = service.save_source().ok_or(Code::Unavailable)?;
    let mut space = open().map_err(|_| Code::Unavailable)?;
    let found = match template {
        None => Found::BuiltIn(crate::templates::find("starter").expect("starter is compiled")),
        Some(selector) => template_catalog::catalog(
            &space.layout,
            &space.store,
            &space.keyring,
            &mut space.decoder,
        )
        .map_err(|_| Code::Unavailable)?
        .find(selector)
        .map_err(find_refusal)?,
    };
    crate::settings::set_default_template(&space.root, template_catalog::default_setting(&found))
        .map_err(|_| Code::Unavailable)?;
    let reply = serde_json::json!({"operationId":command.operation_id,"default":found.name()});
    Ok(Applied {
        body: serde_json::to_vec(&reply).map_err(|_| Code::Unavailable)?,
        resync_page: None,
        deleted_page: None,
        touched: Vec::new(),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use ed25519_dalek::{Signer, SigningKey};
    use serde_json::{Value, json};
    const SPACE: &str = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    const PAGE: &str = "10000000-0000-4000-8000-000000000001";
    const DEVICE: &str = "20000000-0000-4000-8000-000000000001";
    const OTHER: &str = "20000000-0000-4000-8000-000000000002";
    const OP: &str = "30000000-0000-4000-8000-000000000001";
    /// Projects carry an empty revision field; every other operation names a membership head.
    fn revision(operation: &str) -> &'static str {
        if matches!(operation, "page.projects" | "project.manage" | "page.pin") {
            ""
        } else {
            "1"
        }
    }
    /// A space-level change names the space scope page; every other operation names a page.
    fn page_of(operation: &str) -> &'static str {
        if operation == "project.manage" {
            auth::SPACE_SCOPE_PAGE
        } else {
            PAGE
        }
    }
    fn signed(operation: &str, payload: &[u8], sender: &str, issued: u64) -> Vec<u8> {
        let input = auth::management_input(&auth::Management {
            space: SPACE,
            page: page_of(operation),
            operation_id: OP,
            expected_revision: revision(operation),
            operation,
            payload,
            sender_device: sender,
            issued_at: issued,
            expires_at: issued + 100,
        })
        .unwrap();
        serde_json::to_vec(&json!({"request":values::encode_binary(&input),
            "payload":values::encode_binary(payload),
            "signature":values::encode_binary(&SigningKey::from_bytes(&[7;32]).sign(&input).to_bytes())})).unwrap()
    }
    fn browser(body: &[u8], now: u64) -> Result<Command> {
        Command::browser(
            body,
            SPACE,
            DEVICE,
            &SigningKey::from_bytes(&[7; 32]).verifying_key().to_bytes(),
            now,
        )
    }
    fn local(operation: &str, payload: Value) -> Vec<u8> {
        serde_json::to_vec(&json!({"space":SPACE,"page":page_of(operation),"operationId":OP,"expectedRevision":revision(operation),
            "operation":operation,"payload":values::encode_binary(&serde_json::to_vec(&payload).unwrap())})).unwrap()
    }
    /// The CLI sends a delete's `actor` only after `require_current_schema`: that is safe only while
    /// the build that accepts `actor` is the one that migrates the store to record deletes. Moving
    /// the actor to a build without that schema step fails here (#6739).
    #[test]
    fn a_delete_names_its_caller_only_in_a_build_whose_store_records_deletes() {
        // The schema at which a local delete may name its caller: a serve from before it refuses a
        // local body with `actor`, and only a serve that accepts one migrates a store to it.
        const DELETE_ACTOR_SCHEMA: u32 = 29;
        assert!(crate::store::schema_step_creates(
            DELETE_ACTOR_SCHEMA,
            "page_deletions"
        ));
        const { assert!(crate::store::SCHEMA_VERSION >= DELETE_ACTOR_SCHEMA) };
    }
    #[test]
    fn a_local_delete_names_its_caller_and_a_body_without_one_is_still_accepted() {
        let plain = local("page.delete", json!({"pageId":PAGE}));
        let command = Command::local(&plain, SPACE).unwrap();
        assert!(matches!(command.sender, Sender::Local(None)));
        let mut named: Value = serde_json::from_slice(&plain).unwrap();
        named["actor"] = json!("gui-4");
        let command = Command::local(&serde_json::to_vec(&named).unwrap(), SPACE).unwrap();
        assert!(matches!(command.sender, Sender::Local(Some(ref name)) if name == "gui-4"));
        // A name a page could not carry as its publisher agent is refused, never stored.
        named["actor"] = json!("bad\nname");
        assert!(Command::local(&serde_json::to_vec(&named).unwrap(), SPACE).is_err());
    }
    #[test]
    fn exact_signed_bytes_bind_sender_time_and_payload_without_reserialization() {
        let payload = serde_json::to_vec(&json!({"pageId":PAGE,"days":30})).unwrap();
        let body = signed("retention.set", &payload, DEVICE, 100);
        let first = browser(&body, 100).unwrap();
        assert!(matches!(
            first.action,
            Action::Retention(payload::Days::Count(30))
        ));
        assert_eq!(
            first.transport_digest,
            browser(&body, 199).unwrap().transport_digest
        );
        let changed = signed("retention.set", &payload, DEVICE, 101);
        assert_ne!(
            first.transport_digest,
            browser(&changed, 101).unwrap().transport_digest
        );
        let whitespace = [b" ".as_slice(), payload.as_slice()].concat();
        assert_ne!(
            first.transport_digest,
            browser(&signed("retention.set", &whitespace, DEVICE, 100), 100)
                .unwrap()
                .transport_digest
        );
        assert_eq!(
            browser(&signed("retention.set", &payload, OTHER, 100), 100).err(),
            Some(Code::Denied)
        );
        assert_eq!(browser(&body, 99).err(), Some(Code::Expired));
        assert_eq!(browser(&body, 200).err(), Some(Code::Expired));
        let mut value: Value = serde_json::from_slice(&body).unwrap();
        value["signature"] = values::encode_binary(&[0; 64]).into();
        assert_eq!(
            browser(&serde_json::to_vec(&value).unwrap(), 100).err(),
            Some(Code::Denied)
        );
    }
    #[test]
    fn strict_payloads_reject_duplicate_unknown_computed_fields_and_wrong_page() {
        let page = format!(r#"{{"pageId":"{PAGE}"}}"#);
        for operation in ["page.archive", "page.unarchive"] {
            assert!(browser(&signed(operation, page.as_bytes(), DEVICE, 100), 100).is_ok());
            for raw in [
                format!(r#"{{"pageId":"{PAGE}","pageId":"{PAGE}"}}"#),
                format!(r#"{{"pageId":"{PAGE}","cuts":[]}}"#),
                format!(r#"{{"pageId":"{OTHER}"}}"#),
                format!("{page}{{}}"),
                format!("\u{feff}{page}"),
            ] {
                assert_eq!(
                    browser(&signed(operation, raw.as_bytes(), DEVICE, 100), 100).err(),
                    Some(Code::Invalid)
                );
            }
        }
        let body = signed("page.archive", page.as_bytes(), DEVICE, 100);
        let mut value: Value = serde_json::from_slice(&body).unwrap();
        value["extra"] = true.into();
        assert_eq!(
            browser(&serde_json::to_vec(&value).unwrap(), 100).err(),
            Some(Code::Invalid)
        );
        let mut value: Value = serde_json::from_slice(&body).unwrap();
        value["request"] = format!("{}=", value["request"].as_str().unwrap()).into();
        assert_eq!(
            browser(&serde_json::to_vec(&value).unwrap(), 100).err(),
            Some(Code::Invalid)
        );
        let body = r#"{"request":"","request":"","payload":"","signature":""}"#;
        assert_eq!(browser(body.as_bytes(), 100).err(), Some(Code::Invalid));
    }
    #[test]
    fn page_projects_name_each_page_once_in_canonical_order_with_valid_names() {
        let projects = |pages: Value| local("page.projects", json!({"pages":pages}));
        let one = json!([{"pageId":PAGE,"projects":["b","a b"]}]);
        match Command::local(&projects(one.clone()), SPACE)
            .unwrap()
            .action
        {
            Action::Projects(changes) => assert_eq!(
                changes,
                vec![(PAGE.to_owned(), vec!["b".to_owned(), "a b".to_owned()])]
            ),
            _ => panic!("page.projects is a project change"),
        }
        // The device-signed browser request carries the same payload.
        let payload = serde_json::to_vec(&json!({"pages":one})).unwrap();
        assert!(matches!(
            browser(&signed("page.projects", &payload, DEVICE, 100), 100)
                .unwrap()
                .action,
            Action::Projects(_)
        ));
        // Another page in the batch, and an empty set, are fine.
        let two = json!([{"pageId":PAGE,"projects":[]},{"pageId":OTHER,"projects":["x"]}]);
        assert!(Command::local(&projects(two), SPACE).is_ok());
        // The request names its initiating page, once, in ascending order, and no more than the cap.
        let many: Vec<Value> = (0..=crate::limits::PROJECT_REQUEST_PAGES)
            .map(|n| json!({"pageId":format!("10000000-0000-4000-8000-{n:012}"),"projects":[]}))
            .collect();
        for pages in [
            json!([]),
            json!([{"pageId":OTHER,"projects":[]}]),
            json!([{"pageId":PAGE,"projects":[]},{"pageId":PAGE,"projects":[]}]),
            json!([{"pageId":OTHER,"projects":[]},{"pageId":PAGE,"projects":[]}]),
            json!(many),
        ] {
            assert_eq!(
                Command::local(&projects(pages), SPACE).err(),
                Some(Code::Invalid)
            );
        }
        // Names obey the grammar here too; counts and the space limit are the store's refusal.
        for bad in [
            json!([{"pageId":PAGE,"projects":[" lead"]}]),
            json!([{"pageId":PAGE,"projects":[""]}]),
            json!([{"pageId":PAGE,"projects":[1]}]),
            json!([{"pageId":PAGE,"projects":["a"],"extra":true}]),
            json!([{"pageId":"nope","projects":[]}]),
            json!([{"pageId":PAGE}]),
        ] {
            assert_eq!(
                Command::local(&projects(bad), SPACE).err(),
                Some(Code::Invalid)
            );
        }
        let over: Vec<String> = (0..=crate::limits::PAGE_PROJECTS)
            .map(|n| format!("l{n}"))
            .collect();
        assert!(
            Command::local(&projects(json!([{"pageId":PAGE,"projects":over}])), SPACE).is_ok(),
            "an over-limit set reaches the store, which refuses it as capacity"
        );
        let top = local(
            "page.projects",
            json!({"pages":[{"pageId":PAGE,"projects":[]}],"extra":1}),
        );
        assert_eq!(Command::local(&top, SPACE).err(), Some(Code::Invalid));
    }
    #[test]
    fn projects_carry_an_empty_revision_and_log_operations_a_positive_one() {
        let payload =
            serde_json::to_vec(&json!({"pages":[{"pageId":PAGE,"projects":["a"]}]})).unwrap();
        let history = serde_json::to_vec(&json!({"pageId":PAGE,"mode":"all"})).unwrap();
        // A revision on a project request is refused, signed in the browser frame or local.
        let with_revision = |value: &str| {
            let input = auth::Management {
                space: SPACE,
                page: PAGE,
                operation_id: OP,
                expected_revision: value,
                operation: "page.projects",
                payload: &payload,
                sender_device: DEVICE,
                issued_at: 100,
                expires_at: 200,
            };
            auth::management_input(&input).is_ok()
        };
        assert!(with_revision("") && !with_revision("1") && !with_revision("0"));
        let local_with = |value: &str| {
            serde_json::to_vec(
                &json!({"space":SPACE,"page":PAGE,"operationId":OP,"expectedRevision":value,
                "operation":"page.projects","payload":values::encode_binary(&payload)}),
            )
            .unwrap()
        };
        assert_eq!(
            Command::local(&local_with("1"), SPACE).err(),
            Some(Code::Invalid)
        );
        assert_eq!(
            Command::local(&local_with("0"), SPACE).err(),
            Some(Code::Invalid)
        );
        assert_eq!(
            Command::local(&local_with(""), SPACE)
                .unwrap()
                .expected_revision,
            0
        );
        // A log operation with the empty field is refused, so the empty field cannot widen a fence.
        let empty = serde_json::to_vec(
            &json!({"space":SPACE,"page":PAGE,"operationId":OP,"expectedRevision":"",
            "operation":"page.history","payload":values::encode_binary(&history)}),
        )
        .unwrap();
        assert_eq!(Command::local(&empty, SPACE).err(), Some(Code::Invalid));
    }
    #[test]
    fn project_manage_names_the_space_scope_and_one_valid_change() {
        use crate::projects::Change;
        let manage = |payload: Value| local("project.manage", payload);
        let change = |payload: Value| Command::local(&manage(payload), SPACE).map(|c| c.action);
        assert!(matches!(
            change(json!({"action":"create","name":"launch"})),
            Ok(Action::Project(Change::Create(name))) if name == "launch"
        ));
        assert!(matches!(
            change(json!({"action":"delete","name":"a b"})),
            Ok(Action::Project(Change::Delete(name))) if name == "a b"
        ));
        assert!(matches!(
            change(json!({"action":"rename","name":"launch","to":"release"})),
            Ok(Action::Project(Change::Rename { from, to })) if from == "launch" && to == "release"
        ));
        // The device-signed browser request carries the same payload.
        let payload = serde_json::to_vec(&json!({"action":"create","name":"launch"})).unwrap();
        assert!(matches!(
            browser(&signed("project.manage", &payload, DEVICE, 100), 100)
                .unwrap()
                .action,
            Action::Project(Change::Create(_))
        ));
        // `to` belongs to a rename and to nothing else; names obey the grammar; the shape is strict.
        for bad in [
            json!({"action":"rename","name":"launch"}),
            json!({"action":"rename","name":"launch","to":"launch"}),
            json!({"action":"rename","name":"launch","to":" lead"}),
            json!({"action":"create","name":"launch","to":"release"}),
            json!({"action":"delete","name":"launch","to":null}),
            json!({"action":"create","name":""}),
            json!({"action":"create","name":"two  spaces"}),
            json!({"action":"merge","name":"launch"}),
            json!({"action":"create"}),
            json!({"action":"create","name":"launch","extra":true}),
        ] {
            assert_eq!(change(bad.clone()).err(), Some(Code::Invalid), "{bad}");
        }
        // The pinned-project list is the same operation with its own payload: the whole ordered
        // list, an empty one included, and nothing else.
        assert!(matches!(
            change(json!({"action":"pins","names":["b","a c"]})),
            Ok(Action::Project(Change::Pins(names))) if names == ["b", "a c"]
        ));
        assert!(matches!(
            change(json!({"action":"pins","names":[]})),
            Ok(Action::Project(Change::Pins(names))) if names.is_empty()
        ));
        let pins = serde_json::to_vec(&json!({"action":"pins","names":["b"]})).unwrap();
        assert!(matches!(
            browser(&signed("project.manage", &pins, DEVICE, 100), 100)
                .unwrap()
                .action,
            Action::Project(Change::Pins(_))
        ));
        let too_many: Vec<String> = (0..=crate::limits::SPACE_PROJECTS)
            .map(|n| format!("p{n}"))
            .collect();
        for bad in [
            json!({"action":"pins"}),
            json!({"action":"pins","names":null}),
            json!({"action":"pins","names":"launch"}),
            json!({"action":"pins","names":[1]}),
            json!({"action":"pins","names":[" lead"]}),
            json!({"action":"pins","names":[""]}),
            json!({"action":"pins","name":"launch","names":[]}),
            json!({"action":"pins","names":[],"extra":true}),
            json!({"action":"pins","names":too_many}),
            json!({"action":"create","name":"launch","names":[]}),
        ] {
            assert_eq!(change(bad.clone()).err(), Some(Code::Invalid), "{bad}");
        }
        // The request names the space scope page: a real page is refused, here and in the frame.
        let body = serde_json::to_vec(&json!({"space":SPACE,"page":PAGE,"operationId":OP,
            "expectedRevision":"","operation":"project.manage",
            "payload":values::encode_binary(&payload)}))
        .unwrap();
        assert_eq!(Command::local(&body, SPACE).err(), Some(Code::Invalid));
        // A page request cannot borrow the space scope page, and a project change keeps the empty field.
        let projects =
            serde_json::to_vec(&json!({"pages":[{"pageId":PAGE,"projects":[]}]})).unwrap();
        let body = serde_json::to_vec(
            &json!({"space":SPACE,"page":auth::SPACE_SCOPE_PAGE,"operationId":OP,
            "expectedRevision":"","operation":"page.projects",
            "payload":values::encode_binary(&projects)}),
        )
        .unwrap();
        assert_eq!(Command::local(&body, SPACE).err(), Some(Code::Invalid));
        let body = serde_json::to_vec(
            &json!({"space":SPACE,"page":auth::SPACE_SCOPE_PAGE,"operationId":OP,
            "expectedRevision":"1","operation":"project.manage",
            "payload":values::encode_binary(&payload)}),
        )
        .unwrap();
        assert_eq!(Command::local(&body, SPACE).err(), Some(Code::Invalid));
    }
    #[test]
    fn local_dto_is_purpose_separated_and_canonical_scope_is_bounded() {
        let body = local("retention.set", json!({"pageId":PAGE,"days":null}));
        assert!(matches!(
            Command::local(&body, SPACE).unwrap().action,
            Action::Retention(payload::Days::Forever)
        ));
        let payload = serde_json::to_vec(&json!({"pageId":PAGE,"days":null})).unwrap();
        assert_ne!(
            Command::local(&body, SPACE).unwrap().transport_digest,
            browser(&signed("retention.set", &payload, DEVICE, 100), 100)
                .unwrap()
                .transport_digest
        );
        for days in [json!(0), json!(-1), json!(1.5), json!(9007199254740992u64)] {
            assert_eq!(
                Command::local(
                    &local("retention.set", json!({"pageId":PAGE,"days":days})),
                    SPACE
                )
                .err(),
                Some(Code::Invalid)
            );
        }
        let remove = |pages| local("member.remove", json!({"memberId":OTHER,"pages":pages}));
        assert!(Command::local(&remove(json!([PAGE])), SPACE).is_ok());
        for pages in [
            json!([]),
            json!([PAGE, PAGE]),
            json!([OTHER, PAGE]),
            json!([OTHER]),
            json!(vec![PAGE; 257]),
        ] {
            assert_eq!(
                Command::local(&remove(pages), SPACE).err(),
                Some(Code::Invalid)
            );
        }
        let reset = |replacement| {
            local(
                "link.remove",
                json!({"linkId":OTHER,"pages":[PAGE],"replacement":replacement}),
            )
        };
        assert!(Command::local(&reset(Value::Null), SPACE).is_ok());
        let replacement = json!({"linkId":OP,"role":"viewer","pages":[PAGE],"seed":values::encode_binary(&[8;32])});
        assert!(Command::local(&reset(replacement), SPACE).is_ok());
        assert_eq!(
            Command::local(
                &local("link.remove", json!({"linkId":OTHER,"pages":[PAGE]})),
                SPACE
            )
            .err(),
            Some(Code::Invalid)
        );
        assert_eq!(
            Command::local(&body, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb").err(),
            Some(Code::Denied)
        );
    }
}
