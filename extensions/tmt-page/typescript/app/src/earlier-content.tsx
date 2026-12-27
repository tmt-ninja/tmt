import { BrowserAction, BrowserAvatar, BrowserDialog } from '@tmt/browser-ui/react';
import { textMerge } from '@tmt/colab-client';
import { useEffect, useRef, useState } from 'react';
import type { BlockRecord } from './block-model.js';
import type { RichText } from './blocks.js';
import type { EarlierContent, EarlierText, RemovedBlock } from './page-channel.js';
import { earlierText } from './earlier-strings.js';
import './earlier-content.css';

/**
 * What left a page of the page store and can come back for seven days (#8101): the texts that a
 * block had, and the deleted blocks. See "The trash" in colab-v1.md.
 */

const t = earlierText;

/** Runs of `then`, with the ones that `now` does not have. */
export function missingRuns(then: string, now: string): { text: string; missing: boolean }[] {
  const letters = [...then];
  const runs: { text: string; missing: boolean }[] = [];
  let at = 0;
  const add = (to: number, missing: boolean) => {
    if (to > at) runs.push({ text: letters.slice(at, to).join(''), missing });
    at = Math.max(at, to);
  };
  for (const { from, to } of textMerge.hunks(letters, [...now])) {
    add(from, false);
    add(to, true);
  }
  add(letters.length, false);
  return runs;
}

/** One read of a list, again after `key` changed. */
function useList<T>(read: () => Promise<readonly T[]>, key: unknown) {
  const latest = useRef(read);
  latest.current = read;
  const [state, setState] = useState<{ list?: readonly T[]; failed?: boolean }>({});
  useEffect(() => {
    let current = true;
    latest.current().then(
      (list) => current && setState({ list }),
      () => current && setState(({ list }) => ({ list, failed: true })),
    );
    return () => {
      current = false;
    };
  }, [key]);
  return state;
}

export function EarlierTextDialog({
  block,
  source,
  onClose,
}: {
  block: BlockRecord;
  source: EarlierContent;
  /** With a text, that one comes back. */
  onClose(text?: RichText): void;
}) {
  const { list, failed } = useList<EarlierText>(() => source.texts(block.id), block.id);
  const [chosen, setChosen] = useState<number>();
  const [copied, setCopied] = useState<'done' | 'failed'>();
  const shown = list?.find(({ revision }) => revision === chosen) ?? list?.[0];
  const runs = shown ? missingRuns(shown.text.s, block.text ?? '') : [];
  const [now] = useState(() => Date.now());
  return (
    <BrowserDialog open title={t.title} size="wide" onDismiss={() => onClose()}>
      {!shown ? (
        <p role="status" className="earlier-note">
          {failed ? t.failed : list ? t.none : t.reading}
        </p>
      ) : (
        <div className="earlier-text">
          <ul className="earlier-versions" aria-label={t.versions}>
            {list!.map(({ revision, at, who }) => (
              <li key={revision}>
                <button
                  type="button"
                  aria-current={revision === shown.revision || undefined}
                  onClick={() => {
                    setChosen(revision);
                    setCopied(undefined);
                  }}
                >
                  <BrowserAvatar
                    name={who?.name ?? '?'}
                    kind={who?.agent ? 'agent' : 'person'}
                    size="s"
                    decorative
                  />
                  <span>
                    <strong>{t.version(revision, t.time(at, now))}</strong>
                    <span className="earlier-note">{who?.name ?? t.unknown}</span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <div className="earlier-shown">
            <p className="earlier-words">
              {runs.map((run, index) =>
                run.missing ? <mark key={index}>{run.text}</mark> : run.text,
              )}
            </p>
            <p className="earlier-note">
              {runs.some(({ missing }) => missing) ? t.highlighted : t.kept}
            </p>
          </div>
          <div className="earlier-actions">
            <span role="status" className="earlier-note">
              {copied === 'done' ? t.copied : copied === 'failed' ? t.copyFailed : ''}
            </span>
            <BrowserAction
              type="button"
              variant="secondary"
              label={t.copy}
              onActivate={() =>
                void navigator.clipboard.writeText(shown.text.s).then(
                  () => setCopied('done'),
                  () => setCopied('failed'),
                )
              }
            />
            <BrowserAction
              type="button"
              variant="primary"
              label={t.putTextBack}
              onActivate={() => onClose(shown.text)}
            />
          </div>
        </div>
      )}
    </BrowserDialog>
  );
}

/** What a deleted block was: its opening text or title, and its kind. */
function removedWords({ block, under }: RemovedBlock) {
  const title = block.props?.title;
  const opening = (block.text?.s ?? (typeof title === 'string' ? title : '')).trim();
  const kind = t.kinds[block.type as keyof typeof t.kinds] ?? block.type;
  // Without words of its own it is named by its kind, once.
  return {
    opening: opening || kind,
    kind: opening ? kind : undefined,
    under: under > 0 ? t.under(under) : undefined,
  };
}

export function RemovedBlocksDialog({
  source,
  onRestore,
  onClose,
}: {
  source: EarlierContent;
  onRestore(id: string): Promise<boolean>;
  onClose(): void;
}) {
  const [reads, setReads] = useState(0);
  const { list, failed } = useList<RemovedBlock>(() => source.removed(), reads);
  const [busy, setBusy] = useState<string>();
  const [said, setSaid] = useState<{ words: string }>();
  const status = useRef<HTMLParagraphElement>(null);
  const [now] = useState(() => Date.now());
  const restore = async (id: string) => {
    setBusy(id);
    const back = await onRestore(id);
    setBusy(undefined);
    setSaid({ words: back ? t.isBack : t.notBack });
    if (back) setReads((count) => count + 1);
  };
  // The button of a block goes with its row, so the line that says how it went takes the focus.
  useEffect(() => {
    if (said) status.current?.focus();
  }, [said]);
  return (
    <BrowserDialog open title={t.removedTitle} onDismiss={onClose}>
      <p
        role="status"
        tabIndex={-1}
        ref={status}
        className="earlier-note"
        hidden={!said && !!list?.length}
      >
        {said?.words ??
          (failed ? t.removedFailed : list ? (list.length ? '' : t.nothingRemoved) : t.reading)}
      </p>
      {!!list?.length && (
        <ul className="earlier-removed" aria-label={t.removedTitle}>
          {list.map((entry) => {
            const { opening, kind, under } = removedWords(entry);
            return (
              <li key={entry.id}>
                <span>
                  <span className="earlier-opening">{opening}</span>
                  <span className="earlier-note">
                    {[kind, under, t.removedBy(entry.who?.name, t.time(entry.at, now))]
                      .filter(Boolean)
                      .join(' · ')}
                  </span>
                </span>
                <BrowserAction
                  type="button"
                  variant="secondary"
                  presentation="compact"
                  label={t.putBackNamed(opening)}
                  visibleLabel={t.putBack}
                  busy={busy === entry.id}
                  disabled={busy !== undefined && busy !== entry.id}
                  onActivate={() => void restore(entry.id)}
                />
              </li>
            );
          })}
        </ul>
      )}
      {!!list?.length && <p className="earlier-note">{t.removedKept}</p>}
    </BrowserDialog>
  );
}
