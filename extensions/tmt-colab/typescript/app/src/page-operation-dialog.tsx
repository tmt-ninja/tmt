import { useEffect, useState } from 'react';
import { BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import type { ArchivedTopics } from './archived-topics.js';
import type { ManagementPort } from './management.js';
import { text } from './strings.js';
import type { PageOperation } from './page-operations.js';

const t = text.pageList;
/** A confirmation of many pages lists the first few by title and counts the rest. */
const LISTED = 5;

/** How many archived topics are of these pages, or undefined where nobody knows. */
export function topicsOnPages(list: ArchivedTopics, pages: readonly string[]) {
  return list.unread
    ? undefined
    : list.topics.filter((topic) => pages.includes(topic.pageId)).length;
}

/** The question before a delete waits this long for the count, and then has no number. */
const COUNT_WAIT_MS = 2000;

/** Counts the archived topics that stay when `pages` are deleted. Undefined while it is read: the
 * question opens after that, so no line in it comes or goes. */
function useTopicsThatStay(
  port: ManagementPort | undefined,
  pages: readonly string[] | undefined,
): { count: number | undefined } | undefined {
  const key = pages?.join(' ');
  const [known, setKnown] = useState<{ key: string; count: number | undefined }>();
  useEffect(() => {
    if (key === undefined) return;
    const stop = new AbortController();
    const tell = (count?: number) => {
      if (stop.signal.aborted) return;
      stop.abort();
      setKnown({ key, count });
    };
    const late = setTimeout(tell, COUNT_WAIT_MS);
    if (!port?.archivedTopics) tell();
    else
      port.archivedTopics(stop.signal).then(
        (list) => tell(topicsOnPages(list, key.split(' '))),
        () => tell(),
      );
    return () => {
      clearTimeout(late);
      stop.abort();
      setKnown(undefined);
    };
  }, [port, key]);
  return known && known.key === key ? known : undefined;
}

/** Lifecycle actions name what they change and whether they can be undone. The host runs the
 * statements and reports the outcome in the list's status line, so the dialog only confirms. */
export function PageOperationDialog({
  operation,
  titles,
  pages,
  management,
  busy,
  onConfirm,
  onCancel,
}: {
  /** `undefined` keeps the dialog closed. */
  operation: PageOperation | undefined;
  /** The pages' titles, in the order they will be changed. */
  titles: readonly string[];
  /** Their IDs, for the archived topics that stay when they are deleted (#9479). */
  pages?: readonly string[];
  management?: ManagementPort;
  busy: boolean;
  onConfirm(): void;
  onCancel(): void;
}) {
  const deleting = operation === 'page.delete';
  const staying = useTopicsThatStay(management, deleting ? (pages ?? []) : undefined);
  const many = titles.length > 1;
  const copy =
    operation === 'page.unarchive'
      ? {
          title: t.confirmRestoreTitle,
          many: t.confirmRestoreMany,
          body: t.confirmRestore,
          manyBody: t.confirmRestoreManyBody,
          button: t.restoreButton,
          manyButton: t.restoreButtonMany,
        }
      : deleting
        ? {
            title: t.confirmDeleteTitle,
            many: t.confirmDeleteMany,
            body: t.confirmDelete,
            manyBody: t.confirmDeleteManyBody,
            button: t.deleteButton,
            manyButton: t.deleteButtonMany,
          }
        : {
            title: t.confirmArchiveTitle,
            many: t.confirmArchiveMany,
            body: t.confirmArchive,
            manyBody: t.confirmArchiveManyBody,
            button: t.archiveButton,
            manyButton: t.archiveButtonMany,
          };
  const heading = many ? copy.many(titles.length) : copy.title(titles[0] ?? '');
  const body = many ? copy.manyBody : copy.body;
  return (
    <BrowserDialog
      open={operation !== undefined && (!deleting || !!staying)}
      title={heading}
      onDismiss={() => {
        if (!busy) onCancel();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={t.cancel}
            disabled={busy}
            onActivate={onCancel}
          />
          <BrowserAction
            type="button"
            variant={deleting ? 'destructive' : 'primary'}
            label={many ? copy.manyButton : copy.button}
            busy={busy}
            onActivate={onConfirm}
          />
        </>
      }
    >
      <div className="page-operation">
        <p>{body}</p>
        {staying && staying.count !== 0 && <p>{t.topicsStay(staying.count)}</p>}
        {many && (
          <ul className="page-operation-titles">
            {titles.slice(0, LISTED).map((title, index) => (
              <li key={index}>{title}</li>
            ))}
            {titles.length > LISTED && <li>{t.moreTitles(titles.length - LISTED)}</li>}
          </ul>
        )}
      </div>
    </BrowserDialog>
  );
}
