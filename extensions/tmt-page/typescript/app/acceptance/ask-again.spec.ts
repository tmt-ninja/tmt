import { backToComments, discussionThread } from '../test/comments-region.js';
import { selectThread } from '../test/page-actions.js';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openChat, openPage, selectInRenderer } from './harness/ask.js';
import { until } from './harness/process.js';
import type { AcceptanceWorld } from './harness/world.js';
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
      // The colours of a theme arrive in transitions: a picture is of the theme when it stands.
      await page.evaluate(() =>
        Promise.all(
          document
            .getAnimations()
            .filter((animation) => animation instanceof CSSTransition)
            .map((animation) => animation.finished.catch(() => undefined)),
        ),
      );
      await page.screenshot({
        path: path.join(directory, `${surface}-${width}-${theme}-${phase}.png`),
      });
    }
}
/** One message to two agents: the first is not reached, the second is held on its way. */
async function sendPastOneFailure(world: AcceptanceWorld, surface: string) {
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
  await expect(composer.locator('.annotation-hint[role="status"]')).not.toContainText('Checking');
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
  // The page says so while the next recipient's delivery still goes on (#9680).
  world.armNextBarrier('before');
  await input.press('Enter');
  const panel = surface === 'chat' ? composer : discussionThread(page);
  await world.barrierEntered();
  if (surface === 'thread') await expect(composer).toHaveCount(0);
  await expect(panel.getByTestId('recipient-failure')).toContainText(
    `${alpha.name} · Not delivered`,
  );
  expect(beta.received()).toHaveLength(0);
  // On the message itself, never over the composer.
  await expect(
    panel.locator('[data-conversation-record]').getByTestId('recipient-failure'),
  ).toBeVisible();
  const again = panel.getByRole('button', { name: 'Retry', exact: true });
  const failed = () => failures;
  return { page, panel, alpha, beta, created, siblingThread, body, shown, again, failed };
}

for (const surface of ['chat', 'thread'])
  test(`${surface}: a pre-adoption network failure can ask only that recipient again on its durable original comment`, async () => {
    await withWorld(async (world) => {
      const { page, panel, alpha, beta, created, siblingThread, body, shown, again, failed } =
        await sendPastOneFailure(world, surface);
      try {
        await captures(page, panel, surface, 'sending');
      } finally {
        world.releaseBarrier();
      }
      await expect(again).toBeEnabled();
      await until(() => beta.received().length === 1, 'the accepted sibling delivery');
      expect(alpha.received()).toHaveLength(0);
      expect(failed()).toBe(1);
      const comment = panel.getByTestId('comment-entry');
      await expect(comment).toHaveCount(1);
      const messageId = await comment.getAttribute('data-message-id');
      // A device's Chat thread has its writer's id.
      const threadId = await (surface === 'chat'
        ? comment.getAttribute('data-writer')
        : panel.getAttribute('data-thread-id'));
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
            sessionFailures: failed(),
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
              failures: failed(),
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
          name: 'Retry',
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

for (const surface of ['chat', 'thread'])
  test(`${surface}: a retry while the next recipient is still held sends to each of them once`, async () => {
    await withWorld(async (world) => {
      const { page, panel, alpha, beta, again } = await sendPastOneFailure(world, surface);
      try {
        if (surface === 'chat') {
          // Only the agent that is still asked is announced as Sending.
          const sending = panel.getByTestId('chat-agent-placeholder');
          await expect(sending).toHaveCount(1);
          await expect(sending).toContainText(beta.name);
        }
        // The browser's signed requests go one after the other: this one waits for the held one.
        await again.click();
        await expect(again).toHaveAttribute('aria-busy', 'true');
        expect(beta.received()).toHaveLength(0);
      } finally {
        world.releaseBarrier();
      }
      await until(() => beta.received().length === 1, 'the held recipient');
      await until(() => alpha.received().length === 1, 'the retry after the held recipient');
      await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
      await expect(panel.getByTestId('ask-entry')).toHaveCount(2);
      await expect(panel.locator('[data-ledger-state=accepted]')).toHaveCount(2);
      await expect(panel.getByTestId('recipient-failure')).toHaveCount(0);
      await expect(again).toHaveCount(0);
      await page.reload();
      if (surface === 'chat') await openChat(page);
      await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
      await expect(panel.getByTestId('ask-entry')).toHaveCount(2);
      expect(alpha.received()).toHaveLength(1);
      expect(beta.received()).toHaveLength(1);
      expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
        2,
      );
    });
  });

import { run } from './harness/ask.js';
import type {WebSocketRoute} from '@playwright/test';
for(const surface of ['chat','thread'])for(const reload of [false,true])
test('QA435 '+surface+' reload='+reload,async()=>{
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const agent=await world.startAgent('interrupted-agent');
  const created=createPage(world,'Recovery','<p id="quote">Keep the original comment</p>',agent.pane);
  const browser=await pairBrowser(world,'interrupted-author',{talk:true});
  let armed=false,down=false,lost=0;
  const lines:WebSocketRoute[]=[];
  await browser.context.routeWebSocket(/\/sync/,ws=>{
   if(down)return void ws.close({code:1001});
   lines.push(ws);
   const server=ws.connectToServer();
   ws.onMessage(m=>{
    if(armed&&JSON.parse(String(m)).type==='append'){
     armed=false;down=true;lost++;
     for(const line of lines)void line.close({code:1001}).catch(()=>{});
     return;
    }
    server.send(m);
   });
   server.onMessage(m=>ws.send(m));
  });
  const page=await openPage(door,browser,created);
  const chat=surface==='chat',words='One original only';
  const stored=()=>JSON.parse(run(world,world.binaries.colab,['threads',created.pageId,'--json'])).threads.flatMap((t:any)=>t.comments).filter((c:any)=>c.body?.includes(words));
  const shot=async(stage:string)=>{
   console.log('QA435',surface,reload,stage,lost,agent.received().length,stored().length,(await page.locator('body').innerText()).slice(-300));
   await page.screenshot({path:process.env.CAP_DIR+'/'+surface+'-'+reload+'-'+test.info().repeatEachIndex+'-'+stage+'.png'});
  };
  world.onFailure(async()=>shot('failure'));
  if(chat)await openChat(page);
  else{await selectInRenderer(page,'#quote');await page.getByTestId('selection-ask').click()}
  const panel=chat?page.getByTestId('chat-panel'):discussionThread(page);
  const composer=chat?panel:page.getByRole('dialog',{name:'Annotate selection'});
  const field=composer.getByRole('combobox',{name:'Message',exact:true});
  await expect(field).toBeVisible();
  await expect(composer.locator('.annotation-hint[role="status"]')).not.toContainText('Checking');
  await field.fill('@'+agent.name+' '+words);
  await expect(composer.locator('.annotation-hint[role="status"]')).toContainText('Send to '+agent.name);
  let fail=true;
  await page.route('**/api/session',async route=>{
   if(fail&&route.request().method()==='GET'){fail=false;await route.abort('failed')}
   else await route.continue();
  });
  await field.press('Enter');
  const again=panel.getByRole('button',{name:/^(Retry|Ask again)$/});
  await expect(panel.getByTestId('recipient-failure')).toContainText('Not delivered',{timeout:25000});
  await expect(again).toBeEnabled();
  expect(agent.received()).toHaveLength(0);
  const original=await panel.getByTestId('comment-entry').getAttribute('data-message-id');
  expect(original).toBeTruthy();
  const threadId=await panel.getAttribute('data-thread-id');
  const restore=async()=>{
   await page.reload();
   if(chat)await openChat(page);
   else if(!new URL(page.url()).hash.startsWith('#t='))await selectThread(page,threadId);
   await expect(panel.getByTestId('comment-entry')).toHaveAttribute('data-message-id',original!,{timeout:30000});
  };
  page.on('dialog',dialog=>void dialog.accept());
  armed=true;await again.click();
  await expect.poll(()=>down).toBe(true);
  await page.waitForTimeout(4000);
  down=false;
  if(reload)await restore();
  await expect(again).toBeEnabled({timeout:30000});
  await shot('before');
  await expect(panel).toContainText('Delivery unconfirmed');
  expect(agent.received()).toHaveLength(0);
  await again.click();
  await expect.poll(()=>agent.received().length,{timeout:25000}).toBe(1);
  expect(agent.received()[0].message).toContain(words);
  await expect(again).toHaveCount(0);
  await restore();
  await expect(again).toHaveCount(0);
  await shot('reloaded');
  expect(agent.received()).toHaveLength(1);
  expect(stored()).toHaveLength(1);
  expect(lost).toBe(1);
 });
});
