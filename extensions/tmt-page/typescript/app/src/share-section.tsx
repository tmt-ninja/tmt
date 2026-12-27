import { pagePath } from '@tmt/browser-ui/shell';
import { Fragment, useEffect, useId, useRef, useState } from 'react';
import { PageMenu } from './page-menu.js';
import {
  hostedAt,
  ShareRefused,
  type ShareAddress,
  type ShareHome,
  type SharePort,
  type ShareView,
} from './share-port.js';
import { size } from './storage-section.js';
import { nextShareDay, shareText } from './share-strings.js';

const NAME_LENGTH = 64;
const KINDS = ['browser edit', 'browser view', 'mcp edit', 'mcp view'] as const;
type Kind = (typeof KINDS)[number];
const kindOf = ({ client, right }: Omit<ShareAddress, 'id'>) =>
  `${client} ${right}` as Kind | 'person edit';

const pageHref = (id: string) => new URL(pagePath(id), location.href).href;

/** The refusals that a person can do something about. */
const REASONS: Record<string, string | (() => string)> = {
  COLAB_SHARE_TOO_LARGE: shareText.tooLarge,
  COLAB_SHARE_SERVICE_OLD: shareText.serviceOld,
  COLAB_SHARE_UNFINISHED: shareText.unfinished,
  COLAB_SHARE_NO_ROOM: shareText.noRoom,
  COLAB_SHARE_LOST: shareText.lost,
  COLAB_SHARE_DISK: shareText.disk,
  COLAB_SHARE_CLOSED: shareText.shutDown,
  COLAB_SHARE_DAILY: () => shareText.daily(nextShareDay()),
  COLAB_SHARE_WORKSPACE_UNFINISHED: shareText.unfinishedWorkspace,
  COLAB_SHARE_NO_PERSON: shareText.noPerson,
  COLAB_SHARE_REPLACED: shareText.replaced,
};

/** Large files take longer than one request may. The serve goes on with the work, and the same request
 * again waits for it, here for about ten minutes, or until the dialog is closed. */
async function patiently<T>(action: () => Promise<T>, waits: () => boolean): Promise<T> {
  for (let left = 59; ; left--)
    try {
      return await action();
    } catch (failure) {
      const more = failure instanceof ShareRefused && failure.code === 'COLAB_SHARE_UNFINISHED';
      if (!more || !left || !waits()) throw failure;
    }
}

/** The links and addresses that a page is shared by, in its Share dialog (#8980). */
export function ShareSection({ port, pageId }: { port: SharePort; pageId: string }) {
  const [view, setView] = useState<ShareView>();
  const [workspace, setWorkspace] = useState<string>();
  const [kind, setKind] = useState<Kind>('browser edit');
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  /** The request under way takes long, and goes on without this dialog. */
  const [long, setLong] = useState(false);
  const [asking, setAsking] = useState<ShareAddress | 'stop'>();
  const [error, setError] = useState('');
  const [copied, setCopied] = useState<string>();
  /** An address that the clipboard did not take, to be selected by hand. */
  const [shown, setShown] = useState<{ id: string; url: string }>();
  /** Sharing stopped, and what of it is not in this page again. */
  const [stopped, setStopped] = useState<ShareHome>();
  const life = useRef<AbortController | undefined>(undefined);
  const heading = useId();
  const section = useRef<HTMLElement>(null);
  /** What had the focus when a request began: a disabled control drops it, and Escape with it. */
  const held = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const from = held.current;
    if (busy || !from) return;
    held.current = null;
    if (![document.body, section.current].includes(document.activeElement as HTMLElement)) return;
    if (from.isConnected) from.focus();
    if (document.activeElement === document.body) section.current?.focus();
  }, [busy]);
  // The button that began it is disabled, and Escape has to close the dialog meanwhile.
  useEffect(() => {
    if (long && document.activeElement === document.body) section.current?.focus();
  }, [long]);

  async function read(signal: AbortSignal, quiet = false) {
    try {
      const next = await port.read(pageId, signal);
      if (!signal.aborted) setView(next);
    } catch {
      if (!signal.aborted && !quiet) setError(shareText.unread);
    }
  }
  useEffect(() => {
    const controller = new AbortController();
    life.current = controller;
    void read(controller.signal);
    return () => controller.abort();
  }, [port, pageId]); // eslint-disable-line react-hooks/exhaustive-deps

  /** `unknown` says what is open when no clear answer comes back. */
  async function run(action: () => Promise<ShareView | undefined>, unknown = shareText.unknown) {
    const { signal } = life.current!;
    held.current = document.activeElement as HTMLElement | null;
    setBusy(true);
    setError('');
    setCopied(undefined);
    try {
      const next = await patiently(action, () => {
        if (!signal.aborted) setLong(true);
        return !signal.aborted;
      });
      if (signal.aborted) return;
      if (next) setView(next);
      setAsking(undefined);
    } catch (failure) {
      if (signal.aborted) return;
      const reason =
        failure instanceof ShareRefused
          ? (REASONS[failure.code ?? ''] ?? shareText.refused)
          : unknown;
      setError(typeof reason === 'string' ? reason : reason());
      setAsking(undefined);
      // It may have been done all the same: show what is there now.
      await read(signal);
    } finally {
      if (!signal.aborted) {
        setBusy(false);
        setLong(false);
      }
    }
  }
  const stop = async () => {
    const { view: next, ...home } = await port.stop(pageId);
    setStopped(home);
    return next;
  };
  const working = view?.working;
  // Opened while it goes on. A stop asked again waits for the same one and tells where the page went.
  // A start is only watched: asked again just after its end, it would share the page anew.
  // Otherwise it is read again now and then: a command can share the page, or stop that, meanwhile.
  useEffect(() => {
    if (!view || busy || error) return;
    if (working === 'stop') {
      setLong(true);
      return void run(stop, shareText.stopUnknown);
    }
    const controller = new AbortController();
    const look = async () => {
      await read(controller.signal, !working);
      if (!controller.signal.aborted) timer = setTimeout(look, 5000);
    };
    let timer = setTimeout(look, working ? 1500 : 5000);
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [view, busy, error]); // eslint-disable-line react-hooks/exhaustive-deps
  const again = () => void run(() => port.read(pageId, life.current!.signal));
  const copy = (address: ShareAddress) =>
    run(async () => {
      const url = await port.copy(pageId, address.id, view && hostedAt(view));
      try {
        await navigator.clipboard.writeText(url);
        setShown(undefined);
        setCopied(address.id);
      } catch {
        setShown({ id: address.id, url });
      }
      return undefined;
    });

  const [client, right] = kind.split(' ') as [ShareAddress['client'], ShareAddress['right']];
  const nameless = client === 'mcp' && !name.trim();
  const shared = view?.shared;
  const goes = view?.goes;
  const chosen = view?.workspaces.find((one) =>
    workspace === undefined ? one.default : one.name === workspace,
  );
  const { text = 0, hostedText = 0 } = (chosen?.hosted && goes) || {};
  const tooLarge = text > hostedText;
  return (
    <section
      className="share-links"
      ref={section}
      tabIndex={-1}
      aria-labelledby={heading}
      aria-busy={busy || undefined}
    >
      <h3 id={heading}>{shareText.heading}</h3>
      {error && <p role="alert">{error}</p>}
      {(long || (working && !error)) && <p role="status">{shareText.long}</p>}
      {(!view || working) && error && (
        <button disabled={busy} onClick={again}>
          {shareText.again}
        </button>
      )}
      {stopped && (
        <p role="status">
          {stopped.saved ? shareText.stoppedNew : shareText.stopped}{' '}
          {stopped.saved && <a href={pageHref(stopped.saved)}>{shareText.openSaved}</a>}
          {stopped.comments && (
            <>
              {' '}
              {shareText.commentsNew}{' '}
              {stopped.comments.map((id, index) => (
                <Fragment key={id}>
                  {index > 0 && ', '}
                  <a href={pageHref(id)}>
                    {shareText.openComments(index + 1, stopped.comments!.length)}
                  </a>
                </Fragment>
              ))}
            </>
          )}
          {stopped.undeleted && ` ${shareText.undeleted}`}
          {stopped.unconfirmed && ` ${shareText.earlierOpen}`}
        </p>
      )}
      {!working && view && !shared && view.unavailable && (
        <p>{view.unavailable === 'board' ? shareText.board : shareText.blocksOnly}</p>
      )}
      {!working && view && !shared && !view.unavailable && !view.workspaces.length && (
        <p>{shareText.noWorkspace}</p>
      )}
      {!working && view && !shared && !view.unavailable && view.workspaces.length > 0 && (
        <>
          <p>{shareText.about}</p>
          {goes && (
            <p className="share-goes">
              {shareText.goes(
                goes.pictures,
                goes.files,
                size(goes.bytes),
                hostedText && !tooLarge ? shareText.ofText(size(text), size(hostedText)) : '',
              )}
            </p>
          )}
          {goes && goes.missing.length > 0 && <p role="alert">{shareText.missing(goes.missing)}</p>}
          {tooLarge && (
            <p role="alert">{shareText.tooLargeFor(chosen!.name, size(text), size(hostedText))}</p>
          )}
          {view.workspaces.length > 1 && (
            <PageMenu
              label={shareText.where}
              valueLabel={chosen?.name ?? shareText.choose}
              items={view.workspaces.map((one) => ({
                key: one.name,
                label: `${one.name} · ${one.address}`,
                checked: one === chosen,
                role: 'menuitemradio' as const,
              }))}
              onSelect={setWorkspace}
            />
          )}
          <button
            disabled={busy || !chosen || !!goes?.missing.length || tooLarge}
            onClick={() => {
              setStopped(undefined);
              void run(() => port.start(pageId, chosen!.name));
            }}
          >
            {busy ? shareText.sharing : shareText.start}
          </button>
        </>
      )}
      {!working && shared && (
        <>
          <p>
            {!shared.reachable
              ? shareText.unreachable(shared.workspace)
              : shared.addresses.length
                ? shareText.sharedIn(shared.workspace)
                : shareText.closed(shared.workspace)}
          </p>
          {!shared.reachable && (
            <button disabled={busy} onClick={again}>
              {shareText.again}
            </button>
          )}
          <ul className="share-addresses" aria-label={shareText.links}>
            {shared.addresses.map((address) => {
              const label = shareText.kinds[kindOf(address)];
              return (
                <li key={address.id}>
                  <span>
                    <strong>{label}</strong>
                    {address.name && <span>{address.name}</span>}
                  </span>
                  <button
                    disabled={busy}
                    aria-label={shareText.copyOne(label, address.name)}
                    onClick={() => void copy(address)}
                  >
                    {copied === address.id ? shareText.copied : shareText.copy}
                  </button>
                  {/* Without the one person nobody could open it: that is to stop sharing. */}
                  {address.client !== 'person' && (
                    <button
                      disabled={busy || !shared.reachable}
                      aria-label={shareText.endOne(label, address.name)}
                      onClick={() => setAsking(address)}
                    >
                      {shareText.end}
                    </button>
                  )}
                  {shown?.id === address.id && (
                    <label className="share-shown">
                      {shareText.byHand}
                      <input
                        readOnly
                        aria-label={shareText.byHand}
                        value={shown.url}
                        onFocus={(event) => event.target.select()}
                      />
                    </label>
                  )}
                  {typeof asking === 'object' && asking.id === address.id && (
                    <Confirm
                      title={shareText.endTitle}
                      body={shareText.endBody}
                      action={shareText.endConfirm}
                      busy={busy}
                      run={() => void run(() => port.end(pageId, address.id), shareText.endUnknown)}
                      keep={() => setAsking(undefined)}
                    />
                  )}
                </li>
              );
            })}
          </ul>
          <span className="share-status" role="status">
            {copied && shareText.copiedStatus}
          </span>
          {shared.reachable && !hostedAt(view) && (
            <form
              className="share-add"
              onSubmit={(event) => {
                event.preventDefault();
                if (busy || nameless) return;
                void run(async () => {
                  const next = await port.add(pageId, {
                    client,
                    right,
                    ...(client === 'mcp' && { name: name.trim() }),
                  });
                  setName('');
                  return next;
                });
              }}
            >
              <PageMenu
                label={shareText.newLink}
                valueLabel={shareText.kinds[kind]}
                items={KINDS.map((one) => ({
                  key: one,
                  label: shareText.kinds[one],
                  checked: one === kind,
                  role: 'menuitemradio' as const,
                }))}
                onSelect={(next) => setKind(next as Kind)}
              />
              {client === 'mcp' && (
                <label>
                  {shareText.agentName}
                  <input
                    value={name}
                    maxLength={NAME_LENGTH}
                    autoComplete="off"
                    disabled={busy}
                    onChange={(event) => setName(event.target.value)}
                  />
                </label>
              )}
              <button disabled={busy || nameless}>{shareText.add}</button>
            </form>
          )}
          {asking === 'stop' ? (
            <Confirm
              title={shareText.stopTitle}
              body={shareText.stopBody}
              action={busy ? shareText.stopping : shareText.stop}
              busy={busy}
              run={() => void run(stop, shareText.stopUnknown)}
              keep={() => setAsking(undefined)}
            />
          ) : (
            <button
              className="share-stop"
              disabled={busy || !shared.reachable}
              onClick={() => setAsking('stop')}
            >
              {shareText.stopAsk}
            </button>
          )}
        </>
      )}
    </section>
  );
}

function Confirm({
  title,
  body,
  action,
  busy,
  run,
  keep,
}: {
  title: string;
  body: string;
  action: string;
  busy: boolean;
  run(): void;
  keep(): void;
}) {
  return (
    <div className="guest-confirm" role="group" aria-label={title}>
      <strong>{title}</strong>
      <p>{body}</p>
      <button disabled={busy} onClick={run}>
        {action}
      </button>
      <button disabled={busy} onClick={keep}>
        {shareText.keep}
      </button>
    </div>
  );
}
