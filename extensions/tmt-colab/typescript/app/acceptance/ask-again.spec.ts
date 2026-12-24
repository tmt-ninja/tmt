import { backToComments, discussionThread } from '../test/comments-region.js';
import { selectThread } from '../test/page-actions.js';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openChat, openPage, selectInRenderer } from './harness/ask.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
async function captures(page: Page, panel: Locator, surface: string, phase: string) {
  const directory = process.env.COLAB_2185_CAPTURE_DIR;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate(
        (value) => document.documentElement.setAttribute('data-theme', value),
        theme,
      );
      await expect(panel).toBeVisible();
      await page.screenshot({
        path: path.join(directory, `${surface}-${width}-${theme}-${phase}.png`),
      });
    }
}
for (const surface of ['chat', 'thread'])
  test(`${surface}: a pre-adoption network failure can ask only that recipient again on its durable original comment`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const alpha = await world.startAgent('again-alpha', { gated: true });
      const beta = await world.startAgent('again-beta', { gated: true });
      const created = createPage(
        world,
        'Ask one recipient again',
        '<p id="quote">One original comment, two recipients.</p><p id="sibling">A separate discussion.</p>',
        alpha.pane,
      );
      const browser = await pairBrowser(world, 'again-author', { talk: true });
      const page = await openPage(door, browser, created);
      let siblingThread: string | null = null;
      if (surface === 'chat') await openChat(page);
      else {
        await selectInRenderer(page, '#sibling');
        await page.getByTestId('selection-ask').click();
        const siblingDraft = page
          .getByRole('dialog', { name: 'Annotate selection' })
          .getByRole('combobox', { name: 'Message', exact: true });
        await siblingDraft.fill('A separate discussion.');
        await siblingDraft.press('Enter');
        const sibling = discussionThread(page);
        await expect(sibling.getByTestId('comment-entry')).toContainText('A separate discussion.');
        siblingThread = await sibling.getAttribute('data-thread-id');
        await backToComments(page).click();
        await selectInRenderer(page, '#quote');
        await page.getByTestId('selection-ask').click();
      }
      const composer =
        surface === 'chat'
          ? page.getByTestId('chat-panel')
          : page.getByRole('dialog', { name: 'Annotate selection' });
      const input = composer.getByRole('combobox', { name: 'Message', exact: true });
      await expect(input).toBeVisible();
      await expect(composer.locator('.annotation-hint[role="status"]')).not.toContainText(
        'Checking',
      );
      const body = `@${alpha.name} @${beta.name} Explain the original comment.\n  Keep these bytes.  `;
      // Discussion uses soft tags with a literal @. Chat uses the avatar chip instead.
      const shown =
        surface === 'thread'
          ? body
          : body.replace(`@${alpha.name} @${beta.name}`, `${alpha.name} ${beta.name}`);
      await input.fill(body);
      await expect(composer.locator('.annotation-hint[role="status"]')).toContainText(
        `Send to ${alpha.name}, ${beta.name} · Enter to send`,
      );
      // Lose one ordinary context GET before adoption; no signed Remote outcome,
      // object append, directory response or dispatch is fabricated.
      let failures = 0;
      await page.route('**/api/session', async (route) => {
        if (route.request().method() === 'GET' && failures === 0) {
          failures++;
          await route.abort('failed');
        } else await route.continue();
      });
      const probe = await page.context().newCDPSession(page);
      const repeat = test.info().repeatEachIndex;
      const base = Date.now();
      const log=(...event:unknown[])=>console.log('P17',surface,repeat,Date.now()-base,...event);
      await probe.send('Network.enable');
      const tracked = new Map<string,number>();
      let sequence=0;
      probe.on('Network.requestWillBeSent',({requestId,request,initiator})=>{
        const path=new URL(request.url).pathname;
        if(path.endsWith('/append')&&request.postData){
          try {
            const op=JSON.parse(request.postData).operation;
            if(['agents.list','dispatch.create','session.open'].includes(op)){
              tracked.set(requestId,++sequence);
              log('append',sequence,op);
            }
          } catch {}
        }
        if(!path.endsWith('/api/session')&&!path.endsWith('/sdk/mount'))return;
        tracked.set(requestId,++sequence);
        let at=initiator.stack;
        const frames:string[]=[];
        while(at&&frames.length<22){
          for(const f of at.callFrames)frames.push(f.functionName+'@'+f.lineNumber+':'+f.columnNumber);
          at=at.parent;
        }
        log('request',sequence,request.method,path.endsWith('/api/session')?'session':'mount',frames.join(','));
      });
      probe.on('Network.loadingFailed',e=>{if(tracked.has(e.requestId))log('failed',tracked.get(e.requestId),e.errorText)});
      probe.on('Network.loadingFinished',e=>{if(tracked.has(e.requestId))log('finished',tracked.get(e.requestId))});
      page.on('console',message=>{if(message.text().startsWith('S17 '))log(message.text())});
      await page.evaluate(()=>{
        let last='';
        const report=()=>{
          const dialog=document.querySelector('.annotation-new:not([hidden])');
          const field=dialog?.querySelector('[role=combobox]');
          const state=JSON.stringify({dialog:!!dialog,editable:field?.getAttribute('contenteditable'),popup:field?.getAttribute('aria-expanded'),busy:field?.getAttribute('aria-busy'),chars:field?.textContent?.length,echo:document.querySelectorAll('[data-testid=comment-echo]').length,comment:document.querySelectorAll('[data-testid=comment-entry]').length,failure:document.querySelectorAll('[data-testid=recipient-failure]').length,alert:!!dialog?.querySelector('[role=alert]'),unsent:!!dialog?.querySelector('[data-unsent]')});
          if(state!==last)console.log('S17 '+(last=state));
        };
        report();
        new MutationObserver(report).observe(document.body,{attributes:true,subtree:true,childList:true});
        document.addEventListener('keydown',e=>{if(e.key==='Enter')console.log('S17 Enter '+e.isTrusted+' '+e.isComposing+' '+(e.target as HTMLElement)?.getAttribute('role'))},true);
      });
      await input.press('Enter');
      log('pressed');
      const panel = surface === 'chat' ? composer : discussionThread(page);
      try {
        if (surface === 'thread') await expect(composer).toHaveCount(0);
      } finally {
        log('end', failures,alpha.received().length,beta.received().length);
      }
      await expect(panel.getByTestId('recipient-failure')).toContainText(
        `${alpha.name} · Not delivered`,
      );
      const again = panel.getByRole('button', {
        name: surface === 'chat' ? 'Retry' : 'Ask again',
        exact: true,
      });
      await expect(again).toBeEnabled();
      await until(() => beta.received().length === 1, 'the accepted sibling delivery');
      expect(alpha.received()).toHaveLength(0);
      expect(failures).toBe(1);
      const comment = panel.getByTestId('comment-entry');
      await expect(comment).toHaveCount(1);
      const messageId = await comment.getAttribute('data-message-id');
      const threadId = await (
        surface === 'chat' ? panel.locator('[data-thread-id]').first() : panel
      ).getAttribute('data-thread-id');
      await expect(comment.locator('.comment-body')).toHaveText(shown, { useInnerText: true });
      const siblingOperation = await panel
        .getByTestId('ask-entry')
        .getAttribute('data-operation-id');
      if (surface === 'thread') {
        await expect(comment.locator('.comment-body .agent-chip[data-variant="chip"]')).toHaveText([
          `@${alpha.name}`,
          `@${beta.name}`,
        ]);
        await backToComments(page).click();
        await expect(panel).toHaveCount(0);
        await selectThread(page, threadId);
        await expect(panel.getByTestId('recipient-failure')).toContainText(
          `${alpha.name} · Not delivered`,
        );
      }
      await captures(page, panel, surface, 'failure');
      const previousRow = surface === 'thread' ? await again.elementHandle() : undefined;
      if (surface === 'thread') world.armNextBarrier('after');
      await again.click();
      if (surface === 'thread') {
        try {
          await world.barrierEntered();
          await backToComments(page).click();
          await selectThread(page, siblingThread);
          await expect(discussionThread(page)).toHaveAttribute('data-thread-id', siblingThread!);
          expect(await previousRow!.evaluate((button) => button.isConnected)).toBe(false);
          await expect(discussionThread(page).getByTestId('recipient-failure')).toHaveCount(0);
          await backToComments(page).click();
          await selectThread(page, threadId);
          await expect(again).toBeDisabled();
        } finally {
          world.releaseBarrier();
        }
      }
      try {
        await until(
          () => alpha.received().length === 1,
          'one fresh delivery to the unsent recipient',
        );
      } catch (error) {
        // #3869: Ask again stops without an error when its binding is replaced or the composer
        // is blocked mid-send. Name the state the action was left in (counts and flags only, no
        // authored text) in the failure itself: hosted reports keep the log line, not attachments.
        let state = 'unavailable';
        try {
          state = JSON.stringify({
            action: await again.evaluateAll((nodes) =>
              nodes.map((node) => ({
                busy: node.getAttribute('aria-busy') === 'true',
                disabled: (node as HTMLButtonElement).disabled,
              })),
            ),
            alerts: await panel.getByRole('alert').count(),
            entries: await panel.getByTestId('ask-entry').count(),
            sessionFailures: failures,
            dispatches: world.coreCalls().filter((call) => call.operation === 'dispatch.create')
              .length,
          });
        } catch {
          // A missing diagnostic never replaces the original failure.
        }
        throw new Error(`${(error as Error).message} · Ask again state ${state}`, { cause: error });
      }
      await expect(again).toHaveCount(0);
      await expect(panel.getByTestId('recipient-failure')).toHaveCount(0);
      await expect(panel.getByTestId('ask-entry')).toHaveCount(2);
      const operations = await panel
        .getByTestId('ask-entry')
        .evaluateAll((nodes) => nodes.map((node) => (node as HTMLElement).dataset.operationId));
      expect(new Set(operations).size).toBe(2);
      expect(operations).toContain(siblingOperation);
      await expect(comment).toHaveCount(1);
      await expect(comment).toHaveAttribute('data-message-id', messageId!);
      await expect(comment.locator('.comment-body')).toHaveText(shown, { useInnerText: true });
      await expect(panel.locator('[data-ledger-state=accepted]')).toHaveCount(2);
      expect(beta.received()).toHaveLength(1);
      expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
        2,
      );
      expect(alpha.received()[0].message).toContain(body);
      const marker = await page.evaluate(async () => {
        const database = await new Promise<IDBDatabase>((resolve, reject) => {
          const request = indexedDB.open('tmt-colab', 1);
          request.onsuccess = () => resolve(request.result);
          request.onerror = () => reject(request.error);
        });
        try {
          return await new Promise<{ key: string; value: string }[]>((resolve, reject) => {
            const transaction = database.transaction('keys', 'readonly');
            const result: { key: string; value: string }[] = [];
            const cursor = transaction.objectStore('keys').openCursor();
            cursor.onsuccess = () => {
              if (!cursor.result) return;
              const key = String(cursor.result.key);
              if (key.startsWith('ask-recipient:'))
                result.push({ key, value: cursor.result.value });
              cursor.result.continue();
            };
            transaction.oncomplete = () => resolve(result);
            transaction.onabort = () => reject(transaction.error);
          });
        } finally {
          database.close();
        }
      });
      expect(marker).toHaveLength(1);
      expect(marker[0].key).toContain(`:${threadId}:${messageId}:`);
      expect(operations).toContain(marker[0].value);
      expect(marker[0].value).not.toBe(siblingOperation);
      await captures(page, panel, surface, 'after');
      if (process.env.COLAB_2185_CAPTURE_DIR)
        writeFileSync(
          path.join(process.env.COLAB_2185_CAPTURE_DIR, `${surface}-proof.json`),
          JSON.stringify(
            {
              pageId: created.pageId,
              threadId,
              messageId,
              marker,
              operations,
              failures,
              alpha: alpha.received(),
              beta: beta.received(),
              dispatches: world.coreCalls().filter((call) => call.operation === 'dispatch.create'),
            },
            null,
            2,
          ),
        );
      await page.reload();
      if (surface === 'chat') await openChat(page);
      const restored = surface === 'chat' ? page.getByTestId('chat-panel') : discussionThread(page);
      if (surface === 'thread') {
        // Reload keeps the saved thread's deep link, which reopens Comments on its own.
        expect(new URL(page.url()).hash).toBe(`#t=${threadId}`);
        await expect(restored).toHaveAttribute('data-thread-id', threadId!);
      }
      const restoredComment = restored.getByTestId('comment-entry');
      await expect(restoredComment).toHaveCount(1);
      await expect(restoredComment).toHaveAttribute('data-message-id', messageId!);
      await expect(restored.getByTestId('ask-entry')).toHaveCount(2);
      await expect(
        restored.getByRole('button', {
          name: surface === 'chat' ? 'Retry' : 'Ask again',
          exact: true,
        }),
      ).toHaveCount(0);
      expect(alpha.received()).toHaveLength(1);
      expect(beta.received()).toHaveLength(1);
      expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
        2,
      );
    });
  });
