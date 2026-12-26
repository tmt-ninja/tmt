import { BrowserAction, BrowserNotice } from '@tmt/browser-ui/react';
import { Link } from 'lucide-react';
import { useEffect, useState } from 'react';
import { hostedAt, type SharePort, type ShareView } from './share-port.js';
import { text } from './strings.js';
import { SHARED_ELSEWHERE } from './save.js';

type Shared = NonNullable<ShareView['shared']> & { readonly hosted?: string };

/** How the page here is shared, read when it opens and when `settled` comes back. While it is, the page
 * here is read-only: the shared one goes on in another place. */
export function useShared(port: SharePort | undefined, pageId: string, settled: boolean) {
  const [read, setRead] = useState<{ page: string; shared?: Shared }>();
  useEffect(() => {
    if (!port || !settled) return;
    const controller = new AbortController();
    const { signal } = controller;
    const read = () =>
      void port.read(pageId, signal).then(
        (view) =>
          !signal.aborted &&
          setRead({
            page: pageId,
            shared: view.shared ? { ...view.shared, hosted: hostedAt(view) } : undefined,
          }),
        () => {},
      );
    read();
    // It can be shared from the command line too: whoever comes back from there sees it.
    addEventListener('focus', read, { signal });
    // An agent can have shared it meanwhile: then the page takes no more text.
    addEventListener(SHARED_ELSEWHERE, read, { signal });
    return () => controller.abort();
  }, [port, pageId, settled]);
  return read?.page === pageId ? read.shared : undefined;
}

/** Under the title of the page here, while the shared one goes on. */
export function SharedNotice({
  port,
  pageId,
  shared,
}: {
  port: SharePort;
  pageId: string;
  shared: Shared;
}) {
  const [failed, setFailed] = useState(false);
  const links = shared.addresses.filter(({ client }) => client === 'browser');
  const link = links.find(({ right }) => right === 'edit') ?? links[0];
  return (
    <div className="page-lifecycle-notice">
      <BrowserNotice
        tone="muted"
        announcement="status"
        stateLabel=""
        mark={<Link aria-hidden="true" />}
        body={failed ? text.share.unknownOpen : text.share.local}
        actions={
          link && (
            <BrowserAction
              type="button"
              variant="secondary"
              presentation="compact"
              label={text.share.openShared}
              onActivate={() => {
                setFailed(false);
                void port.copy(pageId, link.id, shared.hosted).then(
                  ({ url }) => window.open(url, '_blank', 'noopener,noreferrer'),
                  () => setFailed(true),
                );
              }}
            />
          )
        }
      />
    </div>
  );
}
