// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vite-plus/test';
import { ArchivedTopicNotice } from '../src/archived-topic-notice.js';
import type { TopicArchive, TopicMoved } from '../src/topic-archive.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

// #9479: the answer to Bring back leads the page on, so it counts only while its page is shown.
for (const apart of [false, true])
  for (const left of [false, true])
    it(`a late answer, apart ${apart}, leads on only from its own page (left: ${left})`, async () => {
      const back = { pageId: 'page', apart } as TopicMoved;
      let answer!: (value: { moved: TopicMoved }) => void;
      const port = {
        check: async () => ({ moved: back }),
        unarchive: () => new Promise((done) => (answer = done)),
      } as unknown as TopicArchive;
      const moved = vi.fn();
      const host = document.body.appendChild(document.createElement('div'));
      const root = createRoot(host);
      await act(async () =>
        root.render(
          createElement(ArchivedTopicNotice, {
            id: 'topic',
            of: { page: 'page' },
            port,
            pageHref: '/page/page',
            moved,
          }),
        ),
      );
      const press = [...host.querySelectorAll('button')].find(
        (b) => b.textContent === 'Bring back',
      );
      await act(async () => press!.click());
      if (left) await act(async () => root.render(null));
      await act(async () => answer({ moved: back }));
      if (left) expect(moved).not.toHaveBeenCalled();
      else expect(moved).toHaveBeenCalledExactlyOnceWith(back);
      await act(async () => root.unmount());
      host.remove();
    });
