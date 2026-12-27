import { afterEach, describe, expect, it, vi } from 'vite-plus/test';
import { askMac } from '../src/mac-presence.js';

const answer = (body: BodyInit | null, status = 200) => {
  const fetch = vi.fn<typeof globalThis.fetch>(() =>
    Promise.resolve(new Response(body, { status })),
  );
  vi.stubGlobal('fetch', fetch);
  return fetch;
};
/** A service that says nothing until the question is ended. */
const mute = () =>
  vi.stubGlobal('fetch', (_: string, { signal }: RequestInit) => {
    return new Promise((_resolve, reject) => {
      signal!.addEventListener('abort', () => reject(signal!.reason as Error));
    });
  });

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('askMac', () => {
  it.each(['answers', 'silent'] as const)('passes on that the Mac %s', async (mac) => {
    const fetch = answer(JSON.stringify({ mac }));
    expect(await askMac()).toBe(mac);
    expect(fetch).toHaveBeenCalledTimes(1);
    const [path, init] = fetch.mock.calls[0]!;
    expect(path).toBe('/api/mac');
    expect(init).toMatchObject({
      cache: 'no-store',
      headers: { 'X-Requested-With': 'XMLHttpRequest' },
      redirect: 'error',
    });
  });

  it.each([
    ['a sign-in that ended', '{"mac":"silent"}', 401],
    ['a refusal', '{"code":"SIGN_IN"}', 403],
    ['too many questions', '{"code":"BUSY"}', 429],
    ['a line that ran out', '{"code":"UNAVAILABLE"}', 503],
    ['another value', '{"mac":"busy"}', 200],
    ['no value', '{}', 200],
    ['null', 'null', 200],
    ['a page in place of the answer', '<html></html>', 200],
    ['an empty body', '', 200],
  ])('does not take %s for the Mac being silent', async (_, body, status) => {
    answer(body, status);
    expect(await askMac()).toBe('unknown');
  });

  it('does not know without a network', async () => {
    vi.stubGlobal('fetch', () => Promise.reject(new TypeError('Failed to fetch')));
    expect(await askMac()).toBe('unknown');
  });

  it('does not know when nothing comes within 8 seconds', async () => {
    const late = new AbortController();
    const timeout = vi.spyOn(AbortSignal, 'timeout').mockReturnValue(late.signal);
    mute();
    const asked = askMac(new AbortController().signal);
    expect(timeout).toHaveBeenCalledWith(8_000);
    late.abort(new DOMException('late', 'TimeoutError'));
    expect(await asked).toBe('unknown');
  });

  it('throws only when the caller ends it', async () => {
    mute();
    const caller = new AbortController();
    const asked = askMac(caller.signal);
    caller.abort();
    await expect(asked).rejects.toThrow(expect.objectContaining({ name: 'AbortError' }));
    const fetch = answer('{"mac":"answers"}');
    await expect(askMac(caller.signal)).rejects.toThrow();
    expect(fetch).not.toHaveBeenCalled();
  });
});
