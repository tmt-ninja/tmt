// @vitest-environment jsdom
import { act } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage, setupLoadedFonts } from './page-component.js';
import { mountChat, unmountChat } from './send-identity-browser.js';

vi.mock('../src/design-system.js', () => ({}));

async function show(identity?: Parameters<typeof mountChat>[0]) {
  setupPage();
  setupLoadedFonts();
  onTestFinished(() => {
    act(unmountChat);
  });
  await act(async () => mountChat(identity));
  expect(document.querySelector('[data-testid="chat-panel"]')).not.toBeNull();
  return document.querySelector('[data-testid="send-identity"]');
}
test('a refused login name shows the remedy as code and keeps the reason out of the copy', async () => {
  const line = await show({
    state: 'anonymous',
    reason: 'USER_NAME_UNAVAILABLE',
    message:
      'USER_NAME_UNAVAILABLE: no login name; set one with tmt config set user.name <name> and send again.',
  });
  expect(line?.textContent).toContain('Sent without your name. No login name; set one with');
  expect(line?.textContent).not.toContain('USER_NAME_UNAVAILABLE');
  expect(line?.getAttribute('data-reason')).toBe('USER_NAME_UNAVAILABLE');
  expect(line?.querySelector('code')?.textContent).toBe('tmt config set user.name <name>');
  expect(line?.getAttribute('role')).toBe('status');
});
test('a name collision identifies the agent without claiming a rename', async () => {
  const line = await show({ state: 'person', name: 'ben-user', renamedFrom: 'ben' });
  expect(line?.textContent).toContain('Sent as ben-user: an agent already uses ben.');
  expect(line?.textContent).not.toContain('was');
});
test('an older Remote that omits the send identity produces no status line', async () => {
  expect(await show()).toBeNull();
});
