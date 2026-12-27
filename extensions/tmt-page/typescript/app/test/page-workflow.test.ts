// @vitest-environment jsdom
import { act, createElement, useLayoutEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { usePageWorkflow } from '../src/use-page-workflow.js';
import { SaveRefused } from '../src/save.js';
import { localTransport, type PageBinding, type PageSummary } from '../src/transport.js';
import type { ManagementPort } from '../src/management.js';

// The switcher imports the design-system bundle with browser-only inline CSS.
// These owner operations must not render a design system or call any of its exports.
vi.mock('../src/design-system.js', () => ({}));

const currentId = 'notes';
const oldId = 'old-parent';
const targetId = 'new-parent';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
async function setup(fault: 'none' | 'refused' | 'unknown') {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  onTestFinished(() => {
    act(() => root.unmount());
    host.remove();
  });
  let shown: ReturnType<typeof usePageWorkflow>;
  let parent: string | undefined = oldId;
  let targetPresent = true;
  const calls: string[] = [];
  let holdRead = false;
  let releaseRead: (() => void) | undefined;
  let lifecycleReads = 0;
  function state() {
    return {
      parent,
      calls: [...calls],
      failure: shown.moveFailure,
      uncertain: shown.moveUncertain,
      busy: shown.moveBusy,
      operation: shown.pageOperation,
      operationBusy: shown.pageOperationBusy,
      operationNotice: shown.pageOperationNotice,
      lifecycleReads,
    };
  }
  function removeTarget() {
    targetPresent = false;
  }
  async function move() {
    return shown.movePage(targetId, 'Target');
  }
  async function retry() {
    await shown.retryMove();
  }
  function openArchive() {
    shown.setPageOperation('page.archive');
  }
  async function archive() {
    await shown.runLifecycle();
  }
  async function doubleMove() {
    holdRead = true;
    const first = shown.movePage(targetId, 'Target');
    const second = await shown.movePage(targetId, 'Target');
    holdRead = false;
    releaseRead?.();
    await first;
    return second;
  }

  const view = { title: 'Page', source: '<p>Page</p>' };
  const binding: PageBinding = {
    subscribe(next) {
      next(view);
      return () => {};
    },
    canWork: () => true,
    async work() {
      return {};
    },
    async edit() {
      return { merged: false };
    },
    async export() {
      throw new Error('Unused');
    },
    close() {},
  };
  const snapshot = {
    id: currentId,
    title: view.title,
    sharing: 'private' as const,
    source: view.source,
    binding,
  };
  const base = localTransport('Fixture', [snapshot]);
  const listing = (): PageSummary[] => [
    {
      id: currentId,
      title: 'Page',
      sharing: 'private',
      ...(parent
        ? {
            summary: {
              comments: 0,
              waiting: false,
              needsYou: 0,
              parent: { page: parent, index: 0 },
            },
          }
        : {}),
    },
    { id: oldId, title: 'Old', sharing: 'private' },
    ...(targetPresent ? [{ id: targetId, title: 'Target', sharing: 'private' as const }] : []),
  ];
  const transport = {
    ...base,
    management: {
      async read() {
        lifecycleReads++;
        const failure = new Error('Malformed failure');
        Object.defineProperty(failure, 'message', {
          get() {
            throw new Error('Failure could not be inspected');
          },
        });
        throw failure;
      },
      async prepare() {
        throw new Error('Unused');
      },
      async send() {
        throw new Error('Unused');
      },
      async verify() {
        throw new Error('Unused');
      },
      async setProjects() {
        throw new Error('Unused');
      },
      async manageProject() {
        throw new Error('Unused');
      },
      async setPinned() {
        throw new Error('Unused');
      },
      async newPage() {
        throw new Error('Unused');
      },
      async setDefaultTemplate() {
        throw new Error('Unused');
      },
      async readTemplates() {
        throw new Error('Unused');
      },
    } satisfies ManagementPort,
    async spaceHome() {
      if (holdRead)
        await new Promise<void>((resolve) => {
          releaseRead = resolve;
        });
      return { title: 'Fixture', pages: listing() };
    },
    async page(id: string) {
      const listed = listing().find((item) => item.id === id);
      if (!listed) throw new Error('Page unavailable');
      return {
        ...listed,
        source: '<p>Page</p>',
        binding: {
          ...binding,
          async work(action: 'subpage.attach' | 'subpage.detach') {
            calls.push(`${id}:${action}`);
            if (action === 'subpage.detach') parent = undefined;
            if (action === 'subpage.attach') {
              if (fault === 'refused') {
                fault = 'none';
                throw new SaveRefused('refused', 'Refused');
              }
              if (fault === 'unknown') {
                fault = 'none';
                throw new Error('Unknown');
              }
              parent = id;
            }
            return {};
          },
        },
      };
    },
  };
  function Harness() {
    const workflow = usePageWorkflow(transport, snapshot, view);
    useLayoutEffect(() => {
      shown = workflow;
      host.dataset.workflowReady = 'true';
    }, [workflow]);
    return null;
  }
  await act(async () => root.render(createElement(Harness)));
  expect(document.querySelector('[data-workflow-ready]')).toBe(host);
  return { state, move, retry, removeTarget, openArchive, archive, doubleMove };
}

test('workflow attaches through the two owner writes', async () => {
  const { move, state } = await setup('none');
  expect(await act(move)).toBeUndefined();
  expect(state()).toMatchObject({
    parent: 'new-parent',
    calls: ['old-parent:subpage.detach', 'new-parent:subpage.attach'],
    busy: false,
  });
});

test('workflow exposes a confirmed detached result and retries it', async () => {
  const { move, state, retry } = await setup('refused');
  await act(move);
  expect(state()).toMatchObject({
    parent: undefined,
    failure: { target: 'new-parent', title: 'Target' },
    busy: false,
  });
  await act(retry);
  expect(state()).toMatchObject({
    parent: 'new-parent',
    failure: undefined,
    calls: ['old-parent:subpage.detach', 'new-parent:subpage.attach', 'new-parent:subpage.attach'],
  });
});

test('workflow does not claim an unknown attach as a confirmed failure', async () => {
  const { move, state } = await setup('unknown');
  expect(await act(move)).toContain('could not be confirmed');
  expect(state()).toMatchObject({ parent: undefined, failure: undefined, busy: false });
});

test('workflow refuses retry when the target is no longer in the owner list', async () => {
  const { move, state, removeTarget, retry } = await setup('refused');
  await act(move);
  expect(state()).toMatchObject({ failure: { target: 'new-parent' }, busy: false });
  removeTarget();
  await act(retry);
  expect(state()).toMatchObject({
    parent: undefined,
    failure: undefined,
    uncertain: true,
    calls: ['old-parent:subpage.detach', 'new-parent:subpage.attach'],
  });
});

test('workflow ignores a second press before React rerenders', async () => {
  const { doubleMove, state } = await setup('none');
  expect(await act(doubleMove)).toContain('could not be confirmed');
  expect(state()).toMatchObject({
    parent: 'new-parent',
    busy: false,
    calls: ['old-parent:subpage.detach', 'new-parent:subpage.attach'],
  });
});

test('a rejected lifecycle operation clears busy and permits another attempt', async () => {
  const { openArchive, state, archive } = await setup('none');
  await act(openArchive);
  expect(state()).toMatchObject({ operation: 'page.archive' });
  await act(archive);
  expect(state()).toMatchObject({
    operationBusy: false,
    operation: undefined,
    operationNotice: { failed: true, text: expect.stringContaining('result is unknown') },
    lifecycleReads: 1,
  });
  await act(openArchive);
  expect(state()).toMatchObject({ operation: 'page.archive' });
  await act(archive);
  expect(state()).toMatchObject({ operationBusy: false, lifecycleReads: 2 });
});
