import { mount } from '../test/ask-page-browser.tsx';
import { login } from './login.ts';

await mount({
  attachments: true,
  structured: true,
  structuredKind: 'mockup',
  structuredMarkup: login,
  pageTitle: 'Log in on a phone',
});

interface Given {
  readonly name: string;
  readonly key: string;
  readonly picture: Blob;
  readonly structure: unknown;
}
const given = new Map<string, Given>();
addEventListener('tmt-board-given', (event) => {
  const { detail } = event as CustomEvent<Given>;
  given.set(detail.name, detail);
});
const base64 = (file: Blob) =>
  new Promise<string>((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve((reader.result as string).split(',')[1]!);
    reader.readAsDataURL(file);
  });
// The agent gets a board with its message, never before the person sends it.
new MutationObserver(() => {
  for (const [name, one] of given) {
    if (!document.querySelector(`[aria-label="Preview ${name}.png"]`)) continue;
    given.delete(name);
    void base64(one.picture).then((picture) =>
      fetch('/board-trial/agent/given', {
        method: 'POST',
        body: JSON.stringify({ ...one, picture }),
      }),
    );
  }
}).observe(document.body, { subtree: true, childList: true });
new EventSource('/board-trial/agent/events').onmessage = ({ data }) =>
  dispatchEvent(new CustomEvent('tmt-board-drawn', { detail: JSON.parse(data as string) }));
Object.assign(window, { boardTrialReady: true });
