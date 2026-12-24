import { expect, test } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';

// #9184: a key measured every block of the page to place its comment controls again. After a change
// only what it can move is measured, and every control still stands where a whole placing puts it.
for (const direction of ['ltr', 'rtl'])
  test(`comment controls after a change stand as if all were placed (${direction})`, async ({
    page,
  }) => {
    await page.goto(fixturePage);
    const seen = await page.evaluate(async (direction) => {
      const path = '/src/frame-geometry.ts';
      const { placeStructuredComments } = (await import(
        path
      )) as typeof import('../src/frame-geometry.js');
      const measure = (count: number) => {
        const box = document.createElement('div');
        box.dir = direction;
        box.style.cssText = 'position:relative;inline-size:600px;font:16px/20px monospace';
        const names = Array.from({ length: count }, (_, at) => `b${at}`);
        // Short rows with comments close together, so that markers push each other and the actions
        // of the blocks above and below them; two of them inside a card.
        const noted = new Map(
          [3, 4, 5, 40, 41, 90].map((at) => [
            `b${at}`,
            [1, 2].map((n) => ({
              id: `c${at}-${n}`,
              ordinal: n,
              open: true,
              ...(at === 90 && { quote: { exact: 'quoted', prefix: '', suffix: '' } }),
            })),
          ]),
        );
        const text = new Map(names.map((id) => [id, id === 'b90' ? 'some quoted words' : id]));
        let card: HTMLElement | undefined;
        for (const [at, id] of names.entries()) {
          const row = document.createElement('div');
          row.dataset.blockId = id;
          row.style.cssText = `position:relative;margin-inline:${at === 40 ? 0 : 8}px`;
          const words = document.createElement('p');
          words.style.cssText = 'margin:0;min-block-size:20px';
          words.textContent = text.get(id)!;
          row.append(words);
          const lane = noted.get(id) && document.createElement('div');
          if (lane) {
            lane.className = 'structured-annotation-markers';
            for (const { id: comment } of noted.get(id)!) {
              const button = document.createElement('button');
              button.dataset.structuredMarker = comment;
              lane.append(button);
            }
            row.append(lane);
          }
          const action = document.createElement('span');
          action.className = 'structured-comment-action';
          row.append(action);
          (at === 40 || at === 41 ? (card ?? box) : box).append(row);
          if (at === 39) card = row;
        }
        document.body.append(box);
        const styles = () =>
          [...box.querySelectorAll<HTMLElement>('[style*="--colab-comment"]')].map(
            (node) =>
              `${node.closest<HTMLElement>('[data-block-id]')!.dataset.blockId} ${node.className || node.dataset.structuredMarker} ${node.style.cssText}`,
          );
        const place = (change?: Parameters<typeof placeStructuredComments>[3]) =>
          placeStructuredComments(box, noted, (id) => text.get(id), change);
        let moved = place();
        const wrong: string[] = [];
        let most = 0;
        const rect = Element.prototype.getBoundingClientRect;
        const change = (id: string, height: number, words = text.get(id)!) => {
          text.set(id, words);
          const node = box.querySelector<HTMLElement>(`[data-block-id="${id}"] > p`)!;
          node.textContent = words;
          node.style.blockSize = `${height}px`;
          let reads = 0;
          Element.prototype.getBoundingClientRect = function () {
            reads++;
            return rect.call(this);
          };
          moved = place({ blocks: new Set([id]), moved });
          Element.prototype.getBoundingClientRect = rect;
          most = Math.max(most, reads);
          const after = styles();
          moved = place();
          const whole = styles();
          for (const [at, line] of whole.entries())
            if (line !== after[at]) wrong.push(`${id} ${height}: ${after[at]} for ${line}`);
        };
        // Each block near a comment, and one far from all, grows, shrinks and grows again.
        for (const at of [0, 2, 3, 4, 5, 6, 7, 38, 39, 40, 41, 42, 60, 89, 90, 91])
          for (const height of [80, 20, 47]) change(`b${at}`, height);
        change('b90', 60, 'more words in a line of its own before the quoted ones, to wrap it');
        const apart = moved.size;
        box.remove();
        return { wrong, most, apart };
      };
      return [measure(100), measure(1000)];
    }, direction);
    for (const { wrong, apart } of seen) {
      expect(wrong).toEqual([]);
      expect(apart, 'actions that make room for a marker').toBeGreaterThan(0);
    }
    expect(seen[1]!.most, 'blocks measured on a page ten times as long').toBe(seen[0]!.most);
  });
