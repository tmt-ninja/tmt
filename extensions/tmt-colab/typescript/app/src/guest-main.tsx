import type { Root } from 'react-dom/client';
import { GuestApp } from './guest-app.js';
import { GuestSession } from './guest-session.js';
import { guestText } from './share-strings.js';

const SECRET = /^#([A-Za-z0-9_-]{43})$/;
/** What this browser remembers of its person, for every shared page. */
const NAME = 'tmt-colab-share-name';
const PERSON = 'tmt-colab-share-person';

function remembered(key: string, value: string): string {
  const known = localStorage.getItem(key);
  if (known !== null) return known;
  localStorage.setItem(key, value);
  return value;
}

/** The app for whoever has an address of a shared page (#8980): `/<page ID>#<secret>`. The secret stays
 * after the #, so that a reload, a bookmark and a copy of the address work. No request carries that part. */
export function startGuest(root: Root) {
  document.title = guestText.tab;
  const given = location.hash;
  const page = location.pathname.split('/').pop()!;
  const [, secret] = SECRET.exec(given) ?? [];
  addEventListener('hashchange', () => {
    // Another address pasted into this tab can change only the part after the #. A link in the page
    // to a place in it does so too, and must not take the address away.
    if (secret && !SECRET.test(location.hash)) history.replaceState(null, '', given);
    else if (location.hash !== given) location.reload();
  });
  if (!secret || !page) {
    root.render(<GuestApp state={{ kind: 'no-address' }} />);
    return;
  }
  const link = {
    page,
    secret,
    name: remembered(NAME, ''),
    person: remembered(PERSON, crypto.randomUUID()),
  };
  const session = new GuestSession(new URL('./', location.href), link, (state) => {
    if (state.kind === 'ready') localStorage.setItem(NAME, state.name);
    document.title = (state.kind === 'ready' && state.page.title) || guestText.tab;
    root.render(<GuestApp state={state} last={page} />);
  });
  session.start();
}
