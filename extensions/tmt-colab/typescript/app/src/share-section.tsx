import { Fragment, useEffect, useId, useRef, useState } from 'react';
import { PageMenu } from './page-menu.js';
import {
  ShareRefused,
  type ShareAddress,
  type ShareHome,
  type SharePort,
  type ShareView,
} from './share-port.js';
import { size } from './storage-section.js';
import { shareText } from './share-strings.js';

const NAME_LENGTH = 64;
const KINDS = ['browser edit', 'browser view', 'mcp edit', 'mcp view'] as const;
type Kind = (typeof KINDS)[number];
const kindOf = ({ client, right }: Omit<ShareAddress, 'id'>) => `${client} ${right}` as Kind;

const pageHref = (id: string) =>
  new URL(`/colab/pages/${encodeURIComponent(id)}`, location.href).href;

/** The refusals that a person can do something about. */
const REASONS: Record<string, string> = {
  COLAB_SHARE_TOO_LARGE: shareText.tooLarge,
  COLAB_SHARE_UNFINISHED: shareText.unfinished,
  COLAB_SHARE_NO_ROOM: shareText.noRoom,
  COLAB_SHARE_LOST: shareText.lost,
  COLAB_SHARE_DISK: shareText.disk,
};

/** With many files a stop pauses after a while. This goes on with it, as the command does. */
async function stopSharing(port: SharePort, pageId: string) {
  for (let left = 9; ; left--)
    try {
      return await port.stop(pageId);
    } catch (failure) {
      const more = failure instanceof ShareRefused && failure.code === 'COLAB_SHARE_UNFINISHED';
      if (!more || !left) throw failure;
    }
}

/** The links and addresses that a page is shared by, in its Share dialog (#8980). */
export function ShareSection({ port, pageId }: { port: SharePort; pageId: string }) {
  const [view, setView] = useState<ShareView>();
  const [workspace, setWorkspace] = useState<string>();
  const [kind, setKind] = useState<Kind>('browser edit');
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [asking, setAsking] = useState<ShareAddress | 'stop'>();
  const [error, setError] = useState('');
  const [copied, setCopied] = useState('');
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
    if (document.activeElement !== document.body) return;
    if (from.isConnected) from.focus();
    if (document.activeElement === document.body) section.current?.focus();
  }, [busy]);

  async function read(signal: AbortSignal) {
    try {
      const next = await port.read(pageId, signal);
      if (!signal.aborted) setView(next);
    } catch {
      if (!signal.aborted) setError(shareText.unread);
    }
  }
  useEffect(() => {
    const controller = new AbortController();
    life.current = controller;
    void read(controller.signal);
    return () => controller.abort();
  }, [port, pageId]); // eslint-disable-line react-hooks/exhaustive-deps

  async function run(action: () => Promise<ShareView | undefined>) {
    const { signal } = life.current!;
    held.current = document.activeElement as HTMLElement | null;
    setBusy(true);
    setError('');
    setCopied('');
    try {
      const next = await action();
      if (signal.aborted) return;
      if (next) setView(next);
      setAsking(undefined);
    } catch (failure) {
      if (signal.aborted) return;
      setError(
        !(failure instanceof ShareRefused)
          ? shareText.unknown
          : (REASONS[failure.code ?? ''] ?? shareText.refused),
      );
      setAsking(undefined);
      // It may have been done all the same: show what is there now.
      await read(signal);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }
  const again = () => void run(() => port.read(pageId, life.current!.signal));
  const copy = (address: ShareAddress) =>
    run(async () => {
      const url = await port.copy(pageId, address.id);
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
      {!view && error && (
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
          {stopped.unconfirmed && ` ${shareText.earlierOpen}`}
        </p>
      )}
      {view && !shared && view.unavailable && <p>{shareText.blocksOnly}</p>}
      {view && !shared && !view.unavailable && !view.workspaces.length && (
        <p>{shareText.noWorkspace}</p>
      )}
      {view && !shared && !view.unavailable && view.workspaces.length > 0 && (
        <>
          <p>{shareText.about}</p>
          {goes && (
            <p className="share-goes">
              {shareText.goes(goes.pictures, goes.files, size(goes.bytes))}
            </p>
          )}
          {goes && goes.missing.length > 0 && <p role="alert">{shareText.missing(goes.missing)}</p>}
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
            disabled={busy || !chosen || !!goes?.missing.length}
            onClick={() => {
              setStopped(undefined);
              void run(() => port.start(pageId, chosen!.name));
            }}
          >
            {busy ? shareText.sharing : shareText.start}
          </button>
        </>
      )}
      {shared && (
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
                  <button
                    disabled={busy || !shared.reachable}
                    aria-label={shareText.endOne(label, address.name)}
                    onClick={() => setAsking(address)}
                  >
                    {shareText.end}
                  </button>
                  {shown?.id === address.id && (
                    <label className="share-shown">
                      {shareText.byHand}
                      <input
                        readOnly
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
                      run={() => void run(() => port.end(pageId, address.id))}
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
          {shared.reachable && (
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
              run={() =>
                void run(async () => {
                  const { view: next, ...home } = await stopSharing(port, pageId);
                  setStopped(home);
                  return next;
                })
              }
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
