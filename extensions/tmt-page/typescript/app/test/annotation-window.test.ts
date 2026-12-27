// @vitest-environment jsdom
import { act } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { destination } from './ask-fixtures.js';
import { setupPage, setupLoadedFonts } from './page-component.js';
import {
  mountWindow,
  unmount,
  windowProof,
  mount,
  setCreator,
  setSurface,
  setAgents,
  setDirectory,
  setPreferenceScope,
} from './annotation-browser.js';

vi.mock('../src/design-system.js', () => ({}));

test('Resolve needs owner-member admission and works across writers', async () => {
  setupPage();
  onTestFinished(() => act(unmount));
  for (const [mode, disabled] of [
    ['readonly', true],
    ['other-writer', false],
    ['blocked', true],
  ] as const) {
    await act(async () => mountWindow(mode));
    const buttons = Array.from(document.querySelectorAll('button')).filter(
      (button) =>
        button.textContent?.trim() === 'Resolve' || button.getAttribute('aria-label') === 'Resolve',
    );
    expect(buttons, mode).toHaveLength(1);
    expect(buttons[0].disabled, mode).toBe(disabled);
    expect(windowProof()).toEqual({ statusCalls: 0, closes: 0 });
  }
});

test('a missing creator leaves the Chat field free of seeded mentions', async () => {
  setupPage();
  setupLoadedFonts();
  onTestFinished(() => {
    act(unmount);
  });
  setSurface('chat');
  setAgents([{ ...destination(), agentName: 'alpha' }]);
  setCreator(false);
  setPreferenceScope('creator-default-proof');
  setDirectory('ok');
  await act(async () => mount('accepted'));
  const input = document.querySelector('[role="combobox"][aria-label="Message"]')!;
  expect(input.querySelector('.agent-chip[data-variant="chip"]')).toBeNull();
});
