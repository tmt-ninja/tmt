import { openDrawer } from '../test/page-actions.js';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  expect,
  test,
  type BrowserContext,
  type Locator,
  type WebSocketRoute,
} from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  composeChat,
  createPage,
  recordedAttachments,
  expectAsks,
  freePort,
  openChat,
  openPage,
  run,
} from './harness/ask.js';
import { deliveryDiagnostic, deliveryStatus } from './harness/delivery-diagnostic.js';
import type { AcceptanceWorld, Agent } from './harness/world.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);
const sha = (value: Buffer) => createHash('sha256').update(value).digest('hex');
const notes = Buffer.from(Uint8Array.from({ length: 40 * 1024 }, (_, i) => (i * 131 + 5) & 0xff));

test('finished native uploads leave room for forty attach and detach cycles', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    await startDoor(world, await freePort());
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId } = colab([
      'create',
      '--structured',
      '--title',
      'Private attachment staging pool',
      '--no-open',
    ]);
    const file = path.join(world.root, 'staging.png');
    fs.writeFileSync(file, PNG);
    for (let index = 0; index < 40; index++) {
      const { attachment, slot } = colab(['attachment', 'attach', pageId, file]);
      expect(attachment.plaintextBytes).toBe(PNG.length);
      if (index === 0) {
        expect(colab(['attachment', 'cancel', slot])).toEqual({
          slot,
          status: 'alreadyPublished',
        });
      }
      colab(['block', 'detach', pageId, attachment.attachmentId]);
    }
    expect(colab(['attachment', 'pending'])).toEqual({
      counts: { limit: 16, unsealed: 0, sealed: 0, pendingRepairs: 0 },
      slots: [],
    });
    const { attachment } = colab(['attachment', 'attach', pageId, file]);
    expect(attachment.plaintextBytes).toBe(PNG.length);
  });
});

test('PDF and UTF-8 attachments earn byte-derived CLI extensions despite misleading labels', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('typed-files-agent');
    const author = await pairBrowser(world, 'typed-files-author', { talk: true });
    const created = createPage(world, 'Typed files', '<h1>Typed files</h1>');
    const page = await openPage(door, author, created);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-typed-files-'));
    const files = [
      {
        name: 'paper.png',
        declared: 'image/png',
        bytes: Buffer.from('%PDF-1.7\nPDF fixture\n'),
        type: 'application/pdf',
        ext: 'pdf',
      },
      {
        name: 'notes.pdf',
        declared: 'application/pdf',
        bytes: Buffer.from('UTF-8 fixture: \u03bb \u{1f642}\ttext\r\n'),
        type: 'text/plain',
        ext: 'txt',
      },
    ];
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const read = (id: string, file: (typeof files)[number]) => {
      const result = colab(['attachment', 'read', created.pageId, id, '--output', out]);
      expect(path.basename(result.path)).toBe(`attachment.${file.ext}`);
      expect(fs.readFileSync(result.path).equals(file.bytes)).toBe(true);
      const manifest = JSON.parse(
        fs.readFileSync(path.join(result.directory, 'manifest.json'), 'utf8'),
      );
      expect(manifest.file.mediaType).toBe(file.type);
    };
    try {
      await composeChat(page, agent, 'Read these typed files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      for (const file of files)
        await give(compose, 'drop', file.name, file.declared, file.bytes.toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      await expect(panel.getByTestId('attachment-chip').locator('img')).toHaveCount(0);
      await sendFilePair(panel, agent, world);
      await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(panel.getByTestId('ask-state')).toHaveCount(0);
      const view = colab(['threads', created.pageId]);
      const listed = view.threads.flatMap(
        (thread: {
          comments: { attachments?: { id: string; name: string; mediaType: string }[] }[];
        }) => thread.comments.flatMap((comment) => comment.attachments ?? []),
      );
      for (const file of files) {
        const stored = listed.find((item: { name: string }) => item.name === file.name);
        expect(stored.mediaType).toBe(file.type);
        read(stored.id, file);
        // Native sealing makes the same decision even when the filename suggests another type.
        const input = path.join(out, file.name);
        fs.writeFileSync(input, file.bytes);
        const attached = colab(['attachment', 'attach', created.pageId, input]);
        expect(attached.attachment.mediaType).toBe(file.type);
        read(attached.attachment.attachmentId, file);
      }
    } finally {
      await page.close();
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

/** Whether this frame is the one at which the line is lost; it never arrives. */
type Cuts = (frame: { type: string; request?: { method?: string } }) => boolean;
const CUTS = {
  'at the press': () => true,
  'as the first file begins': ({ type, request }) =>
    type === 'object' && request?.method === 'begin',
  'as a file is finished': ({ type, request }) => type === 'object' && request?.method === 'commit',
  'as the message is recorded': ({ type }) => type === 'append',
} satisfies Record<string, Cuts>;

/** Loses the page's line once, at the first frame after `arm` that `cuts` names. */
async function losing(context: BrowserContext, cuts: Cuts) {
  const lines = new Set<WebSocketRoute>();
  let armed = false;
  let lost = 0;
  await context.routeWebSocket(/\/sync/, (tab) => {
    const server = tab.connectToServer();
    lines.add(tab);
    tab.onMessage((message) => {
      if (!armed || !cuts(JSON.parse(String(message)))) return server.send(message);
      armed = false;
      lost++;
      for (const line of lines) void line.close({ code: 1011 });
    });
    tab.onClose((code, reason) => {
      lines.delete(tab);
      void server.close({ code, reason });
    });
    server.onClose((code, reason) => {
      lines.delete(tab);
      void tab.close({ code, reason });
    });
  });
  return { arm: () => void (armed = true), lost: () => lost };
}

for (const [when, cuts] of Object.entries(CUTS))
  test(`one Send brings a Chat message and its files to the agent once, the line lost ${when} (#7613)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('cut-files-agent');
      const author = await pairBrowser(world, 'cut-files-author', { talk: true });
      const line = await losing(author.context, cuts);
      const created = createPage(world, 'Cut files', '<h1>Cut files</h1>');
      const page = await openPage(door, author, created);
      await composeChat(page, agent, 'Read both files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      for (const name of ['one.txt', 'two.txt'])
        await give(compose, 'drop', name, 'text/plain', Buffer.from(name).toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      line.arm();
      await sendFilePair(panel, agent, world);
      expect(line.lost()).toBe(1);
      await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
      await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
      await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
      expect(agent.received()).toHaveLength(1);
    });
  });

test('one Send brings a Chat message without files to the agent once, the line lost as it is recorded (#7613)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('cut-text-agent');
    const author = await pairBrowser(world, 'cut-text-author', { talk: true });
    const line = await losing(author.context, CUTS['as the message is recorded']);
    const page = await openPage(door, author, createPage(world, 'Cut text', '<h1>Cut text</h1>'));
    await composeChat(page, agent, 'Only words');
    const panel = page.getByTestId('chat-panel');
    await expectAsks(panel, agent.name);
    line.arm();
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    await until(() => agent.received().length === 1, 'the message reached the agent');
    expect(line.lost()).toBe(1);
    await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
    await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
    await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
    expect(agent.received()).toHaveLength(1);
  });
});

test('one Send records an answer with its file once, the line lost as the file begins (#7613)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('cut-answer-agent');
    const author = await pairBrowser(world, 'cut-answer-author', { talk: true });
    const line = await losing(author.context, CUTS['as the first file begins']);
    const question = '10000000-0000-4000-8000-000000007613';
    const created = createPage(
      world,
      'Cut answer',
      `<h1>Cut answer</h1><tmt-question data-id="${question}" data-kind="short"><p data-question>Which file?</p></tmt-question>`,
      agent.pane,
      [{ id: question }],
    );
    const page = await openPage(door, author, created);
    const group = page.locator('[data-question-group]');
    await group.getByLabel('Your answer', { exact: true }).fill('This one');
    await group
      .getByTestId('attachment-input')
      .setInputFiles([{ name: 'one.txt', mimeType: 'text/plain', buffer: Buffer.from('one') }]);
    await expect(group.getByTestId('attachment-chip')).toHaveCount(1);
    line.arm();
    await group.getByRole('button', { name: /^Send answer/ }).click();
    await until(() => agent.received().length === 1, 'the answer reached the agent');
    expect(line.lost()).toBe(1);
    const { threads } = JSON.parse(
      run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
    ) as { threads: { comments: { attachments?: { name: string }[] }[] }[] };
    const comments = threads.flatMap((thread) => thread.comments);
    expect(comments.map(({ attachments }) => attachments?.map(({ name }) => name))).toEqual([
      ['one.txt'],
    ]);
    expect(agent.received()).toHaveLength(1);
  });
});

/** A real DragEvent / ClipboardEvent carrying one File, as the browser delivers a drop or a paste. */
async function give(
  target: Locator,
  kind: 'drop' | 'paste',
  name: string,
  type: string,
  b64: string,
) {
  await target.evaluate(
    (node, [eventKind, fileName, mediaType, data]) => {
      const bytes = Uint8Array.from(atob(data), (c) => c.charCodeAt(0));
      const transfer = new DataTransfer();
      transfer.items.add(new File([bytes], fileName, { type: mediaType }));
      const init = { bubbles: true, cancelable: true };
      node.dispatchEvent(
        eventKind === 'drop'
          ? new DragEvent('drop', { ...init, dataTransfer: transfer })
          : new ClipboardEvent('paste', { ...init, clipboardData: transfer }),
      );
    },
    [kind, name, type, b64] as const,
  );
}

async function sendFilePair(panel: Locator, agent: Agent, world: AcceptanceWorld) {
  const started = Date.now();
  const marks: {
    event: 'send_clicked' | 'attachments_recorded' | 'agent_received';
    atMs: number;
  }[] = [];
  try {
    await expectAsks(panel, agent.name);
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    marks.push({ event: 'send_clicked', atMs: Date.now() });
    await expect(recordedAttachments(panel)).toHaveCount(2, { timeout: 30_000 });
    marks.push({ event: 'attachments_recorded', atMs: Date.now() });
    await until(() => agent.received().length === 1, 'the turn reached the agent');
    marks.push({ event: 'agent_received', atMs: Date.now() });
  } catch (error) {
    try {
      const status = await panel.evaluateAll(deliveryStatus);
      const diagnostic = deliveryDiagnostic(
        started,
        Date.now(),
        world.coreCalls(),
        status,
        marks,
        agent.received().length,
      );
      const body = JSON.stringify(diagnostic);
      console.log(`colab-agent-delivery ${body}`);
      await test.info().attach('colab-agent-delivery', { body, contentType: 'application/json' });
    } catch {
      // Missing evidence must not replace the test failure.
    }
    throw error;
  }
}

// #2464: a person drops one file and pastes one image into a Chat message for an agent; the
// agent's received request lists both, and one documented command writes byte-identical files.
test('an agent sees the files of a Chat message in its request and reads them by the listed IDs', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('files-agent', { gated: true });
    // This plain recipient has no managed provider activity hooks. Pin the actual
    // Core telemetry rather than assuming Remote omits the optional field.
    const inventory = await world.tmt(['ls', '--json']);
    expect(inventory.code).toBe(0);
    expect(inventory.json?.identities).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          id: agent.id,
          session: expect.objectContaining({
            activity: expect.objectContaining({ state: 'unknown', sinceMs: null }),
          }),
        }),
      ]),
    );
    const author = await pairBrowser(world, 'files-author', { talk: true });
    const created = createPage(world, 'Agent files', '<h1>Agent files</h1>');
    const page = await openPage(door, author, created);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-agent-files-'));
    try {
      const composed = await composeChat(page, agent, 'Summarize these files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      await give(compose, 'drop', 'notes "v2".txt', 'text/plain', notes.toString('base64'));
      await give(compose, 'paste', 'dot.png', 'image/png', PNG.toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      await sendFilePair(panel, agent, world);
      const request = composed.delivered();

      // The request lists both files by metadata only, in order, saying they came with this Chat
      // comment, with the quoted name and the one command.
      const lines = request.split('\n');
      const start = lines.indexOf('Attachments sent with this comment in the page chat:');
      expect(start).toBeGreaterThan(0);
      const listed = lines.slice(start + 1, start + 3);
      expect(listed[0]).toMatch(
        /^- &#91;1 of 2\] [0-9a-f]{8} "notes \\"v2\\"\.txt" \(application\/octet-stream, 40960 bytes\)$/,
      );
      expect(listed[1]).toMatch(
        /^- &#91;2 of 2\] [0-9a-f]{8} "dot\.png" \(image\/png, \d+ bytes\)$/,
      );
      expect(lines[start + 3]).toBe(`Read one: tmt page attachment read ${created.pageId} &lt;id>`);
      expect(request).not.toContain(notes.toString('latin1').slice(0, 64));

      const colab = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<
          string,
          unknown
        >;
      const shortIds = listed.map((line) => line.split(' ')[4]);
      const read = (id: string) => {
        const result = colab(['attachment', 'read', created.pageId, id, '--output', out]);
        return fs.readFileSync(result.path as string);
      };
      expect(sha(read(shortIds[0]))).toBe(sha(notes));
      expect(sha(read(shortIds[1]))).toBe(sha(PNG));

      // `threads` finds the same files, with their full IDs, for an older message.
      const view = colab(['threads', created.pageId]) as unknown as {
        threads: { comments: { attachments?: { id: string; name: string }[] }[] }[];
      };
      const files = view.threads.flatMap((t) => t.comments.flatMap((c) => c.attachments ?? []));
      expect(files.map((file) => file.name).sort()).toEqual(['dot.png', 'notes "v2".txt']);
      expect(
        files.every((file) => file.id.startsWith(shortIds[0]) || file.id.startsWith(shortIds[1])),
      ).toBe(true);
      const dot = files.find((file) => file.name === 'dot.png')!;
      expect(sha(read(dot.id))).toBe(sha(PNG));

      // Receiving the request precedes the reply. Settle the verified Ask before either
      // snapshot so a late reply cannot make the two conversation exports disagree.
      const requestId = agent.received()[0].requestId as string;
      const exchange = panel.getByTestId('ask-entry');
      await expect(exchange).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(exchange.getByTestId('ask-state')).toHaveCount(0);
      await expect(panel.getByTestId('chat-agent-placeholder').getByRole('status')).toHaveText(
        'Delivered',
      );
      fs.writeFileSync(`${agent.gate}/${requestId}.release`, '');
      const reply = `ask-reply:${sha(Buffer.from(request)).slice(0, 16)}`;
      await expect(exchange.getByTestId('ask-reply')).toHaveText(reply);
      await expect(exchange).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(exchange.getByTestId('ask-state')).toHaveCount(0);

      // Both snapshots must observe the same settled revision, not just matching file names.
      const revision = () => colab(['read', created.pageId]).revision;
      const settledRevision = revision();
      expect(settledRevision).toMatch(/^v1:/);
      const exported = colab(['export', created.pageId, '--dir', out]);
      await openDrawer(page, 'Export page');
      const exportPanel = page.getByRole('region', { name: 'Export page' });
      await expect(exportPanel.getByRole('button', { name: 'Download page.html' })).toBeEnabled();
      for (const name of ['conversations.json', 'conversations.md']) {
        const pending = page.waitForEvent('download');
        await exportPanel.getByRole('button', { name: new RegExp(`Download ${name}`) }).click();
        const saved = await pending;
        const native = fs.readFileSync(path.join(exported.directory as string, name));
        const browser = fs.readFileSync((await saved.path())!);
        if (name === 'conversations.json')
          for (const bytes of [native, browser]) {
            const conversation = JSON.parse(bytes.toString('utf8')) as {
              asks: { state: string; requestId: string; reply: { body: string } | null }[];
            };
            expect(conversation.asks).toHaveLength(1);
            expect(conversation.asks[0]).toMatchObject({
              state: 'accepted',
              requestId,
              reply: { body: reply },
            });
          }
        expect(browser.equals(native), name).toBe(true);
      }
      expect(revision()).toBe(settledRevision);
      expect(
        fs.readFileSync(path.join(exported.directory as string, 'conversations.md'), 'utf8'),
      ).toContain('- Attachment: ');
      await page
        .locator('.tmt-ui-drawer[data-panel="export"] .tmt-ui-drawer-header button')
        .click();

      // Unknown, too short and malformed IDs are refused without writing anything.
      expect(() => read('ffffffff')).toThrow(/COLAB_STATE_MISSING/);
      expect(() => read(shortIds[0].slice(0, 7))).toThrow(/COLAB_INPUT_INVALID/);
      expect(() => read('zzzzzzzz')).toThrow(/COLAB_INPUT_INVALID/);

      // A delivered message with attachments has no admitted message action.
      await openChat(page);
      const entry = panel.getByTestId('comment-entry').first();
      await entry.hover();
      await expect(entry.getByRole('button', { name: 'Message actions', exact: true })).toHaveCount(
        0,
      );
      await expect(entry.getByTestId('message-attachment').first()).toBeVisible();
      expect(revision()).toBe(settledRevision);
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

for(const scenario of ['silent chat commit','silent answer commit','silent chat append','silent answer append','long chat part'])
test('QA433 '+scenario,async()=>{
 test.setTimeout(150000);
 await withWorld(async world=>{
 const door=await startDoor(world,await freePort());
 const agent=await world.startAgent('qa433-agent');
 const author=await pairBrowser(world,'qa433-person',{talk:true});
 const answer=scenario.includes('answer'),plain=scenario.endsWith('append'),long=scenario.startsWith('long');
 let armed=false,cut=0,replies=0,opens=0,recovered=0;
 await author.context.routeWebSocket(/\/sync/,tab=>{
  if(cut&&Date.now()-cut<(long?40000:process.env.SCENE==='release'?0:18000)){void tab.close({code:1011});return}
  if(cut)recovered++;
  opens++;
  const server=tab.connectToServer();
  let quiet=false;
  server.onMessage(m=>{if(quiet){replies++;return}tab.send(m)});
  tab.onMessage(m=>{
   if(quiet)return;
   const frame=JSON.parse(String(m));
   if(armed&&!cut&&(plain?frame.type==='append':frame.type==='object'&&(long?frame.request?.method==='part'&&frame.request.index>=3:frame.request?.method==='commit'))){
    cut=Date.now();quiet=true;
    console.log('QA433 cut',scenario,frame.type,frame.request?.method);
    if(long){void tab.close({code:1011});void server.close({code:1011});return}
   }
   server.send(m);
  });
  tab.onClose((code,reason)=>void server.close({code,reason}));
  server.onClose((code,reason)=>void tab.close({code,reason}));
 });
 const id='10000000-0000-4000-8000-000000007613';
 const created=answer?createPage(world,'Question','<h1>Question</h1><tmt-question data-id="'+id+'" data-kind="short"><p data-question>Which file?</p></tmt-question>',agent.pane,[{id,agent:agent.id}]):createPage(world,'Two files','<h1>Two files</h1>');
 const page=await openPage(door,author,created);
 const shot=async(tag:string)=>{console.log('QA433 observed',tag,scenario,cut?Date.now()-cut:0,opens,recovered,replies,agent.received().length,(await page.locator('body').innerText()).slice(-430));await page.screenshot({path:process.env.CAP_DIR+'/'+scenario+'-'+tag+'.png'})};
 world.onFailure(async()=>shot('failure'));
 const words='Check this draft';
 const panel=answer?page.locator('[data-question-group]'):page.getByTestId('chat-panel');
 const files=plain?[]:[{name:'large.txt',mimeType:'text/plain',buffer:Buffer.alloc(550000,65)},{name:'proof.txt',mimeType:'text/plain',buffer:Buffer.from('second')}];
 if(answer){
  await panel.getByLabel('Your answer',{exact:true}).fill(words);
  if(!plain)await panel.getByTestId('attachment-input').setInputFiles(files);
 }else{
  await composeChat(page,agent,words);
  for(const file of files)await give(panel.getByTestId('annotation-compose'),'drop',file.name,file.mimeType,file.buffer.toString('base64'));
  await expectAsks(panel,agent.name);
 }
 await expect(panel.getByTestId('attachment-chip')).toHaveCount(files.length);
 armed=true;
 await panel.getByRole('button',{name:answer?/^Send answer/:/^Send$/}).click();
 await expect.poll(()=>cut,{timeout:20000}).toBeGreaterThan(0);
 const cli=(args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
 const stored=()=>cli(['threads',created.pageId]).threads.flatMap((t:any)=>t.comments).filter((c:any)=>c.body?.includes(words));
 if(long){
   await expect(panel.locator('.comment-echo-failure')).toContainText('Not sent.',{timeout:39000});
   await shot('unsent');
   await expect(panel.getByTestId('comment-echo')).toContainText(words);
   await expect(panel.getByRole('button',{name:'Edit',exact:true})).toBeVisible();
   await expect.poll(()=>recovered,{timeout:45000}).toBeGreaterThan(0);
   expect(stored()).toHaveLength(0);expect(agent.received()).toHaveLength(0);
   await panel.getByRole('button',{name:'Retry',exact:true}).click();
 }else{
   await page.waitForTimeout(Math.max(0,16000-(Date.now()-cut)));
   await shot('silent');
   expect(replies).toBeGreaterThan(0);
   await expect(page.getByText(/This page stopped syncing/)).toHaveCount(0);
 }
 let manual=false;
 if(plain){
  await expect.poll(()=>recovered,{timeout:35000}).toBeGreaterThan(0);
  await page.waitForTimeout(Math.max(0,40000-(Date.now()-cut)));
  await shot('before-retry');
  const count=()=>console.log('QA433 durable',process.env.SCENE,scenario,Date.now()-cut,stored().length,agent.received().length,panel?true:false);
  count();
  const retry=panel.getByRole('button',{name:'Retry',exact:true}).first();
  if(await retry.isVisible()&&!agent.received().length){
   manual=true;
   await retry.click();
   await page.waitForTimeout(10000);
   await shot('after-retry');count();
  }
 }
 await expect.poll(()=>agent.received().length,{timeout:30000}).toBe(1);
 await expect.poll(()=>stored().length).toBe(1);
 if(answer)await expect(panel.locator('.question-line')).toHaveAttribute('data-state','answered',{timeout:30000});
 else await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state','accepted',{timeout:30000});
 await page.reload();
 if(!answer)await openChat(page);
 if(answer)await expect(panel.locator('.question-line')).toHaveAttribute('data-state','answered',{timeout:30000});
 else await expect(panel).toBeVisible();
 console.log('QA433 reloaded',scenario,stored().length,agent.received().length);
 const rows=stored();
 expect(rows).toHaveLength(1);
 const saved=rows[0].attachments??[];
 expect(saved.map((f:any)=>f.name).sort()).toEqual(files.map(f=>f.name).sort());
 const out=fs.mkdtempSync(path.join(os.tmpdir(),'qa433-'));
 for(const f of saved){
  const data=cli(['attachment','read',created.pageId,f.id,'--output',out]);
  expect(sha(fs.readFileSync(data.path))).toBe(sha(files.find(item=>item.name===f.name)!.buffer));
 }
 fs.rmSync(out,{recursive:true,force:true});
 expect(agent.received()).toHaveLength(1);
 await shot('confirmed');
 expect(manual,'Auto-delivery required').toBe(false);
 });
});

import { holdRead } from '../test/attachment-page.js';
import { textEnd } from './harness/structured-page.js';
for(const mode of ['local','remote'])test('QA433 stalled '+mode,async()=>{
 test.setTimeout(135000);
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const who=await pairBrowser(world,'typing-author');
  const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
  const made=cli('create','--title','Edit during read','--no-open');
  const id=cli('block','insert',made.pageId,'--type','paragraph','--text','Base').blockIds[0];
  const remote=mode==='remote';
  if(remote){
   const sender=await pairBrowser(world,'photo-writer');
   const other=await openPage(door,sender,made);
   await openChat(other);
   const chat=other.getByTestId('chat-panel');
   await chat.getByRole('combobox',{name:'Message',exact:true}).fill('Read this photo');
   await give(chat.getByTestId('annotation-compose'),'drop','dot.png','image/png',PNG.toString('base64'));
   await expect(chat.getByTestId('attachment-chip')).toHaveCount(1);
   await chat.getByRole('button',{name:/^(Send|Comment)$/}).last().click();
   await expect(recordedAttachments(chat)).toHaveCount(1,{timeout:30000});
   await other.close();
  }
  let opened=0,closed=0,held=0;
  await who.context.routeWebSocket(/\/sync/,tab=>{
   const server=tab.connectToServer();opened++;
   const ids=new Set<string>();
   tab.onMessage(m=>{
    const f=JSON.parse(String(m));
    if(remote&&f.type==='object'&&['httpread','httpreadbatch','read'].includes(f.request.method)){
     console.log('QA433 read',f.request.method);ids.add(f.requestId);
    }
    server.send(m);
   });
   server.onMessage(m=>{
    const f=JSON.parse(String(m));
    if(f.type==='object-result'&&ids.has(f.requestId)){held++;return}
    tab.send(m);
   });
   tab.onClose((code,reason)=>{closed++;void server.close({code,reason})});
   server.onClose((code,reason)=>{closed++;void tab.close({code,reason})});
  });
  const page=await openPage(door,who,made);
  await page.setViewportSize({width:1440,height:900});
  const block=page.locator('[data-block-id="'+id+'"]');
  await expect(block).toContainText('Base',{timeout:30000});
  await openChat(page);
  const chat=page.getByTestId('chat-panel');
  const shot=async(tag:string)=>{console.log('QA433 state',mode,tag,opened,closed,held,(await page.locator('body').innerText()).slice(-250));await page.screenshot({path:process.env.CAP_DIR+'/'+mode+'-'+tag+'.png'})};
  world.onFailure(async()=>shot('failed'));
  if(remote){
   await expect(recordedAttachments(chat)).toHaveCount(1);
   await expect.poll(()=>held,{timeout:20000}).toBeGreaterThan(0);
  }else{
   await holdRead(page,'slow.png');
   await give(chat.getByTestId('annotation-compose'),'drop','slow.png','image/png',PNG.toString('base64'));
   await expect(chat.getByText('Reading…')).toBeVisible();
  }
  const start=Date.now(),baseline=[opened,closed];
  let value='Base';
  for(const elapsed of [0,16500,33500,47000]){
   await page.waitForTimeout(Math.max(0,elapsed-(Date.now()-start)));
   await block.click();
   const edit=block.locator('[contenteditable=true]');
   await edit.press(textEnd);
   const addition=' edit'+elapsed;
   await edit.pressSequentially(addition,{delay:40});
   value+=addition;
   await expect(edit).toHaveText(value);
   await expect.poll(()=>cli('block','get',made.pageId,id).block.base,{timeout:10000}).toBe(value);
   await shot(String(elapsed));
   expect([opened,closed]).toEqual(baseline);
   await expect(page.getByText(/This page stopped syncing/)).toHaveCount(0);
   if(!remote)await expect(chat.getByText('Reading…')).toBeVisible();
  }
  console.log('QA433 confirmed CLI',value,baseline,opened,closed,held);
 });
});
