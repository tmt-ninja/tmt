//! Owner authority persistence, not session or transition-policy admission.
//! All mutations use one writer transaction; exact results survive lost replies.
mod bootstrap;
mod diagram_draws;
pub(crate) mod epoch;
pub(crate) use bootstrap::{PriorContentCut, display_title};
pub(crate) use epoch::ReadCache;
pub use epoch::{Cut, StoredBaseline};

use super::{Store, hash_at, sequence};
use crate::Result;
use rusqlite::{Connection, OptionalExtension, Transaction, TransactionBehavior, params};
use serde::{Deserialize, Serialize};
use tmt_colab_model::{certificate, crypto, payload, statement, values, wrap};

/// Caller-admitted recipients for scoped bootstrap; never inferred from a frame.
pub enum WrapRecipients {
    Owner,
    Link(String),
    None,
}
pub const MAX_OUTCOME_BYTES: usize = 32 * 1024 * 1024;

#[derive(Debug, PartialEq, Eq)]
pub enum OwnerFault {
    Conflict,
    StaleHead,
    WrongOwner,
    Invalid,
    /// The page is archived: a display-only pin names it (contract: Pins), so the refusal says why
    /// instead of reading as a device that may not write.
    PageArchived,
    Capacity,
    /// One page's state is past a read limit; names the page, what was measured and the limit.
    PageCapacity(PageCapacity),
    /// A device signed more retained owner folds than one `device.revoke` can list.
    FoldList,
}
/// A page whose size stops an operation. `detail` finishes the sentence with the measured value
/// and the limit; `edit` is set when only a write is refused and the page still reads, and
/// `compactable` when the changes after the checkpoints are the cause, so combining them helps.
#[derive(Debug, PartialEq, Eq)]
pub struct PageCapacity {
    pub page: String,
    pub detail: String,
    pub edit: bool,
    pub compactable: bool,
    /// The proposed edit exceeds the compressed limit. Other bounds cannot trigger reclaim.
    pub compressed_limit: bool,
}
/// A count for people: `5,001`.
pub fn count(value: usize) -> String {
    let digits = value.to_string();
    let mut out = String::new();
    for (index, digit) in digits.chars().enumerate() {
        if index > 0 && (digits.len() - index).is_multiple_of(3) {
            out.push(',');
        }
        out.push(digit);
    }
    out
}
/// A byte size for people in binary units with one decimal, without a trailing `.0`: `24 MiB`.
pub fn size(bytes: usize) -> String {
    const KIB: usize = 1024;
    const MIB: usize = 1024 * KIB;
    let (unit, name) = if bytes >= MIB {
        (MIB, "MiB")
    } else if bytes >= KIB {
        (KIB, "KiB")
    } else {
        return format!("{bytes} bytes");
    };
    let text = format!("{:.1}", bytes as f64 / unit as f64);
    format!("{} {name}", text.strip_suffix(".0").unwrap_or(&text))
}
impl OwnerFault {
    pub fn too_large(page: &str, detail: String) -> Self {
        Self::PageCapacity(PageCapacity {
            page: page.to_owned(),
            detail,
            edit: false,
            compactable: false,
            compressed_limit: false,
        })
    }
    /// The page reads, but another edit would exceed a page admission limit.
    pub fn too_large_to_edit(page: &str, detail: String, compressed_limit: bool) -> Self {
        Self::PageCapacity(PageCapacity {
            page: page.to_owned(),
            detail,
            edit: true,
            compactable: false,
            compressed_limit,
        })
    }
    /// The page reads, but the changes kept after its checkpoints fill what a write accepts:
    /// combining them into checkpoints makes room.
    pub fn tail_full(page: &str, detail: String) -> Self {
        Self::PageCapacity(PageCapacity {
            page: page.to_owned(),
            detail,
            edit: true,
            compactable: true,
            compressed_limit: false,
        })
    }
}
impl std::fmt::Display for OwnerFault {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::PageCapacity(c) if c.edit => write!(
                f,
                "Page {page} is full: {detail}. Nothing was deleted. {export} it with `tmt colab export \
                 {page} --dir <dir>`, then create a new page from it with `tmt colab page create \
                 --title <title> --layout column --file <dir>/page.html`.",
                page = c.page,
                detail = c.detail,
                export = if c.compactable {
                    format!(
                        "Combine its changes with `tmt colab page compact {}` and write again. If it is still full, export",
                        c.page
                    )
                } else {
                    "Export".to_owned()
                }
            ),
            // Export folds the same state, so a page past a read limit cannot be exported either.
            Self::PageCapacity(c) => write!(
                f,
                "Page {page} is too large to open: {detail}. Nothing was deleted. Colab cannot open a page this large yet.",
                page = c.page,
                detail = c.detail
            ),
            Self::FoldList => f.write_str(
                "This device signed more owner folds than a revoke can list (512), so it was not revoked. Fold those streams again from another owner device, then revoke it.",
            ),
            _ => write!(f, "Owner store: {self:?}"),
        }
    }
}
impl std::error::Error for OwnerFault {}

/// Digest of the exact admitted request, including its sender and context.
/// Zero expected revision is reserved for the initial owner-member statement.
pub struct Mutation<'a> {
    pub operation_id: &'a str,
    pub digest: [u8; 32],
    pub expected_revision: u64,
}
#[derive(Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Recipient {
    pub kind: String,
    pub id: String,
    pub role: Option<String>,
    pub signing_key: [u8; 32],
    pub encryption_key: [u8; 32],
    pub pages: Vec<String>,
    pub revoked: bool,
}
impl Recipient {
    fn validate(&self) -> Result<()> {
        let (operation, value) = match self.kind.as_str() {
            "member" => (
                "member.add",
                serde_json::json!({
                "memberId": self.id, "role": self.role,
                "signKey": values::encode_binary(&self.signing_key),
                "encKey": values::encode_binary(&self.encryption_key), "pages": self.pages}),
            ),
            "link" => (
                "link.add",
                serde_json::json!({
                "linkId": self.id, "role": self.role,
                "linkSignKey": values::encode_binary(&self.signing_key),
                "linkEncKey": values::encode_binary(&self.encryption_key), "pages": self.pages}),
            ),
            "bridge" if self.role.is_none() => (
                "bridge.add",
                serde_json::json!({
                "machineId": self.id, "machineSignKey": values::encode_binary(&self.signing_key),
                "encKey": values::encode_binary(&self.encryption_key), "pages": self.pages}),
            ),
            _ => return Err(OwnerFault::Invalid.into()),
        };
        payload::decode(operation, &serde_json::to_vec(&value)?)?;
        Ok(())
    }
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Device {
    /// Exact model certificate-chain transport. The caller verifies its live issuer.
    pub chain: Vec<u8>,
    pub revoked: bool,
}

pub(crate) struct RegistrationRow {
    pub binding: Option<Vec<u8>>,
    pub revoked: bool,
    pub grant_revision: u64,
}

pub struct OwnerTransaction<'a> {
    tx: &'a Transaction<'a>,
    space: &'a str,
    root: &'a [u8; 32],
    head: Option<statement::Head>,
    clock: &'a super::Clock,
    /// Read transactions only: a write may append statements it later rolls back.
    cache: Option<&'a ReadCache>,
}
impl Store {
    /// Local retained head, not proof of a globally current membership view.
    pub fn owner_head(&self, space: &str, root: &[u8; 32]) -> Result<Option<statement::Head>> {
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        read_head(&self.connection, space, root)
    }
    /// Call only after request/session/expiry admission. A replay still requires
    /// that admission, but ignores the now-stale revision and never calls `apply`.
    /// Returning Err (or unwinding) rolls back statements, projections and receipt.
    pub fn owner_transaction(
        &mut self,
        space: &str,
        root: &[u8; 32],
        mutation: Mutation<'_>,
        apply: impl FnOnce(&mut OwnerTransaction<'_>) -> Result<Vec<u8>>,
    ) -> Result<Vec<u8>> {
        values::generated_id(mutation.operation_id)?;
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        let tx = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let head = read_head(&tx, space, root)?;
        if let Some(outcome) = legacy_operation(&tx, mutation.operation_id, &mutation.digest)? {
            return Ok(outcome);
        }
        if head.as_ref().map_or(0, |h| h.revision) != mutation.expected_revision {
            return Err(OwnerFault::StaleHead.into());
        }
        let mut owner = OwnerTransaction {
            tx: &tx,
            space,
            root,
            head,
            clock: self.clock.as_ref(),
            cache: None,
        };
        let outcome = apply(&mut owner)?;
        if owner
            .head
            .as_ref()
            .is_none_or(|h| h.revision <= mutation.expected_revision)
        {
            return Err(OwnerFault::Invalid.into());
        }
        if outcome.len() > MAX_OUTCOME_BYTES {
            return Err(OwnerFault::Capacity.into());
        }
        tx.execute(
            "INSERT INTO owner_operations(id,digest,outcome) VALUES (?,?,?)",
            params![mutation.operation_id, mutation.digest.as_slice(), outcome],
        )?;
        tx.commit()?;
        Ok(outcome)
    }
    /// Registration changes a device projection, not membership authority. Genesis
    /// must already have been committed through owner_transaction.
    pub(crate) fn device_transaction(
        &mut self,
        space: &str,
        root: &[u8; 32],
        apply: impl FnOnce(&mut OwnerTransaction<'_>) -> Result<Vec<u8>>,
    ) -> Result<Vec<u8>> {
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        let tx = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let head = read_head(&tx, space, root)?.ok_or(OwnerFault::Invalid)?;
        let outcome = apply(&mut OwnerTransaction {
            tx: &tx,
            space,
            root,
            head: Some(head),
            clock: self.clock.as_ref(),
            cache: None,
        })?;
        tx.commit()?;
        Ok(outcome)
    }
    /// Display-only projects are projection state, not membership authority: one immediate
    /// transaction, no statement, no head change and no receipt. An error rolls every change back.
    pub fn project_transaction<T>(
        &mut self,
        space: &str,
        root: &[u8; 32],
        apply: impl FnOnce(&mut OwnerTransaction<'_>) -> Result<T>,
    ) -> Result<T> {
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        let tx = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let head = read_head(&tx, space, root)?;
        let outcome = apply(&mut OwnerTransaction {
            tx: &tx,
            space,
            root,
            head,
            clock: self.clock.as_ref(),
            cache: None,
        })?;
        tx.commit()?;
        Ok(outcome)
    }
    /// Trusted remote event consumer only; no HTTP route grants this capability.
    /// Unknown IDs alone use this local tombstone; known devices require the engine.
    pub(crate) fn revoke_remote_device(
        &mut self,
        space: &str,
        root: &[u8; 32],
        id: &str,
        grant_revision: u64,
    ) -> Result<bool> {
        values::generated_id(id)?;
        if grant_revision == 0 {
            return Err(OwnerFault::Invalid.into());
        }
        if crypto::space_id(root)? != space {
            return Err(OwnerFault::WrongOwner.into());
        }
        let tx = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        read_head(&tx, space, root)?;
        let revision = sequence(grant_revision);
        let previous: Option<(String, bool)> = tx
            .query_row(
                "SELECT grant_revision,revoked FROM device_registrations WHERE device_id=?",
                [id],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .optional()?;
        // Level-triggered remote replay must not rewrite an equal revision.
        if previous.is_some_and(|(old, revoked)| revoked || old >= revision) {
            return Ok(false);
        }
        let known: bool = tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM devices WHERE id=?)",
            [id],
            |r| r.get(0),
        )?;
        if known {
            return Err(OwnerFault::StaleHead.into());
        }
        tx.execute("INSERT INTO device_registrations VALUES (?,NULL,1,?)
            ON CONFLICT(device_id) DO UPDATE SET binding=NULL,revoked=1,grant_revision=excluded.grant_revision", params![id,revision])?;
        tx.commit()?;
        Ok(true)
    }
}
impl OwnerTransaction<'_> {
    /// One page's projects, sorted by code point.
    pub fn page_projects(&self, page: &str) -> Result<Vec<String>> {
        let mut query = self
            .tx
            .prepare("SELECT project FROM page_projects WHERE page=? ORDER BY project")?;
        Ok(query
            .query_map([page], |r| r.get(0))?
            .collect::<std::result::Result<_, _>>()?)
    }
    /// Every project of the space, sorted by code point, including those with no page.
    pub fn projects(&self) -> Result<Vec<String>> {
        let mut query = self.tx.prepare("SELECT name FROM projects ORDER BY name")?;
        Ok(query
            .query_map([], |r| r.get(0))?
            .collect::<std::result::Result<_, _>>()?)
    }
    /// A project of this name exists, or the write names a new one: counts against `SPACE_PROJECTS`.
    fn add_project(&self, name: &str) -> Result<bool> {
        let added = self
            .tx
            .execute("INSERT OR IGNORE INTO projects(name) VALUES (?)", [name])?
            == 1;
        if added {
            super::work_numbers::ensure_project(self.tx, name)?;
        }
        Ok(added)
    }
    /// A write that added a name leaves the space within `SPACE_PROJECTS`. A space that already
    /// holds more (migrated labels) keeps its names and refuses only a new one.
    fn check_project_names(&self) -> Result<()> {
        let total: i64 = self
            .tx
            .query_row("SELECT COUNT(*) FROM projects", [], |r| r.get(0))?;
        if usize::try_from(total).map_or(true, |total| total > crate::limits::SPACE_PROJECTS) {
            return Err(OwnerFault::Capacity.into());
        }
        Ok(())
    }
    /// Replace the whole project set of every named page, all or nothing; a name no project has yet
    /// creates it. A page must be open (not unknown, not deleted) and named once; a refused set, a
    /// bad name or a space limit leaves every page as it was because the caller's transaction ends
    /// without a commit.
    pub fn set_projects(&mut self, changes: &[(String, Vec<String>)]) -> Result<()> {
        use crate::projects::{Refusal, canonical};
        let mut named = std::collections::BTreeSet::new();
        let mut created = false;
        for (page, projects) in changes {
            values::generated_id(page).map_err(|_| OwnerFault::Invalid)?;
            let open: bool = self.tx.query_row(
                "SELECT EXISTS(SELECT 1 FROM epoch_secrets WHERE page=?)",
                [page],
                |r| r.get(0),
            )?;
            if !open || !named.insert(page.as_str()) {
                return Err(OwnerFault::Invalid.into());
            }
            let projects = canonical(projects).map_err(|refusal| match refusal {
                Refusal::Invalid => OwnerFault::Invalid,
                Refusal::Capacity => OwnerFault::Capacity,
            })?;
            self.tx
                .execute("DELETE FROM page_projects WHERE page=?", [page])?;
            for project in &projects {
                created |= self.add_project(project)?;
                self.tx.execute(
                    "INSERT INTO page_projects(page,project) VALUES (?,?)",
                    params![page, project],
                )?;
            }
        }
        let total: i64 = self
            .tx
            .query_row("SELECT COUNT(*) FROM page_projects", [], |r| r.get(0))?;
        if usize::try_from(total).map_or(true, |total| total > crate::limits::SPACE_PROJECT_PAGES) {
            return Err(OwnerFault::Capacity.into());
        }
        if created {
            self.check_project_names()?;
        }
        Ok(())
    }
    /// The pinned pages, in pin order.
    pub fn pins(&self) -> Result<Vec<String>> {
        let mut query = self.tx.prepare("SELECT page FROM page_pins ORDER BY seq")?;
        Ok(query
            .query_map([], |r| r.get(0))?
            .collect::<std::result::Result<_, _>>()?)
    }
    /// Pin or unpin one open page (display-only, like projects). A pin goes last in the pin order;
    /// pinning a pinned page or unpinning an unpinned one changes nothing. A pin past `SPACE_PINS` is
    /// a capacity refusal, never a dropped older pin. Returns whether the stored state changed.
    pub fn set_pinned(&mut self, page: &str, pinned: bool) -> Result<bool> {
        values::generated_id(page).map_err(|_| OwnerFault::Invalid)?;
        let open: bool = self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM epoch_secrets WHERE page=?)",
            [page],
            |r| r.get(0),
        )?;
        if !open {
            return Err(OwnerFault::Invalid.into());
        }
        if !pinned {
            return Ok(self
                .tx
                .execute("DELETE FROM page_pins WHERE page=?", [page])?
                == 1);
        }
        let held: bool = self.tx.query_row(
            "SELECT EXISTS(SELECT 1 FROM page_pins WHERE page=?)",
            [page],
            |r| r.get(0),
        )?;
        if held {
            return Ok(false);
        }
        let total: i64 = self
            .tx
            .query_row("SELECT COUNT(*) FROM page_pins", [], |r| r.get(0))?;
        if usize::try_from(total).map_or(true, |total| total >= crate::limits::SPACE_PINS) {
            return Err(OwnerFault::Capacity.into());
        }
        self.tx.execute(
            "INSERT INTO page_pins(page,seq)
                SELECT ?, COALESCE(MAX(seq),0)+1 FROM page_pins",
            [page],
        )?;
        Ok(true)
    }
    /// The owner's pinned projects in order, and whether the owner has written the list. Until then
    /// the effective list is the automatic default (`projects::automatic_pins`), computed with the
    /// page list.
    pub fn project_pins(&self) -> Result<(bool, Vec<String>)> {
        let chosen: bool =
            self.tx
                .query_row("SELECT EXISTS(SELECT 1 FROM project_pin_choice)", [], |r| {
                    r.get(0)
                })?;
        let mut query = self
            .tx
            .prepare("SELECT name FROM project_pins ORDER BY seq")?;
        let names = query
            .query_map([], |r| r.get(0))?
            .collect::<std::result::Result<_, _>>()?;
        Ok((chosen, names))
    }
    /// Replace the whole pinned-project list and mark it the owner's. Every name is valid, exists
    /// and appears once (else invalid); more than `SPACE_PROJECT_PINS` is a capacity refusal, never
    /// a dropped pin. The empty list is a choice too.
    fn set_project_pins(&mut self, names: &[String]) -> Result<()> {
        let mut seen = std::collections::BTreeSet::new();
        for name in names {
            let exists: bool = self.tx.query_row(
                "SELECT EXISTS(SELECT 1 FROM projects WHERE name=?)",
                [name],
                |r| r.get(0),
            )?;
            if !crate::projects::valid(name) || !exists || !seen.insert(name.as_str()) {
                return Err(OwnerFault::Invalid.into());
            }
        }
        if names.len() > crate::limits::SPACE_PROJECT_PINS {
            return Err(OwnerFault::Capacity.into());
        }
        self.tx.execute("DELETE FROM project_pins", [])?;
        for (place, name) in names.iter().enumerate() {
            self.tx.execute(
                "INSERT INTO project_pins(name,seq) VALUES (?,?)",
                params![name, place as i64 + 1],
            )?;
        }
        self.tx.execute(
            "INSERT OR IGNORE INTO project_pin_choice(chosen) VALUES (1)",
            [],
        )?;
        Ok(())
    }
    pub fn move_project_item(
        &mut self,
        project: &str,
        revision: i64,
        item: &str,
        position: &super::project_orders::Position,
        membership: impl Fn(&str) -> super::project_orders::Membership,
    ) -> Result<super::project_orders::MoveOutcome> {
        Ok(super::project_orders::move_item(
            self.tx, project, revision, item, position, membership,
        )?)
    }

    /// Create, rename or delete one project in the transaction, or replace the pinned-project list.
    /// Create is idempotent; renaming onto an existing name merges the two (a pin moves with the
    /// name, a merge keeping the earlier place); deleting removes the grouping and its pin and never
    /// a page. A project that does not exist cannot be renamed or deleted.
    pub fn manage_project(&mut self, change: &crate::projects::Change) -> Result<()> {
        use crate::projects::{Change, valid};
        let exists = |name: &str| -> Result<bool> {
            Ok(self.tx.query_row(
                "SELECT EXISTS(SELECT 1 FROM projects WHERE name=?)",
                [name],
                |r| r.get(0),
            )?)
        };
        match change {
            Change::Create(name) => {
                if !valid(name) {
                    return Err(OwnerFault::Invalid.into());
                }
                if self.add_project(name)? {
                    self.check_project_names()?;
                }
            }
            Change::CreateWithPrefix { name, prefix } => {
                if !valid(name) || exists(name)? {
                    return Err(OwnerFault::Invalid.into());
                }
                self.add_project(name)?;
                self.check_project_names()?;
                super::work_numbers::set_prefix(self.tx, name, prefix)?;
            }
            Change::Rename { from, to } => {
                if !valid(to) || from == to || !exists(from)? {
                    return Err(OwnerFault::Invalid.into());
                }
                let target_exists = exists(to)?;
                if !target_exists {
                    self.tx.execute(
                        "UPDATE project_meta SET name=? WHERE name=?",
                        params![to, from],
                    )?;
                }
                self.add_project(to)?;
                self.tx.execute(
                    "INSERT OR IGNORE INTO page_projects(page,project)
                        SELECT page,? FROM page_projects WHERE project=?",
                    params![to, from],
                )?;
                self.tx.execute(
                    "INSERT INTO project_pins(name,seq)
                        SELECT ?,seq FROM project_pins WHERE name=?
                        ON CONFLICT(name) DO UPDATE SET seq=MIN(project_pins.seq,excluded.seq)",
                    params![to, from],
                )?;
                self.remove_project(from)?;
                self.tx
                    .execute("DELETE FROM project_meta WHERE name=?", [from])?;
            }
            Change::Delete(name) => {
                if !exists(name)? {
                    return Err(OwnerFault::Invalid.into());
                }
                self.remove_project(name)?;
                self.tx
                    .execute("DELETE FROM project_meta WHERE name=?", [name])?;
            }
            Change::Prefix { name, prefix } => {
                if !exists(name)? {
                    return Err(OwnerFault::Invalid.into());
                }
                super::work_numbers::set_prefix(self.tx, name, prefix)?;
            }
            Change::Repository { name, repo } => {
                if !exists(name)?
                    || repo
                        .as_deref()
                        .is_some_and(|v| !crate::projects::valid_repository(v))
                {
                    return Err(OwnerFault::Invalid.into());
                }
                self.tx.execute("DELETE FROM work_status_cache WHERE (CASE WHEN instr(page,':')>0 THEN substr(page,1,instr(page,':')-1) ELSE page END) IN (SELECT page FROM page_projects WHERE project=?)",[name])?;
                self.tx.execute(
                    "UPDATE project_meta SET repository=? WHERE name=?",
                    rusqlite::params![repo, name],
                )?;
            }
            Change::ReleaseTagPrefix { name, prefix } => {
                if !exists(name)?
                    || prefix
                        .as_deref()
                        .is_some_and(|value| !crate::projects::valid_release_tag_prefix(value))
                {
                    return Err(OwnerFault::Invalid.into());
                }
                self.tx.execute(
                    "UPDATE project_meta SET release_tag_prefix=? WHERE name=?",
                    rusqlite::params![prefix, name],
                )?;
            }
            Change::Pins(names) => self.set_project_pins(names)?,
        }
        Ok(())
    }
    fn remove_project(&self, name: &str) -> Result<()> {
        self.tx
            .execute("DELETE FROM project_pins WHERE name=?", [name])?;
        self.tx
            .execute("DELETE FROM page_projects WHERE project=?", [name])?;
        self.tx
            .execute("DELETE FROM projects WHERE name=?", [name])?;
        Ok(())
    }
    /// Create-only page identity, committed with its authority, secret and content.
    pub(crate) fn create_page(&mut self, page: &str) -> Result<()> {
        values::generated_id(page)?;
        if self.page_epoch(page)?.is_some() {
            return Err(OwnerFault::Conflict.into());
        }
        let count: i64 = self
            .tx
            .query_row("SELECT count(*) FROM pages", [], |r| r.get(0))?;
        if count >= crate::limits::PAGES as i64 {
            return Err(OwnerFault::Capacity.into());
        }
        self.tx
            .execute("INSERT INTO pages(page,epoch) VALUES (?,'1')", [page])?;
        Ok(())
    }

    pub(crate) fn allocate_work_number(
        &mut self,
        item: &str,
        project: Option<&str>,
    ) -> Result<String> {
        Ok(super::work_numbers::allocate(self.tx, item, project)?)
    }

    pub(crate) fn allocate_todo_numbers(&mut self, page: &str, blocks: &[String]) -> Result<()> {
        let project: Option<String> = self
            .tx
            .query_row(
                "SELECT project FROM page_projects WHERE page=? ORDER BY project LIMIT 1",
                [page],
                |row| row.get(0),
            )
            .optional()?;
        for block in blocks {
            super::work_numbers::allocate(self.tx, &format!("{page}:{block}"), project.as_deref())?;
        }
        Ok(())
    }

    pub(crate) fn todo_numbers(
        &self,
        page: &str,
        blocks: &[String],
    ) -> Result<std::collections::BTreeMap<String, String>> {
        let mut numbers = std::collections::BTreeMap::new();
        for block in blocks {
            let item = format!("{page}:{block}");
            let number: Option<(String, i64)> = self
                .tx
                .query_row(
                    "SELECT prefix,n FROM work_numbers WHERE item=?",
                    [item],
                    |row| Ok((row.get(0)?, row.get(1)?)),
                )
                .optional()?;
            if let Some((prefix, n)) = number {
                numbers.insert(block.clone(), format!("{prefix}-{n}"));
            }
        }
        Ok(numbers)
    }

    pub(crate) fn page_epoch(&self, page: &str) -> Result<Option<String>> {
        Ok(self
            .tx
            .query_row("SELECT epoch FROM pages WHERE page=?", [page], |r| r.get(0))
            .optional()?)
    }
    /// Restore is activity, committed atomically with its signed statement and receipt.
    pub(crate) fn touch_activity(&mut self, page: &str) -> Result<()> {
        values::generated_id(page)?;
        super::touch_activity(self.tx, page, self.clock)?;
        Ok(())
    }
    pub(crate) fn append_update(
        &mut self,
        envelope: &super::Envelope<'_>,
    ) -> Result<super::Accepted> {
        Ok(super::append_in(
            self.tx,
            envelope,
            Some(self.clock),
            super::Equivocation::Freeze,
        )?
        .ok_or(super::Fault::Conflict)?)
    }
    /// Only content/device projection writes belong here; membership head stays unchanged.
    pub(crate) fn content_savepoint<T>(
        &mut self,
        apply: impl FnOnce(&mut Self) -> Result<T>,
    ) -> Result<T> {
        self.tx.execute_batch("SAVEPOINT content_publication")?;
        let result = apply(self);
        if result.is_err() {
            self.tx.execute_batch("ROLLBACK TO content_publication")?;
        }
        self.tx.execute_batch("RELEASE content_publication")?;
        result
    }
    pub(crate) fn admit_publication(
        &self,
        key: &crate::publication::JobKey,
        packet_bytes: usize,
        entries: usize,
    ) -> Result<()> {
        let bytes = publication_charge(key, crate::publication::JSON_BYTES)?
            .checked_add(packet_bytes)
            .ok_or(super::Fault::Capacity)?;
        let identities = entries.checked_add(1).ok_or(super::Fault::Capacity)?;
        Ok(super::admit_page(self.tx, &key.page_id, bytes, identities)?)
    }
    pub(crate) fn save_publication(
        &mut self,
        key: &crate::publication::JobKey,
        job: &crate::publication::SignedJob,
        bytes: &[u8],
    ) -> Result<()> {
        let outcome = crate::publication::Outcome::from_json(bytes, key, Some(job))?;
        if matches!(outcome, crate::publication::Outcome::Unknown { .. }) {
            return Err(OwnerFault::Invalid.into());
        }
        super::admit_page(
            self.tx,
            &key.page_id,
            publication_charge(key, bytes.len())?,
            1,
        )?;
        let digest = values::binary(&key.job_digest, 32)?;
        self.tx.execute(
            "INSERT INTO owner_operations(id,digest,outcome,publication_kind,space,page,original_epoch,original_stream)
             VALUES (?,?,?,'content',?,?,?,?)",
            params![key.operation_id, digest, bytes, key.space_id, key.page_id, key.original_epoch, key.stream_id],
        )?;
        Ok(())
    }
    pub fn head(&self) -> Option<&statement::Head> {
        self.head.as_ref()
    }

    /// Verifies exact bytes against the pinned owner and the transaction's head.
    /// Semantic transition policy remains the caller's responsibility.
    pub fn append_statement(&mut self, envelope: &statement::Envelope) -> Result<()> {
        let verified = envelope.verify_next(self.space, self.root, self.head.as_ref())?;
        let head = verified.head;
        self.tx.execute(
            "INSERT INTO membership_log VALUES (?,?,?)",
            params![
                sequence(head.revision),
                head.hash.as_slice(),
                envelope.to_json()?
            ],
        )?;
        self.tx.execute(
            "INSERT INTO owner_state VALUES (1,?,?,?,?,?,?,?)
            ON CONFLICT(singleton) DO UPDATE SET revision=excluded.revision,hash=excluded.hash",
            params![
                self.space,
                self.root.as_slice(),
                sequence(head.revision),
                head.hash.as_slice(),
                head.owner_member.id,
                head.owner_member.signing_key.as_slice(),
                head.owner_member.encryption_key.as_slice()
            ],
        )?;
        self.head = Some(head);
        Ok(())
    }
    pub fn statement(&self, revision: u64) -> Result<Option<statement::Envelope>> {
        let bytes: Option<Vec<u8>> = self
            .tx
            .query_row(
                "SELECT envelope FROM membership_log WHERE revision=?",
                [sequence(revision)],
                |r| r.get(0),
            )
            .optional()?;
        bytes
            .map(|b| statement::Envelope::from_json(&b).map_err(Into::into))
            .transpose()
    }
    pub fn put_recipient(&mut self, recipient: &Recipient) -> Result<()> {
        recipient.validate()?;
        self.tx.execute(
            "INSERT INTO recipients VALUES (?,?,?)
            ON CONFLICT(kind,id) DO UPDATE SET record=excluded.record",
            params![recipient.kind, recipient.id, serde_json::to_vec(recipient)?],
        )?;
        Ok(())
    }
    /// A live link's cloud admission token (`link::Keys::rules_token`). The seed exists only
    /// while the link is created, so the token is kept to publish the link's `links` row later.
    /// It is not part of the signed recipient record and ends with the link.
    pub fn put_link_admission(&mut self, link: &str, token: &str) -> Result<()> {
        values::generated_id(link)?;
        if values::binary(token, 32)?.len() != 32 {
            return Err(OwnerFault::Invalid.into());
        }
        self.tx.execute(
            "INSERT INTO link_admissions VALUES (?,?)
            ON CONFLICT(link) DO UPDATE SET token=excluded.token",
            params![link, token],
        )?;
        Ok(())
    }
    pub fn drop_link_admission(&mut self, link: &str) -> Result<()> {
        self.tx
            .execute("DELETE FROM link_admissions WHERE link=?", [link])?;
        Ok(())
    }
    /// Live links with a token, by link ID. A link created before tokens existed has none.
    pub fn link_admissions(&self) -> Result<Vec<(String, String)>> {
        let mut query = self
            .tx
            .prepare("SELECT link,token FROM link_admissions ORDER BY link")?;
        let rows = query
            .query_map([], |r| Ok((r.get(0)?, r.get(1)?)))?
            .collect::<std::result::Result<_, _>>()?;
        Ok(rows)
    }
    pub fn recipient(&self, kind: &str, id: &str) -> Result<Option<Recipient>> {
        let bytes: Option<Vec<u8>> = self
            .tx
            .query_row(
                "SELECT record FROM recipients WHERE kind=? AND id=?",
                params![kind, id],
                |r| r.get(0),
            )
            .optional()?;
        bytes
            .map(|b| serde_json::from_slice(&b).map_err(Into::into))
            .transpose()
    }
    pub fn put_device(&mut self, device: &Device) -> Result<()> {
        let chain = certificate::Chain::from_json(&device.chain)?;
        let cert = chain.certificate()?;
        if cert.space != self.space {
            return Err(OwnerFault::WrongOwner.into());
        }
        self.tx.execute(
            "INSERT INTO devices VALUES (?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record",
            params![cert.device_id, serde_json::to_vec(device)?],
        )?;
        Ok(())
    }
    pub fn device(&self, id: &str) -> Result<Option<Device>> {
        let bytes: Option<Vec<u8>> = self
            .tx
            .query_row("SELECT record FROM devices WHERE id=?", [id], |r| r.get(0))
            .optional()?;
        bytes
            .map(|b| serde_json::from_slice(&b).map_err(Into::into))
            .transpose()
    }

    pub(crate) fn registration(&self, id: &str) -> Result<Option<RegistrationRow>> {
        self.tx
            .query_row(
                "SELECT binding,revoked,grant_revision FROM device_registrations WHERE device_id=?",
                [id],
                |r| Ok((r.get(0)?, r.get(1)?, r.get::<_, String>(2)?)),
            )
            .optional()?
            .map(|(binding, revoked, revision)| -> Result<_> {
                Ok(RegistrationRow {
                    binding,
                    revoked,
                    grant_revision: revision.parse()?,
                })
            })
            .transpose()
    }
    pub(crate) fn put_registration(
        &mut self,
        id: &str,
        binding: &[u8],
        revision: u64,
    ) -> Result<()> {
        self.tx.execute("INSERT INTO device_registrations VALUES (?,?,0,?)
            ON CONFLICT(device_id) DO UPDATE SET binding=excluded.binding,grant_revision=excluded.grant_revision", params![id,binding,sequence(revision)])?;
        Ok(())
    }
    /// Retains an epoch secret without moving the page's current epoch. The
    /// transition caller advances it in this same closure after baseline admission.
    pub fn put_epoch_secret(&mut self, page: &str, epoch: u64, secret: &[u8; 32]) -> Result<()> {
        values::generated_id(page)?;
        if epoch == 0 {
            return Err(OwnerFault::Invalid.into());
        }
        if let Some(old) = self.epoch_secret(page, epoch)? {
            return if old == *secret {
                Ok(())
            } else {
                Err(OwnerFault::Conflict.into())
            };
        }
        self.tx.execute(
            "INSERT INTO epoch_secrets VALUES (?,?,?)",
            params![page, sequence(epoch), secret.as_slice()],
        )?;
        Ok(())
    }
    pub fn epoch_secret(&self, page: &str, epoch: u64) -> Result<Option<[u8; 32]>> {
        let bytes: Option<Vec<u8>> = self
            .tx
            .query_row(
                "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?",
                params![page, sequence(epoch)],
                |r| r.get(0),
            )
            .optional()?;
        bytes
            .map(|b| b.try_into().map_err(|_| OwnerFault::Invalid.into()))
            .transpose()
    }
    pub fn advance_epoch(&mut self, page: &str, expected: u64) -> Result<()> {
        let next = expected.checked_add(1).ok_or(OwnerFault::Invalid)?;
        if self.epoch_secret(page, next)?.is_none() {
            return Err(OwnerFault::Invalid.into());
        }
        super::advance_epoch(self.tx, page, expected)?;
        Ok(())
    }
    /// Create-only by complete wrap context. Different bytes at the same context
    /// are a conflict, even if the newly randomized wrap decrypts to the same key.
    pub fn put_wrap(&mut self, envelope: &wrap::Envelope) -> Result<()> {
        envelope.verify_owner(self.root)?;
        let h = envelope.header()?;
        let revision = values::decimal(&h.membership_revision, false)?;
        if h.space != self.space || self.head.as_ref().is_none_or(|v| revision > v.revision) {
            return Err(OwnerFault::Invalid.into());
        }
        // Forward joins carry their join revision, not a caller-selected policy.
        // Historical wraps remain valid for recipients who already held them.
        let policy = self.page_policy_at(&h.page, revision)?;
        let epoch = values::decimal(&h.epoch, false)?;
        if policy.deleted
            || epoch > policy.epoch
            || epoch < policy.epoch.saturating_sub(63).max(1)
            || (policy.history_current && epoch != policy.epoch)
        {
            return Err(OwnerFault::Invalid.into());
        }
        if let Some(old) = self.wrap(&h)? {
            return if old == *envelope {
                Ok(())
            } else {
                Err(OwnerFault::Conflict.into())
            };
        }
        self.tx.execute(
            "INSERT INTO wraps VALUES (?,?,?,?,?,?)",
            params![
                h.page,
                sequence(values::decimal(&h.epoch, false)?),
                h.recipient_kind,
                h.recipient_id,
                sequence(revision),
                envelope.to_json()?
            ],
        )?;
        Ok(())
    }
    /// Existing recipient/epoch coverage survives unrelated owner-head changes.
    pub(crate) fn device_wrap_exists(
        &self,
        page: &str,
        epoch: u64,
        id: &str,
        key: &[u8; 32],
    ) -> Result<bool> {
        let bytes: Option<Vec<u8>> = self.tx.query_row(
            "SELECT envelope FROM wraps WHERE page=? AND epoch=? AND kind='device' AND recipient=? ORDER BY revision DESC LIMIT 1",
            params![page,sequence(epoch),id], |r| r.get(0),
        ).optional()?;
        let Some(bytes) = bytes else {
            return Ok(false);
        };
        let wrapped = wrap::Envelope::from_json(&bytes)?;
        wrapped.verify_owner(self.root)?;
        let h = wrapped.header()?;
        if h.space != self.space
            || h.page != page
            || h.epoch != epoch.to_string()
            || h.recipient_kind != "device"
            || h.recipient_id != id
            || h.recipient_key != *key
        {
            return Err(OwnerFault::Conflict.into());
        }
        Ok(true)
    }
    pub fn wrap(&self, header: &wrap::Header) -> Result<Option<wrap::Envelope>> {
        header.encode()?;
        if header.space != self.space || header.signer_key != *self.root {
            return Err(OwnerFault::WrongOwner.into());
        }
        let bytes: Option<Vec<u8>> = self.tx.query_row(
            "SELECT envelope FROM wraps WHERE page=? AND epoch=? AND kind=? AND recipient=? AND revision=?",
            params![header.page, sequence(values::decimal(&header.epoch,false)?), header.recipient_kind,
                header.recipient_id, sequence(values::decimal(&header.membership_revision,false)?)], |r| r.get(0),
        ).optional()?;
        bytes
            .map(|b| wrap::Envelope::from_json(&b).map_err(Into::into))
            .transpose()
    }
}
fn read_head(
    connection: &Connection,
    space: &str,
    root: &[u8; 32],
) -> Result<Option<statement::Head>> {
    let row = connection.query_row(
        "SELECT space,root,revision,hash,member_id,member_sign,member_enc FROM owner_state WHERE singleton=1",
        [], |r| Ok((r.get::<_,String>(0)?,r.get::<_,Vec<u8>>(1)?,r.get::<_,String>(2)?,
            r.get::<_,Vec<u8>>(3)?,r.get::<_,String>(4)?,r.get::<_,Vec<u8>>(5)?,r.get::<_,Vec<u8>>(6)?)),
    ).optional()?;
    let Some((stored_space, stored_root, revision, hash, id, signing, encryption)) = row else {
        return Ok(None);
    };
    if stored_space != space || stored_root != root {
        return Err(OwnerFault::WrongOwner.into());
    }
    let key = |v: Vec<u8>| v.try_into().map_err(|_| OwnerFault::Invalid);
    Ok(Some(statement::Head {
        revision: revision.parse()?,
        hash: key(hash)?,
        owner_member: statement::OwnerMember {
            id,
            signing_key: key(signing)?,
            encryption_key: key(encryption)?,
        },
    }))
}

/// Old operations never adopt a scoped publication with the same global ID.
fn legacy_operation(c: &Connection, id: &str, digest: &[u8; 32]) -> Result<Option<Vec<u8>>> {
    let row = c.query_row(
        "SELECT digest,outcome,publication_kind,space,page,original_epoch,original_stream FROM owner_operations WHERE id=?",
        [id], |r| Ok((r.get::<_, Vec<u8>>(0)?, r.get::<_, Vec<u8>>(1)?,
            (2..7).any(|i| !matches!(r.get_ref(i), Ok(rusqlite::types::ValueRef::Null))))),
    ).optional()?;
    match row {
        Some((old, bytes, false)) if old == digest => Ok(Some(bytes)),
        Some(_) => Err(OwnerFault::Conflict.into()),
        None => Ok(None),
    }
}
fn publication_charge(key: &crate::publication::JobKey, outcome: usize) -> Result<usize> {
    key.validate()?;
    [
        key.operation_id.len(),
        32,
        "content".len(),
        key.space_id.len(),
        key.page_id.len(),
        key.original_epoch.len(),
        key.stream_id.len(),
    ]
    .into_iter()
    .try_fold(outcome, |n, v| {
        n.checked_add(v)
            .ok_or_else(|| super::Fault::Capacity.into())
    })
}

#[cfg(test)]
mod people_units {
    use super::{count, size};
    #[test]
    fn counts_and_sizes_read_like_a_person_would_say_them() {
        assert_eq!(count(7), "7");
        assert_eq!(count(5_000), "5,000");
        assert_eq!(count(5_001), "5,001");
        assert_eq!(count(1_234_567), "1,234,567");
        assert_eq!(size(512), "512 bytes");
        assert_eq!(size(1024), "1 KiB");
        assert_eq!(size(256 * 1024), "256 KiB");
        assert_eq!(size(1536), "1.5 KiB");
        assert_eq!(size(24 * 1024 * 1024), "24 MiB");
        assert_eq!(size(26_500_000), "25.3 MiB");
    }
}
