/** Colab's notices row in the real shell host: a late top-bar adoption, a suspend and a return. */
import { BrowserTopBar, HostedShell } from '@tmt/browser-ui/react';
import { startShellHost, type ShellHost, type ShellSlot } from '@tmt/browser-ui/shell-host';
import { useState } from 'react';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { setSuspended } from '../src/page-visibility.js';
import { ShellNotice, ShellNotices } from '../src/shell-notices.js';

declare global {
  interface Window {
    adoptTopBar(): void;
  }
}

/** A Colab-like route: its notice shows at once; its top bar is adopted only later. */
function Route({ slot }: { slot: ShellSlot }) {
  const [adopted, setAdopted] = useState(false);
  window.adoptTopBar = () => {
    flushSync(() => setAdopted(true));
    // A shell redraw (topbar.ts) keeps only its header in the bar; every other child leaves.
    const bar = document.querySelector<HTMLElement>('body > .tmt-ui-shell .tmt-ui-shell-bar')!;
    bar.replaceChildren(bar.querySelector(':scope > .tmt-ui-topbar')!);
  };
  return (
    <HostedShell slot={slot} menu={undefined}>
      <ShellNotices>
        {adopted && <BrowserTopBar title={<h1>Notices page</h1>} />}
        <ShellNotice>
          <div className="page-pin-notice" role="alert">
            Pinning failed
          </div>
        </ShellNotice>
      </ShellNotices>
    </HostedShell>
  );
}

let host: ShellHost | undefined;

export function mount(url: string) {
  document.getElementById('root')?.setAttribute('hidden', '');
  const element = document.createElement('div');
  element.className = 'tmt-ui-shell';
  element.innerHTML =
    '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div><div class="tmt-ui-shell-main"></div></div>';
  document.body.append(element);
  history.replaceState(null, '', url);
  host = startShellHost(element, [
    {
      id: 'colab',
      paths: ['/colab', '/colab/'],
      rail: 'colab',
      keep: true,
      load: async () => ({
        mount(slot: ShellSlot) {
          const root = createRoot(slot.main);
          let current = slot;
          const render = () => root.render(<Route slot={current} />);
          render();
          // As Colab's module does (colab-module.tsx): suspended is a hidden page.
          return {
            release: () => root.unmount(),
            suspend: () => setSuspended(true),
            resume(next: ShellSlot) {
              current = next;
              setSuspended(false);
              flushSync(render);
            },
          };
        },
      }),
    },
    {
      id: 'digest',
      paths: ['/digest', '/digest/'],
      rail: 'digest',
      load: async () => ({
        mount(slot: ShellSlot) {
          slot.main.replaceChildren(
            Object.assign(document.createElement('p'), { textContent: 'Digest activity' }),
          );
        },
      }),
    },
  ]);
  host.setCommonControls({
    openSearch: () => {},
    remote: { kind: 'unconfirmed', href: '/remote/' },
  });
}

export function navigate(href: string) {
  host?.navigate(href);
}
