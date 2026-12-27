import { describe, expect, it } from 'vite-plus/test';
import { paneLeader } from '../acceptance/harness/process.js';

describe('acceptance pane leaders', () => {
  // Teardown signals the leader's process group; for pid 1 that is kill(-1), every process
  // this user owns on the host.
  it('refuses init and every value that is not a real process group', () => {
    for (const reported of ['1', '0', '-1', '-4242', '', 'NaN', '1.5', 'undefined'])
      expect(() => paneLeader(reported)).toThrow(`Invalid agent pane leader: ${reported}`);
  });

  it('accepts a reported pane pid above init', () => {
    expect(paneLeader('2')).toBe(2);
    expect(paneLeader('63424')).toBe(63424);
  });
});
