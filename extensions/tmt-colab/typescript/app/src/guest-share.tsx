import { useEffect, useId, useRef, useState } from 'react';
import { BearerArtifact } from './bearer-artifact.js';
import { GuestRefused, type GuestPort, type GuestView } from './guest-port.js';
import { text } from './strings.js';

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
  const section = useRef<HTMLElement>(null);
  const acted = useRef(false);

  async function read(signal: AbortSignal) {
    try {
      const next = await port.read(pageId, signal);
      if (!signal.aborted) setView(next);
    } catch {
      if (!signal.aborted) setError(text.guest.unread);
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

  // What was pressed goes away with each step. Focus stays in the section, and Escape in the dialog.
  useEffect(() => {
    const at = document.activeElement;
    if (busy || !acted.current || (at && at !== document.body)) return;
    acted.current = false;
    const next = ['.bearer input', '.guest-confirm button:last-child', 'input', 'button'];
    for (const selector of next) {
      const found = section.current?.querySelector<HTMLElement>(selector);
      if (found) return found.focus({ preventScroll: true });
    }
  }, [busy, removing]);
  const confirming = (next: boolean) => {
    acted.current = true;
    setRemoving(next);
  };

  async function change(run: () => Promise<GuestView>) {
    const signal = life.current!.signal;
    acted.current = true;
    setBusy(true);
    setError('');
    try {
      const next = await run();
      if (signal.aborted) return;
      setView(next);
      setRemoving(false);
    } catch (failure) {
      if (signal.aborted) return;
      setError(failure instanceof GuestRefused ? text.guest.failed : text.guest.unknown);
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
    <section
      ref={section}
      className="guest-share"
      aria-labelledby={heading}
      aria-busy={busy || undefined}
    >
      <h3 id={heading}>{text.guest.heading}</h3>
      {error && <p role="alert">{error}</p>}
      {error === text.guest.unread && (
        <button
          onClick={() => {
            setError('');
            void read(life.current!.signal);
          }}
        >
          {text.guest.again}
        </button>
      )}
      {view?.cleaning && <p role="status">{text.guest.cleaning}</p>}
      {view && !person && view.unavailable && (
        <p>{view.unavailable === 'other-page' ? text.guest.otherPage : text.guest.blocksOnly}</p>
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
            {text.guest.name}
            <input
              value={name}
              maxLength={NAME_LENGTH}
              autoComplete="off"
              required
              disabled={busy}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          <span className="guest-role">{text.guest.role}</span>
          <button disabled={busy || !name.trim()}>
            {busy ? text.guest.inviting : text.guest.invite}
          </button>
        </form>
      )}
      {person && (
        <div className="guest-person">
          <div className="guest-who">
            <strong>{person.name}</strong>
            <span>
              {person.state === 'joined'
                ? text.guest.joined
                : ended
                  ? text.guest.expired
                  : text.guest.invited(when.format(person.expiresAt))}
            </span>
          </div>
          {!removing && (
            <button
              disabled={busy}
              onClick={() => {
                // Nobody has the page yet, so there is nothing to ask about.
                if (person.state === 'invited') void change(() => port.remove(pageId, person.id));
                else confirming(true);
              }}
            >
              {person.state === 'invited' ? text.guest.cancel : text.guest.remove}
            </button>
          )}
        </div>
      )}
      {person && removing && (
        <div
          className="guest-confirm"
          role="group"
          aria-label={text.guest.removeTitle(person.name)}
        >
          <strong>{text.guest.removeTitle(person.name)}</strong>
          <p>{text.guest.removeBody}</p>
          <button
            data-variant="destructive"
            disabled={busy}
            onClick={() => void change(() => port.remove(pageId, person.id))}
          >
            {text.guest.removeConfirm}
          </button>
          <button disabled={busy} onClick={() => confirming(false)}>
            {text.guest.keep}
          </button>
        </div>
      )}
      {link && person?.id === link.person && person.state === 'invited' && !ended && (
        <div className="bearer" role="group" aria-label={text.guest.linkFor(link.name)}>
          <p>{text.guest.linkOnce}</p>
          <BearerArtifact url={link.url} />
        </div>
      )}
      {view && !view.unavailable && <p className="guest-sees">{text.guest.sees}</p>}
    </section>
  );
}
