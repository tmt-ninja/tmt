//! L2 product bounds, distinct from the disposable #830 fixture budgets.
use std::time::Duration;

/// Immutable app inventory. Each file is one reply through Remote's mount, which relays at most
/// 16 MiB per reply; the whole inventory is bounded by `APP_BYTES`.
pub use crate::app_inventory::{APP_BYTES, APP_FILES};

/// The largest embedded declaration or admission text: Remote's `DECLARATION_BYTES` and
/// `DECLARATION_ARTIFACT_BYTES`, which Colab cannot import (Colab does not depend on Remote).
pub const DECLARATION_TEXT_BYTES: usize = 64 * 1024;
/// The strict envelope, allowing each text its worst-case sixfold JSON escaping.
pub const DECLARATION_REPLY_BYTES: usize = 12 * DECLARATION_TEXT_BYTES + 4096;
/// Private serve failure envelope, also bounded when stop reads it.
pub const REMOTE_FAILURE_BYTES: usize = 16 * 1024;
/// Owned Remote shutdown, including reaping and reader joins.
pub const REMOTE_CLEANUP: Duration = Duration::from_secs(5);
/// Grace before killing an owned Remote group, while its leader is unreaped.
pub const REMOTE_STOP_GRACE: Duration = Duration::from_secs(3);
pub const SOCKETS: usize = 16;
/// Owned per-generation admission workers; the dispatcher never waits on them.
pub const OBJECT_CALLBACK_WORKERS: usize = 2;
/// Matches Remote's callback bound, clipped to the pending request deadline.
pub const OBJECT_CALLBACK: Duration = Duration::from_secs(5);

/// Live colab-sync-v2 tunnels, matching the remote door's colab mount cap.
pub const TUNNELS: usize = 16;
/// A tunnel that receives no inbound bytes for this long closes. The remote door applies the
/// same 120 s to its splice, so an idle connection must keep bytes moving both ways.
pub const TUNNEL_IDLE: Duration = Duration::from_secs(120);
/// An established connection pings its peer this often; the browser answers with a Pong
/// automatically. Well inside [`TUNNEL_IDLE`], so an idle tab never drops its tunnel (a drop
/// costs a journaled Remote read to diagnose, and Remote keeps only 1000 of those per day).
pub const KEEPALIVE: Duration = Duration::from_secs(30);
pub const HEADER_BYTES: usize = 8 * 1024;
pub const HEADER_FIELDS: usize = 32;
pub const HTTP_BODY_BYTES: usize = 64 * 1024;
/// Remote's display-only module-description v1 count bound, without a Remote dependency.
pub const DESCRIBE_COUNT: usize = 9999;
/// Raw update-v1 content bytes, before envelope/base64 expansion.
pub use crate::decoder::UPDATE_BYTES as CONTENT_UPDATE_BYTES;
/// All-or-none owner wrap publication bound for a single transaction.
pub const OWNER_WRAPS: usize = 512;
/// Local page catalog bound, including retained tombstones.
pub const PAGES: usize = 1000;
/// Literal page-search inputs and complete ranged/search output (never silently truncated).
pub const PAGE_READ_PATTERN_BYTES: usize = 4 * 1024;
pub const PAGE_READ_CONTEXT_LINES: usize = 1000;
pub const PAGE_READ_MATCHES: usize = 1000;
pub const PAGE_READ_OUTPUT_BYTES: usize = 8 * 1024 * 1024;
/// Worst-case JSON escaping of bounded source/title plus the payload's base64 layer.
pub const LOCAL_CREATE_PAYLOAD_BYTES: usize =
    6 * (crate::decoder::BASELINE_BYTES + crate::decoder::BASELINE_TITLE_BYTES) + 1024;
pub const LOCAL_MANAGEMENT_BODY_BYTES: usize = LOCAL_CREATE_PAYLOAD_BYTES.div_ceil(3) * 4 + 2048;
/// One route-owned body rule for acquisition and local callers.
pub fn http_body_bytes(path: &str) -> usize {
    if path == crate::page::ipc::PATH {
        crate::publication::LOCAL_WRITE_BYTES
    } else if path == crate::design_library_fetch::PATH {
        1024
    } else if path == crate::registration::WORK_NUMBERS_PATH {
        192 * 1024
    } else if path == crate::management::LOCAL_PATH {
        LOCAL_MANAGEMENT_BODY_BYTES
    } else {
        HTTP_BODY_BYTES
    }
}
pub const WS_FRAME_BYTES: usize = 64 * 1024;
pub const SEND_QUEUE_FRAMES: usize = 8;
/// Header-declared raster pixels admitted for type detection and browser previews.
pub const ATTACHMENT_PREVIEW_PIXELS: u64 = 16_000_000;
pub const OBJECT_BYTES: usize = 16 * 1024 * 1024 + 2 * 1024;
pub const PAGE_BYTES: usize = 64 * 1024 * 1024;
pub const PAGE_RECEIPTS: usize = 100_000;
pub const ACQUISITION: Duration = Duration::from_secs(2);
pub const RESPONSE: Duration = Duration::from_secs(1);
/// Maximum age of a full live-peer admission sweep without an explicit authority change.
pub const ADMISSION_RECHECK: Duration = Duration::from_secs(1);
/// Absolute queue, native capture and object-channel reply bound for one sync request.
pub const OBJECT_REPLY: Duration = Duration::from_secs(15);
/// A publish reply also waits for the serve to combine the writer's own tail: at most this many
/// isolated decoder runs (a merge per namespace, then the before/after projections).
pub const PUBLISH_DECODES: u32 = 4;
/// How long after it has read a publish request the serve may still publish its combine.
pub const PUBLISH_COMBINE: Duration = crate::decoder::DEADLINE.saturating_mul(PUBLISH_DECODES);
/// Absolute wait for a publish reply, from the moment the client finished sending: delay before
/// the serve reads the request (at most `ACQUISITION`), the combine window, and the response
/// interval. The serve abandons a combine `PUBLISH_COMBINE` after reading the request, so the
/// page never changes after the reply that reports it.
pub const PUBLISH_REPLY: Duration = ACQUISITION
    .saturating_add(PUBLISH_COMBINE)
    .saturating_add(RESPONSE);

/// A requested compaction is the combine itself (`PUBLISH_DECODES` isolated decoder runs) and one
/// more decode of the page afterwards, to report its source hash.
pub const COMPACT_COMBINE: Duration = PUBLISH_COMBINE;
/// Absolute wait for a compaction reply, from the moment the client finished sending: the delay
/// before the serve reads the request, the combine window, the final decode and the response.
pub const COMPACT_REPLY: Duration = ACQUISITION
    .saturating_add(COMPACT_COMBINE)
    .saturating_add(crate::decoder::DEADLINE)
    .saturating_add(RESPONSE);

/// One root-local attachment read answers with at most one whole plaintext attachment.
pub const ATTACHMENT_READ_BYTES: usize = tmt_colab_model::attachment::PLAINTEXT_BYTES;
/// The serve's interval to write that reply to its local reader.
pub const ATTACHMENT_RESPONSE: Duration = Duration::from_secs(5);
/// Absolute wait for an attachment read reply, from the moment the client finished sending: the
/// delay before the serve reads the request, its object-channel read bound and the reply.
pub const ATTACHMENT_READ_REPLY: Duration = ACQUISITION
    .saturating_add(OBJECT_REPLY)
    .saturating_add(ATTACHMENT_RESPONSE);

/// One native attach seals, uploads at most one whole payload, reads it back and publishes twice,
/// all inside the serve; the caller waits this budget plus the interval to write the reply.
pub const ATTACH_BUDGET: Duration = Duration::from_secs(300);
pub const ATTACHMENT_ATTACH_REPLY: Duration = ACQUISITION
    .saturating_add(ATTACH_BUDGET)
    .saturating_add(ATTACHMENT_RESPONSE);

/// Per-page sync namespace inventory / cursor budget. Store writes are unaffected.
pub const SYNC_NAMESPACES: usize = 256;
/// Raw bytes per chunk; base64 and control fields fit in a 64 KiB frame.
pub const CHUNK_BYTES: usize = 32 * 1024;
pub const CHUNK_COUNT: usize = OBJECT_BYTES.div_ceil(CHUNK_BYTES);
/// Chunk frames of the largest source a browser Save may carry.
pub const SAVE_CHUNKS: usize = crate::decoder::BASELINE_BYTES.div_ceil(CHUNK_BYTES);
/// How long a Save may take to arrive, from its first frame to its last chunk. An append keeps
/// `ACQUISITION`: a whole source is up to `SAVE_CHUNKS` frames rather than one envelope.
pub const SAVE_UPLOAD: Duration = Duration::from_secs(10);
/// A save carrying hunks, and a block batch of the CLI, is evaluated again on a page that moved
/// after its last evaluation, this many more times, as `page patch` does.
pub const SAVE_EVALUATIONS: usize = 3;
/// Serialized update envelope reserve including base64 expansion and JSON syntax.
pub const UPDATE_BYTES: usize = (CONTENT_UPDATE_BYTES + 2048) * 4 / 3 + 2048;
/// Exact signed statement JSON cap, including base64 expansion and framing.
pub const STATEMENT_BYTES: usize = (tmt_colab_model::payload::MAX_BYTES + 1024) * 4 / 3 + 2048;
/// Bootstrap descriptor is metadata, not the baseline object itself.
pub const SYNC_CONTEXT_BYTES: usize = 8 * 1024;

/// Inert discussion text and quote-selector context bounds.
pub const PUBLISHER_AGENT_BYTES: usize = 128;
/// The author's reason for a `canvas` page layout (#3926), in UTF-8 bytes.
pub const LAYOUT_REASON_BYTES: usize = 1024;
pub const COMMENT_BODY_BYTES: usize = 16 * 1024;
pub const COMMENT_CONTEXT_BYTES: usize = 128;
pub const COMMENT_CONTEXT_POINTS: usize = 32;
/// The largest comment sequence: 2^53 - 1, the largest integer a browser number holds exactly.
pub const MAX_SEQUENCE: u64 = 9_007_199_254_740_991;
/// One generic immutable own-record preparation batch.
pub const OWN_RECORDS: usize = 32;
/// Frozen status recipients, bounded independently from comment text.
pub const STATUS_RECIPIENTS: usize = 1000;
/// Projects (contract: Projects): display-only names in the owner store. `PROJECT_POINTS` bounds one
/// name, `PAGE_PROJECTS` the names on one page, `SPACE_PROJECTS` the names in the space and
/// `SPACE_PROJECT_PAGES` every page-in-project assignment, so the `/api/pages` reply stays under its
/// 2 MiB cap with 1,000 pages.
pub const PROJECT_POINTS: usize = 32;
pub const PAGE_PROJECTS: usize = 8;
pub const SPACE_PROJECTS: usize = 256;
pub const SPACE_PROJECT_PAGES: usize = 1000;
/// Maximum ranked work items held for one owner project.
pub const PROJECT_ORDER_ITEMS: usize = 256;
/// Pinned pages (contract: Pins): at most this many in the space, so the owner list stays short and
/// the `/api/pages` reply stays under its cap.
pub const SPACE_PINS: usize = 20;
/// Pinned projects (contract: Projects): at most this many names in the owner's sidebar list.
/// `AUTOMATIC_PROJECT_PINS` is how many recently used projects the sidebar shows until the owner
/// first writes the list.
pub const SPACE_PROJECT_PINS: usize = 20;
pub const AUTOMATIC_PROJECT_PINS: usize = 5;
/// Pages one `page.projects` request may change, in one store transaction (the payload stays under
/// the 16 KiB management cap for ordinary names; a larger batch is several requests).
pub const PROJECT_REQUEST_PAGES: usize = 64;
/// Structured shell value and reference bounds (contract: Dashboards).
pub const SHELL_ITEMS: usize = 256;
pub const SHELL_BYTES: usize = 128 * 1024;
pub const SHELL_NOTE_BYTES: usize = 512;
pub const SHELL_AUDIENCE_BYTES: usize = 128;
/// Structured-page block bounds (contract: Structured pages). Tombstones count toward `BLOCKS`;
/// compaction is what removes them.
pub const BLOCKS: usize = 2048;
pub const BLOCKS_PURGE_ABOVE: usize = BLOCKS * 3 / 4;
pub const BLOCK_PROPS_BYTES: usize = 8 * 1024;
pub const BLOCK_TEXT_BYTES: usize = 64 * 1024;
pub const BLOCK_CELL_BYTES: usize = 4 * 1024;
pub const BLOCK_ROW_CELLS: usize = 64;
pub const BLOCK_TABLE_ROWS: usize = 512;
pub const BLOCK_TABLE_COLUMNS: usize = 32;
pub const BLOCK_DOCUMENT_BYTES: usize = 4 * 1024 * 1024;
pub const BLOCK_BATCH_OPS: usize = 256;
pub const BLOCK_BATCH_BYTES: usize = 1024 * 1024;
/// A tombstone older than this is dropped, with its subtree, when the page is compacted.
pub const BLOCK_UNDO_WINDOW_MS: u64 = 7 * 24 * 60 * 60 * 1000;
/// The two-line summary of a structured page value (`shell`, `work`): line 1 says where it is,
/// line 2 what comes next.
pub const SUMMARY_LINE1_POINTS: usize = 24;
pub const SUMMARY_LINE2_POINTS: usize = 60;
/// The most direct sub-pages one page lists (contract: Work). The whole `meta.work` value is one
/// replacement, so it stays within the shell's single-update size.
pub const SUBPAGES: usize = 256;
/// A browser sub-page batch is bounded before any page is made.
pub const SUBPAGE_BATCH_ENTRIES: usize = 128;
pub const SUBPAGE_BATCH_BYTES: usize = 48 * 1024;
pub const WORK_BYTES: usize = 128 * 1024;
/// Legacy-migration-only: the most tasks a task-era version 1 value held. It is still read while
/// the serve rewrites it as version 2 (#5825); nothing writes it any more.
pub const WORK_TASKS: usize = 256;
/// Live page list (contract: Live page list): a held `GET /api/pages/after/<token>` waits at most
/// `PAGE_LIST_HOLD` for the list to change, checking every `PAGE_LIST_POLL`, and at most
/// `PAGE_LIST_HOLDS` wait at once on one serve. The hold stays under Remote's
/// `limits::MOUNT_RESPONSE` (15 s); Remote's door closes in-flight mounted requests at stop
/// (#6171), so it need not stay under `REMOTE_STOP_GRACE`.
pub const PAGE_LIST_HOLD: Duration = Duration::from_secs(10);
pub const PAGE_LIST_POLL: Duration = Duration::from_millis(250);
pub const PAGE_LIST_HOLDS: usize = 4;
/// The most the owner's `/api/pages` reply may hold: the browser refuses a longer one
/// (`DISCOVERY_BYTES` in `bootstrap.ts` holds the same number). The 1,000-row worst case without
/// titles is 1,052,197 bytes, so every row's longest title fits as well.
pub const DISCOVERY_BYTES: usize = 2 * 1024 * 1024;
/// The longest page title the owner's local title projection keeps, in UTF-8 bytes: a longer one is
/// not stored, so every consumer's reply stays bounded and shows its own fallback instead. The title
/// is measured after it is made one line of plain text (control and bidirectional formatting
/// characters become spaces, whitespace collapses).
pub const PAGE_TITLE_BYTES: usize = 512;
/// Page markup the browser admits (`questions.ts` holds the same numbers; the shared vectors in
/// `contracts/vectors/page-markup-v1.json` fail when they differ).
/// Elements a page may nest. A browser's parser stops nesting at the same depth (512), and the
/// checker's tree builder scans its open elements on every start tag, so deeper is not judged.
pub const PAGE_DEPTH: usize = 512;
pub const QUESTION_PAGE: usize = 50;
/// `tmt-review` sections a page may hold (`REVIEW_LIMIT` in the app's `questions.ts`).
pub const REVIEW_PAGE: usize = 50;
pub const READING_PAGE: usize = 50;
/// Pending items the owner chapter details name (the first by rank; the count is `needsYou`), and
/// the longest excerpt of the page's latest comment (`reading-details.ts` holds the same numbers).
pub const NEEDS_PASSAGES: usize = 20;
pub const LATEST_POINTS: usize = 160;
/// Complete owner-only chapter detail reply (readings, named passages and the latest excerpt, all
/// at their longest); numeric discovery keeps its separate 2 MiB cap. `reading-details.ts` holds
/// the same number.
pub const SUMMARY_DETAILS_BYTES: usize = 192 * 1024;
/// Maximum time spent projecting quote anchors for one owner summary.
pub const SUMMARY_PROJECTION_TIMEOUT: Duration = Duration::from_millis(200);
/// Maximum admitted question, review and reading items in one page summary.
pub const NEEDS_YOU_ITEMS: usize = QUESTION_PAGE + REVIEW_PAGE + READING_PAGE;
pub const QUESTION_TITLE_POINTS: usize = 200;
/// The most rounds a question block asks (#7452): the current one and at most nine before it.
pub const QUESTION_ROUNDS: u64 = 10;
/// A question block's props with its earlier rounds kept (#7452): ten rounds of a full form.
pub const QUESTION_PROPS_BYTES: usize = 80 * 1024;
/// A question's description, the background drawn under its title: a block's `description` prop in
/// UTF-8 bytes, and the `data-question-description` child of a `tmt-question` in code points (every
/// block description fits it, so a block page rendered as HTML keeps its descriptions).
pub const QUESTION_DESCRIPTION_BYTES: usize = 2000;
pub const QUESTION_DESCRIPTION_POINTS: usize = 2000;
/// Display-only summary of the latest verified answer; full text stays in its comment.
pub const QUESTION_ANSWER_POINTS: usize = 200;
pub const QUESTION_CHOICES: usize = 20;
pub const QUESTION_CHOICE_POINTS: usize = 200;
/// Optional choice description, in Unicode code points.
pub const QUESTION_CHOICE_DESCRIPTION_POINTS: usize = 200;
pub const QUESTION_AGENT_POINTS: usize = 64;
/// Direct questions a `tmt-questions` group holds, and the longest tab label of one of them.
pub const GROUP_QUESTIONS: usize = 12;
pub const GROUP_LABEL_POINTS: usize = 24;
/// Page images worth a warning: one `data:` image above `DATA_IMAGE_BYTES`, or all of them above
/// `DATA_IMAGES_TOTAL_BYTES`. A reference (`colab-attachment:`) is the way to carry anything larger.
pub const DATA_IMAGE_BYTES: usize = 32 * 1024;
pub const DATA_IMAGES_TOTAL_BYTES: usize = 256 * 1024;
/// Unique `colab-attachment:` references one render resolves (`IMAGE_REFERENCES` in the app).
pub const ATTACHMENT_REFS: usize = 128;
/// An attachment object that no retained reference reaches is removed this long after this
/// machine first saw it unreferenced (#5284); a new reference restarts the wait.
pub const ATTACHMENT_UNREFERENCED_GRACE_MS: u64 = 30 * 24 * 60 * 60 * 1000;
/// Listing pages one removal pass reads: Remote's 1,024-entry namespace cap in pages of 256. A
/// namespace that does not fit decides nothing.
pub const ATTACHMENT_LIST_PAGES: usize = 4;
/// Removals one pass asks for; the rest wait for the page's next turn.
pub const ATTACHMENT_REMOVE_BATCH: usize = 16;
/// Each listing or removal request's own deadline.
pub const ATTACHMENT_REQUEST: std::time::Duration = std::time::Duration::from_secs(5);
/// Effective unreleased identity edit locks attributed to one writer.
pub const EDIT_LOCKS_PER_WRITER: usize = 8;
/// Current identity lock cells in one writer, including release tombstones.
pub const EDIT_LOCK_HOLDERS_PER_WRITER: usize = 1000;

/// Owners one Work home activity read asks about (#6474).
pub const WORK_ACTIVITY_OWNERS: usize = 256;
/// Work items one page contributes to the owner list: its first visible to-dos (#6474).
pub const WORK_TODOS: usize = 64;
/// A to-do work item's text in the owner list, in bytes; longer text is cut on a character.
pub const WORK_TODO_TEXT: usize = 256;

/// Maximum outstanding Local HTTP read proofs retained by the Colab serve.
pub const OBJECT_HTTP_PERMITS: usize = 512;
pub const OBJECT_HTTP_MINT_BATCH: usize = 16;

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_combine_ends_before_the_client_stops_waiting_even_after_an_acquisition_delay() {
        // The client waits from the end of its send. The serve may read the request up to
        // ACQUISITION later and then combines for PUBLISH_COMBINE; that must end a response
        // interval before the client gives up.
        assert_eq!(ACQUISITION + PUBLISH_COMBINE, PUBLISH_REPLY - RESPONSE);
    }
}
