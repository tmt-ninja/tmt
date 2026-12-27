import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  CodeUnavailableError,
  codeReloaded,
  lateCode,
  reloadForCode,
} from '../src/code-unavailable.js';

afterEach(() => vi.unstubAllGlobals());

it('code that came does not take away that another part was reloaded for (#9479)', async () => {
  const kept = new Map<string, string>();
  vi.stubGlobal('sessionStorage', {
    getItem: (key: string) => kept.get(key) ?? null,
    setItem: (key: string, value: string) => kept.set(key, value),
    removeItem: (key: string) => kept.delete(key),
  });
  const reload = vi.fn();
  vi.stubGlobal('location', { reload });
  const fail = () =>
    lateCode('topic', Promise.reject(new Error('404'))).catch((error: unknown) => error);
  const error = (await fail()) as CodeUnavailableError;
  expect(error).toBeInstanceOf(CodeUnavailableError);
  expect(codeReloaded(error)).toBe(false);
  reloadForCode(error);
  expect(reload).toHaveBeenCalledOnce();
  // The next document: the blocks come, the topic's code still does not.
  await lateCode('blocks', Promise.resolve('blocks'));
  expect(codeReloaded((await fail()) as CodeUnavailableError)).toBe(true);
  // It came at last, so a later miss may reload once more.
  await lateCode('topic', Promise.resolve('topic'));
  expect(codeReloaded(error)).toBe(false);
});

it('without a storage no tab reloads by itself', () => {
  vi.stubGlobal('sessionStorage', undefined);
  expect(codeReloaded(new CodeUnavailableError(new Error('404'), 'topic'))).toBe(true);
});
