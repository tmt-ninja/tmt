import * as Y from 'yjs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { DecoderCommand } from '../src/fold-protocol.js';

afterEach(() => vi.unstubAllGlobals());

it('the actual Worker reads a Work page team, and refuses one that is not a team name (#7314)', async () => {
  const build = (team: unknown) => {
    const doc = new Y.Doc();
    doc.transact(() => {
      doc.getText('html');
      const meta = doc.getMap('meta');
      meta.set('title', 'GUI squad');
      meta.set('pageType', 'blocks');
      meta.set('team', team);
    });
    return Y.encodeStateAsUpdate(doc);
  };
  const apply = async (team: unknown) => {
    vi.resetModules();
    const surface = {
      onmessage: null as unknown as (event: {
        data: { id: number; command: DecoderCommand };
      }) => Promise<void>,
      postMessage: vi.fn(),
    };
    vi.stubGlobal('self', surface);
    await import('../src/fold.worker.js');
    await surface.onmessage({
      data: { id: 1, command: { type: 'apply', updates: [build(team)] } },
    });
    return surface.postMessage.mock.calls[0][0];
  };
  const read = await apply('tmt-gui');
  expect(read.error).toBeUndefined();
  expect(read.team).toBe('tmt-gui');
  expect((await apply('Not A Team')).error).toBeDefined();
});
