// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { describe, expect, it, onTestFinished, vi } from 'vite-plus/test';
import { REREADS, fillStep } from '../src/home-fill.js';
import { Fixture } from './home-fill-browser.js';

describe('fillStep', () => {
  it('stops when no page is missing a summary', () => {
    expect(fillStep(0, 0, true)).toBe('stop');
    expect(fillStep(0, 7, false)).toBe('stop');
  });

  it('schedules the next read while pages are missing and the tab is visible', () => {
    expect(fillStep(3, 0, true)).toBe('schedule');
    expect(fillStep(1, REREADS - 1, true)).toBe('schedule');
  });

  it('waits in a hidden tab and never reads there', () => {
    expect(fillStep(3, 0, false)).toBe('wait');
  });

  it('stops after the last allowed read, hidden or not', () => {
    expect(fillStep(3, REREADS, true)).toBe('stop');
    expect(fillStep(3, REREADS, false)).toBe('stop');
  });
});

describe('useSummaryFill', () => {
  function mount(initial: number) {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-10-21T00:01:00Z'));
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible');
    const host = document.createElement('div');
    document.body.append(host);
    const root = createRoot(host);
    onTestFinished(() => {
      act(() => root.unmount());
      host.remove();
      visibility.mockRestore();
      vi.useRealTimers();
      vi.unstubAllGlobals();
    });
    vi.stubGlobal('fillMissing', initial);
    vi.stubGlobal('fillReads', 0);
    act(() => root.render(createElement(Fixture)));
    const state = host.querySelector('#state') as HTMLElement;
    expect(state.textContent).toBe(`${initial} missing`);
    function advance(ms: number) {
      act(() => {
        vi.advanceTimersByTime(ms);
      });
    }
    return {
      state,
      advance,
      exhaust() {
        // Each read schedules the next one only after React commits.
        for (let read = 1; read <= 15; read++) {
          advance(2000);
          expect(window.fillReads).toBe(read);
        }
      },
      sync(missing: number) {
        window.fillMissing = missing;
        act(() => host.querySelector('button')!.click());
      },
      show(value: DocumentVisibilityState) {
        visibility.mockReturnValue(value);
        act(() => {
          document.dispatchEvent(new Event('visibilitychange'));
        });
      },
    };
  }

  it('reads every 2 s while pages are missing and stops when they are all in', () => {
    const { state, advance } = mount(3);
    expect(state.dataset.reading).toBe('true');
    advance(1999);
    expect(window.fillReads).toBe(0);
    advance(1);
    expect(window.fillReads).toBe(1);
    window.fillMissing = 0;
    advance(2000);
    expect(window.fillReads).toBe(2);
    expect(state.textContent).toBe('0 missing');
    expect(state.dataset.reading).toBe('false');
    advance(60_000);
    expect(window.fillReads).toBe(2);
  });

  it('gives up after 15 reads and says it is no longer reading', () => {
    const { exhaust, state, advance } = mount(2);
    exhaust();
    expect(state.dataset.reading).toBe('false');
    advance(60_000);
    expect(window.fillReads).toBe(15);
  });

  it('a hidden tab does not read and a visible one picks up again', () => {
    const { advance, show } = mount(2);
    advance(2000);
    expect(window.fillReads).toBe(1);
    show('hidden');
    advance(30_000);
    expect(window.fillReads).toBe(1);
    show('visible');
    advance(2000);
    expect(window.fillReads).toBe(2);
  });

  it('a page that loses its summary later gets a fresh set of tries', () => {
    const { exhaust, state, advance, sync } = mount(1);
    exhaust();
    sync(0);
    expect(state.textContent).toBe('0 missing');
    sync(1);
    expect(state.dataset.reading).toBe('true');
    advance(2000);
    expect(window.fillReads).toBe(16);
  });
});
