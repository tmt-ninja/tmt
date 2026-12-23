import type { Root } from 'react-dom/client';
import { GuestApp } from './guest-app.js';
import { GuestSession } from './guest-session.js';

/** The app for a person that one page is shared with (#8764). */
export function startGuest(root: Root) {
  const title = document.title;
  const session = new GuestSession(new URL('./', location.href), (state) => {
    document.title = (state.kind === 'ready' && state.page.title) || title;
    root.render(<GuestApp state={state} />);
  });
  session.start();
}
