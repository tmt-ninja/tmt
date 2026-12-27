// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test } from 'vite-plus/test';
import { useWorkChat } from '../src/work-chat.js';
import type { PageTransport } from '../src/transport.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

function setup(writable = true) {
  const events: string[] = [];
  const host = document.createElement('main');
  document.body.append(host);
  const root = createRoot(host);
  const source = {
    page: async (id: string) => {
      events.push(`open:${id}`);
      return {
        id,
        title: 'GUI squad',
        binding: {
          ...(writable ? { discussion: { deviceId: 'device' } } : {}),
          subscribe(publish: (view: unknown) => void) {
            events.push('subscribe');
            publish({ title: 'GUI squad', threads: [], asks: [] });
            return () => events.push('unsubscribe');
          },
          close: () => events.push('close'),
        },
      };
    },
  } as unknown as PageTransport;
  function Probe({ workPage }: { workPage?: string }) {
    const chat = useWorkChat(source, workPage);
    return createElement('output', null, chat?.state ?? 'none');
  }
  async function render(workPage?: string) {
    await act(async () => root.render(createElement(Probe, { workPage })));
    return host.querySelector('output')?.textContent;
  }
  function unmount() {
    act(() => root.unmount());
    host.remove();
  }
  onTestFinished(() => {
    if (host.isConnected) unmount();
  });
  return { render, unmount, events };
}

test('the Work page binding opens with the Chat window and closes with it and the route', async () => {
  const { render, unmount, events } = setup();
  expect(await render()).toBe('none');
  expect(events).toEqual([]);
  expect(await render('work-page')).toBe('ready');
  expect(events).toEqual(['open:work-page', 'subscribe']);
  expect(await render()).toBe('none');
  expect(events).toEqual(['open:work-page', 'subscribe', 'unsubscribe', 'close']);
  expect(await render('work-page')).toBe('ready');
  unmount();
  expect(events.slice(-2)).toEqual(['unsubscribe', 'close']);
  expect(events.filter((event) => event === 'close')).toHaveLength(2);
});

test('a viewer who cannot write the Work page stays on the page and the binding closes', async () => {
  const { render, events } = setup(false);
  expect(await render('work-page')).toBe('unavailable');
  expect(events).toEqual(['open:work-page', 'close']);
});
