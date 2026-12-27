import type { FullResult, Reporter, Suite } from '@playwright/test/reporter';

// Playwright grep includes the project, file and describe names. Keep selectors specific
// to a journey, and fail closed if a rename, skip or duplicate changes the gate.
export const pageJourneys = [
  /the mounted owner creates a structured sub-page$/,
  /an HTML source save survives creation of another page$/,
  /a block added after the revert confirmation opens is not discarded$/,
  /keyboard entry and line breaks still work in a selected code block$/,
  /a comment on a structured block survives reopening$/,
];

export const isolatedJourneys = [
  /direct Chat send: the turn reaches the recipient exactly once and the reply shows in a second viewer$/,
  /remote restart after the core accepted recovers via operation\.show with no second wake$/,
  /files attached in Chat reach a second paired device, preview and download exactly, and survive reload$/,
  /a structured share link renders admitted blocks and follows owner edits$/,
  /browser and CLI export the same two-writer discussion and Ask conversation$/,
];

export default class CoreGate implements Reporter {
  private suite?: Suite;

  onBegin(_config: unknown, suite: Suite) {
    this.suite = suite;
  }

  async onEnd(result: FullResult) {
    if (result.status !== 'passed') return;
    const tests = this.suite!.allTests();
    for (const selector of [...pageJourneys, ...isolatedJourneys]) {
      const matches = tests.filter((item) => selector.test(item.title));
      if (
        matches.length !== 1 ||
        matches[0]!.results.length !== 1 ||
        matches[0]!.results[0]!.status !== 'passed'
      ) {
        console.error('Expected exactly one passing core journey for', selector);
        return { status: 'failed' as const };
      }
    }
    // Check the budget after global teardown so a slow run cannot strand a world.
    if (result.duration > 270_000) {
      console.error(`Core journeys took ${result.duration} ms, over the 270000 ms budget`);
      return { status: 'failed' as const };
    }
  }
}
