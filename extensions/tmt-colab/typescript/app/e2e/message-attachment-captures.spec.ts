import { expect, test } from '@playwright/test';
import { resetAskPage, runAsk } from './ask-fixture.js';
import { openChat, attach, send } from '../test/attachment-page.js';
const captures = process.env.COLAB_2554_CAPTURE_DIR;
for (const width of [1440, 390])
  for (const scheme of ['light', 'dark'] as const)
    test(`real page message attachment alignment ${width} ${scheme}`, async ({ page }) => {
      test.skip(!captures, 'Set COLAB_2554_CAPTURE_DIR to save real-page review captures.');
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme });
      const raster = Buffer.from(
        await page.evaluate(() => {
          const canvas = document.createElement('canvas');
          canvas.width = 600;
          canvas.height = 360;
          const ctx = canvas.getContext('2d')!;
          const gradient = ctx.createLinearGradient(0, 0, 600, 360);
          gradient.addColorStop(0, '#4387a7');
          gradient.addColorStop(1, '#a3be8c');
          ctx.fillStyle = gradient;
          ctx.fillRect(0, 0, 600, 360);
          ctx.fillStyle = '#ffffff';
          ctx.font = '40px sans-serif';
          ctx.fillText('Image attachment', 32, 80);
          ctx.fillRect(32, 112, 180, 4);
          return canvas.toDataURL('image/png').split(',')[1];
        }),
        'base64',
      );
      async function mountAttachments() {
        await resetAskPage(page);
        await runAsk(page, 'mount', { attachments: true });
        await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      }
      for (const count of [1, 2, 6, 7]) {
        await mountAttachments();
        const { panel, input } = await openChat(page);
        await input.fill('Images and files stay aligned with this message.');
        await attach(page, [
          ...Array.from({ length: count }, (_, index) => ({
            name: `image-${index + 1}.png`,
            mimeType: 'image/png',
            buffer: raster,
          })),
          {
            name: 'review-notes-with-a-long-filename.txt',
            mimeType: 'text/plain',
            buffer: Buffer.from('Review notes'),
          },
        ]);
        await send(page).click();
        await expect(panel.locator('.attachment-thumbnail img')).toHaveCount(count > 6 ? 5 : count);
        const geometry = await panel.locator('.message-attachments').evaluate((node) => {
          const body = node
            .closest('.tmt-chat-bubble-body')!
            .querySelector('.comment-body')!
            .getBoundingClientRect();
          const thumbnail = node.querySelector('.attachment-thumbnail')!.getBoundingClientRect();
          const card = node.querySelector('.message-file')!.getBoundingClientRect();
          return {
            thumbnail: Math.abs(thumbnail.left - body.left),
            card: Math.abs(card.left - body.left),
            available: node.getBoundingClientRect().width,
            width: thumbnail.width,
            height: thumbnail.height,
          };
        });
        expect(geometry.thumbnail).toBeLessThanOrEqual(1);
        expect(geometry.card).toBeLessThanOrEqual(1);
        // #5955 gives one image a contained 16:10 frame. Multiple images
        // share the same available width across two 4:3 columns and a 6px gap.
        const grid = Math.min(geometry.available, 320);
        const tile = count === 1 ? grid : (grid - 6) / 2;
        expect(tile).toBeGreaterThan(0);
        expect(Math.abs(geometry.width - tile)).toBeLessThanOrEqual(1);
        expect(
          Math.abs(geometry.height - tile * (count === 1 ? 10 / 16 : 3 / 4)),
        ).toBeLessThanOrEqual(1);
        await expect(panel.locator('.attachment-thumbnail img').first()).toHaveCSS(
          'object-fit',
          count === 1 ? 'contain' : 'cover',
        );
        await page.screenshot({
          path: `${captures}/2554-chat-${count}-mixed-alignment-${width}-${scheme}.png`,
        });
        if (count === 7) {
          await panel.getByRole('button', { name: 'Show 2 more images' }).click();
          await expect(page.locator('.tmt-block-image-viewer img')).toBeVisible();
          await page.screenshot({ path: `${captures}/2554-chat-viewer-${width}-${scheme}.png` });
          await page.keyboard.press('Escape');
          await expect(panel.getByRole('button', { name: 'Show 2 more images' })).toBeFocused();
        }
      }
      await mountAttachments();
      const quote = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
      await quote.evaluate((node) => {
        const selection = getSelection()!;
        const range = document.createRange();
        range.selectNodeContents(node);
        selection.removeAllRanges();
        selection.addRange(range);
      });
      await page.getByTestId('selection-ask').click();
      await page
        .getByRole('combobox', { name: 'Message', exact: true })
        .fill('The thread grid starts at the message edge.');
      await attach(
        page,
        Array.from({ length: 7 }, (_, index) => ({
          name: `image-${index + 1}.png`,
          mimeType: 'image/png',
          buffer: raster,
        })),
      );
      const pending = page.locator('.comment-thread .attachment-pending-row');
      await expect(pending).toHaveCSS('overflow-y', 'auto');
      await expect
        .poll(async () => {
          const action = await send(page).boundingBox();
          return !!action && action.y >= 0 && action.y + action.height <= 900;
        })
        .toBe(true);
      await send(page).click();
      const thumbnails = page
        .locator('.comment-thread')
        .getByRole('button', { name: /^Preview image-\d+\.png$/ });
      await expect(thumbnails).toHaveCount(5);
      await expect(page.getByRole('button', { name: 'Show 2 more images' })).toHaveCount(1);
      // Preview bytes still read only when each grid tile enters the history viewport.
      for (const thumbnail of await thumbnails.all()) {
        await thumbnail.scrollIntoViewIfNeeded();
        await expect(thumbnail.locator('img')).toBeVisible();
      }
      await expect(page.locator('.attachment-thumbnail img')).toHaveCount(5);
      const boxes = await thumbnails.evaluateAll((nodes) =>
        nodes.map((node) => node.getBoundingClientRect().toJSON()),
      );
      expect(boxes[1].left - boxes[0].right).toBeCloseTo(6, 0);
      for (const [index, box] of boxes.entries()) {
        expect(Math.abs(box.left - boxes[index % 2].left)).toBeLessThanOrEqual(1);
        expect(Math.abs(box.top - boxes[index - (index % 2)].top)).toBeLessThanOrEqual(1);
        if (index >= 2) expect(box.top).toBeGreaterThan(boxes[index - 2].bottom);
        expect(Math.abs(box.width - boxes[0].width)).toBeLessThanOrEqual(1);
        expect(Math.abs((box.width * 3) / 4 - box.height)).toBeLessThanOrEqual(1);
        expect(box.width).toBeGreaterThan(0);
        expect(box.width).toBeLessThanOrEqual(157);
      }
      const alignment = await page
        .locator('.attachment-images')
        .evaluate((node) =>
          Math.abs(
            node.getBoundingClientRect().left -
              node
                .closest('.conversation-body')!
                .querySelector('.comment-body')!
                .getBoundingClientRect().left,
          ),
        );
      expect(alignment).toBeLessThanOrEqual(1);
      await page.screenshot({
        path: `${captures}/2554-thread-grid-alignment-${width}-${scheme}.png`,
      });
    });
