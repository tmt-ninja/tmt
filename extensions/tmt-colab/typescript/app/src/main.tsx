import { pageHome } from '@tmt/browser-ui/shell';
import { moduleMount } from '@tmt/browser-ui/shell';
import { hostInShell, publicEntry } from './entry.js';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from './router.js';
import { previewTransport } from './local-pages.js';
import '@tmt/browser-ui/static.css';
import '@tmt/browser-ui/shell-current-menu.css';
import './style.css';

import { MountedApp } from './mounted-app.js';
import { probeCapabilities } from '@tmt/colab-client';
import { UnsupportedBrowserNotice } from './notice-card.js';

document.body.classList.remove('guidance');
const root = createRoot(document.getElementById('root')!);
async function start() {
  // The serve marks the app for a person that a page is shared with (#8764).
  const guest = document.querySelector<HTMLMetaElement>('meta[name="tmt-colab-guest"]');
  if (guest) {
    (await import('./guest-main.js')).startGuest(root, guest.content === 'person');
    return;
  }
  try {
    await probeCapabilities();
  } catch {
    root.render(<UnsupportedBrowserNotice />);
    return;
  }
  // Colab's mounted document moved into the one TMT app at `/page/` (#3937). An old link keeps
  // its query and fragment (owner `path=`, reading, anchor), which the app maps; a session
  // hand-off (`?tmt-session=`) still opens here.
  if (moduleMount(location.pathname) === 'colab' && !location.search.includes('tmt-session=')) {
    location.replace(`${pageHome}${location.search}${location.hash}`);
    return;
  }
  if (location.pathname === '/page/design' || location.pathname.startsWith('/page/design/'))
    hostInShell(null);
  if (!location.pathname.startsWith('/r/') && !publicEntry()) {
    root.render(
      <StrictMode>
        <RouterProvider router={createAppRouter(previewTransport)} />
      </StrictMode>,
    );
    return;
  }
  root.render(
    <StrictMode>
      <MountedApp />
    </StrictMode>,
  );
}
void start();
