import {
  BrowserAction,
  BrowserDialog,
  BrowserDrawer,
  BrowserList,
  BrowserListRow,
  BusyMark,
  type BrowserDrawerProps,
} from '@tmt/browser-ui/react';
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { Download, Eye, FileText, Image as ImageIcon, Trash2, Upload } from 'lucide-react';
import type { attachment } from '@tmt/colab-client';
import { AttachmentDraft } from './attachment-draft.js';
import { isRaster, useAttachmentOpener } from './attachment-opener.js';
import { AttachmentStaleError, type AttachmentBinding } from './attachment-service.js';
import { AttachmentChips } from './attachment-tray.js';
import { showsFile } from './blocks-attachments.js';
import type { BlockEntry } from './blocks.js';
import type { DocumentFiles } from './document-files.js';
import { SaveHeld, SaveRefused } from './save.js';
import type { PageFiles } from './use-block-editing.js';
import { text } from './strings.js';
import './attachment-tray.css';
import { AttachmentPreview } from './attachment-preview.js';

/** The most files one page document holds (mirrors the native bound). */
const PAGE_FILES = 128;
/** How long one Add waits for a lost connection to come back, over all its files. */
const ADD_RECONNECT_MS = 30_000;
const DOCUMENT = { kind: 'document' } as const;
const settled = () => Promise.resolve(true);
type FileOverlay = {
  kind: 'preview' | 'remove';
  lifetime?: object;
  id: string;
  filename: string;
  trigger: HTMLElement;
};

/** A page of blocks (#9447): a file is added with a block that shows it, and goes with it. */
interface BlockPage {
  /** The editor's part, while the page takes edits. */
  files?: PageFiles;
  blocks?: Readonly<Record<string, BlockEntry>>;
  onAdded(block: string): void;
}
/** The blocks that show a file, and whether one of them shows other things too. */
function shownOn(page: BlockPage | undefined, id: string) {
  const shown = Object.values(page?.blocks ?? {}).flatMap((block) =>
    Object.hasOwn(block, 'deleted') ? [] : (showsFile(block, id) ?? []),
  );
  return { places: shown.length, among: shown.includes('among') };
}

/** The Files surface owns its one overlay and focus return. Drafts and admitted byte reads stay
 * mounted when a preview or confirmation replaces the drawer; commands remain with their owners. */
export function FilesSurface({
  open,
  onDismiss,
  focusFallback,
  notice,
  descriptors,
  binding,
  files,
  page,
  disabled = false,
  readOnly = false,
  afterSave = settled,
}: Pick<BrowserDrawerProps, 'open' | 'onDismiss' | 'focusFallback' | 'notice'> & {
  descriptors: readonly attachment.AttachmentDescriptor[];
  binding?: AttachmentBinding;
  files?: DocumentFiles;
  page?: BlockPage;
  disabled?: boolean;
  readOnly?: boolean;
  afterSave?(): Promise<boolean>;
}) {
  const opener = useAttachmentOpener(files?.attachments ?? binding, DOCUMENT, descriptors);
  const [overlay, setOverlay] = useState<FileOverlay>();
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<string>();
  const removingNow = useRef(false);
  const [removeFailed, setRemoveFailed] = useState<Set<string>>(new Set());
  const returnTo = useRef<HTMLElement | null>(null);
  const current = useRef({ files, page, disabled, readOnly, descriptors, afterSave });
  current.current = { files, page, disabled, readOnly, descriptors, afterSave };
  const nameCounts = new Map<string, number>();
  for (const { filename } of descriptors)
    nameCounts.set(filename, (nameCounts.get(filename) ?? 0) + 1);
  const occurrences = new Map<string, number>();
  const selected = overlay && descriptors.find((d) => d.attachmentId === overlay.id);
  const shown = shownOn(page, overlay?.id ?? '');
  const working = !!opener.busy || !!removing;
  const closeOverlay = () => {
    if (removingNow.current) return;
    if (overlay?.kind === 'preview') opener.hide(overlay.id);
    returnTo.current = overlay?.trigger ?? null;
    setOverlay(undefined);
  };
  useEffect(() => {
    if (!open && overlay && !removingNow.current) {
      if (overlay.kind === 'preview') opener.hide(overlay.id);
      returnTo.current = null;
      setOverlay(undefined);
    }
  }, [open, overlay, opener]);
  useLayoutEffect(() => {
    if (!open || overlay || !returnTo.current) return;
    const trigger = returnTo.current;
    returnTo.current = null;
    if (trigger.isConnected && trigger.getClientRects().length)
      trigger.focus({ preventScroll: true });
    else focusFallback?.()?.focus({ preventScroll: true });
  }, [open, overlay, focusFallback]);
  const remove = async () => {
    if (!overlay || overlay.kind !== 'remove' || removingNow.current || working) return;
    const id = overlay.id;
    const admitted = () => {
      const now = current.current;
      return (
        now.files &&
        !now.disabled &&
        !now.readOnly &&
        now.descriptors.some((d) => d.attachmentId === id)
      );
    };
    if (!admitted()) return;
    removingNow.current = true;
    setRemoving(id);
    setRemoveFailed((previous) => {
      const next = new Set(previous);
      next.delete(id);
      return next;
    });
    try {
      if (await current.current.afterSave()) {
        if (!admitted()) throw new Error('File removal is no longer admitted');
        const { files, page, descriptors } = current.current;
        if (page) await page.files!.remove(descriptors.find((d) => d.attachmentId === id)!);
        else await files!.remove([id]);
      }
    } catch {
      setRemoveFailed((previous) => new Set(previous).add(id));
    } finally {
      removingNow.current = false;
      setRemoving(undefined);
      returnTo.current = overlay.trigger;
      setOverlay(undefined);
    }
  };
  return (
    <>
      <BrowserDrawer
        open={open && !overlay}
        title={text.files}
        panel="files"
        onDismiss={onDismiss}
        focusFallback={focusFallback}
        notice={notice}
      >
        <div className="files-panel" data-testid="files-panel">
          <h3>{text.filesCount(descriptors.length)}</h3>
          {opener.unlistedFailure && <p role="alert">{text.attachmentReason.changed}</p>}
          {descriptors.length > 0 && (
            <BrowserList label={text.filesListLabel} className="files-list">
              {descriptors.map((d) => {
                const raster = isRaster(d),
                  opening = opener.busy === d.attachmentId;
                const total = nameCounts.get(d.filename)!;
                const index = (occurrences.get(d.filename) ?? 0) + 1;
                occurrences.set(d.filename, index);
                const position = total > 1 ? text.filePosition(index, total) : '';
                const Icon = raster ? ImageIcon : FileText;
                const mark = (active: boolean) => (active ? <BusyMark /> : <span />);
                return (
                  <BrowserListRow
                    key={d.attachmentId}
                    data-testid="file-row"
                    data-attachment-id={d.attachmentId}
                    leading={
                      <span className="files-type-mark">
                        <Icon aria-hidden />
                      </span>
                    }
                    title={<span className="attachment-name">{d.filename}</span>}
                    metadata={position + text.attachmentSize(Number(d.plaintextBytes))}
                    state={
                      opener.failed.has(d.attachmentId) ? (
                        <span role="alert">
                          {text.attachmentReason[opener.failed.get(d.attachmentId)!]}
                        </span>
                      ) : removeFailed.has(d.attachmentId) ? (
                        <span role="alert">{text.filesRemoveFailed}</span>
                      ) : files && d.epoch !== files.epoch ? (
                        text.filesResealing
                      ) : null
                    }
                    actions={
                      <>
                        {!readOnly && raster && (
                          <BrowserAction
                            type="button"
                            variant="secondary"
                            label={text.attachmentPreview}
                            leadingIcon={<Eye />}
                            busy={working}
                            busyMark={mark(opening)}
                            disabled={!(files?.attachments ?? binding)}
                            onActivate={(event) => {
                              if (event.isTrusted) {
                                const trigger = event.currentTarget;
                                const chosen: FileOverlay = {
                                  kind: 'preview',
                                  id: d.attachmentId,
                                  filename: d.filename,
                                  trigger,
                                };
                                setOverlay(chosen);
                                void opener.preview(d, undefined, (lifetime) =>
                                  setOverlay((shown) =>
                                    shown === chosen ? { ...chosen, lifetime } : shown,
                                  ),
                                );
                              }
                            }}
                          />
                        )}
                        <BrowserAction
                          type="button"
                          variant="secondary"
                          label={text.attachmentDownload}
                          leadingIcon={<Download />}
                          busy={working}
                          busyMark={mark(opening && !raster)}
                          disabled={!(files?.attachments ?? binding)}
                          onActivate={(event) => {
                            if (event.isTrusted) void opener.download(d);
                          }}
                        />
                        {files && !readOnly && (
                          <BrowserAction
                            type="button"
                            variant="ghost"
                            label={text.attachRemove}
                            leadingIcon={<Trash2 />}
                            busy={working}
                            busyMark={mark(removing === d.attachmentId)}
                            disabled={disabled || adding}
                            onActivate={(event) => {
                              if (event.isTrusted)
                                setOverlay({
                                  kind: 'remove',
                                  id: d.attachmentId,
                                  filename: position + d.filename,
                                  trigger: event.currentTarget,
                                });
                            }}
                          />
                        )}
                      </>
                    }
                  />
                );
              })}
            </BrowserList>
          )}
          {files ? (
            <FilesUpload
              descriptors={descriptors}
              files={files}
              page={page}
              disabled={disabled}
              afterSave={afterSave}
              readOnly={readOnly}
              adding={adding}
              setAdding={setAdding}
            />
          ) : (
            !descriptors.length && <p className="files-empty">{text.filesEmpty}</p>
          )}
        </div>
      </BrowserDrawer>
      {open && overlay?.kind === 'preview' && (
        // The same image viewer Chat images and image blocks open in.
        <AttachmentPreview
          images={[selected ?? overlay]}
          index={0}
          url={
            selected && overlay.lifetime === opener.lifetime
              ? opener.shown[selected.attachmentId]
              : undefined
          }
          error={
            // No lifetime yet means the read has not been admitted: the picture is still coming.
            !selected || (overlay.lifetime && overlay.lifetime !== opener.lifetime)
              ? text.attachmentReason.changed
              : opener.failed.has(selected.attachmentId)
                ? text.attachmentReason[opener.failed.get(selected.attachmentId)!]
                : undefined
          }
          trigger={overlay.trigger}
          select={() => {}}
          close={closeOverlay}
          download={() => {
            if (selected) void opener.download(selected);
          }}
        />
      )}
      <BrowserDialog
        className="files-remove"
        open={open && overlay?.kind === 'remove'}
        title={text.filesRemoveTitle(overlay?.filename ?? '')}
        restoreFocus={false}
        onDismiss={closeOverlay}
        actions={
          <>
            <BrowserAction
              type="button"
              variant="secondary"
              label={text.filesCancel}
              busy={!!removing}
              onActivate={closeOverlay}
            />
            <BrowserAction
              type="button"
              variant="destructive"
              label={text.filesRemoveConfirm}
              busy={!!removing}
              busyMark={<BusyMark />}
              disabled={!selected || disabled || readOnly || !files || shown.among}
              onActivate={(event) => {
                if (event.isTrusted) void remove();
              }}
            />
          </>
        }
      >
        <p>
          {shown.among
            ? text.filesRemoveAmong
            : shown.places
              ? text.filesRemoveShown(shown.places)
              : text.filesRemoveHint}
        </p>
        {!selected && <p role="alert">{text.attachmentReason.changed}</p>}
      </BrowserDialog>
    </>
  );
}

/** The writer's retained staging owner. Choosing files only adds local chips; Add to page
 * uploads them, proves them, and saves the references. The surface owns the file rows. */
function FilesUpload({
  descriptors,
  files,
  page,
  disabled,
  afterSave,
  readOnly = false,
  adding,
  setAdding,
}: {
  adding: boolean;
  setAdding(value: boolean): void;
  descriptors: readonly attachment.AttachmentDescriptor[];
  files: DocumentFiles;
  page?: BlockPage;
  disabled: boolean;
  /** Settles once a Source save in flight has landed: true if it did, false if it failed. */
  afterSave(): Promise<boolean>;
  readOnly?: boolean;
}) {
  // A same-page reopen may replace the files owner; the draft keeps its picked bytes and reads
  // the current owner at each upload.
  const owner = useRef(files);
  useEffect(() => {
    owner.current = files;
  }, [files]);
  const target = useRef(page);
  useEffect(() => {
    target.current = page;
  }, [page]);
  const listed = useRef(descriptors);
  useEffect(() => {
    listed.current = descriptors;
  }, [descriptors]);
  const [draft] = useState(
    () =>
      new AttachmentDraft(
        () => owner.current.attachments,
        () => owner.current.target(),
      ),
  );
  useEffect(() => () => draft.dispose(), [draft]);
  const staged = useSyncExternalStore(draft.subscribe, draft.getSnapshot);
  /** What became of the last Add. */
  const [error, setError] = useState<string>();
  /** A save that began while the files were read is in flight now. */
  const latest = useRef(afterSave);
  useEffect(() => {
    latest.current = afterSave;
  }, [afterSave]);
  /** The last Add ended without a connection, so the next one asks for its unconfirmed file first. */
  const cutOff = useRef(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const restoreFocus = () => heading.current?.focus({ preventScroll: true });
  /** Uploads and saves what is staged; what stopped it, or nothing when all of it is on the page. */
  const addOnce = async () => {
    const prepared = await draft.prepare();
    if (!prepared.ok) return text.filesBlocked[prepared.why];
    const stored = prepared.attach?.stored ?? [];
    // The answer to a save can be lost with its connection.
    const on = new Set(listed.current.map(({ attachmentId }) => attachmentId));
    if (stored.every(({ original }) => on.has(original.descriptor.attachmentId))) return;
    try {
      const page = target.current;
      if (!page) await owner.current.add(stored);
      else if (page.files) page.onAdded(await page.files.add(stored));
      else return text.filesBlocked.connection;
    } catch (failure) {
      if (failure instanceof SaveHeld) return text.filesBlocked.connection;
      if (failure instanceof SaveRefused && failure.message)
        return text.filesBlocked.because(failure.message);
      if (!(failure instanceof AttachmentStaleError)) return text.filesBlocked.save;
      draft.stale(failure.attachmentIds);
      return text.filesBlocked.stale;
    }
  };
  const add = async (trigger: HTMLButtonElement) => {
    if (adding || disabled) return;
    setError(undefined);
    if (descriptors.length + staged.chips.length > PAGE_FILES) {
      setError(text.filesFull);
      return;
    }
    setAdding(true);
    try {
      // The save and the files of this press. Either can be over before the other: a save that
      // failed is then no longer in flight, and a file that was lost is no longer missed.
      const saved = afterSave();
      if (!(await draft.whole())) {
        setError(text.filesBlocked.unread);
        return;
      }
      // A save in flight lands first; if it fails, nothing is added and the chips stay staged.
      if (!(await saved) || !(await latest.current())) {
        setError(text.filesBlocked.source);
        return;
      }
      // A connection lost on the way is no answer about a file: the same Add goes on over the next
      // one (#8370). Whatever else fails is told at once.
      const until = Date.now() + ADD_RECONNECT_MS;
      for (;;) {
        if (cutOff.current && !(await draft.reconnected(until))) {
          setError(text.filesBlocked.connection);
          return;
        }
        cutOff.current = false;
        const line = owner.current.attachments.line?.();
        const problem = await addOnce();
        if (!problem) break;
        const { attachments } = owner.current;
        if (!attachments.line || (line && line === attachments.line())) {
          setError(problem);
          return;
        }
        cutOff.current = true;
      }
      // Committing removes Add. Keep keyboard navigation in Files unless the user moved on.
      if (document.activeElement === trigger) restoreFocus();
      if (target.current) setError(text.filesAdded(staged.chips.length));
      draft.committed();
    } finally {
      setAdding(false);
    }
  };
  const attachable = !readOnly && !disabled && !adding;
  return (
    <section className="files-add">
      {!readOnly && (
        <>
          <h3 ref={heading} tabIndex={-1}>
            {text.filesChooseTitle}
          </h3>
          <p>{page ? text.filesChooseHintBlocks : text.filesChooseHint}</p>
        </>
      )}
      {!descriptors.length && !staged.chips.length && (
        <p className="files-empty">{text.filesEmpty}</p>
      )}
      {!readOnly && (
        <>
          <div className="annotation-status-row">
            <input
              type="file"
              multiple
              aria-label={text.filesChoose}
              disabled={!attachable}
              onChange={(event) => {
                const selected = [...(event.currentTarget.files ?? [])];
                event.currentTarget.value = '';
                if (selected.length) void draft.add(selected);
              }}
            />
            <AttachmentChips draft={draft} disabled={!attachable} restoreFocus={restoreFocus} />
            <p role="status" className="annotation-hint">
              {error}
            </p>
            {staged.chips.length > 0 && (
              <BrowserAction
                type="button"
                variant="primary"
                leadingIcon={<Upload />}
                label={text.filesAdd}
                busy={adding}
                busyMark={<BusyMark />}
                disabled={disabled || (!adding && draft.uploading)}
                onActivate={(event) => {
                  if (event.isTrusted) void add(event.currentTarget);
                }}
              />
            )}
          </div>
          <p className="files-upload-note">{text.filesChooseNote}</p>
        </>
      )}
    </section>
  );
}
