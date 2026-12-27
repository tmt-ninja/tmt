import type { Page } from '@playwright/test';

/** Watched components, by the name a render is counted under. Drawers count by their panel. */
export type Renders = Record<string, number>;

/**
 * Counts renders per component from React's DevTools commit hook, installed before React loads.
 * A function component rendered in a commit when its fiber is new or its props or hook list are
 * new objects: a render builds a fresh hook list, and a bailout keeps both.
 */
export async function countRenders(page: Page) {
  await page.addInitScript(() => {
    const watched = new Set([
      'InlineSlotBox',
      'OpenPage',
      'ThreadPanel',
      'BrowserDrawer',
      'SourceEditor',
      'PageFloatingActions',
      'ChatPanel',
      'CommentExchange',
    ]);
    const counts: Record<string, number> = {};
    const present: Record<string, number> = {};
    const seen = new WeakMap<object, { props: unknown; state: unknown }>();
    Object.defineProperty(window, 'componentRenders', { value: { counts, present } });
    interface Fiber {
      type?: { name?: string; displayName?: string } | string | null;
      memoizedProps?: { panel?: string } | null;
      memoizedState?: unknown;
      alternate?: Fiber | null;
      child?: Fiber | null;
      sibling?: Fiber | null;
    }
    const nameOf = (fiber: Fiber) => {
      const type = fiber.type;
      if (!type || typeof type === 'string') return undefined;
      const name = type.displayName ?? type.name;
      if (!name || !watched.has(name)) return undefined;
      return name === 'BrowserDrawer' ? `BrowserDrawer:${fiber.memoizedProps?.panel}` : name;
    };
    const visit = (root: { current: Fiber; containerInfo?: HTMLElement }) => {
      if (root.containerInfo?.id !== 'ask-page-fixture') return;
      for (const key of Object.keys(present)) present[key] = 0;
      const stack: Fiber[] = [root.current];
      while (stack.length) {
        const fiber = stack.pop()!;
        const name = nameOf(fiber);
        if (name) {
          present[name] = (present[name] ?? 0) + 1;
          const last = seen.get(fiber) ?? (fiber.alternate ? seen.get(fiber.alternate) : undefined);
          if (!last || last.props !== fiber.memoizedProps || last.state !== fiber.memoizedState)
            counts[name] = (counts[name] ?? 0) + 1;
          const record = { props: fiber.memoizedProps, state: fiber.memoizedState };
          seen.set(fiber, record);
          if (fiber.alternate) seen.set(fiber.alternate, record);
        }
        if (fiber.sibling) stack.push(fiber.sibling);
        if (fiber.child) stack.push(fiber.child);
      }
    };
    Object.defineProperty(window, '__REACT_DEVTOOLS_GLOBAL_HOOK__', {
      value: {
        supportsFiber: true,
        renderers: new Map(),
        inject: () => 1,
        onCommitFiberRoot: (_id: number, root: { current: Fiber; containerInfo?: HTMLElement }) =>
          visit(root),
        onCommitFiberUnmount: () => {},
        onPostCommitFiberRoot: () => {},
        checkDCE: () => {},
      },
    });
  });
}
export const renders = (page: Page) =>
  page.evaluate(() => {
    const { counts, present } = (
      window as unknown as { componentRenders: { counts: Renders; present: Renders } }
    ).componentRenders;
    return { counts: { ...counts }, present: { ...present } };
  });
export const frames = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
/** The counts once nothing has rendered for several frames in a row. */
export async function quiet(page: Page) {
  let last = '';
  for (let steady = 0, tries = 0; steady < 5; tries++) {
    if (tries > 200) throw new Error('The page never went quiet');
    await frames(page);
    const now = JSON.stringify((await renders(page)).counts);
    steady = now === last ? steady + 1 : 0;
    last = now;
  }
  return JSON.parse(last) as Renders;
}
