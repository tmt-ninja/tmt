// @vitest-environment jsdom
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { createAppRouter } from '../src/router.js';
import { localTransport } from '../src/transport.js';

// No views mount for href generation. The design system loads browser-only inline CSS.
vi.mock('../src/design-system.js', () => ({}));

const space = 'a'.repeat(32);
const mount = '/r/abcdefghijklmnop/x/colab/';
for (const start of ['/colab/?work=list', `${mount}#space=${space}`])
  test(`the list search never reaches the address (${start.startsWith('/colab/') ? 'public' : 'owner'})`, () => {
    const initial = { url: location.href, state: history.state };
    const meta = document.createElement('meta');
    meta.name = 'tmt-colab-mount';
    meta.content = mount;
    document.head.append(meta);
    history.replaceState(null, '', start);
    onTestFinished(() => {
      meta.remove();
      history.replaceState(initial.state, '', initial.url);
    });
    const router = createAppRouter(localTransport('Studio pages', []), space);
    try {
      const address = (path: string) => router.history.createHref(path);
      const bare = address('/work/list');
      expect(bare).toBe(start.startsWith('/colab/') ? start : `${start}&path=%2Fwork%2Flist`);
      expect(address('/work/list?stage=all')).toBe(bare);
      expect(address('/work/list?archived=true&q=notes&project=design')).toBe(bare);
    } finally {
      router.history.destroy();
    }
  });
