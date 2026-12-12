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

it('the actual Worker reads the agent an agent page is bound to, and refuses a malformed one (#7522)', async () => {
  const build = (agent: unknown) => {
    const doc = new Y.Doc();
    doc.transact(() => {
      doc.getText('html');
      const meta = doc.getMap('meta');
      meta.set('title', 'builder');
      meta.set('pageType', 'blocks');
      meta.set('agent', agent);
    });
    return Y.encodeStateAsUpdate(doc);
  };
  const apply = async (agent: unknown) => {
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
      data: { id: 1, command: { type: 'apply', updates: [build(agent)] } },
    });
    return surface.postMessage.mock.calls[0][0];
  };
  const agent = { id: '50000000-0000-4000-8000-0000000000a1', name: 'builder' };
  const read = await apply(agent);
  expect(read.error).toBeUndefined();
  expect(read.agent).toEqual(agent);
  expect((await apply({ id: 'not-a-uuid', name: 'builder' })).error).toBeDefined();
  expect((await apply('builder')).error).toBeDefined();
});
