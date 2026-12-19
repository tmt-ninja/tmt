import { test } from '@playwright/test';
import { AcceptanceWorld } from './world.js';

const active = new Set<AcceptanceWorld>();

/**
 * Run a scenario in a fresh world. The callback's failure is preserved, but
 * cleanup and the leak report always run; a leak fails an otherwise green run.
 */
export async function withWorld<T>(
  scenario: (world: AcceptanceWorld) => Promise<T>,
  beforeStart?: (world: AcceptanceWorld) => void,
  options: { pageStore?: boolean } = {},
): Promise<T> {
  const info = test.info();
  const world = new AcceptanceWorld(undefined, {
    ...options,
    ...(info.file.includes('structured-page') ? { pageStore: true } : {}),
    caseIdentity: { case: info.title, worker: info.workerIndex },
  });
  active.add(world);
  try {
    return await runWorld(world, scenario, beforeStart);
  } finally {
    active.delete(world);
  }
}

/** Shared disposal path for both test-owned worlds and worker fixtures. */
export async function runWorld<T>(
  world: AcceptanceWorld,
  scenario: (world: AcceptanceWorld) => Promise<T>,
  beforeStart?: (world: AcceptanceWorld) => void,
): Promise<T> {
  let result: T | undefined;
  let failure: unknown;
  let failed = false;
  try {
    beforeStart?.(world);
    await world.start();
    result = await scenario(world);
  } catch (error) {
    failed = true;
    failure = error;
  }
  const failures: unknown[] = failed ? [failure] : [];
  if (failed) await world.observeFailure();
  try {
    const leaks = await world.dispose();
    if (leaks.length > 0)
      failures.push(new Error(`Acceptance world ${world.root} leaked:\n${leaks.join('\n')}`));
  } catch (error) {
    failures.push(error);
  }
  if (failures.length > 1)
    throw new AggregateError(failures, 'Scenario failed and acceptance cleanup leaked');
  if (failures.length === 1) throw failures[0];
  return result as T;
}

/**
 * Register as `test.afterEach`: a test that times out never reaches the
 * cleanup in `withWorld`, so its servers, tmux server and browsers are stopped here, and what
 * they leave is reported: a timed-out test must not leak silently.
 */
export async function disposeActiveWorlds(): Promise<void> {
  const leaks: string[] = [];
  for (const world of active) {
    try {
      await world.observeFailure();
      for (const leak of await world.dispose()) leaks.push(`${world.root}: ${leak}`);
    } catch (error) {
      leaks.push(`${world.root}: teardown failed: ${String(error)}`);
    } finally {
      active.delete(world);
    }
  }
  if (leaks.length > 0) throw new Error(`Acceptance world leaked:\n${leaks.join('\n')}`);
}
