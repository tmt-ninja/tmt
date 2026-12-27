import { useEffect, useId, useRef, useState } from 'react';
import { BearerArtifact } from './bearer-artifact.js';
import { GuestRefused, type GuestPort, type GuestView } from './guest-port.js';
import { guestText, shareText } from './share-strings.js';

const NAME_LENGTH = 64;
const when = new Intl.DateTimeFormat('en', {
  weekday: 'short',
  hour: 'numeric',
  minute: '2-digit',
});

export function GuestSection({ port, pageId }: { port: GuestPort; pageId: string }) {
  const [view, setShown] = useState<GuestView>();
  /** Whether the invite had ended when this view was read. */
  const [ended, setEnded] = useState(false);
  const setView = (next?: GuestView) => {
    setShown(next);
    setEnded(next?.person?.state === 'invited' && (next.person.expiresAt ?? 0) <= Date.now());
  };
  const [link, setLink] = useState<{ person: string; name: string; url: string }>();
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [error, setError] = useState('');
  const life = useRef<AbortController | undefined>(undefined);
  const heading = useId();

  async function read(signal: AbortSignal) {
    try {
      const next = await port.read(pageId, signal);
      if (!signal.aborted) setView(next);
    } catch {
      if (!signal.aborted) setError(guestText.unread);
    }
  }
  useEffect(() => {
    const controller = new AbortController();
    life.current = controller;
    setView(undefined);
    setLink(undefined);
    setError('');
    void read(controller.signal);
    return () => controller.abort();
  }, [port, pageId]); // eslint-disable-line react-hooks/exhaustive-deps

  async function change(run: () => Promise<GuestView>) {
    const signal = life.current!.signal;
    setBusy(true);
    setError('');
    try {
      const next = await run();
      if (signal.aborted) return;
      setView(next);
      setRemoving(false);
    } catch (failure) {
      if (signal.aborted) return;
      setError(failure instanceof GuestRefused ? guestText.failed : guestText.unknown);
      // It may have been made, or someone else changed it: show who is listed now.
      await read(signal);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }
  const invite = () =>
    change(async () => {
      const made = await port.invite(pageId, name.trim());
      if (made.view.person)
        setLink({ person: made.view.person.id, name: made.view.person.name, url: made.url });
      setName('');
      return made.view;
    });

  // Only a hub has guests, and every other space is as it was. Until the answer is here nothing
  // says that there is such a thing.
  if (view ? view.unavailable === 'not-a-hub' : !error) return null;
  const person = view?.person;
  return (
    <section className="guest-share" aria-labelledby={heading} aria-busy={busy || undefined}>
      <h3 id={heading}>{guestText.heading}</h3>
      {error && <p role="alert">{error}</p>}
      {error === guestText.unread && (
        <button
          onClick={() => {
            setError('');
            void read(life.current!.signal);
          }}
        >
          {guestText.again}
        </button>
      )}
      {view?.cleaning && <p role="status">{guestText.cleaning}</p>}
      {view && !person && view.unavailable && (
        <p>
          {view.unavailable === 'other-page'
            ? guestText.otherPage
            : view.unavailable === 'board'
              ? shareText.board
              : guestText.blocksOnly}
        </p>
      )}
      {view && !person && !view.unavailable && (
        <form
          className="guest-invite"
          onSubmit={(event) => {
            event.preventDefault();
            if (name.trim() && !busy) void invite();
          }}
        >
          <label>
            {guestText.name}
            <input
              value={name}
              maxLength={NAME_LENGTH}
              autoComplete="off"
              required
              disabled={busy}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          <span className="guest-role">{guestText.role}</span>
          <button disabled={busy || !name.trim()}>
            {busy ? guestText.inviting : guestText.invite}
          </button>
        </form>
      )}
      {person && (
        <div className="guest-person">
          <div className="guest-who">
            <strong>{person.name}</strong>
            <span>
              {person.state === 'joined'
                ? guestText.joined
                : ended
                  ? guestText.expired
                  : guestText.invited(when.format(person.expiresAt))}
            </span>
          </div>
          {!removing && (
            <button
              disabled={busy}
              onClick={() => {
                // Nobody has the page yet, so there is nothing to ask about.
                if (person.state === 'invited') void change(() => port.remove(pageId, person.id));
                else setRemoving(true);
              }}
            >
              {person.state === 'invited' ? guestText.cancel : guestText.remove}
            </button>
          )}
        </div>
      )}
      {person && removing && (
        <div className="guest-confirm" role="group" aria-label={guestText.removeTitle(person.name)}>
          <strong>{guestText.removeTitle(person.name)}</strong>
          <p>{guestText.removeBody}</p>
          <button disabled={busy} onClick={() => void change(() => port.remove(pageId, person.id))}>
            {guestText.removeConfirm}
          </button>
          <button disabled={busy} onClick={() => setRemoving(false)}>
            {guestText.keep}
          </button>
        </div>
      )}
      {link && person?.id === link.person && person.state === 'invited' && !ended && (
        <div className="bearer" role="group" aria-label={guestText.linkFor(link.name)}>
          <p>{guestText.linkOnce}</p>
          <BearerArtifact url={link.url} />
        </div>
      )}
      {view && !view.unavailable && <p className="guest-sees">{guestText.sees}</p>}
    </section>
  );
}
