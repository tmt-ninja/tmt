import { useCallback, useEffect, useRef, useState } from 'react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { relativeTime } from './display-time.js';
import { GuestBar, SignIn } from './guest-app.js';
import { NoticeCard } from './notice-card.js';
import { guestText } from './share-strings.js';
import './guest-home.css';

/** One shared page in the list. One that did not answer in time has its ID alone. */
interface HomeRow {
  readonly id: string;
  readonly title?: string;
  readonly icon?: unknown;
  readonly state?: 'live' | 'frozen';
  readonly sharedBy?: string;
  readonly at?: number;
}
type Home =
  | { kind: 'opening' | 'signed-out' | 'closed' | 'failed' }
  | { kind: 'ready'; pages: readonly HomeRow[]; now: number };

const asked = async (path: string, method: string) => {
  const response = await fetch(path, {
    method,
    cache: 'no-store',
    // Without it Cloudflare Access answers with its sign-in page instead of a 401.
    headers: { 'X-Requested-With': 'XMLHttpRequest' },
  });
  const told = (await response.json().catch(() => ({}))) as { code?: string };
  return { status: response.status, told };
};
async function load(): Promise<Home> {
  try {
    const { status, told } = await asked('/api/pages', 'GET');
    if (status === 200)
      return { kind: 'ready', pages: (told as { pages: HomeRow[] }).pages, now: Date.now() };
    if (status === 401 || told.code === 'SIGN_IN') return { kind: 'signed-out' };
    if (told.code === 'SHARE_CLOSED') return { kind: 'closed' };
  } catch {
    // Offline.
  }
  return { kind: 'failed' };
}

function Row({ row, now }: { row: HomeRow; now: number }) {
  const { id, title, icon, state, sharedBy, at } = row;
  const known = state !== undefined;
  const note = !known
    ? guestText.homeSilentNote
    : state === 'frozen'
      ? guestText.homeLocked
      : sharedBy && at !== undefined && guestText.homeBy(sharedBy, relativeTime(at, now));
  return (
    <li>
      <a className="guest-home-row" href={`/${id}`}>
        <span className="guest-home-title">
          {typeof icon === 'string' && <span aria-hidden="true">{icon} </span>}
          {known ? title || guestText.tab : guestText.homeSilent}
        </span>
        {note && <span className="guest-home-note">{note}</span>}
      </a>
    </li>
  );
}

/** The one bookmark of a hosted service: every page that is shared there, for the person who signed in. */
export function GuestHome() {
  const [home, setHome] = useState<Home>({ kind: 'opening' });
  const [words, setWords] = useState('');
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  /** Pages that did not say they are closed; undefined when that is not known. */
  const [pending, setPending] = useState<number | undefined>(0);
  const [failed, setFailed] = useState(false);
  const turn = useRef(0);
  const read = useCallback(async () => {
    const mine = ++turn.current;
    const next = await load();
    if (mine === turn.current) setHome(next);
  }, []);
  useEffect(() => {
    void read();
    // Whoever comes back sees nothing until the sign-in was looked at again.
    const back = () => {
      if (document.visibilityState !== 'visible') return;
      setHome((now) => (now.kind === 'closed' ? now : { kind: 'opening' }));
      void read();
    };
    document.addEventListener('visibilitychange', back);
    return () => document.removeEventListener('visibilitychange', back);
  }, [read]);
  const close = async () => {
    setBusy(true);
    setFailed(false);
    try {
      const { status, told } = await asked('/api/close', 'POST');
      const left = (told as { pending?: unknown }).pending;
      if (status !== 200 || !Array.isArray(left)) throw new Error('not confirmed');
      turn.current++;
      setPending(left.length);
      setAsking(false);
      setHome({ kind: 'closed' });
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  };
  const wanted = words.trim().toLocaleLowerCase();
  const { pages, now } = home.kind === 'ready' ? home : { pages: [], now: 0 };
  const shown = pages
    .filter(({ title = '' }) => title.toLocaleLowerCase().includes(wanted))
    .sort((a, b) => (b.at ?? 0) - (a.at ?? 0));
  const alert = failed && <p role="alert">{guestText.closeFailed}</p>;
  const action = (label: string, onActivate: () => void, variant: 'primary' | 'secondary') => (
    <BrowserAction
      type="button"
      variant={variant}
      label={label}
      disabled={busy}
      onActivate={onActivate}
    />
  );
  return (
    <>
      <GuestBar title={guestText.home} />
      <main className="guest-home" aria-busy={home.kind === 'opening'}>
        {home.kind === 'signed-out' ? (
          <NoticeCard state="inactive" eyebrow={guestText.product} title={guestText.signedOut}>
            <p>{guestText.signedOutBody}</p>
            <p>
              <SignIn />
            </p>
          </NoticeCard>
        ) : home.kind === 'closed' ? (
          <NoticeCard
            state="inactive"
            eyebrow={guestText.product}
            title={guestText.closed}
            actions={
              (pending || failed) && action(guestText.closeAgain, () => void close(), 'primary')
            }
          >
            <p>{guestText.closedBody}</p>
            {!!pending && <p role="alert">{guestText.closing(pending)}</p>}
            {alert}
          </NoticeCard>
        ) : home.kind === 'failed' ? (
          <NoticeCard
            state="blocked"
            eyebrow={guestText.product}
            title={guestText.openFailed}
            actions={action(guestText.again, () => void read(), 'primary')}
          >
            <p>{guestText.openFailedBody}</p>
          </NoticeCard>
        ) : home.kind === 'opening' ? (
          <p className="guest-home-note" role="status">
            {guestText.opening}
          </p>
        ) : (
          <>
            <h1>{guestText.home}</h1>
            {pages.length > 0 && (
              <input
                className="guest-home-search"
                type="search"
                aria-label={guestText.homeSearch}
                placeholder={guestText.homeSearch}
                value={words}
                onChange={(event) => setWords(event.target.value)}
              />
            )}
            {shown.length > 0 ? (
              <ul className="guest-home-list">
                {shown.map((row) => (
                  <Row key={row.id} row={row} now={now} />
                ))}
              </ul>
            ) : (
              <p className="guest-home-note" role="status">
                {pages.length ? guestText.homeNoMatch : guestText.homeNone}
              </p>
            )}
            <div className="guest-home-actions">
              {action(guestText.homeAgain, () => void read(), 'secondary')}
              {!asking && action(guestText.close, () => setAsking(true), 'secondary')}
            </div>
            {asking && (
              <section className="guest-home-close" aria-labelledby="guest-close-title">
                <h2 id="guest-close-title">{guestText.closeTitle}</h2>
                <p>{guestText.closeBody}</p>
                {alert}
                <div className="guest-home-actions">
                  {action(guestText.closeNow, () => void close(), 'primary')}
                  {action(guestText.closeKeep, () => setAsking(false), 'secondary')}
                </div>
              </section>
            )}
          </>
        )}
      </main>
    </>
  );
}
