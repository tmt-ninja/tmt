import { BrowserAction, BrowserShellNotice } from '@tmt/browser-ui/react';
import { useEffect, useId, useRef, useState } from 'react';
import { PageMenu } from './page-menu.js';
import { ShareRefused, type ShareAddress, type SharePort, type ShareView } from './share-port.js';
import { size } from './storage-section.js';
import { text } from './strings.js';

const NAME_LENGTH = 64;
const KINDS = ['browser edit', 'browser view', 'mcp edit', 'mcp view'] as const;
type Kind = (typeof KINDS)[number];
const kindOf = ({ client, right }: Omit<ShareAddress, 'id'>) => `${client} ${right}` as Kind;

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
  /** Sharing stopped: the text is in this page again, or in the new page named here. */
  const [stopped, setStopped] = useState<{ saved?: string }>();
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
      if (!signal.aborted) setError(text.share.unread);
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
      setError(failure instanceof ShareRefused ? text.share.refused : text.share.unknown);
      setAsking(undefined);
      // It may have been done all the same: show what is there now.
      await read(signal);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }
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
      <h3 id={heading}>{text.share.heading}</h3>
      {error && <p role="alert">{error}</p>}
      {!view && error && (
        <button
          onClick={() => {
            setError('');
            void read(life.current!.signal);
          }}
        >
          {text.share.again}
        </button>
      )}
      {stopped && (
        <p role="status">
          {stopped.saved ? text.share.stoppedNew : text.share.stopped}{' '}
          {stopped.saved && (
            <a
              href={
                new URL(`/colab/pages/${encodeURIComponent(stopped.saved)}`, location.href).href
              }
            >
              {text.share.openSaved}
            </a>
          )}
        </p>
      )}
      {view && !shared && view.unavailable && <p>{text.share.blocksOnly}</p>}
      {view && !shared && !view.unavailable && !view.workspaces.length && (
        <p>{text.share.noWorkspace}</p>
      )}
      {view && !shared && !view.unavailable && view.workspaces.length > 0 && (
        <>
          <p>{text.share.about}</p>
          {goes && (
            <p className="share-goes">
              {text.share.goes(goes.pictures, goes.files, size(goes.bytes))}
            </p>
          )}
          {goes && goes.missing.length > 0 && (
            <p role="alert">{text.share.missing(goes.missing)}</p>
          )}
          {view.workspaces.length > 1 && (
            <PageMenu
              label={text.share.where}
              valueLabel={chosen?.name ?? text.share.choose}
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
            {busy ? text.share.sharing : text.share.start}
          </button>
        </>
      )}
      {shared && (
        <>
          <p>
            {!shared.reachable
              ? text.share.unreachable(shared.workspace)
              : shared.addresses.length
                ? text.share.sharedIn(shared.workspace)
                : text.share.closed(shared.workspace)}
          </p>
          {!shared.reachable && (
            <button disabled={busy} onClick={() => void read(life.current!.signal)}>
              {text.share.again}
            </button>
          )}
          <ul className="share-addresses" aria-label={text.share.links}>
            {shared.addresses.map((address) => {
              const label = text.share.kinds[kindOf(address)];
              return (
                <li key={address.id}>
                  <span>
                    <strong>{label}</strong>
                    {address.name && <span>{address.name}</span>}
                  </span>
                  <button
                    disabled={busy}
                    aria-label={text.share.copyOne(label, address.name)}
                    onClick={() => void copy(address)}
                  >
                    {copied === address.id ? text.share.copied : text.share.copy}
                  </button>
                  <button
                    disabled={busy || !shared.reachable}
                    aria-label={text.share.endOne(label, address.name)}
                    onClick={() => setAsking(address)}
                  >
                    {text.share.end}
                  </button>
                  {shown?.id === address.id && (
                    <label className="share-shown">
                      {text.share.byHand}
                      <input
                        readOnly
                        value={shown.url}
                        onFocus={(event) => event.target.select()}
                      />
                    </label>
                  )}
                  {typeof asking === 'object' && asking.id === address.id && (
                    <Confirm
                      title={text.share.endTitle}
                      body={text.share.endBody}
                      action={text.share.endConfirm}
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
            {copied && text.share.copiedStatus}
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
                label={text.share.newLink}
                valueLabel={text.share.kinds[kind]}
                items={KINDS.map((one) => ({
                  key: one,
                  label: text.share.kinds[one],
                  checked: one === kind,
                  role: 'menuitemradio' as const,
                }))}
                onSelect={(next) => setKind(next as Kind)}
              />
              {client === 'mcp' && (
                <label>
                  {text.share.agentName}
                  <input
                    value={name}
                    maxLength={NAME_LENGTH}
                    autoComplete="off"
                    disabled={busy}
                    onChange={(event) => setName(event.target.value)}
                  />
                </label>
              )}
              <button disabled={busy || nameless}>{text.share.add}</button>
            </form>
          )}
          {asking === 'stop' ? (
            <Confirm
              title={text.share.stopTitle}
              body={text.share.stopBody}
              action={text.share.stop}
              busy={busy}
              run={() =>
                void run(async () => {
                  const done = await port.stop(pageId);
                  setStopped({ saved: done.saved });
                  return done.view;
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
              {text.share.stopAsk}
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
        {text.share.keep}
      </button>
    </div>
  );
}

/** How the page here is shared, read when it opens and when `settled` comes back. While it is, the page
 * here is read-only: the shared one goes on in another place. */
export function useShared(port: SharePort | undefined, pageId: string, settled: boolean) {
  const [read, setRead] = useState<{ page: string; shared: ShareView['shared'] }>();
  useEffect(() => {
    if (!port || !settled) return;
    const controller = new AbortController();
    const { signal } = controller;
    const read = () =>
      void port.read(pageId, signal).then(
        ({ shared }) => !signal.aborted && setRead({ page: pageId, shared }),
        () => {},
      );
    read();
    // It can be shared from the command line too: whoever comes back from there sees it.
    addEventListener('focus', read, { signal });
    return () => controller.abort();
  }, [port, pageId, settled]);
  return read?.page === pageId ? (read.shared ?? undefined) : undefined;
}

/** Above the page here, while the shared one goes on. */
export function SharedNotice({
  port,
  pageId,
  shared,
}: {
  port: SharePort;
  pageId: string;
  shared: NonNullable<ShareView['shared']>;
}) {
  const [failed, setFailed] = useState(false);
  const links = shared.addresses.filter(({ client }) => client === 'browser');
  const link = links.find(({ right }) => right === 'edit') ?? links[0];
  return (
    <BrowserShellNotice>
      <div className="page-shared">
        <span role="status">{failed ? text.share.unknownOpen : text.share.local}</span>
        {link && (
          <BrowserAction
            type="button"
            variant="text"
            label={text.share.openShared}
            onActivate={() => {
              setFailed(false);
              void port.copy(pageId, link.id).then(
                (url) => window.open(url, '_blank', 'noopener,noreferrer'),
                () => setFailed(true),
              );
            }}
          />
        )}
      </div>
    </BrowserShellNotice>
  );
}
