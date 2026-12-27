import { BrowserAction, BrowserList, BrowserListRow } from '@tmt/browser-ui/react';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import { Check, FileCode, FileJson, FileText } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { CodeUnavailableError } from './code-unavailable.js';
import { Downloads } from './downloads.js';
import { DISCLOSURE, PAGE_FILES, STANDALONE_FILE, type ExportFile } from './export-files.js';
import type { ListedAttachment } from './export.js';
import type { PageBinding } from './transport.js';
import type { DesignSystemSource } from './design-system.js';
import type { StandaloneOutcome } from './standalone.js';
import { BrowserDrawer } from '@tmt/browser-ui/react';
import { text } from './strings.js';
import './attachment-tray.css';

/** Downloads stay in trusted chrome; no renderer message opens this panel. */
export function ExportPanel({
  binding,
  designSystems,
  blocked,
  drawer = false,
  opened,
  changeOpen,
  notice,
}: {
  binding?: PageBinding;
  /** Where the page's frame reads its pinned design system, so its copy carries the same (#6157). */
  designSystems?: DesignSystemSource;
  blocked: boolean;
  notice?: ReactNode;
  drawer?: boolean;
  opened?: boolean;
  changeOpen?(open: boolean): void;
}) {
  const [localOpen, setLocalOpen] = useState(false);
  const open = opened ?? localOpen;
  const setOpen = changeOpen ?? setLocalOpen;
  const [state, setState] = useState<'preparing' | 'ready' | 'failed' | 'no-code'>('preparing');
  const [requested, setRequested] = useState<ExportFile[]>([]);
  // Each attachment of this copy with its outcome; the page files are the same four, plus the
  // standalone copy of a page that opts in to the runtime.
  const [attachments, setAttachments] = useState<readonly ListedAttachment[]>([]);
  const [standalone, setStandalone] = useState<StandaloneOutcome | undefined>();
  /** The files of a page that keeps a whiteboard, which has no `page.html`. */
  const [board, setBoard] = useState<readonly ExportFile[]>();
  const current = useRef<Downloads | null>(null);
  useEffect(() => {
    if (!open || !binding || blocked) return;
    let active = true;
    setState('preparing');
    setRequested([]);
    setAttachments([]);
    setStandalone(undefined);
    setBoard(undefined);
    void binding.export(designSystems).then(
      (bundle) => {
        if (!active) return;
        current.current = new Downloads(bundle);
        setAttachments(bundle.attachments);
        setStandalone(bundle.standalone);
        const names = bundle.files.map(({ name }) => name);
        if (names.includes('board.json'))
          setBoard(names.filter((name) => !name.startsWith('attachments/')));
        setState('ready');
      },
      (error: unknown) => {
        if (active) setState(error instanceof CodeUnavailableError ? 'no-code' : 'failed');
      },
    );
    return () => {
      active = false;
      current.current?.close();
      current.current = null;
    };
  }, [binding, designSystems, open, blocked]);
  useEffect(() => {
    if (blocked && open && !notice) setOpen(false);
  }, [blocked, open, setOpen, notice]);
  function download(name: ExportFile) {
    try {
      if (!current.current || blocked) return;
      current.current.request(name);
      setRequested((previous) => (previous.includes(name) ? previous : [...previous, name]));
    } catch {
      setState('failed');
    }
  }
  const pageFiles =
    board ??
    (standalone?.included ? [PAGE_FILES[0]!, STANDALONE_FILE, ...PAGE_FILES.slice(1)] : PAGE_FILES);
  const downloadable = pageFiles.length + attachments.filter((a) => a.file).length;
  const content = (
    <section className="export-panel" aria-label={text.export}>
      {!drawer && <h2>{text.export}</h2>}
      <p>{DISCLOSURE}</p>
      <p>{text.exportDiscussions}</p>
      <p role="status">
        {state === 'preparing'
          ? text.exportPreparing
          : state === 'failed'
            ? text.exportFailed
            : state === 'no-code'
              ? text.lateDialog.failed
              : requested.length === downloadable
                ? text.exportRequested
                : requested.length > 0
                  ? text.exportPartial
                  : text.exportReady}
      </p>
      <section className="export-page-files">
        <h3>{text.filesListLabel}</h3>
        <BrowserList label={text.filesListLabel} className="export-file-list">
          {pageFiles.map((name) => {
            const Icon = name.endsWith('.html')
              ? FileCode
              : name.endsWith('.json')
                ? FileJson
                : FileText;
            return (
              <BrowserListRow
                key={name}
                title={name}
                leading={<Icon aria-hidden />}
                state={null}
                actions={
                  <div className="export-download">
                    <BrowserAction
                      type="button"
                      variant="secondary"
                      label={text.exportDownload(name)}
                      visibleLabel={text.attachmentDownload}
                      disabled={blocked || state !== 'ready'}
                      onActivate={(event) => {
                        if (event.isTrusted) download(name);
                      }}
                    />
                    {requested.includes(name) && <Check aria-hidden />}
                  </div>
                }
              />
            );
          })}
        </BrowserList>
      </section>
      {standalone?.included && <p>{text.exportStandaloneNote}</p>}
      {standalone?.included === false && (
        <p role="status">
          {text.exportStandaloneMissing[standalone.reason ?? 'runtime-unavailable']}
        </p>
      )}
      {attachments.length > 0 && (
        <section className="export-attachments" aria-label={text.exportAttachments}>
          <h3>{text.exportAttachments}</h3>
          <BrowserList label={text.exportAttachments}>
            {attachments.map((item) => (
              <BrowserListRow
                key={item.attachmentId}
                title={item.filename}
                description={
                  item.file === undefined
                    ? text.exportAttachmentState[item.reason ?? 'missing']
                    : text.attachmentSize(item.plaintextBytes)
                }
                state={null}
                actions={
                  item.file === undefined ? undefined : (
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={
                        requested.includes(item.file)
                          ? text.exportAttachmentRequested
                          : text.attachmentDownload
                      }
                      disabled={blocked || state !== 'ready'}
                      onActivate={(event) => {
                        if (event.isTrusted) download(item.file!);
                      }}
                    />
                  )
                }
              />
            ))}
          </BrowserList>
        </section>
      )}
    </section>
  );
  const presentation = drawer ? (
    <BrowserDrawer
      notice={notice}
      open={open}
      title={text.export}
      panel="export"
      onDismiss={() => setOpen(false)}
    >
      {open && content}
    </BrowserDrawer>
  ) : (
    open && content
  );
  // A controlled host owns the trigger and its layout; standalone callers keep their control.
  if (opened !== undefined) return presentation;
  return (
    <div className="export-control">
      <button
        className={ui.action}
        data-variant="text"
        disabled={!binding || blocked}
        title={!binding ? text.exportUnavailable : undefined}
        onClick={(event) => {
          if (event.isTrusted) setOpen(!open);
        }}
        aria-expanded={open}
      >
        {text.export}
      </button>
      {presentation}
    </div>
  );
}
