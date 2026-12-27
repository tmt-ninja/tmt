import { useEffect, useRef, useState } from 'react';
import { Archive, X } from 'lucide-react';
import { BrowserAction, BrowserNotice } from '@tmt/browser-ui/react';
import { archivedTopicsText as t, bringBackFailure } from './archived-topics-strings.js';
import type { TopicArchive, TopicMoved } from './topic-archive.js';

/** Above an archived topic (#9479): what it is, the way to its page and the way back. */
export function ArchivedTopicNotice({
  id,
  of,
  port,
  pageHref,
  readComments,
  moved,
}: {
  id: string;
  of: { page: string; empty?: true };
  /** Only who manages the space can bring it back. */
  port?: TopicArchive;
  /** Its place on its page. */
  pageHref: string;
  /** Opens the comments that were kept, if there are any. */
  readComments?(): void;
  /** The topic is back. */
  moved(to: TopicMoved): void;
}) {
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<string>();
  const [would, setWould] = useState<TopicMoved>();
  const empty = !!of.empty;
  const shown = useRef(false);
  useEffect(() => {
    shown.current = true;
    return () => {
      shown.current = false;
    };
  }, []);
  useEffect(() => {
    if (!port || empty) return;
    let live = true;
    void port.check(of.page, id, 'unarchive').then((answer) => {
      // What stands in the way is said when somebody asks for it.
      if (live && 'moved' in answer) setWould(answer.moved);
    });
    return () => {
      live = false;
    };
    // The port is made again with each drawing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [!port, of.page, id, empty]);
  async function back() {
    if (busy || !port) return;
    setBusy(true);
    setRefused(undefined);
    const answer = await port.unarchive(of.page, id);
    // The person went on to another page meanwhile, which stays. The topic is back all the same.
    if (!shown.current) return;
    setBusy(false);
    if ('moved' in answer) moved(answer.moved);
    else setRefused(bringBackFailure(answer.refused));
  }
  const words = empty
    ? t.view.returned
    : [t.view.archived, would?.apart && t.view.apart, would?.record && t.view.record]
        .filter(Boolean)
        .join(' ');
  return (
    <div className="page-lifecycle-notice page-topic-notice">
      <BrowserNotice
        tone={refused ? 'blocked' : 'muted'}
        announcement={refused ? 'alert' : 'status'}
        stateLabel={refused ? t.view.notBack : t.view.state}
        mark={refused ? <X aria-hidden="true" /> : <Archive aria-hidden="true" />}
        body={
          <>
            {refused ?? words} {!would?.apart && <a href={pageHref}>{t.view.openPage}</a>}
          </>
        }
        actions={
          <>
            {port && !empty && (
              <BrowserAction
                type="button"
                variant="secondary"
                presentation="compact"
                label={t.bringBack}
                disabled={busy}
                onActivate={() => void back()}
              />
            )}
            {readComments && !empty && (
              <BrowserAction
                type="button"
                variant="text"
                presentation="compact"
                label={t.view.comments}
                onActivate={readComments}
              />
            )}
          </>
        }
      />
    </div>
  );
}
