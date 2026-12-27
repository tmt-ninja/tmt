import { useEffect, useRef, useState } from 'react';
import { BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import { BlockToast } from '@tmt/browser-ui/blocks';
import { bringBackFailure } from './archived-topics-strings.js';
import type { TopicAnswer, TopicArchive, TopicMoved } from './topic-archive.js';
import { archiveRefusals, mayPass, topicArchiveText as t } from './topic-archive-strings.js';

/** How long the notice after it stays. The line on the page is the way back after that. */
const NOTICE_MS = 15_000;

type Stage =
  | { at: 'checking' }
  | { at: 'asking' | 'archiving'; moved: TopicMoved }
  /** `again` is what Try again does. */
  | { at: 'refused'; words: string; again?: 'check' | 'archive'; moved?: TopicMoved }
  | { at: 'done'; moved: TopicMoved; words: string; back?: boolean };

/** Archive one topic (#9479): what goes, before the person confirms, and the notice after it with the
 * way back. ⌘Z does not bring it back, since what others wrote went with it. */
export function TopicArchiving({
  pageId,
  topicId,
  title: drawn,
  archive,
  stored,
  onClose,
}: {
  pageId: string;
  topicId: string;
  /** The title until the page has answered, which knows the one that is stored. */
  title: string;
  archive: TopicArchive;
  /** Waits for the saves of this tab: whether everything typed here is stored. */
  stored(): Promise<boolean>;
  onClose(): void;
}) {
  const [stage, setStage] = useState<Stage>({ at: 'checking' });
  const live = useRef(true);
  const busy = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;

  /** Asks only with everything typed here stored: the numbers and the title are of what is stored,
   * and what is not would stay behind. Asking again would not save it, so that is not offered. */
  const settled =
    (ask: () => Promise<TopicAnswer>): (() => Promise<TopicAnswer | Stage>) =>
    async () =>
      (await stored().catch(() => false)) ? ask() : { at: 'refused', words: t.unsaved };
  /** One request at a time. Its answer is dropped when the page is gone. */
  async function run(
    ask: () => Promise<TopicAnswer | Stage>,
    then: (moved: TopicMoved) => Stage,
    again: 'check' | 'archive',
    counted?: TopicMoved,
  ) {
    if (busy.current) return;
    busy.current = true;
    const answer = await ask();
    busy.current = false;
    if (!live.current) return;
    if ('at' in answer) setStage(answer);
    else if ('moved' in answer) setStage(then(answer.moved));
    else {
      const { refused } = answer;
      setStage({
        at: 'refused',
        words: refused ? archiveRefusals[refused] : again === 'check' ? t.notChecked : t.unknown,
        ...(mayPass(refused) && { again, moved: counted }),
      });
    }
  }
  const check = () => {
    setStage({ at: 'checking' });
    return run(
      settled(() => archive.check(pageId, topicId)),
      (moved) => ({ at: 'asking', moved }),
      'check',
    );
  };
  const confirm = (moved: TopicMoved) => {
    setStage({ at: 'archiving', moved });
    return run(
      settled(() => archive.archive(pageId, topicId)),
      (done) => ({ at: 'done', moved: done, words: t.done(done.title), back: true }),
      'archive',
      moved,
    );
  };
  const bringBack = async (moved: TopicMoved) => {
    if (busy.current) return;
    busy.current = true;
    const answer = await archive.unarchive(pageId, topicId);
    busy.current = false;
    if (!live.current) return;
    setStage(
      'moved' in answer
        ? { at: 'done', moved: answer.moved, words: t.back(answer.moved.title) }
        : { at: 'done', moved, words: bringBackFailure(answer.refused), back: true },
    );
  };

  useEffect(() => {
    live.current = true;
    void check();
    return () => {
      live.current = false;
    };
    // One look per opening: the key of this component is the topic.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useEffect(() => {
    if (stage.at !== 'done') return;
    const timer = setTimeout(() => {
      if (!busy.current) close.current();
    }, NOTICE_MS);
    return () => clearTimeout(timer);
  }, [stage]);

  if (stage.at === 'done')
    return (
      <div className="tmt-block-toast-place">
        <BlockToast
          shortcut=""
          undoLabel={t.bringBack}
          onUndo={stage.back ? () => void bringBack(stage.moved) : undefined}
        >
          {stage.words}
        </BlockToast>
      </div>
    );
  const moved = 'moved' in stage ? stage.moved : undefined;
  const again = stage.at === 'refused' ? stage.again : undefined;
  const archiving = stage.at === 'archiving';
  return (
    <BrowserDialog
      open
      title={t.title(moved?.title ?? drawn)}
      onDismiss={() => {
        if (!archiving) onClose();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={stage.at === 'refused' ? t.close : t.cancel}
            disabled={archiving}
            onActivate={onClose}
          />
          {(stage.at !== 'refused' || again) && (
            <BrowserAction
              type="button"
              variant="primary"
              label={again ? t.again : t.confirm}
              disabled={stage.at === 'checking'}
              busy={archiving}
              onActivate={() => void (moved && again !== 'check' ? confirm(moved) : check())}
            />
          )}
        </>
      }
    >
      <div className="page-operation">
        {stage.at === 'checking' && <p role="status">{t.checking}</p>}
        {stage.at === 'refused' && <p role="alert">{stage.words}</p>}
        {moved && stage.at !== 'refused' && (
          <>
            <p>{t.leaves(moved)}</p>
            {moved.questions > 0 && <p>{t.questions(moved.questions)}</p>}
            {moved.threads > 0 && <p>{t.comments(moved.threads)}</p>}
            <p>{t.share}</p>
          </>
        )}
      </div>
    </BrowserDialog>
  );
}
