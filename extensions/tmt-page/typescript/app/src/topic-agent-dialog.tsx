import { useEffect, useRef, useState } from 'react';
import { Check } from 'lucide-react';
import { BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import { text } from './strings.js';

const t = text.topicAgent;
export type TopicAgent = { id: string; name: string };

/** Who gets the new questions and comments of one topic (#9479): an agent, or as before the owner of
 * its page. A choice is made at once, and the page's Undo takes it back. */
export function TopicAgentDialog({
  title,
  now,
  pageOwner,
  agents,
  onChoose,
  onClose,
}: {
  title: string;
  now?: TopicAgent;
  pageOwner?: string;
  agents(): Promise<readonly TopicAgent[]>;
  onChoose(agent: TopicAgent | undefined): void;
  onClose(): void;
}) {
  const [known, setKnown] = useState<readonly TopicAgent[]>();
  const [failed, setFailed] = useState(false);
  const [query, setQuery] = useState('');
  const list = useRef<HTMLDivElement>(null);
  const read = useRef(agents).current;
  useEffect(() => {
    let live = true;
    read().then(
      (found) => live && setKnown(found),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, [read]);
  // The topic's agent is listed also while it is not one of those that answer now.
  const all = [...(now && !known?.some(({ id }) => id === now.id) ? [now] : []), ...(known ?? [])];
  const wanted = query.trim().toLowerCase();
  const shown = all.filter(({ name }) => name.toLowerCase().includes(wanted));
  const row = (key: string, label: string, on: boolean, agent?: TopicAgent) => (
    <button
      type="button"
      key={key}
      aria-pressed={on}
      onClick={() => {
        if (!on) onChoose(agent);
        onClose();
      }}
    >
      {label}
      {on && <Check size={16} />}
    </button>
  );
  return (
    <BrowserDialog
      open
      title={t.title(title)}
      onDismiss={onClose}
      actions={
        <BrowserAction type="button" variant="secondary" label={t.cancel} onActivate={onClose} />
      }
    >
      <div className="page-meta-picker topic-agent-picker">
        <p>{t.hint}</p>
        <input
          type="search"
          aria-label={text.pageMeta.searchAgent}
          placeholder={text.pageMeta.searchAgent}
          value={query}
          onChange={(event) => setQuery(event.currentTarget.value)}
          onKeyDown={(event) => {
            if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
            event.preventDefault();
            if (wanted) list.current?.querySelector('button')?.click();
          }}
        />
        <div className="page-meta-options" ref={list} aria-busy={!known && !failed}>
          {!wanted && row('', t.page(pageOwner), !now)}
          {shown.map((agent) => row(agent.id, agent.name, agent.id === now?.id, agent))}
          {known && wanted && !shown.length && <p>{text.pageMeta.noAgents}</p>}
        </div>
        {failed && <p role="alert">{text.pageMeta.unavailable}</p>}
      </div>
    </BrowserDialog>
  );
}
